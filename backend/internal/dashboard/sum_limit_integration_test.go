package dashboard_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/api"
)

// The sum limit (ADR 0006 P3, ruled: accepted and pinned). Money is capped at 12
// integer digits so one amount fits an int64 with room, which does not make a sum
// unbounded: 923 Expenses at the cap, on one day, Category and Pocket, add up to
// more than an int64 holds, and SQLite's SUM() raises "integer overflow". The
// answer is a 500 for that Household and never a figure: not a wrapped one, not
// a float one. Summing in Go was the alternative and was not chosen.
const atTheCap = "9999999999999999"

// capped writes n live Expenses at the cap on one day and one Pocket, in the
// Period the fixture's clock is in, and gives the Household a Monthly Budget so
// the dashboard has figures to compute.
func capped(t *testing.T, f fixture, n int) (api.GetDashboardRequestObject, context.Context) {
	t.Helper()
	householdID, ctx := f.member(t, "Home", "a@example.com")
	pocket := f.tdb.CreatePocket(t, householdID, "Cash")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-14T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-14T00:00:00.000Z')`, householdID)
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < `+itoa(n)+`)
		INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at)
		SELECT newid(), ?1, '2026-11-10', '2026-11-10T03:00:00.000Z', `+atTheCap+`, 'IDR', ?2, '2026-11-10T03:00:00.000Z', '2026-11-10T03:00:00.000Z' FROM n`,
		householdID, pocket)
	return api.GetDashboardRequestObject{}, ctx
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestAGroupOfExpensesThatSumsPastAnInt64IsA500AndNeverAFigure(t *testing.T) {
	f := newFixture(t)
	req, ctx := capped(t, f, 923)

	resp, err := f.handlers.GetDashboard(ctx, req)
	if err != nil {
		t.Fatalf("GetDashboard returned an error: %v", err)
	}
	got, ok := resp.(api.GetDashboard500JSONResponse)
	if !ok {
		body, _ := json.Marshal(resp)
		t.Fatalf("GetDashboard = %T %s, want the 500", resp, body)
	}
	if got.Code != api.INTERNAL {
		t.Errorf("code = %q, want INTERNAL", got.Code)
	}
	body, _ := json.Marshal(resp)
	// Neither the wrapped sum, nor a float rendering of it, nor any figure.
	for _, figure := range []string{"-", "e+", "922", "923", "."} {
		if strings.Contains(string(body), figure) {
			t.Errorf("the 500 carries %q: %s", figure, body)
		}
	}
}

// One fewer Expense and the same group sums to the exact figure, so the limit is
// where the arithmetic says it is and nothing below it is refused.
func TestOneExpenseFewerSumsExactly(t *testing.T) {
	f := newFixture(t)
	req, ctx := capped(t, f, 922)

	resp, err := f.handlers.GetDashboard(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got, ok := resp.(api.GetDashboard200JSONResponse)
	if !ok {
		t.Fatalf("GetDashboard = %T, want 200", resp)
	}
	body, _ := json.Marshal(got)
	// 922 * 9999999999999999 = 9219999999999999078, which is 921999999999999.9078
	// at four decimals.
	if !strings.Contains(string(body), `"921999999999999.9078"`) {
		t.Errorf("the 922-Expense group did not sum to 921999999999999.9078: %s", body)
	}
}

// The Recycle Bin clears it: soft-deleting one Expense of the group brings the
// dashboard back.
func TestSoftDeletingOneExpenseClearsTheLimit(t *testing.T) {
	f := newFixture(t)
	req, ctx := capped(t, f, 923)
	f.exec(t, `UPDATE expenses SET deleted_at = '2026-11-14T03:00:00.000Z' WHERE id = (SELECT id FROM expenses LIMIT 1)`)

	resp, err := f.handlers.GetDashboard(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := resp.(api.GetDashboard200JSONResponse); !ok {
		t.Fatalf("GetDashboard = %T, want 200 once one Expense is in the bin", resp)
	}
}
