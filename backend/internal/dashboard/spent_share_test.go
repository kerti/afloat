package dashboard_test

import (
	"encoding/json"
	"regexp"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/dashboard"
)

// Spent Share (CONTEXT.md §Spent Share) is the daily bucket's spend over the
// Daily Pool, a whole percent rounded toward zero, on the digits: the rule the
// client's percentOf applied before the server took it over (28 Nov 2026), so
// every case here is one percentOf answered the same.

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func current(pool, settled, today string) dashboard.Assembly {
	return dashboard.Assembly{
		DailyPool: dec(pool),
		Spend:     dashboard.Spend{Settled: dec(settled), Today: dec(today)},
	}
}

func past(pool, settled string) dashboard.Assembly {
	return dashboard.Assembly{
		DailyPool: dec(pool), Past: true,
		Spend: dashboard.Spend{Settled: dec(settled)},
	}
}

var shareForm = regexp.MustCompile(`^(0|-?[1-9][0-9]{0,23})$`)

var shareCases = []struct {
	name                string
	pool, spent, wantAt string
}{
	{"three quarters", "2000000", "1500000", "75"},
	{"nothing spent is 0, not absent", "2000000", "0", "0"},
	{"99.6 reads 99 and not 100", "1000000", "996000", "99"},
	{"99.9999 still reads 99", "1000000", "999999.9999", "99"},
	{"exactly the whole is 100", "1000000", "1000000", "100"},
	{"a hair over the whole is still 100", "1000000", "1000000.0001", "100"},
	{"past the whole exceeds 100", "1000000", "1320000", "132"},
	{"a pool that does not divide cleanly", "3000000", "1000000", "33"},
	{"a refund makes a negative share, toward zero", "1000000", "-105000", "-10"},
	{"a whole-percent refund keeps its sign", "1000000", "-100000", "-10"},
	{"a refund under one percent is 0, never -0", "1000000", "-9999.9999", "0"},
	{"the smallest refund against a large pool is 0", "9999999.9999", "-0.0001", "0"},
	{"the largest sum against the smallest pool stays exact", "0.0001", "999999999999.9999", "999999999999999900"},
}

func TestSpentShareIsAWholePercentTowardZeroOnTheDigits(t *testing.T) {
	for _, tc := range shareCases {
		t.Run(tc.name, func(t *testing.T) {
			// A current Period counts what has settled and what is spent today,
			// split here so neither alone would answer.
			got := current(tc.pool, "0", tc.spent).TrajectoryOnTheWireForTest()
			if got.SpentShare == nil || *got.SpentShare != tc.wantAt {
				t.Errorf("trajectory spent_share = %v, want %s", deref(got.SpentShare), tc.wantAt)
			}
			if got.SpentShare != nil && !shareForm.MatchString(*got.SpentShare) {
				t.Errorf("trajectory spent_share %q is not a Share's form", *got.SpentShare)
			}
			out := past(tc.pool, tc.spent).OutcomeOnTheWireForTest()
			if out.SpentShare == nil || *out.SpentShare != tc.wantAt {
				t.Errorf("outcome spent_share = %v, want %s", deref(out.SpentShare), tc.wantAt)
			}
		})
	}
}

func deref(s *string) any {
	if s == nil {
		return "absent"
	}
	return *s
}

func TestACurrentPeriodsSpentShareIsWhatHasSettledPlusWhatIsSpentToday(t *testing.T) {
	// 600.000 settled and 150.000 today is the chart's in-progress actual,
	// 750.000, so 75% of a 1.000.000 pool.
	got := current("1000000", "600000", "150000").TrajectoryOnTheWireForTest()
	if got.SpentShare == nil || *got.SpentShare != "75" {
		t.Errorf("spent_share = %v, want 75", deref(got.SpentShare))
	}
	// Today's refund nets against what has settled.
	got = current("1000000", "600000", "-100000").TrajectoryOnTheWireForTest()
	if got.SpentShare == nil || *got.SpentShare != "50" {
		t.Errorf("spent_share = %v, want 50", deref(got.SpentShare))
	}
}

func TestSpentShareIsAbsentWhereTheDailyPoolIsZeroOrBelow(t *testing.T) {
	for _, pool := range []string{"0", "-0.0001", "-500000"} {
		for name, raw := range map[string]any{
			"trajectory": current(pool, "100000", "50000").TrajectoryOnTheWireForTest(),
			"outcome":    past(pool, "100000").OutcomeOnTheWireForTest(),
		} {
			b, err := json.Marshal(raw)
			if err != nil {
				t.Fatal(err)
			}
			var keys map[string]json.RawMessage
			if err := json.Unmarshal(b, &keys); err != nil {
				t.Fatal(err)
			}
			if v, there := keys["spent_share"]; there {
				t.Errorf("pool %s, %s: spent_share = %s, want the key absent and never null", pool, name, v)
			}
		}
	}
}

func TestSpentShareIsAJSONString(t *testing.T) {
	b, err := json.Marshal(current("2000000", "1500000", "0").TrajectoryOnTheWireForTest())
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]any
	if err := json.Unmarshal(b, &keys); err != nil {
		t.Fatal(err)
	}
	if v, ok := keys["spent_share"].(string); !ok || v != "75" {
		t.Errorf("spent_share = %#v in %s, want the string \"75\", never a JSON number", keys["spent_share"], b)
	}
}

func TestTodayElapsedShareIsOnTheTrajectoryAsAStringEvenWhenFullyCommitted(t *testing.T) {
	for name, pool := range map[string]string{"a positive pool": "2000000", "fully committed": "-500000", "a pool of zero": "0"} {
		a := current(pool, "0", "0")
		a.TodayElapsed = 37
		b, err := json.Marshal(a.TrajectoryOnTheWireForTest())
		if err != nil {
			t.Fatal(err)
		}
		var keys map[string]any
		if err := json.Unmarshal(b, &keys); err != nil {
			t.Fatal(err)
		}
		if v, ok := keys["today_elapsed_share"].(string); !ok || v != "37" {
			t.Errorf("%s: today_elapsed_share = %#v in %s, want the string \"37\"", name, keys["today_elapsed_share"], b)
		}
	}
}
