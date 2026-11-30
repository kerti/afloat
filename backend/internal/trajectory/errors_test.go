package trajectory_test

import (
	"math/big"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/trajectory"
)

// These guard the invariants Calculate and NewTargetLine must refuse rather
// than silently misbehave on — none of them are fixture rows, since a
// fixture row describes a valid read, not a malformed one.

func TestCalculateRejectsNonPositivePeriodDays(t *testing.T) {
	_, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:  decimal.NewFromInt(100),
		PeriodDays: 0,
		Mode:       trajectory.ModeAdaptive,
		Parameters: trajectory.DefaultParameters(),
	})
	if err == nil {
		t.Fatal("want an error for period_days = 0")
	}
}

func TestCalculateRejectsDaysElapsedAtOrPastThePeriod(t *testing.T) {
	// e = D leaves r = 0: there is no Today left in the Period.
	_, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:   decimal.NewFromInt(100),
		PeriodDays:  10,
		DaysElapsed: 10,
		Mode:        trajectory.ModeAdaptive,
		Parameters:  trajectory.DefaultParameters(),
	})
	if err == nil {
		t.Fatal("want an error when days_elapsed leaves no days remaining")
	}
}

func TestCalculateRejectsAnUnknownMode(t *testing.T) {
	_, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:  decimal.NewFromInt(100),
		PeriodDays: 10,
		Mode:       trajectory.Mode("adaptive-ish"),
		Parameters: trajectory.DefaultParameters(),
	})
	if err == nil {
		t.Fatal("want an error for an unrecognised mode")
	}
}

func TestForwardDailyRateIsNilOnlyOnTheLastDay(t *testing.T) {
	// r = 2: a forward rate exists (there is a day after Today).
	got, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:   decimal.NewFromInt(300),
		PeriodDays:  10,
		DaysElapsed: 8,
		Mode:        trajectory.ModeAdaptive,
		Parameters:  trajectory.DefaultParameters(),
	})
	if err != nil {
		t.Fatalf("Calculate: %v", err)
	}
	if got.ForwardDailyRate == nil {
		t.Fatal("forward_daily_rate should not be nil when r > 1")
	}
}

func TestCalculateAnswersAWhenTheDailyPoolIsZeroAndSaysNoState(t *testing.T) {
	// P = 0 gives a zero baseline: fully committed. That is a situation to
	// answer (A and Left to Spend Today are still true), never an error, and
	// there is no State to say: Pace is nil, not a State that reads afloat.
	got, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:    decimal.Zero,
		PeriodDays:   10,
		DaysElapsed:  4,
		SettledSpend: decimal.NewFromInt(60),
		Mode:         trajectory.ModeAdaptive,
		Parameters:   trajectory.DefaultParameters(),
	})
	if err != nil {
		t.Fatalf("Calculate: %v", err)
	}
	if got.Pace != nil {
		t.Errorf("pace = %+v, want none for a zero daily pool", *got.Pace)
	}
	// (0 - 60) / 6 = -10: the money is gone and the allowance says so.
	if want := "-10.0000"; got.TodaysAllowance.StringFixed(4) != want {
		t.Errorf("todays_allowance = %s, want %s", got.TodaysAllowance.StringFixed(4), want)
	}
}

func TestCalculateAnswersANegativeDailyPoolWithNoStateAndAZeroFixedAllowance(t *testing.T) {
	// Commitments above the Monthly Budget: a negative pool is a flat target
	// at zero, so a fixed allowance is zero and not the raw negative P / D.
	got, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:  decimal.NewFromInt(-100),
		PeriodDays: 10,
		Mode:       trajectory.ModeFixed,
		Parameters: trajectory.DefaultParameters(),
	})
	if err != nil {
		t.Fatalf("Calculate: %v", err)
	}
	if got.Pace != nil {
		t.Errorf("pace = %+v, want none for a negative daily pool", *got.Pace)
	}
	if !got.TodaysAllowance.IsZero() {
		t.Errorf("todays_allowance = %s, want 0", got.TodaysAllowance)
	}
}

func TestCalculateIgnoresAFutureDatedRefundForThePool(t *testing.T) {
	// P' = P - max(S_future, 0): a refund dated in the future never raises
	// the Available Pool or Today's Allowance (#155 R3).
	got, err := trajectory.Calculate(trajectory.Inputs{
		DailyPool:   decimal.NewFromInt(300),
		PeriodDays:  10,
		DaysElapsed: 0,
		FutureSpend: decimal.NewFromInt(-50),
		Mode:        trajectory.ModeAdaptive,
		Parameters:  trajectory.DefaultParameters(),
	})
	if err != nil {
		t.Fatalf("Calculate: %v", err)
	}
	if got.AvailablePool.StringFixed(4) != "300.0000" || got.TodaysAllowance.StringFixed(4) != "30.0000" {
		t.Errorf("available_pool %s, todays_allowance %s; want 300.0000 and 30.0000", got.AvailablePool, got.TodaysAllowance)
	}
}

func TestNewTargetLineRejectsNonPositivePeriodDays(t *testing.T) {
	for _, days := range []int{0, -1} {
		if _, err := trajectory.NewTargetLine(days, decimal.NewFromInt(100)); err == nil {
			t.Fatalf("want an error for period_days = %d", days)
		}
	}
}

func TestTheTargetLineIsStraightFromDayZeroToThePool(t *testing.T) {
	line, err := trajectory.NewTargetLine(30, decimal.NewFromInt(6000000))
	if err != nil {
		t.Fatalf("NewTargetLine: %v", err)
	}
	for day, want := range map[int]*big.Rat{0: big.NewRat(0, 1), 15: big.NewRat(3000000, 1), 30: big.NewRat(6000000, 1)} {
		if got := line.ThroughDay(day); got.Cmp(want) != 0 {
			t.Errorf("T(%d) = %s, want %s", day, got.RatString(), want.RatString())
		}
	}
	if got := line.At(15).StringFixed(4); got != "3000000.0000" {
		t.Errorf("At(15) = %s, want 3000000.0000", got)
	}
	if got := line.Slope(); got.Cmp(big.NewRat(200000, 1)) != 0 {
		t.Errorf("Slope() = %s, want 200000", got.RatString())
	}
	if got := line.Baseline().StringFixed(4); got != "200000.0000" {
		t.Errorf("Baseline() = %s, want 200000.0000", got)
	}
}

func TestAPoolAtOrBelowZeroIsAFlatLineAtZero(t *testing.T) {
	for _, pool := range []int64{0, -1000000} {
		line, err := trajectory.NewTargetLine(30, decimal.NewFromInt(pool))
		if err != nil {
			t.Fatalf("NewTargetLine: %v", err)
		}
		if line.Slope().Sign() != 0 || line.ThroughDay(30).Sign() != 0 || !line.Baseline().IsZero() {
			t.Errorf("a pool of %d: slope %s, T(30) %s; want a flat line at zero", pool, line.Slope().RatString(), line.ThroughDay(30).RatString())
		}
	}
}
