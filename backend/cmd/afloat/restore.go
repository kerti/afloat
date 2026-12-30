package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"golang.org/x/term"

	"github.com/kerti/afloat/backend/internal/app"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

const restoreUsage = "usage: afloat restore <file>\n" +
	"<file> is a Backup, plain (.json.gz) or encrypted for off-site storage (.age). It is loaded into an\n" +
	"instance that does not hold its Household, and a password is asked for each Member: on a terminal,\n" +
	"twice each, without echo; or, when standard input is a pipe, one line each, in the order the command\n" +
	"lists them. An encrypted file also asks for its passphrase, first: on a terminal, once, without echo;\n" +
	"or, from a pipe, the first line, before the Members' lines. A password or a passphrase is never an\n" +
	"argument.\n"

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
	// newMailer builds what the Restore Alert goes through; nil is the server's
	// own (app.NewMailer).
	newMailer func(config.Mail) (email.Mailer, error)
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
	// One reader over standard input for the whole command, so that the passphrase
	// line of an encrypted file and the Members' lines after it are read from one
	// buffer and none is lost to a second reader's.
	in := bufio.NewReader(env.stdin)
	env.stdin = in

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
		return refuse(describeDamage(cfg.DatabasePath, err))
	}
	defer func() { _ = sqlDB.Close() }()

	// A Household loaded into a damaged file would be on pages that may not read
	// back, and the server refuses to start on it (#427).
	if err := sqlite.QuickCheck(ctx, sqlDB); err != nil {
		return refuse(describeDamage(cfg.DatabasePath, err))
	}

	// Checks, never migrates (docs/adr/go/0005).
	if err := sqlite.CheckSchema(ctx, sqlDB); err != nil {
		return refuse(err)
	}

	loadable, encrypted, err := readBackupFile(ctx, env, cfg.BackupDir, path)
	if err != nil {
		return refuse(err)
	}

	pool := txguard.Wrap(sqlDB)
	if err := loadable.Check(ctx, db.New(pool)); err != nil {
		return refuse(describeLoadRefusal(err))
	}

	passwords, err := askPasswords(env, loadable.Members(), encrypted)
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
	alertOperatorRestore(ctx, env, cfg, db.New(pool), loadable)
	if !cfg.FoundingDisabled {
		_, _ = io.WriteString(env.stderr, "afloat restore: AFLOAT_FOUNDING_DISABLED is not set, so anyone who reaches the site can still found a second Household: a restored Household does not close founding. Set it to true if that is not wanted.\n")
	}
	return 0
}

// operatorAlertBound is the most the command spends telling the Members, however
// many they are and whatever the relay does.
const operatorAlertBound = 2 * time.Minute

// alertOperatorRestore mails the Restore Alert to every live Member of the
// Household just loaded (docs/adr/go/0009, *Alerts*): the tripwire has no back
// door, and it never refuses for mail. The load has committed, so nothing here
// changes the exit code: whoever was not told, and why, is one line on standard
// error, without the relay's words or an address.
func alertOperatorRestore(ctx context.Context, env restoreEnv, cfg config.Config, q db.Querier, loaded *backup.Loadable) {
	say := func(format string, args ...any) {
		_, _ = fmt.Fprintf(env.stderr, "afloat restore: "+format+".\n", args...)
	}
	noOne := func(format string, args ...any) {
		say("no one was told about this Restore by mail, because "+format, args...)
	}
	// An Alert has no attachment and no gap, so a mistake in either limit does
	// not keep the Members from being told.
	cfg.MailMaxAttachmentMB, cfg.MailSendNowGapMinutes = "", ""
	mail, err := cfg.ParseMail()
	if err != nil {
		noOne("the mail settings cannot be used: %s", oneLine(err.Error()))
		return
	}
	if !mail.Enabled {
		noOne("mail is off (AFLOAT_SMTP_HOST is not set)")
		return
	}
	build := env.newMailer
	if build == nil {
		build = app.NewMailer
	}
	mailer, err := build(mail)
	if err != nil {
		noOne("the mail settings cannot be used: %s", oneLine(err.Error()))
		return
	}
	// Interrupted here, the command still says who was not told and exits with
	// the load's code: the Restore has committed.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, operatorAlertBound)
	defer cancel()
	total, failed, err := backup.AlertRestoreByOperator(ctx, q, mailer, loaded.HouseholdID(), loaded.TakenAt(), env.now())
	if err != nil {
		noOne("the Members could not be read")
		return
	}
	if len(failed) == 0 {
		return
	}
	var codes []string
	for _, c := range failed {
		if !slices.Contains(codes, string(c)) {
			codes = append(codes, string(c))
		}
	}
	why := strings.Join(codes, ", ")
	if len(failed) == total {
		noOne("the mail could not be sent (%s)", why)
		return
	}
	say("%d of %d Members could not be told about this Restore by mail (%s)", len(failed), total, why)
}

// readBackupFile opens path and judges it. A file that begins as an age file (told
// by its first bytes, not its name) is an encrypted Backup: its passphrase is
// asked first, as a password is (on a terminal, without echo; from a pipe, the
// first line of standard input, before the Members' lines), the file is decrypted
// into a 0600 staging file in the Backup directory and judged from there, and the
// staging file is removed before this returns, whatever the outcome. The loader
// takes the same io.Reader either way.
func readBackupFile(ctx context.Context, env restoreEnv, backupDir, path string) (_ *backup.Loadable, encrypted bool, _ error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, fmt.Errorf("cannot read the file (%s): %w", path, innermost(err))
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReader(f)
	head, err := br.Peek(backup.EncryptedHeadLen)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, fmt.Errorf("cannot read the file (%s): %w", path, innermost(err))
	}
	if !backup.IsEncrypted(head) {
		loadable, err := backup.ReadLoadable(br)
		if err != nil {
			return nil, false, describeLoadRefusal(err)
		}
		return loadable, false, nil
	}

	if err := backup.CheckWritableDir(backupDir); err != nil {
		return nil, true, fmt.Errorf("an encrypted file is decrypted into AFLOAT_BACKUP_DIR first, and %w", err)
	}
	passphrase, err := askPassphrase(env)
	if err != nil {
		return nil, true, err
	}
	staged, err := backup.DecryptToFile(ctx, backupDir, backup.TempPrefix+"restore-*", br, passphrase)
	if err != nil {
		return nil, true, describeDecryptRefusal(err)
	}
	defer func() { _ = os.Remove(staged) }()
	sf, err := os.Open(staged)
	if err != nil {
		return nil, true, fmt.Errorf("cannot read the decrypted file: %w", innermost(err))
	}
	defer func() { _ = sf.Close() }()
	loadable, err := backup.ReadLoadable(sf)
	if err != nil {
		return nil, true, describeLoadRefusal(err)
	}
	return loadable, true, nil
}

// describeDecryptRefusal is describeLoadRefusal for the step before the loader:
// what is the file's, or the passphrase's, in words, and anything else (the
// volume, a cancelled context) as a failure to decrypt, not to write a database.
func describeDecryptRefusal(err error) error {
	var tooLarge *backup.TooLargeError
	var source *backup.SourceError
	if errors.Is(err, backup.ErrPassphraseRequired) || errors.Is(err, backup.ErrWrongPassphrase) ||
		errors.Is(err, backup.ErrWorkFactor) || errors.Is(err, backup.ErrDamaged) ||
		errors.As(err, &tooLarge) || errors.As(err, &source) {
		return describeLoadRefusal(err)
	}
	return fmt.Errorf("could not decrypt the file: %w", err)
}

var (
	errNoPassphrase      = errors.New("standard input has no passphrase line for the encrypted file")
	errPassphraseTooLong = errors.New("the passphrase line is longer than a passphrase can be")
)

// askPassphrase is the encrypted file's passphrase: asked once on a terminal,
// without echo (it is not chosen, so there is nothing to repeat), or the first
// line of standard input when it is a pipe, as typed. Never an argument, and
// never in a message.
func askPassphrase(env restoreEnv) (string, error) {
	if env.prompt != nil {
		p, err := env.prompt("Passphrase for the encrypted file: ")
		if err != nil {
			return "", noPasswordOr(err)
		}
		if p == "" {
			return "", errNoPassphrase
		}
		return p, nil
	}
	br, ok := env.stdin.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(env.stdin)
	}
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > maxPasswordLineBytes {
			return "", errPassphraseTooLong
		}
		if err == nil || errors.Is(err, io.EOF) {
			break
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return "", fmt.Errorf("read the passphrase: %w", err)
		}
	}
	line = bytes.TrimSuffix(line, []byte("\n"))
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		return "", errNoPassphrase
	}
	return string(line), nil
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
	case errors.Is(err, backup.ErrPassphraseRequired), errors.Is(err, backup.ErrWrongPassphrase):
		// askPassphrase lets no empty one through, so the command has no words
		// of its own for a passphrase that is wanting.
		return errors.New("the passphrase does not open the encrypted file")
	case errors.Is(err, backup.ErrWorkFactor):
		return errors.New("the encrypted file asks for more memory than Afloat will spend to open it (it was probably made with `age -p`); " +
			"decrypt it with `age -d -o backup.json.gz <file>` and give this command that file")
	case errors.Is(err, backup.ErrDamaged):
		return errors.New("the encrypted file is damaged or incomplete")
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
func askPasswords(env restoreEnv, members []backup.Member, encrypted bool) (map[uuid.UUID]string, error) {
	out := make(map[uuid.UUID]string, len(members))
	if env.prompt == nil {
		hint := "afloat restore: one password per line on standard input, for these Members in this order:\n"
		if encrypted {
			hint = "afloat restore: the passphrase on the first line of standard input, then one password per line, for these Members in this order:\n"
		}
		_, _ = io.WriteString(env.stderr, hint)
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
