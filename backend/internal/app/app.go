// Package app assembles the server from a Config and an open database: the
// one place the handler stack, the http.Server settings and the boot-time
// schema step are built, so the binary and the in-process conformance suite
// (internal/conformance) run the same assembly and not two copies of it.
package app

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/category"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/expense"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/httpserver"
	"github.com/kerti/afloat/backend/internal/invitation"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/pocket"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/txguard"
	"github.com/kerti/afloat/backend/internal/web"
)

// Short and fixed: no legitimate client needs longer to send its headers, and
// leaving it at Go's default of "however long ReadTimeout is" keeps a goroutine
// per stalled connection.
const readHeaderTimeout = 5 * time.Second

// writeTimeoutGrace is how much longer the connection's write deadline runs
// than the handler timeout. Both come from AFLOAT_HTTP_WRITE_TIMEOUT (#30), but they
// cannot be equal: http.Server starts its deadline when the headers are read,
// before middleware.Timeout starts its own, so the write deadline would always
// pass first and the handler's 503 would be dropped with the connection. The
// grace is the time that answer has to reach the client.
const writeTimeoutGrace = 5 * time.Second

// maxHeaderBytes caps the request line plus headers (#92), well below
// net/http's 1 MiB default: self-hosting means there may be no proxy in front
// to cap them. 8 KiB is the common proxy and server default, and nothing
// Afloat reads comes close - the session cookie is 58 bytes, a stored
// User-Agent at most 512 code points. A fixed constant, not a §12 variable,
// like the Argon2 cap. net/http reads up to 4 KiB past it (read-buffer slop),
// so a request line plus headers up to 8 KiB is always accepted and anything
// past 12 KiB is refused; in between passes. The 431 is net/http's own,
// before any handler runs.
const maxHeaderBytes = 8 << 10

// NewBackups is the Backup service over sqlDB: what the routes and the scheduler
// both go through, so it is built once and handed to both. Take a Backup now is
// served only while a scheduler over it is running (backup.Scheduler.Start),
// which is the caller's to start and join. now is the application's clock, and
// `serve` passes time.Now.
func NewBackups(cfg config.Config, sqlDB *sql.DB, now func() time.Time) *backup.Service {
	return NewBackupsWith(cfg, sqlDB, now, nil)
}

// NewBackupsWith is NewBackups with the client for an off-site destination
// handed in: nil is the real S3 client, and a test or the conformance suite
// hands a fake behind the same seam, so nothing in either ever connects. The
// off-site settings file is beside the database, in its own directory
// (ADR 0007, S1), never in AFLOAT_BACKUP_DIR.
func NewBackupsWith(cfg config.Config, sqlDB *sql.DB, now func() time.Time, dial backup.Dialer) *backup.Service {
	pool := txguard.Wrap(sqlDB)
	return backup.NewService(backup.Deps{
		Querier:     db.New(pool),
		Beginner:    pool,
		Check:       func(ctx context.Context) error { return sqlite.QuickCheck(ctx, pool) },
		Dir:         cfg.BackupDir,
		Now:         now,
		AppVersion:  cfg.Version,
		OffsiteDir:  offsite.DirFor(cfg.DatabasePath),
		OffsiteDial: dial,
	})
}

// NewMailer is the Mailer the settings ask for: the SMTP mailer when mail is on,
// the no-op when it is off (ADR 0009). The demo (AFLOAT_DEMO, #223) passes a Mail
// that is off whatever is configured, and builds its handler with MailEnabled
// false, so nothing it holds can send.
func NewMailer(m config.Mail) (email.Mailer, error) {
	if !m.Enabled {
		return email.NewNoopMailer(), nil
	}
	return email.NewSMTPMailer(email.SMTPConfig{
		Host: m.Host, Port: m.Port, Username: m.Username, Password: m.Password, From: m.From,
	})
}

// MailConfig is what the Backup service needs to mail Backups, from the judged
// mail settings and the Mailer NewMailer built from them.
func MailConfig(m config.Mail, mailer email.Mailer) backup.MailConfig {
	return backup.MailConfig{Mailer: mailer, MaxAttachmentBytes: m.MaxAttachmentBytes, SendNowGap: m.SendNowGap}
}

// NewHandler is the whole HTTP stack over sqlDB, which must already be open and
// prepared (PrepareSchema), with a Backup service of its own and no scheduler, so
// POST /backups answers 500. `serve` builds the service itself (NewBackups) and
// uses NewHandlerWith, so the scheduler and the routes share one.
func NewHandler(cfg config.Config, sqlDB *sql.DB) http.Handler {
	return NewHandlerWith(cfg, sqlDB, NewBackups(cfg, sqlDB, time.Now))
}

// NewHandlerWith is NewHandler over a Backup service the caller holds.
func NewHandlerWith(cfg config.Config, sqlDB *sql.DB, backups *backup.Service) http.Handler {
	// The one connection (internal/sqlite) means a call to the pool from inside
	// a transaction would wait for the connection its own caller holds. The
	// Querier is wrapped so such a call is an error, and the same wrapper is the
	// Beginner, which refuses a second transaction on a marked context
	// (internal/txguard).
	pool := txguard.Wrap(sqlDB)
	queries := db.New(pool)

	// nil when the binary was built without `make frontend-build`.
	frontend := web.Handler()
	if frontend == nil {
		slog.Warn("no frontend embedded; serving the API only (run make frontend-build before go build)")
	}

	authHandlers := auth.New(auth.Deps{
		Querier:            queries,
		Beginner:           pool,
		SessionTTL:         cfg.SessionTTL,
		SessionMaxLifetime: cfg.SessionMaxLifetime,
		CookieSecure:       cfg.CookieSecure,
		Now:                time.Now,
		FirstBackoff:       cfg.LoginFirstBackoff,
		MaxBackoff:         cfg.LoginMaxBackoff,
		FoundingDisabled:   cfg.FoundingDisabled,
		TrustedProxies:     cfg.Trusted,
		MailEnabled:        cfg.MailEnabled(),
	})

	return httpserver.New(httpserver.Deps{
		Auth:       authHandlers,
		Backup:     backup.NewHandlers(backups, authHandlers, authHandlers, backup.WithMailEnabled(cfg.MailEnabled())),
		Household:  household.New(household.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		Invitation: invitation.New(invitation.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		Pocket:     pocket.New(pocket.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		Budget:     budget.New(budget.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		Category:   category.New(category.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		Expense:    expense.New(expense.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		Dashboard:  dashboard.New(dashboard.Deps{Querier: queries, Beginner: pool, Now: time.Now}),
		System: system.New(system.Deps{
			Querier:          queries,
			Version:          cfg.Version,
			LocalEnabled:     cfg.AuthLocalEnabled,
			GoogleEnabled:    cfg.AuthGoogleEnabled,
			FoundingDisabled: cfg.FoundingDisabled,

			OffsiteNeedsAttention: backups.Offsite().NeedsAttention,
		}),
		// The same variable NewHTTPServer derives the write deadline from: one
		// bound on how long a handler may run, not a second literal that could
		// drift from it (#30).
		HandlerTimeout: cfg.WriteTimeout,
		Web:            frontend,
	})
}

// PrepareSchema migrates when AFLOAT_AUTO_MIGRATE says so, then checks the schema
// against the one this binary's baseline creates, whatever AFLOAT_AUTO_MIGRATE says
// (BOOTSTRAP.md section 7.1): goose records version numbers and nothing else,
// so it cannot tell a database on an older baseline from a current one. A
// mismatch is an error and the server does not start.
//
// Before it migrates a database that already has a schema it writes the database
// copy the operator rolls back to (ADR 0007, the database copy before an
// upgrade), on now, the application's clock; when the copy is due and cannot be
// written it refuses to migrate and touches nothing. AFLOAT_AUTO_MIGRATE off
// writes no copy, because nothing migrates.
func PrepareSchema(ctx context.Context, cfg config.Config, sqlDB *sql.DB, now func() time.Time) error {
	if cfg.AutoMigrate {
		pre := backup.PreUpgrade{DB: sqlDB, Path: cfg.DatabasePath, Dir: cfg.BackupDir, Version: cfg.Version, Now: now}
		if err := pre.Run(ctx); err != nil {
			return err
		}
		if err := sqlite.Migrate(ctx, sqlDB); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	} else {
		slog.Warn("AFLOAT_AUTO_MIGRATE is off; migrations are not applied, but the schema is still checked")
	}
	if err := sqlite.CheckSchema(ctx, sqlDB); err != nil {
		return err
	}
	slog.Info("schema matches this version")
	return nil
}

// NewHTTPServer is the binary's http.Server around handler: the conformance
// suite serves through it too, so its timeouts, header cap and OPTIONS *
// handling are the ones the cases see.
func NewHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:    net.JoinHostPort("", strconv.Itoa(cfg.Port)),
		Handler: handler,
		// Separate from ReadTimeout: this one bounds a client that opens a
		// connection and dribbles headers, which ReadTimeout does not cover.
		ReadHeaderTimeout: readHeaderTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ReadTimeout:       cfg.ReadTimeout,
		WriteTimeout:      cfg.WriteTimeout + writeTimeoutGrace,
		IdleTimeout:       cfg.IdleTimeout,
		// Without this, net/http answers OPTIONS * itself - a bare 200, never
		// reaching Handler - before optionsRefused (httpserver/middleware.go)
		// gets a chance to answer it the same flat 405 as every other OPTIONS
		// (#66).
		DisableGeneralOptionsHandler: true,
	}
}
