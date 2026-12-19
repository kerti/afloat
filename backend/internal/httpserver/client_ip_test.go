package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/clientip"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/system"
)

// keySpy records the backoff keys the handlers read and answers every read as
// a window with time left, so the request ends in a 429 before any hashing: the
// keys are what these tests are about, and nothing here needs a database.
type keySpy struct {
	db.Querier
	mu   *sync.Mutex
	keys *[][]string
}

func (s keySpy) GetLoginBackoff(_ context.Context, keys []string) (sqlite.Instant, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.keys = append(*s.keys, slices.Clone(keys))
	return sqlite.Instant{Time: time.Now().Add(30 * time.Second), Valid: true}, nil
}

// clientKeys runs requests through the real server, trusting proxies, and
// returns the keys each one read, in order.
func clientKeys(t *testing.T, trusted, path, body string, reqs ...func(*http.Request)) [][]string {
	t.Helper()
	list, err := clientip.Parse(trusted)
	if err != nil {
		t.Fatalf("Parse(%q): %v", trusted, err)
	}
	var (
		mu   sync.Mutex
		read [][]string
	)
	q := keySpy{mu: &mu, keys: &read}
	srv := New(Deps{
		System: system.New(system.Deps{Querier: q, Version: "test", LocalEnabled: true}),
		Auth: auth.New(auth.Deps{
			Querier:            q,
			SessionTTL:         30 * 24 * time.Hour,
			SessionMaxLifetime: 90 * 24 * time.Hour,
			CookieSecure:       true,
			TrustedProxies:     list,
		}),
		HandlerTimeout: testHandlerTimeout,
	})
	for _, shape := range reqs {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		shape(req)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Fatalf("status = %d, want the 429 the spy arms (body %s)", rec.Code, rec.Body.String())
		}
	}
	return read
}

func from(remote string, xff ...string) func(*http.Request) {
	return func(r *http.Request) {
		r.RemoteAddr = remote
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
	}
}

const (
	loginBody    = `{"email":"a@example.com","password":"not the password"}`
	registerBody = `{"email":"a@example.com","password":"kucing oranye di atap"}`
)

// ipKey is the key of the given kind in one request's reads.
func ipKey(t *testing.T, keys []string, prefix string) string {
	t.Helper()
	for _, k := range keys {
		if strings.HasPrefix(k, prefix) {
			return k
		}
	}
	t.Fatalf("no %q key in %q", prefix, keys)
	return ""
}

// Behind one trusted proxy, two visitors are two keys. This is the whole point
// of AFLOAT_TRUSTED_PROXIES: without it every visitor is the proxy's one key.
func TestTwoClientsBehindATrustedProxyGetDistinctKeys(t *testing.T) {
	for _, c := range []struct{ name, path, body, prefix string }{
		{"login", "/api/auth/local/login", loginBody, "ip:"},
		{"register", "/api/auth/local/register", registerBody, "register-ip:"},
	} {
		t.Run(c.name, func(t *testing.T) {
			read := clientKeys(t, "172.16.0.0/12", c.path, c.body,
				from("172.18.0.2:4000", "198.51.100.5"),
				from("172.18.0.2:4001", "198.51.100.6"),
				from("172.18.0.2:4002", "198.51.100.5"),
				// A forged left entry does not choose the key.
				from("172.18.0.2:4003", "6.6.6.6, 198.51.100.5"),
				// Two hosts in one /64 are one visitor; another /64 is another.
				from("172.18.0.2:4004", "2001:db8:1:2::1"),
				from("172.18.0.2:4005", "2001:db8:1:2:aaaa::7"),
				from("172.18.0.2:4006", "2001:db8:1:3::1"),
			)
			got := make([]string, len(read))
			for i, keys := range read {
				got[i] = ipKey(t, keys, c.prefix)
			}
			want := []string{
				c.prefix + "198.51.100.5",
				c.prefix + "198.51.100.6",
				c.prefix + "198.51.100.5",
				c.prefix + "198.51.100.5",
				c.prefix + "2001:db8:1:2::/64",
				c.prefix + "2001:db8:1:2::/64",
				c.prefix + "2001:db8:1:3::/64",
			}
			if !slices.Equal(got, want) {
				t.Errorf("keys %q, want %q", got, want)
			}
		})
	}
}

// The same requests from a peer nobody vouched for share the peer's key,
// whatever they send: a header is not evidence.
func TestAnUntrustedPeerKeysOnItselfWhateverItSends(t *testing.T) {
	for _, c := range []struct{ name, path, body, prefix string }{
		{"login", "/api/auth/local/login", loginBody, "ip:"},
		{"register", "/api/auth/local/register", registerBody, "register-ip:"},
	} {
		for _, trusted := range []string{"", "172.16.0.0/12"} {
			t.Run(c.name+" with trusted "+trusted, func(t *testing.T) {
				read := clientKeys(t, trusted, c.path, c.body,
					from("203.0.113.9:4000", "198.51.100.5"),
					from("203.0.113.9:4001", "198.51.100.6"),
					from("203.0.113.9:4002", "172.18.0.2"),
					from("203.0.113.9:4003"),
					from("203.0.113.9:4004", "not an address", "6.6.6.6"),
				)
				for i, keys := range read {
					if got := ipKey(t, keys, c.prefix); got != c.prefix+"203.0.113.9" {
						t.Errorf("request %d keyed as %q, want the peer's", i, got)
					}
				}
			})
		}
	}
}

// An IPv6 connection with nothing trusted is keyed by its /64: a host that
// owns the block cannot mint a key per request.
func TestAnIPv6PeerIsKeyedByItsSlash64(t *testing.T) {
	read := clientKeys(t, "", "/api/auth/local/login", loginBody,
		from("[2001:db8:1:2::1]:4000"),
		from("[2001:db8:1:2:dead:beef:0:1]:4001"),
		from("[2001:db8:1:3::1]:4002"),
	)
	got := []string{ipKey(t, read[0], "ip:"), ipKey(t, read[1], "ip:"), ipKey(t, read[2], "ip:")}
	want := []string{"ip:2001:db8:1:2::/64", "ip:2001:db8:1:2::/64", "ip:2001:db8:1:3::/64"}
	if !slices.Equal(got, want) {
		t.Errorf("keys %q, want %q", got, want)
	}
}
