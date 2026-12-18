package dashboard_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/trajectory"
)

// The chart's points on a line and a fold built by hand: no database, so every
// expected number is the one worked out on paper below it.

func lineOf(t *testing.T, days int, pool string) trajectory.TargetLine {
	t.Helper()
	line, err := trajectory.NewTargetLine(days, decimal.RequireFromString(pool))
	if err != nil {
		t.Fatalf("NewTargetLine: %v", err)
	}
	return line
}

func byDay(t *testing.T, pairs ...string) map[period.Date]decimal.Decimal {
	t.Helper()
	out := map[period.Date]decimal.Decimal{}
	for i := 0; i < len(pairs); i += 2 {
		d, err := period.ParseDate(pairs[i])
		if err != nil {
			t.Fatal(err)
		}
		out[d] = decimal.RequireFromString(pairs[i+1])
	}
	return out
}

// pointRows reads the points as a test writes them: "date target actual" per
// point, "-" for an absent actual and "*" on the one in progress.
func pointRows(points []api.ChartPoint) []string {
	var out []string
	for _, p := range points {
		actual, mark := "-", ""
		if p.Actual != nil {
			actual = *p.Actual
		}
		if p.InProgress != nil {
			mark = fmt.Sprintf("*%v", *p.InProgress)
		}
		out = append(out, fmt.Sprintf("%s %s %s%s", p.Date.Format("2006-01-02"), p.Target, actual, mark))
	}
	return out
}

func chartOf(t *testing.T, today string, line trajectory.TargetLine, spend map[period.Date]decimal.Decimal) []api.ChartPoint {
	t.Helper()
	at := positionOf(t, today)
	return dashboard.ChartPoints(line, at.Period, at.Today, spend, nil)
}

func TestTheChartHasOnePointForEveryDayOfThePeriodInOrder(t *testing.T) {
	for _, today := range []string{"2026-11-01", "2026-11-15", "2026-11-30"} {
		points := chartOf(t, today, lineOf(t, 30, "3000000"), nil)
		if len(points) != 30 {
			t.Fatalf("Today %s: %d points, want the Period's 30 days", today, len(points))
		}
		if first, last := points[0].Date.Format("2006-01-02"), points[29].Date.Format("2006-01-02"); first != "2026-11-01" || last != "2026-11-30" {
			t.Errorf("Today %s: runs %s to %s, want the Period's first day to its last", today, first, last)
		}
		for i := 1; i < len(points); i++ {
			if !points[i].Date.After(points[i-1].Date.Time) {
				t.Fatalf("Today %s: point %d is not after point %d", today, i, i-1)
			}
		}
	}
}

// Day j's target is 100.000 x j, read at the end of the day, so the first point
// is one day's worth. The actual is what has been spent through the day, a
// refund subtracting, and Today's point is the one in progress; nothing after
// it has an actual, whatever is dated there.
func TestTheActualIsCumulativeThroughTodayAndAbsentAfterIt(t *testing.T) {
	spend := byDay(t,
		"2026-11-01", "50000",
		"2026-11-02", "-20000", // a refund subtracts
		"2026-11-04", "30000", // Today
		"2026-11-06", "99999", // future-dated: on no point before its date
		"2026-11-09", "-500000", // a future refund lowers nothing
	)
	got := pointRows(chartOf(t, "2026-11-04", lineOf(t, 30, "3000000"), spend))

	want := []string{
		"2026-11-01 100000.0000 50000.0000",
		"2026-11-02 200000.0000 30000.0000",
		"2026-11-03 300000.0000 30000.0000", // a day with nothing carries the total
		"2026-11-04 400000.0000 60000.0000*true",
		"2026-11-05 500000.0000 -",
		"2026-11-06 600000.0000 -",
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("point %d = %q, want %q", i+1, got[i], w)
		}
	}
	if last := got[29]; last != "2026-11-30 3000000.0000 -" {
		t.Errorf("last point = %q: the target reaches the Daily Pool on the Period's last day and the actual is absent", last)
	}
	var marked, withActual int
	for _, p := range chartOf(t, "2026-11-04", lineOf(t, 30, "3000000"), spend) {
		if p.InProgress != nil {
			marked++
		}
		if p.Actual != nil {
			withActual++
		}
	}
	if marked != 1 || withActual != 4 {
		t.Errorf("%d points in progress and %d with an actual, want 1 and 4 (days 1 to Today)", marked, withActual)
	}
}

// Day one and the last day: Today is the first or the last point.
func TestTodayOnTheFirstAndOnTheLastDayIsTheOnePointInProgress(t *testing.T) {
	first := chartOf(t, "2026-11-01", lineOf(t, 30, "3000000"), byDay(t, "2026-11-01", "7", "2026-11-02", "9"))
	if g := pointRows(first)[0]; g != "2026-11-01 100000.0000 7.0000*true" {
		t.Errorf("day one = %q", g)
	}
	if first[1].Actual != nil || first[1].InProgress != nil {
		t.Errorf("day two = %+v, want a target and nothing else: its Expense is dated in the future", first[1])
	}
	last := chartOf(t, "2026-11-30", lineOf(t, 30, "3000000"), byDay(t, "2026-11-01", "7", "2026-11-30", "9"))
	if g := pointRows(last)[29]; g != "2026-11-30 3000000.0000 16.0000*true" {
		t.Errorf("last day = %q", g)
	}
	for i, p := range last[:29] {
		if p.InProgress != nil {
			t.Errorf("point %d is in progress, only Today's is", i+1)
		}
	}
}

// The target is the line's own value, half-up at four decimals from the exact
// rational and never accumulated from rounded steps: 1.000.000 / 30 is
// 33333.3333... a day, so 66666.666... reads ...6667 and 100.000 is exact.
func TestTheTargetIsTheExactLineRoundedHalfUpAtFourDecimals(t *testing.T) {
	got := pointRows(chartOf(t, "2026-11-01", lineOf(t, 30, "1000000"), nil))
	for i, want := range map[int]string{0: "33333.3333", 1: "66666.6667", 2: "100000.0000", 3: "133333.3333", 29: "1000000.0000"} {
		if g := strings.Fields(got[i])[1]; g != want {
			t.Errorf("point %d target = %s, want %s", i+1, g, want)
		}
	}
}

// A Period has one Budget, so the line is one straight stretch:
// 3.000.000 a Period is 100.000 a day from the first day to the last, and a Budget
// that was cut to 500.000 on day 21 (or raised on day 11) is read as the pool it
// is now: the whole line is 500.000 / 30 a day, with no kink at the change.
func TestTheTargetIsOneStraightLineToTheLatestPool(t *testing.T) {
	for _, tc := range []struct {
		pool    string
		targets map[int]string
	}{
		{"3000000", map[int]string{1: "100000.0000", 10: "1000000.0000", 11: "1100000.0000", 20: "2000000.0000", 21: "2100000.0000", 30: "3000000.0000"}},
		{"500000", map[int]string{1: "16666.6667", 10: "166666.6667", 11: "183333.3333", 20: "333333.3333", 21: "350000.0000", 30: "500000.0000"}},
	} {
		line := lineOf(t, 30, tc.pool)
		got := pointRows(chartOf(t, "2026-11-30", line, nil))
		for day, want := range tc.targets {
			if g := strings.Fields(got[day-1])[1]; g != want {
				t.Errorf("pool %s: day %d target = %s, want %s", tc.pool, day, g, want)
			}
		}
		prev := decimal.Zero
		for _, p := range chartOf(t, "2026-11-30", line, nil) {
			cur := decimal.RequireFromString(p.Target)
			if cur.LessThan(prev) {
				t.Fatalf("the target falls from %s to %s on %s", prev, cur, p.Date.Format("2006-01-02"))
			}
			prev = cur
		}
	}
}

// Fully committed: a Daily Pool at or below zero is a flat target at zero. The
// chart is still drawn, and the actual still counts.
func TestAFullyCommittedPeriodHasAFlatTargetAtZeroAndStillHasItsActual(t *testing.T) {
	got := pointRows(chartOf(t, "2026-11-03", lineOf(t, 30, "-1000000"), byDay(t, "2026-11-02", "40000")))
	for i, want := range []string{
		"2026-11-01 0.0000 0.0000",
		"2026-11-02 0.0000 40000.0000",
		"2026-11-03 0.0000 40000.0000*true",
		"2026-11-04 0.0000 -",
	} {
		if got[i] != want {
			t.Errorf("point %d = %q, want %q", i+1, got[i], want)
		}
	}
	if last := got[29]; last != "2026-11-30 0.0000 -" {
		t.Errorf("last point = %q, want the line flat at zero to the end", last)
	}
}

// A Commitment Category's Expense is in no daily figure, so it is on no point;
// an uncategorised one is Daily and is. The rows go through the fold the
// dashboard uses, which is what the chart's spend is.
func TestACommitmentsSpendIsOnNoPointAndAnUncategorisedOneIs(t *testing.T) {
	at := positionOf(t, "2026-11-10")
	food, rent, wallet := uid(1), uid(2), uid(10)
	spend, err := dashboard.FoldSpend([]db.PeriodSpendRow{
		spendRow(t, "2026-11-03", food, "Food", true, "daily", wallet, "Wallet", "1000"),
		spendRow(t, "2026-11-03", rent, "Rent", true, "commitment", wallet, "Wallet", "3000000"),
		spendRow(t, "2026-11-04", uuid.UUID{}, "", true, "daily", wallet, "Wallet", "250"),
	}, at)
	if err != nil {
		t.Fatalf("FoldSpend: %v", err)
	}
	got := pointRows(dashboard.ChartPoints(lineOf(t, 30, "3000000"), at.Period, at.Today, spend.ByDay, spend.ByDayAll))
	if got[2] != "2026-11-03 300000.0000 1000.0000" || got[3] != "2026-11-04 400000.0000 1250.0000" {
		t.Errorf("points 3 and 4 = %q, %q: the rent is in neither and the uncategorised 250 is in the second", got[2], got[3])
	}
}

// A Period of another length is that many points: 31 and a leap February.
func TestThePointsFollowThePeriodsLength(t *testing.T) {
	for _, tc := range []struct {
		day  string
		want int
	}{{"2026-12-05", 31}, {"2028-02-10", 29}, {"2027-02-10", 28}} {
		at := positionOf(t, tc.day)
		points := dashboard.ChartPoints(lineOf(t, at.Period.Days(), "1000000"), at.Period, at.Today, nil, nil)
		if len(points) != tc.want {
			t.Errorf("%s: %d points, want %d", tc.day, len(points), tc.want)
		}
	}
}

// pointSpend reads the points' four spend figures as a test writes them:
// "date actual actual_all day_spent day_spent_all" per point, "-" where absent.
func pointSpend(points []api.ChartPoint) []string {
	str := func(m *api.Money) string {
		if m == nil {
			return "-"
		}
		return *m
	}
	var out []string
	for _, p := range points {
		out = append(out, fmt.Sprintf("%s %s %s %s %s", p.Date.Format("2006-01-02"), str(p.Actual), str(p.ActualAll), str(p.DaySpent), str(p.DaySpentAll)))
	}
	return out
}

// The all-spending series and each day's own spend, from rows folded the way the
// dashboard folds them: a lumpy Commitment on the first day (in the all series
// and no daily figure), a day on which a refund beats the spend (negative, not
// clamped), an uncategorised Expense (Daily), a Commitment refund, and a
// future-dated Expense and refund that are on no point before their date and
// have none of the four after Today.
func TestTheAllSpendingSeriesAndTheDaysOwnSpendAreFoldedFromOneSetOfRows(t *testing.T) {
	at := positionOf(t, "2026-11-05")
	food, rent, wallet := uid(1), uid(2), uid(10)
	spend, err := dashboard.FoldSpend([]db.PeriodSpendRow{
		spendRow(t, "2026-11-01", rent, "Rent", true, "commitment", wallet, "Wallet", "3000000"), // lumpy, day 1
		spendRow(t, "2026-11-01", food, "Food", true, "daily", wallet, "Wallet", "10000"),
		spendRow(t, "2026-11-03", food, "Food", true, "daily", wallet, "Wallet", "-4000"),         // a day of net refund
		spendRow(t, "2026-11-04", uuid.UUID{}, "", true, "daily", wallet, "Wallet", "250"),        // uncategorised is Daily
		spendRow(t, "2026-11-04", rent, "Rent", true, "commitment", wallet, "Wallet", "-500000"),  // a Commitment refund
		spendRow(t, "2026-11-05", food, "Food", true, "daily", wallet, "Wallet", "700"),           // Today
		spendRow(t, "2026-11-07", food, "Food", true, "daily", wallet, "Wallet", "99999"),         // future-dated
		spendRow(t, "2026-11-08", rent, "Rent", true, "commitment", wallet, "Wallet", "-1000000"), // future-dated refund
	}, at)
	if err != nil {
		t.Fatalf("FoldSpend: %v", err)
	}
	got := pointSpend(dashboard.ChartPoints(lineOf(t, 30, "3000000"), at.Period, at.Today, spend.ByDay, spend.ByDayAll))

	want := []string{
		"2026-11-01 10000.0000 3010000.0000 10000.0000 3010000.0000",
		"2026-11-02 10000.0000 3010000.0000 0.0000 0.0000", // a day with nothing is a bar of zero
		"2026-11-03 6000.0000 3006000.0000 -4000.0000 -4000.0000",
		"2026-11-04 6250.0000 2506250.0000 250.0000 -499750.0000",
		"2026-11-05 6950.0000 2506950.0000 700.0000 700.0000",
		"2026-11-06 - - - -",
		"2026-11-07 - - - -",
		"2026-11-08 - - - -",
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("point %d = %q, want %q", i+1, got[i], w)
		}
	}
	// The Commitments' own share of each day, for the stacked bar: the day-1 rent,
	// nothing on days 2 and 3, the refund on the 4th, nothing Today, and no
	// figure at all after Today.
	points := dashboard.ChartPoints(lineOf(t, 30, "3000000"), at.Period, at.Today, spend.ByDay, spend.ByDayAll)
	for i, w := range []string{"3000000.0000", "0.0000", "0.0000", "-500000.0000", "0.0000", ""} {
		got := ""
		if points[i].DaySpentCommitments != nil {
			got = *points[i].DaySpentCommitments
		}
		if got != w {
			t.Errorf("point %d: day_spent_commitments = %q, want %q", i+1, got, w)
		}
	}
}

// A day's spend is the difference of two cumulative points (the first day's is
// its cumulative), and Today's cumulative points are the Totals' figures: the
// invariants the wire promises, over every day, with spending, refunds and gaps.
func TestADaysSpendIsTheDifferenceOfTwoCumulativePoints(t *testing.T) {
	at := positionOf(t, "2026-11-20")
	food, rent, wallet := uid(1), uid(2), uid(10)
	spend, err := dashboard.FoldSpend([]db.PeriodSpendRow{
		spendRow(t, "2026-11-01", rent, "Rent", true, "commitment", wallet, "Wallet", "2500000.5"),
		spendRow(t, "2026-11-02", food, "Food", true, "daily", wallet, "Wallet", "-7"),
		spendRow(t, "2026-11-09", food, "Food", true, "daily", wallet, "Wallet", "1234.5678"),
		spendRow(t, "2026-11-09", rent, "Rent", true, "commitment", wallet, "Wallet", "-0.0001"),
		spendRow(t, "2026-11-20", food, "Food", true, "daily", wallet, "Wallet", "3"),
		spendRow(t, "2026-11-25", rent, "Rent", true, "commitment", wallet, "Wallet", "100"),
	}, at)
	if err != nil {
		t.Fatalf("FoldSpend: %v", err)
	}
	points := dashboard.ChartPoints(lineOf(t, 30, "3000000"), at.Period, at.Today, spend.ByDay, spend.ByDayAll)

	prev, prevAll := decimal.Zero, decimal.Zero
	for i, p := range points {
		if p.Actual == nil {
			if p.ActualAll != nil || p.DaySpent != nil || p.DaySpentAll != nil || p.DaySpentCommitments != nil {
				t.Errorf("point %d has some of the four after Today and not all or none: %+v", i+1, p)
			}
			continue
		}
		if p.ActualAll == nil || p.DaySpent == nil || p.DaySpentAll == nil {
			t.Fatalf("point %d has an actual and not all four: %+v", i+1, p)
		}
		actual, all := decimal.RequireFromString(*p.Actual), decimal.RequireFromString(*p.ActualAll)
		if got := decimal.RequireFromString(*p.DaySpent); !got.Equal(actual.Sub(prev)) {
			t.Errorf("point %d: day_spent %s, want actual less the day before = %s", i+1, got, actual.Sub(prev))
		}
		if got := decimal.RequireFromString(*p.DaySpentAll); !got.Equal(all.Sub(prevAll)) {
			t.Errorf("point %d: day_spent_all %s, want actual_all less the day before = %s", i+1, got, all.Sub(prevAll))
		}
		prev, prevAll = actual, all
		if p.DaySpentCommitments == nil {
			t.Fatalf("point %d has no day_spent_commitments: %+v", i+1, p)
		}
		sum := decimal.RequireFromString(*p.DaySpent).Add(decimal.RequireFromString(*p.DaySpentCommitments))
		if !sum.Equal(decimal.RequireFromString(*p.DaySpentAll)) {
			t.Errorf("point %d: day_spent %s + day_spent_commitments %s = %s, want day_spent_all %s", i+1, *p.DaySpent, *p.DaySpentCommitments, sum, *p.DaySpentAll)
		}
	}
	today := points[19]
	if *today.Actual != spend.Settled.Add(spend.Today).StringFixed(4) {
		t.Errorf("Today's actual = %s, want settled + today = %s", *today.Actual, spend.Settled.Add(spend.Today).StringFixed(4))
	}
	if *today.ActualAll != "2501231.0677" { // 2500000.5 - 7 + 1234.5678 - 0.0001 + 3
		t.Errorf("Today's actual_all = %s, want 2501231.0677", *today.ActualAll)
	}
}

// A day with nothing spent is a bar of zero, present on every day up to Today.
func TestADayOfNothingIsAZeroBarNotAnAbsentOne(t *testing.T) {
	at := positionOf(t, "2026-11-03")
	points := dashboard.ChartPoints(lineOf(t, 30, "3000000"), at.Period, at.Today, nil, nil)
	for i := 0; i < 3; i++ {
		got := pointSpend(points)[i]
		if want := fmt.Sprintf("2026-11-0%d 0.0000 0.0000 0.0000 0.0000", i+1); got != want {
			t.Errorf("point %d = %q, want %q", i+1, got, want)
		}
	}
}
