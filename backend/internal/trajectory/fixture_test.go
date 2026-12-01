package trajectory_test

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/trajectory"
)

// The trajectory calculation as pinned by contract/testdata/trajectory.json
// (BOOTSTRAP.md §11 step 8, issue #73). The suite keeps no copy of the
// numbers: every expected value below is decoded from the fixture.
type fixture struct {
	Parameters struct {
		WarmUpDays         int    `json:"warm_up_days"`
		DriftingBelow      string `json:"drifting_below"`
		TakingOnWaterBelow string `json:"taking_on_water_below"`
	} `json:"parameters"`
	Figures    []figureRow  `json:"figures"`
	TargetLine []targetLine `json:"target_line"`
	Settled    []settledRow `json:"settled"`
}

// settledRow is a past Period's outcome (#172 ruling 6): no Today, no days
// elapsed and no today's or future spend, every day having settled.
type settledRow struct {
	Name   string `json:"name"`
	Inputs struct {
		DailyPool    string `json:"daily_pool"`
		PeriodDays   int    `json:"period_days"`
		SettledSpend string `json:"settled_spend"`
	} `json:"inputs"`
	Expected struct {
		FullyCommitted      bool   `json:"fully_committed"`
		BaselineDailyBudget string `json:"baseline_daily_budget"`
		TrajectoryVariance  string `json:"trajectory_variance"`
		BufferDays          string `json:"buffer_days"`
		State               string `json:"state"`
	} `json:"expected"`
}

type figureRow struct {
	Name   string `json:"name"`
	Inputs struct {
		DailyPool    string `json:"daily_pool"`
		PeriodDays   int    `json:"period_days"`
		DaysElapsed  int    `json:"days_elapsed"`
		SettledSpend string `json:"settled_spend"`
		TodaySpend   string `json:"today_spend"`
		FutureSpend  string `json:"future_spend"`
		Mode         string `json:"mode"`

		// Per-row overrides of the fixture-wide parameters. Pointers so a row
		// that doesn't mention a field falls back to the fixture default
		// rather than to Go's zero value.
		WarmUpDays         *int    `json:"warm_up_days"`
		DriftingBelow      *string `json:"drifting_below"`
		TakingOnWaterBelow *string `json:"taking_on_water_below"`
	} `json:"inputs"`
	Expected struct {
		// FullyCommitted: the baseline in force is zero, so there is no
		// State, baseline or variance; those keys are then absent.
		FullyCommitted      bool    `json:"fully_committed"`
		BaselineDailyBudget string  `json:"baseline_daily_budget"`
		AvailablePool       string  `json:"available_pool"`
		TodaysAllowance     string  `json:"todays_allowance"`
		LeftToSpendToday    string  `json:"left_to_spend_today"`
		ForwardDailyRate    *string `json:"forward_daily_rate"`
		TrajectoryVariance  string  `json:"trajectory_variance"`
		BufferDays          string  `json:"buffer_days"`
		State               string  `json:"state"`
	} `json:"expected"`
}

type targetLine struct {
	Name   string `json:"name"`
	Inputs struct {
		PeriodDays int    `json:"period_days"`
		DailyPool  string `json:"daily_pool"`
	} `json:"inputs"`
	Expected struct {
		Points []struct {
			Day      int    `json:"day"`
			Target   string `json:"target"`
			Baseline string `json:"baseline"`
		} `json:"points"`
	} `json:"expected"`
}

// loadFixture fails the test outright on anything that would let a fixture
// section pass silently empty or unread — a fixture that asserts nothing
// looks like coverage.
func loadFixture(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("../../../contract/testdata/trajectory.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx fixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if len(fx.Figures) == 0 {
		t.Fatal("fixture `figures` is empty: a fixture that asserts nothing looks like coverage")
	}
	if len(fx.TargetLine) == 0 {
		t.Fatal("fixture `target_line` is empty: a fixture that asserts nothing looks like coverage")
	}
	if len(fx.Settled) == 0 {
		t.Fatal("fixture `settled` is empty: a fixture that asserts nothing looks like coverage")
	}
	if fx.Parameters.WarmUpDays == 0 {
		t.Fatal("fixture `parameters.warm_up_days` is missing or zero")
	}
	return fx
}

func mustDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	if err != nil {
		t.Fatalf("parse decimal %q: %v", s, err)
	}
	return d
}

func parametersFor(t *testing.T, fx fixture, row figureRow) trajectory.Parameters {
	t.Helper()
	params := trajectory.DefaultParameters()
	params.WarmUpDays = fx.Parameters.WarmUpDays
	params.DriftingBelow = mustDecimal(t, fx.Parameters.DriftingBelow)
	params.TakingOnWaterBelow = mustDecimal(t, fx.Parameters.TakingOnWaterBelow)

	if row.Inputs.WarmUpDays != nil {
		params.WarmUpDays = *row.Inputs.WarmUpDays
	}
	if row.Inputs.DriftingBelow != nil {
		params.DriftingBelow = mustDecimal(t, *row.Inputs.DriftingBelow)
	}
	if row.Inputs.TakingOnWaterBelow != nil {
		params.TakingOnWaterBelow = mustDecimal(t, *row.Inputs.TakingOnWaterBelow)
	}
	return params
}

// inputsFor builds Calculate's inputs the way the dashboard does: the Daily
// Pool in force, which is the Period's one Budget, and nothing about when it
// changed.
func inputsFor(t *testing.T, fx fixture, row figureRow) trajectory.Inputs {
	t.Helper()
	return trajectory.Inputs{
		DailyPool:    mustDecimal(t, row.Inputs.DailyPool),
		PeriodDays:   row.Inputs.PeriodDays,
		DaysElapsed:  row.Inputs.DaysElapsed,
		SettledSpend: mustDecimal(t, row.Inputs.SettledSpend),
		TodaySpend:   mustDecimal(t, row.Inputs.TodaySpend),
		FutureSpend:  mustDecimal(t, row.Inputs.FutureSpend),
		Mode:         trajectory.Mode(row.Inputs.Mode),
		Parameters:   parametersFor(t, fx, row),
	}
}

// TestFiguresMatchTheSharedFixture drives every `figures` row in
// contract/testdata/trajectory.json through Calculate and checks every
// output field, at the exact 4dp string the fixture holds — StringFixed(4)
// mirrors what the wire actually carries (BOOTSTRAP.md §4).
func TestFiguresMatchTheSharedFixture(t *testing.T) {
	fx := loadFixture(t)

	for _, row := range fx.Figures {
		t.Run(row.Name, func(t *testing.T) {
			got, err := trajectory.Calculate(inputsFor(t, fx, row))
			if err != nil {
				t.Fatalf("Calculate: %v", err)
			}

			if s := got.AvailablePool.StringFixed(4); s != row.Expected.AvailablePool {
				t.Errorf("available_pool = %s, want %s", s, row.Expected.AvailablePool)
			}
			if s := got.TodaysAllowance.StringFixed(4); s != row.Expected.TodaysAllowance {
				t.Errorf("todays_allowance = %s, want %s", s, row.Expected.TodaysAllowance)
			}
			if s := got.LeftToSpendToday.StringFixed(4); s != row.Expected.LeftToSpendToday {
				t.Errorf("left_to_spend_today = %s, want %s", s, row.Expected.LeftToSpendToday)
			}
			switch {
			case row.Expected.ForwardDailyRate == nil:
				if got.ForwardDailyRate != nil {
					t.Errorf("forward_daily_rate = %s, want null (r = 1)", got.ForwardDailyRate.StringFixed(4))
				}
			case got.ForwardDailyRate == nil:
				t.Errorf("forward_daily_rate = null, want %s", *row.Expected.ForwardDailyRate)
			default:
				if s := got.ForwardDailyRate.StringFixed(4); s != *row.Expected.ForwardDailyRate {
					t.Errorf("forward_daily_rate = %s, want %s", s, *row.Expected.ForwardDailyRate)
				}
			}

			if row.Expected.FullyCommitted {
				if got.Pace != nil {
					t.Errorf("pace = %+v, want none: fully committed has no State, baseline or variance", *got.Pace)
				}
				if row.Expected.State != "" || row.Expected.BaselineDailyBudget != "" || row.Expected.TrajectoryVariance != "" || row.Expected.BufferDays != "" {
					t.Error("a fully_committed row must not carry baseline, variance, buffer or state")
				}
				return
			}
			if got.Pace == nil {
				t.Fatal("pace = none, want one (the baseline in force is not zero)")
			}
			if row.Expected.State == "" || row.Expected.BaselineDailyBudget == "" {
				t.Fatal("a row with a pace must carry baseline_daily_budget and state: a fixture that asserts nothing looks like coverage")
			}
			if s := got.Pace.BaselineDailyBudget.StringFixed(4); s != row.Expected.BaselineDailyBudget {
				t.Errorf("baseline_daily_budget = %s, want %s", s, row.Expected.BaselineDailyBudget)
			}
			if s := got.Pace.TrajectoryVariance.StringFixed(4); s != row.Expected.TrajectoryVariance {
				t.Errorf("trajectory_variance = %s, want %s", s, row.Expected.TrajectoryVariance)
			}
			if s := got.Pace.BufferDays.StringFixed(4); s != row.Expected.BufferDays {
				t.Errorf("buffer_days = %s, want %s", s, row.Expected.BufferDays)
			}
			if string(got.Pace.State) != row.Expected.State {
				t.Errorf("state = %s, want %s", got.Pace.State, row.Expected.State)
			}
		})
	}
}

// TestTrajectoryVarianceIsRTimesTheGapBetweenAllowanceAndBaseline is the
// cross-check from #155 (R2), which ruling A of #172 makes unconditional: the
// line is straight and ends on P, so T(e) = P - r x B and V = r x (A_adaptive -
// B) for every row with a Baseline and nothing future-dated. It is computed
// here in exact rationals from the inputs alone, never from Calculate's own A,
// so a line that drifted from its endpoint fails it.
func TestTrajectoryVarianceIsRTimesTheGapBetweenAllowanceAndBaseline(t *testing.T) {
	fx := loadFixture(t)

	checked := 0
	for _, row := range fx.Figures {
		if row.Expected.FullyCommitted || mustDecimal(t, row.Inputs.FutureSpend).Sign() != 0 {
			continue
		}
		in := inputsFor(t, fx, row)

		t.Run(row.Name, func(t *testing.T) {
			got, err := trajectory.Calculate(in)
			if err != nil {
				t.Fatalf("Calculate: %v", err)
			}
			baseline := new(big.Rat).Quo(in.DailyPool.Rat(), big.NewRat(int64(in.PeriodDays), 1))
			r := big.NewRat(int64(in.PeriodDays-in.DaysElapsed), 1)
			adaptive := new(big.Rat).Quo(new(big.Rat).Sub(in.DailyPool.Rat(), in.SettledSpend.Rat()), r)
			want := new(big.Rat).Mul(r, new(big.Rat).Sub(adaptive, baseline))

			// Calculate rounds V half-up at 4dp, so it lies within half a unit
			// of the last place of the exact value.
			diff := new(big.Rat).Sub(got.Pace.TrajectoryVariance.Rat(), want)
			if diff.Abs(diff).Cmp(big.NewRat(1, 20000)) > 0 {
				t.Errorf("V = %s, want r x (A - B) = %s", got.Pace.TrajectoryVariance.StringFixed(4), want.FloatString(8))
			}
		})
		checked++
	}
	if checked < 30 {
		t.Fatalf("only %d rows qualified for the cross-check", checked)
	}
}

// TestAPoolAtOrBelowZeroIsFullyCommittedAndOnlyThen holds the one rule that
// ruling A leaves for "fully committed": no Baseline, no State, no variance
// exactly when P <= 0. A change of the Budget is no longer a way to get there.
func TestAPoolAtOrBelowZeroIsFullyCommittedAndOnlyThen(t *testing.T) {
	fx := loadFixture(t)

	committed := 0
	for _, row := range fx.Figures {
		t.Run(row.Name, func(t *testing.T) {
			got, err := trajectory.Calculate(inputsFor(t, fx, row))
			if err != nil {
				t.Fatalf("Calculate: %v", err)
			}
			wantNone := mustDecimal(t, row.Inputs.DailyPool).Sign() <= 0
			if wantNone != (got.Pace == nil) {
				t.Errorf("pace is none = %v, want %v for a Daily Pool of %s", got.Pace == nil, wantNone, row.Inputs.DailyPool)
			}
		})
		if mustDecimal(t, row.Inputs.DailyPool).Sign() <= 0 {
			committed++
		}
	}
	if committed < 3 {
		t.Fatalf("only %d fixture rows have a pool at or below zero", committed)
	}
}

// TestTargetLineMatchesTheSharedFixture drives every `target_line` row: the
// cumulative target at the days it names (half-up at 4dp, T(0) = 0) and the
// slope, floored and clamped at zero, on every one of them.
func TestTargetLineMatchesTheSharedFixture(t *testing.T) {
	fx := loadFixture(t)

	for _, row := range fx.TargetLine {
		t.Run(row.Name, func(t *testing.T) {
			if len(row.Expected.Points) == 0 {
				t.Fatal("target_line row has no `expected.points`: a fixture that asserts nothing looks like coverage")
			}
			line, err := trajectory.NewTargetLine(row.Inputs.PeriodDays, mustDecimal(t, row.Inputs.DailyPool))
			if err != nil {
				t.Fatalf("NewTargetLine: %v", err)
			}
			for _, p := range row.Expected.Points {
				if s := line.At(p.Day).StringFixed(4); s != p.Target {
					t.Errorf("At(%d) = %s, want %s", p.Day, s, p.Target)
				}
				if s := line.Baseline().StringFixed(4); s != p.Baseline {
					t.Errorf("Baseline() = %s, want %s (day %d)", s, p.Baseline, p.Day)
				}
			}
		})
	}
}

// TestEveryFixtureLineIsStraightAndNeverFalls holds, over every line the
// fixture builds and at every day, not only the days a row asserts, that the
// line is straight (one slope), starts at zero, never falls and ends on the
// pool, or stays flat at zero when the pool is at or below it.
func TestEveryFixtureLineIsStraightAndNeverFalls(t *testing.T) {
	fx := loadFixture(t)

	check := func(t *testing.T, pool string, days int) {
		t.Helper()
		line, err := trajectory.NewTargetLine(days, mustDecimal(t, pool))
		if err != nil {
			t.Fatalf("NewTargetLine: %v", err)
		}
		if line.ThroughDay(0).Sign() != 0 {
			t.Errorf("T(0) = %s, want 0", line.ThroughDay(0).RatString())
		}
		if line.Slope().Sign() < 0 {
			t.Errorf("slope %s is negative", line.Slope().RatString())
		}
		prev := line.ThroughDay(0)
		for d := 1; d <= days; d++ {
			cur := line.ThroughDay(d)
			if step := new(big.Rat).Sub(cur, prev); step.Cmp(line.Slope()) != 0 {
				t.Errorf("T(%d) - T(%d) = %s, want the one slope %s", d, d-1, step.RatString(), line.Slope().RatString())
			}
			prev = cur
		}
		want := mustDecimal(t, pool).Rat()
		if want.Sign() < 0 {
			want = new(big.Rat)
		}
		if prev.Cmp(want) != 0 {
			t.Errorf("T(%d) = %s, want the pool %s", days, prev.RatString(), want.RatString())
		}
	}

	for _, row := range fx.TargetLine {
		t.Run(row.Name, func(t *testing.T) { check(t, row.Inputs.DailyPool, row.Inputs.PeriodDays) })
	}
	for _, row := range fx.Figures {
		t.Run(row.Name, func(t *testing.T) { check(t, row.Inputs.DailyPool, row.Inputs.PeriodDays) })
	}
}

// TestDefaultParametersMatchTheFixture pins the defaults a caller gets with no
// configuration to the fixture's `parameters` (#155 R1). Every other test
// overwrites Parameters from the fixture, so without this a default could
// drift from it unseen.
func TestDefaultParametersMatchTheFixture(t *testing.T) {
	fx := loadFixture(t)
	got := trajectory.DefaultParameters()

	if got.WarmUpDays != fx.Parameters.WarmUpDays {
		t.Errorf("WarmUpDays = %d, fixture warm_up_days = %d", got.WarmUpDays, fx.Parameters.WarmUpDays)
	}
	if want := mustDecimal(t, fx.Parameters.DriftingBelow); !got.DriftingBelow.Equal(want) {
		t.Errorf("DriftingBelow = %s, fixture drifting_below = %s", got.DriftingBelow, want)
	}
	if want := mustDecimal(t, fx.Parameters.TakingOnWaterBelow); !got.TakingOnWaterBelow.Equal(want) {
		t.Errorf("TakingOnWaterBelow = %s, fixture taking_on_water_below = %s", got.TakingOnWaterBelow, want)
	}
}

// TestSettledMatchesTheSharedFixture drives every `settled` row through
// Settled: a past Period read with every day settled (e = D, V = P - S, no
// warm-up), at the exact 4dp strings the fixture holds.
func TestSettledMatchesTheSharedFixture(t *testing.T) {
	fx := loadFixture(t)

	for _, row := range fx.Settled {
		t.Run(row.Name, func(t *testing.T) {
			pace, err := trajectory.Settled(trajectory.SettledInputs{
				DailyPool:    mustDecimal(t, row.Inputs.DailyPool),
				PeriodDays:   row.Inputs.PeriodDays,
				SettledSpend: mustDecimal(t, row.Inputs.SettledSpend),
				Parameters:   parametersFor(t, fx, figureRow{}),
			})
			if err != nil {
				t.Fatalf("Settled: %v", err)
			}
			if row.Expected.FullyCommitted {
				if pace != nil {
					t.Fatalf("pace = %+v, want none: a pool at or below zero is fully committed", *pace)
				}
				if row.Expected.State != "" || row.Expected.BaselineDailyBudget != "" || row.Expected.TrajectoryVariance != "" || row.Expected.BufferDays != "" {
					t.Fatal("a fully_committed row must not carry baseline, variance, buffer or state")
				}
				return
			}
			if pace == nil {
				t.Fatal("pace = none, want one (the pool is above zero)")
			}
			if row.Expected.State == "" || row.Expected.BaselineDailyBudget == "" {
				t.Fatal("a row with a pace must carry baseline_daily_budget and state: a fixture that asserts nothing looks like coverage")
			}
			if s := pace.BaselineDailyBudget.StringFixed(4); s != row.Expected.BaselineDailyBudget {
				t.Errorf("baseline_daily_budget = %s, want %s", s, row.Expected.BaselineDailyBudget)
			}
			if s := pace.TrajectoryVariance.StringFixed(4); s != row.Expected.TrajectoryVariance {
				t.Errorf("trajectory_variance = %s, want %s", s, row.Expected.TrajectoryVariance)
			}
			if s := pace.BufferDays.StringFixed(4); s != row.Expected.BufferDays {
				t.Errorf("buffer_days = %s, want %s", s, row.Expected.BufferDays)
			}
			if string(pace.State) != row.Expected.State {
				t.Errorf("state = %s, want %s", pace.State, row.Expected.State)
			}
		})
	}
}

// A Period that is over has had its days: the warm-up never pins a settled
// State, whatever the parameter says, and an Afloat reading is the exact V
// against -B and nothing else.
func TestSettledHasNoWarmUp(t *testing.T) {
	params := trajectory.DefaultParameters()
	params.WarmUpDays = 1000
	pace, err := trajectory.Settled(trajectory.SettledInputs{
		DailyPool:    mustDecimal(t, "6000000"),
		PeriodDays:   30,
		SettledSpend: mustDecimal(t, "6600000.0001"),
		Parameters:   params,
	})
	if err != nil {
		t.Fatalf("Settled: %v", err)
	}
	if pace == nil || pace.State != trajectory.StateTakingOnWater {
		t.Fatalf("pace = %+v, want taking_on_water: a warm-up of 1000 days must not pin a past Period afloat", pace)
	}
}

// V = P - S for every row with a baseline, from the inputs alone in exact
// rationals and never from Settled's own output, so a line that drifted from
// its endpoint fails it. The Variance is half-up, so within half a unit of the
// exact value, and Buffer Days is V over the exact baseline.
func TestSettledVarianceIsThePoolLessTheSpend(t *testing.T) {
	fx := loadFixture(t)

	checked := 0
	for _, row := range fx.Settled {
		if row.Expected.FullyCommitted {
			continue
		}
		p, s := mustDecimal(t, row.Inputs.DailyPool).Rat(), mustDecimal(t, row.Inputs.SettledSpend).Rat()
		wantV := new(big.Rat).Sub(p, s)
		gotV := mustDecimal(t, row.Expected.TrajectoryVariance).Rat()
		if diff := new(big.Rat).Sub(gotV, wantV); diff.Abs(diff).Cmp(big.NewRat(1, 20000)) > 0 {
			t.Errorf("%s: V = %s, want P - S = %s", row.Name, row.Expected.TrajectoryVariance, wantV.FloatString(8))
		}
		baseline := new(big.Rat).Quo(p, big.NewRat(int64(row.Inputs.PeriodDays), 1))
		wantBuffer := new(big.Rat).Quo(wantV, baseline)
		gotBuffer := mustDecimal(t, row.Expected.BufferDays).Rat()
		if diff := new(big.Rat).Sub(gotBuffer, wantBuffer); diff.Abs(diff).Cmp(big.NewRat(1, 20000)) > 0 {
			t.Errorf("%s: buffer_days = %s, want V/B = %s", row.Name, row.Expected.BufferDays, wantBuffer.FloatString(8))
		}
		checked++
	}
	if checked < 10 {
		t.Fatalf("only %d settled rows qualified for the cross-check", checked)
	}
}

func TestSettledRefusesAPeriodWithNoDays(t *testing.T) {
	_, err := trajectory.Settled(trajectory.SettledInputs{
		DailyPool:  mustDecimal(t, "1000"),
		PeriodDays: 0,
		Parameters: trajectory.DefaultParameters(),
	})
	if err == nil {
		t.Fatal("Settled accepted a Period of zero days")
	}
}
