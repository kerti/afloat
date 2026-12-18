package dashboard_test

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/budget"
)

// The Total rows (#332) hold exactly what their section's rows and the chart
// hold, on every row of the fixture and through the real statements: the
// fixture pins the figures, this pins the equalities between them, so a Total
// that drifted from its rows could not be made right by re-pinning one number.
func TestEveryTotalRowAgreesWithTheRowsAndTheChartItHeads(t *testing.T) {
	f := newFixture(t)
	households := f.seed(t, loadFixture(t))
	sum := func(figures ...api.Money) decimal.Decimal {
		total := decimal.Zero
		for _, m := range figures {
			total = total.Add(decimal.RequireFromString(m))
		}
		return total
	}

	for _, h := range households {
		for _, row := range h.spec.Reads {
			t.Run(h.spec.Name+"/"+row.Name, func(t *testing.T) {
				f.clock.set(t, row.Now)
				var query api.GetDashboardParams
				if row.QueryPeriod != "" {
					query.Period = &row.QueryPeriod
				}
				resp, err := f.handlers.GetDashboard(h.ctx, api.GetDashboardRequestObject{Params: query})
				if err != nil {
					t.Fatalf("GetDashboard: %v", err)
				}
				got, ok := resp.(api.GetDashboard200JSONResponse)
				if !ok {
					t.Fatalf("GetDashboard = %#v, want 200", resp)
				}

				// Both totals hang on the Period's Monthly Budget, not on a row: they
				// are there exactly where the Period has a trajectory or an outcome.
				hasBudget := got.Trajectory != nil || got.Outcome != nil
				if hasBudget != (got.DailyTotal != nil) || hasBudget != (got.PeriodTotal != nil) {
					t.Errorf("a Budget = %v, daily_total present = %v, period_total present = %v: they are there together", hasBudget, got.DailyTotal != nil, got.PeriodTotal != nil)
				}

				if got.DailyTotal != nil {
					var rows []api.Money
					for _, c := range orEmpty(got.Categories) {
						rows = append(rows, c.Spent)
					}
					if want := sum(rows...); sum(got.DailyTotal.Spent).Cmp(want) != 0 {
						t.Errorf("daily_total.spent = %s, the Categories' rows add up to %s", got.DailyTotal.Spent, want)
					}
					// The chart's actual on Today's point (a past Period's last, Today
					// being after it) is the same spend counted the same way.
					var actual *api.Money
					for _, p := range got.Chart.Points {
						if p.Actual != nil {
							actual = p.Actual
						}
					}
					if actual == nil || sum(*actual).Cmp(sum(got.DailyTotal.Spent)) != 0 {
						t.Errorf("daily_total.spent = %s, the chart's last actual = %v", got.DailyTotal.Spent, actual)
					}
					// The all-spending series ends where the Totals' all row does, and
					// every day's own spend is the difference of two cumulative points
					// (the first day's, its cumulative): the bars and the line are one
					// fold, whichever the checkbox draws.
					if got.PeriodTotal != nil {
						var actualAll *api.Money
						prev, prevAll := decimal.Zero, decimal.Zero
						for i, p := range got.Chart.Points {
							if (p.Actual == nil) != (p.ActualAll == nil) || (p.Actual == nil) != (p.DaySpent == nil) || (p.Actual == nil) != (p.DaySpentAll == nil) || (p.Actual == nil) != (p.DaySpentCommitments == nil) {
								t.Fatalf("point %d: the five spend figures are not there together: %+v", i+1, p)
							}
							if p.Actual == nil {
								continue
							}
							actualAll = p.ActualAll
							if g, want := sum(*p.DaySpent), sum(*p.Actual).Sub(prev); g.Cmp(want) != 0 {
								t.Errorf("point %d: day_spent = %s, actual less the day before = %s", i+1, g, want)
							}
							if g, want := sum(*p.DaySpentAll), sum(*p.ActualAll).Sub(prevAll); g.Cmp(want) != 0 {
								t.Errorf("point %d: day_spent_all = %s, actual_all less the day before = %s", i+1, g, want)
							}
							if g, want := sum(*p.DaySpent, *p.DaySpentCommitments), sum(*p.DaySpentAll); g.Cmp(want) != 0 {
								t.Errorf("point %d: day_spent + day_spent_commitments = %s, day_spent_all = %s", i+1, g, want)
							}
							prev, prevAll = sum(*p.Actual), sum(*p.ActualAll)
						}
						if actualAll == nil || sum(*actualAll).Cmp(sum(got.PeriodTotal.Spent)) != 0 {
							t.Errorf("period_total.spent = %s, the chart's last actual_all = %v", got.PeriodTotal.Spent, actualAll)
						}
					}
					if got.Commitments != nil && got.PeriodTotal != nil {
						if g, want := sum(got.DailyTotal.DailyPool, got.Commitments.CommitmentsBudget), sum(got.PeriodTotal.MonthlyBudget); g.Cmp(want) != 0 {
							t.Errorf("daily_pool + commitments_budget = %s, monthly_budget = %s", g, want)
						}
					}
				}
				if got.PeriodTotal != nil {
					var rows []api.Money
					for _, p := range orEmpty(got.Pockets) {
						rows = append(rows, p.Spent)
					}
					if want := sum(rows...); sum(got.PeriodTotal.Spent).Cmp(want) != 0 {
						t.Errorf("period_total.spent = %s, the Pockets' rows add up to %s", got.PeriodTotal.Spent, want)
					}
				}
				if got.DailyTotal != nil && got.PeriodTotal != nil && got.Commitments != nil {
					if g := sum(got.PeriodTotal.Spent).Sub(sum(got.Commitments.Paid)); g.Cmp(sum(got.DailyTotal.Spent)) != 0 {
						t.Errorf("period_total.spent less what is paid = %s, daily_total.spent = %s: the two buckets are the whole", g, got.DailyTotal.Spent)
					}
				}

				// On the current Period, the plan screen and Home state one
				// Monthly Budget and one Daily Pool.
				if row.QueryPeriod == "" && got.PeriodTotal != nil {
					budgets := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.now})
					resp, err := budgets.GetBudget(h.ctx, api.GetBudgetRequestObject{})
					if err != nil {
						t.Fatalf("GetBudget: %v", err)
					}
					b, ok := resp.(api.GetBudget200JSONResponse)
					if !ok || b.MonthlyBudget == nil || b.DailyPool == nil {
						t.Fatalf("GetBudget = %#v, want 200 with a monthly_budget and a daily_pool", resp)
					}
					if *b.MonthlyBudget != got.PeriodTotal.MonthlyBudget {
						t.Errorf("GET /budget's monthly_budget = %s, period_total.monthly_budget = %s", *b.MonthlyBudget, got.PeriodTotal.MonthlyBudget)
					}
					if got.DailyTotal != nil && *b.DailyPool != got.DailyTotal.DailyPool {
						t.Errorf("GET /budget's daily_pool = %s, daily_total.daily_pool = %s", *b.DailyPool, got.DailyTotal.DailyPool)
					}
				}
			})
		}
	}
}

// orEmpty is an omitted list read as no rows: a Period with a Budget and no
// spending has a total and no list.
func orEmpty[T any](list *[]T) []T {
	if list == nil {
		return nil
	}
	return *list
}
