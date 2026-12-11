package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// errInvitationGone is the join transaction's own answer for an Invitation
// that was not there to consume: a concurrent join, a revoke or the clock won.
// A sentinel rather than sql.ErrNoRows, so no other query's miss in the same
// transaction can be read as this one.
var errInvitationGone = errors.New("invitation no longer valid")

// invitationGone is the one answer for every dead token, byte for byte: unknown,
// expired, used and revoked are not told apart (BOOTSTRAP.md §5.1.2).
func invitationGone() api.ConflictJSONResponse {
	return api.ConflictJSONResponse{Code: api.INVITATIONNOLONGERVALID}
}

// LookupInvitation reads a live Invitation without consuming it, for the
// invitee's page to show before they set a password. Public, and provider
// neutral: it is not behind the disabled-local gate.
//
// No limiter and no hashing but SHA-256: the token is 256 random bits, and
// nothing here costs Argon2. The token arrives in a body and is never logged,
// nor is the body.
func (h *Handlers) LookupInvitation(ctx context.Context, request api.LookupInvitationRequestObject) (api.LookupInvitationResponseObject, error) {
	row, err := h.q.GetLiveInvitationByTokenHash(ctx, db.GetLiveInvitationByTokenHashParams{
		TokenHash: HashToken(request.Body.Token),
		Now:       sqlite.Instant{Time: h.now(), Valid: true},
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return api.LookupInvitation409JSONResponse{ConflictJSONResponse: invitationGone()}, nil
	case err != nil:
		logQueryError("lookup invitation", err)
		return internalError[api.LookupInvitationResponseObject]()
	}
	return api.LookupInvitation200JSONResponse{
		HouseholdDisplayName:   row.HouseholdDisplayName,
		InviterUserDisplayName: row.InviterUserDisplayName,
		InvitedEmail:           row.InvitedEmail,
	}, nil
}

// LocalJoin consumes an Invitation, creates the User and its credential, and
// signs the person in, in one request (BOOTSTRAP.md §5.1.2). No handshake is
// opened and no Household or Pocket is created: the account exists outside the
// onboarding gate, in the Household and under the address the Invitation names.
//
// The order is the contract's, and the point of it is cost and disclosure: the
// token is checked first, so a dead one is answered with nothing hashed and
// nothing recorded; the password policy and the name rule are cheap and run
// before the throttle; the throttle is read before the EMAIL_TAKEN lookup, so a
// throttled address learns nothing; and only then the Argon2 permit, register's
// discipline copied, because a join hashes on unauthenticated input and shares
// registration's per-IP key for the same reason.
func (h *Handlers) LocalJoin(ctx context.Context, request api.LocalJoinRequestObject) (api.LocalJoinResponseObject, error) {
	body := request.Body

	// Advisory: the consume in the transaction decides.
	invitation, err := h.q.GetLiveInvitationByTokenHash(ctx, db.GetLiveInvitationByTokenHashParams{
		TokenHash: HashToken(body.Token),
		Now:       sqlite.Instant{Time: h.now(), Valid: true},
	})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return api.LocalJoin409JSONResponse{ConflictJSONResponse: invitationGone()}, nil
	case err != nil:
		logQueryError("join: check invitation", err)
		return internalError[api.LocalJoinResponseObject]()
	}

	if err := ValidatePasswordPolicy(body.Password); err != nil {
		return api.LocalJoin400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{
				Code: api.WEAKPASSWORD,
				Args: &map[string]interface{}{"reason": weakPasswordReason(err)},
			},
		}, nil
	}

	// The same rule, field and function as registration's and PATCH /me's, but
	// with no default: a blank name is the person's to fix, not the address's
	// local part to stand in for.
	userDisplayName, rule := CheckUserDisplayName(body.UserDisplayName)
	if rule != "" {
		return api.LocalJoin400JSONResponse{
			BadRequestJSONResponse: api.BadRequestJSONResponse{
				Code: api.VALIDATION,
				Args: &map[string]interface{}{"field": "user_display_name", "rule": rule},
			},
		}, nil
	}
	locale := resolveLocale(body.Locale)

	keys := registerBackoffKeys(ctx)
	budget, hasBudget := handlerBudget(ctx)

	if refused, err := h.joinThrottled(ctx, keys, h.now()); err != nil || refused != nil {
		return joinThrottledOrInternal(refused, err), nil
	}

	held, err := h.q.LiveUserHoldsEmail(ctx, invitation.InvitedEmail)
	switch {
	case err != nil:
		logQueryError("join: look up email", err)
		return internalError[api.LocalJoinResponseObject]()
	case held:
		return api.LocalJoin409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.EMAILTAKEN},
		}, nil
	}

	if err := acquireArgonPermit(ctx); err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Warn("join: client left while waiting for an argon2 permit", sqlite.ErrAttr(err))
		} else {
			slog.Error("join: wait for argon2 permit", sqlite.ErrAttr(err))
		}
		return internalError[api.LocalJoinResponseObject]()
	}
	releasePermit := sync.OnceFunc(releaseArgonPermit)
	defer releasePermit()

	// A join that got its permit finishes, whatever the wait cost it, for the
	// reason login's and registration's do (#33). It also carries the
	// transaction below: a person who commits gets an account even if their
	// client has gone.
	ctx, cancel := afterPermit(ctx, budget, hasBudget)
	defer cancel()

	// Read again under the permit: a burst from one address all passed the
	// first read before any of them had been recorded. The clock is read again
	// for it: the wait for the permit has passed.
	if refused, err := h.joinThrottled(ctx, keys, h.now()); err != nil || refused != nil {
		return joinThrottledOrInternal(refused, err), nil
	}

	hash, err := hashHoldingPermit(body.Password)
	if err != nil {
		slog.Error("join: hash password", sqlite.ErrAttr(err))
		return internalError[api.LocalJoinResponseObject]()
	}
	// Read once more, after the hash, and shared by everything below: the
	// failure's window, the sweep, the consume (an Invitation that lapsed while
	// the hash ran is not consumed), the account and the session.
	now := h.now()
	h.recordFailure(ctx, keys, now)
	releasePermit()
	h.sweepLoginAttempts(ctx, now)

	userID, err := h.join(ctx, body.Token, userDisplayName, locale, hash, now)
	switch {
	case errors.Is(err, errInvitationGone):
		return api.LocalJoin409JSONResponse{ConflictJSONResponse: invitationGone()}, nil
	case isEmailTaken(err):
		// Taken between the check above and the insert. The transaction rolled
		// back, the consume with it, so the Invitation is still pending.
		return api.LocalJoin409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.EMAILTAKEN},
		}, nil
	case err != nil:
		slog.Error("join: create account", sqlite.ErrAttr(err))
		return internalError[api.LocalJoinResponseObject]()
	}

	// Only after the commit: a session issued inside the transaction would
	// outlive its rollback.
	cookie, err := h.issueSession(ctx, h.q, userID, userAgentFrom(ctx), now)
	if err != nil {
		// The account exists and the Invitation is spent, so there is nothing to
		// retry here: the person signs in with the password they just chose.
		slog.Error("join: issue session", sqlite.ErrAttr(err))
		return internalError[api.LocalJoinResponseObject]()
	}
	setCookie := cookie.String()
	return api.LocalJoin204Response{
		Headers: api.LocalJoin204ResponseHeaders{SetCookie: &setCookie},
	}, nil
}

// join is the whole account in one transaction and returns the new User's id.
// errInvitationGone means the Invitation was not there to consume. The User's
// Household and address are the consumed row's, and nothing else's: the request
// supplied neither. The id is server-minted (BOOTSTRAP.md §4).
//
// The consume comes first, and the whole join is one write transaction, so a
// revoke or a replace-on-create that reaches the row second runs after it (the
// one connection runs transactions one after the other; BEGIN IMMEDIATE orders
// them against a second process), then finds it consumed (and deletes nothing) or gone (and the consume
// finds zero rows).
func (h *Handlers) join(ctx context.Context, token, userDisplayName, locale, passwordHash string, now time.Time) (uuid.UUID, error) {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Every other return rolls back, the consume
	// included, so a failed join leaves the Invitation pending.
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	at := sqlite.Instant{Time: now, Valid: true}
	consumed, err := q.ConsumeInvitationByTokenHash(ctx, db.ConsumeInvitationByTokenHashParams{
		TokenHash: HashToken(token),
		Now:       at,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return uuid.UUID{}, errInvitationGone
	}
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("consume invitation: %w", err)
	}

	// The address is checked here, in the transaction, where nothing can take it
	// before the insert. Taken since the invitation was made (the rollback puts
	// accepted_at back), it is EMAIL_TAKEN.
	held, err := q.LiveUserHoldsEmail(ctx, consumed.InvitedEmail)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("check email: %w", err)
	}
	if held {
		return uuid.UUID{}, errEmailTaken
	}

	userID, err := NewUUIDv7()
	if err != nil {
		return uuid.UUID{}, err
	}
	if _, err := q.CreateUser(ctx, db.CreateUserParams{
		ID:              userID,
		HouseholdID:     consumed.HouseholdID,
		Email:           consumed.InvitedEmail,
		UserDisplayName: userDisplayName,
		Locale:          locale,
		Now:             at,
	}); err != nil {
		return uuid.UUID{}, fmt.Errorf("create user: %w", err)
	}
	// A plain insert, never an upsert: a join never overwrites a credential.
	if err := q.CreateCredential(ctx, db.CreateCredentialParams{UserID: userID, PasswordHash: passwordHash, Now: at}); err != nil {
		return uuid.UUID{}, fmt.Errorf("create credential: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return uuid.UUID{}, fmt.Errorf("commit: %w", err)
	}
	return userID, nil
}

// joinThrottled answers 429 while registration's per-IP key is inside its
// window. A read failure comes back as err.
func (h *Handlers) joinThrottled(ctx context.Context, keys []string, now time.Time) (*api.LocalJoin429JSONResponse, error) {
	wait, err := h.backoffRemaining(ctx, keys, now)
	if err != nil {
		return nil, fmt.Errorf("read backoff: %w", err)
	}
	if wait <= 0 {
		return nil, nil
	}
	retryAfter := retryAfterSeconds(wait)
	return &api.LocalJoin429JSONResponse{
		TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
			Body:    api.Error{Code: api.TOOMANYATTEMPTS},
			Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
		},
	}, nil
}

func joinThrottledOrInternal(refused *api.LocalJoin429JSONResponse, err error) api.LocalJoinResponseObject {
	if err != nil {
		logQueryError("join", err)
		resp, _ := internalError[api.LocalJoinResponseObject]()
		return resp
	}
	return *refused
}
