package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/db"
)

// SessionCookieName is deliberately not Balances' bare `session`. Host-only
// cookies do not collide across hostnames, but a self-hoster running both apps
// behind one hostname on different paths would have them silently overwrite
// each other (BOOTSTRAP.md §5.2).
const SessionCookieName = "afloat_session"

// NewOpaqueToken returns a fresh 256-bit URL-safe opaque value (43 characters),
// from crypto/rand. Whatever carries one stores only its HashToken: a session's
// cookie, a handshake's cookie and an Invitation's link all share this
// generator, never a table. The plaintext goes to the one person it is for.
func NewOpaqueToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken is what goes in sessions.id. A database leak yields nothing usable:
// the stored value cannot be presented as a cookie.
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// IssueSession mints a session and returns the cookie to set. The plaintext
// token goes to the client and only its hash is stored.
//
// It returns the cookie rather than writing it: the contract declares Set-Cookie
// on the login 204, so the generated strict response carries it and the handler
// never touches a ResponseWriter.
func (h *Handlers) IssueSession(ctx context.Context, userID uuid.UUID, userAgent string) (*http.Cookie, error) {
	return h.issueSession(ctx, h.q, userID, userAgent, h.now())
}

// issueSession is IssueSession at an instant the caller read, through q: the
// session's created_at, last_seen_at and expiry, and the cookie's Max-Age, are
// all that one instant.
func (h *Handlers) issueSession(ctx context.Context, q db.Querier, userID uuid.UUID, userAgent string, now time.Time) (*http.Cookie, error) {
	token, expiresAt, err := h.createSessionWith(ctx, q, userID, userAgent, now)
	if err != nil {
		return nil, err
	}
	return h.sessionCookie(token, expiresAt, now), nil
}

// createSessionWith stores a session and returns its plaintext token and
// expiry, for a caller that builds the cookie itself where it writes it. It
// goes through q, so a caller inside a transaction mints the session in it: a
// password change revokes every session and mints the caller's new one
// atomically (change_password.go), and a session inserted on the pool would
// survive a rollback of the revocation beside it. now is the caller's instant:
// the session is created and last seen by it and expires a TTL after it.
func (h *Handlers) createSessionWith(ctx context.Context, q db.Querier, userID uuid.UUID, userAgent string, now time.Time) (string, time.Time, error) {
	token, err := NewOpaqueToken()
	if err != nil {
		return "", time.Time{}, err
	}
	expiresAt := now.Add(h.sessionTTL)

	if _, err := q.CreateSession(ctx, db.CreateSessionParams{
		ID:        HashToken(token),
		UserID:    userID,
		Now:       sqlite.Instant{Time: now, Valid: true},
		ExpiresAt: sqlite.Instant{Time: expiresAt, Valid: true},
		UserAgent: nullString(userAgent),
	}); err != nil {
		return "", time.Time{}, fmt.Errorf("create session: %w", err)
	}
	return token, expiresAt, nil
}

func (h *Handlers) setSessionCookie(w http.ResponseWriter, token string, expires, now time.Time) {
	http.SetCookie(w, h.sessionCookie(token, expires, now))
}

func (h *Handlers) sessionCookie(token string, expires, now time.Time) *http.Cookie {
	// Max-Age alongside Expires, not instead of it. Max-Age is the one a
	// browser prefers, which makes it the one that matters on a client with a
	// skewed clock, and Expires covers a client that ignores it. Rounded up, so a sub-second remainder never truncates to 0 and
	// turns a fresh session into a session cookie.
	//
	// Measured against now, the instant expires was computed from, not
	// time.Until: that would subtract a fake clock from a real one and hand a
	// test a Max-Age with no relationship to the TTL it set.
	maxAge := max(int(math.Ceil(expires.Sub(now).Seconds())), 1)
	return &http.Cookie{
		Name:  SessionCookieName,
		Value: token,
		Path:  "/",
		// No Domain attribute, deliberately: a host-only cookie cannot leak a
		// demo session into preview under a shared parent (BOOTSTRAP.md §5).
		Expires:  expires,
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearedSessionCookie is the cookie that expires the client's copy. Anything
// that invalidates a session owes the client this, or the browser keeps
// presenting a token that can never work.
//
// Expires is the epoch as well as Max-Age=0 (#32 item 2), so a client that
// ignores Max-Age still deletes its copy. A zero time.Time would leave Expires
// off.
func (h *Handlers) ClearedSessionCookie() *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(0, 0).UTC(),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cookieSecure,
		SameSite: http.SameSiteLaxMode,
	}
}

// ClearSessionCookie writes it directly, for the middleware paths that do hold
// a ResponseWriter.
func (h *Handlers) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, h.ClearedSessionCookie())
}

// SessionMiddleware resolves the session cookie into a User on the request
// context. It never rejects, so an unauthenticated request can still reach a
// public route; whether an operation needs a session is decided from the
// contract by the httpserver package's sessionRequired middleware, which
// answers 401 when this left no User, or 500 when SessionUnresolved says the
// lookup failed for infrastructure reasons: an unreadable session is not an
// invalid one.
func (h *Handlers) SessionMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(SessionCookieName)
		if err != nil || cookie.Value == "" {
			next.ServeHTTP(w, r)
			return
		}

		ctx := r.Context()
		hashed := HashToken(cookie.Value)

		// The request's one clock: the lookup and the touch below are measured
		// by it (ADR 0006 R2).
		now := h.now()

		// Both lifetimes are enforced in SQL: the sliding window, and the
		// absolute cap measured from created_at that stops a stolen cookie
		// living forever on repeated use. Both are compared with instants
		// worked out here, from the one clock.
		session, err := h.q.GetLiveSession(ctx, db.GetLiveSessionParams{
			ID:           hashed,
			Now:          sqlite.Instant{Time: now, Valid: true},
			CreatedAfter: sqlite.Instant{Time: now.Add(-h.sessionMaxLifetime), Valid: true},
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// Expired, revoked, or never existed. Clear it so the browser
				// stops presenting a cookie that cannot work.
				h.ClearSessionCookie(w)
			} else {
				logQueryError("session lookup", err)
				r = r.WithContext(withSessionUnresolved(ctx))
			}
			next.ServeHTTP(w, r)
			return
		}

		user, err := h.q.GetUserByID(ctx, session.UserID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// The session outlived its User — soft-deleted, most likely.
				h.ClearSessionCookie(w)
			} else {
				// An infrastructure failure is not a statement about this
				// user's session: leave the cookie alone. The request
				// proceeds unauthenticated, same as the session-lookup branch
				// above (#27), flagged so a route that needs a session
				// answers 500 rather than 401.
				logQueryError("session user lookup", err)
				r = r.WithContext(withSessionUnresolved(ctx))
			}
			next.ServeHTTP(w, r)
			return
		}

		h.touchIfStale(ctx, w, session, cookie.Value, now)
		next.ServeHTTP(w, r.WithContext(WithUser(ctx, user)))
	})
}

// touchIfStale extends the sliding window, but only once the session is past
// half its life.
//
// Balances writes on every authenticated request, which makes every GET a write
// on the one table read by every request. The observable behaviour is the same
// and the write volume is a fraction of it (BOOTSTRAP.md §5.1).
func (h *Handlers) touchIfStale(ctx context.Context, w http.ResponseWriter, session db.Session, token string, now time.Time) {
	remaining := session.ExpiresAt.Time.Sub(now)
	if remaining > h.sessionTTL/2 {
		return
	}

	newExpiry := now.Add(h.sessionTTL)
	if err := h.q.TouchSession(ctx, db.TouchSessionParams{
		ID:        session.ID,
		Now:       sqlite.Instant{Time: now, Valid: true},
		ExpiresAt: sqlite.Instant{Time: newExpiry, Valid: true},
	}); err != nil {
		// A failed refresh is not worth failing the request: the session is
		// still valid until its current expiry.
		slog.Warn("touch session", sqlite.ErrAttr(err))
		return
	}
	// The cookie must keep the PLAINTEXT the client presented. Writing the
	// hashed id here would mean the next request's hash never matches this row.
	h.setSessionCookie(w, token, newExpiry, now)
}

func nullString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
