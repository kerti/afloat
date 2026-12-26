// Package config is the only package that reads the environment
// (docs/adr/go/0003). Everything else takes what it needs as a parameter.
package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"

	"github.com/kerti/afloat/backend/internal/clientip"
)

// Config is parsed once, in main, before anything else starts. A missing
// required value fails at boot rather than at the first request that needs it.
type Config struct {
	// The SQLite file the app owns (docs/adr/go/0006 R6). Its directory must be
	// writable by the process: SQLite creates the file, not the directory, and
	// writes beside it (the -wal and -shm files). The directory is checked at
	// boot (sqlite.CheckWritableDir), not here, so Load stays a function of the
	// environment alone.
	DatabasePath string `env:"AFLOAT_DATABASE_PATH" envDefault:"/data/afloat.db"`

	// The directory the Backups are written to (docs/adr/go/0007; BOOTSTRAP.md
	// §12): /backups in the image, a named volume of its own beside /data, and a
	// path a developer sets. Like the database's directory it must exist and be
	// writable by the process, and is checked at boot (backup.CheckWritableDir,
	// in `serve`), not here, so Load stays a function of the environment alone
	// and `healthcheck` and `reset-password` never ask for the volume.
	BackupDir string `env:"AFLOAT_BACKUP_DIR" envDefault:"/backups"`

	// The minute of every hour, in UTC, at which the scheduler's pass runs (ADR
	// 0009, M24): spaced from the other apps and instances on one box so their
	// passes, and the scrypt of their uploads, do not meet in memory. A string
	// here, and judged by ParseScheduleMinute in `serve`, so that a bad value
	// refuses that boot and never `healthcheck`, `reset-password` or `restore`,
	// which read this struct and have no scheduler.
	ScheduleMinute string `env:"AFLOAT_SCHEDULE_MINUTE" envDefault:"20"`

	// Mail (ADR 0009; BOOTSTRAP.md §12). The host unset means mail is off. Every
	// value is a string here and judged by ParseMail in `serve`, so that a bad or
	// missing one refuses that boot and never `healthcheck`, `reset-password` or
	// `restore`, which read this struct and send nothing. The password is in
	// this struct: nothing may print the struct or any of these values.
	SMTPHost         string `env:"AFLOAT_SMTP_HOST"`
	SMTPPort         string `env:"AFLOAT_SMTP_PORT"`
	SMTPUsername     string `env:"AFLOAT_SMTP_USERNAME"`
	SMTPPassword     string `env:"AFLOAT_SMTP_PASSWORD"`
	EmailFromAddress string `env:"AFLOAT_EMAIL_FROM_ADDRESS"`
	// A megabyte is 1,048,576 bytes, as the Backup's caps are counted.
	MailMaxAttachmentMB string `env:"AFLOAT_MAIL_MAX_ATTACHMENT_MB" envDefault:"20"`
	// Whole minutes after a Member's last mail, a scheduled one included, before
	// Send a Backup now mails them again; 0 is no limit.
	MailSendNowGapMinutes string `env:"AFLOAT_MAIL_SEND_NOW_GAP_MINUTES" envDefault:"10"`

	// 16730 per ADR-052's port grid (BOOTSTRAP.md §1): the front door, the
	// port the binary serves everything on in release and in the image. The
	// development Go server is 16731 behind Vite, which `make backend-dev`
	// sets itself.
	Port int `env:"PORT" envDefault:"16730"`

	// text for a terminal, json for anywhere logs are collected.
	LogFormat string `env:"AFLOAT_LOG_FORMAT" envDefault:"text"`
	LogLevel  string `env:"AFLOAT_LOG_LEVEL" envDefault:"info"`

	// Applied by the binary on boot, mirroring Balances. Disable only to run a
	// server against a database migrated by something else — a second process
	// on an already-migrated database, say, which is a debugging move and not a
	// deployment.
	AutoMigrate bool `env:"AFLOAT_AUTO_MIGRATE" envDefault:"true"`

	// ReadTimeout bounds a slow request body, WriteTimeout a slow reader, and
	// IdleTimeout an idle keep-alive connection. Self-hosting means there may be
	// no proxy in front, so these are the only defence against a client holding
	// a goroutine open indefinitely.
	ReadTimeout     time.Duration `env:"AFLOAT_HTTP_READ_TIMEOUT" envDefault:"30s"`
	WriteTimeout    time.Duration `env:"AFLOAT_HTTP_WRITE_TIMEOUT" envDefault:"60s"`
	IdleTimeout     time.Duration `env:"AFLOAT_HTTP_IDLE_TIMEOUT" envDefault:"120s"`
	ShutdownTimeout time.Duration `env:"AFLOAT_SHUTDOWN_TIMEOUT" envDefault:"10s"`

	// Which identity providers are live. Local is the only one built (PRD S2a);
	// Google is planned and additive (PRD §4.1), and the flag exists so enabling
	// it later is configuration rather than a new concept. GET /auth/methods
	// reports these so the client renders only what works.
	AuthLocalEnabled  bool `env:"AFLOAT_AUTH_LOCAL_ENABLED" envDefault:"true"`
	AuthGoogleEnabled bool `env:"AFLOAT_AUTH_GOOGLE_ENABLED" envDefault:"false"`

	// Whether a new Household may be founded here. While it is false, registration
	// and the gate are open to anyone who reaches the instance, so an operator
	// founds their own Household first, then sets this (BOOTSTRAP.md §12). Set,
	// registration is refused 403 FOUNDING_DISABLED, and so is the commit at the
	// gate; joining by an Invitation and sign-in are unaffected. It reports
	// through GET /auth/methods as founding_open.
	FoundingDisabled bool `env:"AFLOAT_FOUNDING_DISABLED" envDefault:"false"`

	// SessionTTL is the sliding window, refreshed once a session is past half
	// its life rather than on every request. SessionMaxLifetime is the absolute
	// cap measured from creation: without it a stolen cookie stays valid
	// indefinitely on continued use (BOOTSTRAP.md §5.1).
	SessionTTL         time.Duration `env:"AFLOAT_SESSION_TTL" envDefault:"720h"`
	SessionMaxLifetime time.Duration `env:"AFLOAT_SESSION_MAX_LIFETIME" envDefault:"2160h"`

	// The login backoff (BOOTSTRAP.md §5.1): LoginFirstBackoff after the first
	// failure, doubling per failure after it, capped at LoginMaxBackoff. The
	// curve these defaults produce is contract/testdata/login_backoff.json.
	LoginFirstBackoff time.Duration `env:"AFLOAT_LOGIN_FIRST_BACKOFF" envDefault:"1s"`
	LoginMaxBackoff   time.Duration `env:"AFLOAT_LOGIN_MAX_BACKOFF" envDefault:"5m"`

	// Off only for local development over plain HTTP. Every deployment leaves it
	// on — a session cookie without Secure travels in clear (BOOTSTRAP.md §5.1).
	CookieSecure bool `env:"AFLOAT_COOKIE_SECURE" envDefault:"true"`

	// TrustedProxies is the operator's list of reverse proxies whose
	// X-Forwarded-For is believed (BOOTSTRAP.md §12, #110). No default: empty
	// trusts nothing, so the connection's own address keys the rate limiter.
	// A bad entry fails boot (Load), and a /0 prefix is refused.
	TrustedProxies string `env:"AFLOAT_TRUSTED_PROXIES"`

	// Trusted is TrustedProxies parsed, by Load. Not read from the
	// environment: a caller that builds a Config by hand gets the zero value,
	// which trusts nothing.
	Trusted clientip.Trusted

	// Version is stamped at build time via -ldflags and reported by GET /health.
	Version string `env:"AFLOAT_VERSION" envDefault:"dev"`
}

// Load parses the environment and rejects a configuration that cannot serve.
func Load() (Config, error) { return LoadFrom(nil) }

// LoadFrom is Load over the variables in environ instead of the process's, so a
// test can state a whole configuration without touching its own environment.
// Defaults and validation are the same ones. A nil environ reads the process's
// environment.
func LoadFrom(environ map[string]string) (Config, error) {
	if err := checkRenamed(environ); err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := env.ParseWithOptions(&cfg, env.Options{Environment: environ}); err != nil {
		return Config{}, fmt.Errorf("parse environment: %w", err)
	}
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	trusted, err := clientip.Parse(cfg.TrustedProxies)
	if err != nil {
		return Config{}, err
	}
	cfg.Trusted = trusted
	return cfg, nil
}

// ParseScheduleMinute is AFLOAT_SCHEDULE_MINUTE as an integer from 0 to 59, 20
// when it is set and empty. Anything else refuses `serve`'s boot, and only that.
func (c Config) ParseScheduleMinute() (int, error) {
	if c.ScheduleMinute == "" {
		return 20, nil
	}
	n, err := strconv.Atoi(c.ScheduleMinute)
	if err != nil || n < 0 || n > 59 || strings.Trim(c.ScheduleMinute, "0123456789") != "" {
		return 0, fmt.Errorf("AFLOAT_SCHEDULE_MINUTE %q: want a whole number from 0 to 59", c.ScheduleMinute)
	}
	return n, nil
}

func (c Config) validate() error {
	// An empty value passes parsing (the default only applies to an unset
	// variable), and would fail at open time instead: the exact late failure this
	// package exists to prevent.
	if strings.TrimSpace(c.DatabasePath) == "" {
		return fmt.Errorf("AFLOAT_DATABASE_PATH is empty")
	}
	if strings.TrimSpace(c.BackupDir) == "" {
		return fmt.Errorf("AFLOAT_BACKUP_DIR is empty")
	}
	// A server nobody can sign in to is a misconfiguration, not a runtime
	// surprise to discover at the login screen.
	if !c.AuthLocalEnabled && !c.AuthGoogleEnabled {
		return fmt.Errorf("no identity provider enabled: set AFLOAT_AUTH_LOCAL_ENABLED or AFLOAT_AUTH_GOOGLE_ENABLED")
	}
	if err := validatePort(c.Port); err != nil {
		return err
	}
	switch c.LogFormat {
	case "text", "json":
	default:
		return fmt.Errorf("AFLOAT_LOG_FORMAT %q: want text or json", c.LogFormat)
	}
	// A cap shorter than the window would expire every session early and make
	// the sliding refresh pointless.
	if c.SessionMaxLifetime < c.SessionTTL {
		return fmt.Errorf("AFLOAT_SESSION_MAX_LIFETIME (%s) is shorter than AFLOAT_SESSION_TTL (%s)",
			c.SessionMaxLifetime, c.SessionTTL)
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("AFLOAT_LOG_LEVEL %q: want debug, info, warn or error", c.LogLevel)
	}
	// A zero or sub-millisecond first window is not a backoff a caller could
	// ever observe (#69): time.Duration can express nanoseconds, but nothing
	// in the login path resolves that finely, so a value that
	// small is indistinguishable from no backoff at all. A cap below the
	// floor would also make the second failure's window shorter than the
	// first's.
	if c.LoginFirstBackoff < time.Millisecond {
		return fmt.Errorf("AFLOAT_LOGIN_FIRST_BACKOFF (%s) must be at least 1ms", c.LoginFirstBackoff)
	}
	if c.LoginMaxBackoff < c.LoginFirstBackoff {
		return fmt.Errorf("AFLOAT_LOGIN_MAX_BACKOFF (%s) is shorter than AFLOAT_LOGIN_FIRST_BACKOFF (%s)",
			c.LoginMaxBackoff, c.LoginFirstBackoff)
	}
	// http.Server reads 0 as "no timeout", but the same value also feeds
	// middleware.Timeout (#30), where 0 is a deadline already passed: every
	// request would be cancelled on arrival. Refused at boot.
	if c.WriteTimeout <= 0 {
		return fmt.Errorf("AFLOAT_HTTP_WRITE_TIMEOUT (%s) must be positive", c.WriteTimeout)
	}
	return nil
}
