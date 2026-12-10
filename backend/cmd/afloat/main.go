// Command afloat is the backend: the implementation of contract/openapi.yaml
// (BOOTSTRAP.md §2).
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	// Embeds the IANA zone database (about 450 KB) as a floor, not a pin:
	// time.LoadLocation tries the host's zoneinfo first and falls back to this.
	// A scratch or distroless image has no zoneinfo, and without it every valid
	// time_zone would answer VALIDATION. The trajectory slice resolves zones on
	// every read, and needs at least the same set.
	_ "time/tzdata"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/category"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/expense"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/httpserver"
	"github.com/kerti/afloat/backend/internal/invitation"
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
// than the handler timeout. Both come from HTTP_WRITE_TIMEOUT (#30), but they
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

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stderr, commands{serve: serve, healthcheck: healthcheck}))
}

// commands are the subcommand bodies, passed in so the dispatcher can be tested
// without starting a server.
type commands struct {
	serve       func() int
	healthcheck func() int
}

const usage = "usage: afloat [serve|healthcheck]\n"

// dispatch is the whole command line: a plain switch on the first argument, no
// CLI library (BOOTSTRAP.md section 14.4). No argument means serve, so `go run
// ./cmd/afloat` and scripts/conformance.sh keep working. Anything else, an
// unknown subcommand or an argument a subcommand does not take, prints usage
// and exits 2.
func dispatch(args []string, stderr io.Writer, cmds commands) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if len(args) == 0 {
		switch cmd {
		case "serve":
			return cmds.serve()
		case "healthcheck":
			return cmds.healthcheck()
		}
	}
	_, _ = io.WriteString(stderr, usage)
	return 2
}

// serve is `afloat serve`: run the server until it is told to stop.
func serve() int {
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		return 1
	}
	return 0
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		// Logging is not configured yet, so this one goes to stderr directly.
		return err
	}
	slog.SetDefault(newLogger(cfg))
	logTrustedProxies(slog.Default(), cfg)

	// Cancelled on SIGINT/SIGTERM, which starts graceful shutdown below.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := sqlite.CheckWritableDir(cfg.DatabasePath); err != nil {
		return err
	}
	sqlDB, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return err
	}
	defer func() {
		if err := sqlDB.Close(); err != nil {
			slog.Warn("close the database", "err", err)
		}
	}()

	if err := prepareSchema(ctx, cfg, sqlDB); err != nil {
		return err
	}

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

	handler := httpserver.New(httpserver.Deps{
		Auth: auth.New(auth.Deps{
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
		}),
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
		}),
		// The same variable newHTTPServer derives the write deadline from: one
		// bound on how long a handler may run, not a second literal that could
		// drift from it (#30).
		HandlerTimeout: cfg.WriteTimeout,
		Web:            frontend,
	})

	srv := newHTTPServer(cfg, handler)

	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "port", cfg.Port, "version", cfg.Version)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("serve: %w", err)
	case <-ctx.Done():
	}

	// Let in-flight requests finish rather than cutting them off mid-write.
	slog.Info("shutting down", "timeout", cfg.ShutdownTimeout)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	slog.Info("stopped")
	return nil
}

// prepareSchema migrates when AUTO_MIGRATE says so, then checks the schema
// against the one this binary's baseline creates, whatever AUTO_MIGRATE says
// (BOOTSTRAP.md section 7.1): goose records version numbers and nothing else,
// so it cannot tell a database on an older baseline from a current one. A
// mismatch is an error and the server does not start.
func prepareSchema(ctx context.Context, cfg config.Config, sqlDB *sql.DB) error {
	if cfg.AutoMigrate {
		if err := sqlite.Migrate(ctx, sqlDB); err != nil {
			return fmt.Errorf("migrate: %w", err)
		}
	} else {
		slog.Warn("AUTO_MIGRATE is off; migrations are not applied, but the schema is still checked")
	}
	if err := sqlite.CheckSchema(ctx, sqlDB); err != nil {
		return err
	}
	slog.Info("schema matches this version")
	return nil
}

func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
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

// logTrustedProxies says how many proxies the instance trusts to name the
// client (#110): the count, never the entries, which describe the operator's
// network. Zero is the safe default, and it is worth a line either way: behind
// a reverse proxy, zero means every visitor shares one rate-limit key.
func logTrustedProxies(l *slog.Logger, cfg config.Config) {
	l.Info("trusted proxies", "count", cfg.Trusted.Len())
}

func newLogger(cfg config.Config) *slog.Logger {
	var level slog.Level
	switch cfg.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: level}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}
