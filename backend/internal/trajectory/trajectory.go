// Package trajectory computes the daily-bucket spending trajectory: Today's
// Allowance, Left to Spend Today, Forward Daily Rate, Trajectory Variance,
// Buffer Days and State, plus the target line they are read against. It is
// pure — no DB, no HTTP, no clock read — and takes the aggregates it needs as
// arguments (docs/CONTEXT.md §Calculation spec). Commitment exclusion, Period
// Day math and date comparisons are the caller's job, not this package's
// (BOOTSTRAP.md §11 step 8 part A).
//
// Every figure is computed in exact rational arithmetic (math/big.Rat) and
// rounded only once, on output, so a non-terminating Baseline Daily Budget
// (Daily Pool not evenly divisible by Period Days) never loses precision
// partway through a formula. The one named exception is Left to Spend Today,
// which subtracts today's spend from the already-floored Today's Allowance
// (ruling R1, contract/testdata/trajectory.json).
package trajectory

import (
	"fmt"
	"math/big"

	"github.com/shopspring/decimal"
)

// Mode selects how Today's Allowance is computed. Trajectory Variance,
// Buffer Days and State are computed against the target line in both modes
// (CONTEXT.md §Adaptive vs fixed) — the setting changes only A, which in fixed
// mode is the baseline in force.
type Mode string

const (
	ModeAdaptive Mode = "adaptive"
	ModeFixed    Mode = "fixed"
)

// State is one of the three trajectory readings a Household sees
// (CONTEXT.md §Trajectory).
type State string

const (
	StateAfloat        State = "afloat"
	StateDrifting      State = "drifting"
	StateTakingOnWater State = "taking_on_water"
)

// Parameters are the warm-up floor and State thresholds. They are fixture
// inputs, not constants (BOOTSTRAP.md §11 step 8 ruling R3; Q-05 answered, the
// warm-up stays 3: #155 R13) — a caller passes its own configured Parameters, or
// DefaultParameters.
type Parameters struct {
	// WarmUpDays: State is pinned to Afloat while DaysElapsed is below this.
	// Every other figure is still computed and reported normally during
	// warm-up; only the State reading is pinned.
	WarmUpDays int

	// DriftingBelow and TakingOnWaterBelow are dimensionless multipliers of
	// the Baseline Daily Budget (B). State compares Trajectory Variance (V)
	// against threshold x B directly, with no division, so a non-terminating
	// B never enters the comparison as a rounded number (ruling R2):
	// V >= DriftingBelow*B is Afloat, V >= TakingOnWaterBelow*B is Drifting,
	// otherwise Taking on Water.
	DriftingBelow      decimal.Decimal
	TakingOnWaterBelow decimal.Decimal
}

// DefaultParameters mirrors contract/testdata/trajectory.json's top-level
// `parameters`. It is a convenience for callers with no configured override,
// never a domain constant a caller should assume — thresholds "live in one
// place and are expected to be tuned once real data exists" (CONTEXT.md
// §State thresholds).
func DefaultParameters() Parameters {
	return Parameters{
		WarmUpDays:         3,
		DriftingBelow:      decimal.NewFromInt(-1),
		TakingOnWaterBelow: decimal.NewFromInt(-3),
	}
}

// Inputs are the daily-bucket aggregates for one read (CONTEXT.md §Symbols:
// P, D, e, S_settled, S_today, S_future). Every money field is at the storage scale, four decimals.
type Inputs struct {
	DailyPool    decimal.Decimal // P: the Daily Pool in force, the Period's one Budget
	PeriodDays   int             // D: Total Period Days
	DaysElapsed  int             // e: settled days, strictly before Today
	SettledSpend decimal.Decimal // S_settled: occurred_on strictly before Today
	TodaySpend   decimal.Decimal // S_today: occurred_on = Today
	FutureSpend  decimal.Decimal // S_future: occurred_on after Today
	Mode         Mode
	Parameters   Parameters
}

// Pace is what reads the trajectory against the target line: it exists only
// while a baseline is in force. Present means a State can be said.
type Pace struct {
	BaselineDailyBudget decimal.Decimal // B, floored (R1)
	TrajectoryVariance  decimal.Decimal // V = T(e) - S_settled, half-up (R2)
	BufferDays          decimal.Decimal // V / B, half-up (R2)
	State               State
}

// Figures are every trajectory number for one read, at the storage scale
// (four decimals, BOOTSTRAP.md §4). ForwardDailyRate is nil exactly when
// r = D - e = 1 — the last day of a Period — per CONTEXT.md's "undefined on
// the last day" rule; a wire response renders that as "—".
//
// Pace is nil exactly when the household is fully committed: the baseline in
// force is zero, so there is no pace to read and no State, Baseline Daily
// Budget or Trajectory Variance to say (CONTEXT.md §Fully committed). That is
// the target line's situation and says nothing about money; the figures that
// are about money (AvailablePool, TodaysAllowance, LeftToSpendToday) are
// always answered, and a negative one is a Household whose Available Pool is
// used up.
type Figures struct {
	AvailablePool    decimal.Decimal  // P' = P - max(S_future, 0)
	TodaysAllowance  decimal.Decimal  // A, floored (R1)
	LeftToSpendToday decimal.Decimal  // floored A - S_today (R1)
	ForwardDailyRate *decimal.Decimal // floored (R1); nil when r = 1
	Pace             *Pace            // nil when fully committed
}

// Calculate implements CONTEXT.md §Calculation spec's core figures. It never
// refuses a Daily Pool at or below zero: that is a fully committed Household
// (Pace nil), a situation to answer, not an error.
func Calculate(in Inputs) (Figures, error) {
	if in.PeriodDays <= 0 {
		return Figures{}, fmt.Errorf("trajectory: period_days must be positive, got %d", in.PeriodDays)
	}
	r := in.PeriodDays - in.DaysElapsed
	if r <= 0 {
		return Figures{}, fmt.Errorf("trajectory: days_elapsed %d leaves no days remaining in a %d-day period", in.DaysElapsed, in.PeriodDays)
	}
	if in.Mode != ModeAdaptive && in.Mode != ModeFixed {
		return Figures{}, fmt.Errorf("trajectory: unknown mode %q", in.Mode)
	}

	p := in.DailyPool.Rat()
	rRat := big.NewRat(int64(r), 1)
	sSettled := in.SettledSpend.Rat()
	sToday := in.TodaySpend.Rat()

	// The line is straight: B = max(P / D, 0) on every day, T(e) = B x e. A pool
	// at or below zero is a flat target at zero.
	line, err := NewTargetLine(in.PeriodDays, in.DailyPool)
	if err != nil {
		return Figures{}, err
	}
	baseline, target := line.Slope(), line.ThroughDay(in.DaysElapsed)

	// P' = P - max(S_future, 0): a refund dated in the future never raises
	// Today's Allowance (#155 R3). Rounding-free: both are already at scale <= 4.
	futureSpend := decimal.Max(in.FutureSpend, decimal.Zero)
	pPrime := new(big.Rat).Sub(p, futureSpend.Rat())

	var a *big.Rat
	if in.Mode == ModeFixed {
		a = baseline // A = B [fixed mode]; zero when fully committed
	} else {
		a = new(big.Rat).Quo(new(big.Rat).Sub(pPrime, sSettled), rRat) // A = (P' - S_settled) / r [adaptive mode]
	}
	aFloored := floorAt4dp(a)

	var forwardRate *decimal.Decimal
	if r > 1 {
		rMinus1 := big.NewRat(int64(r-1), 1)
		fwdNumerator := new(big.Rat).Sub(new(big.Rat).Sub(pPrime, sSettled), sToday)
		fwd := floorAt4dp(new(big.Rat).Quo(fwdNumerator, rMinus1))
		forwardRate = &fwd
	}

	figures := Figures{
		AvailablePool:    in.DailyPool.Sub(futureSpend), // exact
		TodaysAllowance:  aFloored,
		LeftToSpendToday: aFloored.Sub(in.TodaySpend), // Left = floored A - S_today (R1); S_today is exact at 4dp
		ForwardDailyRate: forwardRate,
	}
	if baseline.Sign() == 0 {
		return figures, nil
	}

	v := new(big.Rat).Sub(target, sSettled) // V = T(e) - S_settled
	buffer := new(big.Rat).Quo(v, baseline) // Buffer Days = V / B
	figures.Pace = &Pace{
		BaselineDailyBudget: floorAt4dp(baseline),
		TrajectoryVariance:  halfUpAt4dp(v),
		BufferDays:          halfUpAt4dp(buffer),
		State:               decideState(in.DaysElapsed, in.Parameters, v, baseline),
	}
	return figures, nil
}

// SettledInputs are what a past Period is read from: every day of it has
// settled, so there is no Today, no S_today and no S_future (CONTEXT.md §Past
// Periods). SettledSpend is the daily bucket's spend over the whole Period.
type SettledInputs struct {
	DailyPool    decimal.Decimal // P: the Daily Pool in force, the Period's one Budget
	PeriodDays   int             // D: Total Period Days
	SettledSpend decimal.Decimal // S: the daily bucket's spend over all D days
	Parameters   Parameters
}

// Settled reads a past Period's outcome against its target line: e = D, so
// T(e) = P and V = P - S, with no warm-up (a Period that is over has had its
// days). The baseline, the Variance, Buffer Days and the State are the ones
// Calculate gives, rounded the same ways (R1, R2) and decided against the same
// thresholds; the State comes from the exact V and B, never a rounded figure.
//
// It answers nil exactly when the Daily Pool is at or below zero, the
// fully-committed Period: no baseline, so no pace to read. Calculate cannot be
// asked this: it needs r = D - e >= 1, which a past Period does not have.
func Settled(in SettledInputs) (*Pace, error) {
	line, err := NewTargetLine(in.PeriodDays, in.DailyPool)
	if err != nil {
		return nil, err
	}
	baseline := line.Slope()
	if baseline.Sign() == 0 {
		return nil, nil
	}
	v := new(big.Rat).Sub(line.ThroughDay(in.PeriodDays), in.SettledSpend.Rat())
	buffer := new(big.Rat).Quo(v, baseline)
	params := in.Parameters
	params.WarmUpDays = 0
	return &Pace{
		BaselineDailyBudget: floorAt4dp(baseline),
		TrajectoryVariance:  halfUpAt4dp(v),
		BufferDays:          halfUpAt4dp(buffer),
		State:               decideState(in.PeriodDays, params, v, baseline),
	}, nil
}

// decideState never divides: it compares V against threshold x B directly, on
// the exact (unrounded) V and B, per ruling R2.
func decideState(daysElapsed int, params Parameters, v, b *big.Rat) State {
	if daysElapsed < params.WarmUpDays {
		return StateAfloat
	}
	driftingThreshold := new(big.Rat).Mul(params.DriftingBelow.Rat(), b)
	takingOnWaterThreshold := new(big.Rat).Mul(params.TakingOnWaterBelow.Rat(), b)
	switch {
	case v.Cmp(driftingThreshold) >= 0:
		return StateAfloat
	case v.Cmp(takingOnWaterThreshold) >= 0:
		return StateDrifting
	default:
		return StateTakingOnWater
	}
}

// scale4 is the money storage scale, four decimals (BOOTSTRAP.md §4).
var scale4 = big.NewInt(10000)

// floorAt4dp rounds r toward negative infinity — not toward zero — to 4
// decimal places (ruling R1). It covers Today's Allowance, Left to Spend
// Today (via the already-floored A), Forward Daily Rate and the Baseline
// Daily Budget: Afloat never tells a Household it can spend more than it can.
func floorAt4dp(r *big.Rat) decimal.Decimal {
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale4))
	num := scaled.Num()   // signed
	den := scaled.Denom() // always positive for a big.Rat in lowest terms
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	if m.Sign() != 0 && num.Sign() < 0 {
		q.Sub(q, big.NewInt(1))
	}
	return decimal.NewFromBigInt(q, -4)
}

// halfUpAt4dp rounds r to 4 decimal places, half away from zero (ruling R2),
// matching shopspring's own Round. It
// covers Trajectory Variance and Buffer Days.
func halfUpAt4dp(r *big.Rat) decimal.Decimal {
	scaled := new(big.Rat).Mul(r, new(big.Rat).SetInt(scale4))
	num := scaled.Num()
	den := scaled.Denom()
	q, m := new(big.Int).QuoRem(num, den, new(big.Int))
	twiceRemainder := new(big.Int).Mul(new(big.Int).Abs(m), big.NewInt(2))
	if twiceRemainder.Cmp(den) >= 0 {
		if num.Sign() >= 0 {
			q.Add(q, big.NewInt(1))
		} else {
			q.Sub(q, big.NewInt(1))
		}
	}
	return decimal.NewFromBigInt(q, -4)
}
