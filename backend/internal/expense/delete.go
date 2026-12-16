package expense

import (
	"context"
	"database/sql"
	"errors"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
)

// DeleteExpense soft-deletes an Expense (BOOTSTRAP.md §4 "Soft delete", #140
// X10, R11): the row stays with deleted_at set, in the Recycle Bin, which never
// empties. It is gone from the live list, from GET and from PATCH (404), and
// still counts as using its Pocket and Category.
//
// One statement, scoped by household_id in SQL, and no transaction or lock:
// nothing references an Expense, so there is no guard to take. Idempotent on the
// caller's own Expense and keeping the first deletion instant, so deleting a
// deleted one is 204 again and changes no column. An id that is unknown or
// another Household's is the one NOT_FOUND. The Household is the authenticated
// User's, taken from the context and never from the request.
func (h *Handlers) DeleteExpense(ctx context.Context, request api.DeleteExpenseRequestObject) (api.DeleteExpenseResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not an UPDATE with a zero
		// household_id.
		return api.DeleteExpense401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	n, err := h.q.SoftDeleteExpense(ctx, db.SoftDeleteExpenseParams{
		ID:          request.Id,
		HouseholdID: user.HouseholdID,
		Now:         sqlite.Instant{Time: h.now(), Valid: true},
	})
	switch {
	case err != nil:
		logFailure("delete expense", err)
		return api.DeleteExpense500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	case n == 0:
		return api.DeleteExpense404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	default:
		return api.DeleteExpense204Response{}, nil
	}
}

// errBrokenReference is a deleted Expense whose Pocket or Category is deleted,
// which the guards (POCKET_IN_USE, CATEGORY_IN_USE) make impossible.
var errBrokenReference = errors.New("a deleted expense references a deleted row")

// PutBackExpense is the Undo of DeleteExpense (#140 X10, X11): it clears
// deleted_at and answers the Expense, every other column as it was.
// Idempotent: a live Expense is 200 as it stands, with nothing written. An id
// that is unknown or another Household's is the one NOT_FOUND.
//
// There is no refusal on what the Expense references. A Pocket or Category
// deactivated since is no reason (history keeps its label, and only a NEW
// reference is judged inactive, #140 R10, R11 "no new put back refusal"), and one
// that was deleted cannot be, since a deleted Expense counts against the delete.
// The put-back still reads the two rows, so it cannot bring back a reference to
// a row deleted while the Expense was in the bin; were one found deleted, the
// invariant that forbids it is broken and the answer is 500 with nothing
// written, never a quiet resurrection. It is one write transaction of
// statements in this order:
//
//  1. GetExpense: the Expense in any state, scoped by household_id. No row is
//     the one 404. A live one is answered as it stands, and nothing else is
//     looked at.
//  2. GetLivePocketActive, then GetLiveCategoryActive when it has one: the
//     create's own statements, in the create's order (the Pocket before the
//     Category). A put-back reads no currency.
//  3. PutBackExpense.
func (h *Handlers) PutBackExpense(ctx context.Context, request api.PutBackExpenseRequestObject) (api.PutBackExpenseResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.PutBackExpense401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	id := request.Id
	now := sqlite.NewInstant(h.now())
	var row db.Expense
	err := h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		stored, err := q.GetExpense(ctx, db.GetExpenseParams{ID: id, HouseholdID: user.HouseholdID})
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errNotFound
		case err != nil:
			return opaque("read the expense", err)
		}
		if !stored.DeletedAt.Valid {
			row = stored
			return nil
		}

		if _, err := q.GetLivePocketActive(ctx, db.GetLivePocketActiveParams{ID: stored.PocketID, HouseholdID: user.HouseholdID}); errors.Is(err, sql.ErrNoRows) {
			return errBrokenReference
		} else if err != nil {
			return opaque("read the pocket", err)
		}
		if stored.CategoryID.Valid {
			if _, err := q.GetLiveCategoryActive(ctx, db.GetLiveCategoryActiveParams{ID: stored.CategoryID.UUID, HouseholdID: user.HouseholdID}); errors.Is(err, sql.ErrNoRows) {
				return errBrokenReference
			} else if err != nil {
				return opaque("read the category", err)
			}
		}

		row, err = q.PutBackExpense(ctx, db.PutBackExpenseParams{ID: id, HouseholdID: user.HouseholdID, Now: now})
		if err != nil {
			// The row was read deleted a statement ago in this transaction, so no
			// row is not a race: a statement that disagrees with its own read
			// is a failure, and so is any other error.
			return opaque("put back", err)
		}
		return nil
	})

	switch {
	case err == nil:
		return api.PutBackExpense200JSONResponse(response(row)), nil
	case errors.Is(err, errNotFound):
		return api.PutBackExpense404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	default:
		logFailure("put back expense", err)
		return api.PutBackExpense500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}
