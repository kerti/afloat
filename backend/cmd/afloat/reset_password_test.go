package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/app"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// asCLIEnv makes this test binary behave as the afloat binary, so a test can
// run reset-password as a second process on the database file.
const asCLIEnv = "AFLOAT_TEST_AS_CLI"

func TestMain(m *testing.M) {
	if os.Getenv(asCLIEnv) == "1" {
		os.Exit(dispatch(os.Args[1:], os.Stderr, commands{resetPassword: resetPassword}))
	}
	os.Exit(m.Run())
}

const (
	oldPassword = "kucing oranye di atap"
	newPassword = "burung hantu di malam"
	farFuture   = "2099-01-01T00:00:00.000Z"
)

// world is a database with the Users a reset must tell apart: two who can sign
// in, one soft-deleted, one dormant (no credential).
type world struct {
	tdb                              *testutil.TestDB
	alice, bob, deleted, dormant     uuid.UUID
	aliceEmail, bobEmail, otherEmail string
}

func newWorld(t *testing.T) *world {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	w := &world{
		tdb:        tdb,
		aliceEmail: "alice@example.test",
		bobEmail:   "bob@example.test",
		otherEmail: "dormant@example.test",
	}
	household := tdb.CreateHousehold(t, "Test Household")
	w.alice = tdb.CreateUser(t, household, w.aliceEmail, "Alice")
	w.bob = tdb.CreateUser(t, household, w.bobEmail, "Bob")
	w.deleted = tdb.CreateUser(t, household, "deleted@example.test", "Deleted")
	w.dormant = tdb.CreateUser(t, household, w.otherEmail, "Dormant")

	for _, u := range []uuid.UUID{w.alice, w.bob, w.deleted} {
		w.exec(t, `INSERT INTO credentials (user_id, password_hash, created_at, updated_at) VALUES (?1, ?2, ?3, ?3)`,
			u, testutil.PasswordHash(t, oldPassword), testutil.Stamp)
	}
	w.exec(t, `UPDATE users SET deleted_at = ?1 WHERE id = ?2`, testutil.Stamp, w.deleted)

	for _, u := range []uuid.UUID{w.alice, w.bob, w.deleted, w.dormant} {
		for _, n := range []string{"one", "two"} {
			w.exec(t, `INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at) VALUES (?1, ?2, ?3, ?4, ?3)`,
				u.String()+"-"+n, u, testutil.Stamp, farFuture)
		}
	}
	// Every kind of key a reset might touch, for both people, and an ip: key.
	for _, key := range []string{
		auth.LoginEmailKey(w.aliceEmail), auth.CurrentPasswordKey(w.alice),
		auth.LoginEmailKey(w.bobEmail), auth.CurrentPasswordKey(w.bob),
		"ip:203.0.113.7",
	} {
		w.exec(t, `INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES (?1, 5, ?2, ?3)`,
			key, farFuture, testutil.Stamp)
	}
	return w
}

func (w *world) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := w.tdb.Pool.Exec(context.Background(), query, args...); err != nil {
		t.Fatalf("seed: %s\n-> %v", query, err)
	}
}

func (w *world) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := w.tdb.Pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// snapshot is every row a reset could write, as JSON, in a fixed order: two
// snapshots are equal exactly when the command wrote nothing.
func (w *world) snapshot(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, table := range []struct{ view, order string }{
		{"users_j", "id"}, {"credentials_j", "user_id"}, {"sessions_j", "id"}, {"login_attempts_j", "key"},
	} {
		rows, err := w.tdb.Pool.Query(context.Background(), "SELECT j FROM "+table.view+" ORDER BY "+table.order)
		if err != nil {
			t.Fatalf("snapshot %s: %v", table.view, err)
		}
		for rows.Next() {
			var j string
			if err := rows.Scan(&j); err != nil {
				t.Fatalf("snapshot %s: %v", table.view, err)
			}
			out.WriteString(j + "\n")
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("snapshot %s: %v", table.view, err)
		}
	}
	return out.String()
}

func (w *world) hash(t *testing.T, user uuid.UUID) string {
	t.Helper()
	var h string
	if err := w.tdb.Pool.QueryRow(context.Background(), `SELECT password_hash FROM credentials WHERE user_id = ?1`, user).Scan(&h); err != nil {
		t.Fatalf("read hash: %v", err)
	}
	return h
}

func (w *world) config() config.Config {
	return config.Config{DatabasePath: w.tdb.Path}
}

type result struct {
	code           int
	stdout, stderr string
}

// run drives the command against w and fails the test if anything it printed
// or logged holds a password or a hash.
func (w *world) run(t *testing.T, args []string, stdin string, prompt func(string) (string, error)) result {
	t.Helper()
	return runAgainst(t, w.config(), args, stdin, prompt)
}

func (w *world) runWrapped(t *testing.T, wrap func(beginner) beginner) result {
	t.Helper()
	return runWrapped(t, w.config(), []string{w.aliceEmail}, lines(newPassword), nil, wrap)
}

func runAgainst(t *testing.T, cfg config.Config, args []string, stdin string, prompt func(string) (string, error)) result {
	t.Helper()
	return runWrapped(t, cfg, args, stdin, prompt, nil)
}

// runWrapped is runAgainst with the transaction opener wrapped (resetEnv.wrapBegin).
func runWrapped(t *testing.T, cfg config.Config, args []string, stdin string, prompt func(string) (string, error), wrap func(beginner) beginner) result {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	var stdout, stderr bytes.Buffer
	code := runResetPassword(context.Background(), args, resetEnv{
		stdin:      strings.NewReader(stdin),
		stdout:     &stdout,
		stderr:     &stderr,
		prompt:     prompt,
		loadConfig: func() (config.Config, error) { return cfg, nil },
		now:        func() time.Time { return time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC) },
		wrapBegin:  wrap,
	})
	noSecrets(t, "stdout", stdout.String())
	noSecrets(t, "stderr", stderr.String())
	noSecrets(t, "log", logs.String())
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// noSecrets fails when text holds any password this file uses or a PHC hash.
func noSecrets(t *testing.T, where, text string) {
	t.Helper()
	for _, secret := range []string{oldPassword, newPassword, "password123", "$argon2id", "sepuluh-10", "sembilan9"} {
		if strings.Contains(text, secret) {
			t.Errorf("%s holds %q: %q", where, secret, text)
		}
	}
}

func lines(password string) string { return password + "\n" }

func scriptedPrompts(t *testing.T, answers ...string) (func(string) (string, error), *[]string) {
	t.Helper()
	var asked []string
	return func(label string) (string, error) {
		asked = append(asked, label)
		if len(asked) > len(answers) {
			t.Errorf("asked a %dth time: %q", len(asked), label)
			return "", io.EOF
		}
		return answers[len(asked)-1], nil
	}, &asked
}

func neverPrompted(t *testing.T) func(string) (string, error) {
	return func(label string) (string, error) {
		t.Errorf("prompted for %q, want no prompt", label)
		return "", io.EOF
	}
}

// signIn posts to the real handler stack over the same database, as the
// server does.
func (w *world) signIn(t *testing.T, email, password string) int {
	t.Helper()
	cfg, err := config.LoadFrom(map[string]string{"AFLOAT_DATABASE_PATH": w.tdb.Path})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	body := `{"email":"` + email + `","password":"` + password + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/local/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	app.NewHandler(cfg, w.tdb.DB).ServeHTTP(rec, req)
	return rec.Code
}

func (w *world) sessions(t *testing.T, user uuid.UUID) int {
	t.Helper()
	return w.count(t, `SELECT count(*) FROM sessions WHERE user_id = ?1`, user)
}

func (w *world) key(t *testing.T, key string) bool {
	t.Helper()
	return w.count(t, `SELECT count(*) FROM login_attempts WHERE key = ?1`, key) == 1
}

// The whole of a reset, over a pipe: the new password signs in at once (so the
// login backoff on the address was cleared), the old one no longer does, and
// every session of that User is gone while nobody else's is touched.
func TestResetReplacesThePasswordAndEndsEverySessionOfThatUserOnly(t *testing.T) {
	w := newWorld(t)
	bobHash := w.hash(t, w.bob)

	got := w.run(t, []string{w.aliceEmail}, lines(newPassword), nil)

	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if !strings.HasPrefix(got.stdout, "Password reset.") || got.stderr != "" {
		t.Errorf("stdout %q, stderr %q; want the done line and nothing on stderr", got.stdout, got.stderr)
	}
	if h := w.hash(t, w.alice); !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("stored hash %q, want an Argon2id hash at the request cost", h)
	}
	if w.hash(t, w.bob) != bobHash {
		t.Error("another User's credential changed")
	}

	if n := w.sessions(t, w.alice); n != 0 {
		t.Errorf("alice has %d sessions after the reset, want none (and none minted)", n)
	}
	for _, other := range []uuid.UUID{w.bob, w.deleted, w.dormant} {
		if n := w.sessions(t, other); n != 2 {
			t.Errorf("another User has %d sessions, want their 2 untouched", n)
		}
	}

	for key, want := range map[string]bool{
		auth.LoginEmailKey(w.aliceEmail): false,
		auth.CurrentPasswordKey(w.alice): false,
		auth.LoginEmailKey(w.bobEmail):   true,
		auth.CurrentPasswordKey(w.bob):   true,
		"ip:203.0.113.7":                 true,
	} {
		if w.key(t, key) != want {
			t.Errorf("key %q present = %v, want %v", key, !want, want)
		}
	}

	// The email key was armed until 2099, so this 204 is the clearing.
	if code := w.signIn(t, w.aliceEmail, newPassword); code != http.StatusNoContent {
		t.Errorf("sign in with the new password = %d, want 204", code)
	}
	if code := w.signIn(t, w.aliceEmail, oldPassword); code != http.StatusUnauthorized {
		t.Errorf("sign in with the old password = %d, want 401", code)
	}
}

// The address is matched the way sign-in matches it, and a clear the same.
func TestResetNormalisesTheAddress(t *testing.T) {
	w := newWorld(t)
	got := w.run(t, []string{"  Alice@EXAMPLE.test "}, lines(newPassword), nil)
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if w.key(t, auth.LoginEmailKey(w.aliceEmail)) {
		t.Error("the login email key survived: it is keyed on the lower-cased address")
	}
}

// On a terminal: asked twice, in that order, without reading stdin; and 10
// characters is the policy's floor.
func TestResetFromATerminalPromptsTwiceAndTheFloorIsTen(t *testing.T) {
	w := newWorld(t)
	prompt, asked := scriptedPrompts(t, "sepuluh-10", "sepuluh-10")

	got := w.run(t, []string{w.aliceEmail}, "this is never read\n", prompt)

	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0 for a 10 character password", got.code, got.stderr)
	}
	if want := []string{"New password: ", "Repeat the new password: "}; len(*asked) != 2 || (*asked)[0] != want[0] || (*asked)[1] != want[1] {
		t.Errorf("prompts %q, want %q", *asked, want)
	}
}

func TestResetTwoPromptsThatDisagreeWriteNothing(t *testing.T) {
	w := newWorld(t)
	before := w.snapshot(t)
	prompt, asked := scriptedPrompts(t, newPassword, newPassword+"x")

	got := w.run(t, []string{w.aliceEmail}, "", prompt)

	if got.code != 1 || !strings.Contains(got.stderr, "the two entries differ") {
		t.Errorf("exit %d, stderr %q; want 1 and the mismatch", got.code, got.stderr)
	}
	if len(*asked) != 2 {
		t.Errorf("asked %d times, want both prompts", len(*asked))
	}
	if after := w.snapshot(t); after != before {
		t.Errorf("a refused reset wrote:\nbefore %s\nafter  %s", before, after)
	}
}

func TestResetRefusesAWeakPasswordAndWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, password, want string
	}{
		{"nine characters", "sembilan9", "too short (the least is 10 characters)"},
		{"empty line", "", "too short"},
		{"breached", "password123", "commonly breached"},
		{"too long", strings.Repeat("a", 1025), "too long (the most is 1024 characters)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			before := w.snapshot(t)

			got := w.run(t, []string{w.aliceEmail}, lines(tc.password), nil)

			if got.code != 1 || !strings.Contains(got.stderr, tc.want) || !strings.Contains(got.stderr, "Nothing was changed.") {
				t.Errorf("exit %d, stderr %q; want 1 and %q", got.code, got.stderr, tc.want)
			}
			if after := w.snapshot(t); after != before {
				t.Errorf("a refused reset wrote:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// A password with no line ending, or nothing at all, from a pipe.
func TestResetFromAnEmptyPipeIsRefused(t *testing.T) {
	w := newWorld(t)
	before := w.snapshot(t)
	got := w.run(t, []string{w.aliceEmail}, "", nil)
	if got.code != 1 || !strings.Contains(got.stderr, "no password was given") {
		t.Errorf("exit %d, stderr %q; want 1 and no password", got.code, got.stderr)
	}
	if after := w.snapshot(t); after != before {
		t.Error("a refused reset wrote")
	}
}

// Unknown, soft-deleted and dormant are all a refusal that writes nothing, and
// the operator is not asked for a password they would type for nothing. The
// dormant one in particular gets no credential.
func TestResetRefusesAnAddressItCannotReset(t *testing.T) {
	for _, tc := range []struct {
		name, email, want string
	}{
		{"unknown", "nobody@example.test", "no active account has that email address"},
		{"soft-deleted", "deleted@example.test", "no active account has that email address"},
		{"dormant", "dormant@example.test", "no local credential"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			before := w.snapshot(t)

			got := w.run(t, []string{tc.email}, lines(newPassword), neverPrompted(t))

			if got.code != 1 || !strings.Contains(got.stderr, tc.want) {
				t.Errorf("exit %d, stderr %q; want 1 and %q", got.code, got.stderr, tc.want)
			}
			if after := w.snapshot(t); after != before {
				t.Errorf("a refused reset wrote:\nbefore %s\nafter  %s", before, after)
			}
			if n := w.count(t, `SELECT count(*) FROM credentials WHERE user_id = ?1`, w.dormant); n != 0 {
				t.Errorf("the dormant User has %d credential rows, want none", n)
			}
		})
	}
}

// The schema check runs and a mismatch refuses, with the server's own message,
// before anything is written.
func TestResetRefusesAMismatchedSchema(t *testing.T) {
	w := newWorld(t)
	w.exec(t, `ALTER TABLE users ADD COLUMN stray TEXT`)
	before := w.snapshot(t)

	got := w.run(t, []string{w.aliceEmail}, lines(newPassword), neverPrompted(t))

	if got.code != 1 || !strings.Contains(got.stderr, "the database schema does not match this version of afloat") {
		t.Errorf("exit %d, stderr %q; want 1 and the server's mismatch message", got.code, got.stderr)
	}
	if after := w.snapshot(t); after != before {
		t.Error("a refused reset wrote")
	}
}

// It never migrates: a file with no schema is refused, and left with none.
func TestResetNeverMigrates(t *testing.T) {
	empty := testutil.NewEmptyDB(t)
	got := runAgainst(t, config.Config{DatabasePath: empty.Path}, []string{"a@example.test"}, lines(newPassword), nil)
	if got.code != 1 {
		t.Errorf("exit %d, stderr %q; want 1", got.code, got.stderr)
	}
	var tables int
	if err := empty.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM sqlite_schema`).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 0 {
		t.Errorf("the database has %d schema objects after a refused reset, want the nothing it had", tables)
	}
}

// A wrong AFLOAT_DATABASE_PATH is refused, and does not leave a database behind.
func TestResetDoesNotCreateADatabase(t *testing.T) {
	path := t.TempDir() + "/afloat.db"
	got := runAgainst(t, config.Config{DatabasePath: path}, []string{"a@example.test"}, lines(newPassword), nil)
	if got.code != 1 || !strings.Contains(got.stderr, "there is no database at AFLOAT_DATABASE_PATH") {
		t.Errorf("exit %d, stderr %q; want 1 and no database", got.code, got.stderr)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat %s: %v, want it absent", path, err)
	}
}

// The address is the only argument there is. A second positional argument, a
// flag and an empty address are usage errors, and the usage text never echoes
// what was typed, so a password put in the wrong place is not printed back.
func TestResetTakesNoPasswordArgument(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{},
		{"alice@example.test", newPassword},
		{"alice@example.test", "--password", newPassword},
		{"--password=" + newPassword, "alice@example.test"},
		{"-h"},
		{"   "},
		{""},
	} {
		var stdout, stderr bytes.Buffer
		code := runResetPassword(context.Background(), args, resetEnv{
			stdin:  strings.NewReader(lines(newPassword)),
			stdout: &stdout,
			stderr: &stderr,
			loadConfig: func() (config.Config, error) {
				t.Errorf("%q: read the configuration for a command line it refuses", args)
				return config.Config{}, errors.New("unreachable")
			},
			now: time.Now,
		})
		if code != 2 {
			t.Errorf("%q: exit %d, want 2", args, code)
		}
		if stderr.String() != resetUsage || stdout.Len() != 0 {
			t.Errorf("%q: stdout %q, stderr %q; want only the usage", args, stdout.String(), stderr.String())
		}
	}
	if !strings.Contains(resetUsage, "never an argument") || strings.Count(resetUsage, "<email>") != 1 {
		t.Errorf("usage %q must name the one argument and say the password is not one", resetUsage)
	}
}

func TestReadPipedPassword(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
		err            string
	}{
		{"one line", "abc def ghi\n", "abc def ghi", ""},
		{"crlf", "abc def ghi\r\n", "abc def ghi", ""},
		{"no line ending", "abc def ghi", "abc def ghi", ""},
		{"only the first line", "first line\nsecond\n", "first line", ""},
		{"spaces are the password's", "  spaced out  \n", "  spaced out  ", ""},
		{"empty line", "\n", "", ""},
		{"nothing", "", "", "no password was given"},
		{"a line past any password", strings.Repeat("a", maxPasswordLineBytes+10), "", "password is longer than the maximum"},
		{"the longest line the policy allows", strings.Repeat("é", 1024) + "\n", strings.Repeat("é", 1024), ""},
	} {
		got, err := readPipedPassword(strings.NewReader(tc.in))
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%s: err %v, want %q", tc.name, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.name, got, err, tc.want)
		}
	}
}

// A second process on the file: the reset runs as the afloat binary would,
// while this process (standing in for the server) holds the database's write
// lock. The command is returned unstarted: a test takes the lock first, so the
// parent cannot lose the race for it.
func childReset(t *testing.T, dbPath, email, password string) (*exec.Cmd, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "reset-password", email)
	cmd.Env = append(os.Environ(), asCLIEnv+"=1", "AFLOAT_DATABASE_PATH="+dbPath)
	cmd.Stdin = strings.NewReader(lines(password))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	return cmd, &stdout, &stderr
}

func startChild(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the child: %v", err)
	}
}

func holdWriteLock(t *testing.T, w *world) *sql.Tx {
	t.Helper()
	tx, err := w.tdb.DB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("hold the write lock: %v", err)
	}
	return tx
}

// While another process holds the write lock the reset waits for it (the busy
// timeout) and then lands whole.
func TestResetWaitsForAProcessHoldingTheLockAndThenLands(t *testing.T) {
	w := newWorld(t)
	cmd, stdout, stderr := childReset(t, w.tdb.Path, w.aliceEmail, newPassword)
	tx := holdWriteLock(t, w)
	startChild(t, cmd)

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		t.Fatalf("the reset finished (%v) while the write lock was held: stdout %q, stderr %q", err, stdout, stderr)
	case <-time.After(3 * time.Second):
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("release the lock: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the reset failed after the lock was released: %v; stdout %q, stderr %q", err, stdout, stderr)
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the reset did not finish after the lock was released")
	}
	if n := w.sessions(t, w.alice); n != 0 {
		t.Errorf("alice has %d sessions, want none", n)
	}
	if w.key(t, auth.LoginEmailKey(w.aliceEmail)) || w.key(t, auth.CurrentPasswordKey(w.alice)) {
		t.Error("alice's backoff keys survived")
	}
	if code := w.signIn(t, w.aliceEmail, newPassword); code != http.StatusNoContent {
		t.Errorf("sign in with the new password = %d, want 204", code)
	}
	noSecrets(t, "child stdout", stdout.String())
	noSecrets(t, "child stderr", stderr.String())
}

// A lock held past the busy timeout is a clean refusal: exit 1, a message, and
// not one row different afterwards.
func TestResetFailsCleanlyWhenTheLockOutlastsTheBusyTimeout(t *testing.T) {
	w := newWorld(t)
	before := w.snapshot(t)
	cmd, stdout, stderr := childReset(t, w.tdb.Path, w.aliceEmail, newPassword)
	tx := holdWriteLock(t, w)
	startChild(t, cmd)

	err := cmd.Wait()
	if rerr := tx.Rollback(); rerr != nil {
		t.Fatalf("release the lock: %v", rerr)
	}

	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("child: %v, want exit 1; stdout %q, stderr %q", err, stdout, stderr)
	}
	if !strings.Contains(stderr.String(), "locked by another process") || !strings.Contains(stderr.String(), "Nothing was changed.") {
		t.Errorf("stderr %q, want the locked refusal", stderr)
	}
	noSecrets(t, "child stderr", stderr.String())
	if after := w.snapshot(t); after != before {
		t.Errorf("a failed reset wrote:\nbefore %s\nafter  %s", before, after)
	}
}

// A failure after the swap rolls the swap back with it: the credential and
// every session are as they were. The failing statement is injected through
// resetEnv.wrapBegin (testutil.HookBeginner), and the test shows the swap had
// already run inside the transaction when it failed.
func TestResetFailureAfterTheSwapRollsItBack(t *testing.T) {
	for _, failing := range []string{"DeleteSessionsForUser", "ClearLoginAttempts"} {
		t.Run(failing, func(t *testing.T) {
			w := newWorld(t)
			before := w.snapshot(t)
			var ran []string

			got := w.runWrapped(t, func(inner beginner) beginner {
				return testutil.HookBeginner{Inner: inner, Tx: testutil.HookTx{
					FailOn: testutil.Marker(failing),
					Before: func(_ txguard.Tx, query string, _ []any) { ran = append(ran, query) },
				}}
			})

			swapped := false
			for _, q := range ran {
				swapped = swapped || strings.Contains(q, testutil.Marker("SwapCredentialPasswordHash"))
			}
			if !swapped {
				t.Fatalf("the swap never ran before %s failed (ran %d statements): the test proves nothing", failing, len(ran))
			}
			if got.code != 1 || !strings.Contains(got.stderr, "could not be written") || !strings.Contains(got.stderr, "Nothing was changed.") {
				t.Errorf("exit %d, stderr %q; want 1 and an unwritten refusal", got.code, got.stderr)
			}
			if strings.Contains(got.stderr, "another process") || strings.Contains(got.stderr, "locked") {
				t.Errorf("stderr %q blames a lock for an error that is not one", got.stderr)
			}
			if after := w.snapshot(t); after != before {
				t.Errorf("a failed reset left a half write:\nbefore %s\nafter  %s", before, after)
			}
		})
	}
}

// A commit that fails is the one failure whose outcome the command cannot
// vouch for, and it says so instead of "nothing was changed".
func TestResetCommitFailureSaysTheOutcomeIsUnknown(t *testing.T) {
	w := newWorld(t)
	got := w.runWrapped(t, func(inner beginner) beginner {
		return testutil.HookBeginner{Inner: inner, Tx: testutil.HookTx{FailCommit: true}}
	})
	if got.code != 1 || !strings.Contains(got.stderr, "not known") || !strings.Contains(got.stderr, "run the command again") {
		t.Errorf("exit %d, stderr %q; want 1 and an unknown outcome", got.code, got.stderr)
	}
	if strings.Contains(got.stderr, "Nothing was changed") {
		t.Errorf("stderr %q claims nothing changed after a failed commit", got.stderr)
	}
}

// beforeBegin runs fn between the command's lookup and its transaction.
type beforeBegin struct {
	inner beginner
	fn    func()
}

func (b beforeBegin) Begin(ctx context.Context) (txguard.Tx, error) {
	b.fn()
	return b.inner.Begin(ctx)
}

// The transaction reads the account again, under the write lock, and writes
// only if it is still the one the operator looked at. Each change is made after
// the lookup and before the transaction, and each refuses with nothing more
// written than the change itself.
func TestResetRereadsTheAccountInsideTheTransaction(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(t *testing.T, w *world)
		want   string
	}{
		{"soft-deleted", func(t *testing.T, w *world) {
			w.exec(t, `UPDATE users SET deleted_at = ?1 WHERE id = ?2`, testutil.Stamp, w.alice)
		}, "no active account has that email address"},
		{"password changed", func(t *testing.T, w *world) {
			w.exec(t, `UPDATE credentials SET password_hash = ?1 WHERE user_id = ?2`, testutil.PasswordHash(t, "lain lagi lain lagi"), w.alice)
		}, "password changed while the command was running"},
		{"credential removed", func(t *testing.T, w *world) {
			w.exec(t, `DELETE FROM credentials WHERE user_id = ?1`, w.alice)
		}, "no local credential"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := newWorld(t)
			var want string

			got := w.runWrapped(t, func(inner beginner) beginner {
				return beforeBegin{inner: inner, fn: func() {
					tc.change(t, w)
					want = w.snapshot(t)
				}}
			})

			if want == "" {
				t.Fatal("the change never ran: the test proves nothing")
			}
			if got.code != 1 || !strings.Contains(got.stderr, tc.want) {
				t.Errorf("exit %d, stderr %q; want 1 and %q", got.code, got.stderr, tc.want)
			}
			if after := w.snapshot(t); after != want {
				t.Errorf("the refused reset wrote:\nwant %s\nafter %s", want, after)
			}
		})
	}
}

// A path that is not a SQLite database is refused before the driver is opened
// on it: not one byte of it changes and no -wal or -shm appears beside it.
func TestResetRefusesAFileThatIsNotADatabaseUntouched(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content []byte
	}{
		{"empty", nil},
		{"text", []byte("this is not a database, it is a note someone left here\n")},
		{"short", []byte("SQLite")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := dir + "/afloat.db"
			if err := os.WriteFile(path, tc.content, 0o600); err != nil {
				t.Fatal(err)
			}

			got := runAgainst(t, config.Config{DatabasePath: path}, []string{"a@example.test"}, lines(newPassword), neverPrompted(t))

			if got.code != 1 || !strings.Contains(got.stderr, "is not a SQLite database") {
				t.Errorf("exit %d, stderr %q; want 1 and not a database", got.code, got.stderr)
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(after, tc.content) {
				t.Errorf("file is now %q (%v), want its %d bytes untouched", after, err, len(tc.content))
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Errorf("directory holds %v (%v), want only the file", entries, err)
			}
		})
	}
}
