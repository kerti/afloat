// Package auth owns local email + password authentication and server-side
// sessions (BOOTSTRAP.md §5).
package auth

import (
	"time"

	"github.com/kerti/afloat/backend/internal/clientip"
	"github.com/kerti/afloat/backend/internal/db"
)

// Handlers implements the authentication half of api.StrictServerInterface.
type Handlers struct {
	q  db.Querier
	tx Beginner

	sessionTTL         time.Duration
	sessionMaxLifetime time.Duration
	cookieSecure       bool

	// foundingDisabled is AFLOAT_FOUNDING_DISABLED (BOOTSTRAP.md §12): while it is set,
	// registration and the commit at the onboarding gate are refused 403.
	// Joining by an Invitation is not.
	foundingDisabled bool

	// The backoff for failed logins: firstBackoff after the first, doubling per
	// failure after it, capped at maxBackoff. Backoff, never a hard lockout - a
	// lockout on a self-hosted household app locks the household out of its own
	// data. AFLOAT_LOGIN_FIRST_BACKOFF and AFLOAT_LOGIN_MAX_BACKOFF (BOOTSTRAP.md §12).
	firstBackoff time.Duration
	maxBackoff   time.Duration

	// trusted is AFLOAT_TRUSTED_PROXIES (BOOTSTRAP.md §12): the proxies whose
	// X-Forwarded-For names the client. The zero value trusts nothing.
	trusted clientip.Trusted

	// now is a seam for tests, which need to reach a session's expiry without
	// waiting thirty days for it.
	now func() time.Time
}

type Deps struct {
	Querier  db.Querier
	Beginner Beginner

	// SessionTTL is the sliding window, refreshed once a session is past half
	// its life. SessionMaxLifetime is the absolute cap measured from creation:
	// without it, a stolen cookie stays valid indefinitely on continued use,
	// which is the gap in Balances' implementation (BOOTSTRAP.md §5.1).
	SessionTTL         time.Duration
	SessionMaxLifetime time.Duration
	CookieSecure       bool
	FoundingDisabled   bool
	FirstBackoff       time.Duration
	MaxBackoff         time.Duration
	// TrustedProxies is clientip.Parse of AFLOAT_TRUSTED_PROXIES. The zero value
	// trusts nothing, so the connection's own address keys the backoff.
	TrustedProxies clientip.Trusted
	Now            func() time.Time
}

func New(d Deps) *Handlers {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	return &Handlers{
		q:                  d.Querier,
		tx:                 d.Beginner,
		sessionTTL:         d.SessionTTL,
		sessionMaxLifetime: d.SessionMaxLifetime,
		cookieSecure:       d.CookieSecure,
		foundingDisabled:   d.FoundingDisabled,
		firstBackoff:       d.FirstBackoff,
		maxBackoff:         d.MaxBackoff,
		trusted:            d.TrustedProxies,
		now:                now,
	}
}
