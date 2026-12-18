// Package dashboard answers what the Household's Budget and Expenses add up to
// for a Budget Period, the one it is in or a past one it names (PRD D1 to D10,
// issues #155 and #172): one read, computed on the server, from one snapshot.
// Handlers live with their domain (docs/adr/go/0001).
//
// The dependency runs one way: this package imports auth, budget, period and
// trajectory (which stays pure); none of them imports this one. Expenses are
// read only here and only through PeriodSpend, so every figure that reads them
// agrees about one Expense.
package dashboard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/trajectory"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Handlers implements the dashboard's half of api.StrictServerInterface.
type Handlers struct {
	q   db.Querier
	tx  budget.Beginner
	now func() time.Time
}

type Deps struct {
	Querier  db.Querier
	Beginner budget.Beginner
	// Now is the clock. Production passes time.Now; a test pins an instant, so
	// Today is asserted on exact dates. Nil means time.Now.
	Now func() time.Time
}

func New(d Deps) *Handlers {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Handlers{q: d.Querier, tx: d.Beginner, now: now}
}

// errInvalidPeriod is a `period` the answer's own `periods` does not list: in
// the future, or before the Household's first Period with a Monthly Budget.
var errInvalidPeriod = errors.New("dashboard: the Period cannot be named")

// GetDashboard answers the dashboard of one Budget Period: the one the caller
// is in now, or a past one named by `period` (#172, ruling 8). In this order:
// the User's Household and Position (budget.LocateHousehold, one read), a label
// in the future refused before anything is written, the current Period brought
// into being if no read has yet (budget.EnsurePeriod, committed in a transaction
// of its own, as GET /budget does, so a Household that carried a Budget forward
// is never told it has none), then everything the answer holds read from one
// snapshot. Naming any other Period skips the second step: the only read that
// writes is the current Period's first read, and a past Period, a gap
// included, is read and never brought into being (ruling 9). The Household is
// the authenticated User's, taken from the context and never from the request,
// and every statement filters on it in SQL.
//
// The label is checked against the list the answer carries, in the snapshot,
// so what can be named and what is offered are one rule.
func (h *Handlers) GetDashboard(ctx context.Context, request api.GetDashboardRequestObject) (api.GetDashboardResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a read with a zero
		// household_id.
		return api.GetDashboard401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	// The request's one clock (ADR 0006 R2): Today and, on a first read, the
	// instant the materialised Period is stamped with.
	now := h.now()
	at, household, err := budget.LocateHousehold(ctx, h.q, now, user)
	if err != nil {
		slog.Error("get dashboard: resolve the period", sqlite.ErrAttr(err))
		return internalError(), nil
	}
	named := at.Period.YearMonth
	if request.Params.Period != nil {
		named = *request.Params.Period
	}
	// Labels are zero-padded YYYY-MM, which sort as the months do.
	if named > at.Period.YearMonth {
		return invalidPeriod(), nil
	}
	if named == at.Period.YearMonth {
		if err := budget.EnsurePeriod(ctx, h.q, h.tx, user.HouseholdID, at.Period, now); err != nil {
			slog.Error("get dashboard: ensure the period", sqlite.ErrAttr(err))
			return internalError(), nil
		}
	}
	// Today Elapsed is of the same instant and the same zone and day start as
	// Today above, so the share and the day it is a share of cannot disagree.
	todayElapsed, err := todayElapsedOf(now, user.TimeZone, household.DayStartsAt)
	if err != nil {
		slog.Error("get dashboard: today elapsed", sqlite.ErrAttr(err))
		return internalError(), nil
	}
	// allowance_mode comes from the same read as the Position and not from the
	// snapshot: a setting the snapshot reads never enters the Period Day
	// arithmetic (BOOTSTRAP §4), and a mode changed between the two is an
	// answer as of a moment earlier, never a mix.
	out, err := h.readSnapshot(ctx, user.HouseholdID, query{
		at: at, named: named, startDay: int(household.PeriodStartDay), mode: trajectory.Mode(household.AllowanceMode),
		todayElapsed: todayElapsed,
	})
	switch {
	case errors.Is(err, errInvalidPeriod):
		return invalidPeriod(), nil
	case err != nil:
		// Never a figure, a name or an amount in the log.
		slog.Error("get dashboard", sqlite.ErrAttr(err))
		return internalError(), nil
	}
	return api.GetDashboard200JSONResponse(out), nil
}

// query is what one read is asked: the current Position, the label of the
// Period to read (the current one's, or an earlier one's), and the settings of
// the Household's own read that the Period arithmetic and the figures need.
type query struct {
	at       budget.Position
	named    string
	startDay int
	mode     trajectory.Mode
	// todayElapsed is the whole percent of Today gone by at the request's one
	// clock (period.TodayElapsed), read only for the current Period.
	todayElapsed int
}

// todayElapsedOf is Today Elapsed for the Household's zone and day start, the
// two settings budget.LocateHousehold read Today from.
func todayElapsedOf(now time.Time, timeZone, dayStartsAt string) (int, error) {
	loc, err := time.LoadLocation(timeZone)
	if err != nil {
		return 0, fmt.Errorf("load time zone: %w", err)
	}
	start, err := period.ParseTimeOfDay(dayStartsAt)
	if err != nil {
		return 0, fmt.Errorf("read day_starts_at: %w", err)
	}
	return period.TodayElapsed(now, loc, start), nil
}

// readSnapshot answers the dashboard from one snapshot: the one connection is
// held for the whole read transaction, so the figures built from several
// statements cannot disagree about one Expense or one Budget edit that
// committed between them, and a read-only transaction begins deferred, so it
// takes no write lock; nothing writes in it (the driver does not enforce
// that, ADR 0006). The
// same shape as GET /budget's, taken rather than shared: budget's is
// unexported, and ten lines are cheaper than an interface.
func (h *Handlers) readSnapshot(ctx context.Context, householdID uuid.UUID, req query) (api.Dashboard, error) {
	tx, err := h.tx.BeginRead(ctx)
	if err != nil {
		return api.Dashboard{}, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// Nothing was written, so ending it is the same either way.
	defer func() { _ = tx.Rollback() }()
	return read(ctx, db.New(tx), householdID, req)
}

// read is the answer, from one snapshot. The currency is read here, in the
// snapshot, and not taken from the Household row Locate read before the Period
// was ensured: that read is outside the snapshot, and the currency the figures
// are stated in must be the one they were read under. Today and the current
// Period are the Position's, so every statement below is keyed by the one
// window. A past Period is read with a Position of its own whose Today is the
// day after its last, so every day of it has settled and the same assembly
// answers it.
func read(ctx context.Context, q db.Querier, householdID uuid.UUID, req query) (api.Dashboard, error) {
	household, err := q.GetHouseholdByID(ctx, householdID)
	if err != nil {
		return api.Dashboard{}, fmt.Errorf("look up household: %w", err)
	}
	budgeted, err := q.BudgetedPeriods(ctx, householdID)
	if err != nil {
		return api.Dashboard{}, fmt.Errorf("list the periods with a budget: %w", err)
	}
	periods, err := listPeriods(req, budgeted)
	if err != nil {
		return api.Dashboard{}, err
	}
	var chosen *api.DashboardPeriod
	for i := range periods {
		if periods[i].YearMonth == req.named {
			chosen = &periods[i]
		}
	}
	if chosen == nil {
		return api.Dashboard{}, errInvalidPeriod
	}

	at := req.at
	if !chosen.IsCurrent {
		window, err := period.Window(chosen.YearMonth, req.startDay)
		if err != nil {
			return api.Dashboard{}, err
		}
		at = budget.Position{Today: window.EndsOn.AddDays(1), Period: window}
	}

	out := api.Dashboard{Currency: household.ReportingCurrency, Period: *chosen, Periods: periods}
	assembly, ok, err := Assemble(ctx, q, householdID, at, req.mode)
	if err != nil {
		return api.Dashboard{}, err
	}
	if ok {
		if assembly.Past {
			out.Outcome = assembly.outcomeOnTheWire()
		} else {
			assembly.TodayElapsed = req.todayElapsed
			out.Trajectory = assembly.trajectoryOnTheWire()
		}
		out.Categories = assembly.Breakdown.categoriesOnTheWire()
		out.Pockets = assembly.Breakdown.pocketsOnTheWire()
		out.DailyTotal = assembly.Breakdown.dailyTotalOnTheWire(assembly.DailyPool)
		out.PeriodTotal = assembly.Breakdown.periodTotalOnTheWire(assembly.MonthlyBudget)
		out.Commitments = assembly.Commitments.onTheWire()
		out.Chart = assembly.chartOnTheWire(at)
	}
	return out, nil
}

// listPeriods is `periods`: every Period that can be named, oldest first, from
// the first one that holds a Monthly Budget to the current one (the current one
// alone while the Household has none, or when a re-cut of period_start_day put
// its first Budget after Today's label). A Period is a gap when no
// monthly_budgets row carries its label. The windows are the Household's current
// period_start_day's, the same one that cut the current Period, so every date is
// sent and none is the client's to work out.
func listPeriods(req query, budgeted []string) ([]api.DashboardPeriod, error) {
	current := req.at.Period
	has := make(map[string]bool, len(budgeted))
	for _, label := range budgeted {
		has[label] = true
	}
	first := budget.FirstPeriod(budgeted, current.YearMonth)
	month, err := time.Parse("2006-01", first)
	if err != nil {
		return nil, fmt.Errorf("a stored Period is labelled %q: %w", first, err)
	}
	var out []api.DashboardPeriod
	for ; ; month = month.AddDate(0, 1, 0) {
		label := month.Format("2006-01")
		window := current
		if label != current.YearMonth {
			if window, err = period.Window(label, req.startDay); err != nil {
				return nil, err
			}
		}
		out = append(out, api.DashboardPeriod{
			YearMonth: label,
			StartsOn:  openapi_types.Date{Time: window.StartsOn.Time()},
			EndsOn:    openapi_types.Date{Time: window.EndsOn.Time()},
			IsCurrent: label == current.YearMonth,
			HasBudget: has[label],
		})
		if label >= current.YearMonth {
			return out, nil
		}
	}
}

func invalidPeriod() api.GetDashboardResponseObject {
	return api.GetDashboard400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": "period", "rule": "invalid"},
		},
	}
}

// internalError is this package's own 500: auth's panics for a response type it
// does not list, and this one is not on it.
func internalError() api.GetDashboardResponseObject {
	return api.GetDashboard500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
