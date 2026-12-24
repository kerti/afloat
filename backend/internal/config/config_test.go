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
		"AFLOAT_DATABASE_PATH", "PORT", "AFLOAT_LOG_FORMAT", "AFLOAT_LOG_LEVEL", "AFLOAT_AUTO_MIGRATE",
		"AFLOAT_AUTH_LOCAL_ENABLED", "AFLOAT_AUTH_GOOGLE_ENABLED", "AFLOAT_COOKIE_SECURE", "AFLOAT_VERSION",
		"AFLOAT_HTTP_WRITE_TIMEOUT", "AFLOAT_LOGIN_FIRST_BACKOFF", "AFLOAT_LOGIN_MAX_BACKOFF", "AFLOAT_FOUNDING_DISABLED",
		"AFLOAT_TRUSTED_PROXIES", "AFLOAT_SCHEDULE_MINUTE",
		"AFLOAT_SMTP_HOST", "AFLOAT_SMTP_PORT", "AFLOAT_SMTP_USERNAME", "AFLOAT_SMTP_PASSWORD",
		"AFLOAT_EMAIL_FROM_ADDRESS", "AFLOAT_MAIL_MAX_ATTACHMENT_MB", "AFLOAT_MAIL_SEND_NOW_GAP_MINUTES",
	} {
		unsetForTest(t, k)
	}
	for _, k := range renamedSettings {
		unsetForTest(t, k)
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func unsetForTest(t *testing.T, k string) {
	t.Helper()
	if old, ok := os.LookupEnv(k); ok {
		t.Cleanup(func() { _ = os.Setenv(k, old) })
	}
	if err := os.Unsetenv(k); err != nil {
		t.Fatalf("unset %s: %v", k, err)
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
	setEnv(t, map[string]string{"AFLOAT_FOUNDING_DISABLED": "true"})

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !cfg.FoundingDisabled {
		t.Error("FoundingDisabled = false with AFLOAT_FOUNDING_DISABLED=true")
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
		setEnv(t, map[string]string{"AFLOAT_DATABASE_PATH": "/var/lib/afloat/a.db"})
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
		setEnv(t, map[string]string{"AFLOAT_DATABASE_PATH": ""})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.DatabasePath != "/data/afloat.db" {
			t.Errorf("DatabasePath = %q, want the default", cfg.DatabasePath)
		}
	})

	t.Run("blank", func(t *testing.T) {
		setEnv(t, map[string]string{"AFLOAT_DATABASE_PATH": "  "})
		if _, err := Load(); err == nil {
			t.Fatal("Load accepted a blank AFLOAT_DATABASE_PATH")
		}
	})
}

func TestLoadBackupDir(t *testing.T) {
	t.Run("absent is the container's path", func(t *testing.T) {
		setEnv(t, nil)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.BackupDir != "/backups" {
			t.Errorf("BackupDir = %q, want /backups", cfg.BackupDir)
		}
	})

	// Load never looks at the directory: `healthcheck` and `reset-password` load
	// the configuration too, and must not ask for a volume they do not use. The
	// refusal is `serve`'s (backup.CheckWritableDir).
	t.Run("set is used as given, and not looked at", func(t *testing.T) {
		setEnv(t, map[string]string{"AFLOAT_BACKUP_DIR": "/no/such/directory/anywhere"})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load refused a directory it should not look at: %v", err)
		}
		if cfg.BackupDir != "/no/such/directory/anywhere" {
			t.Errorf("BackupDir = %q", cfg.BackupDir)
		}
	})

	t.Run("empty is the default", func(t *testing.T) {
		setEnv(t, map[string]string{"AFLOAT_BACKUP_DIR": ""})
		cfg, err := Load()
		if err != nil || cfg.BackupDir != "/backups" {
			t.Fatalf("Load = %q, %v; want the default", cfg.BackupDir, err)
		}
	})

	t.Run("blank", func(t *testing.T) {
		setEnv(t, map[string]string{"AFLOAT_BACKUP_DIR": "  "})
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "AFLOAT_BACKUP_DIR") {
			t.Fatalf("Load = %v, want a refusal that names AFLOAT_BACKUP_DIR", err)
		}
	})
}

func TestLoadRejectsNoIdentityProvider(t *testing.T) {
	setEnv(t, map[string]string{
		"AFLOAT_AUTH_LOCAL_ENABLED":  "false",
		"AFLOAT_AUTH_GOOGLE_ENABLED": "false",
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
		{"log format", "AFLOAT_LOG_FORMAT", "xml"},
		{"log level", "AFLOAT_LOG_LEVEL", "verbose"},
		{"port", "PORT", "70000"},
		// 0 would cancel every request on arrival (#30), not disable the bound.
		{"zero write timeout", "AFLOAT_HTTP_WRITE_TIMEOUT", "0s"},
		{"negative write timeout", "AFLOAT_HTTP_WRITE_TIMEOUT", "-1s"},
		// No backoff at all is not a backoff, and below 1ms is not one a
		// caller could ever observe either (#69).
		{"zero first backoff", "AFLOAT_LOGIN_FIRST_BACKOFF", "0s"},
		{"negative first backoff", "AFLOAT_LOGIN_FIRST_BACKOFF", "-1s"},
		{"first backoff below 1ms", "AFLOAT_LOGIN_FIRST_BACKOFF", "999us"},
		// #69 second review: whitespace-only is not the same as unset (#69's empty-string
		// rule) - caarlos0/env's getOr only special-cases `value == ""`, so
		// this reaches time.ParseDuration and is refused like any other
		// unparseable spelling.
		{"first backoff is whitespace", "AFLOAT_LOGIN_FIRST_BACKOFF", "   "},
		{"first backoff is a tab", "AFLOAT_LOGIN_FIRST_BACKOFF", "\t"},
		// A cap below the first window: the second failure would wait less
		// than the first.
		{"max backoff below the first", "AFLOAT_LOGIN_MAX_BACKOFF", "500ms"},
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
	setEnv(t, map[string]string{"AFLOAT_LOGIN_FIRST_BACKOFF": "1ms"})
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
		{"AFLOAT_HTTP_READ_TIMEOUT", 30 * time.Second},
		{"AFLOAT_HTTP_WRITE_TIMEOUT", 60 * time.Second},
		{"AFLOAT_HTTP_IDLE_TIMEOUT", 120 * time.Second},
		{"AFLOAT_SHUTDOWN_TIMEOUT", 10 * time.Second},
		{"AFLOAT_SESSION_TTL", 720 * time.Hour},
		{"AFLOAT_SESSION_MAX_LIFETIME", 2160 * time.Hour},
		{"AFLOAT_LOGIN_FIRST_BACKOFF", time.Second},
		{"AFLOAT_LOGIN_MAX_BACKOFF", 5 * time.Minute},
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

// AFLOAT_TRUSTED_PROXIES has no default and trusts nothing when empty (#110): the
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
		setEnv(t, map[string]string{"AFLOAT_TRUSTED_PROXIES": ""})
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.Trusted.Len() != 0 {
			t.Errorf("%d entries from an empty value", cfg.Trusted.Len())
		}
	})
	t.Run("a valid list is parsed", func(t *testing.T) {
		setEnv(t, map[string]string{"AFLOAT_TRUSTED_PROXIES": "172.16.0.0/12, 192.168.0.0/16,fd00::2"})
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
			setEnv(t, map[string]string{"AFLOAT_TRUSTED_PROXIES": tc.value})
			_, err := Load()
			if err == nil {
				t.Fatalf("Load accepted AFLOAT_TRUSTED_PROXIES=%q", tc.value)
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
	setEnv(t, map[string]string{"AFLOAT_DATABASE_PATH": "/from/process.db", "PORT": "1"})

	cfg, err := LoadFrom(map[string]string{"AFLOAT_DATABASE_PATH": "/from/map.db"})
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

func TestOldNamesRefuseBoot(t *testing.T) {
	setEnv(t, nil)
	t.Setenv("COOKIE_SECURE", "")
	t.Setenv("DATABASE_PATH", "/x.db")

	for name, load := range map[string]func() error{
		"Load":     func() error { _, err := Load(); return err },
		"LoadPort": func() error { _, err := LoadPort(); return err },
	} {
		err := load()
		want := "renamed settings are set: DATABASE_PATH (now AFLOAT_DATABASE_PATH), COOKIE_SECURE (now AFLOAT_COOKIE_SECURE)"
		if err == nil || err.Error() != want {
			t.Errorf("%s error = %v, want %q", name, err, want)
		}
	}
}

func TestOldNamesRefuseBootEveryOne(t *testing.T) {
	for _, old := range renamedSettings {
		_, err := LoadFrom(map[string]string{old: ""})
		want := "renamed settings are set: " + old + " (now AFLOAT_" + old + ")"
		if err == nil || err.Error() != want {
			t.Errorf("%s: error = %v, want %q", old, err, want)
		}
	}
}

// bornPrefixed are the settings that never had an unprefixed name, so there is
// nothing to refuse: a setting added after #337 is born with its AFLOAT_ prefix.
// Naming each one here keeps the guard honest in both directions: a tag that is
// neither a renamed one nor named here is a rename someone forgot to list.
var bornPrefixed = []string{
	"BACKUP_DIR", "SCHEDULE_MINUTE",
	"SMTP_HOST", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD", "EMAIL_FROM_ADDRESS",
	"MAIL_MAX_ATTACHMENT_MB", "MAIL_SEND_NOW_GAP_MINUTES",
}

func TestRenamedListCoversEveryPrefixedTag(t *testing.T) {
	cfg := reflect.TypeOf(Config{})
	n := 0
	for i := 0; i < cfg.NumField(); i++ {
		if tag := cfg.Field(i).Tag.Get("env"); strings.HasPrefix(tag, "AFLOAT_") {
			n++
			name := strings.TrimPrefix(tag, "AFLOAT_")
			if contains(bornPrefixed, name) {
				if contains(renamedSettings, name) {
					t.Errorf("%s is both born prefixed and in renamedSettings", tag)
				}
				continue
			}
			if !contains(renamedSettings, name) {
				t.Errorf("%s has no old name in renamedSettings", tag)
			}
		}
	}
	if want := len(renamedSettings) + len(bornPrefixed); n != want {
		t.Errorf("%d prefixed tags, %d old names and %d born prefixed", n, len(renamedSettings), len(bornPrefixed))
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestScheduleMinuteDefaultsToTwenty(t *testing.T) {
	for name, set := range map[string]map[string]string{"unset": nil, "set but empty": {"AFLOAT_SCHEDULE_MINUTE": ""}} {
		t.Run(name, func(t *testing.T) {
			setEnv(t, set)
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if got, err := cfg.ParseScheduleMinute(); err != nil || got != 20 {
				t.Errorf("ParseScheduleMinute() = %d, %v, want 20", got, err)
			}
		})
	}
}

// The value is `serve`'s to judge, as AFLOAT_BACKUP_DIR's directory is: Load
// accepts whatever it is, so healthcheck, reset-password and restore never
// refuse on it.
func TestScheduleMinuteIsJudgedByServeAndNotByLoad(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
		ok    bool
	}{
		{"0", 0, true}, {"20", 20, true}, {"59", 59, true}, {"07", 7, true},
		{"-1", 0, false}, {"60", 0, false}, {"abc", 0, false}, {"1.5", 0, false}, {" ", 0, false}, {"20 ", 0, false}, {"+5", 0, false}, {"-0", 0, false},
	} {
		t.Run(tc.value, func(t *testing.T) {
			setEnv(t, map[string]string{"AFLOAT_SCHEDULE_MINUTE": tc.value})
			cfg, err := Load()
			if err != nil {
				t.Fatalf("Load refused %q: %v", tc.value, err)
			}
			got, err := cfg.ParseScheduleMinute()
			if tc.ok && (err != nil || got != tc.want) {
				t.Errorf("ParseScheduleMinute() = %d, %v, want %d", got, err, tc.want)
			}
			if !tc.ok && (err == nil || !strings.Contains(err.Error(), "AFLOAT_SCHEDULE_MINUTE")) {
				t.Errorf("ParseScheduleMinute() = %d, %v, want a refusal naming AFLOAT_SCHEDULE_MINUTE", got, err)
			}
		})
	}
}
