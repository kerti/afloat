package dashboard

import (
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/trajectory"
)

// ChartPoints is PRD D5's cumulative chart: one point for each day of the
// Period, the target line against the actual line, each read at the end of the
// day (#155 T8). The target and the actual are made of what the trajectory is
// made of and of nothing else, so the chart and the pace cannot disagree.
//
// The target is T(j), the line's own half-up value, never re-derived here: the
// pace's T(e) is the point before Today's. The actual is the running sum of the
// daily bucket's per-day totals (Spend.ByDay, never the breakdown rows, which
// count a Commitment's Expense under its Pocket), on the days up to Today and
// not after, so a future-dated Expense is on no point before its date and a
// future-dated refund lowers none (CONTEXT.md §Future-dated Expenses). Today's
// point is the one in progress.
//
// Beside it ride the all-spending series (byDayAll: the daily bucket and the
// Commitment Categories, CONTEXT.md All spending) and each day's own spend of
// both and the day's Commitment share, for the checkbox and the bar face. They are read from the same days by
// the same rule, so a day's spend is the difference of two cumulative points
// and the client works out none of it. Nothing here feeds the pace.
func ChartPoints(line trajectory.TargetLine, p period.Period, today period.Date, byDay, byDayAll map[period.Date]decimal.Decimal) []api.ChartPoint {
	days := p.Days()
	points := make([]api.ChartPoint, 0, days)
	cumulative, cumulativeAll := decimal.Zero, decimal.Zero
	for j := 1; j <= days; j++ {
		day := p.StartsOn.AddDays(j - 1)
		point := api.ChartPoint{
			Date:   openapi_types.Date{Time: day.Time()},
			Target: money(line.At(j)),
		}
		if !today.Before(day) {
			cumulative = cumulative.Add(byDay[day])
			cumulativeAll = cumulativeAll.Add(byDayAll[day])
			actual, actualAll := money(cumulative), money(cumulativeAll)
			daySpent, daySpentAll := money(byDay[day]), money(byDayAll[day])
			// The Commitment Categories' share of the day is what the daily bucket
			// leaves of all spending, so a stack of the two is the day's all
			// spending to the digit.
			dayCommitments := money(byDayAll[day].Sub(byDay[day]))
			point.Actual, point.ActualAll = &actual, &actualAll
			point.DaySpent, point.DaySpentAll, point.DaySpentCommitments = &daySpent, &daySpentAll, &dayCommitments
		}
		if day == today {
			inProgress := true
			point.InProgress = &inProgress
		}
		points = append(points, point)
	}
	return points
}
