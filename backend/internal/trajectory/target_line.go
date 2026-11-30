package trajectory

import (
	"fmt"
	"math/big"

	"github.com/shopspring/decimal"
)

// TargetLine is the cumulative target line of a Period (CONTEXT.md §Calculation
// spec): straight, T(j) = j x max(P, 0) / D, from the Daily Pool in force and
// the Period's length. The Budget in force is always its latest value, so a
// change of the Daily Pool partway through the Period redraws the whole line
// and leaves no kink: there is one pool and one slope for every day.
//
// A Daily Pool at or below zero is a flat target at zero, and the slope, which
// is the Baseline Daily Budget, is zero: the Household is fully committed.
// Every value is an exact rational until a caller asks for a rounded one.
type TargetLine struct {
	periodDays int
	slope      *big.Rat
}

// NewTargetLine builds the line of a Period of periodDays days whose Daily Pool
// in force is dailyPool.
func NewTargetLine(periodDays int, dailyPool decimal.Decimal) (TargetLine, error) {
	if periodDays <= 0 {
		return TargetLine{}, fmt.Errorf("trajectory: period_days must be positive, got %d", periodDays)
	}
	slope := new(big.Rat).Quo(dailyPool.Rat(), big.NewRat(int64(periodDays), 1))
	if slope.Sign() < 0 {
		slope = new(big.Rat)
	}
	return TargetLine{periodDays: periodDays, slope: slope}, nil
}

// ThroughDay is T(day), the exact cumulative target through the given day
// (0 to D); T(0) is zero.
func (t TargetLine) ThroughDay(day int) *big.Rat {
	if day <= 0 {
		return new(big.Rat)
	}
	return new(big.Rat).Mul(t.slope, big.NewRat(int64(day), 1))
}

// Slope is the exact Baseline Daily Budget, B = max(P / D, 0): the same on
// every day of the Period, and never negative. Zero means fully committed.
func (t TargetLine) Slope() *big.Rat {
	return new(big.Rat).Set(t.slope)
}

// At returns the cumulative target through the given day, half-up at 4dp.
func (t TargetLine) At(day int) decimal.Decimal {
	return halfUpAt4dp(t.ThroughDay(day))
}

// Baseline is the Baseline Daily Budget, floored at 4dp like every allowance
// figure (ruling R1).
func (t TargetLine) Baseline() decimal.Decimal {
	return floorAt4dp(t.slope)
}
