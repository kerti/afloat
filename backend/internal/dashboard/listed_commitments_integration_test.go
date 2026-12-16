package dashboard_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// listedCommitments on a database (#312 rulings 4 and 5): a past Period lists a
// Commitment on an allocation OR an Expense dated in it. These are the
// boundaries the fixture file cannot say: a deactivated Commitment, an
// Expense in the bin, a Category that did not exist yet, and a switch.
//
// Today is 2 Dec; the Period read is November. Every Expense the helper makes is
// dated 2026-11-23 and is 25000 (the fixture's own).

const novemberPaid = "25000.0000"

// novemberHousehold is a Household with a November Budget and nothing else.
func (f fixture) novemberHousehold(t *testing.T) (uuid.UUID, context.Context, uuid.UUID) {
	t.Helper()
	householdID, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-01T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(6000000), '2026-11-01T00:00:00.000Z')`, householdID)
	f.clock.set(t, "2026-12-02T10:00:00+07:00")
	return householdID, ctx, f.tdb.CreatePocket(t, householdID, "Wallet")
}

func (f fixture) allocateIn(t *testing.T, householdID, category uuid.UUID, month, amount string) {
	t.Helper()
	f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, money(?4), '2026-11-01T00:00:00.000Z')`, householdID, month, category, amount)
}

// listed is the November Commitments' rows by name: allocation / paid / still due.
func (f fixture) listed(ctx context.Context, t *testing.T) (map[string][3]string, *api.Commitments) {
	t.Helper()
	got := f.okPeriod(ctx, t, "2026-11")
	out := map[string][3]string{}
	if got.Commitments == nil {
		return out, nil
	}
	for _, it := range got.Commitments.Items {
		out[it.CategoryDisplayName] = [3]string{it.Allocation, it.Paid, it.StillDue}
	}
	return out, got.Commitments
}

func TestAPastPeriodListsADeactivatedCommitmentThatHoldsExpensesAndCountsThem(t *testing.T) {
	f := newFixture(t)
	householdID, ctx, wallet := f.novemberHousehold(t)
	gym := f.tdb.CreateCategory(t, householdID, "Gym", "commitment")
	f.tdb.CreateExpense(t, householdID, wallet, testutil.ExpenseOpts{Category: gym})
	f.exec(t, `UPDATE categories SET active = 0 WHERE id = ?1`, gym)

	rows, panel := f.listed(ctx, t)

	if want := (map[string][3]string{"Gym": {"0.0000", novemberPaid, "-25000.0000"}}); len(rows) != 1 || rows["Gym"] != want["Gym"] {
		t.Fatalf("November Commitments = %v, want only Gym, unallocated, paid, still due negative", rows)
	}
	if panel.Items[0].Active {
		t.Errorf("Gym is listed as active, want inactive")
	}
	if panel.Paid != novemberPaid || panel.StillDue != "-25000.0000" || panel.CommitmentsBudget != "0.0000" {
		t.Errorf("totals = %s / %s / %s, want 0 / %s / -25000", panel.CommitmentsBudget, panel.Paid, panel.StillDue, novemberPaid)
	}
}

func TestACommitmentWhoseOnlyExpensesAreInTheBinIsNotListedAndNothingIsCounted(t *testing.T) {
	f := newFixture(t)
	householdID, ctx, wallet := f.novemberHousehold(t)
	gym := f.tdb.CreateCategory(t, householdID, "Gym", "commitment")
	rent := f.tdb.CreateCategory(t, householdID, "Rent", "commitment")
	f.allocateIn(t, householdID, rent, "2026-11", "2000000")
	f.tdb.CreateExpense(t, householdID, wallet, testutil.ExpenseOpts{Category: gym, Deleted: true})

	rows, panel := f.listed(ctx, t)

	if len(rows) != 1 || rows["Rent"] != [3]string{"2000000.0000", "0.0000", "2000000.0000"} {
		t.Fatalf("November Commitments = %v, want Rent alone and Gym (its Expense is in the bin) absent", rows)
	}
	if panel.Paid != "0.0000" || panel.CommitmentsBudget != "2000000.0000" {
		t.Errorf("totals = %s / %s, want a budget of 2000000 and nothing paid", panel.CommitmentsBudget, panel.Paid)
	}
}

// A Category made after November has neither an allocation nor an Expense in
// it, so the Period does not list it, however it is switched; and no figure of
// the Period moves.
func TestACategoryCreatedAfterAPeriodIsNotListedInItWhenSwitched(t *testing.T) {
	f := newFixture(t)
	householdID, ctx, wallet := f.novemberHousehold(t)
	rent := f.tdb.CreateCategory(t, householdID, "Rent", "commitment")
	f.allocateIn(t, householdID, rent, "2026-11", "2000000")
	f.tdb.CreateExpense(t, householdID, wallet, testutil.ExpenseOpts{Category: rent})
	late := f.tdb.CreateCategory(t, householdID, "Late", "daily")
	f.exec(t, `UPDATE categories SET created_at = '2026-12-01T00:00:00.000Z', updated_at = '2026-12-01T00:00:00.000Z' WHERE id = ?1`, late)
	h := seeded{ctx: ctx}
	before := f.readBytes(t, h, "2026-11")

	f.switchKind(t, h, late, api.Commitment)

	rows, _ := f.listed(ctx, t)
	if _, listed := rows["Late"]; listed {
		t.Errorf("November Commitments = %v, want a Category made in December absent", rows)
	}
	if after := f.readBytes(t, h, "2026-11"); string(after) != string(before) {
		t.Errorf("November changed by switching a Category that was not in it:\n%s\n%s", before, after)
	}
}
