// Command afloat is the backend: the implementation of contract/openapi.yaml
// (BOOTSTRAP.md §2).
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	// Embeds the IANA zone database (about 450 KB) as a floor, not a pin:
	// time.LoadLocation tries the host's zoneinfo first and falls back to this.
	// A scratch or distroless image has no zoneinfo, and without it every valid
	// time_zone would answer VALIDATION. The trajectory slice resolves zones on
	// every read, and needs at least the same set.
	_ "time/tzdata"

	"github.com/kerti/afloat/backend/internal/app"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

func main() {
	os.Exit(dispatch(os.Args[1:], os.Stderr, commands{serve: serve, healthcheck: healthcheck, resetPassword: resetPassword, restore: restore}))
}

// commands are the subcommand bodies, passed in so the dispatcher can be tested
// without starting a server.
type commands struct {
	serve       func() int
	healthcheck func() int
	// resetPassword is given the arguments after its name, and judges them
	// itself, as restore does: they are the two subcommands that take any.
	resetPassword func(args []string) int
	// restore is `afloat restore <file>`.
	restore func(args []string) int
}

const usage = "usage: afloat [serve|healthcheck|reset-password <email>|restore <file>]\n"

// dispatch is the whole command line: a plain switch on the first argument, no
// CLI library (BOOTSTRAP.md section 14.4). No argument means serve, so `go run
// ./cmd/afloat` keeps working. Each subcommand is handed the arguments after
// its name: serve and healthcheck take none and refuse any, and
// reset-password and restore read their own. An unknown subcommand, or an argument a
// subcommand does not take, prints usage and exits 2.
func dispatch(args []string, stderr io.Writer, cmds commands) int {
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	switch cmd {
	case "serve":
		if len(args) == 0 {
			return cmds.serve()
		}
	case "healthcheck":
		if len(args) == 0 {
			return cmds.healthcheck()
		}
	case "reset-password":
		return cmds.resetPassword(args)
	case "restore":
		return cmds.restore(args)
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

	// Here and not in config.Load, so `healthcheck`, `reset-password` and
	// `restore`, which have no scheduler, never refuse on it (ADR 0009, M24).
	scheduleMinute, err := cfg.ParseScheduleMinute()
	if err != nil {
		return err
	}

	// The mail settings are judged here for the same reason: a host with no port
	// or sender, or a bad limit, refuses this boot and no other (ADR 0009).
	mail, err := cfg.ParseMail()
	if err != nil {
		return err
	}
	mailer, err := app.NewMailer(mail)
	if err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	logMail(slog.Default(), mail)
	// Backups by mail (#380) and the Alerts (#379) take it from here. The demo
	// (#223) must pass NewMailer a Mail that is off.

	// Cancelled on SIGINT/SIGTERM, which starts graceful shutdown below.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := sqlite.CheckWritableDir(cfg.DatabasePath); err != nil {
		return err
	}
	// Here and not in config.Load, so `healthcheck` and `reset-password` never
	// ask for a volume they do not use. An unwritable directory refuses boot and
	// names itself: every Backup would otherwise fail at its first write, and the
	// operator would learn it from a missing file (ADR 0007, G5).
	if err := backup.CheckWritableDir(cfg.BackupDir); err != nil {
		return fmt.Errorf("AFLOAT_BACKUP_DIR: %w", err)
	}
	// The temporary files a crash left go first: before the database copy, which
	// a half-written one could crowd off a tight volume, and before the scheduler
	// and the listener, so nothing is writing one while they are swept.
	backup.NewStore(cfg.BackupDir).SweepTemp()
	// The same for the off-site settings' own: a crash between a save's temp file
	// and its rename leaves the plaintext keys in a file nothing reads again.
	offsite.SweepTemps(offsite.DirFor(cfg.DatabasePath))
	sqlDB, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return describeDamage(cfg.DatabasePath, err)
	}
	defer func() {
		if err := sqlDB.Close(); err != nil {
			slog.Warn("close the database", "err", err)
		}
	}()

	// Before anything is copied or migrated (#427): serving a damaged file would
	// put new rows on pages SQLite cannot read, and the database copy would keep
	// the damage in place of a sound copy.
	if err := sqlite.QuickCheck(ctx, sqlDB); err != nil {
		return describeDamage(cfg.DatabasePath, err)
	}

	if err := app.PrepareSchema(ctx, cfg, sqlDB, time.Now); err != nil {
		return err
	}

	// One Backup service for the routes and the scheduler: Take a Backup now is a
	// request asking the scheduler's one goroutine, which writes every scheduled
	// and manual Backup. The scheduler runs on the application's clock, one pass
	// at AFLOAT_SCHEDULE_MINUTE of every hour and none at boot. Its passes stop on
	// the signal; it serves presses until the request drain below is over, and is
	// joined before the database closes (deferred after it, so it runs first). The
	// off-site uploader runs beside it, one goroutine, and is joined with it under
	// the same budget: it only lists at boot, uploads when the scheduler's pass or
	// a Member kicks it, and never touches the database, so a straggler corrupts
	// nothing, and a cancelled context aborts the PUT in flight.
	backups := app.NewBackups(cfg, sqlDB, time.Now)
	// With mail off nothing is configured, so nothing is ever due.
	if mail.Enabled {
		backups.ConfigureMail(app.MailConfig(mail, mailer))
	}
	schedCtx, stopSched := context.WithCancel(ctx)
	drained := make(chan struct{})
	schedDone := backup.NewScheduler(backups, backup.Ticks(schedCtx, scheduleMinute, time.Now)).Start(schedCtx, drained)
	uploadDone := make(chan struct{})
	go func() {
		defer close(uploadDone)
		backups.Offsite().Run(schedCtx)
	}()
	// The mailer too, woken by each scheduler pass, in a goroutine of its own so
	// that SMTP never holds the scheduler. It does read the database, so it is
	// joined before the database closes; a cancelled context aborts its send.
	mailDone := make(chan struct{})
	go func() {
		defer close(mailDone)
		backups.RunMail(schedCtx)
	}()
	defer func() {
		stopSched()
		// The drain is over, finished or out of time: no press can follow.
		close(drained)
		// A staged file is of no use to the next process, and a decrypted one
		// should not wait on disk for its boot sweep.
		backups.CloseStaging()
		budget, cancel := context.WithTimeout(context.Background(), backgroundStopBudget)
		defer cancel()
		// Alerts in flight, waited for before the database closes. A request
		// starts them, and those are over, and so does the uploader, so no more
		// are taken only once it has stopped.
		alertsDone := closeAfter(uploadDone, backups.CloseAlerts)
		awaitStopped(budget, slog.Default(), backgroundStopBudget,
			stopper{"backup scheduler", schedDone}, stopper{"off-site uploader", uploadDone}, stopper{"mail sender", mailDone},
			stopper{"alert mail sender", alertsDone})
	}()

	srv := app.NewHTTPServer(cfg, app.NewHandlerWith(cfg, sqlDB, backups))

	// Bound here and not inside ListenAndServe, so the boot marker advances only
	// once the schema is ready and the port is taken: a boot that dies before
	// then has not "got all the way through" (ADR 0007).
	ln, err := net.Listen("tcp", srv.Addr)
	if err != nil {
		return fmt.Errorf("serve: %w", err)
	}
	if cfg.AutoMigrate {
		backup.MarkBooted(cfg.BackupDir, cfg.Version)
	}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("listening", "port", cfg.Port, "version", cfg.Version)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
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

// describeDamage tells the operator which file is damaged and where the way out
// is written. An error that is no sign of damage is returned as it is.
func describeDamage(path string, err error) error {
	if !sqlite.IsDamage(err) {
		return err
	}
	return fmt.Errorf("the database at %s is damaged, so it is not used; restore from a Backup (SELF-HOSTING.md, If the database is damaged): %w", path, err)
}

// logTrustedProxies says how many proxies the instance trusts to name the
// client (#110): the count, never the entries, which describe the operator's
// network. Zero is the safe default, and it is worth a line either way: behind
// a reverse proxy, zero means every visitor shares one rate-limit key.
// stopper is a background goroutine the process waits for on the way out.
type stopper struct {
	name string
	done <-chan struct{}
}

// closeAfter calls stop once first has closed, and returns a channel that closes
// when what stop returned has.
func closeAfter(first <-chan struct{}, stop func() <-chan struct{}) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-first
		<-stop()
	}()
	return done
}

// backgroundStopBudget is what the background jobs get once the request drain
// is over, fixed and apart from AFLOAT_SHUTDOWN_TIMEOUT as Uruni's scheduler
// budget is (#430), so a stop takes at most that timeout plus this, and the
// compose file's grace period can be stated against it.
const backgroundStopBudget = 10 * time.Second

// awaitStopped waits for each goroutine in turn until the budget runs out, and
// names those still running then. One already stopped is never named, even when
// the budget ended in the same instant: a select over both ready cases chooses
// at random, and would report a clean stop as a slow one.
func awaitStopped(budget context.Context, l *slog.Logger, timeout time.Duration, stops ...stopper) {
	for _, s := range stops {
		select {
		case <-s.done:
			continue
		default:
		}
		select {
		case <-s.done:
		case <-budget.Done():
			select {
			case <-s.done:
			default:
				l.Warn("the "+s.name+" did not stop in time", "timeout", timeout)
			}
		}
	}
}

func logTrustedProxies(l *slog.Logger, cfg config.Config) {
	l.Info("trusted proxies", "count", cfg.Trusted.Len())
}

// logMail says whether mail is on and nothing else (ADR 0009): the host, the
// sender, the user and the password are the operator's.
func logMail(l *slog.Logger, m config.Mail) {
	l.Info("mail", "enabled", m.Enabled)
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
