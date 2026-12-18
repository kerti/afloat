package dashboard

import (
	"context"
	"fmt"
	"math/big"
	"strconv"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/namesort"
	"github.com/kerti/afloat/backend/internal/trajectory"
)

// Assembly is everything the trajectory is made of for one Position, and what
// it answered. The answer is the wire's source; the rest is kept so a fixture
// can pin the inputs (the pool) as well as the outputs.
type Assembly struct {
	// DailyPool is P, the Daily Pool in force: the Period's one Budget, the
	// one GET /budget answers as `daily_pool` on the same state. There is one
	// for the whole Period: a change of the Budget redraws every day.
	DailyPool decimal.Decimal
	// MonthlyBudget is the Period's Monthly Budget in force, the figure the Totals
	// section's All spending row is read against (DailyPool plus the Commitments Budget).
	MonthlyBudget decimal.Decimal
	// PeriodDays is D, DaysElapsed is e; r = D - e counts Today.
	PeriodDays, DaysElapsed int
	Spend                   Spend
	// Line is the target line the figures and the chart are both read from.
	Line    trajectory.TargetLine
	Figures trajectory.Figures
	// Past is true for a past Period (Today is after its last day): every day
	// has settled, Figures is not calculated and Pace, which Settled answers,
	// stands in for Figures.Pace. Nil Pace in a past Period is the fully
	// committed one.
	Past bool
	Pace *trajectory.Pace
	// Breakdown is PRD D7: the Daily Categories' and the Pockets' share of what
	// the Period's Expenses added up to, made of the same PeriodSpend rows as
	// Spend.
	Breakdown Breakdown
	// Commitments is PRD D6, from the same rows and the same allocations in
	// force Today (R16): no Commitment Expense is in any daily figure, and it is
	// paid here.
	Commitments Commitments
	// TodayElapsed is Today Elapsed (CONTEXT.md): the whole percent of Today gone
	// by at the request's clock. Assemble leaves it zero: it holds no clock, and
	// the caller that does (read) sets it from period.TodayElapsed.
	TodayElapsed int
}

// DaysRemaining is r: the days left counting Today, so the last day reads 1. It
// is meaningless for a past Period, which has no Today.
func (a Assembly) DaysRemaining() int { return a.PeriodDays - a.DaysElapsed }

// RemainingDailyPool is P' - S_settled (#155 R6): the number the adaptive
// allowance is made of, frozen through Today because today's spending is no
// part of it. Signed; negative once the Available Pool is used up.
func (a Assembly) RemainingDailyPool() decimal.Decimal {
	return a.Figures.AvailablePool.Sub(a.Spend.Settled)
}

// Assemble works the trajectory out for one Position from stored rows: the
// Daily Pool in force, the Period's spend, and the calculation over them (#155
// T2, T3). ok is false while the Household has no Monthly Budget, which is not
// an error: there is nothing to read the spending against.
//
// The Budget in force is the Period's one row of each (budget.ReadCurrent, the one read GET
// /budget makes too), so the target line is straight and an edit anywhere in
// the Period redraws all of it. It must run inside the dashboard's snapshot,
// after the Period was ensured, and every statement filters on the Household.
// Today and the Period come from the Position, never from a clock or from the
// Household's current settings, so a setting changed between that read and this
// one cannot tear the answer.
//
// A Position whose Today is after the Period's last day is a past Period (#172
// ruling 6): every day has settled, so the spend folds with nothing today and
// nothing in the future, the outcome is read by trajectory.Settled instead of
// Calculate, and only the Commitments that hold an allocation or an Expense in
// that Period are listed (listedCommitments).
func Assemble(ctx context.Context, q db.Querier, householdID uuid.UUID, at budget.Position, mode trajectory.Mode) (a Assembly, ok bool, err error) {
	current, err := budget.ReadCurrent(ctx, q, householdID, at.Period.YearMonth)
	if err != nil {
		return Assembly{}, false, err
	}
	if !current.HasMonthlyBudget {
		return Assembly{}, false, nil
	}
	commitmentsBudget, dailyAllocated, err := current.Sums()
	if err != nil {
		return Assembly{}, false, err
	}
	pool := budget.ComputeFigures(current.MonthlyBudget, true, commitmentsBudget, dailyAllocated).DailyPool

	periodDays, elapsed := at.Period.Days(), at.Today.Sub(at.Period.StartsOn)
	line, err := trajectory.NewTargetLine(periodDays, pool)
	if err != nil {
		return Assembly{}, false, fmt.Errorf("target line: %w", err)
	}

	expenses, err := LoadPeriodSpend(ctx, q, householdID, at)
	if err != nil {
		return Assembly{}, false, err
	}
	spend, err := FoldSpend(expenses, at)
	if err != nil {
		return Assembly{}, false, err
	}
	live, err := q.ListCategories(ctx, householdID)
	if err != nil {
		return Assembly{}, false, fmt.Errorf("list categories: %w", err)
	}
	// The Commitments follow the Category list's order, which is by name.
	namesort.Sort(live, func(c db.Category) string { return c.CategoryDisplayName }, func(c db.Category) uuid.UUID { return c.ID })
	// The allocations in force are the rows the pool was made of: one rule, read
	// once.
	breakdown, err := FoldBreakdown(expenses, live, current.Allocations, at)
	if err != nil {
		return Assembly{}, false, err
	}
	past := at.Period.EndsOn.Before(at.Today)
	commitmentCategories := live
	if past {
		commitmentCategories = listedCommitments(live, expenses, current.Allocations)
	}
	commitments, err := FoldCommitments(expenses, commitmentCategories, current.Allocations, at)
	if err != nil {
		return Assembly{}, false, err
	}
	if past {
		pace, err := trajectory.Settled(trajectory.SettledInputs{
			DailyPool:    pool,
			PeriodDays:   periodDays,
			SettledSpend: spend.Settled,
			Parameters:   trajectory.DefaultParameters(),
		})
		if err != nil {
			return Assembly{}, false, fmt.Errorf("settle: %w", err)
		}
		return Assembly{
			DailyPool: pool, MonthlyBudget: current.MonthlyBudget, PeriodDays: periodDays, DaysElapsed: elapsed, Spend: spend, Line: line, Past: true, Pace: pace,
			Breakdown: breakdown, Commitments: commitments,
		}, true, nil
	}
	figures, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:    pool,
		PeriodDays:   periodDays,
		DaysElapsed:  elapsed,
		SettledSpend: spend.Settled,
		TodaySpend:   spend.Today,
		FutureSpend:  spend.Future,
		Mode:         mode,
		Parameters:   trajectory.DefaultParameters(),
	})
	if err != nil {
		return Assembly{}, false, fmt.Errorf("calculate: %w", err)
	}
	return Assembly{
		DailyPool: pool, MonthlyBudget: current.MonthlyBudget, PeriodDays: periodDays, DaysElapsed: elapsed, Spend: spend, Line: line, Figures: figures,
		Breakdown: breakdown, Commitments: commitments,
	}, true, nil
}

// listedCommitments is a past Period's Commitment Categories (#172 ruling 6, as
// #312 ruling 5 amended ruling 12): a Commitment Category lists there when the
// Period holds an allocation row for it **or** has an Expense of it, so one made
// after the Period, or never allocated and never spent in it, is not shown as a
// Commitment of a Period it was not part of, while money is never dropped: an
// Expense of a Commitment reaches its `paid` whether or not an allocation was
// ever set (it reads as zero, still due negative). Every Expense row is kept, so
// FoldCommitments is never handed a row for a Commitment it was not given. A
// Daily Category is untouched. The current Period lists every live Commitment,
// as before, and does not call this.
func listedCommitments(categories []db.Category, rows []db.PeriodSpendRow, allocations []db.CurrentAllocationsRow) []db.Category {
	listed := make(map[uuid.UUID]bool, len(allocations))
	for _, a := range allocations {
		if a.Allocation.Valid {
			listed[a.CategoryID] = true
		}
	}
	for _, r := range rows {
		if r.CategoryID.Valid {
			listed[r.CategoryID.UUID] = true
		}
	}
	kept := make([]db.Category, 0, len(categories))
	for _, c := range categories {
		if api.Bucket(c.Bucket) == api.Commitment && !listed[c.ID] {
			continue
		}
		kept = append(kept, c)
	}
	return kept
}

// outcomeOnTheWire is a past Period's answer in place of the trajectory (#172
// ruling 6): the pool and the spend the ring is made of, and, unless the Period
// was fully committed, the pace read with every day settled.
func (a Assembly) outcomeOnTheWire() *api.PeriodOutcome {
	out := &api.PeriodOutcome{
		DailyPool:    money(a.DailyPool),
		SettledSpend: money(a.Spend.Settled),
		SpentShare:   spentShare(a.Spend.Settled, a.DailyPool),
	}
	if a.Pace != nil {
		b, v, days := money(a.Pace.BaselineDailyBudget), money(a.Pace.TrajectoryVariance), money(a.Pace.BufferDays)
		state := api.TrajectoryState(a.Pace.State)
		out.BaselineDailyBudget, out.TrajectoryVariance, out.BufferDays, out.State = &b, &v, &days, &state
	}
	return out
}

// chartOnTheWire is PRD D5's chart (#155 T8): the target line and the actual
// line over the whole Period, from the same line and the same fold as the
// figures.
func (a Assembly) chartOnTheWire(at budget.Position) *api.Chart {
	return &api.Chart{Points: ChartPoints(a.Line, at.Period, at.Today, a.Spend.ByDay, a.Spend.ByDayAll)}
}

// trajectoryOnTheWire is the Assembly as #155 renders it (R5): the allowance,
// Left to Spend Today, Days Remaining, the Remaining Daily Pool and the
// Baseline (PR 3), the State and Trajectory Variance (PR 6), and Buffer Days
// (R7, overruled by the maintainer so Home can state the pace in days). Money
// and Buffer Days are exactly four decimals, a negative keeps its sign.
//
// The pace is absent while the Household is fully committed (no Pace): no
// baseline, no State, no variance. The State is present on every day the pace
// is, day one included, where it reads a plain afloat (R13); the variance is
// not, because on day one nothing has settled and there is nothing to say
// about the pace (R5, T12), and Buffer Days, its quotient, goes with it. Warm-up
// pins the State and leaves the variance and Buffer Days as they are.
func (a Assembly) trajectoryOnTheWire() *api.Trajectory {
	out := &api.Trajectory{
		LeftToSpendToday:   money(a.Figures.LeftToSpendToday),
		TodaysAllowance:    money(a.Figures.TodaysAllowance),
		DaysRemaining:      a.DaysRemaining(),
		RemainingDailyPool: money(a.RemainingDailyPool()),
		// What the chart's in-progress point holds as its actual: what has
		// settled and what is spent today.
		SpentShare:        spentShare(a.Spend.Settled.Add(a.Spend.Today), a.DailyPool),
		TodayElapsedShare: strconv.Itoa(a.TodayElapsed),
	}
	if a.Figures.Pace != nil {
		b := money(a.Figures.Pace.BaselineDailyBudget)
		out.BaselineDailyBudget = &b
		state := api.TrajectoryState(a.Figures.Pace.State)
		out.State = &state
		if a.DaysElapsed > 0 {
			v := money(a.Figures.Pace.TrajectoryVariance)
			out.TrajectoryVariance = &v
			days := money(a.Figures.Pace.BufferDays)
			out.BufferDays = &days
		}
	}
	return out
}

// money is the wire spelling of an amount: exactly four decimals, never trimmed
// and never an exponent (BOOTSTRAP.md §4). StringFixed, not String, which strips
// trailing zeros.
func money(d decimal.Decimal) api.Money {
	return d.StringFixed(4)
}

// spentShare is the Spent Share (CONTEXT.md): spent as a whole percent of the
// Daily Pool, rounded toward zero, nil while the pool is zero or below (there is
// no share of nothing). It is worked on the scaled integers, never a float or a
// rounded quotient, so 99.9999% is 99 and 100 only once the pool is reached; a
// net refund keeps its sign and rounds toward zero as well (-0.4% is 0, never
// -0), which is what the client's percentOf answered before the server took the
// figure over.
func spentShare(spent, pool decimal.Decimal) *api.Share {
	if !pool.IsPositive() {
		return nil
	}
	// Money is exact at four decimals, so shifting by four is exact.
	num := new(big.Int).Mul(spent.Shift(4).BigInt(), big.NewInt(100))
	share := new(big.Int).Quo(num, pool.Shift(4).BigInt()).String()
	return &share
}
