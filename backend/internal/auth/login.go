package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
)

// dummyHash is verified against when no credential exists, so a request for an
// unknown address costs the same Argon2id work as a real one. Without it,
// response time answers "does this account exist?" regardless of what the
// status code says. Generated once at startup from a value nobody knows.
var dummyHash = func() string {
	// Package init: no request to carry a deadline, nothing yet holding a permit.
	h, err := HashPassword(context.Background(), "this password matches nothing, by construction")
	if err != nil {
		// Only reachable if crypto/rand fails, in which case nothing about this
		// process is trustworthy.
		panic("auth: cannot build dummy hash: " + err.Error())
	}
	return h
}()

// LocalLogin exchanges email and password for a session.
//
// Every failure mode — unknown email, a User holding no credential, a wrong
// password — returns one INVALID_CREDENTIALS, the comparison is constant time,
// and a request for an address with no account still pays the full hashing
// cost. All three, not two of three: any one missing re-opens enumeration.
func (h *Handlers) LocalLogin(ctx context.Context, request api.LocalLoginRequestObject) (api.LocalLoginResponseObject, error) {
	email := NormalizeEmail(request.Body.Email)
	password := request.Body.Password

	keys := backoffKeys(ctx, email)
	budget, hasBudget := handlerBudget(ctx)

	// Read once before queueing, so a throttled caller is answered without
	// waiting for a permit. checkPassword reads it again under the permit.
	if refused := h.throttled(ctx, keys, h.now()); refused != nil {
		return refused, nil
	}

	user, phc, err := h.resolve(ctx, email)
	if err != nil {
		// An outage is not a statement about this account's credentials (#23):
		// not a 401, and no backoff failure the account did nothing to earn.
		logQueryError("login: resolve credential", err)
		return internalError[api.LocalLoginResponseObject]()
	}

	if err := acquireArgonPermit(ctx); err != nil {
		// ctx ended while queued for an Argon2 permit (#33): the handler
		// timeout passed, or the client went away. The password was never
		// checked, so this is neither INVALID_CREDENTIALS nor a failure for the
		// backoff to count. A client leaving is no fault of the server's, and
		// a stream of dropped connections must not become a stream of errors.
		if errors.Is(err, context.Canceled) {
			slog.Warn("login: client left while waiting for an argon2 permit", sqlite.ErrAttr(err))
		} else {
			slog.Error("login: wait for argon2 permit", sqlite.ErrAttr(err))
		}
		return internalError[api.LocalLoginResponseObject]()
	}
	// Deferred here, beside the acquire, so no return between the two can keep
	// the permit: four kept would stall every login. Released early below, once
	// checkPassword is done with it.
	releasePermit := sync.OnceFunc(releaseArgonPermit)
	defer releasePermit()

	// A login that got its permit finishes, whatever the wait cost it. Queued
	// behind a flood, a login reaches the head just before its deadline, and
	// on the request's own ctx the hash would run past it and the failure
	// write then fail: a checked guess answered 401 with nothing recorded, the
	// backoff never growing (#33). From here on it has the handler timeout
	// again.
	ctx, cancel := afterPermit(ctx, budget, hasBudget)
	defer cancel()

	refused, ok := h.checkPassword(ctx, keys, password, phc)
	releasePermit()
	if refused != nil {
		return refused, nil
	}
	// The clock is read again here, not carried from the top: the permit's wait
	// and the hash have passed since, and a failure's window starts when it is
	// known (checkPassword read it at the same point to write it). Everything
	// from here to the session shares this one instant.
	now := h.now()
	if !ok {
		// A failure was just recorded; sweep outside the Argon2 permit.
		h.sweepLoginAttempts(ctx, now)
		return invalidCredentials()
	}

	if err := h.q.ClearLoginAttempts(ctx, keys); err != nil {
		// The login succeeded; a stale backoff row is a nuisance, not a reason
		// to refuse the session.
		slog.Warn("login: clear attempts", sqlite.ErrAttr(err))
	}

	cookie, err := h.issueSession(ctx, h.q, user.ID, userAgentFrom(ctx), now)
	if err != nil {
		slog.Error("login: issue session", sqlite.ErrAttr(err))
		return internalError[api.LocalLoginResponseObject]()
	}

	// The contract declares Set-Cookie on this 204, so the generated response
	// carries it and the handler never touches a ResponseWriter.
	setCookie := cookie.String()
	return api.LocalLogin204Response{
		Headers: api.LocalLogin204ResponseHeaders{SetCookie: &setCookie},
	}, nil
}

// throttled answers 429 while a backoff key is inside its window, or 500 if
// the backoff cannot be read; nil lets the login go ahead.
func (h *Handlers) throttled(ctx context.Context, keys []string, now time.Time) api.LocalLoginResponseObject {
	wait, err := h.backoffRemaining(ctx, keys, now)
	if err != nil {
		logQueryError("login: read backoff", err)
		resp, _ := internalError[api.LocalLoginResponseObject]()
		return resp
	}
	if wait <= 0 {
		return nil
	}
	retryAfter := retryAfterSeconds(wait)
	return api.LocalLogin429JSONResponse{
		TooManyRequestsJSONResponse: api.TooManyRequestsJSONResponse{
			Body:    api.Error{Code: api.TOOMANYATTEMPTS},
			Headers: api.TooManyRequestsResponseHeaders{RetryAfter: &retryAfter},
		},
	}
}

// retryAfterSeconds is the Retry-After for a backoff window with wait left.
// Rounded up: a Retry-After of 0 invites an immediate retry that is still
// inside the window.
func retryAfterSeconds(wait time.Duration) int {
	return int(wait.Seconds()) + 1
}

// logQueryError logs a failed query at Warn when the client went away, as the
// permit wait does, since a stream of dropped connections must not read as a
// stream of errors (#33). Only a query on the request's own ctx can see that:
// login's before the permit, SessionMiddleware's, GetMe's and Logout's. The
// backoff read under the permit runs detached (afterPermit), so it always
// logs Error.
func logQueryError(msg string, err error) {
	if errors.Is(err, context.Canceled) {
		slog.Warn(msg, sqlite.ErrAttr(err))
		return
	}
	slog.Error(msg, sqlite.ErrAttr(err))
}

// resolve finds the hash to check the password against, and the User it
// belongs to. With no credential it answers the dummy hash and no User, so an
// unknown or dormant address costs the same work as a real one.
//
// Only sql.ErrNoRows means no credential. Any other error is an outage and is
// returned, so the caller answers 500 rather than a 401 about this account.
func (h *Handlers) resolve(ctx context.Context, email string) (db.User, string, error) {
	user, err := h.q.GetUserByEmail(ctx, email)
	if errors.Is(err, sql.ErrNoRows) {
		return db.User{}, dummyHash, nil
	}
	if err != nil {
		return db.User{}, "", fmt.Errorf("look up user: %w", err)
	}

	cred, err := h.q.GetCredentialByUserID(ctx, user.ID)
	if errors.Is(err, sql.ErrNoRows) {
		// A dormant User — one with no credential row (a Google-only identity,
		// later; a join always sets a password). Same cost, same answer.
		return db.User{}, dummyHash, nil
	}
	if err != nil {
		return db.User{}, "", fmt.Errorf("look up credential: %w", err)
	}
	return user, cred.PasswordHash, nil
}

// checkPassword runs under the caller's Argon2 permit, from a second backoff
// read until any failure is recorded; the caller gives the permit back once it
// returns. The first read, before the queue, sees none of the failures of the logins queued
// alongside it: a burst on one account all passed it, all queued, and all had
// their passwords checked, the backoff never applying (#33). Read under the
// permit instead, and written before the permit passes on, one caller's
// failure throttles the next. At most the cap's worth of callers are checked
// at once, so a burst gets that many guesses, not the whole queue.
func (h *Handlers) checkPassword(ctx context.Context, keys []string, password, phc string) (refused api.LocalLoginResponseObject, ok bool) {
	if refused := h.throttled(ctx, keys, h.now()); refused != nil {
		return refused, false
	}
	if !verifyHoldingPermit(password, phc) {
		h.recordFailure(ctx, keys, h.now())
		return nil, false
	}
	return nil, true
}

// handlerBudget is how long the handler was given: the time left on ctx's
// deadline, read before anything has spent it.
func handlerBudget(ctx context.Context) (time.Duration, bool) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0, false
	}
	return time.Until(deadline), true
}

// afterPermit detaches ctx from the request's cancellation and deadline, and
// bounds it by budget again, counted from now. Without a budget, the request
// had no deadline either, and neither does this.
func afterPermit(ctx context.Context, budget time.Duration, hasBudget bool) (context.Context, context.CancelFunc) {
	ctx = context.WithoutCancel(ctx)
	if !hasBudget {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, budget)
}

// backoffRemaining is how long the longest window among keys still has to run
// at now: the latest backoff_until (query: GetLoginBackoff) less now, or zero
// when there is none or it is not after now. Both ends are Go's clock: the
// window was written from it and is measured against it, here, in one place
// (ADR 0006 R2; this is the boundary #25 once had to move into SQL, when the
// database had a clock of its own).
func (h *Handlers) backoffRemaining(ctx context.Context, keys []string, now time.Time) (time.Duration, error) {
	until, err := h.q.GetLoginBackoff(ctx, keys)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	if !until.Valid {
		return 0, nil
	}
	return max(until.Time.Sub(now), 0), nil
}

// loginRetentionMultiple is how many LOGIN_MAX_BACKOFFs the backoff of an
// email:, ip: or register-ip: key must have been over for before its row is
// forgotten (BOOTSTRAP.md §5.1.1, #110): a failure after that gap is failure 1
// again, and a sweep may delete the row. Two, so a caller who waits out the
// longest window and then returns within one more of them is still counted, and
// one who stays away for longer is not. A fixed constant, not a §12 variable;
// contract/testdata/login_backoff.json pins it, and a change to it changes that
// fixture in the same commit.
const loginRetentionMultiple = 2

// currentPasswordRetention is the same gap for a current-password: key, a fixed
// constant pinned by the same fixture (#448). With the shorter one, whoever
// holds a copied session could pause until the count was forgotten and start
// again at the first window, several times the tries a day the cap allows. The
// other keys keep the shorter one because anyone can type another person's
// address at sign-in: a day's memory there would let a stranger's wrong try
// lengthen the owner's next wait. This check needs a signed-in session.
const currentPasswordRetention = 24 * time.Hour

// loginRetention is how long key's backoff must have been over for the count
// and the sweep to forget it. Where LOGIN_MAX_BACKOFF is set so high that the
// other keys are kept longer than a day, a current-password: key is kept as long
// as they are: it is never forgotten sooner.
func loginRetention(key string, maxBackoff time.Duration) time.Duration {
	retention := loginRetentionMultiple * maxBackoff
	if strings.HasPrefix(key, currentPasswordKeyPrefix) {
		return max(currentPasswordRetention, retention)
	}
	return retention
}

// loginSweepBatch bounds one sweep (queries/auth.sql, SweepLoginAttempts). A
// backlog drains across failures, a few at a time, instead of one request
// holding a long delete.
const loginSweepBatch = 100

// recordFailure writes every key's row independently: email: and ip: are two
// separate rate limiters, so one failing to write (a transient DB error) must
// not stop the other from being recorded — that is exactly when the per-IP
// limiter matters most. Logs and continues rather than returning on the first
// error (#32 item 3). Registration records its attempts here too, under its
// own key (register.go).
//
// The keys written here are not left to the sweep: recordLoginFailure restarts a
// stale row's count itself (backoff.go). The sweep of OTHER rows is
// sweepLoginAttempts, which every caller runs after it has given the Argon2
// permit back, so a delete never lengthens the permit's window.
func (h *Handlers) recordFailure(ctx context.Context, keys []string, now time.Time) {
	for _, key := range keys {
		if err := h.recordLoginFailure(ctx, key, now); err != nil {
			slog.Error("record backoff failure", "key", key, sqlite.ErrAttr(err))
		}
	}
}

// sweepLoginAttempts deletes the rows, of any key kind, whose backoff ended
// more than their kind's retention before now (BOOTSTRAP.md §5.1.1, #110).
// Opportunistic on the write path, after a failure was recorded and the Argon2
// permit released.
func (h *Handlers) sweepLoginAttempts(ctx context.Context, now time.Time) {
	if _, err := h.q.SweepLoginAttempts(ctx, db.SweepLoginAttemptsParams{
		// "" is a key of no particular kind: every kind but current-password:.
		Cutoff:                sqlite.Instant{Time: now.Add(-loginRetention("", h.maxBackoff)), Valid: true},
		CurrentPasswordCutoff: sqlite.Instant{Time: now.Add(-loginRetention(currentPasswordKeyPrefix, h.maxBackoff)), Valid: true},
		CurrentPasswordPrefix: currentPasswordKeyPrefix,
		Batch:                 loginSweepBatch,
	}); err != nil {
		// A stale row left behind costs nothing but space, and the next failure
		// sweeps again.
		slog.Warn("sweep login attempts", sqlite.ErrAttr(err))
	}
}

// backoffKeys rate-limits per IP and per email together: per-IP alone lets one
// attacker spread across addresses, per-email alone lets anyone lock out a
// known address. The pair is checked in a single read. An IPv6 client is keyed
// by its /64 (ipKeyPart).
func backoffKeys(ctx context.Context, email string) []string {
	keys := []string{LoginEmailKey(email)}
	if ip := clientIPFrom(ctx); ip != "" {
		keys = append(keys, "ip:"+ipKeyPart(ip))
	}
	return keys
}

// LoginEmailKey is the per-address backoff key login writes for email, which
// the caller has normalised (NormalizeEmail). Exported so that `afloat
// reset-password` clears exactly the key login wrote.
func LoginEmailKey(email string) string {
	return "email:" + email
}

// NormalizeEmail lower-cases and trims so the lookup matches the same
// expression the unique index uses. Exported because an Invitation stores its
// address the same way.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func invalidCredentials() (api.LocalLoginResponseObject, error) {
	return api.LocalLogin401JSONResponse{
		UnauthorizedJSONResponse: api.UnauthorizedJSONResponse{Code: api.INVALIDCREDENTIALS},
	}, nil
}
