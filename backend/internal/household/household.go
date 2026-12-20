// Package household owns the Household's settings (PRD S3), PATCH /household,
// and the read of who is in it (PRD S2), GET /users. Handlers live with their domain (docs/adr/go/0001).
//
// The dependency runs one way: this package imports auth, for the User in the
// request context and for the Household's wire projection, and auth never
// imports this one.
package household

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/httperr"
	"github.com/kerti/afloat/backend/internal/namesort"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Handlers implements the Household half of api.StrictServerInterface.
type Handlers struct {
	q   db.Querier
	tx  auth.Beginner
	now func() time.Time
}

// Deps. Beginner is for the one write that is guarded, a change of
// reporting_currency, which runs in a transaction under the Household's row
// lock (CURRENCY_LOCKED). Now is the clock updated_at comes from (ADR 0006 R2);
// nil means time.Now, and a test pins an instant.
type Deps struct {
	Querier  db.Querier
	Beginner auth.Beginner
	Now      func() time.Time
}

func New(d Deps) *Handlers {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Handlers{q: d.Querier, tx: d.Beginner, now: now}
}

// ListUsers answers the caller's Household's live Users, by display name (PRD S2, #188).
// The Household is the authenticated User's, taken from the context and never
// from the request, and the SELECT filters on it in SQL. A User is an id and a
// name: the query does not read the address, so none can reach the wire.
func (h *Handlers) ListUsers(ctx context.Context, _ api.ListUsersRequestObject) (api.ListUsersResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a SELECT with a zero
		// household_id.
		return api.ListUsers401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	rows, err := h.q.ListUsersByHousehold(ctx, user.HouseholdID)
	if err != nil {
		slog.Error("list users", sqlite.ErrAttr(err))
		return api.ListUsers500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	namesort.Sort(rows, func(u db.ListUsersByHouseholdRow) string { return u.UserDisplayName }, func(u db.ListUsersByHouseholdRow) uuid.UUID { return u.ID })
	items := make([]api.User, 0, len(rows))
	for _, row := range rows {
		items = append(items, api.User{
			Id:              openapi_types.UUID(row.ID),
			UserDisplayName: row.UserDisplayName,
		})
	}
	return api.ListUsers200JSONResponse{Items: items}, nil
}

// UpdateHousehold changes the caller's own Household. Merge semantics, one
// statement, last write wins per field (BOOTSTRAP.md §4): a field left out is
// not touched, and two writers of different fields both land.
//
// The Household is the authenticated User's, taken from the context and never
// from the request, and the UPDATE filters on it in SQL.
//
// CURRENCY_LOCKED (#113 D2, #140 R12): a reporting_currency that differs from
// the stored one is refused, with nothing applied, once the Household holds any
// Expense, live or deleted. Sending the stored currency is a no-op. It is the
// same recipe as every guard (BOOTSTRAP.md §4): one write transaction (BEGIN
// IMMEDIATE, so no Expense create can commit between the check and the write),
// read the Household, ask HouseholdHasExpenses as a separate later statement,
// then write. A request that does not name a currency is the one statement it
// always was.
func (h *Handlers) UpdateHousehold(ctx context.Context, request api.UpdateHouseholdRequestObject) (api.UpdateHouseholdResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not an UPDATE with a zero
		// household_id.
		return api.UpdateHousehold401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		// Unreachable: the contract's body is required, and the validator
		// refuses an absent one first.
		return api.UpdateHousehold400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	params := db.UpdateHouseholdParams{
		HouseholdID:       user.HouseholdID,
		ReportingCurrency: body.ReportingCurrency,
		Now:               sqlite.Instant{Time: h.now(), Valid: true},
	}
	if body.PeriodStartDay != nil {
		day := int32(*body.PeriodStartDay)
		params.PeriodStartDay = &day
	}

	if body.AllowanceMode != nil {
		// The contract's enum has admitted only a known mode by now.
		mode := string(*body.AllowanceMode)
		params.AllowanceMode = &mode
	}

	// expected_monthly_income is the one property null clears, so it carries a
	// set flag beside its value (queries/household.sql): sent as null is
	// "set, to nothing", left out is "not set".
	if body.ExpectedMonthlyIncome.IsSpecified() {
		params.SetExpectedMonthlyIncome = true
		if text, err := body.ExpectedMonthlyIncome.Get(); err == nil {
			income, err := decimal.NewFromString(text)
			if err != nil {
				// Unreachable: the contract's pattern admits only what parses.
				return invalidField(failure{"expected_monthly_income", "pattern"}), nil
			}
			params.ExpectedMonthlyIncome = sqlite.Money{Decimal: income, Valid: true}
		}
	}

	// The rules the contract cannot state. Every one that fails is collected
	// and the least (field, rule) reported, as the spec validator does for the
	// ones it can state. They are reached only once every contract rule has
	// passed: the validator answers first (BOOTSTRAP.md §5.1.1).
	var failures []failure
	if body.HouseholdDisplayName != nil {
		name, rule := auth.CheckHouseholdDisplayName(*body.HouseholdDisplayName)
		if rule != "" {
			failures = append(failures, failure{"household_display_name", rule})
		}
		params.HouseholdDisplayName = &name
	}
	if body.ReportingCurrency != nil {
		if !CheckCurrency(*body.ReportingCurrency) {
			failures = append(failures, failure{"reporting_currency", iso4217})
		}
	}
	if len(failures) > 0 {
		first := failures[0]
		for _, f := range failures[1:] {
			if f.less(first) {
				first = f
			}
		}
		return invalidField(first), nil
	}

	var row db.Household
	var err error
	if body.ReportingCurrency == nil {
		row, err = h.q.UpdateHousehold(ctx, params)
	} else {
		row, err = h.updateGuardingTheCurrency(ctx, params, *body.ReportingCurrency)
	}
	if errors.Is(err, errCurrencyLocked) {
		return api.UpdateHousehold409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.CURRENCYLOCKED},
		}, nil
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			// A User whose Household is gone cannot be served coherently, as in
			// GetMe.
			slog.Error("update household: household missing for user", "household_id", user.HouseholdID)
		} else {
			// Never the error's text beyond what the driver says: nothing here
			// logs a request body, and a Household's name is user content.
			slog.Error("update household", sqlite.ErrAttr(err))
		}
		return internalError(), nil
	}
	return api.UpdateHousehold200JSONResponse(auth.HouseholdResponse(row)), nil
}

// errCurrencyLocked is the guard's refusal, carried out of the transaction so it
// rolls back with nothing written.
var errCurrencyLocked = errors.New("the Household holds an Expense: its currency is locked")

// updateGuardingTheCurrency is the UPDATE of a request that names a currency, in
// the transaction that keeps CURRENCY_LOCKED race-free: read the Household's
// currency, and, only when the request changes it, ask whether any
// Expense exists, before the write.
func (h *Handlers) updateGuardingTheCurrency(ctx context.Context, params db.UpdateHouseholdParams, currency string) (db.Household, error) {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return db.Household{}, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Every other return rolls back.
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	// Read inside the write transaction, so it is the currency the write
	// replaces and no concurrent change can slip between the two.
	current, err := q.GetHouseholdByID(ctx, params.HouseholdID)
	if err != nil {
		return db.Household{}, fmt.Errorf("read the household: %w", err)
	}
	if current.ReportingCurrency != currency {
		held, err := q.HouseholdHasExpenses(ctx, params.HouseholdID)
		if err != nil {
			return db.Household{}, fmt.Errorf("check the expenses: %w", err)
		}
		if held {
			return db.Household{}, errCurrencyLocked
		}
	}
	row, err := q.UpdateHousehold(ctx, params)
	if err != nil {
		return db.Household{}, err
	}
	if err := tx.Commit(); err != nil {
		return db.Household{}, fmt.Errorf("commit: %w", err)
	}
	return row, nil
}

// iso4217 is go-playground/validator's tag for a currency code, and the rule
// reported when one is not (BOOTSTRAP.md §4's vocabulary is the validator's).
const iso4217 = "iso4217"

// CheckCurrency is the rule for a Household's reporting_currency, called by the
// settings edit and by a Restore's check of a Backup's Household and Expenses
// (docs/adr/go/0007-backups.md, G3): an ISO 4217 code.
func CheckCurrency(code string) bool {
	return httperr.Validator().Var(code, iso4217) == nil
}

// failure is a field breaking a rule the contract cannot state.
type failure struct{ field, rule string }

func (f failure) less(o failure) bool {
	if f.field != o.field {
		return f.field < o.field
	}
	return f.rule < o.rule
}

func invalidField(f failure) api.UpdateHouseholdResponseObject {
	return api.UpdateHousehold400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": f.field, "rule": f.rule},
		},
	}
}

// internalError is this package's own 500: auth's panics for a response type it
// does not list, and this one is not on it.
func internalError() api.UpdateHouseholdResponseObject {
	return api.UpdateHousehold500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
