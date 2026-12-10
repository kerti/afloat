package dashboard_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// ---- first read ------------------------------------------------------------

// A Household that has never read anything has no Period yet: the first read of
// the dashboard brings it into being, as GET /budget's does (PRD S13), and
// answers the currency. Nothing else is written.
func TestAHouseholdsFirstReadMaterialisesItsPeriodAndAnswersItsCurrency(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")

	got := f.get(ctx, t)

	if got.Currency != "IDR" {
		t.Errorf("currency = %q, want IDR", got.Currency)
	}
	if got := f.scan(t, `SELECT group_concat(year_month, ',') FROM budgets WHERE household_id = ?1`, householdID); got != "2026-11" {
		t.Errorf("budgets = %q, want exactly the 2026-11 marker", got)
	}
	if got := f.scan(t, `SELECT count(*) FROM monthly_budgets WHERE household_id = ?1`, householdID); got != "0" {
		t.Errorf("monthly_budgets rows = %s, want none: the first Period ever copies nothing", got)
	}
}

// The Budget a Household carried forward is the Budget the dashboard's first
// read of the new Period carries: it is the same sequence GET /budget runs
// (budget.EnsurePeriod), so a Household is never told by Home that it has none
// when the plan screen would show it.
func TestTheFirstReadOfANewPeriodCarriesTheBudgetForwardAsGetBudgetDoes(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	rent := f.tdb.CreateCategory(t, householdID, "Rent", "commitment")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-10', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-10', ?2, money(2000000), '2026-11-23T00:00:00.000Z')`, householdID, rent)

	f.get(ctx, t)

	afterDashboard := f.periodRows(t, householdID)
	if got := f.scan(t, `SELECT moneystr(monthly_budget) FROM monthly_budgets WHERE household_id = ?1 AND year_month = '2026-11'`, householdID); got != "6000000.0000" {
		t.Errorf("the copied Monthly Budget = %q, want 6000000.0000 as the October one stands", got)
	}
	if got := f.scan(t, `SELECT moneystr(allocation) FROM allocations WHERE household_id = ?1 AND year_month = '2026-11'`, householdID); got != "2000000.0000" {
		t.Errorf("the copied allocation = %q, want 2000000.0000 as the October one stands", got)
	}

	// The same state reached by GET /budget instead: the rows are identical,
	// ids and timestamps aside (the copied rows carry the same values either way).
	budgetHandlers := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.now})
	f.exec(t, `DELETE FROM allocations WHERE household_id = ?1 AND year_month = '2026-11'`, householdID)
	f.exec(t, `DELETE FROM monthly_budgets WHERE household_id = ?1 AND year_month = '2026-11'`, householdID)
	f.exec(t, `DELETE FROM budgets WHERE household_id = ?1 AND year_month = '2026-11'`, householdID)
	if _, err := budgetHandlers.GetBudget(ctx, api.GetBudgetRequestObject{}); err != nil {
		t.Fatalf("GetBudget: %v", err)
	}
	if afterBudget := f.periodRows(t, householdID); stripStamps(afterBudget) != stripStamps(afterDashboard) {
		t.Errorf("GET /budget left\n%s\nthe dashboard left\n%s", afterBudget, afterDashboard)
	}
}

// stripStamps drops the timestamps of a periodRows dump, which differ between
// two runs of the same write.
func stripStamps(s string) string {
	var out []string
	for _, part := range strings.Split(s, `"`) {
		if strings.Contains(part, "T") && strings.Contains(part, ":") && strings.Contains(part, "-") && len(part) > 20 {
			continue
		}
		out = append(out, part)
	}
	return strings.Join(out, `"`)
}

// A request that finds its Period there writes nothing, so it opens no write
// transaction; its one transaction is the snapshot it reads from, a read
// transaction.
func TestARequestThatFindsThePeriodThereOpensNoWriteTransactionAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	f.get(ctx, t)
	before := f.periodRows(t, householdID)
	writes, snapshots := f.begins.writes(), f.begins.snapshots()

	f.get(ctx, t)
	f.get(ctx, t)

	if n := f.begins.writes(); n != writes {
		t.Errorf("write transactions opened by two reads of an existing Period = %d, want 0", n-writes)
	}
	if got := f.begins.snapshots() - snapshots; got != 2 {
		t.Errorf("snapshots opened by two reads = %d, want 2", got)
	}
	if after := f.periodRows(t, householdID); after != before {
		t.Errorf("rows changed by a read:\n%s\n%s", before, after)
	}
}

// Home is the first read of every Period, so the first read after a boundary
// is a dashboard's, and many of them may arrive together (two members, two
// tabs), alongside a Budget change on the same new Period (both call
// budget.EnsurePeriod, as #130's recipe mixes them). One Period, one copy, one
// answer, whoever wins. Repeated over twelve
// Periods because the window a faulty materialiser leaves open is narrow, and
// checked for a marker without its copy the moment each answer comes back.
func TestConcurrentFirstReadsOfOnePeriodLeaveOnePeriodAndNeverAMarkerWithoutItsCopy(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-01', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-01', money(6000000), '2026-11-23T00:00:00.000Z')`, householdID)
	budgets := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.now})

	for month := 2; month <= 12; month++ {
		f.clock.set(t, fmt.Sprintf("2026-%02d-10T10:00:00+07:00", month))
		label := fmt.Sprintf("2026-%02d", month)
		wantRemaining := time.Date(2026, time.Month(month)+1, 0, 0, 0, 0, 0, time.UTC).Day() - 9 // the 10th: nine days elapsed
		var wg sync.WaitGroup
		var mu sync.Mutex
		var problems []string
		fail := func(format string, args ...any) {
			mu.Lock()
			defer mu.Unlock()
			problems = append(problems, fmt.Sprintf(format, args...))
		}
		start := make(chan struct{})
		for i := range 12 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if i%3 == 0 {
					resp, err := budgets.UpdateBudget(ctx, api.UpdateBudgetRequestObject{Body: &api.UpdateBudgetJSONRequestBody{}})
					if _, ok := resp.(api.UpdateBudget200JSONResponse); err != nil || !ok {
						fail("patch: %#v %v", resp, err)
					}
					return
				}
				resp, err := f.handlers.GetDashboard(ctx, api.GetDashboardRequestObject{})
				rec := httptest.NewRecorder()
				if err != nil {
					fail("get: %v", err)
					return
				}
				// The Budget carried forward is read: 6.000.000 on day 10, so the
				// pool of the Period is whole and nothing is spent.
				var got api.Dashboard
				if err := resp.VisitGetDashboardResponse(rec); err != nil || rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil ||
					got.Currency != "IDR" || got.Trajectory == nil || got.Trajectory.RemainingDailyPool != "6000000.0000" || got.Trajectory.DaysRemaining != wantRemaining {
					fail("get: %d %q %v, want 6000000.0000 left over %d days", rec.Code, rec.Body.String(), err, wantRemaining)
					return
				}
				// The answer is back, so the Period is committed whole: a marker
				// without its copy is a Period that looks materialised and is
				// empty.
				var markers, copies int
				if err := f.tdb.Pool.QueryRow(context.Background(),
					`SELECT (SELECT count(*) FROM budgets WHERE household_id = ?1 AND year_month = ?2),
					        (SELECT count(*) FROM monthly_budgets WHERE household_id = ?1 AND year_month = ?2)`,
					householdID, label).Scan(&markers, &copies); err != nil {
					fail("count: %v", err)
					return
				}
				if markers != 1 || copies != 1 {
					fail("after an answer: %d markers and %d copies of %s, want 1 and 1", markers, copies, label)
				}
			}()
		}
		close(start)
		wg.Wait()
		if len(problems) > 0 {
			t.Fatalf("month %d: %v", month, problems)
		}
	}
	if got := f.scan(t, `SELECT group_concat(year_month, ',' ORDER BY year_month) FROM budgets WHERE household_id = ?1`, householdID); got !=
		"2026-01,2026-02,2026-03,2026-04,2026-05,2026-06,2026-07,2026-08,2026-09,2026-10,2026-11,2026-12" {
		t.Errorf("budgets = %q, want one marker per Period", got)
	}
	if got := f.scan(t, `SELECT count(*) FROM monthly_budgets WHERE household_id = ?1`, householdID); got != "12" {
		t.Errorf("monthly_budgets rows = %s, want 12: one per Period", got)
	}
}

// Two Households' first reads do not touch each other's Period: the marker is
// each one's own.
func TestADifferentHouseholdsFirstReadDoesNotMaterialiseThisOnesPeriod(t *testing.T) {
	f := newFixture(t)
	mine, myCtx := f.member(t, "Mine", "a@example.com")
	theirs, _ := f.member(t, "Theirs", "b@example.com")

	f.get(myCtx, t)

	if rows := f.periodRows(t, theirs); rows != "||" {
		t.Errorf("the other Household's rows = %q, want none: a read writes only its own Household's Period", rows)
	}
	if rows := f.periodRows(t, mine); rows == "||" {
		t.Error("this Household's Period was not materialised")
	}
}

// ---- the snapshot ----------------------------------------------------------

// hookBeginner runs fn once. With atBegin it runs before the snapshot is opened
// (after the Period was ensured and the Position worked out), on the test's own
// goroutine, so the connection is free for fn. Otherwise it runs just before the
// snapshot's before-th statement (the first when before is 0), or before the
// first statement whose text contains beforeSQL (sqlc leaves "-- name: X" in
// front of every statement), on another goroutine: with one writer and the
// snapshot holding the connection, fn cannot finish until the snapshot ends, so
// the hook gives it up to 500ms and goes on, and wait() joins it. With
// unserialised the snapshot's statements are autocommitted one by one, which is
// the variant a red proof runs. Until fn is set it does nothing.
type hookBeginner struct {
	budget.Beginner
	mu        sync.Mutex
	fn        func()
	before    int
	beforeSQL string
	atBegin   bool
	// unserialised and raw: see above.
	unserialised bool
	raw          *sql.DB
	done         bool
	finished     chan struct{}
}

func (b *hookBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	if b.atBegin {
		b.mu.Lock()
		run := b.fn != nil && !b.done
		fn := b.fn
		if run {
			b.done = true
		}
		b.mu.Unlock()
		if run {
			fn()
		}
	}
	seen := 0
	return testutil.HookBeginner{
		Inner:        b.Beginner,
		Raw:          b.raw,
		Unserialised: b.unserialised,
		Tx: testutil.HookTx{Before: func(_ txguard.Tx, query string, _ []any) {
			seen++
			b.fire(query, seen)
		}},
	}.BeginRead(ctx)
}

func (b *hookBeginner) fire(query string, seen int) {
	b.mu.Lock()
	reached := seen >= max(b.before, 1)
	if b.beforeSQL != "" {
		reached = strings.Contains(query, b.beforeSQL)
	}
	run := !b.atBegin && b.fn != nil && !b.done && reached
	var finished chan struct{}
	if run {
		b.done = true
		b.finished = make(chan struct{})
		finished = b.finished
	}
	fn := b.fn
	b.mu.Unlock()
	if !run {
		return
	}
	go func() {
		defer close(finished)
		fn()
	}()
	select {
	case <-finished:
	case <-time.After(500 * time.Millisecond):
	}
}

// wait joins fn, which may still be waiting for the snapshot to end.
func (b *hookBeginner) wait(t *testing.T) {
	t.Helper()
	b.mu.Lock()
	finished := b.finished
	b.mu.Unlock()
	if finished == nil {
		return
	}
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("the hooked write never finished")
	}
}

// What the answer says about the Household is read in the snapshot, which is
// opened after the Period is ensured, and not carried from the read that
// worked out Today before it. A Household whose currency changes between the
// two (permitted while it has no Expense) is answered in the currency it has
// when the snapshot is taken, so the figures and the currency stating them are
// read together.
func TestTheCurrencyIsReadInTheSnapshotNotBeforeThePeriodWasEnsured(t *testing.T) {
	hook := &hookBeginner{atBegin: true}
	f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { hook.Beginner = b; return hook })
	householdID, ctx := f.member(t, "Home", "a@example.com")
	hook.fn = func() {
		f.exec(t, `UPDATE households SET reporting_currency = 'USD' WHERE id = ?1`, householdID)
	}

	got := f.get(ctx, t)

	if got.Currency != "USD" {
		t.Errorf("currency = %q: the answer was stated in the currency read before the snapshot, want USD, the one in force when it was read", got.Currency)
	}
	if !hook.done {
		t.Error("the hook never ran: the read did not go through the snapshot")
	}
}

// answerOf is the dashboard's whole answer as bytes: what two reads must
// agree on to be one answer.
func (f fixture) answerOf(ctx context.Context, t *testing.T) string {
	t.Helper()
	resp, err := f.handlers.GetDashboard(ctx, api.GetDashboardRequestObject{})
	if err != nil {
		t.Fatalf("GetDashboard: %v", err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitGetDashboardResponse(rec); err != nil || rec.Code != 200 {
		t.Fatalf("GetDashboard = %d %q %v, want 200", rec.Code, rec.Body.String(), err)
	}
	return rec.Body.String()
}

// seedTearHousehold is a Household whose answer a single write can change in
// two of the statements that make it: a Monthly Budget of 3.000.000 and one
// Expense of 100.000, read on the 14th.
func (f fixture) seedTearHousehold(t *testing.T) (householdID, pocket uuid.UUID, ctx context.Context) {
	t.Helper()
	householdID, ctx = f.member(t, "Home", "a@example.com")
	pocket = f.tdb.CreatePocket(t, householdID, "Wallet")
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, '2026-11', money(3000000), '2026-11-23T00:00:00.000Z')`, householdID)
	f.expense(t, householdID, pocket, uuid.UUID{}, "2026-11-05", "100000")
	return householdID, pocket, ctx
}

// tearingWrite is one transaction that moves the Monthly Budget (read by the
// answer's second statement) and adds an Expense (read by its last), so a read
// that sees the first as it was and the second as it became is a Budget that
// never existed with spending it never had.
func (f fixture) tearingWrite(t *testing.T, householdID, pocket uuid.UUID) func() {
	return func() {
		bg := context.Background()
		tx, err := f.tdb.Pool.Begin(bg)
		if err != nil {
			t.Errorf("begin: %v", err)
			return
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(bg, `UPDATE monthly_budgets SET monthly_budget = 60000000000, updated_at = '2026-11-23T00:00:00.000Z' WHERE household_id = ?1 AND year_month = '2026-11'`, householdID); err != nil {
			t.Errorf("update: %v", err)
			return
		}
		if _, err := tx.ExecContext(bg, `INSERT INTO expenses (id, household_id, occurred_on, amount, currency, pocket_id, captured_at, created_at, updated_at) VALUES (?1, ?2, '2026-11-10', 5000000000, 'IDR', ?3, '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`, testutil.NewUUID(t), householdID, pocket); err != nil {
			t.Errorf("insert: %v", err)
			return
		}
		if err := tx.Commit(); err != nil {
			t.Errorf("commit: %v", err)
		}
	}
}

// A write that starts between the answer's statements is in the answer whole or
// not at all. The snapshot is one read transaction holding the one connection,
// so the write cannot begin until it ends: the answer is the state before the
// write.
func TestAWriteCommittedBetweenTheStatementsIsInTheAnswerWholeOrNotAtAll(t *testing.T) {
	// The write lands before CurrentAllocations: after the Monthly Budget is
	// read, before the allocations and the spend.
	hook := &hookBeginner{beforeSQL: "name: CurrentAllocations"}
	f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { hook.Beginner = b; return hook })
	householdID, pocket, ctx := f.seedTearHousehold(t)

	before := f.answerOf(ctx, t)

	hook.fn = f.tearingWrite(t, householdID, pocket)
	during := f.answerOf(ctx, t)
	if !hook.done {
		t.Fatal("the write never ran between the statements")
	}
	hook.wait(t)
	after := f.answerOf(ctx, t)

	if after == before {
		t.Fatalf("the write changed nothing a read can see (%s): this test would prove nothing", after)
	}
	if during != before && during != after {
		t.Errorf("the answer is neither state of the Household:\n before %s\n during %s\n after  %s", before, during, after)
	}
	if during != before {
		t.Errorf("the answer saw the write the snapshot began before:\n before %s\n during %s", before, during)
	}
}

// The red proof, kept: the same write against an answer whose statements are
// not one transaction (each autocommits) is torn, neither state of the
// Household. If this stops tearing, the read transaction is no longer what makes
// the answer whole.
func TestAnUnserialisedAnswerIsTornByAWriteBetweenItsStatements(t *testing.T) {
	hook := &hookBeginner{beforeSQL: "name: CurrentAllocations"}
	f := newFixture(t)
	hook.Beginner = f.tdb.Pool
	hook.unserialised, hook.raw = true, f.tdb.DB
	f.handlers = dashboard.New(dashboard.Deps{Querier: f.tdb.Queries, Beginner: hook, Now: f.clock.now})
	householdID, pocket, ctx := f.seedTearHousehold(t)

	before := f.answerOf(ctx, t)
	hook.fn = f.tearingWrite(t, householdID, pocket)
	during := f.answerOf(ctx, t)
	hook.wait(t)
	after := f.answerOf(ctx, t)

	if after == before {
		t.Fatalf("the write changed nothing a read can see (%s): this test would prove nothing", after)
	}
	if during == before || during == after {
		t.Errorf("the answer is whole (%s): the unserialised read was expected to be torn", during)
	}
}

// A setting that moves the window (period_start_day) edited after the Position
// was worked out is not in the answer: every figure is keyed by the one Period
// the request located, so the answer is the one a request a moment earlier
// would have given, never the old Period's Budget over the new window's
// Expenses. Checked with the edit before the snapshot is opened and between two
// of its statements (where, with one writer, it waits for the snapshot to end).
func TestAPeriodStartDayEditedAfterThePositionWasWorkedOutDoesNotTearTheAnswer(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook func() *hookBeginner
	}{
		{"before the snapshot", func() *hookBeginner { return &hookBeginner{atBegin: true} }},
		{"between two statements", func() *hookBeginner { return &hookBeginner{beforeSQL: "name: CurrentAllocations"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hook := tc.hook()
			f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { hook.Beginner = b; return hook })
			householdID, pocket, ctx := f.seedTearHousehold(t)
			// Spend that the new window (20 Oct to 19 Nov) would count and the old
			// (1 to 30 Nov) does not: 28 Oct.
			f.expense(t, householdID, pocket, uuid.UUID{}, "2026-10-28", "250000")

			beforeEdit := f.answerOf(ctx, t)

			hook.fn = func() {
				f.exec(t, `UPDATE households SET period_start_day = 20 WHERE id = ?1`, householdID)
			}
			during := f.answerOf(ctx, t)
			if !hook.done {
				t.Fatal("the edit never ran after the Position was worked out")
			}
			hook.wait(t)
			afterEdit := f.answerOf(ctx, t)

			if afterEdit == beforeEdit {
				t.Fatalf("re-cutting the window changed nothing a read can see (%s): this test would prove nothing", afterEdit)
			}
			if during != beforeEdit {
				t.Errorf("the answer is not the one for the Period the request located:\n before the edit %s\n during         %s\n after the edit  %s", beforeEdit, during, afterEdit)
			}
		})
	}
}

// ---- failures --------------------------------------------------------------

var errBoom = errors.New("boom")

func capturedLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

type failingQuerier struct {
	db.Querier
	failHousehold bool
	failExists    bool
}

func (q failingQuerier) GetHouseholdByID(ctx context.Context, id uuid.UUID) (db.Household, error) {
	if q.failHousehold {
		return db.Household{}, errBoom
	}
	return q.Querier.GetHouseholdByID(ctx, id)
}

func (q failingQuerier) BudgetExists(ctx context.Context, arg db.BudgetExistsParams) (bool, error) {
	if q.failExists {
		return false, errBoom
	}
	return q.Querier.BudgetExists(ctx, arg)
}

type failingBeginner struct {
	budget.Beginner
	failBegin   bool // the write transaction that materialises
	failBeginTx bool // the snapshot
}

func (b failingBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	if b.failBegin {
		return nil, errBoom
	}
	return b.Beginner.Begin(ctx)
}

func (b failingBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	if b.failBeginTx {
		return nil, errBoom
	}
	return b.Beginner.BeginRead(ctx)
}

// Every failure is 500 INTERNAL, logs the path and the error and never a name,
// and a failed materialising leaves no marker (the marker and its copy are one
// transaction).
func TestAFailureAtAnyStepIs500AndLeaksNothing(t *testing.T) {
	for _, tc := range []struct {
		name  string
		wrapQ func(db.Querier) db.Querier
		wrapT func(budget.Beginner) budget.Beginner
	}{
		{"looking up the Household", func(q db.Querier) db.Querier { return failingQuerier{Querier: q, failHousehold: true} }, nil},
		{"looking up the Period", func(q db.Querier) db.Querier { return failingQuerier{Querier: q, failExists: true} }, nil},
		{"materialising the Period", nil, func(b budget.Beginner) budget.Beginner { return failingBeginner{Beginner: b, failBegin: true} }},
		{"opening the snapshot", nil, func(b budget.Beginner) budget.Beginner { return failingBeginner{Beginner: b, failBeginTx: true} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureWith(t, tc.wrapQ, tc.wrapT)
			householdID, ctx := f.member(t, "Secret Household Name", "secret@example.com")
			logs := capturedLog(t)

			resp, err := f.handlers.GetDashboard(ctx, api.GetDashboardRequestObject{})

			if got, ok := resp.(api.GetDashboard500JSONResponse); err != nil || !ok || got.Code != api.INTERNAL {
				t.Fatalf("GetDashboard = %#v %v, want 500 INTERNAL", resp, err)
			}
			for _, secret := range []string{"Secret Household Name", "secret@example.com"} {
				if strings.Contains(logs.String(), secret) {
					t.Errorf("the log leaks %q:\n%s", secret, logs.String())
				}
			}
			if tc.name == "materialising the Period" {
				if rows := f.periodRows(t, householdID); rows != "||" {
					t.Errorf("rows = %q after a failed materialising, want none", rows)
				}
			}
		})
	}
}

// A failure of the snapshot after the Period was committed is 500, the Period
// stands (it is what the next read would have made) and a repeat answers.
func TestARepeatAfterAFailedSnapshotAnswers(t *testing.T) {
	f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { return failingBeginner{Beginner: b, failBeginTx: true} })
	householdID, ctx := f.member(t, "Home", "a@example.com")
	capturedLog(t)
	if resp, _ := f.handlers.GetDashboard(ctx, api.GetDashboardRequestObject{}); resp == nil {
		t.Fatal("no response")
	}
	if rows := f.periodRows(t, householdID); rows == "||" {
		t.Error("the Period was not committed before the snapshot failed")
	}

	healthy := dashboard.New(dashboard.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.now})
	resp, err := healthy.GetDashboard(ctx, api.GetDashboardRequestObject{})
	if got, ok := resp.(api.GetDashboard200JSONResponse); err != nil || !ok || got.Currency != "IDR" {
		t.Fatalf("the repeat = %#v %v, want 200 IDR", resp, err)
	}
}

func TestAnUnknownTimeZoneOnTheUserIs500NotAGuess(t *testing.T) {
	f := newFixture(t)
	householdID, _ := f.member(t, "Home", "a@example.com")
	f.exec(t, `UPDATE users SET time_zone = 'Mars/Olympus' WHERE household_id = ?1`, householdID)
	ctx := f.ctxOf(t, userOf(t, f, householdID))
	capturedLog(t)

	resp, err := f.handlers.GetDashboard(ctx, api.GetDashboardRequestObject{})

	if got, ok := resp.(api.GetDashboard500JSONResponse); err != nil || !ok || got.Code != api.INTERNAL {
		t.Fatalf("GetDashboard = %#v %v, want 500 INTERNAL", resp, err)
	}
	if rows := f.periodRows(t, householdID); rows != "||" {
		t.Errorf("rows = %q, want none: no Period is made for a Today nobody could work out", rows)
	}
}

func userOf(t *testing.T, f fixture, householdID uuid.UUID) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT id FROM users WHERE household_id = ?1`, householdID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestWithoutAUserTheAnswerIs401(t *testing.T) {
	f := newFixture(t)
	resp, err := f.handlers.GetDashboard(context.Background(), api.GetDashboardRequestObject{})
	if got, ok := resp.(api.GetDashboard401JSONResponse); err != nil || !ok || got.Code != api.UNAUTHORIZED {
		t.Errorf("GetDashboard = %#v %v, want 401 UNAUTHORIZED", resp, err)
	}
}

func TestNewWithoutAClockUsesTheRealOne(t *testing.T) {
	tdb := testutil.NewTestDB(t)
	householdID := tdb.CreateHousehold(t, "Home")
	userID := tdb.CreateUser(t, householdID, "a@example.com", "A")
	user, err := tdb.Queries.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatal(err)
	}
	h := dashboard.New(dashboard.Deps{Querier: tdb.Queries, Beginner: tdb.Pool})

	resp, err := h.GetDashboard(auth.WithUser(context.Background(), user), api.GetDashboardRequestObject{})

	if got, ok := resp.(api.GetDashboard200JSONResponse); err != nil || !ok || got.Currency != "IDR" {
		t.Errorf("GetDashboard = %#v %v, want 200 IDR", resp, err)
	}
}

// Ruling A of #172, end to end: a Period has one Budget, so a
// cut partway through the Period redraws the whole target line and no kink is
// left. 6.000.000 over 30 days with 3.800.000 settled reads Afloat on day 20,
// exactly on the line; cut to 4.500.000 the same day, the same spend reads
// -6.3 days and Taking on water, the allowance 63.636 beside a baseline of
// 150.000, and the chart's target is one straight line (T(19) = 2.850.000).
func TestACutPartwayThroughThePeriodRedrawsTheWholeLine(t *testing.T) {
	f := newFixture(t)
	hh, ctx := f.member(t, "Home", "a@example.com")
	wallet := f.tdb.CreatePocket(t, hh, "Wallet")
	f.monthlyBudget(t, hh, "6000000")
	f.expense(t, hh, wallet, uuid.UUID{}, "2026-11-10", "3800000")
	f.clock.set(t, "2026-11-20T10:00:00+07:00")

	before := f.get(ctx, t)
	if tr := before.Trajectory; tr == nil || tr.State == nil || *tr.State != api.Afloat || *tr.BufferDays != "0.0000" || *tr.BaselineDailyBudget != "200000.0000" {
		t.Fatalf("before the cut: %+v, want Afloat at 0.0 days on a baseline of 200000", before.Trajectory)
	}

	f.monthlyBudget(t, hh, "4500000")
	after := f.get(ctx, t)

	tr := after.Trajectory
	if tr == nil || tr.State == nil || tr.TrajectoryVariance == nil || tr.BufferDays == nil || tr.BaselineDailyBudget == nil {
		t.Fatalf("after the cut: %+v, want a pace", tr)
	}
	if *tr.State != api.TakingOnWater || *tr.TrajectoryVariance != "-950000.0000" || *tr.BufferDays != "-6.3333" {
		t.Errorf("after the cut: state %s, variance %s, buffer days %s; want taking on water, -950000.0000, -6.3333", *tr.State, *tr.TrajectoryVariance, *tr.BufferDays)
	}
	if tr.TodaysAllowance != "63636.3636" || *tr.BaselineDailyBudget != "150000.0000" || tr.RemainingDailyPool != "700000.0000" {
		t.Errorf("after the cut: allowance %s, baseline %s, remaining pool %s; want 63636.3636, 150000.0000, 700000.0000", tr.TodaysAllowance, *tr.BaselineDailyBudget, tr.RemainingDailyPool)
	}

	// One straight line from the first day: no kink at the day of the cut, and the
	// slope is the one baseline everywhere.
	if after.Chart == nil || len(after.Chart.Points) != 30 {
		t.Fatalf("chart = %+v, want 30 points", after.Chart)
	}
	for _, day := range []int{1, 10, 19, 20, 30} {
		want := fmt.Sprintf("%d.0000", 150000*day)
		if got := after.Chart.Points[day-1].Target; got != want {
			t.Errorf("target on day %d = %s, want %s", day, got, want)
		}
	}
	// V is the target on the point before Today's, less what has settled.
	if got := after.Chart.Points[18].Target; got != "2850000.0000" {
		t.Errorf("target on day 19 = %s, want 2850000.0000", got)
	}
}

// A raise is the same in reverse: 6.000.000 with 2.600.000 settled on day 11 is
// -3.0 days, Drifting; raised to 7.500.000 the whole line is steeper and the
// same spend reads -0.4 days, Afloat.
func TestARaisePartwayThroughThePeriodRedrawsTheWholeLine(t *testing.T) {
	f := newFixture(t)
	hh, ctx := f.member(t, "Home", "a@example.com")
	wallet := f.tdb.CreatePocket(t, hh, "Wallet")
	f.monthlyBudget(t, hh, "6000000")
	f.expense(t, hh, wallet, uuid.UUID{}, "2026-11-05", "2600000")
	f.clock.set(t, "2026-11-11T10:00:00+07:00")

	if tr := f.get(ctx, t).Trajectory; tr == nil || *tr.State != api.Drifting || *tr.BufferDays != "-3.0000" {
		t.Fatalf("before the raise: %+v, want Drifting at -3.0 days", tr)
	}
	f.monthlyBudget(t, hh, "7500000")
	tr := f.get(ctx, t).Trajectory
	if tr == nil || *tr.State != api.Afloat || *tr.BufferDays != "-0.4000" || *tr.TrajectoryVariance != "-100000.0000" {
		t.Errorf("after the raise: %+v, want Afloat at -0.4 days (-100000)", tr)
	}
}
