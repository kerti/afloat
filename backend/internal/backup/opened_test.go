package backup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/oapi-codegen/nullable"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// A Budget Period Afloat opened on its own does not end the offer to undo (U6,
// #374). Every Period here is opened by the Budget's own code (budget.EnsurePeriod
// and the PATCH handler), so a change to the carry-forward's rule that the
// comparison does not follow fails here. The fixture's clock reads 19 Dec 2026,
// so the current Period is 2026-12.

// planner is a Household with a Daily and a Commitment Category, to plan Periods
// with.
type planner struct {
	f          *fixture
	food, rent uuid.UUID
}

func newPlanner(t *testing.T) planner {
	t.Helper()
	f := newFixture(t)
	return planner{
		f:    f,
		food: f.tdb.CreateCategory(t, f.hid, "Food", "daily"),
		rent: f.tdb.CreateCategory(t, f.hid, "Rent", "commitment"),
	}
}

// none is an allocation of "none".
const none = -1

// plan writes a Period as the data holds it: its marker, a Monthly Budget when
// monthly is not zero, and its allocations.
func (p planner) plan(label string, monthly int64, allocations map[uuid.UUID]int64) {
	p.f.t.Helper()
	p.f.exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, ?3)`, p.f.hid, label, testutil.Stamp)
	if monthly != 0 {
		p.f.exec(`INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, ?3, ?4)`, p.f.hid, label, monthly*scale, testutil.Stamp)
	}
	for category, amount := range allocations {
		var stored any = amount * scale
		if amount == none {
			stored = nil
		}
		p.f.exec(`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, ?4, ?5)`, p.f.hid, label, category, stored, testutil.Stamp)
	}
}

// restore backs the Household up, changes it and restores the Backup, and answers
// the database as it stood just before that Restore.
func (p planner) restore() (before string) {
	f := p.f
	f.t.Helper()
	backup := f.takeStored()
	f.change(f.hid)
	before = f.everything()
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		f.t.Fatalf("Restore: %v", err)
	}
	// Under a millisecond too, which no stored instant keeps.
	f.clock.Advance(time.Minute + 456789*time.Nanosecond)
	return before
}

func (p planner) rowsOf(label string) string {
	p.f.t.Helper()
	return p.f.dump(`SELECT * FROM budgets WHERE household_id = ?1 AND year_month = ?2`, p.f.hid, label)
}

// open is what the first read of a Period does.
func (p planner) open(label string) {
	f := p.f
	f.t.Helper()
	before := p.rowsOf(label)
	w, err := period.Window(label, 1)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := budget.EnsurePeriod(context.Background(), f.tdb.Queries, f.tdb.Pool, f.hid, w, f.clock.Now()); err != nil {
		f.t.Fatal(err)
	}
	if p.rowsOf(label) == before {
		f.t.Fatalf("%s was not opened: the test proves nothing", label)
	}
}

// patch is PATCH /budget through its handler; an empty label is the current
// Period.
func (p planner) patch(label string, body api.UpdateBudgetRequest) {
	f := p.f
	f.t.Helper()
	h := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.Now})
	ctx := auth.WithUser(context.Background(), db.User{ID: f.userID(), HouseholdID: f.hid, TimeZone: "Asia/Jakarta"})
	request := api.UpdateBudgetRequestObject{Body: &body}
	if label != "" {
		request.Params.Period = &label
	}
	resp, err := h.UpdateBudget(ctx, request)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, ok := resp.(api.UpdateBudget200JSONResponse); !ok {
		f.t.Fatalf("PATCH /budget = %T %+v", resp, resp)
	}
}

func monthlyOf(amount string) api.UpdateBudgetRequest {
	return api.UpdateBudgetRequest{MonthlyBudget: &amount}
}

// allocationOf sets one Category's allocation; an empty amount is "none".
func allocationOf(category uuid.UUID, amount string) api.UpdateBudgetRequest {
	c := api.AllocationChange{CategoryId: category, Allocation: nullable.NewNullNullable[string]()}
	if amount != "" {
		c.Allocation = nullable.NewNullableWithValue(amount)
	}
	return api.UpdateBudgetRequest{Allocations: &[]api.AllocationChange{c}}
}

// Restoring an older Backup and opening Home is nobody changing anything, for
// every choice of a Period to carry from.
func TestAPeriodAfloatOpenedDoesNotEndTheOffer(t *testing.T) {
	for name, tc := range map[string]struct {
		data   func(p planner)
		target string
	}{
		"the nearest earlier of two": {func(p planner) {
			p.plan("2026-10", 8000000, map[uuid.UUID]int64{p.food: 1000000})
			p.plan("2026-11", 9000000, map[uuid.UUID]int64{p.food: 3000000, p.rent: 2000000})
		}, "2026-12"},
		"a marker alone in between is passed over": {func(p planner) {
			p.plan("2026-09", 8000000, map[uuid.UUID]int64{p.food: 1000000})
			p.plan("2026-10", 0, nil)
		}, "2026-12"},
		"the nearest holds only none": {func(p planner) {
			p.plan("2026-10", 8000000, map[uuid.UUID]int64{p.food: 1000000})
			p.plan("2026-11", 0, map[uuid.UUID]int64{p.rent: none})
		}, "2026-12"},
		"the nearest holds allocations and no Monthly Budget": {func(p planner) {
			p.plan("2026-10", 8000000, map[uuid.UUID]int64{p.food: 1000000})
			p.plan("2026-11", 0, map[uuid.UUID]int64{p.food: 3000000})
		}, "2026-12"},
		"only later ones": {func(p planner) {
			p.plan("2027-02", 7000000, map[uuid.UUID]int64{p.food: 700000})
			p.plan("2027-03", 6000000, map[uuid.UUID]int64{p.food: 600000})
		}, "2026-12"},
		"nothing to carry from": {func(planner) {}, "2026-12"},
		"a deleted Category, an inactive one and a none": {func(p planner) {
			old := p.f.tdb.CreateCategory(p.f.t, p.f.hid, "Old", "daily")
			paused := p.f.tdb.CreateCategory(p.f.t, p.f.hid, "Paused", "daily")
			p.f.exec(`UPDATE categories SET deleted_at = ?2 WHERE id = ?1`, old, testutil.Stamp)
			p.f.exec(`UPDATE categories SET active = 0 WHERE id = ?1`, paused)
			p.plan("2026-11", 9000000, map[uuid.UUID]int64{p.food: 3000000, p.rent: none, old: 500000, paused: 400000})
		}, "2026-12"},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlanner(t)
			tc.data(p)
			before := p.restore()
			p.open(tc.target)

			p.f.mustOffer("after Afloat opened a Period")
			if _, err := p.f.undo(); err != nil {
				t.Fatalf("undo: %v", err)
			}
			if p.f.everything() != before {
				t.Error("the undo did not give back exactly the rows from before the Restore")
			}
		})
	}
}

func TestPeriodsOpenedInTurnDoNotEndTheOffer(t *testing.T) {
	for name, open := range map[string]func(p planner){
		"one after the other": func(p planner) {
			p.open("2026-12")
			p.f.clock.Advance(31 * 24 * time.Hour)
			p.open("2027-01")
			p.f.clock.Advance(31 * 24 * time.Hour)
			p.open("2027-02")
		},
		"the later one first": func(p planner) {
			p.open("2027-01")
			p.f.clock.Advance(time.Hour)
			p.open("2026-12")
		},
		"at the same instant": func(p planner) {
			p.open("2026-12")
			p.open("2027-01")
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlanner(t)
			p.plan("2026-11", 9000000, map[uuid.UUID]int64{p.food: 3000000})
			before := p.restore()
			open(p)

			p.f.mustOffer("after Afloat opened several Periods")
			if _, err := p.f.undo(); err != nil {
				t.Fatalf("undo: %v", err)
			}
			if p.f.everything() != before {
				t.Error("the undo did not give back exactly the rows from before the Restore")
			}
		})
	}
}

// old is the plan every test below restores: two Periods with a gap between them
// (2026-10), and the current one never read.
func restoredPlan(t *testing.T) planner {
	t.Helper()
	p := newPlanner(t)
	p.plan("2026-09", 8000000, map[uuid.UUID]int64{p.food: 1000000})
	p.plan("2026-11", 9000000, map[uuid.UUID]int64{p.food: 3000000})
	p.restore()
	return p
}

func (p planner) mustEnd(why string) {
	p.f.t.Helper()
	before := p.f.everything()
	if _, err := p.f.undo(); !errors.Is(err, ErrUndoUnavailable) {
		p.f.t.Errorf("undo %s = %v, want ErrUndoUnavailable", why, err)
	}
	if p.f.everything() != before {
		p.f.t.Errorf("an undo %s changed rows", why)
	}
	p.f.mustNotOffer(why)
}

func TestAnOpenedPeriodSomeoneThenChangedEndsTheOffer(t *testing.T) {
	for name, write := range map[string]func(p planner){
		"its Monthly Budget": func(p planner) { p.patch("", monthlyOf("9500000")) },
		"an allocation":      func(p planner) { p.patch("", allocationOf(p.food, "3500000")) },
		"an allocation to none": func(p planner) {
			p.patch("", allocationOf(p.food, ""))
		},
		"a none for a Category that had nothing": func(p planner) { p.patch("", allocationOf(p.rent, "")) },
		"changed and then set back": func(p planner) {
			p.patch("", monthlyOf("9500000"))
			p.f.clock.Advance(time.Second)
			p.patch("", monthlyOf("9000000"))
		},
		"an allocation changed and then set back": func(p planner) {
			p.patch("", allocationOf(p.food, "3500000"))
			p.f.clock.Advance(time.Second)
			p.patch("", allocationOf(p.food, "3000000"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := restoredPlan(t)
			p.open("2026-12")
			p.f.clock.Advance(time.Minute)
			write(p)
			p.mustEnd("after a person's write to an opened Period")
		})
	}
}

// No request removes a row of a Period today; an opened Period that lacks what
// is carried is not the carry-forward's all the same.
func TestAnOpenedPeriodThatLacksACarriedRowEndsTheOffer(t *testing.T) {
	for name, table := range map[string]string{"its Monthly Budget": "monthly_budgets", "an allocation": "allocations"} {
		t.Run(name, func(t *testing.T) {
			p := restoredPlan(t)
			p.open("2026-12")
			p.f.exec(`DELETE FROM `+table+` WHERE household_id = ?1 AND year_month = '2026-12'`, p.f.hid)
			p.mustEnd("with a carried row missing")
		})
	}
}

// A PATCH of a Period with no marker opens it and writes the person's amounts at
// the same instant: the instants cannot tell it from Afloat's own, the amounts
// can.
func TestAPeriodAPersonOpenedWithTheirOwnAmountsEndsTheOffer(t *testing.T) {
	for where, label := range map[string]string{"the current Period, never read": "", "a past gap": "2026-10"} {
		for name, body := range map[string]func(p planner) api.UpdateBudgetRequest{
			"a Monthly Budget":                       func(planner) api.UpdateBudgetRequest { return monthlyOf("1234567") },
			"an allocation":                          func(p planner) api.UpdateBudgetRequest { return allocationOf(p.food, "123456") },
			"a carried allocation to none":           func(p planner) api.UpdateBudgetRequest { return allocationOf(p.food, "") },
			"a none for a Category that had nothing": func(p planner) api.UpdateBudgetRequest { return allocationOf(p.rent, "") },
		} {
			t.Run(where+", "+name, func(t *testing.T) {
				p := restoredPlan(t)
				p.patch(label, body(p))
				p.mustEnd("after a person opened a Period with their own amounts")
			})
		}
		// A PATCH that sets nothing opens the Period with exactly what is carried.
		t.Run(where+", nothing set", func(t *testing.T) {
			p := restoredPlan(t)
			p.patch(label, api.UpdateBudgetRequest{})
			p.f.mustOffer("after a PATCH that set nothing")
		})
	}
}

func TestAnOpenedPeriodAndOneExpenseEndsTheOffer(t *testing.T) {
	p := restoredPlan(t)
	p.open("2026-12")
	p.f.tdb.CreateExpense(t, p.f.hid, p.f.onlyPocket(), testutil.ExpenseOpts{})
	p.mustEnd("after an Expense")
}

// An instant from before the Restore is not one of a Period opened since it,
// whatever the rows hold: in doubt, the offer ends.
func TestAPeriodStampedBeforeTheRestoreEndsTheOffer(t *testing.T) {
	p := restoredPlan(t)
	p.f.clock.Advance(-time.Hour)
	p.open("2026-12")
	p.mustEnd("after a Period stamped before the Restore")
}

// The rule is applied to the loaded rows as to the live ones: a file whose own
// Period is stamped later than the Restore, with exactly the carried amounts, is
// left out of both.
func TestALoadedPeriodStampedAfterTheRestoreIsLeftOutOnBothSides(t *testing.T) {
	p := newPlanner(t)
	p.plan("2026-11", 9000000, nil)
	later := "2030-01-01T00:00:00.000Z"
	p.f.exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-12', ?2)`, p.f.hid, later)
	p.f.exec(`INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-12', ?2, ?3)`, p.f.hid, 9000000*scale, later)
	p.restore()
	p.f.mustOffer("after a Restore of a file with a Period stamped later than it")
	p.patch("", monthlyOf("1"))
	p.mustEnd("after that Period was changed")
}

// Afloat opening a Period between the undo's check and its transaction moves the
// whole hash the re-check holds to, and not the offer: try again.
func TestAPeriodOpenedWhileAnUndoStartsAsksForARetry(t *testing.T) {
	p := restoredPlan(t)
	p.f.svc.afterPreRestore = func() { p.open("2026-12") }
	if _, err := p.f.undo(); !errors.Is(err, ErrRetry) {
		t.Fatalf("undo = %v, want ErrRetry", err)
	}
	p.f.svc.afterPreRestore = nil
	p.f.mustOffer("after a retry")
	if _, err := p.f.undo(); err != nil {
		t.Fatalf("the retry: %v", err)
	}
}
