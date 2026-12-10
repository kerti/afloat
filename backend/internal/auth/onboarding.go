package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// OnboardingCookieName carries the opaque handshake token through the gate. Its
// own name, not the session's: holding a handshake is not holding a session.
const OnboardingCookieName = "afloat_onboarding"

// onboardingHandshakeTTL is how long a registered but uncommitted credential
// may sit at the gate before the person must register again. Fixed by ruling,
// not an operator knob.
const onboardingHandshakeTTL = 15 * time.Minute

// errEmailTaken is the one refusal a founding or a join can meet that is not a
// bug: the address registered, or invited, earlier has since been taken by a
// live User. It is decided by a read inside the write transaction, before the
// insert (the one writer makes that read race-free), and users_email_idx is the
// backstop: a unique violation that gets past it is a 500 with its extended
// code logged, never a guessed EMAIL_TAKEN (docs/adr/go/0006).
var errEmailTaken = errors.New("email taken")

func (h *Handlers) onboardingCookie(token string, expires time.Time) *http.Cookie {
	return &http.Cookie{
		Name:  OnboardingCookieName,
		Value: token,
		Path:  "/",
		// Host-only, like the session cookie (BOOTSTRAP.md §5): no Domain.
		Expires:  expires,
		MaxAge:   int(math.Ceil(onboardingHandshakeTTL.Seconds())),
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearedOnboardingCookie expires the client's copy, as ClearedSessionCookie
// does, Expires as well as Max-Age=0 so a client that ignores one still drops
// it.
func (h *Handlers) ClearedOnboardingCookie() *http.Cookie {
	return &http.Cookie{
		Name:     OnboardingCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

// handshakeLookup is what the presented handshake cookie resolved to.
type handshakeLookup struct {
	row db.OnboardingHandshake
	// live is false for no cookie, an unknown token and an expired one alike:
	// the three are one answer, as they are for a session.
	live bool
	// presented is true when a cookie was sent, so a dead one is cleared and an
	// absent one is not given a Set-Cookie it never needed.
	presented bool
}

// lookupHandshake resolves the presented cookie. Only sql.ErrNoRows means the
// handshake is dead; any other failure is an outage and is returned, so the
// caller answers 500 and leaves the cookie alone (#27's rule for sessions).
func (h *Handlers) lookupHandshake(ctx context.Context, now time.Time) (handshakeLookup, error) {
	token := onboardingTokenFrom(ctx)
	if token == "" {
		return handshakeLookup{}, nil
	}
	row, err := h.q.GetLiveOnboardingHandshake(ctx, db.GetLiveOnboardingHandshakeParams{
		ID:  HashToken(token),
		Now: sqlite.Instant{Time: now, Valid: true},
	})
	if errors.Is(err, sql.ErrNoRows) {
		return handshakeLookup{presented: true}, nil
	}
	if err != nil {
		return handshakeLookup{}, fmt.Errorf("look up handshake: %w", err)
	}
	return handshakeLookup{row: row, live: true, presented: true}, nil
}

// onboardingUnauthorized is the 401 for a dead handshake. It clears a stale
// cookie and says nothing else: no expiry, no reason.
func (h *Handlers) onboardingUnauthorized(presented bool) api.OnboardingUnauthorizedJSONResponse {
	resp := api.OnboardingUnauthorizedJSONResponse{Body: api.Error{Code: api.UNAUTHORIZED}}
	if presented {
		cleared := h.ClearedOnboardingCookie().String()
		resp.Headers.SetCookie = &cleared
	}
	return resp
}

// GetOnboardingOptions is what the gate offers the holder of a handshake. The
// handshake cookie is the credential; no session is involved.
func (h *Handlers) GetOnboardingOptions(ctx context.Context, _ api.GetOnboardingOptionsRequestObject) (api.GetOnboardingOptionsResponseObject, error) {
	hs, err := h.lookupHandshake(ctx, h.now())
	if err != nil {
		logQueryError("onboarding options", err)
		return internalError[api.GetOnboardingOptionsResponseObject]()
	}
	if !hs.live {
		return api.GetOnboardingOptions401JSONResponse{
			OnboardingUnauthorizedJSONResponse: h.onboardingUnauthorized(hs.presented),
		}, nil
	}
	return api.GetOnboardingOptions200JSONResponse{
		Email:           hs.row.Email,
		UserDisplayName: hs.row.UserDisplayName,
		// What the client shows; the server enforces it at register and at the commit.
		FoundingOpen: !h.foundingDisabled,
	}, nil
}

// CommitOnboardingChoice founds the Household the handshake's holder chose to
// found, with its first Pocket (#140 R2: a Household always has one). Refusals
// that need no claim (a dead handshake, a body that is not a found choice,
// founding disabled, a bad name) are answered without spending the handshake,
// so a typo in a name costs the person nothing.
//
// The commit is one transaction: claim the handshake with DELETE ... RETURNING,
// insert the Household, the User, the credential and the Pocket, commit; only
// then issue the session. Balances runs these as separate statements with no transaction,
// so a double submit there leaves an orphan Household. Here two concurrent
// commits on one handshake serialise on its row: the second finds it gone and
// answers 401, and nothing of it was written.
func (h *Handlers) CommitOnboardingChoice(ctx context.Context, request api.CommitOnboardingChoiceRequestObject) (api.CommitOnboardingChoiceResponseObject, error) {
	budget, hasBudget := handlerBudget(ctx)
	body := request.Body

	// The request's one clock: the lookup, the claim, every row the founding
	// writes and the session are all measured and stamped by it (ADR 0006 R2).
	now := h.now()
	hs, err := h.lookupHandshake(ctx, now)
	if err != nil {
		logQueryError("onboarding choice", err)
		return internalError[api.CommitOnboardingChoiceResponseObject]()
	}
	if !hs.live {
		return api.CommitOnboardingChoice401JSONResponse{
			OnboardingUnauthorizedJSONResponse: h.onboardingUnauthorized(hs.presented),
		}, nil
	}

	if !body.Found {
		// Not a found choice. An invited person never reaches the gate: they join
		// by POST /auth/local/join (BOOTSTRAP.md §5.1.2).
		return invalidChoiceField("found", "required"), nil
	}
	if h.foundingDisabled {
		return api.CommitOnboardingChoice403JSONResponse{
			ForbiddenJSONResponse: api.ForbiddenJSONResponse{Code: api.FOUNDINGDISABLED},
		}, nil
	}
	householdName, rule := CheckHouseholdDisplayName(body.HouseholdDisplayName)
	if rule != "" {
		return invalidChoiceField("household_display_name", rule), nil
	}

	pocketName, rule := CheckPocketDisplayName(body.PocketDisplayName)
	if rule != "" {
		return invalidChoiceField("pocket_display_name", rule), nil
	}

	// A person who commits gets an account even if their client then goes away:
	// the commit must not be a coin flip between "created" and "rolled back"
	// that the client never learns the outcome of. Detached from the request's
	// cancellation, bounded by the handler timeout again, as login's tail is
	// (#33).
	ctx, cancel := afterPermit(ctx, budget, hasBudget)
	defer cancel()

	userID, err := h.found(ctx, onboardingTokenFrom(ctx), householdName, pocketName, now)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// Claimed by a concurrent commit, or expired since the read above.
		return api.CommitOnboardingChoice401JSONResponse{
			OnboardingUnauthorizedJSONResponse: h.onboardingUnauthorized(true),
		}, nil
	case isEmailTaken(err):
		// Taken between register and commit. The transaction rolled back, so
		// nothing was created.
		return api.CommitOnboardingChoice409JSONResponse{
			ConflictJSONResponse: api.ConflictJSONResponse{Code: api.EMAILTAKEN},
		}, nil
	case err != nil:
		logQueryError("onboarding choice: found household", err)
		return internalError[api.CommitOnboardingChoiceResponseObject]()
	}

	token, expiresAt, err := h.createSessionWith(ctx, h.q, userID, userAgentFrom(ctx), now)
	if err != nil {
		// The account exists and the handshake is spent, so there is nothing to
		// retry here: the person signs in with the password they just chose.
		slog.Error("onboarding choice: issue session", sqlite.ErrAttr(err))
		return internalError[api.CommitOnboardingChoiceResponseObject]()
	}
	return commitSucceeded{h: h, token: token, expires: expiresAt, now: now}, nil
}

// found runs the whole commit in one transaction and returns the new User's id.
// sql.ErrNoRows means the handshake was not there to claim. The Household, the
// User and the first Pocket all take server-minted ids: the founding exception
// to client-generated keys (BOOTSTRAP.md §4).
func (h *Handlers) found(ctx context.Context, token, householdName, pocketName string, now time.Time) (uuid.UUID, error) {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Every other return rolls back, the claim included,
	// so a failed founding leaves the handshake as it found it.
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	at := sqlite.Instant{Time: now, Valid: true}
	hs, err := q.ClaimOnboardingHandshake(ctx, db.ClaimOnboardingHandshakeParams{ID: HashToken(token), Now: at})
	if err != nil {
		return uuid.UUID{}, err
	}

	householdID, err := NewUUIDv7()
	if err != nil {
		return uuid.UUID{}, err
	}
	userID, err := NewUUIDv7()
	if err != nil {
		return uuid.UUID{}, err
	}
	pocketID, err := NewUUIDv7()
	if err != nil {
		return uuid.UUID{}, err
	}

	held, err := q.LiveUserHoldsEmail(ctx, hs.Email)
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("check email: %w", err)
	}
	if held {
		return uuid.UUID{}, errEmailTaken
	}

	if _, err := q.CreateHousehold(ctx, db.CreateHouseholdParams{ID: householdID, HouseholdDisplayName: householdName, Now: at}); err != nil {
		return uuid.UUID{}, fmt.Errorf("create household: %w", err)
	}
	if _, err := q.CreateUser(ctx, db.CreateUserParams{
		ID:              userID,
		HouseholdID:     householdID,
		Email:           hs.Email,
		UserDisplayName: hs.UserDisplayName,
		Locale:          hs.Locale,
		Now:             at,
	}); err != nil {
		return uuid.UUID{}, fmt.Errorf("create user: %w", err)
	}
	// Nullable for a Google handshake, which has no password to carry over.
	if hs.PasswordHash != nil {
		if err := q.CreateCredential(ctx, db.CreateCredentialParams{UserID: userID, PasswordHash: *hs.PasswordHash, Now: at}); err != nil {
			return uuid.UUID{}, fmt.Errorf("create credential: %w", err)
		}
	}

	// Active, the column's default. A fresh Household holds no other Pocket, so
	// neither the id nor the name can already be held; ErrNoRows here (ON
	// CONFLICT DO NOTHING) would be a duplicate UUIDv7 and is a failure. %v, not
	// %w: found's caller reads sql.ErrNoRows as "the handshake was not there".
	if _, err := q.CreatePocket(ctx, db.CreatePocketParams{
		ID:                pocketID,
		HouseholdID:       householdID,
		PocketDisplayName: pocketName,
		Now:               at,
	}); err != nil {
		return uuid.UUID{}, sqlite.Opaque("create pocket", err)
	}

	if err := tx.Commit(); err != nil {
		return uuid.UUID{}, fmt.Errorf("commit: %w", err)
	}
	return userID, nil
}

// isEmailTaken reports the one refusal a founding, a join or an address change
// can meet that is not a bug: the address has since been taken.
func isEmailTaken(err error) bool {
	return errors.Is(err, errEmailTaken)
}

// NewUUIDv7 mints a primary key. Founding and joining are online auth flows,
// and an Invitation is created in one, so the server generates these where a
// domain POST takes the client's (BOOTSTRAP.md §4).
func NewUUIDv7() (uuid.UUID, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("generate uuid: %w", err)
	}
	return id, nil
}

func invalidChoiceField(field, rule string) api.CommitOnboardingChoiceResponseObject {
	return api.CommitOnboardingChoice400JSONResponse{
		BadRequestJSONResponse: api.BadRequestJSONResponse{
			Code: api.VALIDATION,
			Args: &map[string]interface{}{"field": field, "rule": rule},
		},
	}
}

// commitSucceeded is the commit's 204: the session cookie, then the handshake
// cookie expired. Not the generated CommitOnboardingChoice204Response, because
// OpenAPI 3.0 describes one value per response header and the generated code
// writes it with Header().Set, so a second Set-Cookie line would replace the
// first. It satisfies the generated response interface, so the handler still
// cannot return a status the contract does not declare.
//
// Both cookies are built here, where they are written, rather than carried in
// as *http.Cookie fields: CodeQL cannot follow a cookie through a struct field
// into this interface method, and flagged HttpOnly and Secure as unset (#109).
type commitSucceeded struct {
	h       *Handlers
	token   string
	expires time.Time
	// now is the instant the expiry was computed from, so Max-Age is measured
	// by the same clock.
	now time.Time
}

func (r commitSucceeded) VisitCommitOnboardingChoiceResponse(w http.ResponseWriter) error {
	http.SetCookie(w, r.h.sessionCookie(r.token, r.expires, r.now))
	http.SetCookie(w, r.h.ClearedOnboardingCookie())
	w.WriteHeader(http.StatusNoContent)
	return nil
}
