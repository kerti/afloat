// Package pocket owns the Household's Pockets (PRD S10): listing them,
// creating one, renaming, deactivating or reactivating one, and deleting and
// putting back one. Handlers live with their domain (docs/adr/go/0001).
//
// The dependency runs one way: this package imports auth, for the User in the
// request context and for the shared name rule, and auth never imports this
// one.
package pocket

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/namesort"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Handlers implements the Pocket half of api.StrictServerInterface.
type Handlers struct {
	q   db.Querier
	tx  auth.Beginner
	now func() time.Time
}

// Deps. Beginner is for every write that decides before it writes (a create, a
// rename, a put-back, and the two that can take a Pocket out of the active set,
// DeletePocket and UpdatePocket with active = false): each runs in one write
// transaction, and a refusal writes nothing. Now is the clock every instant a
// write sets comes from (ADR 0006 R2); nil means time.Now, and a test pins one.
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

// ListPockets answers every Pocket of the caller's Household that is not
// deleted, inactive ones included, by name (namesort). The Household is the
// authenticated User's, taken from the context and never from the request, and
// the SELECT filters on it in SQL.
//
// It also names the Pocket capture offers first, default_pocket_id (#140 R3):
// that of the Household's most recent live Expense by captured_at whose Pocket
// is active and live, derived on read and omitted while there is none.
func (h *Handlers) ListPockets(ctx context.Context, _ api.ListPocketsRequestObject) (api.ListPocketsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a SELECT with a zero
		// household_id.
		return api.ListPockets401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	// The default is read FIRST. A Pocket that has an Expense cannot be deleted,
	// so one that was active and live a moment ago is in the list read after it,
	// where the other order could name a Pocket created in between that the list
	// missed. A default that was deactivated in between is still listed, and the
	// client treats it as the stale answer it is.
	last, err := h.q.LastUsedPocket(ctx, user.HouseholdID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		slog.Error("list pockets: last used", sqlite.ErrAttr(err))
		return api.ListPockets500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	haveLast := err == nil
	rows, err := h.q.ListPockets(ctx, user.HouseholdID)
	if err != nil {
		slog.Error("list pockets", sqlite.ErrAttr(err))
		return api.ListPockets500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	namesort.Sort(rows, func(p db.Pocket) string { return p.PocketDisplayName }, func(p db.Pocket) uuid.UUID { return p.ID })
	items := make([]api.Pocket, 0, len(rows))
	for _, row := range rows {
		items = append(items, response(row))
	}
	out := api.ListPockets200JSONResponse{Items: items}
	if haveLast {
		id := openapi_types.UUID(last)
		out.DefaultPocketId = &id
	}
	return out, nil
}

// CreatePocket creates a Pocket, idempotently on the client's id (BOOTSTRAP.md
// section 4), in one write transaction. The name is read first (NAME_TAKEN is a
// read and not a guess at which index fired), then INSERT ... ON CONFLICT (id) DO
// NOTHING: a row back is a create (201). No row means the id is held, and the
// read-back decides: the caller's own live Pocket is a replay (200, the Pocket as
// stored, the rest of the body neither compared nor applied); anything else,
// another Household's or the caller's own deleted one, is ID_TAKEN. A held id is
// answered before a held name, as it always was: the replay's own row is not a
// name clash with itself. Any other error is a 500 with nothing written, and a
// constraint that fires past these reads is one of them.
func (h *Handlers) CreatePocket(ctx context.Context, request api.CreatePocketRequestObject) (api.CreatePocketResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.CreatePocket401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		// Unreachable: the contract's body is required, and the validator
		// refuses an absent one first.
		return api.CreatePocket400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	// A body that is invalid is refused whatever the id holds: this runs before
	// the database is asked anything, so a taken id with a bad name answers what
	// a free id with a bad name does.
	name, rule := auth.CheckPocketDisplayName(body.PocketDisplayName)
	if rule != "" {
		return api.CreatePocket400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{
				Code: api.VALIDATION,
				Args: &map[string]interface{}{"field": "pocket_display_name", "rule": rule},
			},
		}, nil
	}

	id := body.Id
	now := sqlite.NewInstant(h.now())
	var row db.Pocket
	var replayed bool
	err := h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		nameHeld, err := q.PocketNameHeld(ctx, db.PocketNameHeldParams{HouseholdID: user.HouseholdID, Name: name, ExceptID: id})
		if err != nil {
			return opaque("check the name", err)
		}
		if nameHeld {
			// Another live Pocket holds the name. The id is answered first: a
			// replay of this id, or a held id that is not the caller's, is not a
			// name clash.
			return h.readBack(ctx, q, user, id, errNameTaken, &row, &replayed)
		}
		row, err = q.CreatePocket(ctx, db.CreatePocketParams{
			ID:                id,
			HouseholdID:       user.HouseholdID,
			PocketDisplayName: name,
			Now:               now,
		})
		if errors.Is(err, sql.ErrNoRows) {
			// The id is held.
			return h.readBack(ctx, q, user, id, errIDTaken, &row, &replayed)
		}
		if err != nil {
			return opaque("insert", err)
		}
		return nil
	})
	switch {
	case err == nil && replayed:
		return api.CreatePocket200JSONResponse(response(row)), nil
	case err == nil:
		return api.CreatePocket201JSONResponse(response(row)), nil
	case errors.Is(err, errNameTaken):
		return conflict(api.NAMETAKEN), nil
	case errors.Is(err, errIDTaken):
		return conflict(api.IDTAKEN), nil
	default:
		// Never the request's body: a Pocket's name is user content.
		slog.Error("create pocket", sqlite.ErrAttr(err))
		return createInternalError(), nil
	}
}

// readBack is the read of a create that did not insert, inside its transaction:
// the caller's own live Pocket under the id is a replay (stored in row, replayed
// set); an id that is held by anything else is errIDTaken; an id nothing holds
// is the refusal the caller named (a held name).
func (h *Handlers) readBack(ctx context.Context, q *db.Queries, user db.User, id uuid.UUID, otherwise error, row *db.Pocket, replayed *bool) error {
	got, err := q.GetLivePocket(ctx, db.GetLivePocketParams{ID: id, HouseholdID: user.HouseholdID})
	if err == nil {
		*row = got
		*replayed = true
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return opaque("read back", err)
	}
	held, err := q.PocketIDHeld(ctx, id)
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

// UpdatePocket renames, deactivates or reactivates a Pocket. Merge semantics,
// one statement, last write wins per field (BOOTSTRAP.md §4): a field left out
// is not touched, and two writers of different fields both land. Deactivating
// keeps the name and the Pocket's place in the list; it is not a delete.
//
// The Household is the authenticated User's, taken from the context and never
// from the request, and the UPDATE filters on it in SQL. An id that is unknown,
// another Household's or deleted is no row and answers one NOT_FOUND, `{}`
// included: nothing here confirms another Household's id. The contract's rules
// and the name rule run before the statement, so a foreign id with a bad body
// answers what an unknown one does.
//
// A request that leaves the Pocket active (active absent or true) and renames
// nothing is that one statement, and the answer is the row the UPDATE returns. `active: false` is
// the other half of the invariant that a Household always keeps one active
// Pocket (#140 R1), so it runs the guarded transaction of removeFromActive: it is
// refused with 409 LAST_POCKET, and nothing in the request applied, when this is
// the Household's last active Pocket. NOT_FOUND is decided first, so LAST_POCKET
// is only ever said about a Pocket of the caller's own Household. A rename is a
// transaction too: NOT_FOUND, then NAME_TAKEN (a read, the index is the
// backstop), then the write.
func (h *Handlers) UpdatePocket(ctx context.Context, request api.UpdatePocketRequestObject) (api.UpdatePocketResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not an UPDATE with a zero
		// household_id.
		return api.UpdatePocket401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		// Unreachable: the contract's body is required, and the validator
		// refuses an absent one first.
		return api.UpdatePocket400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}

	params := db.UpdatePocketParams{
		ID:          request.Id,
		HouseholdID: user.HouseholdID,
		Active:      body.Active,
		Now:         sqlite.Instant{Time: h.now(), Valid: true},
	}
	if body.PocketDisplayName != nil {
		name, rule := auth.CheckPocketDisplayName(*body.PocketDisplayName)
		if rule != "" {
			return api.UpdatePocket400JSONResponse{
				BadRequestJSONResponse: api.BadRequestJSONResponse{
					Code: api.VALIDATION,
					Args: &map[string]interface{}{"field": "pocket_display_name", "rule": rule},
				},
			}, nil
		}
		params.PocketDisplayName = &name
	}

	var row db.Pocket
	var err error
	switch {
	case body.Active != nil && !*body.Active:
		err = h.removeFromActive(ctx, user, params.ID, func(ctx context.Context, q *db.Queries) error {
			if err := checkRename(ctx, q, user, params); err != nil {
				return err
			}
			var uerr error
			row, uerr = q.UpdatePocket(ctx, params)
			switch {
			case errors.Is(uerr, sql.ErrNoRows):
				// Read a statement ago in the same transaction, so this is not
				// a race, but the answer for no row is the same either way.
				return errNotFound
			case uerr != nil:
				return opaque("update", uerr)
			}
			return nil
		}, false)
	case params.PocketDisplayName != nil:
		// A rename decides before it writes: NOT_FOUND first, then a held name.
		err = h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
			if _, err := q.GetLivePocket(ctx, db.GetLivePocketParams{ID: params.ID, HouseholdID: user.HouseholdID}); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return errNotFound
				}
				return opaque("read the pocket", err)
			}
			if err := checkRename(ctx, q, user, params); err != nil {
				return err
			}
			var uerr error
			row, uerr = q.UpdatePocket(ctx, params)
			switch {
			case errors.Is(uerr, sql.ErrNoRows):
				return errNotFound
			case uerr != nil:
				return opaque("update", uerr)
			}
			return nil
		})
	default:
		row, err = h.q.UpdatePocket(ctx, params)
		if errors.Is(err, sql.ErrNoRows) {
			err = errNotFound
		}
	}
	switch {
	case err == nil:
		return api.UpdatePocket200JSONResponse(response(row)), nil
	case errors.Is(err, errNotFound):
		return api.UpdatePocket404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	case errors.Is(err, errNameTaken):
		return api.UpdatePocket409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.NAMETAKEN},
		}, nil
	case errors.Is(err, errLastPocket):
		return api.UpdatePocket409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.LASTPOCKET},
		}, nil
	default:
		// Never the request's body: a Pocket's name is user content.
		slog.Error("update pocket", sqlite.ErrAttr(err))
		return api.UpdatePocket500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}

// DeletePocket soft-deletes a Pocket (BOOTSTRAP.md §4): the row stays with
// deleted_at set, and the Pocket is gone from the list, from PATCH, and from
// the name index, which frees its name. Idempotent on the caller's own Pocket
// and keeping the first deletion instant, so deleting a deleted one is 204
// again and is never refused. An id that is unknown or another Household's is
// the one NOT_FOUND. The Household is the authenticated User's, taken from the
// context and never from the request, and every statement filters on it in SQL.
//
// LAST_POCKET (#140 R1): a Household always keeps one active Pocket, so deleting
// its last active one is refused, 409, with nothing changed. Deleting an
// inactive Pocket is never refused for this, since it leaves the active set as
// it was. NOT_FOUND is decided before LAST_POCKET, so the refusal is only ever
// said about a Pocket of the caller's own Household, and a foreign id answers
// what an unknown one does. See removeFromActive for the transaction.
//
// POCKET_IN_USE (#121 R1, #140 R12): a Pocket that any Expense references, live
// or in the Recycle Bin, is refused with 409 and nothing changed; the answer is
// to deactivate it. It is the same recipe as LAST_POCKET's, in the same
// transaction: the Pocket's row was read a statement ago, and
// PocketHasExpenses is a SEPARATE later statement in the same write
// transaction, so it sees every Expense create that committed before it. The order of the refusals is NOT_FOUND, then the
// idempotent 204 of a Pocket already deleted, then LAST_POCKET, then
// POCKET_IN_USE: a last active Pocket that is also in use answers LAST_POCKET,
// since the Deactivate that POCKET_IN_USE offers would be refused for the same
// reason, and the user is better told to add a Pocket first.
func (h *Handlers) DeletePocket(ctx context.Context, request api.DeletePocketRequestObject) (api.DeletePocketResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not an UPDATE with a zero
		// household_id.
		return api.DeletePocket401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	id := request.Id
	now := sqlite.Instant{Time: h.now(), Valid: true}
	err := h.removeFromActive(ctx, user, id, func(ctx context.Context, q *db.Queries) error {
		used, err := q.PocketHasExpenses(ctx, db.PocketHasExpensesParams{HouseholdID: user.HouseholdID, PocketID: id})
		if err != nil {
			return opaque("check the expenses", err)
		}
		if used {
			return errPocketInUse
		}
		n, err := q.SoftDeletePocket(ctx, db.SoftDeletePocketParams{ID: id, HouseholdID: user.HouseholdID, Now: now})
		if err != nil {
			return opaque("delete", err)
		}
		if n == 0 {
			// The row was read a statement ago in the same transaction, so this is
			// not a race: a statement that disagrees with its own read is a failure.
			return errors.New("delete: the row read a statement ago was not updated")
		}
		return nil
	}, true)
	switch {
	case err == nil:
		return api.DeletePocket204Response{}, nil
	case errors.Is(err, errLastPocket):
		return api.DeletePocket409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.LASTPOCKET},
		}, nil
	case errors.Is(err, errPocketInUse):
		return api.DeletePocket409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.POCKETINUSE},
		}, nil
	case errors.Is(err, errNotFound):
		return api.DeletePocket404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	default:
		slog.Error("delete pocket", sqlite.ErrAttr(err))
		return api.DeletePocket500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}

// checkRename refuses a rename into a name another live Pocket holds, before
// the write. A request with no name has nothing to check.
func checkRename(ctx context.Context, q *db.Queries, user db.User, params db.UpdatePocketParams) error {
	if params.PocketDisplayName == nil {
		return nil
	}
	held, err := q.PocketNameHeld(ctx, db.PocketNameHeldParams{
		HouseholdID: user.HouseholdID,
		Name:        *params.PocketDisplayName,
		ExceptID:    params.ID,
	})
	if err != nil {
		return opaque("check the name", err)
	}
	if held {
		return errNameTaken
	}
	return nil
}

// removeFromActive runs write, which takes the Pocket out of the active set, in
// the one write transaction that keeps "a Household always has an active
// Pocket" true. The one connection runs two such writers one after the other
// (BEGIN IMMEDIATE orders them against a second process), so the second's count
// starts after the first has committed, and what it reads cannot change before
// it writes. Statements, in this order:
//
//  1. GetLiveHouseholdID: the Household's own row (no row is a Household that
//     is gone, which a live session cannot have).
//  2. GetPocketState: the Pocket's own row, which says whether it is the
//     caller's (no row is NOT_FOUND), deleted already, and active.
//  3. OtherActivePocketExists, a SEPARATE statement from the write.
//  4. write.
//
// A Pocket that is already deleted is the idempotent success of a delete (the
// guard does not apply to what is no longer there, and nothing is written:
// idempotentWhenDeleted) and NOT_FOUND to a PATCH. An inactive Pocket skips step
// 3: taking it out of the active set changes nothing about the count. Nothing is
// written before step 4, so a refusal leaves no trace.
//
// Put back and create only add Pockets to the set, so they need no guard.
func (h *Handlers) removeFromActive(ctx context.Context, user db.User, id uuid.UUID, write func(ctx context.Context, q *db.Queries) error, idempotentWhenDeleted bool) error {
	return h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		if _, err := q.GetLiveHouseholdID(ctx, user.HouseholdID); err != nil {
			return opaque("read the household", err)
		}
		state, err := q.GetPocketState(ctx, db.GetPocketStateParams{ID: id, HouseholdID: user.HouseholdID})
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return opaque("read the pocket", err)
		}
		if state.DeletedAt.Valid {
			if idempotentWhenDeleted {
				return nil
			}
			return errNotFound
		}
		if state.Active {
			others, err := q.OtherActivePocketExists(ctx, db.OtherActivePocketExistsParams{
				HouseholdID: user.HouseholdID,
				ID:          id,
			})
			if err != nil {
				return opaque("count the other active pockets", err)
			}
			if !others {
				return errLastPocket
			}
		}
		return write(ctx, q)
	})
}

var (
	// errLastPocket is the guard's refusal, carried out of the transaction so
	// it rolls back.
	errLastPocket = errors.New("the Pocket is the Household's last active one")
	// errPocketInUse is an Expense, live or deleted, referencing the Pocket.
	errPocketInUse = errors.New("an Expense references the Pocket")
	// errNotFound is no live Pocket of the caller's Household under the id.
	errNotFound = errors.New("no such Pocket in the Household")
	// errNameTaken is a name another live Pocket holds.
	errNameTaken = errors.New("the name is held by another Pocket")
	// errIDTaken is an id the caller does not own a live Pocket under.
	errIDTaken = errors.New("the id is held")
)

// opaque keeps an error's text and drops its chain, so an ErrNoRows from a later
// statement is never read as the one the INSERT or UPDATE raised.
func opaque(step string, err error) error {
	return sqlite.Opaque(step, err)
}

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

// PutBackPocket is the Undo of DeletePocket: it clears deleted_at and answers
// the Pocket, active as it was. One write transaction, idempotent (a live Pocket
// is 200, unchanged). An id that is unknown or another Household's is the one
// NOT_FOUND. A name that another live Pocket of the Household now holds is
// NAME_TAKEN with the Pocket still deleted: it is read before the write, and two
// concurrent put-backs into one name are serialised, so one answers 200 and the
// other 409, never a 500.
func (h *Handlers) PutBackPocket(ctx context.Context, request api.PutBackPocketRequestObject) (api.PutBackPocketResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.PutBackPocket401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	now := sqlite.NewInstant(h.now())
	var row db.Pocket
	err := h.inTx(ctx, func(ctx context.Context, q *db.Queries) error {
		state, err := q.GetPocketState(ctx, db.GetPocketStateParams{ID: request.Id, HouseholdID: user.HouseholdID})
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return opaque("read the pocket", err)
		}
		if state.DeletedAt.Valid {
			// Re-entering the name index is what a held name would trip.
			current, err := q.GetPocketName(ctx, db.GetPocketNameParams{ID: request.Id, HouseholdID: user.HouseholdID})
			if err != nil {
				return opaque("read the name", err)
			}
			held, err := q.PocketNameHeld(ctx, db.PocketNameHeldParams{HouseholdID: user.HouseholdID, Name: current, ExceptID: request.Id})
			if err != nil {
				return opaque("check the name", err)
			}
			if held {
				return errNameTaken
			}
		}
		row, err = q.PutBackPocket(ctx, db.PutBackPocketParams{ID: request.Id, HouseholdID: user.HouseholdID, Now: now})
		if err != nil {
			return opaque("put back", err)
		}
		return nil
	})
	switch {
	case err == nil:
		return api.PutBackPocket200JSONResponse(response(row)), nil
	case errors.Is(err, errNotFound):
		return api.PutBackPocket404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	case errors.Is(err, errNameTaken):
		return api.PutBackPocket409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.NAMETAKEN},
		}, nil
	default:
		slog.Error("put back pocket", sqlite.ErrAttr(err))
		return api.PutBackPocket500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
}

func response(row db.Pocket) api.Pocket {
	return api.Pocket{
		Id:                openapi_types.UUID(row.ID),
		PocketDisplayName: row.PocketDisplayName,
		Active:            row.Active,
	}
}

func conflict(code api.ErrorCode) api.CreatePocketResponseObject {
	return api.CreatePocket409JSONResponse{ConflictJSONResponse: api.ConflictJSONResponse{Code: code}}
}

// createInternalError is this package's own 500: auth's panics for a response
// type it does not list, and these are not on it.
func createInternalError() api.CreatePocketResponseObject {
	return api.CreatePocket500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}
