package dashboard_test

import (
	"encoding/json"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/trajectory"
)

// Buffer Days is on the wire exactly where Trajectory Variance is (#155 R7,
// overruled by the maintainer so Home can state the pace in days), mapped from
// the calculation's own half-up figure and never recomputed here.

func assemblyWithPace(daysElapsed int, pace *trajectory.Pace) dashboard.Assembly {
	return dashboard.Assembly{
		PeriodDays:  30,
		DaysElapsed: daysElapsed,
		Figures:     trajectory.Figures{Pace: pace},
	}
}

func pace(variance, buffer string) *trajectory.Pace {
	return &trajectory.Pace{
		BaselineDailyBudget: decimal.RequireFromString("100000"),
		TrajectoryVariance:  decimal.RequireFromString(variance),
		BufferDays:          decimal.RequireFromString(buffer),
		State:               trajectory.StateAfloat,
	}
}

func TestBufferDaysIsTheCalculationsFigureAtFourDecimalsKeepingItsSign(t *testing.T) {
	for _, tc := range []struct{ buffer, want string }{
		{"13", "13.0000"},    // a whole number of days is still four decimals, never trimmed
		{"-1.5", "-1.5000"},  // behind pace keeps its sign
		{"0", "0.0000"},      // zero is sent, not omitted: the variance is there
		{"9.3106", "9.3106"}, // the calculation's half-up figure, carried as it is
		{"-0.0001", "-0.0001"},
	} {
		got := assemblyWithPace(13, pace("1300000", tc.buffer)).TrajectoryOnTheWireForTest()
		if got.BufferDays == nil {
			t.Fatalf("buffer %s: buffer_days is absent, want %s", tc.buffer, tc.want)
		}
		if *got.BufferDays != tc.want {
			t.Errorf("buffer %s: buffer_days = %s, want %s", tc.buffer, *got.BufferDays, tc.want)
		}
		if got.TrajectoryVariance == nil {
			t.Errorf("buffer %s: buffer_days is present but trajectory_variance is not", tc.buffer)
		}
	}
}

func TestBufferDaysIsOmittedWhereTheVarianceIs(t *testing.T) {
	for name, a := range map[string]dashboard.Assembly{
		// On the Period's first day nothing has settled: the pace is there for
		// the State (a plain afloat) and there is no variance, so no days of it.
		"the Period's first day": assemblyWithPace(0, pace("0", "0")),
		// Fully committed: no baseline in force, so no pace at all.
		"fully committed": assemblyWithPace(13, nil),
	} {
		got := a.TrajectoryOnTheWireForTest()
		if got.TrajectoryVariance != nil || got.BufferDays != nil {
			t.Errorf("%s: trajectory_variance = %v, buffer_days = %v, want both absent", name, got.TrajectoryVariance, got.BufferDays)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(raw, &keys); err != nil {
			t.Fatal(err)
		}
		if _, there := keys["buffer_days"]; there {
			t.Errorf("%s: buffer_days is in %s, want the key absent and never null", name, raw)
		}
	}
}

func TestBufferDaysIsAJSONStringOnTheWire(t *testing.T) {
	raw, err := json.Marshal(assemblyWithPace(13, pace("-1500000", "-15")).TrajectoryOnTheWireForTest())
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	if v, ok := keys["buffer_days"].(string); !ok || v != "-15.0000" {
		t.Errorf("buffer_days = %#v in %s, want the string \"-15.0000\", never a JSON number", keys["buffer_days"], raw)
	}
}
