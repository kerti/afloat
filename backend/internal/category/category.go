// Package category owns the Household's Categories (PRD S8): listing them,
// creating one with the allocation it starts with, and renaming, deactivating or
// reactivating one, or deleting one and putting it back. What a Category is planned
// at afterwards is the Budget's (budget.UpdateBudget). Handlers live with their
// domain (docs/adr/go/0001).
//
// The dependency runs one way: this package imports auth, for the User in the
// request context and the shared name rule, and budget, to write the first
// allocation inside its own transaction. Neither imports this one: budget reads
// Categories through sqlc.
package category

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/namesort"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// maxCategoryDisplayNameCodePoints caps a Category's name, in code points, on
// the trimmed name: the same 60 as a Pocket's and a Household's.
const maxCategoryDisplayNameCodePoints = 60

// CheckDisplayName is the one rule for a Category's name, called by the create,
// the rename and a Restore's check of every row of a Backup
// (docs/adr/go/0007-backups.md, G3). It is auth.CheckBoundedName at the
// Category's cap: the trimmed name and the VALIDATION rule it breaks, or "".
func CheckDisplayName(raw string) (name, rule string) {
	return auth.CheckBoundedName(raw, maxCategoryDisplayNameCodePoints)
}

// Handlers implements the Category half of api.StrictServerInterface.
type Handlers struct {
	q   db.Querier
	tx  budget.Beginner
	now func() time.Time
}

type Deps struct {
	Querier  db.Querier
	Beginner budget.Beginner
	// Now is the clock the first allocation's Period Day is worked out from and
	// every instant a write sets comes from (ADR 0006 R2). Production passes
	// time.Now. Nil means time.Now.
	Now func() time.Time
}

func New(d Deps) *Handlers {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Handlers{q: d.Querier, tx: d.Beginner, now: now}
}

// ListCategories answers every Category of the caller's Household that is not
// deleted, inactive ones included, the two buckets together, by name (namesort).
// The Household is the authenticated User's, taken from the context and never
// from the request, and the SELECT filters on it in SQL.
func (h *Handlers) ListCategories(ctx context.Context, _ api.ListCategoriesRequestObject) (api.ListCategoriesResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a SELECT with a zero
		// household_id.
		return api.ListCategories401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	rows, err := h.q.ListCategories(ctx, user.HouseholdID)
	if err != nil {
		slog.Error("list categories", sqlite.ErrAttr(err))
		return api.ListCategories500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	namesort.Sort(rows, func(c db.Category) string { return c.CategoryDisplayName }, func(c db.Category) uuid.UUID { return c.ID })
	items := make([]api.Category, 0, len(rows))
	for _, row := range rows {
		items = append(items, response(row))
	}
	return api.ListCategories200JSONResponse{Items: items}, nil
}

// CreateCategory creates a Category, idempotently on the client's id
// (BOOTSTRAP.md §4), as CreatePocket does: INSERT ... ON CONFLICT (id) DO
// NOTHING, a row back is a create (201), no row means the id is held and the
// read-back decides (the caller's own live Category is a replay, 200, as stored,
// the rest of the body neither compared nor applied; anything else is ID_TAKEN).
//
// The order of checks is the contract's, then the name, then the database. The
// allocation is optional for either Kind (PRD S8: absent and `null` are none, "0"
// is an allocation). A body that is invalid is refused whatever the id holds.
//
// The whole create is one write transaction: the name is read (NAME_TAKEN is a
// read, and the unique index is the backstop), then the insert, and with an
// allocation the Period it lands in is materialised and the allocation written
// in it (PRD S13): a failure at any step leaves nothing. It runs on the
// request's context, so a client that goes away rolls it back and retrying with
// the same id is the recovery. A replay applies no allocation: the transaction
// that finds the id held writes nothing.
func (h *Handlers) CreateCategory(ctx context.Context, request api.CreateCategoryRequestObject) (api.CreateCategoryResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.CreateCategory401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil || !body.Bucket.Valid() {
		// Unreachable: the contract's body is required and bucket is an enum, and
		// the validator refuses both first.
		return api.CreateCategory400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	name, rule := CheckDisplayName(body.CategoryDisplayName)
	if rule != "" {
		return validation("category_display_name", rule), nil
	}

	var allocation *decimal.Decimal
	// Absent and null both mean none, for either Kind (#312 ruling 4).
	if amount, getErr := body.Allocation.Get(); getErr == nil {
		d, err := decimal.NewFromString(amount)
		if err != nil {
			// Unreachable: the contract's pattern admits only what parses.
			return validation("allocation", "pattern"), nil
		}
		allocation = &d
	}

	id := body.Id
	// The request's one clock: the row's created_at and updated_at, and with an
	// allocation the Period Day and what materialising stamps.
	now := h.now()
	params := db.CreateCategoryParams{
		ID:                  id,
		HouseholdID:         user.HouseholdID,
		CategoryDisplayName: name,
		Bucket:              string(body.Bucket),
		Now:                 sqlite.NewInstant(now),
	}

	var row db.Category
	var replayed bool
	err := h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		held, err := q.CategoryNameHeld(ctx, db.CategoryNameHeldParams{HouseholdID: user.HouseholdID, Name: name, ExceptID: id})
		if err != nil {
			return opaque("check the name", err)
		}
		if held {
			// Another live Category holds the name. The id is answered first: a
			// replay of this id, or a held id that is not the caller's, is not a
			// name clash.
			return readBack(ctx, q, user, id, errNameTaken, &row, &replayed)
		}
		row, err = q.CreateCategory(ctx, params)
		if errors.Is(err, sql.ErrNoRows) {
			// The id is held; a replay applies no allocation.
			return readBack(ctx, q, user, id, errIDTaken, &row, &replayed)
		}
		if err != nil {
			return opaque("insert", err)
		}
		if allocation == nil {
			return nil
		}
		at, household, err := budget.LocateHousehold(ctx, q, now, user)
		if err != nil {
			return opaque("resolve the period", err)
		}
		if err := budget.Materialise(ctx, q, user.HouseholdID, at.Period, now); err != nil {
			return opaque("materialise the period", err)
		}
		if err := budget.SetAllocation(ctx, q, user.HouseholdID, at, row.ID, *allocation, now); err != nil {
			return opaque("set the allocation", err)
		}
		// A member in a later time zone may have materialised a later Period already.
		if err := budget.CarryCategoryIntoLaterPeriods(ctx, q, user.HouseholdID, int(household.PeriodStartDay), at.Period, row.ID, now); err != nil {
			return opaque("carry the category into later periods", err)
		}
		return nil
	})
	switch {
	case err == nil && replayed:
		return api.CreateCategory200JSONResponse(response(row)), nil
	case err == nil:
		return api.CreateCategory201JSONResponse(response(row)), nil
	case errors.Is(err, errNameTaken):
		return conflict(api.NAMETAKEN), nil
	case errors.Is(err, errIDTaken):
		return conflict(api.IDTAKEN), nil
	default:
		// Never the request's body: a Category's name is user content, and an
		// allocation is an amount.
		slog.Error("create category", sqlite.ErrAttr(err))
		return createInternalError(), nil
	}
}

// UpdateCategory renames, deactivates, reactivates or switches the Kind of a
// Category, and sets its current-Period allocation. Merge semantics, last
// write wins per field (BOOTSTRAP.md §4), as UpdatePocket: a field left out is
// not touched, and two writers of different fields both land. Deactivating keeps the name, the place
// in the list and the Category's allocation, so no figure moves; it is not a
// delete.
//
// A switch of bucket (#312) writes the one column and nothing else: no
// allocation and no Expense row is rewritten, and every Period, the past ones
// included, reads the Category the new way from the next read (the figures are
// derived on read, never stored). Switching back restores them exactly. A bucket
// equal to the stored one writes nothing, updated_at included (the statement's
// row-wise comparison). A switch is never refused for what it does to a figure,
// and no write-time rule is left for it to break: an allocation is optional for
// either Kind (#312 ruling 4).
//
// An allocation, for the current Period only (absent is unchanged, null is none,
// an amount is set), rides in the same transaction as the other columns
// (writeAllocation), so a save is all or nothing: a held name or a failed
// allocation leaves the name, the bucket, active and the allocation as they were.
//
// The Household is the authenticated User's, taken from the context and never
// from the request, and the UPDATE filters on it in SQL. An id that is unknown,
// another Household's or deleted is no row and answers one NOT_FOUND, `{}`
// included: nothing here confirms another Household's id. The contract's rules
// and the name rule run before the statement, so a foreign id with a bad body
// answers what an unknown one does. Without a name it is the one statement and
// the answer is the row the UPDATE returns; a rename, a switch of bucket or an
// allocation is one write transaction (BEGIN IMMEDIATE), as a Pocket's rename.
func (h *Handlers) UpdateCategory(ctx context.Context, request api.UpdateCategoryRequestObject) (api.UpdateCategoryResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not an UPDATE with a zero
		// household_id.
		return api.UpdateCategory401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		// Unreachable: the contract's body is required, and the validator
		// refuses an absent one first.
		return api.UpdateCategory400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	// The request's one clock: the row's updated_at and, with an allocation, the
	// Period Day and what materialising and the allocation row stamp.
	now := h.now()
	params := db.UpdateCategoryParams{
		ID:          request.Id,
		HouseholdID: user.HouseholdID,
		Active:      body.Active,
		Now:         sqlite.Instant{Time: now, Valid: true},
	}
	// An allocation: key absent is unchanged, null is none, a MoneyInput is set.
	var allocation *sqlite.Money
	if body.Allocation.IsSpecified() {
		allocation = &sqlite.Money{}
		if amount, getErr := body.Allocation.Get(); getErr == nil {
			d, err := decimal.NewFromString(amount)
			if err != nil {
				// Unreachable: the contract's pattern admits only what parses.
				return api.UpdateCategory400JSONResponse{
					BadRequestJSONResponse: api.BadRequestJSONResponse{
						Code: api.VALIDATION,
						Args: &map[string]interface{}{"field": "allocation", "rule": "pattern"},
					},
				}, nil
			}
			*allocation = sqlite.Money{Decimal: d, Valid: true}
		}
	}
	if body.Bucket != nil {
		if !body.Bucket.Valid() {
			// Unreachable: bucket is an enum, and the validator refuses a word
			// outside it first (INVALID_JSON_BODY).
			return api.UpdateCategory400JSONResponse{
				BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
			}, nil
		}
		bucket := string(*body.Bucket)
		params.Bucket = &bucket
	}
	if body.CategoryDisplayName != nil {
		name, rule := CheckDisplayName(*body.CategoryDisplayName)
		if rule != "" {
			return api.UpdateCategory400JSONResponse{
				BadRequestJSONResponse: api.BadRequestJSONResponse{
					Code: api.VALIDATION,
					Args: &map[string]interface{}{"field": "category_display_name", "rule": rule},
				},
			}, nil
		}
		params.CategoryDisplayName = &name
	}

	var row db.Category
	var err error
	if params.CategoryDisplayName == nil && params.Bucket == nil && allocation == nil {
		row, err = h.q.UpdateCategory(ctx, params)
		if errors.Is(err, sql.ErrNoRows) {
			err = errNotFound
		}
	} else {
		// A rename decides before it writes: NOT_FOUND, then a held name. The
		// Category's own columns are written first and the allocation after them,
		// so a refusal at any step rolls back the lot: nothing here calls the
		// pool, and every statement is on this transaction.
		err = h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
			if params.CategoryDisplayName != nil {
				if _, err := q.GetCategoryState(ctx, db.GetCategoryStateParams{ID: params.ID, HouseholdID: user.HouseholdID}); err != nil {
					if errors.Is(err, sql.ErrNoRows) {
						return errNotFound
					}
					return opaque("read the category", err)
				}
				held, err := q.CategoryNameHeld(ctx, db.CategoryNameHeldParams{HouseholdID: user.HouseholdID, Name: *params.CategoryDisplayName, ExceptID: params.ID})
				if err != nil {
					return opaque("check the name", err)
				}
				if held {
					return errNameTaken
				}
			}
			var err error
			row, err = q.UpdateCategory(ctx, params)
			if errors.Is(err, sql.ErrNoRows) {
				return errNotFound
			}
			if err != nil {
				return opaque("update", err)
			}
			if allocation == nil {
				return nil
			}
			return h.writeAllocation(ctx, q, user, row.ID, *allocation, now)
		})
	}
	switch {
	case err == nil:
		return api.UpdateCategory200JSONResponse(response(row)), nil
	case errors.Is(err, errNotFound):
		return api.UpdateCategory404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	case errors.Is(err, errNameTaken):
		return api.UpdateCategory409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.NAMETAKEN},
		}, nil
	default:
		// Never the request's body: a Category's name is user content.
		slog.Error("update category", sqlite.ErrAttr(err))
		return api.UpdateCategory500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}

// writeAllocation is the allocation half of an UpdateCategory, in the same write
// transaction as the Category's own columns: the Period Today is in is brought
// into being as PATCH /budget does, then the amount (an invalid Money is none)
// is written with the Budget's own statement, so the two paths cannot differ. An
// amount equal to the stored one, none equal to none included, writes nothing.
// The Category was updated a statement ago in this transaction, so it is live.
func (h *Handlers) writeAllocation(ctx context.Context, q *db.Queries, user db.User, id uuid.UUID, amount sqlite.Money, now time.Time) error {
	at, err := budget.Locate(ctx, q, now, user)
	if err != nil {
		return opaque("resolve the period", err)
	}
	if err := budget.Materialise(ctx, q, user.HouseholdID, at.Period, now); err != nil {
		return opaque("materialise the period", err)
	}
	stored, err := q.CurrentAllocations(ctx, db.CurrentAllocationsParams{HouseholdID: user.HouseholdID, YearMonth: at.Period.YearMonth})
	if err != nil {
		return opaque("read the allocations", err)
	}
	// CurrentAllocations lists non-null allocations of live Categories only, so a
	// Category it does not list has none, a NULL row included.
	var held *decimal.Decimal
	for _, row := range stored {
		if row.CategoryID == id && row.Allocation.Valid {
			held = &row.Allocation.Decimal
		}
	}
	if (held == nil && !amount.Valid) || (held != nil && amount.Valid && held.Equal(amount.Decimal)) {
		return nil
	}
	if err := budget.ChangeAllocation(ctx, q, user.HouseholdID, at, id, amount, now); err != nil {
		return opaque("write the allocation", err)
	}
	return nil
}

// DeleteCategory is a soft delete: the row stays with deleted_at set, and it is
// idempotent on the caller's own Category, keeping the first deletion instant
// (so deleting a deleted one is 204 again, and is never refused). An id that is
// unknown or another Household's is the one NOT_FOUND. The Household is the
// authenticated User's, taken from the context and never from the request, and
// every statement filters on it in SQL.
//
// CATEGORY_IN_USE (#130 C8, R9; #140 R12) is refused while the Category holds an
// allocation, a non-null amount, in a Budget Period other than the one the
// caller is in, or while any Expense, live or deleted, references it. One code
// for both, and the allocations are asked first. Three steps, in this order,
// in one write transaction: read the row, ask whether another Period holds an
// allocation or any Expense references it, delete. BEGIN IMMEDIATE is what
// orders this against every allocation and Expense write: the one writer at a
// time means what the guard reads cannot change before the delete, and a writer
// that lost the race then answers the same "not live" the rest of the Budget
// does.
//
// Nothing here touches an allocation: a delete drops the Category out of every
// figure of the current Period because reads join live Categories, and a
// put back within the same Period brings them back exactly (after a rollover
// the put-back carries the allocation forward instead).
func (h *Handlers) DeleteCategory(ctx context.Context, request api.DeleteCategoryRequestObject) (api.DeleteCategoryResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not an UPDATE with a zero
		// household_id.
		return api.DeleteCategory401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	id := request.Id
	now := h.now()
	err := h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		deletedAt, err := q.GetCategoryState(ctx, db.GetCategoryStateParams{ID: id, HouseholdID: user.HouseholdID})
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return opaque("read the category", err)
		}
		if deletedAt.Valid {
			// Already deleted: the idempotent success, and the guard does not
			// apply to what is no longer there to refuse. Nothing is written, so
			// the first deleted_at stands.
			return nil
		}
		at, err := budget.Locate(ctx, q, now, user)
		if err != nil {
			return opaque("resolve the period", err)
		}
		held, err := q.CategoryHeldElsewhere(ctx, db.CategoryHeldElsewhereParams{
			HouseholdID: user.HouseholdID,
			CategoryID:  id,
			YearMonth:   at.Period.YearMonth,
		})
		if err != nil {
			return opaque("check the allocations", err)
		}
		if held {
			return errInUse
		}
		// An Expense, live or in the Recycle Bin, is part of the Household's
		// records too (#140 R12). Like the allocations, it is a SEPARATE
		// statement in the same write transaction: an Expense create that
		// committed first is seen here, and one that comes after finds the
		// Category deleted and is refused.
		used, err := q.CategoryHasExpenses(ctx, db.CategoryHasExpensesParams{HouseholdID: user.HouseholdID, CategoryID: uuid.NullUUID{UUID: id, Valid: true}})
		if err != nil {
			return opaque("check the expenses", err)
		}
		if used {
			return errInUse
		}
		n, err := q.SoftDeleteCategory(ctx, db.SoftDeleteCategoryParams{ID: id, HouseholdID: user.HouseholdID, Now: sqlite.Instant{Time: now, Valid: true}})
		if err != nil {
			return opaque("delete", err)
		}
		if n == 0 {
			// The row was read a statement ago in the same transaction, so this is
			// not a race: a statement that disagrees with its own read is a failure.
			return errors.New("delete: the row read a statement ago was not updated")
		}
		return nil
	})
	switch {
	case err == nil:
		return api.DeleteCategory204Response{}, nil
	case errors.Is(err, errInUse):
		return api.DeleteCategory409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.CATEGORYINUSE},
		}, nil
	case errors.Is(err, errNotFound):
		// An unknown id, or another Household's: GetCategoryState found no row. The
		// later statements' errors are opaque, so only that one can mean this.
		return api.DeleteCategory404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	default:
		slog.Error("delete category", sqlite.ErrAttr(err))
		return api.DeleteCategory500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}

// PutBackCategory is the Undo of DeleteCategory: it clears deleted_at and
// answers the Category, active as it was, and Undo means "as if it was never
// deleted" (#130 C8, the maintainer's ruling on a put-back). A Category that is not
// deleted is 200, unchanged, and nothing else happens. An id that is unknown or
// another Household's is the one NOT_FOUND. A name that another live Category of
// the Household now holds is NAME_TAKEN with the Category still deleted and
// nothing written: it is read before the write, and two concurrent put-backs into
// one name are serialised, so one answers 200 and the other 409, never a 500.
//
// One write transaction, so a put-back and a delete of one Category are ordered.
// It reads the row, clears deleted_at, and then does what
// the Period's carry-forward skipped while the Category was deleted: it brings the
// current Period into being if no request has yet (then the ordinary copy takes the
// Category, now live), and carries it forward with budget.CarryCategoryForward, the
// copy's own rule for one Category. A Period it was deleted and put back within
// already holds its allocation and gets none written. It never invents an amount:
// a Daily Category whose allocation there is "none", or that never had one, gets none,
// and so does one that no other Period holds an allocation for. The same carry
// runs over every later Period that exists (#133): a member in a later time zone
// may have materialised one while this Category was deleted.
//
// Whichever of this and a request materialising the Period runs first, the
// Category ends with exactly one row for the Period: ON CONFLICT DO NOTHING on
// the natural key and the copy's NOT EXISTS see to it.
func (h *Handlers) PutBackCategory(ctx context.Context, request api.PutBackCategoryRequestObject) (api.PutBackCategoryResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.PutBackCategory401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	id := request.Id
	now := h.now()
	var row db.Category
	err := h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		deletedAt, err := q.GetCategoryState(ctx, db.GetCategoryStateParams{ID: id, HouseholdID: user.HouseholdID})
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return opaque("read the category", err)
		}
		if deletedAt.Valid {
			// Re-entering the name index is what a held name would trip.
			current, err := q.GetCategoryName(ctx, db.GetCategoryNameParams{ID: id, HouseholdID: user.HouseholdID})
			if err != nil {
				return opaque("read the name", err)
			}
			held, err := q.CategoryNameHeld(ctx, db.CategoryNameHeldParams{HouseholdID: user.HouseholdID, Name: current, ExceptID: id})
			if err != nil {
				return opaque("check the name", err)
			}
			if held {
				return errNameTaken
			}
		}
		row, err = q.PutBackCategory(ctx, db.PutBackCategoryParams{ID: id, HouseholdID: user.HouseholdID, Now: sqlite.NewInstant(now)})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errNotFound
		case err != nil:
			return opaque("put back", err)
		}
		if !deletedAt.Valid {
			return nil
		}
		at, household, err := budget.LocateHousehold(ctx, q, now, user)
		if err != nil {
			return opaque("resolve the period", err)
		}
		if err := budget.Materialise(ctx, q, user.HouseholdID, at.Period, now); err != nil {
			return opaque("materialise the period", err)
		}
		if err := budget.CarryCategoryForward(ctx, q, user.HouseholdID, at.Period, id, now); err != nil {
			return opaque("carry the category forward", err)
		}
		if err := budget.CarryCategoryIntoLaterPeriods(ctx, q, user.HouseholdID, int(household.PeriodStartDay), at.Period, id, now); err != nil {
			return opaque("carry the category into later periods", err)
		}
		return nil
	})
	switch {
	case err == nil:
		return api.PutBackCategory200JSONResponse(response(row)), nil
	case errors.Is(err, errNotFound):
		return api.PutBackCategory404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	case errors.Is(err, errNameTaken):
		return api.PutBackCategory409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.NAMETAKEN},
		}, nil
	default:
		// Never the Category's name: it is user content.
		slog.Error("put back category", sqlite.ErrAttr(err))
		return api.PutBackCategory500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}

// errInUse is the guard's refusal (either reason), carried out of the delete's
// transaction so it rolls back (nothing was written before it, and the lock is
// released).
var errInUse = errors.New("the Category holds an allocation in another Budget Period, or an Expense references it")

// errNotFound is no live Category of the caller's Household under the id.
var errNotFound = errors.New("no such Category in the Household")

// errNameTaken is a name another live Category holds.
var errNameTaken = errors.New("the name is held by another Category")

// errIDTaken is an id the caller does not own a live Category under.
var errIDTaken = errors.New("the id is held")

// inTx runs fn in a transaction, committed only if fn returns nil. An error
// comes back as fn returned it.
func (h *Handlers) inTx(ctx context.Context, fn func(ctx context.Context, q *db.Queries) error) error {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return opaque("begin", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Every other return rolls back.
	defer func() { _ = tx.Rollback() }()
	if err := fn(ctx, db.New(tx)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return opaque("commit", err)
	}
	return nil
}

// opaque keeps an error's text and drops its chain. CreateCategory reads
// sql.ErrNoRows as "the id is held", and only the INSERT's own error may mean
// it: the same error from a later step is a failure, a 500.
func opaque(step string, err error) error {
	return sqlite.Opaque(step, err)
}

// readBack is the read of a create that did not insert, inside its transaction:
// the caller's own live Category under the id is a replay (stored in row,
// replayed set); an id held by anything else is errIDTaken; an id nothing holds
// is the refusal the caller named (a held name).
func readBack(ctx context.Context, q *db.Queries, user db.User, id uuid.UUID, otherwise error, row *db.Category, replayed *bool) error {
	got, err := q.GetLiveCategory(ctx, db.GetLiveCategoryParams{ID: id, HouseholdID: user.HouseholdID})
	if err == nil {
		*row = got
		*replayed = true
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return opaque("read back", err)
	}
	held, err := q.CategoryIDHeld(ctx, id)
	if err != nil {
		return opaque("read back the id", err)
	}
	if held {
		return errIDTaken
	}
	if errors.Is(otherwise, errIDTaken) {
		// The INSERT found the id held and the read finds nobody holding it: the
		// row went between two statements of one transaction, which cannot
		// happen. A failure, never a guessed conflict.
		return errors.New("read back: the id was held and is not")
	}
	return otherwise
}

func response(row db.Category) api.Category {
	return api.Category{
		Id:                  openapi_types.UUID(row.ID),
		CategoryDisplayName: row.CategoryDisplayName,
		Bucket:              api.Bucket(row.Bucket),
		Active:              row.Active,
	}
}

func conflict(code api.ErrorCode) api.CreateCategoryResponseObject {
	return api.CreateCategory409JSONResponse{ConflictJSONResponse: api.ConflictJSONResponse{Code: code}}
}

func validation(field, rule string) api.CreateCategoryResponseObject {
	return api.CreateCategory400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": field, "rule": rule},
		},
	}
}

// createInternalError is this package's own 500: auth's panics for a response
// type it does not list, and these are not on it.
func createInternalError() api.CreateCategoryResponseObject {
	return api.CreateCategory500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
