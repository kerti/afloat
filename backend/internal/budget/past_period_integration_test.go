package budget_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
)

// A past Period's Budget (#172, B-edit): `period=YYYY-MM` on GET and PATCH
// /budget. A read names a Period and writes nothing; a write overwrites that
// Period's own rows, materialises a gap, and touches no other Period. Every
// test here is on 14 Nov 2026 (the clock's default) unless it moves it.

// getPeriod is GetBudget with `period` named, the response left as it is.
func (f fixture) getPeriod(ctx context.Context, t *testing.T, label string) api.GetBudgetResponseObject {
	t.Helper()
	resp, err := f.handlers.GetBudget(ctx, api.GetBudgetRequestObject{Params: api.GetBudgetParams{Period: &label}})
	if err != nil {
		t.Fatalf("GetBudget(period=%s) returned an error: %v", label, err)
	}
	return resp
}

func (f fixture) okPeriod(ctx context.Context, t *testing.T, label string) api.Budget {
	t.Helper()
	got, ok := f.getPeriod(ctx, t, label).(api.GetBudget200JSONResponse)
	if !ok {
		t.Fatalf("GetBudget(period=%s) was not a 200", label)
	}
	return api.Budget(got)
}

// patchPeriod is UpdateBudget with `period` named and the body given.
func (f fixture) patchPeriod(ctx context.Context, t *testing.T, label string, monthly string, items ...api.AllocationChange) api.UpdateBudgetResponseObject {
	t.Helper()
	body := api.UpdateBudgetJSONRequestBody{}
	if monthly != "" {
		body.MonthlyBudget = &monthly
	}
	if len(items) > 0 {
		body.Allocations = &items
	}
	resp, err := f.handlers.UpdateBudget(ctx, api.UpdateBudgetRequestObject{
		Params: api.UpdateBudgetParams{Period: &label},
		Body:   &body,
	})
	if err != nil {
		t.Fatalf("UpdateBudget(period=%s) returned an error: %v", label, err)
	}
	return resp
}

func (f fixture) okPatchPeriod(ctx context.Context, t *testing.T, label string, monthly string, items ...api.AllocationChange) api.Budget {
	t.Helper()
	got, ok := f.patchPeriod(ctx, t, label, monthly, items...).(api.UpdateBudget200JSONResponse)
	if !ok {
		t.Fatalf("UpdateBudget(period=%s) was not a 200", label)
	}
	return api.Budget(got)
}

func wantGetInvalidPeriod(t *testing.T, resp api.GetBudgetResponseObject) {
	t.Helper()
	got, ok := resp.(api.GetBudget400JSONResponse)
	if !ok {
		t.Fatalf("response = %#v, want 400", resp)
	}
	want := map[string]interface{}{"field": "period", "rule": "invalid"}
	if got.Code != api.VALIDATION || got.Args == nil || !reflect.DeepEqual(*got.Args, want) {
		t.Errorf("400 = %s %v, want VALIDATION %v", got.Code, got.Args, want)
	}
}

// pastHousehold is a Household with a Budget in 2026-08 and 2026-10, so 2026-09
// is a gap and 2026-07 is before its first Period, and a current Period,
// 2026-11, that has been read and so holds October's Budget as a copy. Rent is
// a Commitment and Food a Daily Category.
type pastHousehold struct {
	id         uuid.UUID
	ctx        context.Context
	rent, food uuid.UUID
}

func (f fixture) seedPast(t *testing.T) pastHousehold {
	t.Helper()
	id, _, ctx := f.member(t, "Home", "a@example.com")
	rent := f.category(t, id, "Rent", "commitment")
	food := f.category(t, id, "Food", "daily")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-08', '2026-11-23T00:00:00.000Z'), (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, id)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-08', money(4000000), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, id)
	f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-08', ?2, money(1000000), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', ?2, money(2000000), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', ?3, money(500000), '2026-11-23T00:00:00.000Z')`, id, rent, food)
	f.get(ctx, t) // 2026-11, carried from October
	return pastHousehold{id: id, ctx: ctx, rent: rent, food: food}
}

func TestAPastPeriodReadsItsOwnRowsAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	before, opened := f.everything(t), f.begins.count()

	got := f.okPeriod(h.ctx, t, "2026-10")

	if got.Period.YearMonth != "2026-10" || got.Period.StartsOn.Format("2006-01-02") != "2026-10-01" || got.Period.EndsOn.Format("2006-01-02") != "2026-10-31" {
		t.Errorf("period = %+v", got.Period)
	}
	if deref(got.MonthlyBudget) != "6000000.0000" || got.CommitmentsBudget != "2000000.0000" || deref(got.DailyPool) != "4000000.0000" || deref(got.Unallocated) != "3500000.0000" {
		t.Errorf("monthly %s, commitments %s, pool %s, unallocated %s", deref(got.MonthlyBudget), got.CommitmentsBudget, deref(got.DailyPool), deref(got.Unallocated))
	}
	if listed(got) != h.food.String()+"=500000.0000,"+h.rent.String()+"=2000000.0000" {
		t.Errorf("allocations = %q", listed(got))
	}
	// The first Period is nameable, and holds its own Budget, not October's.
	if first := f.okPeriod(h.ctx, t, "2026-08"); deref(first.MonthlyBudget) != "4000000.0000" || first.CommitmentsBudget != "1000000.0000" {
		t.Errorf("2026-08 = monthly %s, commitments %s", deref(first.MonthlyBudget), first.CommitmentsBudget)
	}
	if after := f.everything(t); after != before {
		t.Errorf("rows changed by reading a past Period:\n%s\n%s", before, after)
	}
	if n := f.begins.count(); n != opened {
		t.Errorf("write transactions opened by reads of past Periods = %d, want 0", n-opened)
	}
}

// A gap is answered as the current Period is when it holds no Budget: the
// Period's window and nothing else, with no marker made for it.
func TestAGapPeriodReadsAsHavingNoBudgetAndIsNotBroughtIntoBeing(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	before, opened := f.everything(t), f.begins.count()

	got := f.okPeriod(h.ctx, t, "2026-09")

	assertBudget(t, got, "2026-09", "2026-09-01", "2026-09-30", "", "", "")
	if after := f.everything(t); after != before {
		t.Errorf("rows changed by reading a gap:\n%s\n%s", before, after)
	}
	if n := f.begins.count(); n != opened {
		t.Errorf("write transactions opened by a read of a gap = %d, want 0", n-opened)
	}
	if labels := f.markerLabels(t, h.id); labels != "2026-08,2026-10,2026-11" {
		t.Errorf("budgets = %q, want no marker for the gap", labels)
	}
}

func TestNamingTheCurrentPeriodIsLeavingPeriodOutAndIsStillItsFirstRead(t *testing.T) {
	f := newFixture(t)
	householdID, _, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)

	got := f.okPeriod(ctx, t, "2026-11")

	assertBudget(t, got, "2026-11", "2026-11-01", "2026-11-30", "6000000.0000", "6000000.0000", "6000000.0000")
	if labels := f.markerLabels(t, householdID); labels != "2026-10,2026-11" {
		t.Errorf("budgets = %q: naming the current Period brings it into being as leaving it out does", labels)
	}
}

// A refusal is decided before anything is written, so not even the current
// Period's first read happens: a Household that has never read November still
// has no marker for it afterwards.
func TestAFutureOrBeforeFirstPeriodIsRefusedByGetAndPatchAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	householdID, _, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-08', '2026-11-23T00:00:00.000Z'), (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-08', money(4000000), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)
	before, opened := f.everything(t), f.begins.count()

	for _, label := range []string{"2026-07", "2020-01", "2026-12", "2027-01", "9999-12"} {
		wantGetInvalidPeriod(t, f.getPeriod(ctx, t, label))
		if got := refusal(t, f.patchPeriod(ctx, t, label, "1")); got != "period invalid" {
			t.Errorf("PATCH ?period=%s = %q, want period invalid", label, got)
		}
		// Not even a body that would be refused for another reason is
		// reached first: the Period is checked before the Categories.
		if got := refusal(t, f.patchPeriod(ctx, t, label, "", alloc([16]byte{1}, "1"))); got != "period invalid" {
			t.Errorf("PATCH ?period=%s with an unknown Category = %q, want period invalid", label, got)
		}
	}

	if after := f.everything(t); after != before {
		t.Errorf("rows changed by a refused request:\n%s\n%s", before, after)
	}
	if n := f.begins.count(); n != opened {
		t.Errorf("write transactions opened by refused requests = %d, want 0", n-opened)
	}
}

// With no Monthly Budget anywhere, or one that a re-cut put after Today's label,
// only the current Period can be named: the same list the dashboard offers.
func TestAHouseholdWithNoBudgetCanNameOnlyTheCurrentPeriod(t *testing.T) {
	f := newFixture(t)
	householdID, _, ctx := f.member(t, "Home", "a@example.com")

	wantGetInvalidPeriod(t, f.getPeriod(ctx, t, "2026-10"))
	if got := refusal(t, f.patchPeriod(ctx, t, "2026-10", "1000")); got != "period invalid" {
		t.Errorf("PATCH = %q", got)
	}
	if labels := f.markerLabels(t, householdID); labels != "" {
		t.Errorf("budgets = %q, want nothing written by two refusals", labels)
	}
	got := f.okPatchPeriod(ctx, t, "2026-11", "1000")
	if deref(got.MonthlyBudget) != "1000.0000" {
		t.Errorf("monthly = %s", deref(got.MonthlyBudget))
	}
	// Now there is a first Period, and it is this one: October is still before it.
	wantGetInvalidPeriod(t, f.getPeriod(ctx, t, "2026-10"))
}

func TestAPastEditOverwritesThatPeriodsRowsAndNothingCascades(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	// The seed's updated_at is the column's DEFAULT now(), the database's clock;
	// the edit is stamped by the application's, fixed in this fixture. Dating the
	// seed an hour before it puts both on the one clock.
	f.exec(t, `UPDATE monthly_budgets SET updated_at = ?2 WHERE household_id = ?1 AND year_month = '2026-10'`, h.id, f.clock.now().Add(-time.Hour))
	var updatedBefore sqlite.Instant
	if err := f.tdb.Pool.QueryRow(context.Background(),
		`SELECT updated_at FROM monthly_budgets WHERE household_id = ?1 AND year_month = '2026-10'`, h.id).Scan(&updatedBefore); err != nil {
		t.Fatal(err)
	}
	// Everything but October, byte for byte: August, and November (the current
	// Period, read and holding its own copy).
	others := func() string {
		var s string
		if err := f.tdb.Pool.QueryRow(context.Background(),
			`SELECT (SELECT coalesce(group_concat(m.j, ';' ORDER BY year_month), '') FROM monthly_budgets_j m WHERE household_id = ?1 AND year_month <> '2026-10') || '|' ||
			        (SELECT coalesce(group_concat(a.j, ';' ORDER BY year_month, category_id), '') FROM allocations_j a WHERE household_id = ?1 AND year_month <> '2026-10') || '|' ||
			        (SELECT coalesce(group_concat(b.j, ';' ORDER BY year_month), '') FROM budgets_j b WHERE household_id = ?1)`, h.id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before, opened := others(), f.begins.count()

	got := f.okPatchPeriod(h.ctx, t, "2026-10", "7500000",
		alloc(h.rent, "2500000"), alloc(h.food, ""))

	// The answer is October's Budget, not November's.
	if got.Period.YearMonth != "2026-10" || got.Period.EndsOn.Format("2006-01-02") != "2026-10-31" {
		t.Errorf("period = %+v, want October", got.Period)
	}
	if deref(got.MonthlyBudget) != "7500000.0000" || got.CommitmentsBudget != "2500000.0000" || deref(got.DailyPool) != "5000000.0000" || deref(got.Unallocated) != "5000000.0000" {
		t.Errorf("monthly %s, commitments %s, pool %s, unallocated %s", deref(got.MonthlyBudget), got.CommitmentsBudget, deref(got.DailyPool), deref(got.Unallocated))
	}
	if listed(got) != h.rent.String()+"=2500000.0000" {
		t.Errorf("allocations = %q: Food was cleared to none", listed(got))
	}
	if after := others(); after != before {
		t.Errorf("another Period changed (the current one included):\n%s\n%s", before, after)
	}
	if v := f.shape(t, h.id); v != "2026-08 4000000.0000; 2026-10 7500000.0000; 2026-11 6000000.0000" {
		t.Errorf("monthly_budgets = %q: one row each, only October's overwritten", v)
	}
	if v := f.allocationShape(t, h.id); v != "2026-08 Rent 1000000.0000; 2026-10 Food none; 2026-10 Rent 2500000.0000; 2026-11 Food 500000.0000; 2026-11 Rent 2000000.0000" {
		t.Errorf("allocations = %q", v)
	}
	var updatedAfter sqlite.Instant
	if err := f.tdb.Pool.QueryRow(context.Background(),
		`SELECT updated_at FROM monthly_budgets WHERE household_id = ?1 AND year_month = '2026-10'`, h.id).Scan(&updatedAfter); err != nil {
		t.Fatal(err)
	}
	if !updatedAfter.Time.After(updatedBefore.Time) {
		t.Errorf("updated_at = %v, want it moved past %v: an edit is an ordinary write, made now", updatedAfter.Time, updatedBefore.Time)
	}
	if n := f.begins.count() - opened; n != 1 {
		t.Errorf("write transactions = %d, want the edit's one", n)
	}

	// The current Period, read afterwards, is what it was.
	if cur := f.get(h.ctx, t); deref(cur.MonthlyBudget) != "6000000.0000" || cur.CommitmentsBudget != "2000000.0000" {
		t.Errorf("current Period = monthly %s, commitments %s, want it untouched", deref(cur.MonthlyBudget), cur.CommitmentsBudget)
	}
	// A read of October says what the write answered.
	if again := f.okPeriod(h.ctx, t, "2026-10"); listed(again) != listed(got) || deref(again.MonthlyBudget) != deref(got.MonthlyBudget) {
		t.Errorf("a read after = %+v, want %+v", again, got)
	}
}

func TestACurrentPeriodEditNeverReachesAPastPeriod(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)

	f.okPatchPeriod(h.ctx, t, "2026-11", "9900000", alloc(h.rent, "3000000"))

	if v := f.shape(t, h.id); v != "2026-08 4000000.0000; 2026-10 6000000.0000; 2026-11 9900000.0000" {
		t.Errorf("monthly_budgets = %q", v)
	}
	if got := f.okPeriod(h.ctx, t, "2026-10"); deref(got.MonthlyBudget) != "6000000.0000" || got.CommitmentsBudget != "2000000.0000" {
		t.Errorf("October = monthly %s, commitments %s", deref(got.MonthlyBudget), got.CommitmentsBudget)
	}
}

// A gap is materialised by the write: its marker and a copy of the nearest
// earlier Period (August: October is later) in one transaction with the change,
// which lands on the copy. October and the current Period, which were first
// read after the gap and carry their own values, do not move.
func TestAPastEditOfAGapMaterialisesItFromTheNearestEarlierPeriodAndChangesOnlyIt(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	others := func() string {
		var s string
		if err := f.tdb.Pool.QueryRow(context.Background(),
			`SELECT (SELECT coalesce(group_concat(m.j, ';' ORDER BY year_month), '') FROM monthly_budgets_j m WHERE household_id = ?1 AND year_month <> '2026-09') || '|' ||
			        (SELECT coalesce(group_concat(a.j, ';' ORDER BY year_month, category_id), '') FROM allocations_j a WHERE household_id = ?1 AND year_month <> '2026-09')`, h.id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := others()

	got := f.okPatchPeriod(h.ctx, t, "2026-09", "5000000", alloc(h.food, "300000"))

	if got.Period.YearMonth != "2026-09" || got.Period.EndsOn.Format("2006-01-02") != "2026-09-30" {
		t.Errorf("period = %+v, want September", got.Period)
	}
	// Rent's 1.000.000 came from August (the nearest earlier), Food was the
	// change's: not October's 2.000.000 or 500.000.
	if listed(got) != h.food.String()+"=300000.0000,"+h.rent.String()+"=1000000.0000" {
		t.Errorf("allocations = %q", listed(got))
	}
	if deref(got.MonthlyBudget) != "5000000.0000" || got.CommitmentsBudget != "1000000.0000" || deref(got.DailyPool) != "4000000.0000" {
		t.Errorf("monthly %s, commitments %s, pool %s", deref(got.MonthlyBudget), got.CommitmentsBudget, deref(got.DailyPool))
	}
	if labels := f.markerLabels(t, h.id); labels != "2026-08,2026-09,2026-10,2026-11" {
		t.Errorf("budgets = %q, want the gap's marker", labels)
	}
	if after := others(); after != before {
		t.Errorf("another Period changed:\n%s\n%s", before, after)
	}
	// It is no longer a gap, and a read of it is a read of its own rows.
	if again := f.okPeriod(h.ctx, t, "2026-09"); deref(again.MonthlyBudget) != "5000000.0000" {
		t.Errorf("a read after = %s", deref(again.MonthlyBudget))
	}
}

// `{}` is a no-op that still materialises the Period it names, a gap included,
// the same as it does for the current Period.
func TestAnEmptyPatchOfAGapMaterialisesTheCopyAndChangesNothingElse(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)

	got := f.okPatchPeriod(h.ctx, t, "2026-09", "")

	if deref(got.MonthlyBudget) != "4000000.0000" || got.CommitmentsBudget != "1000000.0000" {
		t.Errorf("monthly %s, commitments %s, want August's, carried", deref(got.MonthlyBudget), got.CommitmentsBudget)
	}
	if v := f.shape(t, h.id); v != "2026-08 4000000.0000; 2026-09 4000000.0000; 2026-10 6000000.0000; 2026-11 6000000.0000" {
		t.Errorf("monthly_budgets = %q", v)
	}
}

// What is refused for the body is refused before the gap is materialised, so a
// request that fails leaves it a gap.
func TestARefusedBodyOnAGapLeavesItAGap(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	before := f.everything(t)

	if got := refusal(t, f.patchPeriod(h.ctx, t, "2026-09", "5000000", alloc([16]byte{9}, "1"))); got != "category_id invalid" {
		t.Errorf("refusal = %q", got)
	}
	if got := refusal(t, f.patchPeriod(h.ctx, t, "2026-09", "", alloc(h.rent, "1"), alloc(h.rent, "2"))); got != "category_id unique" {
		t.Errorf("refusal = %q", got)
	}

	if after := f.everything(t); after != before {
		t.Errorf("a refused edit wrote:\n%s\n%s", before, after)
	}
}

// A zero Monthly Budget and a Commitment above it are information, not errors
// (PRD S9), in a past Period as in the current one.
func TestAPastEditMayLeaveTheDailyPoolBelowZero(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)

	got := f.okPatchPeriod(h.ctx, t, "2026-10", "1000000")

	if deref(got.DailyPool) != "-1000000.0000" || deref(got.Unallocated) != "-1500000.0000" {
		t.Errorf("pool %s, unallocated %s", deref(got.DailyPool), deref(got.Unallocated))
	}
}

// period_start_day re-cuts every Period's window, past ones included, and the
// label is still the calendar month in which the Period starts.
func TestAPastPeriodIsNamedByItsStartMonthAndCutByTheCurrentStartDay(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	f.exec(t, `UPDATE households SET period_start_day = 25 WHERE id = ?1`, h.id)
	// 14 Nov is now in the Period that opened on 25 Oct, so 2026-11 is in the
	// future: 2026-10 is the current Period and 2026-09 a gap.
	f.get(h.ctx, t)

	got := f.okPeriod(h.ctx, t, "2026-09")
	assertBudget(t, got, "2026-09", "2026-09-25", "2026-10-24", "", "", "")
	wantGetInvalidPeriod(t, f.getPeriod(h.ctx, t, "2026-11"))

	patched := f.okPatchPeriod(h.ctx, t, "2026-08", "4400000")
	if patched.Period.StartsOn.Format("2006-01-02") != "2026-08-25" || patched.Period.EndsOn.Format("2006-01-02") != "2026-09-24" {
		t.Errorf("window = %v..%v, want 25 Aug to 24 Sep", patched.Period.StartsOn, patched.Period.EndsOn)
	}
}

// The other Household's Periods are neither this one's to name nor its to
// change, and neither its rows nor its first Period count for this one.
func TestAPastPeriodNeverReadsOrWritesAnotherHouseholdsRows(t *testing.T) {
	f := newFixture(t)
	mine := f.seedPast(t)
	theirs, _, theirCtx := f.member(t, "Other", "b@example.com")
	// Their first Period is far earlier, and their 2026-09 and 2026-10 hold
	// bigger numbers than mine: none of it is mine to see, copy or list.
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-03', '2026-11-23T00:00:00.000Z'), (?1, '2026-09', '2026-11-23T00:00:00.000Z'), (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, theirs)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-03', money(1), '2026-11-23T00:00:00.000Z'), (?1, '2026-09', money(99999999), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', money(88888888), '2026-11-23T00:00:00.000Z')`, theirs)
	theirBefore := f.monthlyRows(t, theirs) + f.markers(t, theirs) + f.allocationsRows(t, theirs)

	// 2026-07 is before MY first Period (their 2026-03 does not make it mine).
	wantGetInvalidPeriod(t, f.getPeriod(mine.ctx, t, "2026-07"))
	// 2026-09 is a gap for me, whatever they hold there.
	assertBudget(t, f.okPeriod(mine.ctx, t, "2026-09"), "2026-09", "2026-09-01", "2026-09-30", "", "", "")
	if got := f.okPeriod(mine.ctx, t, "2026-10"); deref(got.MonthlyBudget) != "6000000.0000" {
		t.Errorf("October = %s, want mine", deref(got.MonthlyBudget))
	}

	// Editing my October overwrites my row only; materialising my gap copies
	// from my August, not from their nearer September or October.
	f.okPatchPeriod(mine.ctx, t, "2026-10", "6100000")
	gap := f.okPatchPeriod(mine.ctx, t, "2026-09", "")
	if deref(gap.MonthlyBudget) != "4000000.0000" {
		t.Errorf("my gap carried %s, want my own August's 4000000.0000", deref(gap.MonthlyBudget))
	}

	if after := f.monthlyRows(t, theirs) + f.markers(t, theirs) + f.allocationsRows(t, theirs); after != theirBefore {
		t.Errorf("the other Household's rows changed:\n%s\n%s", theirBefore, after)
	}
	// And the same label edited by them is theirs alone.
	f.okPatchPeriod(theirCtx, t, "2026-10", "1")
	if v := f.shape(t, mine.id); !strings.Contains(v, "2026-10 6100000.0000") {
		t.Errorf("my monthly_budgets = %q: their edit reached me", v)
	}
}

func TestAPastEditBeforeTheCurrentPeriodHasBeenReadDoesNotMakeIt(t *testing.T) {
	f := newFixture(t)
	householdID, _, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)

	f.okPatchPeriod(ctx, t, "2026-10", "6500000")

	if labels := f.markerLabels(t, householdID); labels != "2026-10" {
		t.Errorf("budgets = %q: a past edit does not read the current Period", labels)
	}
	// Its own first read then carries what October is now: the carry-forward's
	// rule, as it stands, and no rewrite of anything.
	if got := f.get(ctx, t); deref(got.MonthlyBudget) != "6500000.0000" {
		t.Errorf("current Period = %s, want the nearest earlier Period's row as it stands", deref(got.MonthlyBudget))
	}
}

func TestFirstPeriodIsTheEarliestBudgetedLabelUnlessTodaysComesFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		budgeted []string
		current  string
		want     string
	}{
		"none":                         {nil, "2026-11", "2026-11"},
		"one earlier":                  {[]string{"2026-08"}, "2026-11", "2026-08"},
		"the first of several":         {[]string{"2026-08", "2026-10"}, "2026-11", "2026-08"},
		"the current one is the first": {[]string{"2026-11"}, "2026-11", "2026-11"},
		"a re-cut put it after Today":  {[]string{"2026-12"}, "2026-11", "2026-11"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := budget.FirstPeriod(tc.budgeted, tc.current); got != tc.want {
				t.Errorf("FirstPeriod = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNamedRefusesWhatTheListWouldNotOffer(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	user, ok := auth.UserFromContext(h.ctx)
	if !ok {
		t.Fatal("no User")
	}
	at, household, err := budget.LocateHousehold(h.ctx, f.tdb.Queries, f.clock.now(), user)
	if err != nil {
		t.Fatal(err)
	}
	named := func(label string) (budget.Position, error) {
		return budget.Named(h.ctx, f.tdb.Queries, h.id, at, int(household.PeriodStartDay), &label)
	}
	for _, label := range []string{"2026-08", "2026-09", "2026-10", "2026-11"} {
		got, err := named(label)
		if err != nil || got.Period.YearMonth != label {
			t.Errorf("Named(%s) = %+v, %v, want it", label, got.Period, err)
		}
	}
	for _, label := range []string{"2026-07", "2026-12"} {
		if _, err := named(label); !errors.Is(err, budget.ErrInvalidPeriod) {
			t.Errorf("Named(%s) error = %v, want ErrInvalidPeriod", label, err)
		}
	}
	if got, err := budget.Named(h.ctx, f.tdb.Queries, h.id, at, 1, nil); err != nil || got != at {
		t.Errorf("Named(nil) = %+v, %v, want the caller's own Position", got, err)
	}
}

// markerOnlyGap leaves the Household with a Period that holds a marker and no
// Monthly Budget, the way a period_start_day re-cut does: the first read (14 Nov,
// start day 1) carries nothing and leaves 2026-11's marker alone; a start day of
// 25 makes Today 2026-10, whose Budget is then set (nothing earlier or later holds
// one to carry); and back at start day 1, on 14 Dec, 2026-11 is a past Period
// with a marker and no Budget, below a 2026-10 that has one.
func (f fixture) markerOnlyGap(t *testing.T) pastHousehold {
	t.Helper()
	id, _, ctx := f.member(t, "Home", "a@example.com")
	rent := f.category(t, id, "Rent", "commitment")
	food := f.category(t, id, "Food", "daily")
	f.get(ctx, t)
	f.exec(t, `UPDATE households SET period_start_day = 25 WHERE id = ?1`, id)
	f.patch(ctx, t, "6000000")
	f.allocate(t, id, "2026-10", rent, "2000000")
	f.allocate(t, id, "2026-10", food, "500000")
	f.exec(t, `UPDATE households SET period_start_day = 1 WHERE id = ?1`, id)
	f.clock.set(t, "2026-12-14T10:00:00+07:00")
	if got := f.markerLabels(t, id); got != "2026-10,2026-11" {
		t.Fatalf("budgets = %q, want the marker-only 2026-11 and the budgeted 2026-10", got)
	}
	if got := f.shape(t, id); got != "2026-10 6000000.0000" {
		t.Fatalf("monthly_budgets = %q, want October's alone", got)
	}
	return pastHousehold{id: id, ctx: ctx, rent: rent, food: food}
}

// A marker is not a Budget: a write to a Period that holds only its marker copies
// the nearest earlier Period like any other gap, and the change lands on the copy.
func TestAWriteToAMarkerOnlyGapCopiesTheNearestEarlierPeriod(t *testing.T) {
	f := newFixture(t)
	h := f.markerOnlyGap(t)

	// A read is still no write, and still reads it as having no Budget.
	before := f.everything(t)
	assertBudget(t, f.okPeriod(h.ctx, t, "2026-11"), "2026-11", "2026-11-01", "2026-11-30", "", "", "")
	if after := f.everything(t); after != before {
		t.Fatalf("a read of the marker-only gap wrote:\n%s\n%s", before, after)
	}

	got := f.okPatchPeriod(h.ctx, t, "2026-11", "")

	if deref(got.MonthlyBudget) != "6000000.0000" || got.CommitmentsBudget != "2000000.0000" || deref(got.DailyPool) != "4000000.0000" {
		t.Errorf("monthly %s, commitments %s, pool %s, want October's", deref(got.MonthlyBudget), got.CommitmentsBudget, deref(got.DailyPool))
	}
	if v := f.shape(t, h.id); v != "2026-10 6000000.0000; 2026-11 6000000.0000" {
		t.Errorf("monthly_budgets = %q", v)
	}
	if v := f.allocationShape(t, h.id); v != "2026-10 Food 500000.0000; 2026-10 Rent 2000000.0000; 2026-11 Food 500000.0000; 2026-11 Rent 2000000.0000" {
		t.Errorf("allocations = %q", v)
	}
	// Once it holds a Monthly Budget it is no longer a gap, and a second write
	// copies nothing more: the rows it holds are left exactly as they are.
	settled := f.everything(t)
	f.okPatchPeriod(h.ctx, t, "2026-11", "")
	if after := f.everything(t); after != settled {
		t.Errorf("a second empty PATCH changed rows:\n%s\n%s", settled, after)
	}
}

func TestAChangeToAMarkerOnlyGapIsAppliedToTheCopy(t *testing.T) {
	f := newFixture(t)
	h := f.markerOnlyGap(t)

	got := f.okPatchPeriod(h.ctx, t, "2026-11", "", alloc(h.rent, "2200000"))

	// The Monthly Budget is the copy's, the Commitment the change's, and the Daily
	// Category the copy's again: one transaction, the change last.
	if deref(got.MonthlyBudget) != "6000000.0000" || got.CommitmentsBudget != "2200000.0000" {
		t.Errorf("monthly %s, commitments %s", deref(got.MonthlyBudget), got.CommitmentsBudget)
	}
	if v := f.allocationShape(t, h.id); v != "2026-10 Food 500000.0000; 2026-10 Rent 2000000.0000; 2026-11 Food 500000.0000; 2026-11 Rent 2200000.0000" {
		t.Errorf("allocations = %q", v)
	}
}

// The copy must never overwrite what the Period already holds: a Category it has
// a row for keeps it, an amount or a "none" alike, and only the Categories it has
// none for take the source's.
func TestTheCopyIntoAMarkerOnlyGapNeverOverwritesRowsItAlreadyHolds(t *testing.T) {
	f := newFixture(t)
	h := f.markerOnlyGap(t)
	tea := f.category(t, h.id, "Tea", "daily")
	f.allocate(t, h.id, "2026-10", tea, "300000")
	// 2026-11 typed its own Food (an allocation before any Monthly Budget) and
	// cleared Tea to none; Rent it has no row for.
	f.allocate(t, h.id, "2026-11", h.food, "777000")
	f.allocate(t, h.id, "2026-11", tea, "")

	got := f.okPatchPeriod(h.ctx, t, "2026-11", "")

	if deref(got.MonthlyBudget) != "6000000.0000" {
		t.Errorf("monthly = %s, want the copy's", deref(got.MonthlyBudget))
	}
	want := "2026-10 Food 500000.0000; 2026-10 Rent 2000000.0000; 2026-10 Tea 300000.0000; " +
		"2026-11 Food 777000.0000; 2026-11 Rent 2000000.0000; 2026-11 Tea none"
	if v := f.allocationShape(t, h.id); v != want {
		t.Errorf("allocations = %q, want %q", v, want)
	}
}

// The current Period's first read is a marker's look-up and nothing more: a
// Period that has its marker is "there", so a read opens no write transaction and
// copies nothing, which is what keeps a Household that carried nothing from
// paying a write on every read. A write to it is a write, and copies.
func TestAMarkerOnlyCurrentPeriodIsNotCopiedByARead(t *testing.T) {
	f := newFixture(t)
	h := f.markerOnlyGap(t)
	f.clock.set(t, "2026-11-20T10:00:00+07:00") // 2026-11 is the current Period
	before, opened := f.everything(t), f.begins.count()

	assertBudget(t, f.get(h.ctx, t), "2026-11", "2026-11-01", "2026-11-30", "", "", "")

	if after := f.everything(t); after != before {
		t.Errorf("a read of the marker-only current Period wrote:\n%s\n%s", before, after)
	}
	if n := f.begins.count(); n != opened {
		t.Errorf("a read opened %d write transactions, want none", n-opened)
	}

	got := f.patch(h.ctx, t, "")
	if deref(got.MonthlyBudget) != "6000000.0000" {
		t.Errorf("after an empty PATCH monthly = %s, want October's, carried", deref(got.MonthlyBudget))
	}
}

// A Period that holds a Monthly Budget is left exactly as it is by a write that
// finds its marker, with or without a source that differs.
func TestAWriteToAPeriodWithAMonthlyBudgetCopiesNothing(t *testing.T) {
	f := newFixture(t)
	h := f.seedPast(t)
	before := f.everything(t)

	f.okPatchPeriod(h.ctx, t, "2026-10", "")
	f.okPatchPeriod(h.ctx, t, "2026-08", "")
	f.okPatchPeriod(h.ctx, t, "2026-11", "")

	if after := f.everything(t); after != before {
		t.Errorf("an empty PATCH of Periods that hold a Budget changed rows:\n%s\n%s", before, after)
	}
}

// recutAfterLocate is a Querier that commits a period_start_day change right
// after the first GetHouseholdByID it answers: the request has by then worked out
// Today and its Period, and has not yet begun its write transaction. The
// handler's own reads in that transaction go through the transaction's Queries,
// not through this one, so exactly one change lands, between the check and the
// write.
type recutAfterLocate struct {
	db.Querier
	mu    sync.Mutex
	armed bool
	do    func()
}

func (q *recutAfterLocate) GetHouseholdByID(ctx context.Context, id uuid.UUID) (db.Household, error) {
	h, err := q.Querier.GetHouseholdByID(ctx, id)
	q.mu.Lock()
	fire := q.armed
	q.armed = false
	q.mu.Unlock()
	if fire {
		q.do()
	}
	return h, err
}

func (q *recutAfterLocate) arm(do func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.armed, q.do = true, do
}

func newRecutFixture(t *testing.T) (fixture, *recutAfterLocate) {
	t.Helper()
	spy := &recutAfterLocate{}
	f := newFixtureWith(t, func(q db.Querier) db.Querier { spy.Querier = q; return spy }, nil)
	return f, spy
}

// The label passed the check (it was the current Period, 2026-11) and then a
// period_start_day of 25 committed, which makes Today's Period 2026-10 and
// 2026-11 the future. The write transaction re-derives it and refuses, with
// nothing written: before the re-check it landed a Budget in a future Period.
func TestAPeriodThatStopsBeingNameableBetweenTheCheckAndTheWriteIsRefused(t *testing.T) {
	f, spy := newRecutFixture(t)
	h := f.seedPast(t)
	before := f.everything(t)
	spy.arm(func() { f.exec(t, `UPDATE households SET period_start_day = 25 WHERE id = ?1`, h.id) })

	resp := f.patchPeriod(h.ctx, t, "2026-11", "9000000", alloc(h.rent, "3000000"))

	if got := refusal(t, resp); got != "period invalid" {
		t.Errorf("refusal = %q, want period invalid", got)
	}
	if after := f.everything(t); after != before {
		t.Errorf("a refused write changed rows:\n%s\n%s", before, after)
	}
	if got := f.scan(t, `SELECT period_start_day FROM households WHERE id = ?1`, h.id); got != "25" {
		t.Fatalf("period_start_day = %s: the interleaving did not happen", got)
	}
}

// Only the window moved: the label is still nameable (now as the current Period),
// so the write lands on it and the answer carries the window it was written at,
// the new one.
func TestAPeriodWhoseWindowMovedBetweenTheCheckAndTheWriteIsWrittenAtTheNewWindow(t *testing.T) {
	f, spy := newRecutFixture(t)
	h := f.seedPast(t)
	spy.arm(func() { f.exec(t, `UPDATE households SET period_start_day = 25 WHERE id = ?1`, h.id) })

	got := f.okPatchPeriod(h.ctx, t, "2026-10", "6600000")

	if got.Period.YearMonth != "2026-10" || got.Period.StartsOn.Format("2006-01-02") != "2026-10-25" || got.Period.EndsOn.Format("2006-01-02") != "2026-11-24" {
		t.Errorf("period = %+v, want 2026-10 at 25 Oct to 24 Nov", got.Period)
	}
	if v := f.shape(t, h.id); v != "2026-08 4000000.0000; 2026-10 6600000.0000; 2026-11 6000000.0000" {
		t.Errorf("monthly_budgets = %q: only 2026-10 is written", v)
	}
}

func (f fixture) scan(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var s string
	if err := f.tdb.Pool.QueryRow(context.Background(), sql, args...).Scan(&s); err != nil {
		t.Fatalf("%s\n-> %v", sql, err)
	}
	return s
}
