//go:build restoretiming

package backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// The measurement ADR 0007's O2 asks for: the real Restore transaction on a
// Household of about 160,000 rows. It is behind a build
// tag so that `make check` stays fast:
//
//	go test -count=1 -tags restoretiming -run 'TestTheRestoreTransaction' -v ./internal/backup/
//
// The figures depend on the machine and its disk; the tests report them and
// assert only that they stay within the bounds below.

// restoreTimingBound is what the transaction is held to here, well inside
// RestoreDeadline so that a slowdown is caught long before a Restore is refused.
// ADR 0007 measured 7.7 s at 159,921 rows and 6.9 s at 145,000 Expenses (#324):
// 10 s, the ceiling those were measured against, passes both and fails a
// transaction about a third slower than the slower of them.
const restoreTimingBound = 10 * time.Second

// The Household's shape: 1,500 Pockets, 1,500 Categories, 120 Budget Periods
// with a Monthly Budget each, 14 allocations a Period (1,680), and as many
// Expenses as a test says.
const (
	timingPockets    = 1500
	timingCategories = 1500
	timingPeriods    = 120
	timingPerPeriod  = 14
)

// buildHousehold fills the fixture's Household in one transaction of its own.
func buildHousehold(t *testing.T, f *fixture, expenses int) {
	t.Helper()
	ctx := context.Background()
	tx, err := f.tdb.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	must := func(_ any, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	pocketIDs := make([]uuid.UUID, timingPockets)
	for i := range pocketIDs {
		pocketIDs[i] = testutil.NewUUID(t)
		must(tx.ExecContext(ctx, `INSERT INTO pockets (id, household_id, pocket_display_name, created_at, updated_at) VALUES (?1, ?2, ?3, ?4, ?4)`,
			pocketIDs[i], f.hid, fmt.Sprintf("Pocket %04d", i), testutil.Stamp))
	}
	categoryIDs := make([]uuid.UUID, timingCategories)
	for i := range categoryIDs {
		categoryIDs[i] = testutil.NewUUID(t)
		must(tx.ExecContext(ctx, `INSERT INTO categories (id, household_id, category_display_name, bucket, created_at, updated_at) VALUES (?1, ?2, ?3, 'daily', ?4, ?4)`,
			categoryIDs[i], f.hid, fmt.Sprintf("Category %04d", i), testutil.Stamp))
	}
	for p := 0; p < timingPeriods; p++ {
		ym := fmt.Sprintf("%04d-%02d", 2017+p/12, p%12+1)
		must(tx.ExecContext(ctx, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, ?3)`, f.hid, ym, testutil.Stamp))
		must(tx.ExecContext(ctx, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, 90000000000, ?3)`, f.hid, ym, testutil.Stamp))
		for c := 0; c < timingPerPeriod; c++ {
			must(tx.ExecContext(ctx, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, 10000000, ?4)`, f.hid, ym, categoryIDs[c], testutil.Stamp))
		}
	}
	for i := 0; i < expenses; i++ {
		// A refund every so often, and a Recycle Bin: the rows a Household has.
		amount := 250000000 + int64(i%997)*10000
		if i%50 == 0 {
			amount = -amount
		}
		var deleted any
		if i%40 == 0 {
			deleted = testutil.Stamp
		}
		m := i % timingPeriods
		must(tx.ExecContext(ctx, `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, category_id, created_at, updated_at, deleted_at)
			VALUES (?1, ?2, ?3, ?4, ?5, 'IDR', ?6, ?7, ?4, ?4, ?8)`,
			testutil.NewUUID(t), f.hid, fmt.Sprintf("%04d-%02d-%02d", 2017+m/12, m%12+1, i%28+1), testutil.Stamp, amount,
			pocketIDs[i%timingPockets], categoryIDs[i%timingCategories], deleted))
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// edit gives the Household something to be replaced: 1,000 Expenses edited and a
// Pocket the Backup does not hold.
func edit(f *fixture) {
	f.exec(`UPDATE expenses SET description = 'edited since' WHERE id IN (SELECT id FROM expenses LIMIT 1000)`)
	f.tdb.CreatePocket(f.t, f.hid, "Added since")
}

// timedBeginner times the write transaction from its Begin to its Commit, as the
// Restore's ceiling counts it, without a clock in the code under test.
type timedBeginner struct {
	Beginner
	took *time.Duration
}

func (b timedBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	tx, err := b.Beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return timedTx{Tx: tx, start: time.Now(), took: b.took}, nil
}

type timedTx struct {
	txguard.Tx
	start time.Time
	took  *time.Duration
}

func (t timedTx) Commit() error {
	err := t.Tx.Commit()
	*t.took = time.Since(t.start)
	return err
}

func (f *fixture) timed(took *time.Duration) {
	f.svc = NewService(Deps{
		Querier: f.tdb.Queries, Check: f.tdb.QuickCheck, Dir: f.dir, Now: f.clock.Now, AppVersion: "timing",
		Beginner: timedBeginner{Beginner: f.tdb.Pool, took: took},
	})
}

// The transaction itself, on 160,000 rows, as the file work around it cannot
// reach: a file of this many Expenses is over the 64 MiB expansion cap (the next
// test finds how many fit), so the staged file and its caps are left out, and
// everything in the transaction is the real code: BEGIN IMMEDIATE, the re-check
// of the full hash, the wipe, the reload, the totals proof and the commit.
func TestTheRestoreTransactionOn160000Rows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const expenses = 155_000
	buildHousehold(t, f, expenses)

	rows, err := ReadRows(ctx, f.tdb.Pool, f.hid)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := rows.sections()
	if err != nil {
		t.Fatal(err)
	}
	totals, err := sections.NewTotals()
	if err != nil {
		t.Fatal(err)
	}
	file := &File{FormatVersion: FormatVersion, TakenAt: testNow.Format("2006-01-02T15:04:05.000Z"), AppVersion: "timing", HouseholdID: f.hid.String(), Totals: totals, Sections: sections}
	sized, _ := marshal(file)
	t.Logf("rows: %d (Expenses %d); expanded size %d bytes, cap %d", totals.Rows.Pockets+totals.Rows.Categories+totals.Rows.Budgets+totals.Rows.MonthlyBudgets+totals.Rows.Allocations+totals.Rows.Expenses, totals.Rows.Expenses, len(sized), ExpandedMaxBytes)
	load, err := prepare(file, f.hid)
	if err != nil {
		t.Fatal(err)
	}

	edit(f)
	liveRows, err := ReadRows(ctx, f.tdb.Pool, f.hid)
	if err != nil {
		t.Fatal(err)
	}
	liveSections, err := liveRows.Sections()
	if err != nil {
		t.Fatal(err)
	}
	want, err := liveSections.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	liveSections, liveRows = Sections{}, Rows{}

	var inTx time.Duration
	f.timed(&inTx)
	if _, err := f.svc.replace(ctx, f.who(), file, load, want); err != nil {
		t.Fatalf("replace: %v", err)
	}
	t.Logf("RESTORE TRANSACTION, 160,000 rows (BEGIN IMMEDIATE to COMMIT): %s", inTx.Round(time.Millisecond))
	if inTx > restoreTimingBound {
		t.Errorf("the transaction took %s, over the %s this test holds it to", inTx, restoreTimingBound)
	}
}

// The whole Restore, request after the password, on the largest Household whose
// Backup the 64 MiB cap lets be written and read, with the work around the
// transaction timed on its own: decode and judge, prepare, and the pre-restore
// Backup (read, hash, gzip, write). The whole request is held to 60 s, far inside
// the route's TransferHandlerBound: what it had to fit when ADR 0007 measured it
// at 8.7 s, so that the work around the transaction cannot grow unseen.
func TestTheWholeRestoreOnTheLargestHouseholdTheCapAllows(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	const expenses = 145_000
	buildHousehold(t, f, expenses)

	began := time.Now()
	backup, _ := f.take(f.hid)
	t.Logf("Take now (read, hash, gzip, write): %s, %d bytes on disk", time.Since(began).Round(time.Millisecond), fileSize(t, filepath.Join(f.dir, backup.FileName())))
	edit(f)

	var inTx time.Duration
	f.timed(&inTx)
	began = time.Now()
	in, err := f.svc.InspectStored(ctx, f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("inspect (stage, decode, judge, read live rows, compare): %s", time.Since(began).Round(time.Millisecond))

	// The same steps the confirm repeats, each timed alone.
	st, err := f.svc.stager.lookup(f.who().Member, f.hid, in.Handle)
	if err != nil {
		t.Fatal(err)
	}
	began = time.Now()
	file, err := f.svc.judge(st.path, f.hid, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("  decode and judge the staged file: %s", time.Since(began).Round(time.Millisecond))
	began = time.Now()
	if _, err := prepare(file, f.hid); err != nil {
		t.Fatal(err)
	}
	t.Logf("  prepare the rows: %s", time.Since(began).Round(time.Millisecond))
	began = time.Now()
	live, err := ReadRows(ctx, f.tdb.Pool, f.hid)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := live.Sections()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sections.ChangeHash(); err != nil {
		t.Fatal(err)
	}
	t.Logf("  read the live rows and hash them: %s", time.Since(began).Round(time.Millisecond))
	began = time.Now()
	// Under a name that is not this state's, so that the Restore below writes its own
	// rather than reusing this one.
	if _, _, err := f.svc.publish(f.hid, KindPreRestore, f.clock.Now().Add(-time.Hour), sections, strings.Repeat("0", 12)); err != nil {
		t.Fatal(err)
	}
	t.Logf("  encode, gzip and write the pre-restore Backup: %s", time.Since(began).Round(time.Millisecond))
	file, sections, live = nil, Sections{}, Rows{}

	began = time.Now()
	if _, err := f.svc.Restore(ctx, f.who(), in.Handle); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	whole := time.Since(began)
	t.Logf("RESTORE, WHOLE REQUEST after the password: %s", whole.Round(time.Millisecond))
	t.Logf("RESTORE TRANSACTION, %d Expenses (BEGIN IMMEDIATE to COMMIT): %s", expenses, inTx.Round(time.Millisecond))
	if inTx > restoreTimingBound {
		t.Errorf("the transaction took %s, over the %s this test holds it to", inTx, restoreTimingBound)
	}
	if whole > 60*time.Second {
		t.Errorf("the whole request took %s, over 60 s", whole)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Size()
}
