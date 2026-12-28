package backup

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Undo last restore (ADR 0007, "Undo last restore"; #374).

// restored is a Household that was backed up, edited and restored: before is the
// database as it stood just before the Restore, loaded as the Restore left it.
type restored struct {
	r              rich
	before, loaded string
}

func (f *fixture) restored() restored {
	f.t.Helper()
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'edited since', updated_at = '2026-12-10T00:00:00.000Z' WHERE id = ?1`, r.live)
	f.change(f.hid)
	before := f.everything()
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		f.t.Fatalf("Restore: %v", err)
	}
	f.clock.Advance(time.Minute)
	return restored{r: r, before: before, loaded: f.everything()}
}

func (f *fixture) offer() (UndoOffer, bool) {
	f.t.Helper()
	return f.svc.UndoOffer(context.Background(), f.who())
}

func (f *fixture) undo() (Entry, error) {
	f.t.Helper()
	return f.svc.UndoRestore(context.Background(), f.who(), f.named())
}

// named is the Backup the record names, whatever it says: what a client shown the
// offer sends. It reads the file and ends no offer. With no record, or one that
// names nothing, it is the newest pre-restore Backup's name, or any name.
func (f *fixture) named() string {
	f.t.Helper()
	var record struct {
		Name string `json:"pre_restore_backup"`
	}
	if raw, err := os.ReadFile(f.recordPath(f.hid)); err == nil && json.Unmarshal(raw, &record) == nil && record.Name != "" {
		return record.Name
	}
	if pre := f.preRestores(); len(pre) > 0 {
		return pre[0].FileName()
	}
	return anyName
}

// anyName has a Backup's shape and is no Backup.
const anyName = "afloat-0192f0a0-0000-7000-8000-000000000001-20261219-030000-pre-restore-fv1-0123456789ab.json.gz"

func (f *fixture) recordPath(hid uuid.UUID) string {
	return filepath.Join(f.dir, "afloat-last-restore-"+hid.String()+".json")
}

func (f *fixture) hasRecord() bool {
	f.t.Helper()
	_, err := os.Stat(f.recordPath(f.hid))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal(err)
	}
	return err == nil
}

func (f *fixture) mustOffer(why string) UndoOffer {
	f.t.Helper()
	o, ok := f.offer()
	if !ok {
		f.t.Fatalf("no offer to undo, %s", why)
	}
	return o
}

func (f *fixture) mustNotOffer(why string) {
	f.t.Helper()
	if o, ok := f.offer(); ok {
		f.t.Fatalf("an offer to undo %s, %s", o.Name, why)
	}
}

// readHook runs before each read snapshot the service takes; its error fails the
// read.
type readHook struct {
	Beginner
	before func() error
}

func (h readHook) BeginRead(ctx context.Context) (txguard.Tx, error) {
	if err := h.before(); err != nil {
		return nil, err
	}
	return h.Beginner.BeginRead(ctx)
}

func (f *fixture) hookReads(before func() error) {
	f.svc.tx = readHook{Beginner: f.svc.tx, before: before}
}

func TestARestoreIsOfferedToBeUndone(t *testing.T) {
	f := newFixture(t)
	f.mustNotOffer("before any Restore")
	f.restored()

	pre := f.preRestores()
	if len(pre) != 1 {
		t.Fatalf("%d pre-restore Backups, want 1", len(pre))
	}
	o := f.mustOffer("after a Restore")
	// The Restore ran a minute after the edit, a minute before now.
	want := UndoOffer{Name: pre[0].FileName(), TakenAt: pre[0].Name.TakenAt, RestoredAt: testNow.Add(time.Minute)}
	if o.Name != want.Name || !o.TakenAt.Equal(want.TakenAt) || !o.RestoredAt.Equal(want.RestoredAt) {
		t.Errorf("offer = %+v, want %+v", o, want)
	}
	// Asked twice, it is still there: a read does not use it up.
	f.mustOffer("asked a second time")

	info, err := os.Stat(f.recordPath(f.hid))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the record's mode is %v, want 0600", info.Mode().Perm())
	}
}

func TestOneExpenseEditEndsTheOfferAndRemovesTheRecord(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	f.mustOffer("after a Restore")

	f.exec(`UPDATE expenses SET amount = 10000, updated_at = '2026-12-19T04:00:00.000Z' WHERE id = ?1`, got.r.live)
	f.mustNotOffer("after an Expense edit")
	if f.hasRecord() {
		t.Error("the record of an ended offer is still on the volume")
	}
	if _, err := f.undo(); !errors.Is(err, ErrUndoUnavailable) {
		t.Errorf("an undo after the data changed = %v, want ErrUndoUnavailable", err)
	}
}

func TestAnUndoRefusedForChangedDataChangesNothing(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	// Nothing reads the offer first: the undo itself must find the change.
	f.exec(`UPDATE expenses SET deleted_at = '2026-12-19T04:00:00.000Z' WHERE id = ?1`, got.r.live)
	before := f.everything()
	files := f.files()

	if _, err := f.undo(); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("undo = %v, want ErrUndoUnavailable", err)
	}
	if f.everything() != before {
		t.Error("a refused undo changed rows")
	}
	if after := f.files(); len(f.preRestores()) != 1 || len(after) > len(files) {
		t.Errorf("a refused undo wrote a file: %v then %v", files, after)
	}
}

func TestAnUndoNeverOfferedIsUnavailable(t *testing.T) {
	f := newFixture(t)
	f.rich()
	f.takeStored()
	before := f.everything()
	if _, err := f.undo(); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("undo = %v, want ErrUndoUnavailable", err)
	}
	if f.everything() != before {
		t.Error("the database changed")
	}
}

func TestAnUndoWhoseBackupIsGoneIsUnavailable(t *testing.T) {
	for name, ask := range map[string]func(f *fixture){
		"read": func(f *fixture) { f.mustNotOffer("with its Backup gone") },
		"undo": func(f *fixture) {
			if _, err := f.undo(); !errors.Is(err, ErrUndoUnavailable) {
				f.t.Fatalf("undo = %v, want ErrUndoUnavailable", err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.restored()
			if err := os.Remove(filepath.Join(f.dir, f.preRestores()[0].FileName())); err != nil {
				t.Fatal(err)
			}
			before := f.everything()
			ask(f)
			if f.everything() != before {
				t.Error("the database changed")
			}
			if f.hasRecord() {
				t.Error("the record of a Backup that is gone is still there")
			}
		})
	}
}

// The offer is on the volume: a restart, which is a new Service over the same
// directory and database, still has it.
func TestTheOfferSurvivesARestart(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	want := f.mustOffer("after a Restore")

	f.svc = f.service("test-version")
	if o := f.mustOffer("after a restart"); o != want {
		t.Errorf("offer after a restart = %+v, want %+v", o, want)
	}
	if _, err := f.undo(); err != nil {
		t.Fatalf("undo after a restart: %v", err)
	}
	if f.everything() != got.before {
		t.Error("the undo after a restart did not give back the rows from before the Restore")
	}
}

// The undo leaves exactly the pre-restore rows, leaves an offer of its own, and
// undoing that returns to the loaded rows.
func TestAnUndoGivesBackThePreRestoreRowsAndCanItselfBeUndone(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	first := f.mustOffer("after a Restore")

	pre, err := f.undo()
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	if f.everything() != got.before {
		t.Fatal("an undo did not leave exactly the rows from before the Restore")
	}
	if pre.Name.Kind != KindPreRestore || pre.FileName() == first.Name {
		t.Errorf("the undo's pre-restore Backup = %s, want a new one", pre.FileName())
	}
	second := f.mustOffer("after an undo")
	if second.Name != pre.FileName() || !second.RestoredAt.Equal(testNow.Add(2*time.Minute)) {
		t.Errorf("the undo's own offer = %+v, want %s", second, pre.FileName())
	}

	f.clock.Advance(time.Minute)
	if _, err := f.undo(); err != nil {
		t.Fatalf("undo the undo: %v", err)
	}
	if f.everything() != got.loaded {
		t.Fatal("undoing the undo did not return to the loaded rows")
	}
	f.mustOffer("after the undo of an undo")
	if staged := f.stagingFiles(); len(staged) != 0 {
		t.Errorf("an undo left staging files: %v", staged)
	}
}

func TestAnUndoLeavesAStagedHandleAlone(t *testing.T) {
	f := newFixture(t)
	f.restored()
	in, err := f.svc.InspectStored(context.Background(), f.who(), f.preRestores()[0].FileName())
	if err != nil {
		t.Fatal(err)
	}
	staged := f.stagingFiles()
	if _, err := f.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if _, err := f.svc.lookup(f.who(), in.Handle); err != nil {
		t.Errorf("the handle the Member held: %v", err)
	}
	if got := f.stagingFiles(); !slices.Equal(got, staged) {
		t.Errorf("staging files = %v, want %v", got, staged)
	}
}

// A change to Users is no change to what a Restore writes (U3).
func TestAThemeALocaleOrANewMemberDoesNotEndTheOffer(t *testing.T) {
	f := newFixture(t)
	f.restored()

	f.exec(`UPDATE users SET appearance = 'dark', locale = 'id-ID', updated_at = '2026-12-19T04:00:00.000Z' WHERE household_id = ?1`, f.hid)
	f.tdb.CreateUser(t, f.hid, "new@example.com", "New")
	f.mustOffer("after a theme, a language and a new Member")
	if _, err := f.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if got := f.dump(`SELECT appearance FROM users WHERE email = 'a@example.com'`); !strings.Contains(got, "dark") {
		t.Errorf("an undo wrote a User's column: %s", got)
	}
}

// A file's Users are as old as the file, and a Restore leaves the live
// Household's deleted_at (R1): neither is part of what the offer compares.
func TestAFreshOfferHoldsWhereTheFileAndTheLiveRowsDiffer(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE users SET appearance = 'dark', user_display_name = 'Renamed' WHERE household_id = ?1`, f.hid)
	f.tdb.CreateUser(t, f.hid, "later@example.com", "Later")
	f.exec(`UPDATE households SET deleted_at = '2026-12-10T00:00:00.000Z' WHERE id = ?1`, f.hid)

	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	f.mustOffer("after a Restore of a file whose Users and deleted_at are not the live ones")
}

// A hand-made file may spell an amount other than the database gives it back
// (a leading zero): the offer compares what was loaded, not the file's text.
func TestAFreshOfferHoldsForAFileThatSpellsMoneyItsOwnWay(t *testing.T) {
	f := newFixture(t)
	f.rich()
	file := f.fileOfHousehold()
	spelled := false
	for i := range file.MonthlyBudgets {
		file.MonthlyBudgets[i].MonthlyBudget = "0" + file.MonthlyBudgets[i].MonthlyBudget
		spelled = true
	}
	if !spelled {
		t.Fatal("no Monthly Budget to respell")
	}
	refresh(file)
	in, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(t, file)))
	if err != nil {
		t.Fatalf("the rules refuse this spelling, so the test proves nothing: %v", err)
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	f.mustOffer("after a Restore of a file with a leading zero")
}

func TestAnotherHouseholdNeverSeesOrUsesTheOffer(t *testing.T) {
	f := newFixture(t)
	other := f.tdb.CreateHousehold(t, "Neighbour")
	f.tdb.CreateUser(t, other, "n@example.com", "N")
	f.tdb.CreatePocket(t, other, "Cash")
	f.restored()

	if o, ok := f.svc.UndoOffer(context.Background(), Who{Member: f.userID(), Household: other}); ok {
		t.Errorf("the neighbour is offered %s", o.Name)
	}
	before := f.everything()
	if _, err := f.svc.UndoRestore(context.Background(), Who{Member: f.userID(), Household: other}, f.named()); !errors.Is(err, ErrUndoUnavailable) {
		t.Errorf("the neighbour's undo = %v, want ErrUndoUnavailable", err)
	}
	if f.everything() != before {
		t.Error("the neighbour's undo changed the database")
	}
	f.mustOffer("after the neighbour asked")

	// And an undo of this Household's leaves the neighbour's rows alone.
	neighbour := f.householdRows(other)
	if _, err := f.undo(); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if f.householdRows(other) != neighbour {
		t.Error("an undo changed another Household's rows")
	}
}

// refusedRestore is a Restore of the named Backup that is told to retry: it
// writes a pre-restore Backup and leaves the record as it was.
func (f *fixture) refusedRestore(name string) {
	f.t.Helper()
	f.clock.Advance(time.Minute)
	f.change(f.hid)
	in, err := f.svc.InspectStored(context.Background(), f.who(), name)
	if err != nil {
		f.t.Fatal(err)
	}
	f.svc.afterPreRestore = func() { f.change(f.hid) }
	defer func() { f.svc.afterPreRestore = nil }()
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrRetry) {
		f.t.Fatalf("Restore = %v, want ErrRetry", err)
	}
}

func (f *fixture) holdsPreRestore(name string) bool {
	f.t.Helper()
	return slices.ContainsFunc(f.preRestores(), func(e Entry) bool { return e.FileName() == name })
}

// Retention spares the pre-restore Backup the record names while the record is
// there, so four can exist, and stops when it is gone (U5).
func TestRetentionSparesTheBackupTheOfferNames(t *testing.T) {
	f := newFixture(t)
	f.restored()
	named := f.mustOffer("after a Restore").Name

	for range 3 {
		f.refusedRestore(named)
	}
	if got := f.preRestores(); len(got) != 4 || !f.holdsPreRestore(named) {
		t.Fatalf("%d pre-restore Backups, the named one kept = %v; want the newest three and the named one", len(got), f.holdsPreRestore(named))
	}

	// The data changed, so the next read ends the offer, and the next retention
	// takes the Backup.
	f.mustNotOffer("after writes")
	f.refusedRestore(f.preRestores()[0].FileName())
	if got := f.preRestores(); len(got) != 3 || f.holdsPreRestore(named) {
		t.Errorf("%d pre-restore Backups, the named one kept = %v; want three without it", len(got), f.holdsPreRestore(named))
	}
}

// A Restore that commits replaces the record, and the Backup the record before it
// spared goes at once, not at the next Backup.
func TestARestoreStopsSparingTheEarlierOffersBackup(t *testing.T) {
	f := newFixture(t)
	f.restored()
	first := f.mustOffer("after a Restore").Name
	f.refusedRestore(first)
	f.refusedRestore(first)

	f.clock.Advance(time.Minute)
	in, err := f.svc.InspectStored(context.Background(), f.who(), first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := f.preRestores(); len(got) != 3 || f.holdsPreRestore(first) {
		t.Errorf("%d pre-restore Backups, the first kept = %v; want the newest three", len(got), f.holdsPreRestore(first))
	}
}

// A record that is there and cannot be read may name any of them, so retention
// removes no pre-restore Backup, and goes on with the other kinds.
func TestRetentionSparesEveryPreRestoreBackupWhileTheRecordCannotBeRead(t *testing.T) {
	f := newFixture(t)
	f.restored()
	named := f.mustOffer("after a Restore").Name
	// A directory under the record's name opens and cannot be read.
	if err := os.Remove(f.recordPath(f.hid)); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(f.recordPath(f.hid), 0o700); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		f.refusedRestore(named)
	}
	for range 5 {
		f.change(f.hid)
		f.clock.Advance(time.Minute)
		f.take(f.hid)
	}

	if err := f.svc.Store().Retain(f.hid, "", f.clock.Now()); err == nil {
		t.Error("retention did not say that it could not read the record")
	}
	if got := f.preRestores(); len(got) != 5 {
		t.Errorf("%d pre-restore Backups, want all five", len(got))
	}
	manual := 0
	for _, e := range f.backups(f.hid) {
		if e.Name.Kind == KindManual {
			manual++
		}
	}
	if manual != KindManual.Quota() {
		t.Errorf("%d manual Backups, want %d", manual, KindManual.Quota())
	}
}

// expiredTx is a transaction whose deadline passes during its last statement,
// which still answers: everything has run, and nothing can be committed, as
// database/sql has it once the context is done.
type expiredTx struct {
	txguard.Tx
	ctx context.Context
}

func (t expiredTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if strings.Contains(query, testutil.Marker("RestoreSumExpensesByMonth")) {
		<-ctx.Done()
		ctx = context.WithoutCancel(ctx)
	}
	return t.Tx.QueryContext(ctx, query, args...)
}

func (t expiredTx) Commit() error {
	if err := t.ctx.Err(); err != nil {
		_ = t.Rollback()
		return err
	}
	return t.Tx.Commit()
}

type expiringBeginner struct{ Beginner }

func (b expiringBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	// Begun on a context that outlives the deadline, so that the last statement
	// can still be answered.
	tx, err := b.Beginner.Begin(context.WithoutCancel(ctx))
	if err != nil {
		return nil, err
	}
	return expiredTx{Tx: tx, ctx: ctx}, nil
}

// A deadline that passes before the commit is a Restore that changed nothing, and
// the earlier offer stays.
func TestAPastDeadlineKeepsTheEarlierOffer(t *testing.T) {
	f := newFixture(t)
	f.restored()
	want := f.mustOffer("after a Restore")
	in, err := f.svc.InspectStored(context.Background(), f.who(), want.Name)
	if err != nil {
		t.Fatal(err)
	}
	before := f.everything()

	old := RestoreDeadline
	RestoreDeadline = time.Second
	t.Cleanup(func() { RestoreDeadline = old })
	beginner := f.svc.tx
	f.svc.tx = expiringBeginner{beginner}
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}
	f.svc.tx = beginner
	if f.everything() != before {
		t.Error("a Restore past its deadline changed rows")
	}
	if got := f.mustOffer("after a Restore past its deadline"); got != want {
		t.Errorf("offer = %+v, want %+v", got, want)
	}
}

// The race: a write lands after the undo checked the offer and before its
// transaction.
// failingCommitTx fails at the commit itself, after the record was removed.
type failingCommitTx struct{ txguard.Tx }

func (t failingCommitTx) Commit() error {
	_ = t.Rollback()
	return context.DeadlineExceeded
}

type failingCommitBeginner struct{ Beginner }

func (b failingCommitBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	tx, err := b.Beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return failingCommitTx{tx}, nil
}

func TestAnUndoWhoseCommitFailsIsUnavailableNotARetry(t *testing.T) {
	f := newFixture(t)
	f.restored()
	want := f.mustOffer("after a Restore")
	f.svc.tx = failingCommitBeginner{f.svc.tx}
	if _, err := f.svc.UndoRestore(context.Background(), f.who(), want.Name); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("an undo whose commit failed = %v, want ErrUndoUnavailable", err)
	}
	f.mustNotOffer("after the failed commit")
	if !f.holdsPreRestore(want.Name) {
		t.Error("the Backup to go back to is gone")
	}
}

func TestAWriteWhileAnUndoStartsRefusesItAndChangesNothing(t *testing.T) {
	f := newFixture(t)
	f.restored()
	var after string
	f.svc.afterPreRestore = func() {
		f.tdb.CreatePocket(t, f.hid, "Written in the gap")
		after = f.everything()
	}
	if _, err := f.undo(); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("undo = %v, want ErrUndoUnavailable", err)
	}
	if after == "" {
		t.Fatal("the hook never ran: the test proves nothing")
	}
	if f.everything() != after {
		t.Error("a refused undo changed rows")
	}
	f.svc.afterPreRestore = nil
	f.mustNotOffer("after the write")
}

// A write in the gap that is no change to what a Restore writes: the offer still
// holds, so the answer is the Restore's own "try again".
func TestAUserChangeWhileAnUndoStartsAsksForARetryAndKeepsTheOffer(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	f.svc.afterPreRestore = func() {
		f.exec(`UPDATE users SET appearance = 'dark' WHERE household_id = ?1`, f.hid)
	}
	if _, err := f.undo(); !errors.Is(err, ErrRetry) {
		t.Fatalf("undo = %v, want ErrRetry", err)
	}
	f.svc.afterPreRestore = nil
	f.mustOffer("after a retry")
	if _, err := f.undo(); err != nil {
		t.Fatalf("the retry: %v", err)
	}
	// Everything but the Member's appearance, changed in the gap, is as it was.
	if strings.ReplaceAll(f.everything(), "dark", "system") != got.before {
		t.Error("the retried undo did not give back the rows from before the Restore")
	}
}

// A Restore that is refused has changed nothing, so the offer of the one before
// it stays.
func TestARefusedRestoreKeepsTheEarlierOffer(t *testing.T) {
	f := newFixture(t)
	f.restored()
	want := f.mustOffer("after a Restore")
	in, err := f.svc.InspectStored(context.Background(), f.who(), want.Name)
	if err != nil {
		t.Fatal(err)
	}
	f.svc.afterPreRestore = func() {
		f.exec(`UPDATE users SET appearance = 'dark' WHERE household_id = ?1`, f.hid)
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}
	if got := f.mustOffer("after a refused Restore"); got != want {
		t.Errorf("offer = %+v, want %+v", got, want)
	}
}

// A record that cannot be written never fails the Restore, and no older offer is
// left standing for it.
func TestAFailedRecordWriteDoesNotFailTheRestoreAndLeavesNoOlderOffer(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	older := f.mustOffer("after a Restore")

	// The undo loads that Backup's rows, and restoring the same Backup again
	// loads the very same: the undo's record, left in place, would hold and name
	// the wrong Backup.
	in, err := f.svc.InspectStored(context.Background(), f.who(), older.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.undo(); err != nil {
		t.Fatal(err)
	}
	wrote := 0
	f.svc.store.writeRecordFile = func(string, string, func(io.Writer) error) error {
		wrote++
		return errors.New("the volume is full")
	}
	f.clock.Advance(time.Minute)
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
		t.Fatalf("a Restore whose record cannot be written: %v", err)
	}
	if wrote != 1 {
		t.Fatalf("the record was written %d times: the test proves nothing", wrote)
	}
	if f.everything() != got.before {
		t.Error("the Restore did not restore")
	}
	if f.hasRecord() {
		t.Error("an older record is left after the write failed")
	}
	f.mustNotOffer("after a failed record write")
}

// editedRecord is the record with edit made to its fields.
func editedRecord(t *testing.T, record string, edit func(map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(record), &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func (f *fixture) editRecord(edit func(map[string]any)) {
	f.t.Helper()
	if err := os.WriteFile(f.recordPath(f.hid), []byte(editedRecord(f.t, f.recordBytes(), edit)), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// A process that dies between the commit and the write must not leave the record
// of an earlier Restore to speak for this one.
func TestACrashAfterTheCommitLeavesNoOlderRecord(t *testing.T) {
	f := newFixture(t)
	f.restored()
	older := f.mustOffer("after a Restore")
	in, err := f.svc.InspectStored(context.Background(), f.who(), older.Name)
	if err != nil {
		t.Fatal(err)
	}
	died := false
	f.svc.afterCommit = func() { panic("the process dies here") }
	func() {
		defer func() { died = recover() != nil }()
		_, _ = f.svc.Restore(context.Background(), f.who(), in.Handle)
	}()
	if !died {
		t.Fatal("the hook never ran: the test proves nothing")
	}
	if f.hasRecord() {
		t.Error("the earlier Restore's record survived a Restore that committed")
	}
}

func TestACorruptOrForeignRecordIsNoOffer(t *testing.T) {
	for name, record := range map[string]func(f *fixture, good string) string{
		"garbage": func(*fixture, string) string { return "not json" },
		"empty":   func(*fixture, string) string { return "" },
		"another Household's Backup": func(f *fixture, good string) string {
			other := f.tdb.CreateHousehold(f.t, "Neighbour")
			f.tdb.CreateUser(f.t, other, "n@example.com", "N")
			f.tdb.CreatePocket(f.t, other, "Cash")
			g := &fixture{t: f.t, tdb: f.tdb, dir: f.dir, clock: f.clock, svc: f.svc, hid: other}
			taken := g.takeStored()
			name, ok := ParseName(taken.FileName())
			if !ok {
				f.t.Fatal("no name")
			}
			name.Kind = KindPreRestore
			if err := os.Rename(filepath.Join(f.dir, taken.FileName()), filepath.Join(f.dir, name.String())); err != nil {
				f.t.Fatal(err)
			}
			return strings.Replace(good, f.preRestores()[0].FileName(), name.String(), 1)
		},
		"a Backup that is not pre-restore": func(f *fixture, good string) string {
			i := slices.IndexFunc(f.backups(f.hid), func(e Entry) bool { return e.Name.Kind == KindManual })
			return strings.Replace(good, f.preRestores()[0].FileName(), f.backups(f.hid)[i].FileName(), 1)
		},
		"a path": func(f *fixture, good string) string {
			return strings.Replace(good, f.preRestores()[0].FileName(), "../"+f.preRestores()[0].FileName(), 1)
		},
		"no hash": func(_ *fixture, good string) string {
			return strings.Replace(good, `"loaded_hash"`, `"other"`, 1)
		},
		"a huge one": func(_ *fixture, good string) string { return good + strings.Repeat(" ", 1<<20) },
		"no Member ids": func(_ *fixture, good string) string {
			return strings.Replace(good, `"member_ids"`, `"other"`, 1)
		},
		"an empty list of Member ids": func(f *fixture, good string) string {
			return editedRecord(f.t, good, func(m map[string]any) { m["member_ids"] = []any{} })
		},
		"a Member id that is none": func(f *fixture, good string) string {
			return editedRecord(f.t, good, func(m map[string]any) { m["member_ids"] = []any{"alice"} })
		},
		"a Member id that is not canonical": func(f *fixture, good string) string {
			return editedRecord(f.t, good, func(m map[string]any) { m["member_ids"] = []any{"0192F0A0-0000-7000-8000-0000000000A1"} })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.restored()
			good, err := os.ReadFile(f.recordPath(f.hid))
			if err != nil {
				t.Fatal(err)
			}
			bad := record(f, string(good))
			if bad == string(good) {
				t.Fatal("the record is unchanged: the test proves nothing")
			}
			if err := os.WriteFile(f.recordPath(f.hid), []byte(bad), 0o600); err != nil {
				t.Fatal(err)
			}
			before := f.everything()
			if _, err := f.undo(); !errors.Is(err, ErrUndoUnavailable) {
				t.Errorf("undo = %v, want ErrUndoUnavailable", err)
			}
			f.mustNotOffer("with a bad record")
			if f.everything() != before {
				t.Error("the database changed")
			}
		})
	}
}

// A database that cannot be read says nothing about the offer: it is not offered
// this time, the record stays, and an undo is an error and not "unavailable".
func TestATransientReadFailureDoesNotEndTheOffer(t *testing.T) {
	f := newFixture(t)
	f.restored()
	beginner := f.svc.tx
	f.hookReads(func() error { return errors.New("the database is busy") })
	f.mustNotOffer("while the rows cannot be read")
	if !f.hasRecord() {
		t.Fatal("a read failure removed the record")
	}
	if _, err := f.undo(); err == nil || errors.Is(err, ErrUndoUnavailable) {
		t.Errorf("undo with an unreadable database = %v, want the server's own error", err)
	}
	f.svc.tx = beginner
	f.mustOffer("once the rows can be read")
}

// With no record there is nothing to compare, and no row is read.
func TestNoRecordReadsNoRow(t *testing.T) {
	f := newFixture(t)
	f.rich()
	reads := 0
	f.hookReads(func() error { reads++; return nil })
	f.mustNotOffer("with no record")
	if reads != 0 {
		t.Errorf("%d reads of the database with no record", reads)
	}
}

// A read that judged the old record must not remove the one a Restore wrote while
// it was reading the rows.
func TestAReadNeverRemovesARecordWrittenWhileItRead(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	f.exec(`UPDATE expenses SET amount = 10000 WHERE id = ?1`, got.r.live)
	written := false
	f.hookReads(func() error {
		if !written {
			written = true
			pre := f.preRestores()[0]
			if err := f.svc.store.writeLastRestore(f.hid, lastRestore{preRestore: pre.Name, loadedHash: strings.Repeat("a", 64), restoredAt: f.clock.Now()}); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	f.mustNotOffer("for the record that was judged")
	if !written {
		t.Fatal("the hook never ran: the test proves nothing")
	}
	if !f.hasRecord() {
		t.Error("the read removed the record written while it was reading")
	}
}

// The record is no Backup: no listing, retention or sweep takes it for one.
func TestTheRecordIsNotABackup(t *testing.T) {
	f := newFixture(t)
	f.restored()
	record := filepath.Base(f.recordPath(f.hid))
	if _, ok := ParseName(record); ok {
		t.Errorf("%s parses as a Backup's name", record)
	}
	for _, e := range f.backups(f.hid) {
		if e.FileName() == record {
			t.Error("the record is listed")
		}
	}
	for range 12 {
		f.change(f.hid)
		f.clock.Advance(time.Minute)
		f.take(f.hid)
	}
	f.svc.Store().SweepTemp()
	if !slices.Contains(f.files(), record) {
		t.Error("retention or the sweep removed the record")
	}
}

// ---- the undo names what it goes back to (U7) ---------------------------------

// A request repeated after a lost answer must not undo the undo.
func TestTheSameUndoTwiceIsRefusedTheSecondTime(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	shown := f.mustOffer("after a Restore").Name
	undo := func() (Entry, error) {
		return f.svc.UndoRestore(context.Background(), f.who(), shown)
	}

	pre, err := undo()
	if err != nil {
		t.Fatalf("undo: %v", err)
	}
	f.clock.Advance(time.Minute)
	files := f.files()
	if _, err := undo(); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("the same undo again = %v, want ErrUndoUnavailable", err)
	}
	if f.everything() != got.before {
		t.Error("the second request changed the rows the first left")
	}
	if !slices.Equal(f.files(), files) {
		t.Errorf("the second request wrote or removed a file: %v then %v", files, f.files())
	}
	if o := f.mustOffer("after a refused repeat"); o.Name != pre.FileName() {
		t.Errorf("offer = %s, want the undo's own %s", o.Name, pre.FileName())
	}
}

// Two Members confirming the one offer: one undo happens.
func TestOfTwoUndosOfOneOfferExactlyOneSucceeds(t *testing.T) {
	for range 5 {
		f := newFixture(t)
		got := f.restored()
		shown := f.mustOffer("after a Restore").Name
		errs := make(chan error, 2)
		start := make(chan struct{})
		for range 2 {
			go func() {
				<-start
				_, err := f.svc.UndoRestore(context.Background(), f.who(), shown)
				errs <- err
			}()
		}
		close(start)
		var won, refused int
		for range 2 {
			switch err := <-errs; {
			case err == nil:
				won++
			case errors.Is(err, ErrUndoUnavailable):
				refused++
			default:
				t.Fatalf("undo = %v", err)
			}
		}
		if won != 1 || refused != 1 {
			t.Fatalf("%d undos succeeded and %d were refused, want one of each", won, refused)
		}
		if f.everything() != got.before {
			t.Fatal("the rows are not those from before the Restore")
		}
		f.mustOffer("after one of two undos")
	}
}

// A confirmation of an offer shown before another Restore is for that other one.
func TestAnUndoShownBeforeAnotherRestoreIsRefused(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	shown := f.mustOffer("after a Restore").Name
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(f.takeStored()); err != nil {
		t.Fatal(err)
	}
	// Change nothing that a Restore writes, so only the name can refuse.
	current := f.mustOffer("after a second Restore")
	if current.Name == shown {
		t.Fatal("both offers name one Backup: the test proves nothing")
	}
	before := f.everything()
	if _, err := f.svc.UndoRestore(context.Background(), f.who(), shown); !errors.Is(err, ErrUndoUnavailable) {
		t.Fatalf("undo = %v, want ErrUndoUnavailable", err)
	}
	if f.everything() != before || before == got.before {
		t.Error("a refused undo changed rows")
	}
	if o := f.mustOffer("after a stale confirmation"); o != current {
		t.Errorf("offer = %+v, want %+v left as it was", o, current)
	}
}

// Any name that is not the offer's gets the one answer, and the record stays,
// even where the data has moved on: ending an offer is a read's work then.
func TestAnUndoOfAnotherNameLeavesTheRecord(t *testing.T) {
	for name, sent := range map[string]func(f *fixture) string{
		"any name": func(*fixture) string { return anyName },
		"another Household's": func(f *fixture) string {
			other := f.tdb.CreateHousehold(f.t, "Neighbour")
			f.tdb.CreateUser(f.t, other, "n@example.com", "N")
			f.tdb.CreatePocket(f.t, other, "Cash")
			g := &fixture{t: f.t, tdb: f.tdb, dir: f.dir, clock: f.clock, svc: f.svc, hid: other}
			return g.takeStored().FileName()
		},
		"another of the Household's own": func(f *fixture) string {
			i := slices.IndexFunc(f.backups(f.hid), func(e Entry) bool { return e.Name.Kind == KindManual })
			return f.backups(f.hid)[i].FileName()
		},
		"nothing": func(*fixture) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.restored()
			other := sent(f)
			f.change(f.hid)
			before := f.everything()
			if _, err := f.svc.UndoRestore(context.Background(), f.who(), other); !errors.Is(err, ErrUndoUnavailable) {
				t.Fatalf("undo = %v, want ErrUndoUnavailable", err)
			}
			if f.everything() != before {
				t.Error("the database changed")
			}
			if !f.hasRecord() {
				t.Error("a request for another Backup removed the record")
			}
		})
	}
}

// ---- the handler -------------------------------------------------------------

func TestUndoRestoreAnswers(t *testing.T) {
	f := newFixture(t)
	got := f.restored()
	ctx := auth.WithUser(context.Background(), db.User{ID: f.userID(), HouseholdID: f.hid})
	verified := fakeVerifier{auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordVerified}}
	undo := func(v fakeVerifier) api.UndoRestoreResponseObject {
		t.Helper()
		resp, err := NewHandlers(f.svc, v, noRenewal{}).UndoRestore(ctx, api.UndoRestoreRequestObject{
			Body: &api.UndoRestoreJSONRequestBody{Name: f.named(), CurrentPassword: "whatever"},
		})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	list := func() api.BackupList {
		t.Helper()
		resp, err := NewHandlers(f.svc, verified, noRenewal{}).ListBackups(ctx, api.ListBackupsRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		out, ok := resp.(api.ListBackups200JSONResponse)
		if !ok {
			t.Fatalf("list = %T", resp)
		}
		return api.BackupList(out)
	}

	l := list()
	if l.Undo == nil || l.Undo.Name != f.preRestores()[0].FileName() || !l.Undo.RestoredAt.Equal(testNow.Add(time.Minute).Truncate(time.Second)) {
		t.Fatalf("list's undo = %+v", l.Undo)
	}

	for name, result := range map[string]auth.CurrentPasswordResult{
		"wrong":       {Outcome: auth.CurrentPasswordWrong},
		"throttled":   {Outcome: auth.CurrentPasswordThrottled, RetryAfter: 3},
		"unavailable": {Outcome: auth.CurrentPasswordUnavailable},
	} {
		resp := undo(fakeVerifier{result})
		var ok bool
		switch name {
		case "wrong":
			var r api.UndoRestore403JSONResponse
			r, ok = resp.(api.UndoRestore403JSONResponse)
			ok = ok && r.Code == api.INVALIDCURRENTPASSWORD
		case "throttled":
			_, ok = resp.(api.UndoRestore429JSONResponse)
		case "unavailable":
			_, ok = resp.(api.UndoRestore500JSONResponse)
		}
		if !ok {
			t.Errorf("answer to a %s password = %T", name, resp)
		}
		if f.everything() != got.loaded || len(f.preRestores()) != 1 {
			t.Fatalf("a %s password changed something", name)
		}
	}

	if resp := undo(verified); fmt.Sprintf("%T", resp) != "api.UndoRestore200JSONResponse" {
		t.Fatalf("undo = %T", resp)
	}
	if f.everything() != got.before {
		t.Error("the undo did not give back the rows")
	}

	f.change(f.hid)
	resp := undo(verified)
	conflict, ok := resp.(api.UndoRestore409JSONResponse)
	if !ok || conflict.Code != api.RESTOREUNDOUNAVAILABLE || conflict.Args != nil {
		t.Errorf("undo after a change = %T %+v, want 409 RESTORE_UNDO_UNAVAILABLE", resp, resp)
	}
	if l := list(); l.Undo != nil {
		t.Errorf("list still offers %+v", l.Undo)
	}
}
