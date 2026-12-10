package expense_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/category"
	"github.com/kerti/afloat/backend/internal/expense"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/pocket"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// The three guards (POCKET_IN_USE, CATEGORY_IN_USE, CURRENCY_LOCKED) are one
// recipe under ADR 0006: the guarded write and every Expense write that names
// the protected row are each ONE write transaction (BEGIN IMMEDIATE takes the
// one writer's lock), which reads whether the row is live or whether an Expense
// exists, and then writes. Nothing can commit between the read and the write, so
// one of the two comes first and the other sees it.
//
// Each guard is proven here two ways. Sequentially, in both orders, for the
// answer each side gives. And raced: both writers are held, by a Beginner
// wrapper, at their write statement (after their read) until the other has
// reached its own, or 500ms pass. Where the transactions are serialised the
// second cannot begin, the wait times out, and the data is right whichever came
// first. The red proof, kept beside it, is the same race with the transactions
// taken off (every statement autocommits), which leaves a deleted Pocket or
// Category referenced by an Expense, or an Expense in a currency the Household
// no longer has.
//
// An edit that re-points an Expense (PATCH /expenses/{id}) is the second writer
// of the recipe, and every test below that is about "the Expense side" runs for
// both. The currency guard is not among the edit's: an edit never names a
// currency, and the Expense it edits already pins it.

// writeStatements are the writes the race tests hold their transactions at,
// each after its own read.
var writeStatements = []string{
	createQuery, updateQuery, "RestoreExpense", "SoftDeletePocket", "SoftDeleteCategory", "UpdateHousehold",
}

// raceBeginner begins every handler's transactions. At a write statement each
// arrives at m and waits for the other. With unserialised no transaction is
// begun: every statement is its own autocommitted statement.
func raceBeginner(tdb *testutil.TestDB, m *testutil.Meet, unserialised bool) testutil.HookBeginner {
	return testutil.HookBeginner{Inner: tdb.Pool, Raw: tdb.DB, Unserialised: unserialised, Tx: testutil.HookTx{
		Before: func(_ txguard.Tx, query string, _ []any) {
			if m == nil {
				return
			}
			for _, name := range writeStatements {
				if strings.Contains(query, marker(name)) {
					m.Arrive()
					return
				}
			}
		},
	}}
}

// world is a Household with a Pocket and a Category to guard, a Pocket to keep
// (so the guarded one is never the last), and every handler a guard involves, on
// one Beginner.
type world struct {
	tdb       *testutil.TestDB
	household uuid.UUID
	pocket    uuid.UUID
	keeper    uuid.UUID
	category  uuid.UUID
	ctx       context.Context
	// stored is a live, uncategorised Expense on the keeper Pocket, for the
	// writers that edit one; invalid for a world built with newWorld.
	stored     uuid.UUID
	expenses   *expense.Handlers
	pockets    *pocket.Handlers
	categories *category.Handlers
	households *household.Handlers
}

// newWorld builds the handlers on the Beginner beginner makes of the database.
func newWorld(t *testing.T, beginner func(*testutil.TestDB) testutil.HookBeginner) world {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	f := fixture{tdb: tdb}
	hh := tdb.CreateHousehold(t, "Home")
	w := world{
		tdb:       tdb,
		household: hh,
		pocket:    tdb.CreatePocket(t, hh, "Cash"),
		keeper:    tdb.CreatePocket(t, hh, "Keeper"),
		category:  tdb.CreateCategory(t, hh, "Food", "daily"),
		ctx:       f.userIn(t, hh, "a@example.com"),
	}
	now := func() time.Time { return wednesday }
	b := beginner(tdb)
	w.expenses = expense.New(expense.Deps{Querier: tdb.Queries, Beginner: b, Now: now})
	w.pockets = pocket.New(pocket.Deps{Querier: tdb.Queries, Beginner: b})
	w.categories = category.New(category.Deps{Querier: tdb.Queries, Beginner: b, Now: now})
	w.households = household.New(household.Deps{Querier: tdb.Queries, Beginner: b})
	return w
}

// newWorldFor is newWorld with what the writer needs to exist beforehand.
func newWorldFor(t *testing.T, wr writer, beginner func(*testutil.TestDB) testutil.HookBeginner) world {
	t.Helper()
	w := newWorld(t, beginner)
	if wr.edits {
		w.stored = w.tdb.CreateExpense(t, w.household, w.keeper, testutil.ExpenseOpts{})
	}
	return w
}

// edit sends a PATCH of the Expense and answers its status.
func (w world) edit(t *testing.T, id uuid.UUID, req api.UpdateExpenseRequest) string {
	t.Helper()
	resp, err := w.expenses.UpdateExpense(w.ctx, api.UpdateExpenseRequestObject{Id: id, Body: &req})
	if err != nil {
		t.Errorf("UpdateExpense returned an error: %v", err)
	}
	return status(resp)
}

// writer is an Expense write that names the protected row: a create, or an edit
// that re-points an Expense at it.
type writer struct {
	name string
	// ok is the status it answers when it lands.
	ok string
	// edits says it needs an existing Expense (world.stored).
	edits bool
	// run sends it, against the guard's protected row.
	run func(t *testing.T, w world, g guard) string
	// applies says whether the guard has this writer at all.
	applies func(g guard) bool
}

var (
	creator = writer{
		name: "create", ok: "201",
		run:     func(t *testing.T, w world, g guard) string { return w.create(t, g.create(w)) },
		applies: func(guard) bool { return true },
	}
	editor = writer{
		name: "edit", ok: "200", edits: true,
		run:     func(t *testing.T, w world, g guard) string { return w.edit(t, w.stored, g.edit(w)) },
		applies: func(g guard) bool { return g.edit != nil },
	}
	writers = []writer{creator, editor}
)

func (w world) create(t *testing.T, req api.CreateExpenseRequest) string {
	t.Helper()
	resp, err := w.expenses.CreateExpense(w.ctx, api.CreateExpenseRequestObject{Body: &req})
	if err != nil {
		t.Errorf("CreateExpense returned an error: %v", err)
	}
	return status(resp)
}

// guard is one protected row: what an Expense create names, the write that is
// guarded, and what must be true when both are done.
type guard struct {
	name string
	// create is the request that names the protected row.
	create func(w world) api.CreateExpenseRequest
	// edit is the PATCH of world.stored that re-points it at the protected row,
	// or nil when the guard is not one an edit can race.
	edit func(w world) api.UpdateExpenseRequest
	// remove runs the guarded write and answers its status.
	remove func(t *testing.T, w world) string
	// violated says what is wrong with the data, or "" when it is right.
	violated func(t *testing.T, w world) string
	// What each order must answer; "201" stands for whatever the writer answers
	// when it lands.
	createFirst  outcome // the Expense write got there first
	removalFirst outcome // the guarded write got there first
}

type outcome struct{ create, removal string }

// asWrittenBy is the outcome as the writer answers it.
func (o outcome) asWrittenBy(wr writer) outcome {
	if o.create == "201" {
		o.create = wr.ok
	}
	return o
}

func scalarInt(t *testing.T, w world, sql string) int {
	t.Helper()
	var n int
	if err := w.tdb.Pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s\n-> %v", sql, err)
	}
	return n
}

func removalStatus(resp any) string {
	switch r := resp.(type) {
	case api.DeletePocket204Response, api.DeleteCategory204Response:
		return "204"
	case api.DeletePocket409JSONResponse:
		return string(r.Code)
	case api.DeletePocket404JSONResponse, api.DeleteCategory404JSONResponse:
		return "404"
	case api.DeleteCategory409JSONResponse:
		return string(r.Code)
	case api.UpdateHousehold200JSONResponse:
		return "200"
	case api.UpdateHousehold409JSONResponse:
		return string(r.Code)
	default:
		return fmt.Sprintf("unexpected %T", resp)
	}
}

var guards = []guard{
	{
		name: "POCKET_IN_USE",
		create: func(w world) api.CreateExpenseRequest {
			return api.CreateExpenseRequest{Id: uuid.Must(uuid.NewV7()), Amount: "25000", PocketId: w.pocket}
		},
		edit: func(w world) api.UpdateExpenseRequest {
			return api.UpdateExpenseRequest{PocketId: idPtr(w.pocket)}
		},
		remove: func(t *testing.T, w world) string {
			resp, err := w.pockets.DeletePocket(w.ctx, api.DeletePocketRequestObject{Id: w.pocket})
			if err != nil {
				t.Errorf("DeletePocket: %v", err)
			}
			return removalStatus(resp)
		},
		violated: func(t *testing.T, w world) string {
			if n := scalarInt(t, w, `SELECT count(*) FROM expenses e JOIN pockets p ON p.id = e.pocket_id WHERE p.deleted_at IS NOT NULL`); n > 0 {
				return fmt.Sprintf("%d Expense(s) reference a deleted Pocket", n)
			}
			return ""
		},
		createFirst:  outcome{create: "201", removal: "POCKET_IN_USE"},
		removalFirst: outcome{create: "VALIDATION pocket_id invalid", removal: "204"},
	},
	{
		name: "CATEGORY_IN_USE",
		create: func(w world) api.CreateExpenseRequest {
			c := uuid.UUID(w.category)
			return api.CreateExpenseRequest{Id: uuid.Must(uuid.NewV7()), Amount: "25000", PocketId: w.pocket, CategoryId: &c}
		},
		edit: func(w world) api.UpdateExpenseRequest {
			return api.UpdateExpenseRequest{CategoryId: valueOf(uuid.UUID(w.category))}
		},
		remove: func(t *testing.T, w world) string {
			resp, err := w.categories.DeleteCategory(w.ctx, api.DeleteCategoryRequestObject{Id: w.category})
			if err != nil {
				t.Errorf("DeleteCategory: %v", err)
			}
			return removalStatus(resp)
		},
		violated: func(t *testing.T, w world) string {
			if n := scalarInt(t, w, `SELECT count(*) FROM expenses e JOIN categories c ON c.id = e.category_id WHERE c.deleted_at IS NOT NULL`); n > 0 {
				return fmt.Sprintf("%d Expense(s) reference a deleted Category", n)
			}
			return ""
		},
		createFirst:  outcome{create: "201", removal: "CATEGORY_IN_USE"},
		removalFirst: outcome{create: "VALIDATION category_id invalid", removal: "204"},
	},
	{
		name: "CURRENCY_LOCKED",
		create: func(w world) api.CreateExpenseRequest {
			return api.CreateExpenseRequest{Id: uuid.Must(uuid.NewV7()), Amount: "25000", PocketId: w.pocket}
		},
		remove: func(t *testing.T, w world) string {
			resp, err := w.households.UpdateHousehold(w.ctx, api.UpdateHouseholdRequestObject{
				Body: &api.UpdateHouseholdRequest{ReportingCurrency: ptr("USD")},
			})
			if err != nil {
				t.Errorf("UpdateHousehold: %v", err)
			}
			return removalStatus(resp)
		},
		violated: func(t *testing.T, w world) string {
			if n := scalarInt(t, w, `SELECT count(*) FROM expenses e JOIN households h ON h.id = e.household_id WHERE e.currency <> h.reporting_currency`); n > 0 {
				return fmt.Sprintf("%d Expense(s) in a currency the Household no longer has", n)
			}
			return ""
		},
		createFirst:  outcome{create: "201", removal: "CURRENCY_LOCKED"},
		removalFirst: outcome{create: "201", removal: "200"},
	},
}

// result is what one run did.
type result struct {
	create, removal string
	violation       string
}

// order runs the Expense write and then the guarded write, or the other way
// round, each to its end, and says what each answered and whether the data is
// right.
func (g guard) order(t *testing.T, wr writer, createFirst bool) result {
	t.Helper()
	w := newWorldFor(t, wr, func(tdb *testutil.TestDB) testutil.HookBeginner { return raceBeginner(tdb, nil, false) })
	var r result
	if createFirst {
		r.create = wr.run(t, w, g)
		r.removal = g.remove(t, w)
	} else {
		r.removal = g.remove(t, w)
		r.create = wr.run(t, w, g)
	}
	r.violation = g.violated(t, w)
	return r
}

// race runs the Expense write and the guarded write together, each held at its
// write statement until the other has reached its own.
func (g guard) race(t *testing.T, wr writer, unserialised bool) result {
	t.Helper()
	m := testutil.NewMeet(2)
	w := newWorldFor(t, wr, func(tdb *testutil.TestDB) testutil.HookBeginner { return raceBeginner(tdb, m, unserialised) })
	answers := race(2, func(i int) string {
		if i == 0 {
			return wr.run(t, w, g)
		}
		return g.remove(t, w)
	})
	return result{create: answers[0], removal: answers[1], violation: g.violated(t, w)}
}

// eachWriter runs a test for every guard a writer can race, as a subtest named
// for both.
func eachWriter(t *testing.T, fn func(t *testing.T, wr writer, g guard)) {
	t.Helper()
	for _, wr := range writers {
		for _, g := range guards {
			if !wr.applies(g) {
				continue
			}
			t.Run(wr.name+" "+g.name, func(t *testing.T) { fn(t, wr, g) })
		}
	}
}

func TestAnExpenseThatGetsThereFirstIsSeenByTheGuardedWrite(t *testing.T) {
	eachWriter(t, func(t *testing.T, wr writer, g guard) {
		want := g.createFirst.asWrittenBy(wr)
		got := g.order(t, wr, true)
		if got.create != want.create || got.removal != want.removal {
			t.Errorf("%s %s, write %s; want %s and %s", wr.name, got.create, got.removal, want.create, want.removal)
		}
		if got.violation != "" {
			t.Error(got.violation)
		}
	})
}

func TestAGuardedWriteThatGetsThereFirstIsSeenByTheExpense(t *testing.T) {
	eachWriter(t, func(t *testing.T, wr writer, g guard) {
		want := g.removalFirst.asWrittenBy(wr)
		got := g.order(t, wr, false)
		if got.create != want.create || got.removal != want.removal {
			t.Errorf("%s %s, write %s; want %s and %s", wr.name, got.create, got.removal, want.create, want.removal)
		}
		if got.violation != "" {
			t.Error(got.violation)
		}
	})
}

// The race: whichever of the two gets the writer's lock first, the data is right
// and the answers are one of the two orders' above.
func TestAnExpenseAndAGuardedWriteRacedLeaveTheDataRight(t *testing.T) {
	eachWriter(t, func(t *testing.T, wr writer, g guard) {
		createFirst, removalFirst := g.createFirst.asWrittenBy(wr), g.removalFirst.asWrittenBy(wr)
		for round := range 2 {
			got := g.race(t, wr, false)
			if got.violation != "" {
				t.Errorf("round %d: %s", round, got.violation)
			}
			if (got.create != createFirst.create || got.removal != createFirst.removal) &&
				(got.create != removalFirst.create || got.removal != removalFirst.removal) {
				t.Errorf("round %d: %s %s, write %s; want %v or %v", round, wr.name, got.create, got.removal, createFirst, removalFirst)
			}
		}
	})
}

// The red proof, kept. The same race with the transactions taken off (every
// statement autocommits, so each side reads, waits for the other to have read,
// and writes) leaves the data wrong: a deleted Pocket or Category an Expense
// references, or an Expense in a currency the Household no longer has. If one
// ever stops failing, the transaction is no longer what holds the invariant and
// the handler needs a rethink, not a quiet deletion.
func TestWithoutATransactionTheExpenseAndTheGuardedWriteLeaveTheDataWrong(t *testing.T) {
	eachWriter(t, func(t *testing.T, wr writer, g guard) {
		got := g.race(t, wr, true)
		if got.violation == "" {
			t.Errorf("%s %s, write %s: nothing is wrong, so the transaction is not what the guard relies on", wr.name, got.create, got.removal)
		}
	})
}
