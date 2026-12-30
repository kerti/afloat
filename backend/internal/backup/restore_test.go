package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// The Restore's tests (ADR 0007, "Tests"): hammers and hostile files, on a real
// database and a real directory, with the clock injected.

// rich is a Household with a row in every place a Backup covers: two Members, two
// Pockets (one inactive), two Categories of both Kinds, two Budget Periods with
// a Monthly Budget each and allocations, and Expenses that are live, deleted,
// categorised, a refund, and one with a description and a sole owner.
type rich struct {
	userA, userB      uuid.UUID
	pocket, card      uuid.UUID
	food, rent        uuid.UUID
	live, bin, refund uuid.UUID
	described, owned  uuid.UUID
	periodA, periodB  string
}

func (f *fixture) rich() rich { return f.richWith("b@example.com") }

// richWith is rich, with the second Member's email its own: an email is held once
// by the whole instance, and a test with two Households needs two.
func (f *fixture) richWith(secondEmail string) rich {
	f.t.Helper()
	ctx := context.Background()
	r := rich{periodA: "2026-11", periodB: "2026-12"}
	r.userA = f.userID()
	r.userB = f.tdb.CreateUser(f.t, f.hid, secondEmail, "B")
	r.pocket = f.onlyPocket()
	r.card = f.tdb.CreatePocket(f.t, f.hid, "Card")
	f.exec(`UPDATE pockets SET active = 0 WHERE id = ?1`, r.card)
	r.food = f.tdb.CreateCategory(f.t, f.hid, "Food", "daily")
	r.rent = f.tdb.CreateCategory(f.t, f.hid, "Rent", "commitment")
	for _, p := range []string{r.periodA, r.periodB} {
		f.exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, ?3)`, f.hid, p, testutil.Stamp)
		f.exec(`INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, 90000000000, ?3)`, f.hid, p, testutil.Stamp)
		f.exec(`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, 30000000000, ?4)`, f.hid, p, r.food, testutil.Stamp)
		f.exec(`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, NULL, ?4)`, f.hid, p, r.rent, testutil.Stamp)
	}
	r.live = f.tdb.CreateExpense(f.t, f.hid, r.pocket, testutil.ExpenseOpts{Category: r.food})
	r.bin = f.tdb.CreateExpense(f.t, f.hid, r.pocket, testutil.ExpenseOpts{Deleted: true})
	r.refund = f.tdb.CreateExpense(f.t, f.hid, r.card, testutil.ExpenseOpts{})
	f.exec(`UPDATE expenses SET amount = -123450000, occurred_on = '2026-12-02' WHERE id = ?1`, r.refund)
	r.described = f.tdb.CreateExpense(f.t, f.hid, r.pocket, testutil.ExpenseOpts{Category: r.rent})
	f.exec(`UPDATE expenses SET description = 'Lunch & <tea>', occurred_time = '12:30' WHERE id = ?1`, r.described)
	r.owned = f.tdb.CreateExpense(f.t, f.hid, r.pocket, testutil.ExpenseOpts{})
	f.exec(`UPDATE expenses SET ownership = 'sole_owner', owner_user_id = ?2 WHERE id = ?1`, r.owned, r.userB)
	_ = ctx
	return r
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.tdb.Pool.Exec(context.Background(), query, args...); err != nil {
		f.t.Fatalf("exec %q: %v", query, err)
	}
}

func (f *fixture) userID() uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE household_id = ?1 ORDER BY created_at, id LIMIT 1`, f.hid).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) onlyPocket() uuid.UUID {
	f.t.Helper()
	var id uuid.UUID
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT id FROM pockets WHERE household_id = ?1 LIMIT 1`, f.hid).Scan(&id); err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fixture) who() Who { return Who{Member: f.userID(), Household: f.hid} }

// sections is the Household's rows as a Backup of them would hold them.
func (f *fixture) sections(hid uuid.UUID) Sections {
	f.t.Helper()
	rows, err := ReadRows(context.Background(), f.tdb.Pool, hid)
	if err != nil {
		f.t.Fatal(err)
	}
	s, err := rows.Sections()
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

func (f *fixture) hash(hid uuid.UUID) string {
	f.t.Helper()
	s := f.sections(hid)
	h, err := s.ChangeHash()
	if err != nil {
		f.t.Fatal(err)
	}
	return h
}

// dump is every column of every row a query returns, as text: the byte-for-byte
// witness of "changed nothing". Money is the stored integer, which is exact.
func (f *fixture) dump(query string, args ...any) string {
	f.t.Helper()
	rows, err := f.tdb.Pool.Query(context.Background(), query, args...)
	if err != nil {
		f.t.Fatalf("dump %q: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		f.t.Fatal(err)
	}
	var out strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			f.t.Fatal(err)
		}
		for i, v := range vals {
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			fmt.Fprintf(&out, "%s=%v|", cols[i], v)
		}
		out.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		f.t.Fatal(err)
	}
	return out.String()
}

// everything is the whole database, the Household's six tables, its Users and
// its row, and the auth state that a refused Restore must leave alone.
func (f *fixture) everything() string {
	f.t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT * FROM households ORDER BY id`,
		`SELECT * FROM users ORDER BY id`,
		`SELECT * FROM credentials ORDER BY user_id`,
		`SELECT * FROM sessions ORDER BY id`,
		`SELECT * FROM pockets ORDER BY id`,
		`SELECT * FROM categories ORDER BY id`,
		`SELECT * FROM budgets ORDER BY household_id, year_month`,
		`SELECT * FROM monthly_budgets ORDER BY household_id, year_month`,
		`SELECT * FROM allocations ORDER BY household_id, year_month, category_id`,
		`SELECT * FROM expenses ORDER BY id`,
	} {
		b.WriteString(q + "\n" + f.dump(q))
	}
	return b.String()
}

func (f *fixture) takeStored() Entry {
	f.t.Helper()
	e, _ := f.take(f.hid)
	return e
}

// restoreFrom is a whole Restore of a Backup the Household holds: inspect by
// name, then confirm.
func (f *fixture) restoreFrom(e Entry) (Inspected, error) {
	f.t.Helper()
	in, err := f.svc.InspectStored(context.Background(), f.who(), e.FileName())
	if err != nil {
		return in, err
	}
	_, err = f.svc.Restore(context.Background(), f.who(), in.Handle)
	return in, err
}

func (f *fixture) stagingFiles() []string {
	f.t.Helper()
	var out []string
	for _, n := range f.files() {
		if strings.HasPrefix(n, stagePrefix) {
			out = append(out, n)
		}
	}
	return out
}

// ---- the round trip ---------------------------------------------------------

// A Household, a Backup, edits and deletes, a Restore: the rows and the money
// strings are the Backup's, byte for byte (DoD).
func TestARestoreGivesBackExactlyTheStateTheBackupHolds(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	want, err := os.ReadFile(filepath.Join(f.dir, backup.FileName()))
	if err != nil {
		t.Fatal(err)
	}
	wantFile, err := Decode(bytes.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	wantRaw, err := wantFile.marshalSections()
	if err != nil {
		t.Fatal(err)
	}
	before := f.everything()

	// Edit, delete, add: every table moves.
	f.exec(`UPDATE pockets SET pocket_display_name = 'Renamed', updated_at = '2026-12-01T00:00:00.000Z' WHERE id = ?1`, r.pocket)
	f.exec(`UPDATE expenses SET amount = 999990000, description = 'edited' WHERE id = ?1`, r.live)
	f.exec(`UPDATE expenses SET deleted_at = '2026-12-01T00:00:00.000Z' WHERE id = ?1`, r.refund)
	f.exec(`UPDATE expenses SET deleted_at = NULL WHERE id = ?1`, r.bin)
	f.exec(`UPDATE allocations SET allocation = 1 WHERE household_id = ?1 AND year_month = '2026-12' AND category_id = ?2`, f.hid, r.food)
	f.exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2027-01', ?2)`, f.hid, testutil.Stamp)
	f.exec(`UPDATE households SET household_display_name = 'Elsewhere', period_start_day = 5, expected_monthly_income = 1000000, allowance_mode = 'fixed', updated_at = '2026-12-10T00:00:00.000Z' WHERE id = ?1`, f.hid)
	f.tdb.CreateExpense(f.t, f.hid, r.pocket, testutil.ExpenseOpts{})
	if f.everything() == before {
		t.Fatal("the edits changed nothing")
	}

	in, err := f.restoreFrom(backup)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if in.Preview.Expenses.Changed != 3 || in.Preview.Expenses.Leave != 1 || in.Preview.Expenses.ComeBack != 0 {
		t.Errorf("expenses preview = %+v, want 3 changed (edited, deleted, put back), 1 leaving (the new one)", in.Preview.Expenses)
	}

	got := f.sections(f.hid)
	gotRaw, err := got.marshalSections()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotRaw, wantRaw) {
		t.Fatalf("the rows after a Restore are not the Backup's:\n got %s\nwant %s", firstDifference(gotRaw, wantRaw), "")
	}
	if got.Household != wantFile.Household {
		t.Errorf("the Household's settings = %+v, want the file's %+v", got.Household, wantFile.Household)
	}
	// Every table, and the auth state, is what it was when the Backup was taken.
	if after := f.everything(); after != before {
		t.Errorf("the database after a Restore is not the database the Backup was taken of")
	}
}

// marshalSections is the bytes the change hash is of.
func (s Sections) marshalSections() ([]byte, error) { return marshal(s) }

// ---- the preview ------------------------------------------------------------

// The three numbers of a table, by key: gone from the file, not in the Household,
// and in both with a difference (N3, ruled 19 Dec 2026). A Budget Period is
// changed by its Budget row, its Monthly Budget or any allocation.
func TestThePreviewCountsLeaveComeBackAndChanged(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()

	f.exec(`UPDATE pockets SET pocket_display_name = 'Renamed' WHERE id = ?1`, r.card)                                     // changed
	f.tdb.CreatePocket(t, f.hid, "New one")                                                                                // leaves
	f.exec(`DELETE FROM expenses WHERE id = ?1`, r.bin)                                                                    // comes back (a hard delete, as by hand)
	f.exec(`UPDATE categories SET category_display_name = 'Meals' WHERE id = ?1`, r.food)                                  // changed
	f.exec(`UPDATE monthly_budgets SET monthly_budget = 1 WHERE year_month = '2026-11'`)                                   // period 2026-11 changed
	f.exec(`UPDATE allocations SET allocation = 5 WHERE year_month = '2026-12' AND category_id = ?1`, r.rent)              // period 2026-12 changed
	f.exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2027-02', ?2)`, f.hid, testutil.Stamp) // leaves

	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		got, want Counts
	}{
		{"pockets", in.Preview.Pockets, Counts{Leave: 1, Changed: 1}},
		{"categories", in.Preview.Categories, Counts{Changed: 1}},
		{"budgets", in.Preview.Budgets, Counts{Leave: 1, Changed: 2}},
		{"expenses", in.Preview.Expenses, Counts{ComeBack: 1}},
	} {
		if tc.got != tc.want {
			t.Errorf("%s: %+v, want %+v", tc.name, tc.got, tc.want)
		}
	}
	if !in.TakenAt.Equal(testNow) {
		t.Errorf("taken_at = %s, want the Backup's own %s", in.TakenAt, testNow)
	}
	if !in.ExpiresAt.Equal(testNow.Add(StagingExpiry)) {
		t.Errorf("expires_at = %s, want 10 minutes on", in.ExpiresAt)
	}
}

// An inspect changes nothing in the Household.
func TestAnInspectChangesNothing(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	before := f.everything()
	if _, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName()); err != nil {
		t.Fatal(err)
	}
	if f.everything() != before {
		t.Error("an inspect changed the database")
	}
}

// ---- the hammers ------------------------------------------------------------

// A write that lands between the pre-restore Backup and the transaction aborts
// the Restore with a retry code, and the Restore changes nothing: the write
// stays, and so does every row the Restore would have replaced (ADR 0007, G4).
func TestAWriteInTheGapAbortsTheRestore(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)

	f.svc.afterPreRestore = func() { f.tdb.CreatePocket(t, f.hid, "Written in the gap") }
	_, err := f.restoreFrom(backup)
	if !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}

	got := f.sections(f.hid)
	if !slices.ContainsFunc(got.Pockets, func(p Pocket) bool { return p.PocketDisplayName == "Written in the gap" }) {
		t.Error("the write that landed in the gap was lost")
	}
	if i := slices.IndexFunc(got.Expenses, func(e Expense) bool { return e.ID == r.live.String() }); i < 0 || got.Expenses[i].Description == nil || *got.Expenses[i].Description != "changed since" {
		t.Error("the aborted Restore replaced rows")
	}
	// The pre-restore Backup is there, and is of the state before the gap.
	if pre := f.preRestores(); len(pre) != 1 {
		t.Errorf("%d pre-restore Backups, want 1", len(pre))
	}
	// A retry, with nothing in the gap, goes through.
	f.svc.afterPreRestore = nil
	if _, err := f.svc.Restore(context.Background(), f.who(), f.currentHandle(t)); err != nil {
		t.Fatalf("the retry: %v", err)
	}
}

// The red proof: the same race, with the re-check turned off, loses the write.
// It is in no Backup, because the pre-restore Backup was taken before it, and it
// is not in the Household, because the Restore replaced the rows without looking.
// This is what the re-check is for.
func TestWithoutTheRecheckTheSameRaceLosesAWrite(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE pockets SET pocket_display_name = 'Edited since' WHERE active = 1`)

	f.svc.skipRecheck = true
	f.svc.afterPreRestore = func() { f.tdb.CreatePocket(t, f.hid, "Written in the gap") }
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatalf("Restore without the re-check = %v, want it to go through and lose the write", err)
	}

	if slices.ContainsFunc(f.sections(f.hid).Pockets, func(p Pocket) bool { return p.PocketDisplayName == "Written in the gap" }) {
		t.Fatal("the write survived: the red proof proves nothing")
	}
	for _, e := range f.backups(f.hid) {
		file := f.decodeBackup(e)
		if slices.ContainsFunc(file.Pockets, func(p Pocket) bool { return p.PocketDisplayName == "Written in the gap" }) {
			t.Fatalf("%s holds the write: it is not lost", e.FileName())
		}
	}
}

func withoutDeletedAt(h Household) Household {
	h.DeletedAt = nil
	return h
}

func (f *fixture) preRestores() []Entry {
	f.t.Helper()
	var out []Entry
	for _, e := range f.backups(f.hid) {
		if e.Name.Kind == KindPreRestore {
			out = append(out, e)
		}
	}
	return out
}

func (f *fixture) decodeBackup(e Entry) *File {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, e.FileName()))
	if err != nil {
		f.t.Fatal(err)
	}
	file, err := Decode(bytes.NewReader(raw))
	if err != nil {
		f.t.Fatal(err)
	}
	return file
}

// currentHandle is the Member's staged handle, for a test that retries a Restore
// the service kept staged.
func (f *fixture) currentHandle(t *testing.T) string {
	t.Helper()
	f.svc.stager.mu.Lock()
	defer f.svc.stager.mu.Unlock()
	st, ok := f.svc.stager.staged[f.userID()]
	if !ok {
		t.Fatal("nothing is staged for the Member")
	}
	return st.handle
}

// serviceWithHooks is the service over a Beginner whose transactions a test can
// see into, sharing the fixture's directory and clock.
func (f *fixture) serviceWithHooks(before func(raw txguard.Tx, query string, args []any)) *Service {
	return f.newService(Deps{
		Querier: f.tdb.Queries, Dir: f.dir, Now: f.clock.Now, AppVersion: "test-version",
		Beginner: testutil.HookBeginner{Inner: f.tdb.Pool, Raw: f.tdb.DB, Tx: testutil.HookTx{Before: before}},
	})
}

// The pre-restore Backup is on disk, and is a Backup of the current state, before
// the first delete (DoD).
func TestThePreRestoreBackupIsOnDiskBeforeTheFirstDelete(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)
	stateBefore := f.hash(f.hid)

	var checked bool
	var atFirstDelete []Entry
	f.svc = f.serviceWithHooks(func(_ txguard.Tx, query string, _ []any) {
		if !checked && strings.Contains(query, testutil.Marker("RestoreWipeExpenses")) {
			checked = true
			atFirstDelete = f.preRestores()
		}
	})
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	if !checked {
		t.Fatal("the first delete never ran")
	}
	if len(atFirstDelete) != 1 {
		t.Fatalf("%d pre-restore Backups were on disk at the first delete, want 1", len(atFirstDelete))
	}
	pre := f.decodeBackup(atFirstDelete[0])
	if h, _ := pre.ChangeHash(); h != stateBefore {
		t.Error("the pre-restore Backup is not of the state the Household was in before the Restore")
	}
}

// A Restore whose totals proof fails rolls everything back, to the byte.
func TestAFailedTotalsProofRollsBackToTheByte(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)
	f.exec(`UPDATE households SET household_display_name = 'Changed since' WHERE id = ?1`, f.hid)
	before := f.everything()

	// Between the reload and the proof, an amount moves by a cent.
	f.svc = f.serviceWithHooks(func(raw txguard.Tx, query string, _ []any) {
		if strings.Contains(query, testutil.Marker("RestoreSumExpenses")) {
			if _, err := raw.ExecContext(context.Background(), `UPDATE expenses SET amount = amount + 100 WHERE id = (SELECT min(id) FROM expenses)`); err != nil {
				t.Errorf("tamper: %v", err)
			}
		}
	})
	_, err := f.restoreFrom(backup)
	if !errors.Is(err, ErrTotalsMismatch) {
		t.Fatalf("Restore = %v, want ErrTotalsMismatch", err)
	}
	if f.everything() != before {
		t.Error("a failed totals proof left the database changed")
	}
}

// Past its deadline the transaction rolls back and asks to be retried, rather than
// hold every other request on the one connection.
func TestAPastDeadlineTransactionRollsBackAndAsksForARetry(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)
	before := f.everything()

	old := RestoreDeadline
	RestoreDeadline = 100 * time.Millisecond
	t.Cleanup(func() { RestoreDeadline = old })
	slept := false
	f.svc = f.serviceWithHooks(func(_ txguard.Tx, query string, _ []any) {
		if !slept && strings.Contains(query, testutil.Marker("RestoreWipePockets")) {
			slept = true
			time.Sleep(300 * time.Millisecond)
		}
	})
	_, err := f.restoreFrom(backup)
	if !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}
	if f.everything() != before {
		t.Error("a Restore past its deadline left the database changed")
	}
}

// The deadline that is a retry is the transaction's own. A caller whose context
// ends, by its own deadline or by leaving, is not told to try again, and nothing
// changes all the same.
func TestARestoreWhoseCallersContextEndsIsNotARetry(t *testing.T) {
	for name, tc := range map[string]struct {
		parent func() (context.Context, context.CancelFunc)
		end    func(context.Context, context.CancelFunc)
		want   error
	}{
		"its deadline passes": {
			parent: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 2*time.Second)
			},
			end:  func(ctx context.Context, _ context.CancelFunc) { <-ctx.Done() },
			want: context.DeadlineExceeded,
		},
		"it leaves": {
			parent: func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
			end:    func(_ context.Context, cancel context.CancelFunc) { cancel() },
			want:   context.Canceled,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			r := f.rich()
			backup := f.takeStored()
			f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)
			before := f.everything()

			ctx, cancel := tc.parent()
			defer cancel()
			ended := false
			f.svc = f.serviceWithHooks(func(_ txguard.Tx, query string, _ []any) {
				if !ended && strings.Contains(query, testutil.Marker("RestoreWipePockets")) {
					ended = true
					tc.end(ctx, cancel)
				}
			})
			in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.svc.Restore(ctx, f.who(), in.Handle)
			if !ended {
				t.Fatalf("the context did not end inside the transaction: %v", err)
			}
			if errors.Is(err, ErrRetry) {
				t.Errorf("Restore = %v: the caller's own context ending is not a retry", err)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("Restore = %v, want %v", err, tc.want)
			}
			if f.everything() != before {
				t.Error("a Restore whose context ended left the database changed")
			}
		})
	}
}

// ---- tenancy ----------------------------------------------------------------

// A file that holds an id another Household's row holds answers the one code, and
// changes nothing in either Household, and the answer names neither id.
func TestAnIDAnotherHouseholdHoldsIsOneCodeThatRevealsNothing(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreateUser(t, other, "c@example.com", "C")
	otherPocket := f.tdb.CreatePocket(t, other, "Other cash")
	otherExpense := f.tdb.CreateExpense(t, other, otherPocket, testutil.ExpenseOpts{})

	file := f.fileOfHousehold()
	// The file claims the other Household's Expense id for one of its own.
	file.Expenses[0].ID = otherExpense.String()
	refresh(file)
	in, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
	if err != nil {
		t.Fatalf("inspect: %v (the clash is the transaction's to find)", err)
	}
	f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)
	before := f.everything()

	_, err = f.svc.Restore(context.Background(), f.who(), in.Handle)
	if !errors.Is(err, ErrIDClash) {
		t.Fatalf("Restore = %v, want ErrIDClash", err)
	}
	if strings.Contains(err.Error(), otherExpense.String()) || strings.Contains(err.Error(), other.String()) {
		t.Errorf("the refusal names an id of another Household: %v", err)
	}
	if f.everything() != before {
		t.Error("a clash changed the database")
	}
	// Whether the clash is in a Pocket, a Category or an Expense, it is the same.
	file = f.fileOfHousehold()
	file.Pockets[0].ID = otherPocket.String()
	for i := range file.Expenses {
		file.Expenses[i].PocketID = otherPocket.String()
	}
	refresh(file)
	in, err = f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrIDClash) {
		t.Fatalf("a Pocket id clash: Restore = %v, want ErrIDClash", err)
	}
	// A Category.
	otherCategory := f.tdb.CreateCategory(t, other, "Other food", "daily")
	before = f.everything()
	file = f.fileOfHousehold()
	old := file.Categories[0].ID
	file.Categories[0].ID = otherCategory.String()
	for i := range file.Expenses {
		if file.Expenses[i].CategoryID != nil && *file.Expenses[i].CategoryID == old {
			file.Expenses[i].CategoryID = ptr(otherCategory.String())
		}
	}
	for i := range file.Allocations {
		if file.Allocations[i].CategoryID == old {
			file.Allocations[i].CategoryID = otherCategory.String()
		}
	}
	file.Canonicalise()
	refresh(file)
	in, err = f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrIDClash) {
		t.Fatalf("a Category id clash: Restore = %v, want ErrIDClash", err)
	}
	if f.everything() != before {
		t.Error("a clash changed the database")
	}
}

// A file for another Household is refused whoever holds it, and the Household in
// a file is only ever compared with the session's.
func TestAFileOfAnotherHouseholdIsRefused(t *testing.T) {
	f := newFixture(t)
	f.rich()
	file := f.fileOfHousehold()
	file.HouseholdID = uuid.NewString()
	_, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
	if !errors.Is(err, ErrWrongHousehold) {
		t.Fatalf("inspect = %v, want ErrWrongHousehold", err)
	}
	if len(f.stagingFiles()) != 0 {
		t.Error("a refused file stayed staged")
	}
}

// A Restore writes no column of an existing User (N2, ruled 19 Dec 2026), and
// never deletes users or households, or credentials. Of the sessions it ends the
// Household's, all but the one that asked, and no other Household's (#406, ruled
// 27 Dec 2026, which reverses D3).
func TestARestoreLeavesUsersAndCredentialsAloneAndKeepsOnlyTheSessionThatAsked(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	f.exec(`INSERT INTO credentials (user_id, password_hash, created_at, updated_at) VALUES (?1, 'hash', ?2, ?2)`, r.userA, testutil.Stamp)
	other := f.tdb.CreateHousehold(t, "Neighbours")
	neighbour := f.tdb.CreateUser(t, other, "n@example.com", "N")
	// s1 asks; s2 is the same User elsewhere, s3 another Member (deleted below),
	// s4 another Household's.
	for _, s := range []struct {
		id   string
		user uuid.UUID
	}{{"s1", r.userA}, {"s2", r.userA}, {"s3", r.userB}, {"s4", neighbour}} {
		f.exec(`INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at) VALUES (?1, ?2, ?3, '2099-01-01T00:00:00.000Z', ?3)`, s.id, s.user, testutil.Stamp)
	}
	backup := f.takeStored()

	// Every personal column of a User moves since the Backup, and one is deleted.
	f.exec(`UPDATE users SET email = 'new@example.com', user_display_name = 'New name', locale = 'id-ID', time_zone = 'Asia/Makassar', appearance = 'dark', updated_at = '2026-12-10T00:00:00.000Z' WHERE id = ?1`, r.userA)
	f.exec(`UPDATE users SET deleted_at = '2026-12-10T00:00:00.000Z' WHERE id = ?1`, r.userB)
	users := f.dump(`SELECT * FROM users ORDER BY id`)
	credentials := f.dump(`SELECT * FROM credentials`)
	kept := f.dump(`SELECT * FROM sessions WHERE id IN ('s1', 's4') ORDER BY id`)

	who := Who{Member: r.userA, Household: f.hid, Session: "s1"}
	in, err := f.svc.InspectStored(context.Background(), who, backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Restore(context.Background(), who, in.Handle); err != nil {
		t.Fatal(err)
	}
	if got := f.dump(`SELECT * FROM users ORDER BY id`); got != users {
		t.Errorf("a Restore wrote a column of a User:\n got %s\nwant %s", got, users)
	}
	if got := f.dump(`SELECT * FROM credentials`); got != credentials {
		t.Error("a Restore touched credentials")
	}
	if got := f.dump(`SELECT * FROM sessions ORDER BY id`); got != kept {
		t.Errorf("the sessions after a Restore:\n got %s\nwant %s", got, kept)
	}
	var households int
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT count(*) FROM households`).Scan(&households); err != nil || households != 2 {
		t.Errorf("households = %d, %v", households, err)
	}
}

// The session that asked is looked for inside the transaction: one that ends
// after everything else has passed still stops the Restore, before a row or
// another session is touched (#406).
func TestARestoreWhoseSessionEndsBeforeItsTransactionChangesNothing(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	for id, user := range map[string]uuid.UUID{"s1": r.userA, "s2": r.userA, "s3": r.userB} {
		f.exec(`INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at) VALUES (?1, ?2, ?3, '2099-01-01T00:00:00.000Z', ?3)`, id, user, testutil.Stamp)
	}
	backup := f.takeStored()
	f.change(f.hid)
	before := f.sections(f.hid)

	who := Who{Member: r.userA, Household: f.hid, Session: "s1"}
	in, err := f.svc.InspectStored(context.Background(), who, backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.afterPreRestore = func() { f.exec(`DELETE FROM sessions WHERE id = 's1'`) }
	if _, err := f.svc.Restore(context.Background(), who, in.Handle); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("Restore = %v, want ErrSessionEnded", err)
	}
	if got := f.sections(f.hid); !reflect.DeepEqual(got, before) {
		t.Error("the refused Restore changed rows")
	}
	if got := f.dump(`SELECT id FROM sessions WHERE id IN ('s2', 's3') ORDER BY id`); got != f.dump(`SELECT id FROM sessions ORDER BY id`) || !strings.Contains(got, "s2") || !strings.Contains(got, "s3") {
		t.Errorf("the refused Restore ended other sessions: %s are left", got)
	}

	// Another User's session is not the Member's.
	f.svc.afterPreRestore = nil
	who.Session = "s3"
	if _, err := f.svc.Restore(context.Background(), who, in.Handle); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("a Restore with another User's session = %v, want ErrSessionEnded", err)
	}
}

// A session that is gone is the first thing a Restore says, before anything about
// its file; and one that ends while the file is judged, which takes seconds for a
// large one, leaves no pre-restore Backup.
func TestARestoreAsksAboutItsSessionBeforeTheFileAndBeforeThePreRestoreBackup(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	f.exec(`INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at) VALUES ('s1', ?1, ?2, '2099-01-01T00:00:00.000Z', ?2)`, r.userA, testutil.Stamp)
	backup := f.takeStored()
	f.change(f.hid)
	who := Who{Member: r.userA, Household: f.hid, Session: "s1"}
	in, err := f.svc.InspectStored(context.Background(), who, backup.FileName())
	if err != nil {
		t.Fatal(err)
	}

	f.svc.decode = func(src io.Reader) (*File, error) {
		f.exec(`DELETE FROM sessions WHERE id = 's1'`)
		return Decode(src)
	}
	if _, err := f.svc.Restore(context.Background(), who, in.Handle); !errors.Is(err, ErrSessionEnded) {
		t.Fatalf("a session that ended while the file was judged = %v, want ErrSessionEnded", err)
	}
	if n := len(f.preRestores()); n != 0 {
		t.Errorf("the refused Restore wrote %d pre-restore Backups, want none", n)
	}

	f.svc.decode = nil
	staged := f.stagingFiles()
	if len(staged) != 1 {
		t.Fatalf("staging files = %v, want the one", staged)
	}
	if err := os.Remove(filepath.Join(f.dir, staged[0])); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Restore(context.Background(), who, in.Handle); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("a session that is gone, and its file too = %v, want ErrSessionEnded", err)
	}
}

// The Household's own row returns to the file's settings (O12), and its
// deleted_at is not one of them.
func TestARestoreReturnsTheHouseholdsSettingsButNotItsDeletion(t *testing.T) {
	f := newFixture(t)
	f.rich()
	f.exec(`UPDATE households SET expected_monthly_income = 5000000000 WHERE id = ?1`, f.hid)
	backup := f.takeStored()
	file := f.decodeBackup(backup)

	f.exec(`UPDATE households SET household_display_name = 'Other', period_start_day = 9, day_starts_at = '05:00:00', expected_monthly_income = NULL, allowance_mode = 'fixed', updated_at = '2026-12-10T00:00:00.000Z', deleted_at = '2026-12-11T00:00:00.000Z' WHERE id = ?1`, f.hid)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	got := f.sections(f.hid).Household
	want := file.Household
	if !reflect.DeepEqual(withoutDeletedAt(got), withoutDeletedAt(want)) {
		t.Errorf("settings = %+v, want %+v", got, want)
	}
	if got.DeletedAt == nil || *got.DeletedAt != "2026-12-11T00:00:00.000Z" {
		t.Error("a Restore wrote the Household's deleted_at")
	}
}

// A file that holds a Member the Household lacks is refused, whether nobody has
// them or another Household does, and the two are one answer (O5, N2).
func TestAFileWithAMemberTheHouseholdLacksIsRefused(t *testing.T) {
	f := newFixture(t)
	f.rich()
	other := f.tdb.CreateHousehold(t, "Other")
	foreign := f.tdb.CreateUser(t, other, "c@example.com", "C")

	for name, id := range map[string]string{"nobody's": testutil.NewUUID(t).String(), "another Household's": foreign.String()} {
		file := f.fileOfHousehold()
		file.Users = append(file.Users, User{
			ID: id, Email: "ghost@example.com", UserDisplayName: "Ghost", Locale: "en-GB", TimeZone: "Asia/Jakarta",
			Appearance: "system", CreatedAt: testutil.Stamp, UpdatedAt: testutil.Stamp,
		})
		refresh(file)
		_, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
		if !errors.Is(err, ErrUnknownMember) {
			t.Errorf("a User %s: inspect = %v, want ErrUnknownMember", name, err)
		}
	}
	// The other way is allowed: a Member the file lacks stays as they are.
	file := f.fileOfHousehold()
	file.Users = file.Users[:1]
	for i := range file.Expenses {
		file.Expenses[i].OwnerUserID, file.Expenses[i].Ownership = nil, "joint"
	}
	refresh(file)
	if _, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file))); err != nil {
		t.Errorf("a file with fewer Members than the Household: %v", err)
	}
}

// ---- the other way back -----------------------------------------------------

// Restoring the pre-restore Backup undoes a Restore (O4): from the list, like any
// other, to the very state before.
func TestRestoringThePreRestoreBackupUndoesARestore(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'changed since' WHERE id = ?1`, r.live)
	f.tdb.CreatePocket(t, f.hid, "New since")
	before := f.everything()

	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	if f.everything() == before {
		t.Fatal("the Restore changed nothing")
	}
	pre := f.preRestores()
	if len(pre) != 1 {
		t.Fatalf("%d pre-restore Backups, want 1", len(pre))
	}

	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(pre[0]); err != nil {
		t.Fatalf("restoring the pre-restore Backup: %v", err)
	}
	if got := f.everything(); got != before {
		t.Error("restoring the pre-restore Backup did not give back the state before the Restore")
	}
}

// Only the newest three pre-restore Backups are kept.
func TestOnlyTheNewestThreePreRestoreBackupsAreKept(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	for i := range 5 {
		f.clock.Advance(time.Minute)
		f.change(f.hid)
		if _, err := f.restoreFrom(backup); err != nil {
			t.Fatalf("Restore %d: %v", i, err)
		}
	}
	if n := len(f.preRestores()); n != 3 {
		t.Errorf("%d pre-restore Backups, want 3", n)
	}
}

// ---- the staging handle -----------------------------------------------------

// A handle is the Member's, for 10 minutes, and one at a time: a second inspect
// replaces the first, and a handle that is another's, expired or unknown is one
// answer.
func TestTheStagingHandle(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	first, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	if got := f.stagingFiles(); len(got) != 1 {
		t.Fatalf("staging files = %v, want one, in the backup directory", got)
	}
	second, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	if first.Handle == second.Handle {
		t.Error("a second inspect kept the first handle")
	}
	if got := f.stagingFiles(); len(got) != 1 {
		t.Errorf("staging files = %v after a second inspect, want the first replaced", got)
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), first.Handle); !errors.Is(err, ErrHandleGone) {
		t.Errorf("a replaced handle: %v, want ErrHandleGone", err)
	}

	// Another Member of the same Household has no claim on it.
	other := Who{Member: r.userB, Household: f.hid}
	if _, err := f.svc.Restore(context.Background(), other, second.Handle); !errors.Is(err, ErrHandleGone) {
		t.Errorf("another Member's handle: %v, want ErrHandleGone", err)
	}
	// Nor has the same Member of another Household.
	if _, err := f.svc.Restore(context.Background(), Who{Member: f.userID(), Household: uuid.New()}, second.Handle); !errors.Is(err, ErrHandleGone) {
		t.Errorf("another Household's handle: %v, want ErrHandleGone", err)
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), "no-such-handle"); !errors.Is(err, ErrHandleGone) {
		t.Errorf("an unknown handle: %v, want ErrHandleGone", err)
	}

	// Ten minutes less a nanosecond, it works; at ten it is gone, and so
	// is its file.
	f.clock.Advance(StagingExpiry - time.Nanosecond)
	if _, err := f.svc.lookup(f.who(), second.Handle); err != nil {
		t.Errorf("a handle a nanosecond before its expiry: %v", err)
	}
	f.clock.Advance(time.Nanosecond)
	if _, err := f.svc.Restore(context.Background(), f.who(), second.Handle); !errors.Is(err, ErrHandleGone) {
		t.Errorf("an expired handle: %v, want ErrHandleGone", err)
	}
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files = %v after expiry, want none", got)
	}
}

func (s *Service) lookup(who Who, handle string) (*staging, error) {
	st, f, err := s.stager.claim(who.Member, who.Household, handle)
	if f != nil {
		_ = f.Close()
	}
	return st, err
}

// A used handle is consumed with its file, and a refused or retried Restore
// leaves it for the next try.
func TestAHandleIsConsumedOnlyByARestoreThatCommitted(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.change(f.hid)

	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.afterPreRestore = func() { f.change(f.hid) }
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}
	if len(f.stagingFiles()) != 1 {
		t.Error("a retried Restore dropped the staged file")
	}
	f.svc.afterPreRestore = nil
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	if len(f.stagingFiles()) != 0 {
		t.Error("a committed Restore left its staged file")
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrHandleGone) {
		t.Errorf("a handle used twice: %v, want ErrHandleGone", err)
	}
}

// The boot sweep reaps what a crash left, staging files included.
func TestTheBootSweepReapsStagingFiles(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	if _, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName()); err != nil {
		t.Fatal(err)
	}
	if len(f.stagingFiles()) != 1 {
		t.Fatal("nothing staged")
	}
	f.svc.Store().SweepTemp()
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files after the sweep = %v", got)
	}
}

// A stored Backup is selected among the Household's own by exact name; another
// Household's and an unknown name are one answer; and a stored file is copied, so
// that retention cannot take it from under a Restore.
func TestInspectingAStoredBackup(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreatePocket(t, other, "Cash")
	otherBackup, _, err := f.manualStep(context.Background(), other)
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{otherBackup.FileName(), "afloat-" + uuid.NewString() + "-20261219-030000-manual-fv1-000000000000.json.gz", "../../etc/passwd", ""} {
		if _, err := f.svc.InspectStored(context.Background(), f.who(), name); !errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v, want ErrNotFound", name, err)
		}
	}

	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, backup.FileName())); err != nil {
		t.Fatal(err)
	}
	f.change(f.hid)
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
		t.Errorf("a Restore from a stored Backup that retention has since removed: %v", err)
	}
}

// A stored file whose name's hash is not its rows' is not a Backup the app wrote.
func TestAStoredBackupWhoseNameDisagreesWithItsRowsIsRefused(t *testing.T) {
	f := newFixture(t)
	f.rich()
	good := f.takeStored()
	bad := good.Name
	bad.Hash12 = strings.Repeat("0", 12)
	if err := os.Rename(filepath.Join(f.dir, good.FileName()), filepath.Join(f.dir, bad.String())); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.InspectStored(context.Background(), f.who(), bad.String()); !errors.Is(err, ErrUnreadable) {
		t.Fatalf("inspect = %v, want ErrUnreadable", err)
	}
	if len(f.stagingFiles()) != 0 {
		t.Error("a refused file stayed staged")
	}
}

// ---- hostile files ----------------------------------------------------------

// fileOfHousehold is the Household's own Backup, decoded, to be made hostile.
func (f *fixture) fileOfHousehold() *File {
	f.t.Helper()
	e, _, err := f.manualStep(context.Background(), f.hid)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.decodeBackup(e)
}

// refresh makes a file's totals the sums of its rows, so that a test of one rule
// is not also a totals mismatch.
func refresh(f *File) {
	totals, err := f.NewTotals()
	if err == nil {
		f.Totals = totals
	}
}

func encodeGz(t *testing.T, f *File) []byte {
	t.Helper()
	raw, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return gzipped(t, raw)
}

func ptr[T any](v T) *T { return &v }

// Every rule of a valid file has a hostile file, and each is refused the one way
// the contract says, and none leaves a file staged or a row changed.
func TestEveryRuleOfAValidFileRefusesItsHostileFile(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	other := f.tdb.CreateHousehold(t, "Other")
	_ = other

	longName := strings.Repeat("a", 61)
	cases := []struct {
		name   string
		mutate func(*File)
	}{
		{"a Household name with padding", func(g *File) { g.Household.HouseholdDisplayName = " Home" }},
		{"a blank Household name", func(g *File) { g.Household.HouseholdDisplayName = "  " }},
		{"a Household name over 60 code points", func(g *File) { g.Household.HouseholdDisplayName = longName }},
		{"a Household name with a NUL", func(g *File) { g.Household.HouseholdDisplayName = "a\x00b" }},
		{"a lower-case currency", func(g *File) { g.Household.ReportingCurrency = "idr" }},
		{"a currency of four letters", func(g *File) { g.Household.ReportingCurrency = "IDRR" }},
		{"a period_start_day of 0", func(g *File) { g.Household.PeriodStartDay = 0 }},
		{"a period_start_day of 29", func(g *File) { g.Household.PeriodStartDay = 29 }},
		{"a day_starts_at of 24:00", func(g *File) { g.Household.DayStartsAt = "24:00" }},
		{"a day_starts_at of 4:00", func(g *File) { g.Household.DayStartsAt = "4:00" }},
		{"a negative income", func(g *File) { g.Household.ExpectedMonthlyIncome = ptr("-1.0000") }},
		{"an income with 13 integer digits", func(g *File) { g.Household.ExpectedMonthlyIncome = ptr("1000000000000.0000") }},
		{"an unknown allowance mode", func(g *File) { g.Household.AllowanceMode = "generous" }},
		{"a Household created_at in another form", func(g *File) { g.Household.CreatedAt = "2026-01-01T00:00:00Z" }},
		{"a User id that is not a UUIDv7", func(g *File) { g.Users[0].ID = "11111111-1111-4111-8111-111111111111" }},
		{"a User id in capitals", func(g *File) { g.Users[0].ID = strings.ToUpper(g.Users[0].ID) }},
		{"a User email in capitals", func(g *File) { g.Users[0].Email = "A@Example.com" }},
		{"a User email with padding", func(g *File) { g.Users[0].Email = " a@example.com" }},
		{"a User email that is not an address", func(g *File) { g.Users[0].Email = "not-an-address" }},
		{"a User name that is blank", func(g *File) { g.Users[0].UserDisplayName = " " }},
		{"a User name of invisible characters", func(g *File) { g.Users[0].UserDisplayName = "\u200b" }},
		{"a User locale that is not one", func(g *File) { g.Users[0].Locale = "fr-FR" }},
		{"a User time zone that is not one", func(g *File) { g.Users[0].TimeZone = "Mars/Base" }},
		{"a User time zone of Local", func(g *File) { g.Users[0].TimeZone = "Local" }},
		{"a User appearance that is not one", func(g *File) { g.Users[0].Appearance = "neon" }},
		{"two live Users with one email, in two cases", func(g *File) { g.Users[1].Email = strings.ToUpper(g.Users[0].Email) }},
		{"two Users with one id", func(g *File) { g.Users[1].ID = g.Users[0].ID }},
		{"a Pocket name with padding", func(g *File) { g.Pockets[0].PocketDisplayName = g.Pockets[0].PocketDisplayName + " " }},
		{"a Pocket name over 60", func(g *File) { g.Pockets[0].PocketDisplayName = longName }},
		{"two live Pockets with one name, in two cases", func(g *File) { g.Pockets[1].PocketDisplayName = strings.ToUpper(g.Pockets[0].PocketDisplayName) }},
		{"two Pockets with one id", func(g *File) { g.Pockets[1].ID = g.Pockets[0].ID }},
		{"no active Pocket", func(g *File) {
			for i := range g.Pockets {
				g.Pockets[i].Active = false
			}
		}},
		{"no live Pocket", func(g *File) {
			for i := range g.Pockets {
				g.Pockets[i].DeletedAt = ptr("2026-11-23T00:00:00.000Z")
			}
		}},
		{"a Category name over 60", func(g *File) { g.Categories[0].CategoryDisplayName = longName }},
		{"two live Categories of both Kinds with one name", func(g *File) { g.Categories[1].CategoryDisplayName = g.Categories[0].CategoryDisplayName }},
		{"a Category Kind that is not one", func(g *File) { g.Categories[0].Bucket = "weekly" }},
		{"a Budget Period of month 13", func(g *File) { g.Budgets[0].YearMonth = "2026-13" }},
		{"two Budget Periods with one key", func(g *File) { g.Budgets[1].YearMonth = g.Budgets[0].YearMonth }},
		{"a Monthly Budget of no Period", func(g *File) { g.MonthlyBudgets[0].YearMonth = "2030-01" }},
		{"a negative Monthly Budget", func(g *File) { g.MonthlyBudgets[0].MonthlyBudget = "-1.0000" }},
		{"a Monthly Budget at three decimals", func(g *File) { g.MonthlyBudgets[0].MonthlyBudget = "1.000" }},
		{"an allocation to no Category", func(g *File) { g.Allocations[0].CategoryID = testutil.NewUUID(t).String() }},
		{"an allocation in no Period", func(g *File) { g.Allocations[0].YearMonth = "2030-01" }},
		{"a negative allocation", func(g *File) { g.Allocations[0].Allocation = ptr("-0.0001") }},
		{"two allocations with one key", func(g *File) { g.Allocations[1] = g.Allocations[0] }},
		{"an Expense of zero", func(g *File) { g.Expenses[0].Amount = "0.0000" }},
		{"an Expense of minus zero", func(g *File) { g.Expenses[0].Amount = "-0.0000" }},
		{"an Expense of 13 integer digits", func(g *File) { g.Expenses[0].Amount = "1000000000000.0000" }},
		{"an Expense at two decimals", func(g *File) { g.Expenses[0].Amount = "10.00" }},
		{"an Expense on a date that does not exist", func(g *File) { g.Expenses[0].OccurredOn = "2026-02-30" }},
		{"an Expense on a date in another spelling", func(g *File) { g.Expenses[0].OccurredOn = "2026-2-3" }},
		{"an Expense at 24:00", func(g *File) { g.Expenses[0].OccurredTime = ptr("24:00") }},
		{"an Expense description that is blank", func(g *File) { g.Expenses[0].Description = ptr(" ") }},
		{"an Expense description with padding", func(g *File) { g.Expenses[0].Description = ptr(" lunch") }},
		{"an Expense description over 200", func(g *File) { g.Expenses[0].Description = ptr(strings.Repeat("a", 201)) }},
		{"an Expense in another currency", func(g *File) { g.Expenses[0].Currency = "USD" }},
		{"a joint Expense with an owner", func(g *File) { g.Expenses[0].OwnerUserID, g.Expenses[0].Ownership = ptr(g.Users[0].ID), "joint" }},
		{"a sole-owner Expense with no owner", func(g *File) { g.Expenses[0].OwnerUserID, g.Expenses[0].Ownership = nil, "sole_owner" }},
		{"an Expense owned by nobody in the file", func(g *File) {
			g.Expenses[0].OwnerUserID, g.Expenses[0].Ownership = ptr(testutil.NewUUID(t).String()), "sole_owner"
		}},
		{"an Expense in no Pocket", func(g *File) { g.Expenses[0].PocketID = testutil.NewUUID(t).String() }},
		{"an Expense in no Category", func(g *File) { g.Expenses[0].CategoryID = ptr(testutil.NewUUID(t).String()) }},
		{"two Expenses with one id", func(g *File) { g.Expenses[1].ID = g.Expenses[0].ID }},
		{"a captured_at in another form", func(g *File) { g.Expenses[0].CapturedAt = "2026-11-23 00:00:00" }},
		{"an Expense deleted_at that is not an instant", func(g *File) { g.Expenses[0].DeletedAt = ptr("yesterday") }},
		{"a taken_at in another form", func(g *File) { g.TakenAt = "2026-12-19T03:00:00Z" }},
		{"a taken_at that is not an instant", func(g *File) { g.TakenAt = "yesterday" }},
	}
	before := f.everything()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := f.fileOfHousehold()
			// Rows that every case has to hand, in the file's canonical order.
			if len(file.Users) < 2 || len(file.Pockets) < 2 || len(file.Categories) < 2 || len(file.Budgets) < 2 ||
				len(file.Allocations) < 2 || len(file.Expenses) < 2 {
				t.Fatal("the fixture is too small for this table")
			}
			tc.mutate(file)
			refresh(file)
			_, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("inspect = %v, want ErrUnreadable", err)
			}
			if got := f.stagingFiles(); len(got) != 0 {
				t.Errorf("a refused file stayed staged: %v", got)
			}
		})
	}
	if f.everything() != before {
		t.Error("an inspect of a hostile file changed the database")
	}
	_ = r
}

// The order the refusals are made in is fixed: a file that breaks two rules is
// refused for the earlier.
func TestTheOrderOfRefusalsIsFixed(t *testing.T) {
	f := newFixture(t)
	f.rich()
	inspect := func(g *File, raw []byte) error {
		if raw == nil {
			raw = encodeGz(t, g)
		}
		_, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(raw))
		return err
	}
	ghost := User{ID: testutil.NewUUID(t).String(), Email: "g@example.com", UserDisplayName: "G", Locale: "en-GB", TimeZone: "Asia/Jakarta", Appearance: "system", CreatedAt: testutil.Stamp, UpdatedAt: testutil.Stamp}

	t.Run("a newer format beats a file that is also another Household's and unreadable", func(t *testing.T) {
		g := f.fileOfHousehold()
		g.FormatVersion = 2
		g.HouseholdID = uuid.NewString()
		var tooNew *FormatTooNewError
		if err := inspect(g, nil); !errors.As(err, &tooNew) {
			t.Errorf("inspect = %v, want FormatTooNewError", err)
		}
	})
	t.Run("unreadable beats another Household's", func(t *testing.T) {
		g := f.fileOfHousehold()
		g.HouseholdID = uuid.NewString()
		raw := bytes.Replace(mustEncode(t, g), []byte(`"format_version":1,`), []byte(`"format_version":1,"x":1,`), 1)
		if err := inspect(nil, gzipped(t, raw)); !errors.Is(err, ErrUnreadable) {
			t.Errorf("inspect = %v, want ErrUnreadable", err)
		}
	})
	t.Run("another Household's beats a totals mismatch", func(t *testing.T) {
		g := f.fileOfHousehold()
		g.HouseholdID = uuid.NewString()
		g.Totals.Rows.Expenses++
		if err := inspect(g, nil); !errors.Is(err, ErrWrongHousehold) {
			t.Errorf("inspect = %v, want ErrWrongHousehold", err)
		}
	})
	t.Run("a totals mismatch beats a bad row", func(t *testing.T) {
		g := f.fileOfHousehold()
		g.Pockets[0].PocketDisplayName = " padded"
		g.Totals.Rows.Expenses++
		if err := inspect(g, nil); !errors.Is(err, ErrTotalsMismatch) {
			t.Errorf("inspect = %v, want ErrTotalsMismatch", err)
		}
	})
	t.Run("a bad row beats an unknown Member", func(t *testing.T) {
		g := f.fileOfHousehold()
		g.Pockets[0].PocketDisplayName = " padded"
		g.Users = append(g.Users, ghost)
		refresh(g)
		if err := inspect(g, nil); !errors.Is(err, ErrUnreadable) {
			t.Errorf("inspect = %v, want ErrUnreadable", err)
		}
	})
	t.Run("an unknown Member, last", func(t *testing.T) {
		g := f.fileOfHousehold()
		g.Users = append(g.Users, ghost)
		refresh(g)
		if err := inspect(g, nil); !errors.Is(err, ErrUnknownMember) {
			t.Errorf("inspect = %v, want ErrUnknownMember", err)
		}
	})
}

func mustEncode(t *testing.T, f *File) []byte {
	t.Helper()
	raw, err := f.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// The caps, lowered so that a test can reach them: an upload over the cap, a file
// that expands past its cap, a table over its rows.
func TestTheCapsAreRefusedWithTheirCodes(t *testing.T) {
	f := newFixture(t)
	f.rich()
	file := f.fileOfHousehold()
	valid := encodeGz(t, file)

	for name, tc := range map[string]struct {
		lower func(t *testing.T)
		want  string
	}{
		"the upload": {func(t *testing.T) { lowered(t, &UploadMaxBytes, int64(len(valid))-1) }, LimitUploadBytes},
		"the expansion": {func(t *testing.T) {
			lowered(t, &ExpandedMaxBytes, int64(len(mustEncode(t, file)))-1)
		}, LimitExpandedBytes},
		"the rows": {func(t *testing.T) { lowered(t, &RowsMaxPerTable, len(file.Expenses)-1) }, LimitRows},
	} {
		t.Run(name, func(t *testing.T) {
			tc.lower(t)
			_, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(valid))
			var tooLarge *TooLargeError
			if !errors.As(err, &tooLarge) || tooLarge.Limit != tc.want {
				t.Fatalf("inspect = %v, want a TooLargeError for %s", err, tc.want)
			}
			if got := f.stagingFiles(); len(got) != 0 {
				t.Errorf("a refused file stayed staged: %v / %v", got, f.files())
			}
		})
	}
	// At the cap it is read.
	lowered(t, &UploadMaxBytes, int64(len(valid)))
	if _, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(valid)); err != nil {
		t.Errorf("a file of exactly the cap: %v", err)
	}
}

func lowered[T any](t *testing.T, v *T, to T) {
	t.Helper()
	old := *v
	*v = to
	t.Cleanup(func() { *v = old })
}

// A file the golden spec holds valid is valid to the rules, and the rules resolve
// against the contract: a name that the contract lost would panic here, not at
// the first Restore.
func TestTheGoldenIsAValidFileAndTheRulesResolve(t *testing.T) {
	if n := len(contractRules()); n == 0 {
		t.Fatal("no contract rules resolved")
	}
	_, raw := loadGolden(t)
	file, err := Decode(bytes.NewReader(gzipped(t, raw)))
	if err != nil {
		t.Fatal(err)
	}
	// The golden is a file a Restore takes, as it stands (ruled 20 Dec 2026, R3):
	// its encoding-stress strings (a tab and U+2028 inside a description, an emoji,
	// a combining mark, right-to-left text) are ones the handlers store as they are.
	if err := file.CheckRows(); err != nil {
		t.Fatalf("CheckRows(golden) = %v: the golden holds a row the Restore's rules refuse", err)
	}
}

// The contract's own rules are the ones a row is judged by: each boundary the
// request accepts or refuses, a row accepts or refuses.
func TestTheContractsRulesAreTheRowsRules(t *testing.T) {
	for _, tc := range []struct {
		rule  string
		value any
		ok    bool
	}{
		{"id", "0192f0a0-0000-7000-8000-000000000001", true},
		{"id", "0192f0a0-0000-4000-8000-000000000001", false},
		{"id", "0192f0a0-0000-7000-c000-000000000001", false},
		{"amount", "999999999999.9999", true},
		{"amount", "-999999999999.9999", true},
		{"amount", "1000000000000.0000", false},
		{"monthly budget", "0.0000", true},
		{"monthly budget", "-0.0000", false},
		{"allocation", "12.0000", true},
		{"year month", "2026-12", true},
		{"year month", "2026-00", false},
		{"period start day", int64(28), true},
		{"period start day", int64(29), false},
		{"locale", "id-ID", true},
		{"locale", "id", false},
		{"occurred time", "23:59", true},
		{"occurred time", "24:00", false},
	} {
		if got := meets(tc.rule, tc.value); got != tc.ok {
			t.Errorf("%s %v: %v, want %v", tc.rule, tc.value, got, tc.ok)
		}
	}
}

// ---- guards -----------------------------------------------------------------

var sixTables = []string{"pockets", "categories", "budgets", "monthly_budgets", "allocations", "expenses"}

// DELETE FROM on the six tables exists only in the Restore's query file, and none
// on users or households anywhere (G7): the one function that may hard-delete
// Household data is the only one that can be seen to.
func TestOnlyTheRestoresQueryFileDeletesHouseholdData(t *testing.T) {
	tables := strings.Join(append([]string{"users", "households"}, sixTables...), "|")
	// A table named as a person may write it: bare, quoted three ways, qualified
	// with main, across any whitespace and newlines.
	name := `(?:main\s*\.\s*)?["` + "`" + `\[']?\s*(?:main\s*\.\s*["` + "`" + `\[']?)?(` + tables + `)\b`
	deletes := regexp.MustCompile(`(?is)\bDELETE\s+FROM\s+` + name)
	replaces := regexp.MustCompile(`(?is)\b(?:REPLACE\s+INTO|INSERT\s+OR\s+REPLACE\s+INTO)\s+` + name)

	var offenders []string
	scan := func(root string, exts ...string) {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !slices.Contains(exts, filepath.Ext(path)) {
				return nil
			}
			// Tests build and clear their own fixtures; the generated Go is the
			// restore.sql it was made from.
			if strings.HasSuffix(path, "_test.go") || filepath.Base(path) == "restore.sql.go" {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			isRestore := filepath.Base(path) == "restore.sql"
			for _, m := range deletes.FindAllStringSubmatch(string(raw), -1) {
				if isRestore && slices.Contains(sixTables, strings.ToLower(m[1])) {
					continue
				}
				offenders = append(offenders, path+": "+strings.Join(strings.Fields(m[0]), " "))
			}
			// Nothing may replace a row of these tables, the Restore included: a
			// REPLACE is a delete the key's owner did not ask for (G3).
			for _, m := range replaces.FindAllStringSubmatch(string(raw), -1) {
				offenders = append(offenders, path+": "+strings.Join(strings.Fields(m[0]), " "))
			}
			return nil
		})
	}
	scan("../../queries", ".sql")
	scan("../../internal", ".go", ".sql")
	scan("../../cmd", ".go", ".sql")
	if len(offenders) > 0 {
		t.Errorf("a DELETE or REPLACE that only the Restore may make (and it never a REPLACE):\n%s", strings.Join(offenders, "\n"))
	}
	// The guard sees what it is for.
	for _, hostile := range []string{
		"DELETE FROM expenses", "delete\n  from\tpockets", `DELETE FROM "categories"`, "DELETE FROM `budgets`",
		"DELETE FROM [allocations]", "DELETE FROM main.monthly_budgets", `DELETE FROM main."users"`, "DELETE FROM households",
	} {
		if !deletes.MatchString(hostile) {
			t.Errorf("the guard does not see %q", hostile)
		}
	}
	for _, hostile := range []string{"REPLACE INTO expenses", "insert or replace into pockets", "INSERT  OR\nREPLACE INTO main.categories"} {
		if !replaces.MatchString(hostile) {
			t.Errorf("the guard does not see %q", hostile)
		}
	}
	// And the Restore's file does delete, from each of the six and nothing else.
	raw, err := os.ReadFile("../../queries/restore.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range sixTables {
		if !strings.Contains(strings.ToLower(string(raw)), "delete from "+table+" where household_id = sqlc.arg(household_id)") {
			t.Errorf("restore.sql does not delete a Household's %s by the session's household_id", table)
		}
	}
}

// Every statement of the Restore's query file filters on household_id, and none
// is REPLACE or an upsert (G3): a key another Household holds is an error.
func TestTheRestoreQueriesAreScopedAndPlain(t *testing.T) {
	scopedWhere := regexp.MustCompile(`(?is)\bWHERE\s+(?:household_id|id)\s*=\s*sqlc\.arg\(household_id\)\s*(?:GROUP\s+BY[^;]*|ORDER\s+BY[^;]*|RETURNING[^;]*)?;`)
	raw, err := os.ReadFile("../../queries/restore.sql")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, banned := range []string{"REPLACE", "ON CONFLICT", "now()", "datetime('now'", "CURRENT_TIMESTAMP"} {
		for _, line := range strings.Split(text, "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "--") {
				continue
			}
			if strings.Contains(strings.ToUpper(line), strings.ToUpper(banned)) {
				t.Errorf("restore.sql has %q: %s", banned, line)
			}
		}
	}
	for _, stmt := range strings.Split(text, "-- name: ")[1:] {
		name, _, _ := strings.Cut(stmt, " ")
		if strings.HasPrefix(name, "RestoreInsert") {
			continue // an insert names the household in its values
		}
		// Every statement that is not an INSERT has one WHERE, and it is the
		// session's Household and nothing else: no OR, no second predicate.
		if !scopedWhere.MatchString(stmt) {
			t.Errorf("%s does not end in a WHERE of exactly the session's household_id", name)
		}
	}
	for _, stmt := range strings.Split(text, "-- name: RestoreInsert")[1:] {
		if !strings.Contains(stmt, "sqlc.arg(household_id)") {
			t.Errorf("RestoreInsert%s does not take the household_id from the session", strings.SplitN(stmt, " ", 2)[0])
		}
	}
}

// Only a plain INSERT is prepared: sqlc's text begins with its "-- name:" line,
// and a prefix test that forgot it prepared nothing, silently, and cost the
// Restore three seconds on a large Household.
func TestOnlyPlainInsertsArePrepared(t *testing.T) {
	for query, want := range map[string]bool{
		"-- name: RestoreInsertExpense :exec\nINSERT INTO expenses (id) VALUES (?1)":       true,
		"INSERT INTO expenses (id) VALUES (?1)":                                            true,
		"-- name: RestoreWipeExpenses :exec\nDELETE FROM expenses WHERE household_id = ?1": false,
		"-- name: RestoreHouseholdSettings :one\nUPDATE households SET name = ?1":          false,
		"-- name: RestoreCountExpenses :one\nSELECT count(*) FROM expenses":                false,
	} {
		if got := isInsert(query); got != want {
			t.Errorf("isInsert(%q) = %v, want %v", query, got, want)
		}
	}
}

// A stored Backup over any cap is BACKUP_TOO_LARGE, as an upload of the same size
// is (ruled 20 Dec 2026, R4), and is not left staged.
func TestAStoredBackupOverACapIsTooLarge(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	stored, err := os.ReadFile(filepath.Join(f.dir, backup.FileName()))
	if err != nil {
		t.Fatal(err)
	}
	file := f.decodeBackup(backup)
	for name, tc := range map[string]struct {
		lower func(t *testing.T)
		want  string
	}{
		"the file":      {func(t *testing.T) { lowered(t, &UploadMaxBytes, int64(len(stored))-1) }, LimitUploadBytes},
		"the expansion": {func(t *testing.T) { lowered(t, &ExpandedMaxBytes, int64(len(mustEncode(t, file)))-1) }, LimitExpandedBytes},
		"the rows":      {func(t *testing.T) { lowered(t, &RowsMaxPerTable, len(file.Expenses)-1) }, LimitRows},
	} {
		t.Run(name, func(t *testing.T) {
			tc.lower(t)
			_, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
			var tooLarge *TooLargeError
			if !errors.As(err, &tooLarge) || tooLarge.Limit != tc.want {
				t.Fatalf("inspect = %v, want a TooLargeError for %s", err, tc.want)
			}
			if got := f.stagingFiles(); len(got) != 0 {
				t.Errorf("a refused file stayed staged: %v", got)
			}
		})
	}
}

// expires_at is UTC and whole seconds, as every instant of the Backup routes is,
// whatever zone the server's clock is in (#353).
func TestAnInspectAnswersItsExpiryInUTC(t *testing.T) {
	f := newFixture(t)
	f.rich()
	e := f.takeStored()
	f.clock.Set(time.Date(2026, 12, 23, 10, 3, 44, 596039000, time.FixedZone("WIB", 7*3600)))

	in, err := f.svc.InspectStored(context.Background(), f.who(), e.FileName())
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(previewWire(in))
	if err != nil {
		t.Fatal(err)
	}
	if want := `"expires_at":"2026-12-23T03:13:44Z"`; !strings.Contains(string(raw), want) {
		t.Errorf("answer = %s, want %s", raw, want)
	}
}
