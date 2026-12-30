package backup

import (
	"bytes"
	"context"
	"errors"
	"net/http"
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

// clashingUpload stages, for the Member, a file of the Household's own rows in
// which one Expense carries an id another Household holds, and returns its handle.
func (f *fixture) clashingUpload(taken uuid.UUID) string {
	f.t.Helper()
	file := f.fileOfHousehold()
	file.Expenses[0].ID = taken.String()
	refresh(file)
	in, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(encodeGz(f.t, file)))
	if err != nil {
		f.t.Fatalf("inspect: %v (the clash is the transaction's to find)", err)
	}
	return in.Handle
}

// Refused Restores must not push out the copy that undoes a successful one: the
// newest three pre-restore Backups are kept, and a confirm that goes no further
// than the pre-restore Backup writes one each try unless the newest already holds
// the live state (the full digest, not the name's twelve).
func TestRefusedConfirmsDoNotEvictTheUndoCopy(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	backup := f.takeStored()
	f.exec(`UPDATE expenses SET description = 'edited since' WHERE id = ?1`, r.live)
	f.tdb.CreatePocket(t, f.hid, "New since")
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreateUser(t, other, "c@example.com", "C")
	otherPocket := f.tdb.CreatePocket(t, other, "Other cash")
	taken := f.tdb.CreateExpense(t, other, otherPocket, testutil.ExpenseOpts{})
	edited := f.everything()

	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	pre := f.preRestores()
	if len(pre) != 1 {
		t.Fatalf("%d pre-restore Backups after a Restore, want 1", len(pre))
	}
	undo := pre[0]

	for i := range 4 {
		f.clock.Advance(time.Minute)
		handle := f.clashingUpload(taken)
		if _, err := f.svc.Restore(context.Background(), f.who(), handle); !errors.Is(err, ErrIDClash) {
			t.Fatalf("confirm %d = %v, want ErrIDClash", i, err)
		}
	}

	var names []string
	for _, e := range f.preRestores() {
		names = append(names, e.FileName())
	}
	if !contains(names, undo.FileName()) {
		t.Fatalf("the Backup that undoes the Restore is gone after four refused confirms: %v", names)
	}
	if len(names) != 2 {
		t.Errorf("%d pre-restore Backups, want 2: the undo copy and one of the state the refused confirms found", len(names))
	}
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(undo); err != nil {
		t.Fatalf("restoring the undo copy: %v", err)
	}
	if f.everything() != edited {
		t.Error("the undo copy does not give back the state before the Restore")
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// A pre-restore Backup is reused only when it holds the live rows entirely: the
// name's twelve digits matching is not enough.
func TestAPreRestoreBackupIsReusedOnlyForTheSameFullDigest(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	pre := f.preRestores()
	if len(pre) != 1 {
		t.Fatalf("%d pre-restore Backups, want 1", len(pre))
	}
	hash := f.hash(f.hid)

	// A different state: not reused.
	if _, ok, _ := f.svc.newestPreRestoreHolding(context.Background(), f.hid, hash); ok {
		t.Fatal("a pre-restore Backup of the state before the Restore was taken for the state after it")
	}
	// The same twelve digits and a different rest: not reused.
	pre = f.preRestores()
	forged := pre[0].Name.Hash12 + strings.Repeat("0", 52)
	if _, ok, _ := f.svc.newestPreRestoreHolding(context.Background(), f.hid, forged); ok {
		t.Error("a name's twelve digits stood for the whole digest")
	}
	// The exact state it holds: reused.
	held := f.decodeBackup(pre[0])
	full, err := held.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := f.svc.newestPreRestoreHolding(context.Background(), f.hid, full); !ok || got.FileName() != pre[0].FileName() {
		t.Errorf("the newest pre-restore Backup is not reused for the state it holds: %v, %v", got.FileName(), ok)
	}
}

// The full-digest re-check runs on the write transaction, after it begins and
// before the first delete (G4): every one of the eight reads is seen by that
// transaction first. A re-check moved to a pool read before Begin is seen by no
// transaction, and this fails.
func TestTheRecheckRunsInsideTheWriteTransactionBeforeTheFirstDelete(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.change(f.hid)

	seen := map[txguard.Tx][]string{}
	var wipedAfter []string
	var wipes int
	f.svc = f.serviceWithHooks(func(raw txguard.Tx, query string, _ []any) {
		name := statementName(query)
		if name == "RestoreWipeExpenses" {
			wipes++
			wipedAfter = append([]string(nil), seen[raw]...)
		}
		seen[raw] = append(seen[raw], name)
	})
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	if wipes != 1 {
		t.Fatalf("the first delete ran %d times", wipes)
	}
	for _, read := range []string{
		"BackupHousehold", "BackupUsers", "BackupPockets", "BackupCategories",
		"BackupBudgets", "BackupMonthlyBudgets", "BackupAllocations", "BackupExpenses",
	} {
		if !contains(wipedAfter, read) {
			t.Errorf("%s was not read by the write transaction before the first delete: it saw %v", read, wipedAfter)
		}
	}
	if len(wipedAfter) != 8 {
		t.Errorf("the write transaction ran %d statements before the first delete, want only the eight reads: %v", len(wipedAfter), wipedAfter)
	}
}

// statementName is the sqlc name in a statement's first line.
func statementName(query string) string {
	first, _, _ := strings.Cut(query, "\n")
	first = strings.TrimPrefix(first, "-- name: ")
	name, _, _ := strings.Cut(first, " ")
	return name
}

// householdRows is every row a Household has, in the tables a Restore touches or
// must leave alone, as text.
func (f *fixture) householdRows(hid uuid.UUID) string {
	f.t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT * FROM households WHERE id = ?1`,
		`SELECT * FROM users WHERE household_id = ?1 ORDER BY id`,
		`SELECT * FROM pockets WHERE household_id = ?1 ORDER BY id`,
		`SELECT * FROM categories WHERE household_id = ?1 ORDER BY id`,
		`SELECT * FROM budgets WHERE household_id = ?1 ORDER BY year_month`,
		`SELECT * FROM monthly_budgets WHERE household_id = ?1 ORDER BY year_month`,
		`SELECT * FROM allocations WHERE household_id = ?1 ORDER BY year_month, category_id`,
		`SELECT * FROM expenses WHERE household_id = ?1 ORDER BY id`,
	} {
		b.WriteString(q + "\n" + f.dump(q, hid))
	}
	return b.String()
}

// A successful Restore, with a second Household whose six tables are all
// populated, changes none of that Household's rows, and its totals proof, which
// counts and sums by household_id, matches only this Household's.
func TestARestoreLeavesAnotherPopulatedHouseholdByteIdentical(t *testing.T) {
	f := newFixture(t)
	other := f.tdb.CreateHousehold(t, "Neighbour")
	f.tdb.CreateUser(t, other, "n1@example.com", "N")
	f.tdb.CreatePocket(t, other, "Cash")
	g := &fixture{t: t, tdb: f.tdb, dir: f.dir, clock: f.clock, svc: f.svc, hid: other}
	g.richWith("n2@example.com")
	neighbour := f.householdRows(other)
	for _, table := range []string{"pockets", "categories", "budgets", "monthly_budgets", "allocations", "expenses"} {
		if !strings.Contains(neighbour, "SELECT * FROM "+table) || f.dump(`SELECT * FROM `+table+` WHERE household_id = ?1`, other) == "" {
			t.Fatalf("the neighbour has no %s: the test proves nothing", table)
		}
	}

	r := f.rich()
	backup := f.takeStored()
	own := f.householdRows(f.hid)
	f.exec(`UPDATE expenses SET amount = 999990000 WHERE id = ?1`, r.live)
	f.exec(`UPDATE monthly_budgets SET monthly_budget = 1 WHERE household_id = ?1`, f.hid)
	f.tdb.CreateExpense(t, f.hid, r.pocket, testutil.ExpenseOpts{})

	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatalf("Restore: %v (a totals proof that counted the neighbour's rows would be a mismatch)", err)
	}
	if got := f.householdRows(f.hid); got != own {
		t.Error("the Household's rows are not the Backup's")
	}
	if got := f.householdRows(other); got != neighbour {
		t.Error("a Restore changed another Household's rows")
	}
}

// ---- the handler's password branches ----------------------------------------

type fakeVerifier struct{ result auth.CurrentPasswordResult }

func (v fakeVerifier) VerifyCurrentPassword(context.Context, string, string, uuid.UUID, string) auth.CurrentPasswordResult {
	return v.result
}

// noRenewal is a SessionRenewer for a handler test with no session to renew.
type noRenewal struct{}

func (noRenewal) RenewSession(context.Context, uuid.UUID, string) (*http.Cookie, error) {
	return &http.Cookie{Name: auth.SessionCookieName, Value: "renewed"}, nil
}

// A wrong, throttled or unavailable password stops the Restore before it writes
// anything: no pre-restore Backup is on disk, and the staged handle is intact for
// the next, right, try.
func TestARestoreWithoutAVerifiedPasswordWritesNothingAndKeepsTheHandle(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.change(f.hid)
	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithUser(context.Background(), db.User{ID: f.userID(), HouseholdID: f.hid})
	before := f.everything()
	body := &api.RestoreBackupJSONRequestBody{Handle: in.Handle, CurrentPassword: "whatever"}

	for name, tc := range map[string]struct {
		result auth.CurrentPasswordResult
		check  func(api.RestoreBackupResponseObject) bool
	}{
		"wrong": {auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordWrong}, func(r api.RestoreBackupResponseObject) bool {
			_, ok := r.(api.RestoreBackup403JSONResponse)
			return ok
		}},
		"throttled": {auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordThrottled, RetryAfter: 3}, func(r api.RestoreBackupResponseObject) bool {
			got, ok := r.(api.RestoreBackup429JSONResponse)
			return ok && got.Headers.RetryAfter != nil && *got.Headers.RetryAfter == 3
		}},
		"unavailable": {auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordUnavailable}, func(r api.RestoreBackupResponseObject) bool {
			_, ok := r.(api.RestoreBackup500JSONResponse)
			return ok
		}},
	} {
		t.Run(name, func(t *testing.T) {
			h := NewHandlers(f.svc, fakeVerifier{tc.result}, noRenewal{})
			resp, err := h.RestoreBackup(ctx, api.RestoreBackupRequestObject{Body: body})
			if err != nil {
				t.Fatal(err)
			}
			if !tc.check(resp) {
				t.Fatalf("answer = %T, not the one for a %s password", resp, name)
			}
			if got := f.preRestores(); len(got) != 0 {
				t.Errorf("%d pre-restore Backups were written before the password was verified", len(got))
			}
			if got := f.stagingFiles(); len(got) != 1 {
				t.Errorf("staging files = %v, want the handle's file intact", got)
			}
			if f.everything() != before {
				t.Error("the database changed")
			}
		})
	}

	// The handle still works, with the password verified.
	h := NewHandlers(f.svc, fakeVerifier{auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordVerified}}, noRenewal{})
	resp, err := h.RestoreBackup(ctx, api.RestoreBackupRequestObject{Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(api.RestoreBackup200JSONResponse); !ok {
		t.Fatalf("answer = %T, want a 200 for the same handle after the failures", resp)
	}
	if got := f.preRestores(); len(got) != 1 {
		t.Errorf("%d pre-restore Backups after the Restore, want 1", len(got))
	}
}
