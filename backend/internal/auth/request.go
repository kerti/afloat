package auth

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"unicode/utf8"
)

// Strict handlers receive only a context, not the request. The few
// request-scoped facts authentication needs are put there by
// RequestContextMiddleware rather than reaching for globals.
type (
	clientIPKey        struct{}
	userAgentKey       struct{}
	sessionTokenKey    struct{}
	onboardingTokenKey struct{}
)

// RequestContextMiddleware carries the client IP, the User-Agent and the
// presented session and onboarding-handshake tokens into the handler context. The User-Agent is
// sanitised for storage here (sanitizeUserAgent), not left as the raw header:
// an invalid one reaching PostgreSQL unsanitised failed the whole login with a
// 500 ("invalid byte sequence for encoding \"UTF8\": 0x85"); SQLite would store
// the bytes, which is why the rule stays. userAgentFrom
// has exactly one caller (login.go), so there is no other use this would
// short-change.
//
// The client IP is the connection's own address unless the peer is in
// AFLOAT_TRUSTED_PROXIES, in which case it is the visitor the proxy forwarded
// (clientip, BOOTSTRAP.md §5.1, §12). A method, not a function, because the
// trust list is the Handlers' configuration and not a package global.
func (h *Handlers) RequestContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), clientIPKey{}, h.trusted.ClientIP(r))
		ctx = context.WithValue(ctx, userAgentKey{}, sanitizeUserAgent(r.UserAgent()))
		if cookie, err := r.Cookie(SessionCookieName); err == nil {
			ctx = context.WithValue(ctx, sessionTokenKey{}, cookie.Value)
		}
		if cookie, err := r.Cookie(OnboardingCookieName); err == nil {
			ctx = context.WithValue(ctx, onboardingTokenKey{}, cookie.Value)
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// maxUserAgentCodePoints bounds what sessions.user_agent stores. Unicode code
// points, like every other length limit in this codebase (BOOTSTRAP.md §5.1) -
// never bytes, never UTF-16 units - so a User-Agent that happens to carry
// multibyte characters is not penalised for encoding wider.
const maxUserAgentCodePoints = 512

// sanitizeUserAgent applies the storage rule for sessions.user_agent, in
// order (#70, on top of #32 item 4's original empty-is-NULL rule):
//
//  1. Fold HTAB to SP, then trim SP/HTAB from both ends. Servers and proxies
//     unfold an obsolete header fold (RFC 7230 §3.2.4's obs-fold) differently
//     - Go collapses "CRLF 1*(SP/HTAB)" to a single SP; others drop only the
//     CRLF and keep the fold's own whitespace verbatim, tab included. Folding
//     HTAB to SP and trimming both ends converges every case the review
//     measured (an internal tab, a leading fold with nothing before it, a
//     trailing fold with nothing after) to one stored string, whichever hop
//     did the unfolding. A real inline tab a
//     client meant literally is stored as a space; nothing here can tell it
//     apart from a fold's byte, because past this rewrite there is no
//     difference to tell apart.
//  2. Absent or empty: NULL. nullString's existing "" -> nil already does
//     this, so this returns "" unchanged.
//  3. Not valid UTF-8: NULL. Go's r.UserAgent() carries a header's raw bytes
//     through untouched (net/http never validates them), and a TEXT column is
//     meant to hold text - so a client that sent invalid UTF-8 used to fail
//     CreateSession under PostgreSQL, and the whole login, with a 500 that had
//     nothing to do with the password (SQLite would store the bytes). A malformed header is not a database outage
//     either, so this is refused quietly, the same way a malformed Argon2
//     hash is (auth/password.go), not surfaced as an error.
//  4. Otherwise, truncated to maxUserAgentCodePoints Unicode code points, on
//     a code point boundary. Runes ARE Go's Unicode code points, so slicing a
//     []rune conversion can only ever cut between two of them, never through
//     one - safe here specifically because step 3 already guarantees valid
//     UTF-8, which is what makes a []rune round-trip lossless.
func sanitizeUserAgent(raw string) string {
	raw = strings.Trim(strings.ReplaceAll(raw, "\t", " "), " ")
	if raw == "" {
		return ""
	}
	if !utf8.ValidString(raw) {
		return ""
	}
	if utf8.RuneCountInString(raw) <= maxUserAgentCodePoints {
		return raw
	}
	runes := []rune(raw)
	return string(runes[:maxUserAgentCodePoints])
}

func clientIPFrom(ctx context.Context) string {
	ip, _ := ctx.Value(clientIPKey{}).(string)
	return ip
}

func userAgentFrom(ctx context.Context) string {
	ua, _ := ctx.Value(userAgentKey{}).(string)
	return ua
}

func sessionTokenFrom(ctx context.Context) string {
	token, _ := ctx.Value(sessionTokenKey{}).(string)
	return token
}

func onboardingTokenFrom(ctx context.Context) string {
	token, _ := ctx.Value(onboardingTokenKey{}).(string)
	return token
}

// ipKeyPart is the address part of an `ip:` or `register-ip:` backoff key
// (BOOTSTRAP.md §5.1.1, #110). An IPv4 address is its canonical string. An
// IPv6 address is keyed by its /64, spelled `<prefix>/64` so a key can never be
// mistaken for a bare address: a host that owns a /64 would otherwise mint a
// fresh key per request, and a /64 is the smallest block a site is routinely
// given. The caller's address is already canonical (clientip); it is parsed
// again here so every spelling still collapses when a context was built
// another way. Something that is not an address at all is left as it was.
func ipKeyPart(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}
