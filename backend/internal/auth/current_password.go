package auth

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/google/uuid"
)

// The two operations that need the current password, a password change and an
// email change, prove it through one function and one backoff key, so the two
// routes cannot double the guesses a stolen session gets.

// currentPasswordKeys is the backoff key for a User's current-password
// guesses (BOOTSTRAP.md §5.1). It is keyed on the User, not on the address or
// the IP, and the reasons are the point:
//
//   - login's email: key would let a stolen session throttle the owner's
//     sign-in, and the owner's own typos here would throttle sign-in on every
//     device;
//   - an ip: component would add nothing: the guesser is already inside a
//     session, and the User is the thing being guarded.
//
// It adds at most one login_attempts row per User and success clears it. Short
// of that it is forgotten only after a day without a wrong try
// (currentPasswordRetention, #448).
func currentPasswordKeys(userID uuid.UUID) []string {
	return []string{CurrentPasswordKey(userID)}
}

// CurrentPasswordKey is the one key currentPasswordKeys names. Exported so
// that `afloat reset-password` clears exactly the key these operations write,
// and a change of its format moves both.
func CurrentPasswordKey(userID uuid.UUID) string {
	return currentPasswordKeyPrefix + userID.String()
}

// currentPasswordKeyPrefix is what tells this kind's rows from the others', for
// the retention (loginRetention) and the sweep.
const currentPasswordKeyPrefix = "current-password:"

type refusalKind int

// The zero refusal is no refusal: the current password verified.
const (
	// refusedThrottled: inside the backoff window; refusal.retryAfter is set.
	refusedThrottled refusalKind = iota + 1
	// refusedWrong: the password did not verify, or there was nothing to verify
	// it against. One answer for both, as login's.
	refusedWrong
	// refusedInternal: a failure that says nothing about the password. Already
	// logged, and nothing was recorded against the key.
	refusedInternal
)

type refusal struct {
	kind       refusalKind
	retryAfter int
}

// passwordProof is a verified current password, and what the caller needs to
// carry on from it: the Argon2 permit, still held so the new password can be
// hashed under it, the User's turn, which goes with the permit, and a context
// detached from the request.
type passwordProof struct {
	h *Handlers
	// ctx is detached from the request's cancellation and bounded by the
	// handler timeout again, counted from the permit (afterPermit). Everything
	// after the verify runs on it: a caller whose password checked out gets its
	// write, whether or not their client has gone (#33).
	ctx context.Context
	// hash is the stored hash the password verified against, which a password
	// change compare-and-swaps on.
	hash string
	keys []string

	releasePermit func()
	cancel        context.CancelFunc
}

// release gives the Argon2 permit and the User's turn back. Safe to call more
// than once.
func (p *passwordProof) release() { p.releasePermit() }

// close gives back everything the proof holds, and is deferred by the caller.
func (p *passwordProof) close() {
	p.releasePermit()
	p.cancel()
}

// clear forgets the User's failed guesses. A stale row is a nuisance, not a
// reason to refuse a request that has already proved the password.
func (p *passwordProof) clear() {
	if err := p.h.q.ClearLoginAttempts(p.ctx, p.keys); err != nil {
		slog.Warn("current password: clear attempts", sqlite.ErrAttr(err))
	}
}

// proveCurrentPassword runs the shared steps of BOOTSTRAP.md §5.1.1, after the
// caller's own shape and policy checks, in this order, each reachable only if
// the earlier ones passed:
//
//  1. the throttle is read before queueing, so a throttled caller is answered
//     without waiting for a permit;
//  2. the credential is read. Only sql.ErrNoRows means there is none; any other
//     failure is an outage, answered 500 with no failure recorded (#23);
//  3. the User's turn is taken, and then an Argon2 permit, in that order, so
//     that one User's queue holds one permit and not all of them. The context
//     ending while queued for either is a 500 and records nothing (#33);
//  4. detached from the request (afterPermit), the throttle is read again under
//     the permit, and the password is verified against the stored hash by the
//     parameters inside it. A mismatch records the failure before the turn
//     passes on, so one caller's failure throttles the next in the queue, and
//     tries sent together are checked one per window (#448).
//
// A User with no credential row is verified against the dummy hash and so
// answered as a wrong password, at the same cost, as login's.
//
// A refusal of the password, checked and wrong or not checked inside the window,
// is one SecurityEvent named refusedEvent, written here so that no operation can
// ask for the password and leave its refusals unlogged. A request is refused at
// most once, so this adds no more than a line to each request line.
//
// On a nil proof, refusal says why. On success the caller must close the proof.
func (h *Handlers) proveCurrentPassword(ctx context.Context, op, refusedEvent string, userID uuid.UUID, password string) (*passwordProof, refusal) {
	keys := currentPasswordKeys(userID)
	budget, hasBudget := handlerBudget(ctx)

	wait, err := h.backoffRemaining(ctx, keys, h.now())
	if err != nil {
		logQueryError(op+": read backoff", err)
		return nil, refusal{kind: refusedInternal}
	}
	if wait > 0 {
		return nil, throttled(ctx, refusedEvent, wait)
	}

	stored := dummyHash
	cred, err := h.q.GetCredentialByUserID(ctx, userID)
	switch {
	case err == nil:
		stored = cred.PasswordHash
	case !errors.Is(err, sql.ErrNoRows):
		logQueryError(op+": look up credential", err)
		return nil, refusal{kind: refusedInternal}
	}

	handOn, err := h.currentPasswordTurns.take(ctx, userID)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			slog.Warn(op+": client left while waiting for its turn", sqlite.ErrAttr(err))
		} else {
			slog.Error(op+": wait for its turn", sqlite.ErrAttr(err))
		}
		return nil, refusal{kind: refusedInternal}
	}
	if err := acquireArgonPermit(ctx); err != nil {
		handOn()
		if errors.Is(err, context.Canceled) {
			slog.Warn(op+": client left while waiting for an argon2 permit", sqlite.ErrAttr(err))
		} else {
			slog.Error(op+": wait for argon2 permit", sqlite.ErrAttr(err))
		}
		return nil, refusal{kind: refusedInternal}
	}
	releasePermit := sync.OnceFunc(func() {
		releaseArgonPermit()
		handOn()
	})
	ctx, cancel := afterPermit(ctx, budget, hasBudget)
	proof := &passwordProof{h: h, ctx: ctx, hash: stored, keys: keys, releasePermit: releasePermit, cancel: cancel}

	// The clock is read again under the permit, as login's is (login.go): the
	// waits have passed.
	wait, err = h.backoffRemaining(ctx, keys, h.now())
	if err != nil {
		// Detached, so never a client leaving.
		slog.Error(op+": read backoff", sqlite.ErrAttr(err))
		proof.close()
		return nil, refusal{kind: refusedInternal}
	}
	if wait > 0 {
		proof.close()
		return nil, throttled(ctx, refusedEvent, wait)
	}
	if !verifyHoldingPermit(password, stored) {
		// Read after the hash, so the window starts when the failure is known.
		now := h.now()
		h.recordFailure(ctx, keys, now)
		// Permit back first, then the sweep on the still-live ctx, then the
		// cancel: the sweep never runs inside the permit window.
		proof.release()
		h.sweepLoginAttempts(ctx, now)
		proof.close()
		SecurityEvent(ctx, slog.LevelWarn, refusedEvent, "reason", "wrong_password")
		return nil, refusal{kind: refusedWrong}
	}
	return proof, refusal{}
}

// throttled is the refusal of a try inside the backoff window, and its line.
func throttled(ctx context.Context, refusedEvent string, wait time.Duration) refusal {
	SecurityEvent(ctx, slog.LevelWarn, refusedEvent, "reason", "waiting")
	return refusal{kind: refusedThrottled, retryAfter: retryAfterSeconds(wait)}
}

// CurrentPasswordOutcome is what VerifyCurrentPassword found.
type CurrentPasswordOutcome int

const (
	// CurrentPasswordVerified: the password is the User's. The failed guesses
	// are forgotten.
	CurrentPasswordVerified CurrentPasswordOutcome = iota + 1
	// CurrentPasswordWrong: it did not verify, and the backoff is armed:
	// 403 INVALID_CURRENT_PASSWORD.
	CurrentPasswordWrong
	// CurrentPasswordThrottled: inside the backoff window: 429
	// TOO_MANY_ATTEMPTS, with RetryAfter seconds in CurrentPasswordResult.
	CurrentPasswordThrottled
	// CurrentPasswordUnavailable: a failure that says nothing about the
	// password (already logged, nothing recorded against the key): 500.
	CurrentPasswordUnavailable
)

// CurrentPasswordResult is the outcome, and for a throttled one how long to wait.
type CurrentPasswordResult struct {
	Outcome    CurrentPasswordOutcome
	RetryAfter int
}

// VerifyCurrentPassword is the current-password gate (BOOTSTRAP.md §5.1.1) for an
// operation that needs the proof and nothing after it: the same steps, the same
// key (`current-password:<user id>`) and the same backoff as a password change
// and an email change, exported once so that a Backup's download, a Restore and
// an off-site change cannot multiply the guesses a stolen session gets (ADR
// 0007, O9). The password is checked before the caller opens anything.
//
// op names the caller in the error log and refusedEvent in the security log. The
// Argon2 permit is given back before it returns, so a caller never holds it while
// it works.
func (h *Handlers) VerifyCurrentPassword(ctx context.Context, op, refusedEvent string, userID uuid.UUID, password string) CurrentPasswordResult {
	proof, refused := h.proveCurrentPassword(ctx, op, refusedEvent, userID, password)
	switch refused.kind {
	case refusedThrottled:
		return CurrentPasswordResult{Outcome: CurrentPasswordThrottled, RetryAfter: refused.retryAfter}
	case refusedWrong:
		return CurrentPasswordResult{Outcome: CurrentPasswordWrong}
	case refusedInternal:
		return CurrentPasswordResult{Outcome: CurrentPasswordUnavailable}
	}
	defer proof.close()
	proof.release()
	proof.clear()
	return CurrentPasswordResult{Outcome: CurrentPasswordVerified}
}
