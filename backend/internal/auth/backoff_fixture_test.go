package auth_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
)

// The login backoff as pinned by contract/testdata/login_backoff.json (issues
// #16 and #110).
type backoffFixture struct {
	Parameters struct {
		FirstBackoff string `json:"first_backoff"`
		MaxBackoff   string `json:"max_backoff"`
	} `json:"parameters"`
	Curve []struct {
		Failures       int     `json:"failures"`
		BackoffSeconds float64 `json:"backoff_seconds"`
	} `json:"curve"`
	Keys []struct {
		Email        string   `json:"email"`
		IP           string   `json:"ip"`
		Keys         []string `json:"keys"`
		RegisterKeys []string `json:"register_keys"`
	} `json:"keys"`
	Retention struct {
		Multiple        int             `json:"multiple"`
		Cases           []retentionCase `json:"cases"`
		CurrentPassword struct {
			Minimum string          `json:"minimum"`
			Cases   []retentionCase `json:"cases"`
		} `json:"current_password"`
	} `json:"retention"`
}

type retentionCase struct {
	Name                     string `json:"name"`
	FailuresBefore           int    `json:"failures_before"`
	SecondsSinceBackoffEnded int    `json:"seconds_since_backoff_ended"`
	FailuresAfter            int    `json:"failures_after"`
}

// currentPasswordRetention is how long a current-password: key is kept at the
// fixture's parameters.
func (fx backoffFixture) currentPasswordRetention(t *testing.T, maxBackoff time.Duration) time.Duration {
	t.Helper()
	minimum, err := time.ParseDuration(fx.Retention.CurrentPassword.Minimum)
	if err != nil {
		t.Fatalf("fixture retention.current_password.minimum: %v", err)
	}
	return max(minimum, time.Duration(fx.Retention.Multiple)*maxBackoff)
}

func loadBackoffFixture(t *testing.T) (backoffFixture, time.Duration, time.Duration) {
	t.Helper()
	raw, err := os.ReadFile("../../../contract/testdata/login_backoff.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx backoffFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if len(fx.Curve) == 0 || len(fx.Keys) == 0 || len(fx.Retention.Cases) == 0 || len(fx.Retention.CurrentPassword.Cases) == 0 || fx.Retention.Multiple < 1 {
		t.Fatal("fixture has an empty list: a fixture that asserts nothing looks like coverage")
	}
	first, err := time.ParseDuration(fx.Parameters.FirstBackoff)
	if err != nil {
		t.Fatalf("fixture first_backoff: %v", err)
	}
	maxBackoff, err := time.ParseDuration(fx.Parameters.MaxBackoff)
	if err != nil {
		t.Fatalf("fixture max_backoff: %v", err)
	}
	return fx, first, maxBackoff
}

// fixedNow is the clock the fixture tests run on: the application's clock is
// passed in (ADR 0006 R2), so a test pins an instant and states every other as
// an offset from it, where it used to lean on the database's now().
var fixedNow = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

// recordFailure drives the failure write itself (auth/backoff.go) at now, with
// the harness's parameters, which the tests below hold to the fixture's.
func (fx backoffFixture) recordFailure(t *testing.T, h harness, key string, now time.Time) {
	t.Helper()
	if err := h.auth.RecordLoginFailureForTest(context.Background(), key, now); err != nil {
		t.Fatalf("recordLoginFailure(%s): %v", key, err)
	}
}

// curveWindow is the fixture's window after the nth failure.
func (fx backoffFixture) curveWindow(t *testing.T, failures int) float64 {
	t.Helper()
	for _, step := range fx.Curve {
		if step.Failures == failures {
			return step.BackoffSeconds
		}
	}
	t.Fatalf("the fixture's curve has no row for failure %d", failures)
	return 0
}

// rowOf is a key's failure count and the window it was armed with.
func (h harness) rowOf(t *testing.T, key string) (failures int, window float64) {
	t.Helper()
	if err := h.tdb.Pool.QueryRow(context.Background(), `
		SELECT failure_count, round(unixepoch(backoff_until, 'subsec') - unixepoch(updated_at, 'subsec'), 3)
		FROM login_attempts WHERE key = ?1`, key).Scan(&failures, &window); err != nil {
		t.Fatalf("read row %s: %v", key, err)
	}
	return failures, window
}

// The curve is Go's (auth/backoff.go), so the failure write is what gets driven,
// with the fixture's parameters: end to end, the second failure would be
// answered 429 by the window the first one set.
func TestBackoffCurveMatchesTheSharedFixture(t *testing.T) {
	fx, first, maxBackoff := loadBackoffFixture(t)
	if first != testFirstBackoff || maxBackoff != testMaxBackoff {
		t.Fatalf("the harness runs at %s/%s, the fixture at %s/%s", testFirstBackoff, testMaxBackoff, first, maxBackoff)
	}
	h := newHarness(t, func() time.Time { return fixedNow })
	const key = "email:curve@example.com"

	recorded := 0
	for _, step := range fx.Curve {
		if step.Failures <= recorded {
			t.Fatalf("curve rows must ascend: %d after %d", step.Failures, recorded)
		}
		for ; recorded < step.Failures; recorded++ {
			fx.recordFailure(t, h, key, fixedNow)
		}
		failures, window := h.rowOf(t, key)
		if failures != step.Failures || window != step.BackoffSeconds {
			t.Errorf("after failure %d: count %d, window %gs; want count %d, window %gs",
				step.Failures, failures, window, step.Failures, step.BackoffSeconds)
		}
	}
}

// The retention is a constant in auth and a number in the fixture: they must be
// one. A key whose backoff ended just inside its kind's retention keeps
// counting, and one whose ended just past it is failure 1 again, the curve's
// first row (#110, #448).
func TestBackoffRetentionMatchesTheSharedFixture(t *testing.T) {
	fx, _, maxBackoff := loadBackoffFixture(t)
	if got := auth.LoginRetentionMultipleForTest(); got != fx.Retention.Multiple {
		t.Fatalf("auth retains for %d x AFLOAT_LOGIN_MAX_BACKOFF, the fixture pins %d", got, fx.Retention.Multiple)
	}

	for _, kind := range []struct {
		keys      []string
		retention time.Duration
		cases     []retentionCase
	}{
		{
			keys:      []string{"email:a@example.com", "ip:203.0.113.7", "register-ip:203.0.113.7"},
			retention: time.Duration(fx.Retention.Multiple) * maxBackoff,
			cases:     fx.Retention.Cases,
		},
		{
			keys:      []string{"current-password:00000000-0000-0000-0000-000000000001"},
			retention: fx.currentPasswordRetention(t, maxBackoff),
			cases:     fx.Retention.CurrentPassword.Cases,
		},
	} {
		for _, c := range kind.cases {
			t.Run(c.Name, func(t *testing.T) {
				past := time.Duration(c.SecondsSinceBackoffEnded)*time.Second > kind.retention
				if past != (c.FailuresAfter == 1) {
					t.Fatalf("the fixture contradicts itself: %ds after the backoff ended with a %s retention, restarting=%v",
						c.SecondsSinceBackoffEnded, kind.retention, c.FailuresAfter == 1)
				}
				h := newHarness(t, func() time.Time { return fixedNow })
				ended := fixedNow.Add(-time.Duration(c.SecondsSinceBackoffEnded) * time.Second)
				for _, key := range kind.keys {
					if _, err := h.tdb.Pool.Exec(context.Background(), `
						INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES (?1, ?2, ?3, ?3)`,
						key, c.FailuresBefore, ended); err != nil {
						t.Fatalf("seed %s: %v", key, err)
					}
					fx.recordFailure(t, h, key, fixedNow)
					failures, window := h.rowOf(t, key)
					if want := fx.curveWindow(t, c.FailuresAfter); failures != c.FailuresAfter || window != want {
						t.Errorf("%s: count %d, window %gs; want count %d, window %gs", key, failures, window, c.FailuresAfter, want)
					}
				}
			})
		}
	}
}

// requestContext is the context the real middleware builds for a connection
// from ip, with nothing trusted.
func requestContext(h harness, ip string) context.Context {
	req := httptest.NewRequest(http.MethodPost, "/api/auth/local/login", nil)
	// Go's own RemoteAddr: host:port, IPv6 bracketed, as net/http sets it.
	req.RemoteAddr = net.JoinHostPort(ip, "54321")
	var ctx context.Context
	h.auth.RequestContextMiddleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		ctx = r.Context()
	})).ServeHTTP(httptest.NewRecorder(), req)
	return ctx
}

func (h harness) attemptKeys(t *testing.T) []string {
	t.Helper()
	rows, err := h.tdb.Pool.Query(context.Background(), `SELECT key FROM login_attempts ORDER BY key`)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatalf("scan: %v", err)
		}
		got = append(got, k)
	}
	return got
}

// The keys one failed login writes, through the real request path: the
// middleware reads the connection's address, the handler normalises the email.
func TestBackoffKeysMatchTheSharedFixture(t *testing.T) {
	fx, _, _ := loadBackoffFixture(t)
	for _, c := range fx.Keys {
		t.Run(c.Email+" from "+c.IP, func(t *testing.T) {
			h := newHarness(t, time.Now)
			ctx := requestContext(h, c.IP)

			if _, is := h.login(ctx, t, c.Email, "not the password").(api.LocalLogin401JSONResponse); !is {
				t.Fatal("an unknown address must be refused as INVALID_CREDENTIALS")
			}

			want := slices.Sorted(slices.Values(c.Keys))
			if got := h.attemptKeys(t); !slices.Equal(got, want) {
				t.Errorf("keys %q, want %q", got, want)
			}
		})
	}
}

// The key one registration writes, the same way. Registration records its
// attempt whether or not it ends in an account, so the keys are those of a
// registration that reached the hash.
func TestRegisterBackoffKeysMatchTheSharedFixture(t *testing.T) {
	fx, _, _ := loadBackoffFixture(t)
	for _, c := range fx.Keys {
		t.Run(c.IP, func(t *testing.T) {
			h := newHarness(t, time.Now)
			ctx := requestContext(h, c.IP)

			h.registerOK(ctx, t, "fresh@example.com")

			want := slices.Sorted(slices.Values(c.RegisterKeys))
			if got := h.attemptKeys(t); !slices.Equal(got, want) {
				t.Errorf("keys %q, want %q", got, want)
			}
		})
	}
}
