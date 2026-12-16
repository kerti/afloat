package expense_test

import (
	"context"
	"database/sql"
	"fmt"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The put-back of an Expense is the third writer of the recipe in
// race_integration_test.go (#140 X11): it brings back a row that references a
// Pocket and a Category, so in one write transaction it reads that both are
// live, and then writes.
//
// What is and is not provable, said plainly. The shipped guards (POCKET_IN_USE,
// CATEGORY_IN_USE) count Expenses live AND deleted (R11: the bin never empties,
// and there is "no live-only count"), so a Pocket or Category an Expense in the
// bin references can never be deleted, and a put-back can never meet one that is.
// Against the shipped guards the transaction therefore changes what waits, never
// what is stored, and the first test proves exactly that: the race, nothing
// wrong at the end, the guard answering as it does whichever came first.
//
// The transaction is a belt for the day a guard counts live rows only. The last
// tests make that day today, in the test only: a delete written here as the
// live-only recipe (one write transaction: count LIVE referencing Expenses, then
// write), raced against the real put-back. With the transactions the data is
// right (one of them refuses); without them it is wrong, a live Expense on a
// deleted Pocket or Category. That is the red proof, kept.

// putBackGuard is one referenced row a put-back reads.
type putBackGuard struct {
	name string
	// shipped is the guard the delete of this row carries (race_integration_test).
	shipped guard
	// table and column say where the live-only delete counts.
	table, column string
	// target is the row's id in the world.
	target func(w world) uuid.UUID
	// refusal is the status the shipped delete answers while the Expense exists.
	refusal string
}

var putBackGuards = []putBackGuard{
	{name: "pocket", shipped: guards[0], table: "pockets", column: "pocket_id", target: func(w world) uuid.UUID { return w.pocket }, refusal: "POCKET_IN_USE"},
	{name: "category", shipped: guards[1], table: "categories", column: "category_id", target: func(w world) uuid.UUID { return w.category }, refusal: "CATEGORY_IN_USE"},
}

// binWorld is a world with one deleted Expense on its Pocket and Category.
type binWorld struct {
	world
	expense uuid.UUID
}

func newBinWorld(t *testing.T, beginner func(*testutil.TestDB) testutil.HookBeginner) binWorld {
	t.Helper()
	w := newWorld(t, beginner)
	id := w.tdb.CreateExpense(t, w.household, w.pocket, testutil.ExpenseOpts{Category: w.category, Deleted: true})
	return binWorld{world: w, expense: id}
}

func (w binWorld) putBack(t *testing.T) string {
	t.Helper()
	resp, err := w.expenses.PutBackExpense(w.ctx, api.PutBackExpenseRequestObject{Id: w.expense})
	if err != nil {
		t.Errorf("PutBackExpense returned an error: %v", err)
	}
	return status(resp)
}

// wrong says what is wrong with the data: a LIVE Expense on a deleted Pocket or
// Category. (A deleted one on a deleted Pocket is what the shipped guards
// forbid and the existing tests check.)
func (w binWorld) wrong(t *testing.T) string {
	t.Helper()
	if n := scalarInt(t, w.world, `SELECT count(*) FROM expenses e JOIN pockets p ON p.id = e.pocket_id WHERE e.deleted_at IS NULL AND p.deleted_at IS NOT NULL`); n > 0 {
		return fmt.Sprintf("%d live Expense(s) on a deleted Pocket", n)
	}
	if n := scalarInt(t, w.world, `SELECT count(*) FROM expenses e JOIN categories c ON c.id = e.category_id WHERE e.deleted_at IS NULL AND c.deleted_at IS NOT NULL`); n > 0 {
		return fmt.Sprintf("%d live Expense(s) on a deleted Category", n)
	}
	return ""
}

type putBackResult struct {
	putBack, removal string
	violation        string
}

// ---- against the shipped guards ----------------------------------------------------

// A put-back and the delete of the Pocket or Category it references, raced: the
// delete answers *_IN_USE whichever came first (the Expense in the bin counts,
// put back or not), the put-back answers 200, and nothing is wrong.
func TestAPutBackRacingTheGuardedDeleteIsSeenByItEitherWay(t *testing.T) {
	for _, rg := range putBackGuards {
		t.Run(rg.name, func(t *testing.T) {
			for round := range 2 {
				m := testutil.NewMeet(2)
				w := newBinWorld(t, func(tdb *testutil.TestDB) testutil.HookBeginner { return raceBeginner(tdb, m, false) })
				answers := race(2, func(i int) string {
					if i == 0 {
						return w.putBack(t)
					}
					return rg.shipped.remove(t, w.world)
				})
				if answers[0] != "200" || answers[1] != rg.refusal {
					t.Errorf("round %d: put back %s, delete %s; want 200 and %s", round, answers[0], answers[1], rg.refusal)
				}
				if v := w.wrong(t); v != "" {
					t.Error(v)
				}
			}
		})
	}
}

// ---- the belt: against a delete that counts live Expenses only ---------------------

// liveOnlyDelete is the guard R11 rules out, written the way the recipe writes a
// guard: in one write transaction, count the LIVE Expenses that reference the row,
// and write. onCount runs after the count and before the write. With unserialised
// there is no transaction: the statements autocommit one by one.
func liveOnlyDelete(t *testing.T, w binWorld, rg putBackGuard, onCount func(), unserialised bool) string {
	t.Helper()
	ctx := context.Background()
	type runner interface {
		ExecContext(context.Context, string, ...any) (sql.Result, error)
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
	var x runner = w.tdb.DB
	commit := func() error { return nil }
	if !unserialised {
		tx, err := w.tdb.Pool.Begin(ctx)
		if err != nil {
			t.Errorf("begin: %v", err)
			return "begin failed"
		}
		defer func() { _ = tx.Rollback() }()
		x, commit = tx, tx.Commit
	}
	id := rg.target(w.world)
	var live int
	if err := x.QueryRowContext(ctx, fmt.Sprintf(`SELECT count(*) FROM expenses WHERE %s = ?1 AND deleted_at IS NULL`, rg.column), id).Scan(&live); err != nil {
		t.Errorf("count: %v", err)
		return "count failed"
	}
	if live > 0 {
		return "IN_USE"
	}
	if onCount != nil {
		onCount()
	}
	if _, err := x.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, rg.table), id); err != nil {
		t.Errorf("write: %v", err)
		return "write failed"
	}
	if err := commit(); err != nil {
		t.Errorf("commit: %v", err)
		return "commit failed"
	}
	return "204"
}

// raceTheBelt runs the real put-back against the live-only delete, each held at
// its write until the other has reached its own.
func (rg putBackGuard) raceTheBelt(t *testing.T, unserialised bool) (binWorld, putBackResult) {
	t.Helper()
	m := testutil.NewMeet(2)
	w := newBinWorld(t, func(tdb *testutil.TestDB) testutil.HookBeginner { return raceBeginner(tdb, m, unserialised) })
	answers := race(2, func(i int) string {
		if i == 0 {
			return w.putBack(t)
		}
		return liveOnlyDelete(t, w, rg, m.Arrive, unserialised)
	})
	return w, putBackResult{putBack: answers[0], removal: answers[1], violation: w.wrong(t)}
}

// One writer at a time: whichever comes first, the other sees it. The put-back
// first, and the delete counts the Expense it brought back and refuses; the
// delete first, and the put-back finds the row deleted and refuses (500, nothing
// written). Never a live Expense on a deleted row.
func TestThePutBackTransactionMakesALiveOnlyDeleteAndThePutBackSeeEachOther(t *testing.T) {
	for _, rg := range putBackGuards {
		t.Run(rg.name, func(t *testing.T) {
			for round := range 2 {
				w, got := rg.raceTheBelt(t, false)
				if got.violation != "" {
					t.Errorf("round %d: %s", round, got.violation)
				}
				putBackFirst := got.putBack == "200" && got.removal == "IN_USE"
				deleteFirst := got.putBack == "500" && got.removal == "204"
				if !putBackFirst && !deleteFirst {
					t.Errorf("round %d: put back %s, delete %s; want (200, IN_USE) or (500, 204)", round, got.putBack, got.removal)
				}
				if live := scalarInt(t, w.world, `SELECT count(*) FROM expenses WHERE deleted_at IS NULL`); (live == 1) != putBackFirst {
					t.Errorf("round %d: %d live Expenses after put-back %s, delete %s", round, live, got.putBack, got.removal)
				}
			}
		})
	}
}

// The red proof, kept: the same race without the transactions leaves a live
// Expense on a deleted Pocket or Category. If it ever stops failing, the
// transaction is no longer what keeps a put-back from resurrecting a reference, and
// the put-back needs a rethink, not a quiet deletion.
func TestWithoutATransactionAPutBackResurrectsAReferenceToADeletedRow(t *testing.T) {
	for _, rg := range putBackGuards {
		t.Run(rg.name, func(t *testing.T) {
			_, got := rg.raceTheBelt(t, true)
			if got.violation == "" {
				t.Errorf("put back %s, delete %s: nothing is wrong, so the transaction is not what the belt relies on", got.putBack, got.removal)
			}
		})
	}
}
