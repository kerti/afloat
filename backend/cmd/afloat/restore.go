package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/term"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

const restoreUsage = "usage: afloat restore <file>\n" +
	"<file> is a plain Backup (.json.gz). It is loaded into an instance that does not hold its Household,\n" +
	"and a password is asked for each Member: on a terminal, twice each, without echo; or, when standard\n" +
	"input is a pipe, one line each, in the order the command lists them. A password is never an argument.\n"

// restoreEnv is everything restore touches outside the database, as resetEnv is
// for reset-password.
type restoreEnv struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	// prompt asks for one password without echo. Nil when standard input is not
	// a terminal, which is what makes the command read lines instead.
	prompt     func(label string) (string, error)
	loadConfig func() (config.Config, error)
	now        func() time.Time
	// wrapBegin, when set, wraps the transaction opener (nil in the binary).
	wrapBegin func(inner beginner) beginner
}

// restore is `afloat restore <file>`: the operator's way to put a Household back
// on an instance that lost it (docs/adr/go/0007-backups.md, G1).
func restore(args []string) int {
	env := restoreEnv{
		stdin:      os.Stdin,
		stdout:     os.Stdout,
		stderr:     os.Stderr,
		loadConfig: config.Load,
		now:        time.Now,
	}
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		env.prompt = terminalPrompt(fd, os.Stderr)
	}
	return runRestore(context.Background(), args, env)
}

var (
	errTooFewLines  = errors.New("standard input has fewer password lines than there are Members")
	errTooManyLines = errors.New("standard input has more lines than there are Members")
	errHeld         = errors.New("this instance already holds the Household in that file; use Restore in Settings to put the file's rows back in it")
)

// runRestore is the command. Exit 0 is done; 1 is a refusal, the operator's
// (a file, a password) or the instance's (a Household it holds, an address
// another Household holds, a schema that does not match, a write that failed),
// and in every refusal nothing was written; 2 is a command line it will not read.
//
// The order is reset-password's: the instance is looked at before the operator
// is asked for anything, each password is judged by the policy before it is
// hashed, and every hash is made before the one transaction, so the write lock
// is held for statements and not for Argon2 and an abandoned prompt has written
// nothing.
func runRestore(ctx context.Context, args []string, env restoreEnv) int {
	if len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		_, _ = io.WriteString(env.stderr, restoreUsage)
		return 2
	}
	path := args[0]

	refuse := func(err error) int {
		_, _ = fmt.Fprintf(env.stderr, "afloat restore: %s. Nothing was written.\n", oneLine(err.Error()))
		return 1
	}

	cfg, err := env.loadConfig()
	if err != nil {
		return refuse(err)
	}
	// Before sqlite.Open touches the path, as reset-password does: Open creates a
	// file that is absent, and a wrong AFLOAT_DATABASE_PATH would leave a database
	// behind that the server then boots against as an empty one.
	if err := checkIsDatabaseFile(cfg.DatabasePath); err != nil {
		return refuse(err)
	}
	sqlDB, err := sqlite.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return refuse(err)
	}
	defer func() { _ = sqlDB.Close() }()

	// Checks, never migrates (docs/adr/go/0005).
	if err := sqlite.CheckSchema(ctx, sqlDB); err != nil {
		return refuse(err)
	}

	loadable, err := readBackupFile(path)
	if err != nil {
		return refuse(err)
	}

	pool := txguard.Wrap(sqlDB)
	if err := loadable.Check(ctx, db.New(pool)); err != nil {
		return refuse(describeLoadRefusal(err))
	}

	passwords, err := askPasswords(env, loadable.Members())
	if err != nil {
		return refuse(err)
	}
	hashes := make(map[uuid.UUID]string, len(passwords))
	for _, m := range loadable.Members() {
		hash, err := auth.HashPassword(ctx, passwords[m.ID])
		if err != nil {
			return refuse(fmt.Errorf("hash the password for %s: %w", m.Email, err))
		}
		hashes[m.ID] = hash
	}

	var opener beginner = pool
	if env.wrapBegin != nil {
		opener = env.wrapBegin(opener)
	}
	if err := loadable.Load(ctx, opener, hashes, env.now()); err != nil {
		var unknown *backup.CommitError
		switch {
		case errors.As(err, &unknown):
			_, _ = fmt.Fprintf(env.stderr, "afloat restore: the database did not confirm the write (%s). Whether the Household was loaded is not known: run the command again, and if it says the instance already holds the Household, it was.\n", oneLine(unknown.Error()))
			return 1
		case isLocked(err):
			return refuse(fmt.Errorf("%w (%s)", errLocked, err))
		}
		return refuse(describeLoadRefusal(err))
	}

	counts := loadable.Counts()
	_, _ = fmt.Fprintf(env.stdout, "Restored the Household with its ids: %d Members, %d Pockets, %d Categories, %d Expenses. Each Member signs in with the password set here.\n",
		len(loadable.Members()), counts.Pockets, counts.Categories, counts.Expenses)
	if !cfg.FoundingDisabled {
		_, _ = io.WriteString(env.stderr, "afloat restore: AFLOAT_FOUNDING_DISABLED is not set, so anyone who reaches the site can still found a second Household: a restored Household does not close founding. Set it to true if that is not wanted.\n")
	}
	return 0
}

// readBackupFile opens path and judges it. The reader is the seam: an encrypted
// file's decrypting reader stands here in slice 8 (#328).
func readBackupFile(path string) (*backup.Loadable, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cannot read the file (%s): %w", path, innermost(err))
	}
	defer func() { _ = f.Close() }()
	loadable, err := backup.ReadLoadable(f)
	if err != nil {
		return nil, describeLoadRefusal(err)
	}
	return loadable, nil
}

// innermost is the error err wraps, so a path the message already names is not
// said twice, or err itself when it wraps nothing (a nil would print as %!w).
func innermost(err error) error {
	if inner := errors.Unwrap(err); inner != nil {
		return inner
	}
	return err
}

// describeLoadRefusal says what the shared loader refused in words the operator
// can act on. None of it carries a row's content: the loader's errors do not.
func describeLoadRefusal(err error) error {
	var taken *backup.EmailTakenError
	var tooLarge *backup.TooLargeError
	var tooNew *backup.FormatTooNewError
	var source *backup.SourceError
	switch {
	case errors.As(err, &source):
		return fmt.Errorf("cannot read the file: %w", innermost(source.Err))
	case errors.Is(err, backup.ErrHouseholdHeld):
		return errHeld
	case errors.Is(err, backup.ErrNoMember):
		return errors.New("the file's Household has no live Member, so nobody could ever sign in to it")
	case errors.As(err, &taken):
		return fmt.Errorf("the address %s belongs to a live User of another Household on this instance, so the file's Household cannot be loaded beside it", taken.Email)
	case errors.As(err, &tooLarge):
		return fmt.Errorf("the file is over a cap (%s, %d)", tooLarge.Limit, tooLarge.Max)
	case errors.As(err, &tooNew):
		return fmt.Errorf("the file is format version %d and this binary reads up to %d; use a newer afloat", tooNew.Version, tooNew.Supported)
	case errors.Is(err, backup.ErrUnreadable):
		return errors.New("the file is not a Backup this version can read")
	case errors.Is(err, backup.ErrTotalsMismatch):
		return errors.New("the file's totals do not match its rows")
	case errors.Is(err, backup.ErrIDClash):
		return errors.New("an id in the file is held by another Household's row on this instance")
	}
	return fmt.Errorf("the database could not be written: %w", err)
}

// askPasswords gets a password for each Member, judged by the policy as it
// arrives. On a terminal each is asked twice, without echo, and a bad one is
// refused before the next Member is asked; on a pipe the list of Members is
// printed first (so the operator can see the order the lines are read in), one
// line is read for each, and all are judged once they are read.
func askPasswords(env restoreEnv, members []backup.Member) (map[uuid.UUID]string, error) {
	out := make(map[uuid.UUID]string, len(members))
	if env.prompt == nil {
		_, _ = io.WriteString(env.stderr, "afloat restore: one password per line on standard input, for these Members in this order:\n")
		for i, m := range members {
			_, _ = fmt.Fprintf(env.stderr, "  %d. %s\n", i+1, oneLine(m.Email))
		}
		lines, err := readPipedPasswords(env.stdin, len(members))
		if err != nil {
			return nil, err
		}
		for i, m := range members {
			out[m.ID] = lines[i]
		}
	} else {
		for _, m := range members {
			first, err := env.prompt(fmt.Sprintf("Password for %s: ", oneLine(m.Email)))
			if err != nil {
				return nil, noPasswordOr(err)
			}
			second, err := env.prompt(fmt.Sprintf("Repeat the password for %s: ", oneLine(m.Email)))
			if err != nil {
				return nil, noPasswordOr(err)
			}
			if first != second {
				return nil, fmt.Errorf("%s: %w", oneLine(m.Email), errMismatch)
			}
			if err := auth.ValidatePasswordPolicy(first); err != nil {
				return nil, fmt.Errorf("the password for %s: %w", oneLine(m.Email), describePolicyRefusal(err))
			}
			out[m.ID] = first
		}
	}
	for _, m := range members {
		if err := auth.ValidatePasswordPolicy(out[m.ID]); err != nil {
			return nil, fmt.Errorf("the password for %s: %w", oneLine(m.Email), describePolicyRefusal(err))
		}
	}
	return out, nil
}

// readPipedPasswords is the first n lines of r, each without its line ending and
// otherwise as written, as readPipedPassword reads one. Fewer lines, or any byte
// after the nth line, is a refusal: a stray line would otherwise hand a password
// to the wrong Member without a word.
func readPipedPasswords(r io.Reader, n int) ([]string, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), maxPasswordLineBytes)
	lines := make([]string, 0, n)
	for len(lines) < n {
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				if errors.Is(err, bufio.ErrTooLong) {
					return nil, auth.ErrPasswordTooLong
				}
				return nil, fmt.Errorf("read the passwords: %w", err)
			}
			return nil, errTooFewLines
		}
		lines = append(lines, sc.Text())
	}
	if sc.Scan() {
		return nil, errTooManyLines
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, errTooManyLines
		}
		return nil, fmt.Errorf("read the passwords: %w", err)
	}
	return lines, nil
}
