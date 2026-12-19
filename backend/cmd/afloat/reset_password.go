package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

const resetUsage = "usage: afloat reset-password <email>\n" +
	"The new password is read from the terminal (twice, without echo) or, when standard input is a pipe,\n" +
	"from its first line. It is never an argument.\n"

// maxPasswordLineBytes bounds what is read from a pipe: the longest password
// the policy allows (1024 runes, four bytes each) and its line ending. A longer
// line is refused as too long without being held.
const maxPasswordLineBytes = 4*1024 + 2

// resetEnv is everything reset-password touches outside the database, so a
// test can drive the whole command: the process's streams, the clock, the
// configuration and the terminal.
type resetEnv struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	// prompt asks for one password without echo. It is nil when standard input
	// is not a terminal, which is what makes the command read a line instead.
	prompt     func(label string) (string, error)
	loadConfig func() (config.Config, error)
	now        func() time.Time
	// wrapBegin, when set, wraps the transaction opener the write goes
	// through. Nil in the binary; a test uses it to break a statement or to
	// change the database between the lookup and the transaction.
	wrapBegin func(inner beginner) beginner
}

// beginner opens the write transaction: *txguard.Pool, which is BEGIN IMMEDIATE.
type beginner interface {
	Begin(ctx context.Context) (txguard.Tx, error)
}

// resetPassword is `afloat reset-password <email>`: the operator's way back in
// (BOOTSTRAP.md section 5, PRD S2b). It runs on the instance, against the
// server's own database file, and has no network surface.
func resetPassword(args []string) int {
	env := resetEnv{
		stdin:      os.Stdin,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		loadConfig: config.Load,
		now:        time.Now,
	}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		env.prompt = terminalPrompt(fd, os.Stderr)
	}
	return runResetPassword(context.Background(), args, env)
}

// abortSignals end a prompt. A terminal left with echo off is the cost of
// letting the default action run, so each of them puts the state back first and
// the command exits 128+signal. SIGTSTP is among them on purpose: suspending
// would leave the shell silent until the command is resumed, and a half-typed
// password is not worth keeping, so Ctrl-Z cancels, as Ctrl-C does.
var abortSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGQUIT, syscall.SIGTSTP}

// terminalPrompt reads one line from the terminal on fd with echo off. x/term
// puts the terminal back when the read returns, but a signal kills the process
// before it does, which would leave the operator's shell silent: so the
// terminal's state is restored first.
func terminalPrompt(fd int, stderr io.Writer) func(string) (string, error) {
	return func(label string) (string, error) {
		saved, err := term.GetState(fd)
		if err != nil {
			return "", err
		}
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, abortSignals...)
		finished := make(chan struct{})
		defer func() {
			signal.Stop(signals)
			close(finished)
		}()
		go func() {
			select {
			case sig := <-signals:
				_ = term.Restore(fd, saved)
				_, _ = io.WriteString(stderr, "\n")
				code := 130
				if n, ok := sig.(syscall.Signal); ok {
					code = 128 + int(n)
				}
				os.Exit(code)
			case <-finished:
			}
		}()
		_, _ = io.WriteString(stderr, label)
		pw, err := term.ReadPassword(fd)
		_, _ = io.WriteString(stderr, "\n")
		return string(pw), err
	}
}

// What the operator is told, and none of it carries a password or a hash.
var (
	errNoSuchUser   = errors.New("no active account has that email address")
	errNoCredential = errors.New("that account has no local credential, so there is no password to reset (a reset only replaces a password that exists, it never creates one)")
	errChanged      = errors.New("the account's password changed while the command was running; run it again")
	errMismatch     = errors.New("the two entries differ")
	errNoPassword   = errors.New("no password was given")
	errLocked       = errors.New("the database is locked by another process; try again in a moment")
)

// commitError is a commit that failed: the one failure after which the
// outcome is not known to the caller, so it is never reported as "nothing was
// changed".
type commitError struct{ err error }

func (e commitError) Error() string { return "commit: " + e.err.Error() }
func (e commitError) Unwrap() error { return e.err }

// runResetPassword is the command. Exit 0 is done; 1 is a refusal, whether the
// operator's (an address, a password) or the database's (a schema that does not
// match, a write that failed), and in every refusal nothing was written; 2 is
// a command line it will not read.
//
// The password is never an argument (shell history, ps): the only argument is
// the address. The order is the one a request keeps (BOOTSTRAP.md section
// 5.1.1): the account is looked at before the operator is asked for a
// password, so an unknown address costs no typing, then the password is judged
// by the policy before it is hashed, and the hash is made before the
// transaction, so the write lock is held for statements and not for Argon2.
func runResetPassword(ctx context.Context, args []string, env resetEnv) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") || auth.NormalizeEmail(args[0]) == "" {
		_, _ = io.WriteString(env.stderr, resetUsage)
		return 2
	}
	email := auth.NormalizeEmail(args[0])

	refuse := func(err error) int {
		_, _ = fmt.Fprintf(env.stderr, "afloat reset-password: %s. Nothing was changed.\n", oneLine(err.Error()))
		return 1
	}

	cfg, err := env.loadConfig()
	if err != nil {
		return refuse(err)
	}
	// Before sqlite.Open touches the path: Open creates a file that is absent
	// and switches one that is empty or foreign to WAL, so a wrong AFLOAT_DATABASE_PATH
	// would leave a database, a -wal and a -shm behind.
	if err := checkIsDatabaseFile(cfg.DatabasePath); err != nil {
		return refuse(err)
	}
	sqlDB, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return refuse(err)
	}
	defer func() { _ = sqlDB.Close() }()

	// Checks, never migrates: a database the server would refuse to start
	// against is not one to write to (docs/adr/go/0005).
	if err := sqlite.CheckSchema(ctx, sqlDB); err != nil {
		return refuse(err)
	}

	pool := txguard.Wrap(sqlDB)
	looked, err := lookUp(ctx, db.New(pool), email)
	if err != nil {
		return refuse(err)
	}

	password, err := readNewPassword(env)
	if err != nil {
		return refuse(err)
	}
	if err := auth.ValidatePasswordPolicy(password); err != nil {
		return refuse(describePolicyRefusal(err))
	}
	hash, err := auth.HashPassword(ctx, password)
	if err != nil {
		return refuse(fmt.Errorf("hash the new password: %w", err))
	}

	var opener beginner = pool
	if env.wrapBegin != nil {
		opener = env.wrapBegin(opener)
	}
	if err := replaceCredential(ctx, opener, looked, email, hash, env.now()); err != nil {
		var unknown commitError
		switch {
		case errors.As(err, &unknown):
			_, _ = fmt.Fprintf(env.stderr, "afloat reset-password: the database did not confirm the write (%s). Whether the password was changed is not known: run the command again.\n", oneLine(unknown.Error()))
			return 1
		case isLocked(err):
			return refuse(fmt.Errorf("%w (%s)", errLocked, err))
		case errors.Is(err, errNoSuchUser), errors.Is(err, errNoCredential), errors.Is(err, errChanged):
			return refuse(err)
		}
		return refuse(fmt.Errorf("the database could not be written: %w", err))
	}
	_, _ = io.WriteString(env.stdout, "Password reset. Every session of that account was signed out, and its sign-in backoff cleared; it signs in with the new password.\n")
	return 0
}

// target is the account a reset is for and the hash it holds now.
type target struct {
	user db.User
	hash string
}

// lookUp finds the live User with this address and the credential they hold.
// An unknown or soft-deleted address is errNoSuchUser, and a User with no
// credential row, a dormant one, is errNoCredential: a reset replaces a
// password and never gives one to someone who had none.
func lookUp(ctx context.Context, q *db.Queries, email string) (target, error) {
	user, err := q.GetUserByEmail(ctx, email)
	if errors.Is(err, sql.ErrNoRows) {
		return target{}, errNoSuchUser
	}
	if err != nil {
		return target{}, fmt.Errorf("look up the account: %w", err)
	}
	credential, err := q.GetCredentialByUserID(ctx, user.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return target{}, errNoCredential
	}
	if err != nil {
		return target{}, fmt.Errorf("look up the credential: %w", err)
	}
	return target{user: user, hash: credential.PasswordHash}, nil
}

// replaceCredential is the reset's one transaction (BOOTSTRAP.md section 5.1):
// the account is read again under the write lock and must still be the one
// looked at, its credential is swapped (against the hash looked at),
// every session it holds is deleted, and its sign-in backoff is cleared. No
// session is minted; the person signs in. BEGIN IMMEDIATE, the connection
// string's doing, queues behind a server process that holds the file (the
// busy timeout), and a failure at any step rolls the whole of it back.
//
// The backoff keys are the User's current-password key and login's email key
// for their address: never an ip: key, which belongs to everyone behind that
// address, and never another User's.
func replaceCredential(ctx context.Context, opener beginner, looked target, email, newHash string, now time.Time) error {
	tx, err := opener.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	current, err := lookUp(ctx, q, email)
	if err != nil {
		return err
	}
	// The operator's lookup was before a prompt and an Argon2 hash. If the
	// account is not the one they looked at, or its password is no longer the
	// one they looked at (the person changed it, or another reset ran), this
	// reset is not what they asked for: refuse, and let them run it again.
	if current.user.ID != looked.user.ID || current.hash != looked.hash {
		return errChanged
	}
	swapped, err := q.SwapCredentialPasswordHash(ctx, db.SwapCredentialPasswordHashParams{
		NewPasswordHash:      newHash,
		UserID:               current.user.ID,
		VerifiedPasswordHash: looked.hash,
		Now:                  sqlite.Instant{Time: now, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("swap credential: %w", err)
	}
	if swapped == 0 {
		return errChanged
	}
	if err := q.DeleteSessionsForUser(ctx, current.user.ID); err != nil {
		return fmt.Errorf("revoke sessions: %w", err)
	}
	if err := q.ClearLoginAttempts(ctx, []string{
		auth.CurrentPasswordKey(current.user.ID),
		auth.LoginEmailKey(auth.NormalizeEmail(current.user.Email)),
	}); err != nil {
		return fmt.Errorf("clear backoff: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return commitError{err}
	}
	return nil
}

// readNewPassword gets the password from where the command is attached: asked
// twice, without echo, on a terminal; one line on a pipe.
func readNewPassword(env resetEnv) (string, error) {
	if env.prompt == nil {
		return readPipedPassword(env.stdin)
	}
	first, err := env.prompt("New password: ")
	if err != nil {
		return "", noPasswordOr(err)
	}
	second, err := env.prompt("Repeat the new password: ")
	if err != nil {
		return "", noPasswordOr(err)
	}
	if first != second {
		return "", errMismatch
	}
	return first, nil
}

func noPasswordOr(err error) error {
	if errors.Is(err, io.EOF) {
		return errNoPassword
	}
	return fmt.Errorf("read the password: %w", err)
}

// readPipedPassword is the first line of r, without its line ending and
// otherwise as written: a password may begin or end with a space.
func readPipedPassword(r io.Reader) (string, error) {
	line, err := bufio.NewReader(io.LimitReader(r, maxPasswordLineBytes)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read the password: %w", err)
	}
	if err != nil && len(line) >= maxPasswordLineBytes {
		return "", auth.ErrPasswordTooLong
	}
	if line == "" && err != nil {
		return "", errNoPassword
	}
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r"), nil
}

// describePolicyRefusal says what the policy refused in words the operator can
// act on. The 10 is auth's minimum (password.go, minPasswordLen): the boundary
// test in reset_password_test.go fails if the two come apart.
func describePolicyRefusal(err error) error {
	switch {
	case errors.Is(err, auth.ErrPasswordCommon):
		return errors.New("that password is on the list of commonly breached passwords; choose another")
	case errors.Is(err, auth.ErrPasswordTooLong):
		return errors.New("that password is too long (the most is 1024 characters)")
	default:
		return errors.New("that password is too short (the least is 10 characters)")
	}
}

// sqliteHeader begins every SQLite database file.
const sqliteHeader = "SQLite format 3\x00"

// checkIsDatabaseFile refuses a path that is not an existing SQLite database,
// reading it and nothing more: no connection is opened, so no file is created
// and no byte is written. An empty file is refused too: the server creates its
// database, and a reset has nothing to replace in one.
func checkIsDatabaseFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("there is no database at AFLOAT_DATABASE_PATH (%s): %w", path, errors.Unwrap(err))
	}
	defer func() { _ = f.Close() }()
	header := make([]byte, len(sqliteHeader))
	if _, err := io.ReadFull(f, header); err != nil || string(header) != sqliteHeader {
		return fmt.Errorf("AFLOAT_DATABASE_PATH (%s) is not a SQLite database", path)
	}
	return nil
}

// isLocked reports a write refused because another connection holds the
// database: SQLITE_BUSY or SQLITE_LOCKED, in any extended form.
func isLocked(err error) bool {
	code, ok := sqlite.ExtendedCode(err)
	const busy, locked = 5, 6
	return ok && (code&0xff == busy || code&0xff == locked)
}
