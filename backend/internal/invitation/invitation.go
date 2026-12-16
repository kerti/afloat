// Package invitation owns the inviter's side of an Invitation (PRD S2, S2b;
// BOOTSTRAP.md §5.1.2): a User creates one, lists the pending ones and revokes
// one. The lookup and the join, which hold the token, live in auth beside
// registration.
//
// The dependency runs one way: this package imports auth, for the User in the
// request context and for the token and id generators it shares with sessions
// and founding, and auth never imports this one.
//
// The token is a secret shown once. It exists in plaintext only in the answer
// to a create: it is never stored (only auth.HashToken of it is), never listed,
// and never logged, nor is the request body that names the address it was made
// for.
package invitation

import (
	"context"
	"errors"
	"fmt"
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

// ttl is how long an Invitation lives (BOOTSTRAP.md §5.1.2): fixed, not an
// environment variable. It is added to the request's instant in Go, and every
// liveness test is made against that one clock (ADR 0006 R2).
const ttl = 72 * time.Hour

// Handlers implements the Invitation half of api.StrictServerInterface.
type Handlers struct {
	q   db.Querier
	tx  auth.Beginner
	now func() time.Time
}

// Deps. Beginner is for the create, whose sweep, replace and insert are one
// transaction. Now is the clock; nil means time.Now, and a test pins an instant.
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

// ListInvitations answers the caller's Household's pending Invitations, by
// invited email. The Household is the authenticated User's, taken from the context and
// never from the request, and the SELECT filters on it in SQL. It selects
// neither the token's hash nor the inviter, so neither can reach the wire.
func (h *Handlers) ListInvitations(ctx context.Context, _ api.ListInvitationsRequestObject) (api.ListInvitationsResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		// Unreachable through the router: httpserver's sessionRequired answers
		// 401 for this operation first. Kept so a router change that lost the
		// check degrades to the contract's 401, not a SELECT with a zero
		// household_id.
		return api.ListInvitations401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	rows, err := h.q.ListPendingInvitations(ctx, db.ListPendingInvitationsParams{
		HouseholdID: user.HouseholdID,
		Now:         sqlite.Instant{Time: h.now(), Valid: true},
	})
	if err != nil {
		slog.Error("list invitations", sqlite.ErrAttr(err))
		return api.ListInvitations500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	namesort.Sort(rows, func(r db.ListPendingInvitationsRow) string { return r.InvitedEmail }, func(r db.ListPendingInvitationsRow) uuid.UUID { return r.ID })
	items := make([]api.Invitation, 0, len(rows))
	for _, row := range rows {
		items = append(items, wire(row.ID, row.InvitedEmail, row.CreatedAt, row.ExpiresAt))
	}
	return api.ListInvitations200JSONResponse{Items: items}, nil
}

// CreateInvitation mints an Invitation and returns its token, once.
//
// Order: the contract's body shape (before the handler), then whether a live
// User holds the address (409 EMAIL_TAKEN, in any Household: the unique index
// is instance-wide), then one transaction that sweeps this Household's expired
// unjoined rows, deletes its pending row for the same address (replace on
// create: the old link dies) and inserts. Nothing here is replay-safe, by
// design: each call is a new token, and a lost 201 is recovered by inviting
// again.
//
// Two creates for one address at once may each leave a live row: both delete
// what they saw, then both insert. Neither errors (the token hash is random, so
// nothing unique can clash), and the older link still works until the sweep or
// a later create replaces it.
//
// Nothing the request carried is logged, and neither is the token: a failure
// logs the error alone.
func (h *Handlers) CreateInvitation(ctx context.Context, request api.CreateInvitationRequestObject) (api.CreateInvitationResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.CreateInvitation401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}
	body := request.Body
	if body == nil {
		// Unreachable: the contract's body is required, and the validator
		// refuses an absent one first.
		return api.CreateInvitation400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{Code: api.INVALIDJSONBODY},
		}, nil
	}
	email := auth.NormalizeEmail(body.InvitedEmail)

	token, err := auth.NewOpaqueToken()
	if err != nil {
		slog.Error("create invitation: mint token", sqlite.ErrAttr(err))
		return createInternalError(), nil
	}
	id, err := auth.NewUUIDv7()
	if err != nil {
		slog.Error("create invitation: mint id", sqlite.ErrAttr(err))
		return createInternalError(), nil
	}

	// The request's one clock: the sweep, the row's created_at and its expiry,
	// a TTL on, are all this instant.
	now := h.now()
	row, err := h.store(ctx, db.CreateInvitationParams{
		ID:           id,
		HouseholdID:  user.HouseholdID,
		InvitedEmail: email,
		TokenHash:    auth.HashToken(token),
		CreatedBy:    user.ID,
		Now:          sqlite.Instant{Time: now, Valid: true},
		ExpiresAt:    sqlite.Instant{Time: now.Add(ttl), Valid: true},
	})
	if errors.Is(err, errEmailHeld) {
		return api.CreateInvitation409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.EMAILTAKEN},
		}, nil
	}
	if err != nil {
		slog.Error("create invitation", sqlite.ErrAttr(err))
		return createInternalError(), nil
	}

	return api.CreateInvitation201JSONResponse{
		Invitation: wire(row.ID, row.InvitedEmail, row.CreatedAt, row.ExpiresAt),
		Token:      token,
	}, nil
}

// errEmailHeld is store's answer when a live User already holds the address.
var errEmailHeld = errors.New("a live user holds the address")

// store is the create's one transaction. The address check shares it with the
// write (ADR 0006), so a join or register that commits first is seen. The
// sweep, the replace and the insert filter on the Household in SQL, and they
// run in that order so a rolled-back create leaves the old link working.
func (h *Handlers) store(ctx context.Context, params db.CreateInvitationParams) (db.CreateInvitationRow, error) {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return db.CreateInvitationRow{}, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Detached from ctx so a cancelled request still
	// releases the connection.
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	// A soft-deleted User's address is free: the query is blind to them.
	held, err := q.LiveUserHoldsEmail(ctx, params.InvitedEmail)
	if err != nil {
		return db.CreateInvitationRow{}, fmt.Errorf("look up address: %w", err)
	}
	if held {
		return db.CreateInvitationRow{}, errEmailHeld
	}
	if err := q.SweepExpiredInvitations(ctx, db.SweepExpiredInvitationsParams{
		HouseholdID: params.HouseholdID,
		Now:         params.Now,
	}); err != nil {
		return db.CreateInvitationRow{}, fmt.Errorf("sweep: %w", err)
	}
	if err := q.DeletePendingInvitationsForEmail(ctx, db.DeletePendingInvitationsForEmailParams{
		HouseholdID:  params.HouseholdID,
		InvitedEmail: params.InvitedEmail,
	}); err != nil {
		return db.CreateInvitationRow{}, fmt.Errorf("replace pending: %w", err)
	}
	row, err := q.CreateInvitation(ctx, params)
	if err != nil {
		return db.CreateInvitationRow{}, fmt.Errorf("insert: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return db.CreateInvitationRow{}, fmt.Errorf("commit: %w", err)
	}
	return row, nil
}

// RevokeInvitation really deletes an unjoined Invitation of the caller's
// Household (BOOTSTRAP.md §4 exempts invitations from soft delete), and it
// cannot be undone. One statement: zero rows is NOT_FOUND, and it is the same
// bytes for an id that is unknown, another Household's, joined or already
// revoked, so nothing confirms another Household's id or that someone joined.
// An expired row a stale list still showed is unjoined, so it is deleted and
// answers 204.
func (h *Handlers) RevokeInvitation(ctx context.Context, request api.RevokeInvitationRequestObject) (api.RevokeInvitationResponseObject, error) {
	user, ok := auth.UserFromContext(ctx)
	if !ok {
		return api.RevokeInvitation401JSONResponse{
			UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.UNAUTHORIZED},
		}, nil
	}

	n, err := h.q.RevokeInvitation(ctx, db.RevokeInvitationParams{
		ID:          request.Id,
		HouseholdID: user.HouseholdID,
	})
	if err != nil {
		slog.Error("revoke invitation", sqlite.ErrAttr(err))
		return api.RevokeInvitation500JSONResponse{
			InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
		}, nil
	}
	if n == 0 {
		return api.RevokeInvitation404JSONResponse{
			NotFoundJSONResponse: api.NotFoundJSONResponse{Code: api.NOTFOUND},
		}, nil
	}
	return api.RevokeInvitation204Response{}, nil
}

func createInternalError() api.CreateInvitationResponseObject {
	return api.CreateInvitation500JSONResponse{
		InternalErrorJSONResponse: api.InternalErrorJSONResponse{Code: api.INTERNAL},
	}
}

func wire(id uuid.UUID, email string, createdAt, expiresAt sqlite.Instant) api.Invitation {
	return api.Invitation{
		Id:           openapi_types.UUID(id),
		InvitedEmail: email,
		CreatedAt:    createdAt.Time.UTC(),
		ExpiresAt:    expiresAt.Time.UTC(),
	}
}
