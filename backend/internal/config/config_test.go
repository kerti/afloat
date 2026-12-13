package config

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	// Genuinely unset, not set-to-empty: the two are different to env parsing,
	// and a variable left in the developer's shell must not change a result.
	for _, k := range []string{
		"DATABASE_PATH", "PORT", "LOG_FORMAT", "LOG_LEVEL", "AUTO_MIGRATE",
		"AUTH_LOCAL_ENABLED", "AUTH_GOOGLE_ENABLED", "COOKIE_SECURE", "VERSION",
		"HTTP_WRITE_TIMEOUT", "LOGIN_FIRST_BACKOFF", "LOGIN_MAX_BACKOFF", "FOUNDING_DISABLED",
		"TRUSTED_PROXIES",
	} {
		if old, ok := os.LookupEnv(k); ok {
			t.Cleanup(func() { _ = os.Setenv(k, old) })
		}
		if err := os.Unsetenv(k); err != nil {
			t.Fatalf("unset %s: %v", k, err)
		}
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestLoadDefaults(t *testing.T) {
	setEnv(t, nil)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	// 16730 is Afloat's front door on ADR-052's port grid (BOOTSTRAP.md §1). If
	// this ever silently becomes 8080 the whole point of the grid is lost.
	if cfg.Port != 16730 {
		t.Errorf("Port = %d, want 16730", cfg.Port)
	}
	if !cfg.AuthLocalEnabled {
		t.Error("AuthLocalEnabled = false, want true: local is the only MVP provider")
	}
	if cfg.AuthGoogleEnabled {
		t.Error("AuthGoogleEnabled = true, want false: Google is planned, not built")
	}
	if !cfg.CookieSecure {
		t.Error("CookieSecure = false, want true: insecure must be opt-in, never the default")
	}
	if !cfg.AutoMigrate {
		t.Error("AutoMigrate = false, want true")
	}
	// Open by default (ruling on #108); an operator closes it after founding
	// their own Household.
	if cfg.FoundingDisabled {
		t.Error("FoundingDisabled = true, want false by default")
	}
}

func TestLoadReadsFoundingDisabled(t *testing.T) {
	setEnv(t, map[string]string{"FOUNDING_DISABLED": "true"})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.FoundingDisabled {
		t.Error("FoundingDisabled = false with FOUNDING_DISABLED=true")
	}
}

func TestLoadDatabasePath(t *testing.T) {
	t.Run("absent is the container's path", func(t *testing.T) {
		setEnv(t, nil)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.DatabasePath != "/data/afloat.db" {
			t.Errorf("DatabasePath = %q, want /data/afloat.db", cfg.DatabasePath)
		}
	})

	t.Run("set is used as given", func(t *testing.T) {
		setEnv(t, map[string]string{"DATABASE_PATH": "/var/lib/afloat/a.db"})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.DatabasePath != "/var/lib/afloat/a.db" {
			t.Errorf("DatabasePath = %q", cfg.DatabasePath)
		}
	})

	// Set-but-empty is unset to env's defaults (#69), so it is the default.
	t.Run("empty is the default", func(t *testing.T) {
		setEnv(t, map[string]string{"DATABASE_PATH": ""})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.DatabasePath != "/data/afloat.db" {
			t.Errorf("DatabasePath = %q, want the default", cfg.DatabasePath)
		}
	})

	t.Run("blank", func(t *testing.T) {
		setEnv(t, map[string]string{"DATABASE_PATH": "  "})
		if _, err := Load(); err == nil {
			t.Fatal("Load accepted a blank DATABASE_PATH")
		}
	})
}

func TestLoadRejectsNoIdentityProvider(t *testing.T) {
	setEnv(t, map[string]string{
		"AUTH_LOCAL_ENABLED":  "false",
		"AUTH_GOOGLE_ENABLED": "false",
	})

	_, err := Load()
	if err == nil {
		t.Fatal("Load succeeded with every provider disabled; nobody could sign in")
	}
	if !strings.Contains(err.Error(), "identity provider") {
		t.Errorf("error = %q, want it to name the identity provider problem", err)
	}
}

func TestLoadRejectsBadEnums(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{
		{"log format", "LOG_FORMAT", "xml"},
		{"log level", "LOG_LEVEL", "verbose"},
		{"port", "PORT", "70000"},
		// 0 would cancel every request on arrival (#30), not disable the bound.
		{"zero write timeout", "HTTP_WRITE_TIMEOUT", "0s"},
		{"negative write timeout", "HTTP_WRITE_TIMEOUT", "-1s"},
		// No backoff at all is not a backoff, and below 1ms is not one a
		// caller could ever observe either (#69).
		{"zero first backoff", "LOGIN_FIRST_BACKOFF", "0s"},
		{"negative first backoff", "LOGIN_FIRST_BACKOFF", "-1s"},
		{"first backoff below 1ms", "LOGIN_FIRST_BACKOFF", "999us"},
		// #69 second review: whitespace-only is not the same as unset (#69's empty-string
		// rule) - caarlos0/env's getOr only special-cases `value == ""`, so
		// this reaches time.ParseDuration and is refused like any other
		// unparseable spelling.
		{"first backoff is whitespace", "LOGIN_FIRST_BACKOFF", "   "},
		{"first backoff is a tab", "LOGIN_FIRST_BACKOFF", "\t"},
		// A cap below the first window: the second failure would wait less
		// than the first.
		{"max backoff below the first", "LOGIN_MAX_BACKOFF", "500ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, map[string]string{tc.key: tc.value})
			if _, err := Load(); err == nil {
				t.Errorf("Load accepted %s=%s", tc.key, tc.value)
			}
		})
	}
}

// The backoff defaults are the parameters contract/testdata/login_backoff.json
// computes its curve from (#16), so a default changed without the fixture
// fails here.
func TestBackoffDefaultsMatchTheSharedFixture(t *testing.T) {
	raw, err := os.ReadFile("../../../contract/testdata/login_backoff.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fx struct {
		Parameters struct {
			FirstBackoff string `json:"first_backoff"`
			MaxBackoff   string `json:"max_backoff"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	first, err := time.ParseDuration(fx.Parameters.FirstBackoff)
	if err != nil {
		t.Fatalf("fixture first_backoff: %v", err)
	}
	maxBackoff, err := time.ParseDuration(fx.Parameters.MaxBackoff)
	if err != nil {
		t.Fatalf("fixture max_backoff: %v", err)
	}

	setEnv(t, nil)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LoginFirstBackoff != first || cfg.LoginMaxBackoff != maxBackoff {
		t.Errorf("defaults are %s and %s, the fixture's are %s and %s",
			cfg.LoginFirstBackoff, cfg.LoginMaxBackoff, first, maxBackoff)
	}
}

// #69: 1ms is the floor, not a value just under it.
func TestLoadAcceptsLoginFirstBackoffAtTheFloor(t *testing.T) {
	setEnv(t, map[string]string{"LOGIN_FIRST_BACKOFF": "1ms"})
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.LoginFirstBackoff != time.Millisecond {
		t.Errorf("LoginFirstBackoff = %s, want 1ms", cfg.LoginFirstBackoff)
	}
}

// #69: a duration variable set to the empty string is unset, not a parse
// failure - "FOO=" in a .env boots with FOO's documented default. Every
// duration variable, not only the login backoffs this issue started from.
func TestBlankDurationVarsFallBackToTheirDefault(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want time.Duration
	}{
		{"HTTP_READ_TIMEOUT", 30 * time.Second},
		{"HTTP_WRITE_TIMEOUT", 60 * time.Second},
		{"HTTP_IDLE_TIMEOUT", 120 * time.Second},
		{"SHUTDOWN_TIMEOUT", 10 * time.Second},
		{"SESSION_TTL", 720 * time.Hour},
		{"SESSION_MAX_LIFETIME", 2160 * time.Hour},
		{"LOGIN_FIRST_BACKOFF", time.Second},
		{"LOGIN_MAX_BACKOFF", 5 * time.Minute},
	} {
		t.Run(tc.key, func(t *testing.T) {
			setEnv(t, map[string]string{tc.key: ""})
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			got := durationFieldByEnvName(cfg, tc.key)
			if got != tc.want {
				t.Errorf("%s=\"\": got %s, want the default %s", tc.key, got, tc.want)
			}
		})
	}
}

// durationFieldByEnvName reads the table above against the struct Load
// itself parses, rather than a second, driftable copy of the field list.
func durationFieldByEnvName(cfg Config, envName string) time.Duration {
	v := reflect.ValueOf(cfg)
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("env"), ",")
		if name == envName {
			return v.Field(i).Interface().(time.Duration)
		}
	}
	panic("no Config field tagged env:" + envName)
}

// TRUSTED_PROXIES has no default and trusts nothing when empty (#110): the
// connection's own address is the client, which is also right with no proxy.
func TestLoadTrustedProxies(t *testing.T) {
	t.Run("unset trusts nothing", func(t *testing.T) {
		setEnv(t, nil)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.TrustedProxies != "" || cfg.Trusted.Len() != 0 {
			t.Errorf("unset: %q parsed to %d entries, want none", cfg.TrustedProxies, cfg.Trusted.Len())
		}
	})
	t.Run("set but empty is accepted", func(t *testing.T) {
		setEnv(t, map[string]string{"TRUSTED_PROXIES": ""})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Trusted.Len() != 0 {
			t.Errorf("%d entries from an empty value", cfg.Trusted.Len())
		}
	})
	t.Run("a valid list is parsed", func(t *testing.T) {
		setEnv(t, map[string]string{"TRUSTED_PROXIES": "172.16.0.0/12, 192.168.0.0/16,fd00::2"})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Trusted.Len() != 3 {
			t.Errorf("parsed %d entries, want 3", cfg.Trusted.Len())
		}
	})
	for _, tc := range []struct{ name, value, names string }{
		{"a bad entry is named", "172.16.0.0/12,bogus", "bogus"},
		{"an empty entry", "172.16.0.0/12,,10.0.0.0/8", "empty entry"},
		{"0.0.0.0/0 is refused", "0.0.0.0/0", "0.0.0.0/0"},
		{"::/0 is refused", "10.0.0.0/8,::/0", "::/0"},
		{"::ffff:0:0/96 is 0.0.0.0/0 and is refused", "::ffff:0:0/96", "::ffff:0:0/96"},
		{"a prefix too long", "10.0.0.0/33", "10.0.0.0/33"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, map[string]string{"TRUSTED_PROXIES": tc.value})
			_, err := Load()
			if err == nil {
				t.Fatalf("Load accepted TRUSTED_PROXIES=%q", tc.value)
			}
			if !strings.Contains(err.Error(), tc.names) {
				t.Errorf("error %q does not name %q", err, tc.names)
			}
		})
	}
}

// LoadFrom with a map must not read the process environment (the conformance
// profiles rely on it), and Load (a nil map) must still read it.
func TestLoadFromIgnoresTheProcessEnvironmentAndLoadReadsIt(t *testing.T) {
	setEnv(t, map[string]string{"DATABASE_PATH": "/from/process.db", "PORT": "1"})

	cfg, err := LoadFrom(map[string]string{"DATABASE_PATH": "/from/map.db"})
	if err != nil {
		t.Fatalf("LoadFrom: %v", err)
	}
	if cfg.DatabasePath != "/from/map.db" {
		t.Errorf("LoadFrom DatabasePath = %q, want the map's", cfg.DatabasePath)
	}
	if cfg.Port == 1 {
		t.Errorf("LoadFrom read PORT from the process environment")
	}

	cfg, err = Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.DatabasePath != "/from/process.db" || cfg.Port != 1 {
		t.Errorf("Load = %q, %d; want the process environment's", cfg.DatabasePath, cfg.Port)
	}
}
