// Package budget owns the Household's Budget for a Budget Period, the one it is
// in or a past one it names (PRD S9, S12, S13, issue #172): reading it, changing
// its Monthly Budget and its Categories' allocations, and bringing a Period into
// being on its first read. Handlers live with their domain (docs/adr/go/0001).
//
// The dependency runs one way: this package imports auth, for the User in the
// request context, and period, for the arithmetic; neither imports this one.
package budget

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Beginner is the slice of the pool this package needs to run a transaction,
// as auth's is: it keeps the handlers testable without a pool and makes the
// places that need atomicity or one snapshot obvious. Begin is for a write
// (BEGIN IMMEDIATE); BeginRead is for the one read that must see a single
// snapshot (see GetBudget), which takes no write lock.
type Beginner interface {
	Begin(ctx context.Context) (txguard.Tx, error)
	BeginRead(ctx context.Context) (txguard.Tx, error)
}

// Handlers implements the Budget half of api.StrictServerInterface.
type Handlers struct {
	q   db.Querier
	tx  Beginner
	now func() time.Time
}

type Deps struct {
	Querier  db.Querier
	Beginner Beginner
	// Now is the clock. Production passes time.Now; a test pins an instant, so
	// the Period Day arithmetic is asserted on exact dates. Nil means time.Now.
	Now func() time.Time
}

func New(d Deps) *Handlers {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Handlers{q: d.Querier, tx: d.Beginner, now: now}
}

// GetBudget answers the Budget of one Period: the one the caller is in now, or a
// past one named by `period` (#172, ruling 11). The first request for the
// current Period to find it missing brings it into being (PRD S13), in one
// transaction with what it carries forward; every later one only reads. **A
// request naming any other Period never writes** (ruling 9): a past Period that
// holds no Budget, a gap, is answered as a current Period with none is, and a
// label that cannot be named is refused first. The answer is always read from
// one snapshot (readSnapshot). The Household is the authenticated User's, taken
// from the context and never from the request, and every statement filters on it
// in SQL.
func (h *Handlers) GetBudget(ctx context.Context, request api.GetBudgetRequestObject) (api.GetBudgetResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a read with a zero
		// household_id.
		return api.GetBudget401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	// The request's one clock (ADR 0006 R2): Today, and the instant a first read
	// stamps what it materialises with.
	now := h.now()
	at, household, err := LocateHousehold(ctx, h.q, now, user)
	if err != nil {
		slog.Error("get budget: resolve the period", sqlite.ErrAttr(err))
		return getInternalError(), nil
	}
	// Refused before anything is written, the current Period's bringing into
	// being included.
	where, err := Named(ctx, h.q, user.HouseholdID, at, int(household.PeriodStartDay), request.Params.Period)
	switch {
	case errors.Is(err, ErrInvalidPeriod):
		return getInvalidPeriod(), nil
	case err != nil:
		slog.Error("get budget: name the period", sqlite.ErrAttr(err))
		return getInternalError(), nil
	}

	if where.Period.YearMonth == at.Period.YearMonth {
		if err := EnsurePeriod(ctx, h.q, h.tx, user.HouseholdID, where.Period, now); err != nil {
			slog.Error("get budget: ensure the period", sqlite.ErrAttr(err))
			return getInternalError(), nil
		}
	}
	out, err := h.readSnapshot(ctx, user.HouseholdID, where)
	if err != nil {
		slog.Error("get budget", sqlite.ErrAttr(err))
		return getInternalError(), nil
	}
	return api.GetBudget200JSONResponse(out), nil
}

// readSnapshot answers the Budget from one snapshot. The answer is built from
// several statements (the Monthly Budget, then the allocations), and a
// concurrent edit that commits between two of them would otherwise be half in
// the answer: the old Monthly Budget with the
// new allocations, a Budget that never existed. The one connection is held for
// the whole read transaction, so no writer runs between its statements; and a
// read-only transaction begins deferred, so it takes no write lock.
func (h *Handlers) readSnapshot(ctx context.Context, householdID uuid.UUID, at Position) (api.Budget, error) {
	tx, err := h.tx.BeginRead(ctx)
	if err != nil {
		return api.Budget{}, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// Nothing was written, so ending it is the same either way.
	defer func() { _ = tx.Rollback() }()
	return read(ctx, db.New(tx), householdID, at)
}

// UpdateBudget changes one Period's Monthly Budget and allocations: the current
// one, or a past one named by `period` (#172, ruling 11). Merge semantics
// (BOOTSTRAP.md §4): a field left out is not touched and `{}` is a no-op that
// still answers the Budget, and still materialises the Period it names if nobody
// had read it. A past edit is an ordinary write, made now: it overwrites that
// Period's own rows and **nothing cascades**, so every other Period keeps what it
// held and the ones after carry it forward as it stands when first read. A gap
// (a Period between the first with a Monthly Budget and the current one that
// holds none) is brought into being by the write, in the same transaction, by
// the carry-forward's own rule (Materialise); one before the first Period, or in
// the future, is refused before anything is written (ErrInvalidPeriod).
//
// A change overwrites the Period's one row (no account of the edits is kept), so
// it redraws every figure of its Period, the days before it included. One upsert
// per field, so a later change overwrites the earlier and two writers of
// different fields both land.
// What can be refused is refused before anything is written (checkAllocations).
// Materialising, the Monthly Budget and every allocation are one transaction, so
// a failure at any of them changes nothing. The answer is read afterwards, from
// a snapshot of its own, the one GET reads from (readSnapshot): the maintainer's
// ruling on #130, so that no answer can be half of a concurrent edit. A failure
// of that read answers 500 with the change committed; the save stands, and
// repeating the request is safe (a PATCH of absolute values).
func (h *Handlers) UpdateBudget(ctx context.Context, request api.UpdateBudgetRequestObject) (api.UpdateBudgetResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.UpdateBudget401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		// Unreachable: the contract's body is required, and the validator
		// refuses an absent one first.
		return api.UpdateBudget400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	var monthly *decimal.Decimal
	if body.MonthlyBudget != nil {
		d, err := decimal.NewFromString(*body.MonthlyBudget)
		if err != nil {
			// Unreachable: the contract's pattern admits only what parses.
			return api.UpdateBudget400JSONResponse{
				BadRequestJSONResponse: api.BadRequestJSONResponse{
					Code: api.VALIDATION,
					Args: &map[string]interface{}{"field": "monthly_budget", "rule": "pattern"},
				},
			}, nil
		}
		monthly = &d
	}

	// The request's one clock (ADR 0006 R2): Today, and every instant written.
	now := h.now()
	at, household, err := LocateHousehold(ctx, h.q, now, user)
	if err != nil {
		slog.Error("update budget: resolve the period", sqlite.ErrAttr(err))
		return updateInternalError(), nil
	}
	where, err := Named(ctx, h.q, user.HouseholdID, at, int(household.PeriodStartDay), request.Params.Period)
	switch {
	case errors.Is(err, ErrInvalidPeriod):
		return updateValidation("period", "invalid"), nil
	case err != nil:
		slog.Error("update budget: name the period", sqlite.ErrAttr(err))
		return updateInternalError(), nil
	}

	changes, refusal, err := h.checkAllocations(ctx, user, body.Allocations)
	if err != nil {
		slog.Error("update budget: check the allocations", sqlite.ErrAttr(err))
		return updateInternalError(), nil
	}
	if refusal != nil {
		return refusal, nil
	}

	err = h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		// Named, above, ran outside this transaction, so a period_start_day
		// change that committed since can have moved Today's Period and every
		// window. This transaction is the one writer, so work Today and the label
		// out again from what is now committed: a label that is no longer
		// nameable is refused with nothing written, one whose window moved is
		// written at its new window, and no change can land after the check.
		at, household, err := LocateHousehold(ctx, q, now, user)
		if err != nil {
			return err
		}
		where, err = Named(ctx, q, user.HouseholdID, at, int(household.PeriodStartDay), request.Params.Period)
		if err != nil {
			return err
		}
		if err := Materialise(ctx, q, user.HouseholdID, where.Period, now); err != nil {
			return err
		}
		if monthly != nil {
			if err := q.UpsertMonthlyBudget(ctx, db.UpsertMonthlyBudgetParams{
				HouseholdID:   user.HouseholdID,
				YearMonth:     where.Period.YearMonth,
				MonthlyBudget: sqlite.NewMoney(*monthly),
				Now:           sqlite.Instant{Time: now, Valid: true},
			}); err != nil {
				return fmt.Errorf("upsert monthly budget: %w", err)
			}
		}
		for _, c := range changes {
			if err := ChangeAllocation(ctx, q, user.HouseholdID, where, c.categoryID, c.amount, now); err != nil {
				return err
			}
		}
		return nil
	})
	switch {
	case errors.Is(err, ErrInvalidPeriod):
		// Nameable when it was checked, and not by the time it was written.
		return updateValidation("period", "invalid"), nil
	case errors.Is(err, ErrCategoryNotLive):
		// A Category that was live when it was checked is not now (deleted in
		// between), and the transaction has rolled back. The same answer as
		// one that was never live.
		return updateValidation("category_id", "invalid"), nil
	case err != nil:
		// Never the request's body or an amount in the log.
		slog.Error("update budget", sqlite.ErrAttr(err))
		return updateInternalError(), nil
	}
	out, err := h.readSnapshot(ctx, user.HouseholdID, where)
	if err != nil {
		// The change is committed. Not a rollback, and not a 200 either: the
		// caller is told the answer failed and may repeat the request.
		slog.Error("update budget: read the answer", sqlite.ErrAttr(err))
		return updateInternalError(), nil
	}
	return api.UpdateBudget200JSONResponse(out), nil
}

// allocationChange is one checked item of a request: a Category and what it is
// now planned at, none being an invalid NullDecimal.
type allocationChange struct {
	categoryID uuid.UUID
	amount     sqlite.Money
}

// checkAllocations is the handler's half of the request's rules, run after the
// contract's and before anything is written, so a refused request changes
// nothing, not even by materialising a Period. A category_id listed twice is
// `unique`; then, item by item in the order sent, a Category that is not a live
// one of this Household is `invalid` (unknown, another Household's and deleted
// are one answer). `null` is none for a Category of either Kind (PRD S8, #312
// ruling 4), so the bucket is not read here at all: nothing a switch of Kind can
// change between this check and the write is a thing the check decides. The
// liveness read is outside the transaction, and ChangeAllocation asks again
// inside it. The checked changes come back
// sorted by Category id, the order the transaction writes them in: two requests
// that touch the same Categories in opposite orders would otherwise each hold
// a row the other is waiting on. Exactly one of changes, refusal and err is
// meaningful.
func (h *Handlers) checkAllocations(ctx context.Context, user db.User, items *[]api.AllocationChange) ([]allocationChange, api.UpdateBudgetResponseObject, error) {
	if items == nil || len(*items) == 0 {
		return nil, nil, nil
	}

	seen := make(map[[16]byte]bool, len(*items))
	for _, item := range *items {
		if seen[item.CategoryId] {
			return nil, updateValidation("category_id", "unique"), nil
		}
		seen[item.CategoryId] = true
	}

	categories, err := h.q.ListCategories(ctx, user.HouseholdID)
	if err != nil {
		return nil, nil, fmt.Errorf("list categories: %w", err)
	}
	liveCategory := make(map[[16]byte]bool, len(categories))
	for _, c := range categories {
		liveCategory[c.ID] = true
	}

	changes := make([]allocationChange, 0, len(*items))
	for _, item := range *items {
		if !liveCategory[item.CategoryId] {
			return nil, updateValidation("category_id", "invalid"), nil
		}
		change := allocationChange{categoryID: item.CategoryId}
		// The contract requires the key, so Get fails only for a null.
		amount, getErr := item.Allocation.Get()
		if getErr == nil {
			d, err := decimal.NewFromString(amount)
			if err != nil {
				// Unreachable: the contract's pattern admits only what parses.
				return nil, updateValidation("allocation", "pattern"), nil
			}
			change.amount = sqlite.Money{Decimal: d, Valid: true}
		}
		changes = append(changes, change)
	}
	slices.SortFunc(changes, func(a, b allocationChange) int {
		return bytes.Compare(a.categoryID[:], b.categoryID[:])
	})
	return changes, nil, nil
}

// Position is the Household's current position: the Period Day it is on and the
// Budget Period that day belongs to. The Category package, which writes an
// allocation in its own transaction, asks for it through Locate.
type Position struct {
	Today  period.Date
	Period period.Period
}

// Locate works out Today from the User's own time zone and the Household's
// day_starts_at, and the Period it falls in from the Household's current
// period_start_day. The only place a request's date is derived (BOOTSTRAP.md
// §4): the client never sends one and never computes one. now is the request's
// one instant, read once by the handler and passed here and to every statement
// that sets one (ADR 0006 R2).
func Locate(ctx context.Context, q db.Querier, now time.Time, user db.User) (Position, error) {
	at, _, err := LocateHousehold(ctx, q, now, user)
	return at, err
}

// LocateHousehold is Locate and also hands back the Household row it read, so a
// caller that needs a setting of it (the reporting_currency, the
// allowance_mode) takes it from the same read as the Position rather than
// asking twice and finding two Households.
func LocateHousehold(ctx context.Context, q db.Querier, now time.Time, user db.User) (Position, db.Household, error) {
	household, err := q.GetHouseholdByID(ctx, user.HouseholdID)
	if err != nil {
		return Position{}, db.Household{}, fmt.Errorf("look up household: %w", err)
	}
	loc, err := time.LoadLocation(user.TimeZone)
	if err != nil {
		return Position{}, db.Household{}, fmt.Errorf("load time zone: %w", err)
	}
	dayStartsAt, err := period.ParseTimeOfDay(household.DayStartsAt)
	if err != nil {
		return Position{}, db.Household{}, fmt.Errorf("read day_starts_at: %w", err)
	}

	today := period.Today(now, loc, dayStartsAt)
	p, err := period.Of(today, int(household.PeriodStartDay))
	if err != nil {
		return Position{}, db.Household{}, err
	}
	return Position{Today: today, Period: p}, household, nil
}

// inTx is inTxOn the handlers' own Beginner.
func (h *Handlers) inTx(ctx context.Context, fn func(ctx context.Context, q *db.Queries) error) error {
	return inTxOn(ctx, h.tx, fn)
}

// inTxOn runs fn in a transaction, committed only if fn returns nil.
func inTxOn(ctx context.Context, b Beginner, fn func(ctx context.Context, q *db.Queries) error) error {
	tx, err := b.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Every other return rolls back.
	defer func() { _ = tx.Rollback() }()
	if err := fn(ctx, db.New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// EnsurePeriod brings the Household's Budget Period into being if no read has
// yet (PRD S13): a look-up, and only when the marker is missing, Materialise in
// a transaction of its own that commits before it returns. A caller that finds
// the Period already there writes nothing and opens no transaction. It is what
// GET /budget does first and what any other read of a Period's figures does
// (the dashboard's), so a Household that carried a Budget forward is never told
// by one screen that it has none. The caller reads what it answers afterwards,
// from a snapshot of its own.
func EnsurePeriod(ctx context.Context, q db.Querier, b Beginner, householdID uuid.UUID, p period.Period, now time.Time) error {
	exists, err := q.BudgetExists(ctx, db.BudgetExistsParams{HouseholdID: householdID, YearMonth: p.YearMonth})
	if err != nil {
		return fmt.Errorf("look up the period: %w", err)
	}
	if exists {
		return nil
	}
	// Only the marker and its copy, committed together.
	err = inTxOn(ctx, b, func(ctx context.Context, q *db.Queries) error {
		return Materialise(ctx, q, householdID, p, now)
	})
	if err != nil {
		return fmt.Errorf("materialise the period: %w", err)
	}
	return nil
}

// Materialise brings a Budget Period into being (PRD S12, S13) and gives a gap
// its Budget, idempotently and safely under concurrency. A Period needs the copy
// when it holds **no Monthly Budget row**, which is the definition of a gap
// everywhere else (BudgetedPeriods, the dashboard's `has_budget`, FirstPeriod):
// a Period that is brand new, and one that has only its marker (a first read
// that carried nothing, or one a period_start_day re-cut made a gap) alike. A
// Period that holds a Monthly Budget is left exactly as it is.
//
// The marker insert is ON CONFLICT DO NOTHING; whether this request inserted it
// or found it, it then looks for the Monthly Budget row. A request that loses a
// race waits on the winner's uncommitted marker, then finds the winner's
// committed rows and copies nothing; when the winner's source held no Monthly
// Budget (only allocations), the loser repeats a copy that cannot overwrite
// anything: the Monthly Budget copy is ON CONFLICT DO NOTHING and the
// allocations copy skips every Category the Period already has a row for, a
// "none" included. It must run in the same transaction as everything that
// depends on the marker, so no request ever sees a marker without its copy.
//
// What is carried forward, and from where, is CopySource's: the one place that
// chooses a source, for the Monthly Budget and the allocations alike. A Period
// that has allocations of its own and no Monthly Budget keeps them and gains the
// source's Monthly Budget and the allocations it lacks.
//
// The current Period's first read does not come here for a Period that has its
// marker (EnsurePeriod looks at the marker alone, so a read never opens a write
// transaction for a Household that carried nothing); a write to that Period does.
func Materialise(ctx context.Context, q *db.Queries, householdID uuid.UUID, p period.Period, now time.Time) error {
	at := sqlite.Instant{Time: now, Valid: true}
	_, err := q.InsertBudget(ctx, db.InsertBudgetParams{HouseholdID: householdID, YearMonth: p.YearMonth, Now: at})
	switch {
	case err == nil:
	case errors.Is(err, sql.ErrNoRows):
		// The marker was already there: only a gap still needs the copy.
		has, err := q.HasMonthlyBudget(ctx, db.HasMonthlyBudgetParams{HouseholdID: householdID, YearMonth: p.YearMonth})
		if err != nil {
			return fmt.Errorf("look up the monthly budget: %w", err)
		}
		if has {
			return nil
		}
	default:
		return fmt.Errorf("insert budget: %w", err)
	}
	source, err := q.CopySource(ctx, db.CopySourceParams{HouseholdID: householdID, YearMonth: p.YearMonth})
	if errors.Is(err, sql.ErrNoRows) {
		// Nothing earlier or later to carry (the Household's first Period),
		// which is what its first read answers.
		return nil
	}
	if err != nil {
		return fmt.Errorf("choose the copy source: %w", err)
	}
	if _, err := q.CopyMonthlyBudgetForward(ctx, db.CopyMonthlyBudgetForwardParams{
		HouseholdID: householdID,
		YearMonth:   p.YearMonth,
		Source:      source,
		Now:         at,
	}); err != nil {
		return fmt.Errorf("copy monthly budget forward: %w", err)
	}
	if _, err := q.CopyAllocationsForward(ctx, db.CopyAllocationsForwardParams{
		HouseholdID: householdID,
		YearMonth:   p.YearMonth,
		Source:      source,
		Now:         at,
	}); err != nil {
		return fmt.Errorf("copy allocations forward: %w", err)
	}
	return nil
}

// CarryCategoryForward gives one Category the allocation a Period's carry-forward
// would have given it had it never been deleted (#130 C8, the maintainer's
// ruling on a restore): the allocation of the nearest earlier Period that holds
// one for it, as it stands, when that is an amount. Nothing when the Category already has any row in the Period (deleted
// and restored within it, or the copy took it), when no other Period holds one
// for it (a Daily Category that never had an allocation) or when its allocation
// there is "none".
//
// It is Materialise's own rule, not a second one: the same two statements,
// CopySource and CopyAllocationsForward, with the Category named. The caller
// has materialised the Period in the same transaction (the allocations' foreign
// key needs the marker) and is inside the write transaction that restores the
// Category.
func CarryCategoryForward(ctx context.Context, q *db.Queries, householdID uuid.UUID, p period.Period, categoryID uuid.UUID, now time.Time) error {
	source, err := q.CopySource(ctx, db.CopySourceParams{HouseholdID: householdID, YearMonth: p.YearMonth, CategoryID: uuid.NullUUID{UUID: categoryID, Valid: true}})
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("choose the copy source: %w", err)
	}
	if _, err := q.CopyAllocationsForward(ctx, db.CopyAllocationsForwardParams{
		HouseholdID: householdID,
		YearMonth:   p.YearMonth,
		Source:      source,
		CategoryID:  uuid.NullUUID{UUID: categoryID, Valid: true},
		Now:         sqlite.NewInstant(now),
	}); err != nil {
		return fmt.Errorf("carry the category forward: %w", err)
	}
	return nil
}

// CarryCategoryIntoLaterPeriods carries one Category into every Period after p
// that already exists, oldest first, by CarryCategoryForward (#133). Each User's
// Today comes from their own time zone, so a Household member still in p can write
// the Category's allocation there after another has materialised a later Period,
// whose own copy has run and will not run again. Each later Period sources from
// the nearest earlier one holding a row for the Category, so the order of the
// loop does not change what lands; oldest first only reads naturally. It fills only an
// absent row and never overwrites, so each later Period ends as it would have had
// the write landed before the Period was first read, and an edit is not cascaded.
//
// periodStartDay is the Household's current one: a label's window is
// period.Window's, the one derivation. The caller is inside the write transaction
// that wrote the Category into p.
func CarryCategoryIntoLaterPeriods(ctx context.Context, q *db.Queries, householdID uuid.UUID, periodStartDay int, p period.Period, categoryID uuid.UUID, now time.Time) error {
	labels, err := q.PeriodsAfter(ctx, db.PeriodsAfterParams{HouseholdID: householdID, YearMonth: p.YearMonth})
	if err != nil {
		return fmt.Errorf("list the later periods: %w", err)
	}
	for _, label := range labels {
		later, err := period.Window(label, periodStartDay)
		if err != nil {
			return err
		}
		if err := CarryCategoryForward(ctx, q, householdID, later, categoryID, now); err != nil {
			return err
		}
	}
	return nil
}

// SetAllocation records a Category's allocation in the Period the writer is in,
// which the caller has materialised in the same transaction: ChangeAllocation
// for an amount.
func SetAllocation(ctx context.Context, q *db.Queries, householdID uuid.UUID, at Position, categoryID uuid.UUID, amount decimal.Decimal, now time.Time) error {
	return ChangeAllocation(ctx, q, householdID, at, categoryID, sqlite.Money{Decimal: amount, Valid: true}, now)
}

// ChangeAllocation records what a Category is planned at in the Period the
// writer is in, which the caller has materialised in the same transaction; an
// invalid amount is "none". One upsert on the Period and Category: a later
// change overwrites the earlier, and two writers of different Categories both
// land. The statement checks the Category
// is the Household's own and live, and share-locks it; zero rows is a Category
// that is not.
func ChangeAllocation(ctx context.Context, q *db.Queries, householdID uuid.UUID, at Position, categoryID uuid.UUID, amount sqlite.Money, now time.Time) error {
	n, err := q.UpsertAllocation(ctx, db.UpsertAllocationParams{
		HouseholdID: householdID,
		YearMonth:   at.Period.YearMonth,
		CategoryID:  categoryID,
		Allocation:  amount,
		Now:         sqlite.Instant{Time: now, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("upsert allocation: %w", err)
	}
	if n == 0 {
		return ErrCategoryNotLive
	}
	return nil
}

// ErrCategoryNotLive is SetAllocation's answer for a Category that is unknown,
// another Household's or deleted: the three are one.
var ErrCategoryNotLive = errors.New("the Category is not a live Category of the Household")

// read answers the Budget in force: the Monthly Budget and each
// allocation as they stand (ReadCurrent). The figures are computed
// here, and the client derives none (PRD N5a). Every allocation figure is summed
// from the one list that is sent, so the list and the sums cannot disagree.
func read(ctx context.Context, q db.Querier, householdID uuid.UUID, at Position) (api.Budget, error) {
	current, err := ReadCurrent(ctx, q, householdID, at.Period.YearMonth)
	if err != nil {
		return api.Budget{}, err
	}
	allocations := make([]api.Allocation, 0, len(current.Allocations))
	for _, row := range current.Allocations {
		allocations = append(allocations, api.Allocation{
			CategoryId: openapi_types.UUID(row.CategoryID),
			Allocation: money(row.Allocation.Decimal),
		})
	}
	commitments, daily, err := current.Sums()
	if err != nil {
		return api.Budget{}, err
	}

	f := ComputeFigures(current.MonthlyBudget, current.HasMonthlyBudget, commitments, daily)

	out := api.Budget{
		Period: api.BudgetPeriod{
			YearMonth: at.Period.YearMonth,
			StartsOn:  openapi_types.Date{Time: at.Period.StartsOn.Time()},
			EndsOn:    openapi_types.Date{Time: at.Period.EndsOn.Time()},
		},
		Allocations:       allocations,
		CommitmentsBudget: money(f.CommitmentsBudget),
	}
	if f.HasMonthlyBudget {
		out.MonthlyBudget = ptr(money(f.MonthlyBudget))
		out.DailyPool = ptr(money(f.DailyPool))
		out.Unallocated = ptr(money(f.Unallocated))
	}
	return out, nil
}

// money is the wire spelling of an amount: exactly four decimals, never trimmed
// and never an exponent (BOOTSTRAP.md §4). StringFixed, not String, which strips
// trailing zeros.
func money(d decimal.Decimal) api.Money {
	return d.StringFixed(4)
}

func ptr[T any](v T) *T { return &v }

// getInternalError and updateInternalError are this package's own 500s: auth's
// panics for a response type it does not list, and these are not on it.
func getInternalError() api.GetBudgetResponseObject {
	return api.GetBudget500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

func getInvalidPeriod() api.GetBudgetResponseObject {
	return api.GetBudget400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": "period", "rule": "invalid"},
		},
	}
}

func updateValidation(field, rule string) api.UpdateBudgetResponseObject {
	return api.UpdateBudget400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": field, "rule": rule},
		},
	}
}

func updateInternalError() api.UpdateBudgetResponseObject {
	return api.UpdateBudget500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
