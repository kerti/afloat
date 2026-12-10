package dashboard_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/budget"
)

// A past Period (#172, B-view): `GET /dashboard?period=YYYY-MM`. The answer's
// figures are pinned row by row in contract/testdata/dashboard.json; what is
// here is what a fixture row cannot say: that naming a Period never writes, what
// can and cannot be named, and that another Household's Periods are neither
// listed nor reachable.

// getPeriod is GetDashboard with `period` named, the response left as it is.
func (f fixture) getPeriod(ctx context.Context, t *testing.T, label string) api.GetDashboardResponseObject {
	t.Helper()
	resp, err := f.handlers.GetDashboard(ctx, api.GetDashboardRequestObject{Params: api.GetDashboardParams{Period: &label}})
	if err != nil {
		t.Fatalf("GetDashboard(period=%s) returned an error: %v", label, err)
	}
	return resp
}

func (f fixture) okPeriod(ctx context.Context, t *testing.T, label string) api.Dashboard {
	t.Helper()
	got, ok := f.getPeriod(ctx, t, label).(api.GetDashboard200JSONResponse)
	if !ok {
		t.Fatalf("GetDashboard(period=%s) was not a 200", label)
	}
	return api.Dashboard(got)
}

func wantInvalidPeriod(t *testing.T, resp api.GetDashboardResponseObject) {
	t.Helper()
	got, ok := resp.(api.GetDashboard400JSONResponse)
	if !ok {
		t.Fatalf("response = %#v, want 400", resp)
	}
	if got.Code != api.VALIDATION {
		t.Errorf("code = %s, want VALIDATION", got.Code)
	}
	want := map[string]interface{}{"field": "period", "rule": "invalid"}
	if got.Args == nil || !reflect.DeepEqual(*got.Args, want) {
		t.Errorf("args = %v, want %v", got.Args, want)
	}
}

// tableCounts is how many rows each Period table holds, for every Household:
// "nothing was written" by a request that names another Household's or
// no Household's Period is a statement about the whole table.
func (f fixture) tableCounts(t *testing.T) string {
	t.Helper()
	return f.scan(t, `SELECT (SELECT count(*) FROM budgets) || '/' || (SELECT count(*) FROM monthly_budgets) || '/' || (SELECT count(*) FROM allocations)`)
}

func labels(periods []api.DashboardPeriod) []string {
	out := make([]string, 0, len(periods))
	for _, p := range periods {
		out = append(out, p.YearMonth)
	}
	return out
}

// Today is 2 Dec: the current Period, 2026-12, has never been read, so the one
// write a read may make is still pending. Reading October and November (a gap)
// by name must not make it, nor make November, nor open a write transaction;
// the first read of the current Period does make its own Period and only that.
func TestNamingAPastOrGapPeriodNeverWritesAndOnlyTheCurrentPeriodsFirstReadDoes(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	rent := f.tdb.CreateCategory(t, householdID, "Rent", "commitment")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-10', ?2, money(2000000), '2026-11-23T00:00:00.000Z')`, householdID, rent)
	f.clock.set(t, "2026-12-02T10:00:00+07:00")
	before, counts := f.periodRows(t, householdID), f.tableCounts(t)

	for _, label := range []string{"2026-10", "2026-11", "2026-10", "2026-11"} {
		got := f.okPeriod(ctx, t, label)
		if got.Period.YearMonth != label || got.Period.IsCurrent {
			t.Errorf("period = %+v, want the past Period %s", got.Period, label)
		}
		if want := []string{"2026-10", "2026-11", "2026-12"}; !reflect.DeepEqual(labels(got.Periods), want) {
			t.Errorf("periods = %v, want %v", labels(got.Periods), want)
		}
	}

	if n := f.begins.writes(); n != 0 {
		t.Errorf("write transactions opened by reads of past and gap Periods = %d, want 0", n)
	}
	if after := f.periodRows(t, householdID); after != before {
		t.Errorf("rows changed by reading a past Period:\n%s\n%s", before, after)
	}
	if got := f.tableCounts(t); got != counts {
		t.Errorf("budgets/monthly_budgets/allocations = %s, want %s", got, counts)
	}

	// The current Period's first read: its own Period, carried forward from the
	// nearest earlier one that holds a Budget (October), and nothing else.
	current := f.get(ctx, t)

	if n := f.begins.writes(); n != 1 {
		t.Errorf("write transactions opened by the current Period's first read = %d, want 1", n)
	}
	if got := f.scan(t, `SELECT group_concat(year_month, ',' ORDER BY year_month) FROM budgets WHERE household_id = ?1`, householdID); got != "2026-10,2026-12" {
		t.Errorf("budgets = %q, want the October one and the new December one, and no November", got)
	}
	var hasBudget []bool
	for _, p := range current.Periods {
		hasBudget = append(hasBudget, p.HasBudget)
	}
	if want := []bool{true, false, true}; !reflect.DeepEqual(hasBudget, want) {
		t.Errorf("has_budget = %v, want %v: November is a gap and stays one", hasBudget, want)
	}
}

// Only a label the answer lists can be named. Nothing is written for a refusal,
// including for a Household whose current Period nobody has read.
func TestAPeriodThatIsNotListedIsInvalidAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)
	// Today is the 14th of November: the Period after is the future, and the one
	// before October is before the first Period with a Monthly Budget.
	counts := f.tableCounts(t)

	for name, label := range map[string]string{"the future": "2026-12", "far in the future": "2031-01", "before the first Period": "2026-09", "long before": "2020-02"} {
		t.Run(name, func(t *testing.T) { wantInvalidPeriod(t, f.getPeriod(ctx, t, label)) })
	}

	if n := f.begins.writes(); n != 0 {
		t.Errorf("a refusal opened %d write transactions, want none", n)
	}
	if got := f.tableCounts(t); got != counts {
		t.Errorf("a refusal wrote: %s, want %s", got, counts)
	}
}

// A Household with no Monthly Budget at all lists only the current Period, and an
// earlier label is before its first. An allocation without a Monthly Budget is
// no Budget, so it does not start the list either.
func TestWithNoMonthlyBudgetOnlyTheCurrentPeriodCanBeNamed(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	rent := f.tdb.CreateCategory(t, householdID, "Rent", "commitment")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-08', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-08', ?2, money(1000000), '2026-11-23T00:00:00.000Z')`, householdID, rent)

	wantInvalidPeriod(t, f.getPeriod(ctx, t, "2026-08"))
	wantInvalidPeriod(t, f.getPeriod(ctx, t, "2026-10"))

	got := f.okPeriod(ctx, t, "2026-11")
	if want := []string{"2026-11"}; !reflect.DeepEqual(labels(got.Periods), want) {
		t.Errorf("periods = %v, want %v", labels(got.Periods), want)
	}
	if !got.Period.IsCurrent || got.Period.HasBudget {
		t.Errorf("period = %+v, want the current Period with no Budget", got.Period)
	}
	if got.Trajectory != nil || got.Outcome != nil {
		t.Errorf("a Period with no Monthly Budget answered figures: %+v %+v", got.Trajectory, got.Outcome)
	}
}

// The Household is the authenticated User's, in SQL. Another Household's
// Periods are not in this one's list, are not selectable, and a Period only the
// other one budgeted is a gap here, whose figures are the other one's no more
// than its spending is.
func TestAnotherHouseholdsPeriodsAreNeitherListedNorSelectable(t *testing.T) {
	f := newFixture(t)
	mine, myCtx := f.member(t, "Mine", "a@example.com")
	theirs, theirCtx := f.member(t, "Theirs", "b@example.com")
	for _, month := range []string{"2026-09", "2026-11"} {
		f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, '2026-11-23T00:00:00.000Z')`, mine, month)
		f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, money(3000000), '2026-11-23T00:00:00.000Z')`, mine, month)
	}
	for _, month := range []string{"2026-03", "2026-10", "2026-11"} {
		f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, '2026-11-23T00:00:00.000Z')`, theirs, month)
		f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, money(9000000), '2026-11-23T00:00:00.000Z')`, theirs, month)
	}
	pocket := f.tdb.CreatePocket(t, theirs, "Wallet")
	f.expense(t, theirs, pocket, uuid.UUID{}, "2026-10-12", "700000")

	got := f.okPeriod(myCtx, t, "2026-11")
	if want := []string{"2026-09", "2026-10", "2026-11"}; !reflect.DeepEqual(labels(got.Periods), want) {
		t.Errorf("my periods = %v, want %v", labels(got.Periods), want)
	}
	// 2026-03 is the other Household's first Period, and not mine.
	wantInvalidPeriod(t, f.getPeriod(myCtx, t, "2026-03"))
	// 2026-10 is listed for me as a gap, though the other Household budgeted it.
	october := f.okPeriod(myCtx, t, "2026-10")
	if october.Period.HasBudget || october.Outcome != nil || october.Chart != nil || october.Pockets != nil || october.Categories != nil {
		t.Errorf("October read as another Household's: %+v", october)
	}

	other := f.okPeriod(theirCtx, t, "2026-10")
	if other.Outcome == nil || other.Outcome.SettledSpend != "700000.0000" || other.Outcome.DailyPool != "9000000.0000" {
		t.Errorf("the other Household's October = %+v, want its own pool and spend", other.Outcome)
	}
	if want := []string{"2026-03", "2026-04", "2026-05", "2026-06", "2026-07", "2026-08", "2026-09", "2026-10", "2026-11"}; !reflect.DeepEqual(labels(other.Periods), want) {
		t.Errorf("the other Household's periods = %v, want %v", labels(other.Periods), want)
	}
}

// A change of period_start_day re-cuts every Period at once (CONTEXT.md §Budget
// Period): the label is the same and the window it names is the setting's now,
// the past Periods' included, and the figures follow the new window.
func TestAPastPeriodsWindowIsTheCurrentPeriodStartDays(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	pocket := f.tdb.CreatePocket(t, householdID, "Wallet")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(3100000), '2026-11-23T00:00:00.000Z')`, householdID)
	f.expense(t, householdID, pocket, uuid.UUID{}, "2026-10-10", "100000")
	f.expense(t, householdID, pocket, uuid.UUID{}, "2026-10-26", "40000")
	f.clock.set(t, "2026-12-10T10:00:00+07:00") // after October under either start day

	dates := func(p api.DashboardPeriod) string {
		return p.StartsOn.Format("2006-01-02") + ".." + p.EndsOn.Format("2006-01-02")
	}

	got := f.okPeriod(ctx, t, "2026-10")
	if dates(got.Period) != "2026-10-01..2026-10-31" || got.Outcome == nil || got.Outcome.SettledSpend != "140000.0000" {
		t.Errorf("start day 1: %s %+v, want 2026-10-01..2026-10-31 and 140000 spent", dates(got.Period), got.Outcome)
	}

	f.exec(t, `UPDATE households SET period_start_day = 25 WHERE id = ?1`, householdID)

	got = f.okPeriod(ctx, t, "2026-10")
	if dates(got.Period) != "2026-10-25..2026-11-24" || got.Outcome == nil || got.Outcome.SettledSpend != "40000.0000" {
		t.Errorf("start day 25: %s %+v, want 2026-10-25..2026-11-24 and only the 26th's 40000 in it", dates(got.Period), got.Outcome)
	}
	if got.Period.YearMonth != "2026-10" {
		t.Errorf("the label moved: %s", got.Period.YearMonth)
	}
}

// A past Period is read with the same code that answers the current one's
// figures: the same Period, read on its own last day and read as past, agrees
// wherever the two answer the same thing (the breakdowns, the commitments and
// the chart's target), and the past one has every actual and no in-progress
// point.
func TestAPastPeriodAndItsLastDayAgreeOnWhatTheyShare(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	pocket := f.tdb.CreatePocket(t, householdID, "Wallet")
	food := f.tdb.CreateCategory(t, householdID, "Food", "daily")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(3100000), '2026-11-23T00:00:00.000Z')`, householdID)
	f.expense(t, householdID, pocket, food, "2026-10-10", "100000")
	f.expense(t, householdID, pocket, food, "2026-10-31", "50000")

	f.clock.set(t, "2026-10-31T10:00:00+07:00")
	onTheLastDay := f.get(ctx, t)
	f.clock.set(t, "2026-11-20T10:00:00+07:00")
	past := f.okPeriod(ctx, t, "2026-10")

	if !reflect.DeepEqual(past.Categories, onTheLastDay.Categories) || !reflect.DeepEqual(past.Pockets, onTheLastDay.Pockets) {
		t.Errorf("the breakdowns differ:\npast %+v %+v\nlast day %+v %+v", past.Categories, past.Pockets, onTheLastDay.Categories, onTheLastDay.Pockets)
	}
	if past.Chart == nil || onTheLastDay.Chart == nil || len(past.Chart.Points) != 31 {
		t.Fatalf("charts = %+v, %+v, want 31 points", past.Chart, onTheLastDay.Chart)
	}
	for i, p := range past.Chart.Points {
		if p.Actual == nil || p.InProgress != nil {
			t.Errorf("point %d = %+v, want an actual and no in_progress on a past Period", i, p)
		}
		if p.Target != onTheLastDay.Chart.Points[i].Target {
			t.Errorf("point %d target = %s, the last day's = %s", i, p.Target, onTheLastDay.Chart.Points[i].Target)
		}
	}
	if past.Trajectory != nil || past.Outcome == nil {
		t.Errorf("a past Period answered trajectory %+v outcome %+v, want the outcome alone", past.Trajectory, past.Outcome)
	}
	if onTheLastDay.Outcome != nil || onTheLastDay.Trajectory == nil {
		t.Errorf("the current Period answered an outcome: %+v", onTheLastDay.Outcome)
	}
	// Today's spend is settled in the past reading and not in the live one.
	if past.Outcome.SettledSpend != "150000.0000" {
		t.Errorf("settled_spend = %s, want 150000.0000", past.Outcome.SettledSpend)
	}
}

// What the dashboard offers and what GET and PATCH /budget accept are one rule
// (#172, ruling 11): every label of `periods` can be named to the Budget, and the
// label before the first and the one after the current are refused by both. A
// Household with no Monthly Budget, and one whose first Budget a re-cut put after
// Today's label, are the two lists that are only the current Period.
func TestTheBudgetAcceptsExactlyTheLabelsThePeriodsListOffers(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	budgets := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.now})
	named := func(label string) bool {
		got, err := budgets.GetBudget(ctx, api.GetBudgetRequestObject{Params: api.GetBudgetParams{Period: &label}})
		if err != nil {
			t.Fatalf("GetBudget(%s): %v", label, err)
		}
		_, ok := got.(api.GetBudget200JSONResponse)
		return ok
	}

	check := func(name string) {
		t.Helper()
		offered := labels(f.get(ctx, t).Periods)
		first, last := offered[0], offered[len(offered)-1]
		for _, label := range offered {
			if !named(label) {
				t.Errorf("%s: %s is in periods %v and the Budget refused it", name, label, offered)
			}
		}
		for _, label := range []string{previousMonth(t, first), nextMonth(t, last)} {
			if named(label) {
				t.Errorf("%s: %s is not in periods %v and the Budget accepted it", name, label, offered)
			}
		}
	}

	check("no Budget")

	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-08', '2026-11-23T00:00:00.000Z'), (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-08', money(1), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', money(1), '2026-11-23T00:00:00.000Z')`, householdID)
	check("a gap between two Budgets")

	// Only a Budget later than Today's label (14 Nov is 2026-11, as a re-cut of
	// period_start_day can leave it): the list starts at the current Period.
	f.exec(t, `DELETE FROM monthly_budgets WHERE household_id = ?1`, householdID)
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-12', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-12', money(1), '2026-11-23T00:00:00.000Z')`, householdID)
	check("a first Budget after Today's label")
}

func previousMonth(t *testing.T, label string) string {
	t.Helper()
	at, err := time.Parse("2006-01", label)
	if err != nil {
		t.Fatal(err)
	}
	return at.AddDate(0, -1, 0).Format("2006-01")
}

func nextMonth(t *testing.T, label string) string {
	t.Helper()
	at, err := time.Parse("2006-01", label)
	if err != nil {
		t.Fatal(err)
	}
	return at.AddDate(0, 1, 0).Format("2006-01")
}
