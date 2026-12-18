package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// dashboardFixture is the whole stack over a real database, with one signed-in
// User and a pinned clock (10:00 on 14 Nov 2026 in Jakarta), so GET /dashboard
// is exercised through the session check, the spec validator and the generated
// binding rather than as a bare handler.
type dashboardFixture struct {
	tdb         *testutil.TestDB
	srv         http.Handler
	householdID uuid.UUID
	cookie      string
}

func newDashboardFixture(t *testing.T) dashboardFixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	householdID := tdb.CreateHousehold(t, "Home")
	userID := tdb.CreateUser(t, householdID, "a@example.com", "A")

	const token = "a-session-token-for-the-dashboard-tests"
	if _, err := tdb.Queries.CreateSession(context.Background(), db.CreateSessionParams{
		ID:        auth.HashToken(token),
		Now:       pgtypeTimestamptz(time.Now()),
		UserID:    userID,
		ExpiresAt: pgtypeTimestamptz(time.Now().Add(24 * time.Hour)),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	now, err := time.Parse(time.RFC3339, "2026-11-14T10:00:00+07:00")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Deps{
		System: system.New(system.Deps{Querier: tdb.Queries, Version: "test", LocalEnabled: true}),
		Auth: auth.New(auth.Deps{
			Querier:            tdb.Queries,
			Beginner:           tdb.Pool,
			SessionTTL:         30 * 24 * time.Hour,
			SessionMaxLifetime: 90 * 24 * time.Hour,
			CookieSecure:       true,
		}),
		Household:      household.New(household.Deps{Querier: tdb.Queries, Beginner: tdb.Pool}),
		Dashboard:      dashboard.New(dashboard.Deps{Querier: tdb.Queries, Beginner: tdb.Pool, Now: func() time.Time { return now }}),
		HandlerTimeout: testHandlerTimeout,
	})
	return dashboardFixture{tdb: tdb, srv: srv, householdID: householdID, cookie: auth.SessionCookieName + "=" + token}
}

func (f dashboardFixture) do(method string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/dashboard", strings.NewReader(""))
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", f.cookie)
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

// markers is the Household's Budget Period markers, whole rows.
func (f dashboardFixture) markers(t *testing.T) string {
	t.Helper()
	var s string
	if err := f.tdb.Pool.QueryRow(context.Background(),
		`SELECT coalesce(group_concat(year_month, ',' ORDER BY year_month), '') FROM budgets WHERE household_id = ?1`, f.householdID).Scan(&s); err != nil {
		t.Fatalf("read budgets: %v", err)
	}
	return s
}

// The answer at the first PR of #155: the currency and nothing else. Each later
// PR's answer must be a strict superset of the one before it (#155 R5: no PR
// removes what an earlier one added), so this golden is only ever extended by
// properties, never edited into another shape.
const dashboardAnswerPR1 = `{"currency":"IDR"}`

// #172 (B-view) makes `period` and `periods` part of every answer: the Period
// the answer is about and every Period that can be named. For the Household of
// these tests, read on 14 Nov 2026 with no Monthly Budget, that is the current
// Period alone, a gap; with one from the Period's first day, the same entry says
// it has a Budget. Both are additions to PR 1's answer: `currency` is unchanged.
const (
	dashboardAnswerWithNoBudget = `{"currency":"IDR","period":{"ends_on":"2026-11-30","has_budget":false,"is_current":true,"starts_on":"2026-11-01","year_month":"2026-11"},"periods":[{"ends_on":"2026-11-30","has_budget":false,"is_current":true,"starts_on":"2026-11-01","year_month":"2026-11"}]}`
	dashboardPeriodsWithABudget = `[{"ends_on":"2026-11-30","has_budget":true,"is_current":true,"starts_on":"2026-11-01","year_month":"2026-11"}]`
	dashboardPeriodWithABudget  = `{"ends_on":"2026-11-30","has_budget":true,"is_current":true,"starts_on":"2026-11-01","year_month":"2026-11"}`
)

// The answer at PR 3 of #155 for a Household with a Monthly Budget of 3.000.000
// from the Period's first day and no spending, read on 14 Nov 2026: PR 1's
// answer plus the `trajectory`. Every money is four decimals.
const dashboardAnswerPR3 = `{"currency":"IDR","trajectory":{"baseline_daily_budget":"100000.0000","days_remaining":17,"left_to_spend_today":"176470.5882","remaining_daily_pool":"3000000.0000","todays_allowance":"176470.5882"}}`

// The same Household's answer at PR 6: PR 3's plus the `state` and the
// `trajectory_variance` (13 settled days of a 100.000 target, none spent, so
// 1.300.000 under it), and, since the maintainer overruled #155 R7, the
// `buffer_days` that goes with it: 1.300.000 over a baseline of 100.000 is 13
// days, at four decimals. Every day count but days_remaining is still not on it.
const dashboardAnswerPR6 = `{"currency":"IDR","trajectory":{"baseline_daily_budget":"100000.0000","buffer_days":"13.0000","days_remaining":17,"left_to_spend_today":"176470.5882","remaining_daily_pool":"3000000.0000","state":"afloat","todays_allowance":"176470.5882","trajectory_variance":"1300000.0000"}}`

// The dial's two shares (#187, #295) join the trajectory after PR 9, the same
// way: the Household has spent nothing, so the Spent Share is 0, and 10:00 of a
// 04:00 day in Jakarta is six hours of twenty-four, so Today Elapsed is 25.
const (
	dashboardSpentShare        = `"0"`
	dashboardTodayElapsedShare = `"25"`
)

// requireTrajectoryPlusTheShares holds PR 6's trajectory to a strict superset:
// every one of its properties is there byte for byte, and the dial's two shares
// are the only others.
func requireTrajectoryPlusTheShares(t *testing.T, older, newer json.RawMessage) {
	t.Helper()
	var was, now map[string]json.RawMessage
	if err := json.Unmarshal(older, &was); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(newer, &now); err != nil {
		t.Fatal(err)
	}
	for key, value := range was {
		if string(now[key]) != string(value) {
			t.Errorf("PR 6's trajectory.%s = %s, now %s: an earlier property was changed or removed", key, value, now[key])
		}
	}
	if got := string(now["spent_share"]); got != dashboardSpentShare {
		t.Errorf("trajectory.spent_share = %s, want %s", got, dashboardSpentShare)
	}
	if got := string(now["today_elapsed_share"]); got != dashboardTodayElapsedShare {
		t.Errorf("trajectory.today_elapsed_share = %s, want %s", got, dashboardTodayElapsedShare)
	}
	if len(now) != len(was)+2 {
		t.Errorf("the trajectory has %d properties, want PR 6's %d and the two shares", len(now), len(was))
	}
}

// The answer at PR 8: PR 6's plus `chart`, one point for each of the Period's 30
// days. A target of 100.000 a day, read at the end of the day, so the first
// point is 100.000 and not zero; an actual of zero (nothing is spent) through
// Today, the 14th, which alone is in progress; no actual after it.
const dashboardAnswerPR8Chart = `{"points":[{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-01","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"100000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-02","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"200000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-03","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"300000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-04","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"400000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-05","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"500000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-06","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"600000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-07","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"700000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-08","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"800000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-09","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"900000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-10","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"1000000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-11","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"1100000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-12","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"1200000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-13","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","target":"1300000.0000"},{"actual":"0.0000","actual_all":"0.0000","date":"2026-11-14","day_spent":"0.0000","day_spent_all":"0.0000","day_spent_commitments":"0.0000","in_progress":true,"target":"1400000.0000"},{"date":"2026-11-15","target":"1500000.0000"},{"date":"2026-11-16","target":"1600000.0000"},{"date":"2026-11-17","target":"1700000.0000"},{"date":"2026-11-18","target":"1800000.0000"},{"date":"2026-11-19","target":"1900000.0000"},{"date":"2026-11-20","target":"2000000.0000"},{"date":"2026-11-21","target":"2100000.0000"},{"date":"2026-11-22","target":"2200000.0000"},{"date":"2026-11-23","target":"2300000.0000"},{"date":"2026-11-24","target":"2400000.0000"},{"date":"2026-11-25","target":"2500000.0000"},{"date":"2026-11-26","target":"2600000.0000"},{"date":"2026-11-27","target":"2700000.0000"},{"date":"2026-11-28","target":"2800000.0000"},{"date":"2026-11-29","target":"2900000.0000"},{"date":"2026-11-30","target":"3000000.0000"}]}`

// The answer at PR 7: PR 6's plus `categories` and `pockets`. A Daily Category's
// allocation leaves the Daily Pool alone, so the same Household with one
// allocated Category is PR 6's answer byte for byte plus the one list.
const dashboardAnswerPR7Categories = `[{"active":true,"allocation":"500000.0000","category_display_name":"Food","category_id":"%s","spent":"0.0000"}]`

func TestGetDashboardThroughTheRouterAnswersTheCurrencyAndThePeriodsAndNothingElse(t *testing.T) {
	f := newDashboardFixture(t)

	rec := f.do(http.MethodGet)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != dashboardAnswerWithNoBudget {
		t.Errorf("body = %s, want %s", got, dashboardAnswerWithNoBudget)
	}
}

// HEAD of a Household's first read of a Period materialises it, as GET does:
// RFC 9110 §9.1 has HEAD answer what GET would, and a GET that writes once per
// Period is a HEAD that does. The status and headers are GET's; the body is
// empty.
func TestAFirstHeadMaterialisesThePeriodLikeAFirstGet(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method, func(t *testing.T) {
			f := newDashboardFixture(t)
			if got := f.markers(t); got != "" {
				t.Fatalf("budgets = %q before any read, want none", got)
			}

			rec := f.do(method)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
			}
			if got := f.markers(t); got != "2026-11" {
				t.Errorf("budgets = %q after the first %s, want the 2026-11 marker with no other write", got, method)
			}
			if method == http.MethodHead && rec.Body.Len() != 0 {
				t.Errorf("HEAD body = %q, want empty", rec.Body.String())
			}
			if method == http.MethodHead && rec.Header().Get("Content-Type") != "application/json" {
				t.Errorf("HEAD Content-Type = %q, want GET's", rec.Header().Get("Content-Type"))
			}
		})
	}
}

// GET and HEAD arriving together on a Period nobody has read leave one Period
// and answer alike.
func TestConcurrentFirstGetsAndHeadsThroughTheRouterLeaveOnePeriod(t *testing.T) {
	f := newDashboardFixture(t)
	const n = 24
	codes := make([]int, n)
	bodies := make([]string, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			method := http.MethodGet
			if i%2 == 1 {
				method = http.MethodHead
			}
			rec := f.do(method)
			codes[i], bodies[i] = rec.Code, strings.TrimSpace(rec.Body.String())
		}()
	}
	close(start)
	wg.Wait()

	for i := range n {
		want := dashboardAnswerWithNoBudget
		if i%2 == 1 {
			want = ""
		}
		if codes[i] != http.StatusOK || bodies[i] != want {
			t.Fatalf("request %d answered %d %q, want 200 %q", i, codes[i], bodies[i], want)
		}
	}
	if got := f.markers(t); got != "2026-11" {
		t.Errorf("budgets = %q, want one marker", got)
	}
}

// Without a session the answer is 401 and nothing is written, for both methods.
func TestTheDashboardWithoutASessionIs401AndWritesNothing(t *testing.T) {
	f := newDashboardFixture(t)
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := f.do(method, func(r *http.Request) { r.Header.Del("Cookie") })
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a cookie = %d, want 401", method, rec.Code)
		}
		if method == http.MethodGet && !strings.Contains(rec.Body.String(), `"UNAUTHORIZED"`) {
			t.Errorf("body = %s, want the UNAUTHORIZED envelope", rec.Body.String())
		}
	}
	if got := f.markers(t); got != "" {
		t.Errorf("budgets = %q, want none: an unauthenticated read writes nothing", got)
	}
}

// Only the reads are in the contract: nothing writes a dashboard.
func TestTheDashboardAnswersOnlyReads(t *testing.T) {
	f := newDashboardFixture(t)
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/dashboard", strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Cookie", f.cookie)
		rec := httptest.NewRecorder()
		f.srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s /api/dashboard = %d, want 405", method, rec.Code)
		}
	}
	if got := f.markers(t); got != "" {
		t.Errorf("budgets = %q, want none: a refused method writes nothing", got)
	}
}

// Each PR's answer is a strict superset of the one before it (#155 R5: a
// property joins the wire in the PR that renders it, and none is removed). PR 1's
// golden is the answer of a Household with no Monthly Budget, which stays
// currency alone; once it has one, the same answer gains `trajectory`, and PR 6
// adds the State and the variance to it, losing nothing. Money is a
// four-decimals string, never a number or an exponent.
func TestTheAnswerWithAMonthlyBudgetIsEachEarlierAnswerPlusItsOwnProperties(t *testing.T) {
	f := newDashboardFixture(t)
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-23T00:00:00.000Z')`)

	rec := f.do(http.MethodGet)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	got := strings.TrimSpace(rec.Body.String())
	// PR 6's answer, every property of it byte for byte, and PR 8's `chart` (with
	// #306's four added to each point that has an actual):
	// and the two totals (#332), which hang on the Budget and so read zero here;
	// nothing else (no categories or pockets: nothing is spent or allocated).
	var wholePR6, newer map[string]json.RawMessage
	if err := json.Unmarshal([]byte(dashboardAnswerPR6), &wholePR6); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(got), &newer); err != nil {
		t.Fatal(err)
	}
	for key, value := range wholePR6 {
		if key == "trajectory" {
			requireTrajectoryPlusTheShares(t, value, newer[key])
			continue
		}
		if string(newer[key]) != string(value) {
			t.Errorf("PR 6's %q = %s, now %s: an earlier answer's property was changed or removed", key, value, newer[key])
		}
	}
	if string(newer["chart"]) != dashboardAnswerPR8Chart {
		t.Errorf("chart = %s\nwant %s", newer["chart"], dashboardAnswerPR8Chart)
	}
	if string(newer["period"]) != dashboardPeriodWithABudget || string(newer["periods"]) != dashboardPeriodsWithABudget {
		t.Errorf("period = %s, periods = %s, want the current Period alone, with a Budget", newer["period"], newer["periods"])
	}
	if got, want := string(newer["daily_total"]), `{"daily_pool":"3000000.0000","spent":"0.0000"}`; got != want {
		t.Errorf("daily_total = %s, want %s", got, want)
	}
	if got, want := string(newer["period_total"]), `{"monthly_budget":"3000000.0000","spent":"0.0000"}`; got != want {
		t.Errorf("period_total = %s, want %s", got, want)
	}
	if len(newer) != len(wholePR6)+5 {
		t.Errorf("the answer has %d properties, want PR 6's %d, `chart`, `daily_total`, `period_total`, `period` and `periods`", len(newer), len(wholePR6))
	}

	var older map[string]json.RawMessage
	if err := json.Unmarshal([]byte(dashboardAnswerPR1), &older); err != nil {
		t.Fatal(err)
	}
	for key, value := range older {
		if string(newer[key]) != string(value) {
			t.Errorf("PR 1's %q = %s, PR 6's = %s: an earlier answer's property was changed or removed", key, value, newer[key])
		}
	}
	// PR 3's trajectory is PR 6's with two properties more: every one of its
	// properties is there, byte for byte.
	var pr3, pr6 struct {
		Trajectory map[string]json.RawMessage `json:"trajectory"`
	}
	if err := json.Unmarshal([]byte(dashboardAnswerPR3), &pr3); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(got), &pr6); err != nil {
		t.Fatal(err)
	}
	for key, value := range pr3.Trajectory {
		if string(pr6.Trajectory[key]) != string(value) {
			t.Errorf("PR 3's trajectory.%s = %s, PR 6's = %s: an earlier property was changed or removed", key, value, pr6.Trajectory[key])
		}
	}
	var trajectory map[string]any
	if err := json.Unmarshal(newer["trajectory"], &trajectory); err != nil {
		t.Fatal(err)
	}
	money := regexp.MustCompile(`^-?[0-9]{1,16}\.[0-9]{4}$`)
	for key, value := range trajectory {
		switch key {
		case "days_remaining":
			if _, ok := value.(float64); !ok {
				t.Errorf("days_remaining = %#v, want an integer", value)
			}
		case "left_to_spend_today", "todays_allowance", "remaining_daily_pool", "baseline_daily_budget", "trajectory_variance", "buffer_days":
			// Buffer Days is days and not money, spelled the same way: a string
			// at four decimals, never a JSON number.
			if s, ok := value.(string); !ok || !money.MatchString(s) {
				t.Errorf("%s = %#v, want a string with four decimals", key, value)
			}
		case "state":
			if s, ok := value.(string); !ok || (s != "afloat" && s != "drifting" && s != "taking_on_water") {
				t.Errorf("state = %#v, want one of the three States", value)
			}
		case "spent_share", "today_elapsed_share":
			// A Share is a string of a whole percent, never a JSON number.
			if s, ok := value.(string); !ok || !regexp.MustCompile(`^(0|-?[1-9][0-9]{0,23})$`).MatchString(s) {
				t.Errorf("%s = %#v, want a string of a whole percent", key, value)
			}
		default:
			t.Errorf("trajectory carries %q: not rendered by any merged PR of #155 or by #187 and #295, so not on the wire", key)
		}
		if value == nil {
			t.Errorf("%s is null: an absent property is absent", key)
		}
	}
}

// The setting reaches the figure: after PATCH /household sets `fixed`, the next
// read answers Today's Allowance as the Baseline Daily Budget (CONTEXT: a fixed
// allowance is the baseline in force), and `adaptive` restores the recalculated
// one. Nothing is cached between the two.
func TestPatchingTheAllowanceModeChangesTheNextDashboardRead(t *testing.T) {
	f := newDashboardFixture(t)
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-23T00:00:00.000Z')`)

	trajectory := func() map[string]any {
		t.Helper()
		rec := f.do(http.MethodGet)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}
		var got struct {
			Trajectory map[string]any `json:"trajectory"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got.Trajectory
	}
	patch := func(body string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPatch, "/api/household", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Cookie", f.cookie)
		rec := httptest.NewRecorder()
		f.srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("PATCH %s = %d, want 200 (body %s)", body, rec.Code, rec.Body.String())
		}
	}

	before := trajectory()
	if before["todays_allowance"] != "176470.5882" || before["baseline_daily_budget"] != "100000.0000" {
		t.Fatalf("adaptive trajectory = %v, want an allowance above the baseline", before)
	}

	patch(`{"allowance_mode":"fixed"}`)
	fixed := trajectory()
	if fixed["todays_allowance"] != fixed["baseline_daily_budget"] || fixed["todays_allowance"] != "100000.0000" {
		t.Errorf("fixed: todays_allowance = %v, baseline_daily_budget = %v, want both 100000.0000", fixed["todays_allowance"], fixed["baseline_daily_budget"])
	}

	patch(`{"allowance_mode":"adaptive"}`)
	if again := trajectory(); again["todays_allowance"] != "176470.5882" {
		t.Errorf("adaptive again: todays_allowance = %v, want 176470.5882", again["todays_allowance"])
	}
}

// A Household fully committed has a trajectory with no baseline, no State and
// no variance: each absent, never null.
func TestAFullyCommittedHouseholdsTrajectoryHasNoBaselineProperty(t *testing.T) {
	f := newDashboardFixture(t)
	var rent uuid.UUID
	if err := f.tdb.Pool.QueryRow(context.Background(),
		`INSERT INTO categories (id, household_id, category_display_name, bucket, created_at, updated_at) VALUES (newid(), ?1, 'Rent', 'commitment', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z') RETURNING id`, f.householdID).Scan(&rent); err != nil {
		t.Fatal(err)
	}
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-23T00:00:00.000Z')`)
	if _, err := f.tdb.Pool.Exec(context.Background(),
		`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-11', ?2, money(3500000), '2026-11-23T00:00:00.000Z')`, f.householdID, rent); err != nil {
		t.Fatal(err)
	}

	rec := f.do(http.MethodGet)

	// The chart is there, and is a flat target at zero: it is the trajectory
	// that says there is no pace, not the chart that goes missing.
	var got struct {
		Currency   string          `json:"currency"`
		Trajectory json.RawMessage `json:"trajectory"`
		Chart      struct {
			Points []struct {
				Target string `json:"target"`
			} `json:"points"`
		} `json:"chart"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("answer = %d %s (%v)", rec.Code, rec.Body.String(), err)
	}
	// No `spent_share`: a share of a pool at or below zero is nothing. Today
	// Elapsed is there all the same: the dial's marker does not need a pool.
	const want = `{"days_remaining":17,"left_to_spend_today":"-29411.7648","remaining_daily_pool":"-500000.0000","today_elapsed_share":"25","todays_allowance":"-29411.7648"}`
	if got.Currency != "IDR" || string(got.Trajectory) != want {
		t.Errorf("answer = %s %s\nwant IDR %s", got.Currency, got.Trajectory, want)
	}
	if len(got.Chart.Points) != 30 {
		t.Fatalf("chart has %d points, want 30", len(got.Chart.Points))
	}
	for i, p := range got.Chart.Points {
		if p.Target != "0.0000" {
			t.Errorf("point %d target = %s, want the flat zero of a fully committed Period", i+1, p.Target)
		}
	}
}

func (f dashboardFixture) mustExec(t *testing.T, sql string) {
	t.Helper()
	if _, err := f.tdb.Pool.Exec(context.Background(), sql, f.householdID); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// PR 7 adds `categories` and `pockets` to PR 6's answer and changes nothing of it:
// the same Household with one Daily Category allocated (which moves no pool) is
// PR 6's answer, every property byte for byte, and the one list; no Pocket has
// spend, so `pockets` is omitted rather than empty.
func TestTheAnswerWithABreakdownIsPR6sAnswerPlusItsOwnProperties(t *testing.T) {
	f := newDashboardFixture(t)
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-23T00:00:00.000Z')`)
	food := f.tdb.CreateCategory(t, f.householdID, "Food", "daily")
	if _, err := f.tdb.Pool.Exec(context.Background(),
		`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-11', ?2, money(500000), '2026-11-23T00:00:00.000Z')`,
		f.householdID, food); err != nil {
		t.Fatal(err)
	}

	rec := f.do(http.MethodGet)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var older, newer map[string]json.RawMessage
	if err := json.Unmarshal([]byte(dashboardAnswerPR6), &older); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &newer); err != nil {
		t.Fatal(err)
	}
	for key, value := range older {
		if key == "trajectory" {
			requireTrajectoryPlusTheShares(t, value, newer[key])
			continue
		}
		if string(newer[key]) != string(value) {
			t.Errorf("PR 6's %q = %s, PR 7's = %s: an earlier property was changed or removed", key, value, newer[key])
		}
	}
	wantCategories := fmt.Sprintf(dashboardAnswerPR7Categories, uuidText(food))
	if got := string(newer["categories"]); got != wantCategories {
		t.Errorf("categories = %s\nwant %s", got, wantCategories)
	}
	if _, ok := newer["pockets"]; ok {
		t.Errorf("pockets = %s, want it omitted: no Pocket has spend", newer["pockets"])
	}
	// The two totals (#332) are there with the Budget: the pool in force (3.000.000,
	// the allocation moving none) and nothing spent, the Monthly Budget and the
	// same nothing. The Pockets list is omitted and its total is not.
	if got, want := string(newer["daily_total"]), `{"daily_pool":"3000000.0000","spent":"0.0000"}`; got != want {
		t.Errorf("daily_total = %s, want %s", got, want)
	}
	if got, want := string(newer["period_total"]), `{"monthly_budget":"3000000.0000","spent":"0.0000"}`; got != want {
		t.Errorf("period_total = %s, want %s", got, want)
	}
	if len(newer) != len(older)+6 {
		t.Errorf("the answer has %d properties, want PR 6's %d, `categories`, `daily_total`, `period_total`, `chart`, `period` and `periods`", len(newer), len(older))
	}
}

// The wire's spelling of both lists, through the router and the spec validator:
// money at four decimals, ids and names beside every figure, the uncategorised
// row with nothing but its spend, a refund negative, the order as the server
// declared it, and no `null` anywhere.
func TestBothBreakdownsAreSpelledAsTheContractSaysAndOrderedOnTheServer(t *testing.T) {
	f := newDashboardFixture(t)
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-23T00:00:00.000Z')`)
	wallet := f.tdb.CreatePocket(t, f.householdID, "Wallet")
	card := f.tdb.CreatePocket(t, f.householdID, "Card")
	food := f.tdb.CreateCategory(t, f.householdID, "Food", "daily")
	rent := f.tdb.CreateCategory(t, f.householdID, "Rent", "commitment")
	for _, e := range []struct {
		pocket, category uuid.UUID
		on, amount       string
	}{
		{wallet, food, "2026-11-05", "12000"},
		{wallet, uuid.UUID{}, "2026-11-06", "30000"},
		{card, food, "2026-11-07", "-2000"},
		{card, rent, "2026-11-08", "900000"},
		{wallet, food, "2026-11-20", "555"}, // after Today: in neither list
	} {
		var category any
		if e.category != uuid.Nil {
			category = e.category
		}
		if _, err := f.tdb.Pool.Exec(context.Background(),
			`INSERT INTO expenses (id, household_id, occurred_on, amount, currency, pocket_id, category_id, captured_at, created_at, updated_at) VALUES (?1, ?2, ?3, money(?4), 'IDR', ?5, ?6, '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
			testutil.NewUUID(t), f.householdID, e.on, e.amount, e.pocket, category); err != nil {
			t.Fatal(err)
		}
	}

	rec := f.do(http.MethodGet)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var got struct {
		Categories []map[string]any `json:"categories"`
		Pockets    []map[string]any `json:"pockets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	wantCategories := []map[string]any{
		{"spent": "30000.0000"},
		{"category_id": uuidText(food), "category_display_name": "Food", "active": true, "spent": "10000.0000"},
	}
	wantPockets := []map[string]any{
		{"pocket_id": uuidText(card), "pocket_display_name": "Card", "active": true, "spent": "898000.0000"},
		{"pocket_id": uuidText(wallet), "pocket_display_name": "Wallet", "active": true, "spent": "42000.0000"},
	}
	if !reflect.DeepEqual(got.Categories, wantCategories) {
		t.Errorf("categories = %v\nwant %v", got.Categories, wantCategories)
	}
	if !reflect.DeepEqual(got.Pockets, wantPockets) {
		t.Errorf("pockets = %v\nwant %v", got.Pockets, wantPockets)
	}
	if strings.Contains(rec.Body.String(), "null") {
		t.Errorf("the answer carries a null: %s", rec.Body.String())
	}
}

func uuidText(id uuid.UUID) string { return uuid.UUID(id).String() }

// PR 9's `commitments`, through the router and the spec validator: the totals
// and every row at four decimals, a still due that is negative keeps its sign
// (a Commitment paid more than it was set at is not clamped), the rows in the
// Category list's order, the names and flags beside the figures, a future-dated
// payment not yet paid, and no `null` (every money is compared as its exact
// four-decimal string). The panel is the Commitments alone: the
// Daily Category is in no row.
func TestCommitmentsAreSpelledAsTheContractSaysAndKeepASignedStillDue(t *testing.T) {
	f := newDashboardFixture(t)
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(6000000), '2026-11-23T00:00:00.000Z')`)
	wallet := f.tdb.CreatePocket(t, f.householdID, "Wallet")
	rent := f.tdb.CreateCategory(t, f.householdID, "Rent", "commitment")
	tax := f.tdb.CreateCategory(t, f.householdID, "Tax", "commitment")
	food := f.tdb.CreateCategory(t, f.householdID, "Food", "daily")
	for category, allocation := range map[uuid.UUID]string{rent: "2000000", tax: "1000000", food: "500000"} {
		if _, err := f.tdb.Pool.Exec(context.Background(),
			`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-11', ?2, money(?3), '2026-11-23T00:00:00.000Z')`,
			f.householdID, category, allocation); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range []struct {
		category   uuid.UUID
		on, amount string
	}{
		{rent, "2026-11-03", "2000000"},
		{tax, "2026-11-04", "1200000"}, // more than set aside
		{tax, "2026-11-25", "5000"},    // after Today: not paid yet
		{food, "2026-11-05", "12000"},
	} {
		if _, err := f.tdb.Pool.Exec(context.Background(),
			`INSERT INTO expenses (id, household_id, occurred_on, amount, currency, pocket_id, category_id, captured_at, created_at, updated_at) VALUES (?1, ?2, ?3, money(?4), 'IDR', ?5, ?6, '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
			testutil.NewUUID(t), f.householdID, e.on, e.amount, wallet, e.category); err != nil {
			t.Fatal(err)
		}
	}

	rec := f.do(http.MethodGet)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	var got struct {
		Commitments map[string]any `json:"commitments"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"commitments_budget": "3000000.0000",
		"paid":               "3200000.0000",
		"still_due":          "-200000.0000",
		"items": []any{
			map[string]any{"category_id": uuidText(rent), "category_display_name": "Rent", "active": true, "allocation": "2000000.0000", "paid": "2000000.0000", "still_due": "0.0000"},
			map[string]any{"category_id": uuidText(tax), "category_display_name": "Tax", "active": true, "allocation": "1000000.0000", "paid": "1200000.0000", "still_due": "-200000.0000"},
		},
	}
	if !reflect.DeepEqual(got.Commitments, want) {
		t.Errorf("commitments = %v\nwant %v", got.Commitments, want)
	}
	if strings.Contains(rec.Body.String(), "null") {
		t.Errorf("the answer carries a null: %s", rec.Body.String())
	}
}

// withPeriod names a Period in the query, the way a client does.
func withPeriod(value string) func(*http.Request) {
	return func(r *http.Request) { r.URL.RawQuery = "period=" + value }
}

// A `period` that is not shaped YYYY-MM is VALIDATION {period, pattern} before
// the handler runs, and, as for every other parameter, only to a caller who has
// a session: without one it is 401, and neither writes a row.
func TestAMalformedPeriodIsVALIDATIONPatternToASessionAndUnauthorizedToNoOne(t *testing.T) {
	f := newDashboardFixture(t)
	for name, value := range map[string]string{
		"a month 13":        "2026-13",
		"a month 00":        "2026-00",
		"not a date":        "abc",
		"a one-digit month": "2026-1",
		"a full date":       "2026-11-14",
		"a trailing space":  "2026-11%20",
		"empty":             "",
	} {
		t.Run(name, func(t *testing.T) {
			rec := f.do(http.MethodGet, withPeriod(value))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}
			var body struct {
				Code string         `json:"code"`
				Args map[string]any `json:"args"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != "VALIDATION" || body.Args["field"] != "period" || body.Args["rule"] != "pattern" {
				t.Errorf("body = %s, want VALIDATION {field: period, rule: pattern}", rec.Body.String())
			}

			anon := f.do(http.MethodGet, withPeriod(value), func(r *http.Request) { r.Header.Del("Cookie") })
			if anon.Code != http.StatusUnauthorized {
				t.Errorf("without a cookie = %d, want 401: a caller with no session learns nothing about the parameter", anon.Code)
			}
		})
	}
	if got := f.markers(t); got != "" {
		t.Errorf("budgets = %q, want none: a refused request writes nothing, not even the current Period", got)
	}
}

// Naming a past Period, a gap or a refused one writes no row, GET or HEAD,
// and does not make the current Period either: the only read that writes is the
// current Period's first read (#172 ruling 9). The first request that does not
// name one makes it, and only it.
func TestNamingAnotherPeriodNeverWritesThroughTheRouterGetOrHead(t *testing.T) {
	f := newDashboardFixture(t)
	f.mustExec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-08', '2026-11-23T00:00:00.000Z'), (?1, '2026-10', '2026-11-23T00:00:00.000Z')`)
	f.mustExec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-08', money(3000000), '2026-11-23T00:00:00.000Z'), (?1, '2026-10', money(3000000), '2026-11-23T00:00:00.000Z')`)
	rows := func() string {
		var s string
		if err := f.tdb.Pool.QueryRow(context.Background(),
			`SELECT (SELECT count(*) FROM budgets) || '/' || (SELECT count(*) FROM monthly_budgets) || '/' || (SELECT count(*) FROM allocations)`).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := rows()

	for _, tc := range []struct {
		period string
		status int
	}{
		{"2026-10", http.StatusOK},         // a past Period with a Budget
		{"2026-09", http.StatusOK},         // a gap
		{"2026-08", http.StatusOK},         // the first Period
		{"2026-07", http.StatusBadRequest}, // before it
		{"2026-12", http.StatusBadRequest}, // the future
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			rec := f.do(method, withPeriod(tc.period))
			if rec.Code != tc.status {
				t.Errorf("%s ?period=%s = %d, want %d (body %s)", method, tc.period, rec.Code, tc.status, rec.Body.String())
			}
			if method == http.MethodHead && rec.Body.Len() != 0 {
				t.Errorf("HEAD ?period=%s body = %q, want empty", tc.period, rec.Body.String())
			}
		}
	}

	if got := rows(); got != before {
		t.Errorf("budgets/monthly_budgets/allocations = %s, want %s: a named Period was brought into being or written", got, before)
	}
	if got := f.markers(t); got != "2026-08,2026-10" {
		t.Errorf("budgets = %q, want the two that were there", got)
	}

	if rec := f.do(http.MethodHead); rec.Code != http.StatusOK {
		t.Fatalf("HEAD of the current Period = %d, want 200", rec.Code)
	}
	if got := f.markers(t); got != "2026-08,2026-10,2026-11" {
		t.Errorf("budgets = %q after the current Period's first read, want 2026-11 and no gap made", got)
	}
}
