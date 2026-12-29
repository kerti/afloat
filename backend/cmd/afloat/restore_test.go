package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/app"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// `afloat restore <file>` (docs/adr/go/0007-backups.md, "afloat restore <file>:
// a lost instance"): tests, on a real source database that takes a real Backup
// and a real target database that lacks the Household, through the real login.

const (
	passAlice = "alice menanam melati"
	passBob   = "bob membaca peta tua"
	passNew   = "ganti sandi setelah pulih"
)

// restoreFixture is a Backup of a Household with every kind of row, and the
// people in it: two live Members (alice, bob) and a soft-deleted User (carol)
// who still owns an Expense.
type restoreFixture struct {
	path              string
	household         uuid.UUID
	alice, bob, carol uuid.UUID
	hash              string
}

const (
	aliceEmail = "alice@example.test"
	bobEmail   = "bob@example.test"
	carolEmail = "carol@example.test"
)

func newRestoreFixture(t *testing.T) restoreFixture {
	t.Helper()
	ctx := context.Background()
	src := testutil.NewTestDB(t)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := src.Pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("seed %q: %v", query, err)
		}
	}
	hid := src.CreateHousehold(t, "Rumah")
	fx := restoreFixture{household: hid}
	// Created bob first: the command lists by email, not by age.
	fx.bob = src.CreateUser(t, hid, bobEmail, "Bob")
	fx.alice = src.CreateUser(t, hid, aliceEmail, "Alice")
	fx.carol = src.CreateUser(t, hid, carolEmail, "Carol")
	exec(`UPDATE users SET deleted_at = ?1, locale = 'id-ID', appearance = 'dark', time_zone = 'Asia/Makassar' WHERE id = ?2`, testutil.Stamp, fx.carol)
	exec(`UPDATE households SET period_start_day = 5, day_starts_at = '03:30', expected_monthly_income = 15000000000, allowance_mode = 'adaptive' WHERE id = ?1`, hid)

	cash := src.CreatePocket(t, hid, "Cash")
	card := src.CreatePocket(t, hid, "Card")
	exec(`UPDATE pockets SET active = 0 WHERE id = ?1`, card)
	food := src.CreateCategory(t, hid, "Food", "daily")
	rent := src.CreateCategory(t, hid, "Rent", "commitment")
	for _, p := range []string{"2026-11", "2026-12"} {
		exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, ?3)`, hid, p, testutil.Stamp)
		exec(`INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, 90000000000, ?3)`, hid, p, testutil.Stamp)
		exec(`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, 30000000000, ?4)`, hid, p, food, testutil.Stamp)
		exec(`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, NULL, ?4)`, hid, p, rent, testutil.Stamp)
	}
	src.CreateExpense(t, hid, cash, testutil.ExpenseOpts{Category: food})
	src.CreateExpense(t, hid, cash, testutil.ExpenseOpts{Deleted: true})
	refund := src.CreateExpense(t, hid, card, testutil.ExpenseOpts{})
	exec(`UPDATE expenses SET amount = -123450000, occurred_on = '2026-12-02' WHERE id = ?1`, refund)
	owned := src.CreateExpense(t, hid, cash, testutil.ExpenseOpts{})
	exec(`UPDATE expenses SET ownership = 'sole_owner', owner_user_id = ?2, description = 'Lunch & <tea>' WHERE id = ?1`, owned, fx.carol)

	dir := t.TempDir()
	svc := backup.NewService(backup.Deps{
		Querier: src.Queries, Beginner: src.Pool, Check: src.QuickCheck, Dir: dir, AppVersion: "test",
		Now: func() time.Time { return time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC) },
	})
	schedCtx, stopSched := context.WithCancel(ctx)
	schedDone := backup.NewScheduler(svc, nil).Start(schedCtx, schedCtx.Done())
	entry, _, err := svc.Take(ctx, hid)
	stopSched()
	<-schedDone
	if err != nil {
		t.Fatalf("take a Backup: %v", err)
	}
	fx.path = filepath.Join(dir, entry.Name.String())
	fx.hash = householdHash(t, src, hid)
	return fx
}

// householdHash is the change hash of the Household's rows, which is the same
// when the rows are, byte for byte, the same.
func householdHash(t *testing.T, tdb *testutil.TestDB, hid uuid.UUID) string {
	t.Helper()
	rows, err := backup.ReadRows(context.Background(), tdb.Pool, hid)
	if err != nil {
		t.Fatalf("read rows: %v", err)
	}
	sections, err := rows.Sections()
	if err != nil {
		t.Fatalf("sections: %v", err)
	}
	h, err := sections.ChangeHash()
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	return h
}

// rewrite is the fixture's file, decoded, changed and written again as gzip, so
// a test can hand the command a file that is wrong in one way.
func (fx restoreFixture) rewrite(t *testing.T, change func(*backup.File)) string {
	t.Helper()
	f, err := os.Open(fx.path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	file, err := backup.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	change(file)
	raw, err := file.Encode()
	if err != nil {
		t.Fatal(err)
	}
	zipped, err := backup.Gzip(raw)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "changed.json.gz")
	if err := os.WriteFile(out, zipped, 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// instance is an instance that lost its Household: a migrated database with, when
// asked, another Household that must come through untouched.
type instance struct {
	tdb       *testutil.TestDB
	neighbour uuid.UUID
}

func newTarget(t *testing.T, withNeighbour bool) *instance {
	t.Helper()
	tg := &instance{tdb: testutil.NewTestDB(t)}
	if withNeighbour {
		tg.neighbour = tg.tdb.CreateHousehold(t, "Tetangga")
		user := tg.tdb.CreateUser(t, tg.neighbour, "tetangga@example.test", "Tetangga")
		tg.tdb.CreatePocket(t, tg.neighbour, "Dompet")
		if _, err := tg.tdb.Pool.Exec(context.Background(),
			`INSERT INTO credentials (user_id, password_hash, created_at, updated_at) VALUES (?1, ?2, ?3, ?3)`,
			user, testutil.PasswordHash(t, "tetangga punya sandi"), testutil.Stamp); err != nil {
			t.Fatal(err)
		}
	}
	return tg
}

func (tg *instance) config(founding bool) config.Config {
	return config.Config{DatabasePath: tg.tdb.Path, FoundingDisabled: founding}
}

// snapshot is every row of every table the command could write, as JSON in a
// fixed order: equal exactly when nothing was written.
func (tg *instance) snapshot(t *testing.T) string {
	t.Helper()
	var out strings.Builder
	for _, table := range []string{
		"households", "users", "credentials", "sessions", "login_attempts",
		"pockets", "categories", "budgets", "monthly_budgets", "allocations", "expenses",
	} {
		rows, err := tg.tdb.Pool.Query(context.Background(), "SELECT j FROM "+table+"_j ORDER BY j")
		if err != nil {
			t.Fatalf("snapshot %s: %v", table, err)
		}
		for rows.Next() {
			var j string
			if err := rows.Scan(&j); err != nil {
				t.Fatal(err)
			}
			out.WriteString(table + " " + j + "\n")
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return out.String()
}

// fileSum is the database file and its write-ahead log, as one digest: equal
// exactly when not a byte of either changed.
func fileSum(t *testing.T, path string) string {
	t.Helper()
	h := sha256.New()
	for _, p := range []string{path, path + "-wal"} {
		b, err := os.ReadFile(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		h.Write(b)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (tg *instance) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := tg.tdb.Pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

var restoreNow = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

// runRestoreCmd drives the command and fails the test if anything it printed or
// logged holds a password or a hash.
func runRestoreCmd(t *testing.T, cfg config.Config, args []string, stdin string, prompt func(string) (string, error), wrap func(beginner) beginner) result {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	var stdout, stderr bytes.Buffer
	code := runRestore(context.Background(), args, restoreEnv{
		stdin:      strings.NewReader(stdin),
		stdout:     &stdout,
		stderr:     &stderr,
		prompt:     prompt,
		loadConfig: func() (config.Config, error) { return cfg, nil },
		now:        func() time.Time { return restoreNow },
		wrapBegin:  wrap,
	})
	for where, text := range map[string]string{"stdout": stdout.String(), "stderr": stderr.String(), "log": logs.String()} {
		for _, secret := range []string{passAlice, passBob, passNew, agePassphrase, "sembilan9", "password123", "$argon2id"} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds %q: %q", where, secret, text)
			}
		}
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func (tg *instance) restore(t *testing.T, path, stdin string) result {
	t.Helper()
	return runRestoreCmd(t, tg.config(true), []string{path}, stdin, nil, nil)
}

func bothPasswords() string { return passAlice + "\n" + passBob + "\n" }

var signIns int

// signIn posts to the real handler stack over the target's database.
func (tg *instance) signIn(t *testing.T, email, password string) int {
	t.Helper()
	cfg, err := config.LoadFrom(map[string]string{"AFLOAT_DATABASE_PATH": tg.tdb.Path})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	body := `{"email":"` + email + `","password":"` + password + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/auth/local/login", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	// Its own address each time: a failed sign-in backs its address off, and this
	// test is about the password and not about the throttle.
	signIns++
	req.RemoteAddr = fmt.Sprintf("192.0.2.%d:4000", signIns)
	app.NewHandler(cfg, tg.tdb.DB).ServeHTTP(rec, req)
	return rec.Code
}

// The whole of it, over a pipe: the Household comes back with the file's ids and
// every byte of every row the Backup holds, its Users with no credential until
// the command sets one, a soft-deleted User stays deleted and gets none, and
// another Household on the instance is not touched.
func TestRestoreLoadsTheHouseholdWithTheFilesIds(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, true)
	neighbour := tg.snapshotOf(t, tg.neighbour)

	got := tg.restore(t, fx.path, bothPasswords())

	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if h := householdHash(t, tg.tdb, fx.household); h != fx.hash {
		t.Errorf("the restored Household's rows hash to %s, the Backup's to %s", h, fx.hash)
	}
	for _, id := range []uuid.UUID{fx.alice, fx.bob, fx.carol} {
		if n := tg.count(t, `SELECT count(*) FROM users WHERE id = ?1 AND household_id = ?2`, id, fx.household); n != 1 {
			t.Errorf("User %s is on the instance %d times, want once with the file's id", id, n)
		}
	}
	for _, id := range []uuid.UUID{fx.alice, fx.bob} {
		if n := tg.count(t, `SELECT count(*) FROM credentials WHERE user_id = ?1`, id); n != 1 {
			t.Errorf("Member %s has %d credentials, want 1", id, n)
		}
	}
	if n := tg.count(t, `SELECT count(*) FROM credentials WHERE user_id = ?1`, fx.carol); n != 0 {
		t.Errorf("the soft-deleted User has %d credentials, want none", n)
	}
	if n := tg.count(t, `SELECT count(*) FROM sessions`); n != 0 {
		t.Errorf("%d sessions, want none: nobody is signed in by a restore", n)
	}
	var created string
	if err := tg.tdb.Pool.QueryRow(context.Background(), `SELECT created_at FROM credentials WHERE user_id = ?1`, fx.alice).Scan(&created); err != nil || created != "2026-12-23T10:00:00.000Z" {
		t.Errorf("credential created_at = %q (%v), want the injected clock's instant", created, err)
	}
	if after := tg.snapshotOf(t, tg.neighbour); after != neighbour {
		t.Errorf("the other Household changed:\nbefore %s\nafter  %s", neighbour, after)
	}
	if !strings.Contains(got.stdout, "Restored the Household") {
		t.Errorf("stdout = %q, want it to say what was done", got.stdout)
	}
}

// snapshotOf is the rows a Household owns, for the "left it byte-identical"
// proof of a neighbour.
func (tg *instance) snapshotOf(t *testing.T, household uuid.UUID) string {
	t.Helper()
	var out strings.Builder
	for _, q := range []string{
		`SELECT j FROM households_j WHERE id = ?1`,
		`SELECT j FROM users_j WHERE household_id = ?1`,
		`SELECT j FROM credentials_j WHERE user_id IN (SELECT id FROM users WHERE household_id = ?1)`,
		`SELECT j FROM pockets_j WHERE household_id = ?1`,
	} {
		rows, err := tg.tdb.Pool.Query(context.Background(), q+" ORDER BY j", household)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var j string
			if err := rows.Scan(&j); err != nil {
				t.Fatal(err)
			}
			out.WriteString(j + "\n")
		}
		_ = rows.Close()
	}
	return out.String()
}

// A restored Member signs in through the real POST /auth/local/login with the
// password set for them: the lines are read in the order the command listed the
// Members (by email), not the order they were created in or the file lists them.
func TestARestoredMemberSignsInWithThePasswordSet(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)

	got := tg.restore(t, fx.path, bothPasswords())
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}

	for _, tc := range []struct {
		email, password string
		want            int
	}{
		{aliceEmail, passAlice, http.StatusNoContent},
		{bobEmail, passBob, http.StatusNoContent},
		{aliceEmail, passBob, http.StatusUnauthorized},
		{bobEmail, passAlice, http.StatusUnauthorized},
		{carolEmail, passAlice, http.StatusUnauthorized},
	} {
		if code := tg.signIn(t, tc.email, tc.password); code != tc.want {
			t.Errorf("sign in as %s with %q: %d, want %d", tc.email, tc.password, code, tc.want)
		}
	}
}

// R2: before it reads, the command prints the Members in the order it reads
// their lines, on stderr, so the operator can see who each line is for.
func TestRestoreListsTheMembersBeforeItReadsInTheOrderOfTheirEmail(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)

	got := tg.restore(t, fx.path, bothPasswords())

	a, b := strings.Index(got.stderr, aliceEmail), strings.Index(got.stderr, bobEmail)
	if a < 0 || b < 0 || a > b {
		t.Errorf("stderr = %q, want alice listed before bob", got.stderr)
	}
	if strings.Contains(got.stderr, carolEmail) || strings.Contains(got.stdout, carolEmail) {
		t.Errorf("the soft-deleted User is listed as a Member to give a password: stderr %q", got.stderr)
	}
}

// reset-password refuses a Member before the restore (the account is not on the
// instance at all) and accepts them after (the restore gave them a credential):
// the 14 Dec ruling that it never creates a first password stands.
func TestResetPasswordRefusesTheMemberBeforeTheRestoreAndAcceptsAfter(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)

	before := runAgainst(t, tg.config(true), []string{aliceEmail}, lines(passNew), nil)
	if before.code != 1 || !strings.Contains(before.stderr, "no active account") {
		t.Fatalf("before the restore: exit %d, stderr %q; want a refusal", before.code, before.stderr)
	}

	if got := tg.restore(t, fx.path, bothPasswords()); got.code != 0 {
		t.Fatalf("restore: exit %d, stderr %q", got.code, got.stderr)
	}

	after := runAgainst(t, tg.config(true), []string{aliceEmail}, lines(passNew), nil)
	if after.code != 0 {
		t.Fatalf("after the restore: exit %d, stderr %q; want 0", after.code, after.stderr)
	}
	if code := tg.signIn(t, aliceEmail, passNew); code != http.StatusNoContent {
		t.Errorf("sign in with the reset password: %d, want 204", code)
	}
	if code := tg.signIn(t, aliceEmail, passAlice); code != http.StatusUnauthorized {
		t.Errorf("sign in with the replaced password: %d, want 401", code)
	}
}

// R3: founding left open earns one stderr line and nothing else; the line
// gates nothing and is absent when the setting is on.
func TestRestoreRemindsThatARestoredHouseholdDoesNotCloseFounding(t *testing.T) {
	for _, tc := range []struct {
		name     string
		disabled bool
		want     int
	}{{"open", false, 1}, {"closed", true, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newRestoreFixture(t)
			tg := newTarget(t, false)

			got := runRestoreCmd(t, tg.config(tc.disabled), []string{fx.path}, bothPasswords(), nil, nil)

			if got.code != 0 {
				t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
			}
			if n := strings.Count(got.stderr, "AFLOAT_FOUNDING_DISABLED"); n != tc.want {
				t.Errorf("stderr names AFLOAT_FOUNDING_DISABLED %d times, want %d: %q", n, tc.want, got.stderr)
			}
		})
	}
}

// On a terminal each Member is asked twice, without echo, by name; a pair that
// disagrees is a refusal.
func TestRestoreFromATerminalAsksEachMemberTwice(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	prompt, asked := scriptedPrompts(t, passAlice, passAlice, passBob, passBob)

	got := runRestoreCmd(t, tg.config(true), []string{fx.path}, "", prompt, nil)

	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q; want 0", got.code, got.stderr)
	}
	if len(*asked) != 4 || !strings.Contains((*asked)[0], aliceEmail) || !strings.Contains((*asked)[1], aliceEmail) ||
		!strings.Contains((*asked)[2], bobEmail) || !strings.Contains((*asked)[3], bobEmail) {
		t.Errorf("asked %q, want alice twice then bob twice", *asked)
	}
	if code := tg.signIn(t, bobEmail, passBob); code != http.StatusNoContent {
		t.Errorf("sign in as bob: %d, want 204", code)
	}
}

// Every refusal writes nothing: the rows are the rows they were, and not a byte
// of the file or its log moved.
func TestEveryRefusalWritesNothing(t *testing.T) {
	fx := newRestoreFixture(t)

	// An unreadable, a totals-mismatched and a rule-breaking file: three ways the
	// in-app validation refuses, through the shared loader.
	garbage := filepath.Join(t.TempDir(), "garbage.json.gz")
	if err := os.WriteFile(garbage, []byte("not a backup at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	var truncated bytes.Buffer
	zw := gzip.NewWriter(&truncated)
	_, _ = zw.Write([]byte(`{"format_version":1,`))
	_ = zw.Close()
	truncatedPath := filepath.Join(t.TempDir(), "truncated.json.gz")
	if err := os.WriteFile(truncatedPath, truncated.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	badTotals := fx.rewrite(t, func(f *backup.File) { f.Totals.Rows.Expenses++ })
	badRow := fx.rewrite(t, func(f *backup.File) { f.Pockets[0].PocketDisplayName = " padded " })
	badHousehold := fx.rewrite(t, func(f *backup.File) { f.HouseholdID = "not-a-uuid" })
	noMember := fx.rewrite(t, func(f *backup.File) {
		for i := range f.Users {
			gone := testutil.Stamp
			f.Users[i].DeletedAt = &gone
		}
	})
	missing := filepath.Join(t.TempDir(), "absent.json.gz")

	for _, tc := range []struct {
		name  string
		path  string
		stdin string
		want  string
	}{
		{"unreadable file", garbage, bothPasswords(), "not a Backup this version can read"},
		{"truncated file", truncatedPath, bothPasswords(), "not a Backup this version can read"},
		{"totals that do not match", badTotals, bothPasswords(), "totals do not match"},
		{"a row the rules refuse", badRow, bothPasswords(), "not a Backup this version can read"},
		{"a Household id that is not one", badHousehold, bothPasswords(), "not a Backup this version can read"},
		{"a Household with no live Member", noMember, "", "has no live Member"},
		{"a file that is not there", missing, bothPasswords(), "cannot read the file"},
		{"a directory", filepath.Dir(fx.path), bothPasswords(), "cannot read the file"},
		{"no password lines", fx.path, "", "fewer password lines"},
		{"one password line", fx.path, passAlice + "\n", "fewer password lines"},
		{"three password lines", fx.path, bothPasswords() + passAlice + "\n", "more lines than there are Members"},
		{"a blank line after the passwords", fx.path, bothPasswords() + "\n", "more lines than there are Members"},
		{"a password under ten characters", fx.path, passAlice + "\nsembilan9\n", "the password for " + bobEmail + ": that password is too short"},
		{"a breached password", fx.path, "password123\n" + passBob + "\n", "the password for " + aliceEmail + ": that password is on the list"},
		{"a password over 1024 characters", fx.path, passAlice + "\n" + strings.Repeat("a", 1025) + "\n", "too long"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := newTarget(t, true)
			before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)

			got := tg.restore(t, tc.path, tc.stdin)

			if got.code != 1 || !strings.Contains(got.stderr, tc.want) || !strings.Contains(got.stderr, "Nothing was written.") {
				t.Errorf("exit %d, stderr %q; want 1, %q and an unwritten refusal", got.code, got.stderr, tc.want)
			}
			if after := tg.snapshot(t); after != before {
				t.Errorf("a refused restore wrote:\nbefore %s\nafter  %s", before, after)
			}
			if fileSum(t, tg.tdb.Path) != sum {
				t.Error("the database file or its log changed")
			}
		})
	}
}

// O3: an instance that already holds the file's Household refuses and says to
// use the in-app Restore; a second run does not wipe or replace. A soft-deleted
// Household is held as much as a live one.
func TestRestoreRefusesAnInstanceThatHoldsTheHousehold(t *testing.T) {
	t.Run("after a restore", func(t *testing.T) {
		fx := newRestoreFixture(t)
		tg := newTarget(t, false)
		if got := tg.restore(t, fx.path, bothPasswords()); got.code != 0 {
			t.Fatalf("first restore: exit %d, stderr %q", got.code, got.stderr)
		}
		before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)

		got := tg.restore(t, fx.path, passNew+"\n"+passNew+"\n")

		if got.code != 1 || !strings.Contains(got.stderr, "use Restore in Settings") || !strings.Contains(got.stderr, "Nothing was written.") {
			t.Errorf("exit %d, stderr %q; want 1 and the in-app Restore named", got.code, got.stderr)
		}
		if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
			t.Error("a second restore changed the instance")
		}
		if strings.Contains(got.stderr, "one password per line") {
			t.Errorf("stderr %q asked for passwords of a restore it was going to refuse", got.stderr)
		}
	})
	t.Run("a soft-deleted Household", func(t *testing.T) {
		fx := newRestoreFixture(t)
		tg := newTarget(t, false)
		if _, err := tg.tdb.Pool.Exec(context.Background(),
			`INSERT INTO households (id, household_display_name, created_at, updated_at, deleted_at) VALUES (?1, 'Lama', ?2, ?2, ?2)`,
			fx.household, testutil.Stamp); err != nil {
			t.Fatal(err)
		}
		before := tg.snapshot(t)

		got := tg.restore(t, fx.path, bothPasswords())

		if got.code != 1 || !strings.Contains(got.stderr, "use Restore in Settings") {
			t.Errorf("exit %d, stderr %q; want 1 and the in-app Restore named", got.code, got.stderr)
		}
		if tg.snapshot(t) != before {
			t.Error("a refused restore wrote")
		}
	})
}

// An address held by a live User of another Household is a refusal that names
// it, whatever its case, before the operator is asked for anything. An address
// held only by a soft-deleted User is free.
func TestRestoreRefusesAnAddressAnotherHouseholdHolds(t *testing.T) {
	fx := newRestoreFixture(t)

	t.Run("live", func(t *testing.T) {
		tg := newTarget(t, true)
		tg.tdb.CreateUser(t, tg.neighbour, "Bob@Example.Test", "Someone else")
		before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)

		got := tg.restore(t, fx.path, bothPasswords())

		if got.code != 1 || !strings.Contains(got.stderr, bobEmail) || !strings.Contains(got.stderr, "another Household") || !strings.Contains(got.stderr, "Nothing was written.") {
			t.Errorf("exit %d, stderr %q; want 1 naming %s", got.code, got.stderr, bobEmail)
		}
		if strings.Contains(got.stderr, "one password per line") {
			t.Errorf("stderr %q asked for passwords before the refusal", got.stderr)
		}
		if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
			t.Error("a refused restore wrote")
		}
	})
	t.Run("soft-deleted", func(t *testing.T) {
		tg := newTarget(t, true)
		gone := tg.tdb.CreateUser(t, tg.neighbour, bobEmail, "Gone")
		if _, err := tg.tdb.Pool.Exec(context.Background(), `UPDATE users SET deleted_at = ?1 WHERE id = ?2`, testutil.Stamp, gone); err != nil {
			t.Fatal(err)
		}

		if got := tg.restore(t, fx.path, bothPasswords()); got.code != 0 {
			t.Errorf("exit %d, stderr %q; want 0: a deleted User's address is free", got.code, got.stderr)
		}
	})
}

// A path that is not an existing SQLite database is refused before it is
// opened: nothing is created, nothing is changed. A database with no schema, or
// a different one, is refused with the server's own message, and never migrated.
func TestRestoreRefusesADatabaseItCannotUse(t *testing.T) {
	fx := newRestoreFixture(t)
	args := []string{fx.path}

	t.Run("absent", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "afloat.db")
		got := runRestoreCmd(t, config.Config{DatabasePath: path}, args, bothPasswords(), nil, nil)
		if got.code != 1 || !strings.Contains(got.stderr, "there is no database at AFLOAT_DATABASE_PATH") {
			t.Errorf("exit %d, stderr %q; want 1 and no database", got.code, got.stderr)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat %s: %v, want it absent", path, err)
		}
	})
	t.Run("not SQLite", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "afloat.db")
		note := []byte("this is a note someone left here, not a database\n")
		if err := os.WriteFile(path, note, 0o600); err != nil {
			t.Fatal(err)
		}
		got := runRestoreCmd(t, config.Config{DatabasePath: path}, args, bothPasswords(), nil, nil)
		if got.code != 1 || !strings.Contains(got.stderr, "is not a SQLite database") {
			t.Errorf("exit %d, stderr %q; want 1 and not a database", got.code, got.stderr)
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(after, note) {
			t.Errorf("file is now %q (%v), want it untouched", after, err)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Errorf("directory holds %v (%v), want only the file", entries, err)
		}
	})
	t.Run("schema mismatch", func(t *testing.T) {
		tg := newTarget(t, false)
		if _, err := tg.tdb.Pool.Exec(context.Background(), `ALTER TABLE users ADD COLUMN stray TEXT`); err != nil {
			t.Fatal(err)
		}
		before := tg.snapshot(t)
		got := tg.restore(t, fx.path, bothPasswords())
		if got.code != 1 || !strings.Contains(got.stderr, "the database schema does not match this version of afloat") {
			t.Errorf("exit %d, stderr %q; want 1 and the server's mismatch message", got.code, got.stderr)
		}
		if tg.snapshot(t) != before {
			t.Error("a refused restore wrote")
		}
	})
	t.Run("no schema", func(t *testing.T) {
		empty := testutil.NewEmptyDB(t)
		got := runRestoreCmd(t, config.Config{DatabasePath: empty.Path}, args, bothPasswords(), nil, nil)
		if got.code != 1 {
			t.Errorf("exit %d, stderr %q; want 1", got.code, got.stderr)
		}
		var tables int
		if err := empty.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM sqlite_schema`).Scan(&tables); err != nil {
			t.Fatal(err)
		}
		if tables != 0 {
			t.Errorf("the database has %d schema objects after a refused restore, want the nothing it had", tables)
		}
	})
}

// An abandoned prompt writes nothing: the command fails between two Members, or
// on a pair that disagrees, and the database is byte-identical.
func TestAnAbandonedPromptLeavesTheDatabaseByteIdentical(t *testing.T) {
	fx := newRestoreFixture(t)
	for _, tc := range []struct {
		name    string
		answers []string
		fail    error
		want    string
	}{
		{"closed after the first Member", []string{passAlice, passAlice}, io.EOF, "no password was given"},
		{"closed on the very first", nil, io.EOF, "no password was given"},
		{"a pair that disagrees", []string{passAlice, passAlice, passBob, passBob + "x"}, nil, "the two entries differ"},
		{"a read that fails", []string{passAlice, passAlice}, errors.New("terminal went away"), "read the password"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := newTarget(t, true)
			before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)
			n := 0
			prompt := func(string) (string, error) {
				if n >= len(tc.answers) {
					return "", tc.fail
				}
				n++
				return tc.answers[n-1], nil
			}

			got := runRestoreCmd(t, tg.config(true), []string{fx.path}, "", prompt, nil)

			if got.code != 1 || !strings.Contains(got.stderr, tc.want) || !strings.Contains(got.stderr, "Nothing was written.") {
				t.Errorf("exit %d, stderr %q; want 1 and %q", got.code, got.stderr, tc.want)
			}
			if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
				t.Error("an abandoned prompt changed the database")
			}
		})
	}
}

// One transaction: a statement that fails after the Household, the Users and the
// credentials are in leaves none of them, and a commit that fails is the one
// failure that says the outcome is not known.
func TestRestoreIsOneTransaction(t *testing.T) {
	fx := newRestoreFixture(t)

	// Statements after the Household, the Users, the credentials and the six
	// tables are in (the INSERTs of the rows themselves are prepared and so go
	// around the hook; an id that clashes, below, breaks them for real).
	for _, failing := range []string{"RestoreCountPockets", "RestoreSumExpenses", "BackupUsers"} {
		t.Run(failing, func(t *testing.T) {
			tg := newTarget(t, true)
			before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)
			var ran []string

			got := runRestoreCmd(t, tg.config(true), []string{fx.path}, bothPasswords(), nil, func(inner beginner) beginner {
				return testutil.HookBeginner{Inner: inner, Tx: testutil.HookTx{
					FailOn: testutil.Marker(failing),
					Before: func(_ txguard.Tx, query string, _ []any) { ran = append(ran, query) },
				}}
			})

			household := false
			for _, q := range ran {
				household = household || strings.Contains(q, testutil.Marker("LoadInsertHousehold"))
			}
			if !household {
				t.Fatalf("the Household was never inserted before %s failed: the test proves nothing", failing)
			}
			if got.code != 1 || !strings.Contains(got.stderr, "could not be written") || !strings.Contains(got.stderr, "Nothing was written.") {
				t.Errorf("exit %d, stderr %q; want 1 and an unwritten refusal", got.code, got.stderr)
			}
			if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
				t.Error("a failed restore left a half write")
			}
		})
	}

	t.Run("commit", func(t *testing.T) {
		tg := newTarget(t, false)
		got := runRestoreCmd(t, tg.config(true), []string{fx.path}, bothPasswords(), nil, func(inner beginner) beginner {
			return testutil.HookBeginner{Inner: inner, Tx: testutil.HookTx{FailCommit: true}}
		})
		if got.code != 1 || !strings.Contains(got.stderr, "not known") || !strings.Contains(got.stderr, "run the command again") {
			t.Errorf("exit %d, stderr %q; want 1 and an unknown outcome", got.code, got.stderr)
		}
		if strings.Contains(got.stderr, "Nothing was written") {
			t.Errorf("stderr %q claims nothing was written after a failed commit", got.stderr)
		}
	})
}

// An id another Household holds, in any table the file writes, is one refusal
// that rolls back the Household, its Users and its credentials with it.
func TestRestoreRefusesAnIdAnotherHouseholdHolds(t *testing.T) {
	fx := newRestoreFixture(t)
	f, err := os.Open(fx.path)
	if err != nil {
		t.Fatal(err)
	}
	file, err := backup.Decode(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, query, id string }{
		{"a Pocket", `INSERT INTO pockets (id, household_id, pocket_display_name, created_at, updated_at) VALUES (?1, ?2, 'Dompet lain', ?3, ?3)`, file.Pockets[0].ID},
		{"an Expense", `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at)
			SELECT ?1, ?2, '2026-11-01', ?3, 10000, 'IDR', id, ?3, ?3 FROM pockets WHERE household_id = ?2 LIMIT 1`, file.Expenses[0].ID},
		{"a User", `INSERT INTO users (id, household_id, email, user_display_name, created_at, updated_at) VALUES (?1, ?2, 'lain@example.test', 'Lain', ?3, ?3)`, fx.alice.String()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := newTarget(t, true)
			if _, err := tg.tdb.Pool.Exec(context.Background(), tc.query, tc.id, tg.neighbour, testutil.Stamp); err != nil {
				t.Fatal(err)
			}
			before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)

			got := tg.restore(t, fx.path, bothPasswords())

			if got.code != 1 || !strings.Contains(got.stderr, "held by another Household's row") || !strings.Contains(got.stderr, "Nothing was written.") {
				t.Errorf("exit %d, stderr %q; want 1 and an id clash", got.code, got.stderr)
			}
			if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
				t.Error("a restore refused for an id clash left rows behind")
			}
		})
	}
}

// The instance is asked again under the write lock: a Household that landed
// between the first look and the transaction is a refusal, with nothing of this
// command's written.
func TestRestoreLooksAgainInsideTheTransaction(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	got := runRestoreCmd(t, tg.config(true), []string{fx.path}, bothPasswords(), nil, func(inner beginner) beginner {
		return beforeBegin{inner: inner, fn: func() {
			if _, err := tg.tdb.Pool.Exec(context.Background(),
				`INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES (?1, 'Tiba', ?2, ?2)`,
				fx.household, testutil.Stamp); err != nil {
				t.Fatal(err)
			}
		}}
	})

	if got.code != 1 || !strings.Contains(got.stderr, "use Restore in Settings") {
		t.Errorf("exit %d, stderr %q; want 1 and the in-app Restore named", got.code, got.stderr)
	}
	if n := tg.count(t, `SELECT count(*) FROM users`); n != 0 {
		t.Errorf("%d Users written beside a Household that landed first, want none", n)
	}
}

// Passwords are never an argument and the usage text never echoes what was
// typed: no argument, a second, and a flag are usage errors with nothing read.
func TestRestoreTakesExactlyOneFileArgument(t *testing.T) {
	fx := newRestoreFixture(t)
	for _, args := range [][]string{
		nil,
		{fx.path, passAlice},
		{"--password=" + passAlice, fx.path},
		{"-p"},
		{""},
	} {
		tg := newTarget(t, false)
		before := tg.snapshot(t)
		got := runRestoreCmd(t, tg.config(true), args, bothPasswords(), neverPrompted(t), nil)
		if got.code != 2 || !strings.Contains(got.stderr, "usage: afloat restore <file>") {
			t.Errorf("afloat restore %q: exit %d, stderr %q; want 2 and usage", args, got.code, got.stderr)
		}
		if tg.snapshot(t) != before {
			t.Errorf("afloat restore %q wrote", args)
		}
	}
}

// A configuration that is refused is a refusal, as it is for the other
// subcommands.
func TestRestoreRefusesAnOldSettingName(t *testing.T) {
	t.Setenv("COOKIE_SECURE", "")
	var stdout, stderr bytes.Buffer
	code := runRestore(context.Background(), []string{"household.json.gz"}, restoreEnv{
		stdin: strings.NewReader(bothPasswords()), stdout: &stdout, stderr: &stderr,
		loadConfig: config.Load, now: time.Now,
	})
	if code != 1 || !strings.Contains(stderr.String(), renamedWant) {
		t.Errorf("exit = %d, stderr %q; want 1 and %q", code, stderr.String(), renamedWant)
	}
}

// A file over the cap that an upload has is refused as that cap, and not read
// on to the end of the disk.
func TestRestoreRefusesAFileOverTheUploadCap(t *testing.T) {
	fx := newRestoreFixture(t)
	was := backup.UploadMaxBytes
	backup.UploadMaxBytes = 64
	t.Cleanup(func() { backup.UploadMaxBytes = was })
	tg := newTarget(t, false)
	before := tg.snapshot(t)

	got := tg.restore(t, fx.path, bothPasswords())

	if got.code != 1 || !strings.Contains(got.stderr, "over a cap (upload_bytes, 64)") {
		t.Errorf("exit %d, stderr %q; want 1 and the upload cap", got.code, got.stderr)
	}
	if tg.snapshot(t) != before {
		t.Error("a refused restore wrote")
	}
}

func TestReadPipedPasswords(t *testing.T) {
	for _, tc := range []struct {
		name  string
		in    string
		n     int
		want  []string
		fails error
	}{
		{"two lines", "a\nb\n", 2, []string{"a", "b"}, nil},
		{"no final newline", "a\nb", 2, []string{"a", "b"}, nil},
		{"carriage returns are line endings", "a\r\nb\r\n", 2, []string{"a", "b"}, nil},
		{"spaces are part of a password", " a \n b\n", 2, []string{" a ", " b"}, nil},
		{"an empty line is a line", "\nb\n", 2, []string{"", "b"}, nil},
		{"too few", "a\n", 2, nil, errTooFewLines},
		{"none", "", 1, nil, errTooFewLines},
		{"too many", "a\nb\nc\n", 2, nil, errTooManyLines},
		{"a stray blank line", "a\nb\n\n", 2, nil, errTooManyLines},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readPipedPasswords(strings.NewReader(tc.in), tc.n)
			if !errors.Is(err, tc.fails) {
				t.Fatalf("error = %v, want %v", err, tc.fails)
			}
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Errorf("lines = %q, want %q", got, tc.want)
			}
		})
	}
}

// On a terminal a password the policy refuses is refused before the next Member
// is asked, so the operator does not type a second Member's password to learn
// the first was weak (ADR 0007, R2).
func TestRestoreFromATerminalRefusesAWeakPasswordBeforeAskingTheNextMember(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, true)
	before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)
	prompt, asked := scriptedPrompts(t, "sembilan9", "sembilan9", passBob, passBob)

	got := runRestoreCmd(t, tg.config(true), []string{fx.path}, "", prompt, nil)

	if got.code != 1 || !strings.Contains(got.stderr, "the password for "+aliceEmail+": that password is too short") || !strings.Contains(got.stderr, "Nothing was written.") {
		t.Errorf("exit %d, stderr %q; want 1 and alice's weak password refused", got.code, got.stderr)
	}
	if len(*asked) != 2 {
		t.Errorf("asked %q, want alice twice and nobody after her", *asked)
	}
	for _, label := range *asked {
		if strings.Contains(label, bobEmail) {
			t.Errorf("the prompt for %s was shown after alice's weak password: %q", bobEmail, label)
		}
	}
	if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
		t.Error("a refused restore wrote")
	}
}

// The totals proof, in the database, before the commit: after every row is in,
// something that makes the database disagree with the file's totals rolls the
// whole load back to the byte. Each case moves one thing the proof compares, at
// the moment just before the statement that reads it.
func TestADatabaseThatDisagreesWithTheFilesTotalsRollsBackToTheByte(t *testing.T) {
	fx := newRestoreFixture(t)
	for _, tc := range []struct {
		name, before, tamper string
		// undoBefore and undo put it back before a later statement, for the one
		// comparison that nothing else reads: the total of the Expenses is also the
		// total of their months, so the total alone is wrong only between the two.
		undoBefore, undo string
	}{
		{"a row count", "RestoreCountPockets", `INSERT INTO pockets (id, household_id, pocket_display_name, created_at, updated_at) VALUES ('00000000-0000-7000-8000-00000000aaaa', '` + fx.household.String() + `', 'Extra', '` + testutil.Stamp + `', '` + testutil.Stamp + `')`, "", ""},
		{"the Monthly Budgets' sum", "RestoreSumMonthlyBudgets", `UPDATE monthly_budgets SET monthly_budget = monthly_budget + 100`, "", ""},
		{"the allocations' sum", "RestoreSumAllocations", `UPDATE allocations SET allocation = allocation + 100 WHERE allocation IS NOT NULL`, "", ""},
		{"the Expenses' sum", "RestoreSumExpenses", `UPDATE expenses SET amount = amount + 100 WHERE id = (SELECT min(id) FROM expenses)`,
			"RestoreSumExpensesByMonth", `UPDATE expenses SET amount = amount - 100 WHERE id = (SELECT min(id) FROM expenses)`},
		{"the Expenses of a month", "RestoreSumExpensesByMonth", `UPDATE expenses SET occurred_on = '2026-10-05' WHERE id = (SELECT min(id) FROM expenses WHERE occurred_on LIKE '2026-11-%')`, "", ""},
		{"the Categories' row count", "RestoreCountCategories", dropOne("categories", fx.household), "", ""},
		{"the Budgets' row count", "RestoreCountBudgets", dropOne("budgets", fx.household), "", ""},
		{"the Monthly Budgets' row count", "RestoreCountMonthlyBudgets", dropOne("monthly_budgets", fx.household), "", ""},
		{"the allocations' row count", "RestoreCountAllocations", dropOne("allocations", fx.household), "", ""},
		{"the Expenses' row count", "RestoreCountExpenses", dropOne("expenses", fx.household), "", ""},
		{"the Users written", "BackupUsers", `INSERT INTO users (id, household_id, email, user_display_name, created_at, updated_at) VALUES ('00000000-0000-7000-8000-00000000bbbb', '` + fx.household.String() + `', 'extra@example.test', 'Extra', '` + testutil.Stamp + `', '` + testutil.Stamp + `')`, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tg := newTarget(t, true)
			before, sum := tg.snapshot(t), fileSum(t, tg.tdb.Path)
			tampered := false

			got := runRestoreCmd(t, tg.config(true), []string{fx.path}, bothPasswords(), nil, func(inner beginner) beginner {
				return testutil.HookBeginner{Inner: inner, Tx: testutil.HookTx{
					Before: func(raw txguard.Tx, query string, _ []any) {
						if strings.Contains(query, testutil.Marker(tc.before)+" ") && !tampered {
							tampered = true
							if _, err := raw.ExecContext(context.Background(), `PRAGMA defer_foreign_keys = ON`); err != nil {
								t.Errorf("defer foreign keys: %v", err)
							}
							if _, err := raw.ExecContext(context.Background(), tc.tamper); err != nil {
								t.Errorf("tamper: %v", err)
							}
						}
						if tc.undo != "" && strings.Contains(query, testutil.Marker(tc.undoBefore)+" ") {
							if _, err := raw.ExecContext(context.Background(), tc.undo); err != nil {
								t.Errorf("undo: %v", err)
							}
						}
					},
				}}
			})

			if !tampered {
				t.Fatalf("%s never ran: the test proves nothing", tc.before)
			}
			if got.code != 1 || !strings.Contains(got.stderr, "totals do not match") || !strings.Contains(got.stderr, "Nothing was written.") {
				t.Errorf("exit %d, stderr %q; want 1 and a totals refusal", got.code, got.stderr)
			}
			if tg.snapshot(t) != before || fileSum(t, tg.tdb.Path) != sum {
				t.Error("a failed totals proof left the database changed")
			}
		})
	}
}

// dropOne deletes one of the Household's rows of table, with the foreign keys
// deferred so a row others point at can go too: the transaction never commits.
func dropOne(table string, household uuid.UUID) string {
	return `DELETE FROM ` + table + ` WHERE rowid = (SELECT min(rowid) FROM ` + table + ` WHERE household_id = '` + household.String() + `')`
}

// An address that a live User of another Household takes between the first look
// and the write transaction is a refusal, found under the write lock, and
// nothing of this command's is written.
func TestRestoreLooksAgainAtAddressesInsideTheTransaction(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, true)
	got := runRestoreCmd(t, tg.config(true), []string{fx.path}, bothPasswords(), nil, func(inner beginner) beginner {
		return beforeBegin{inner: inner, fn: func() {
			tg.tdb.CreateUser(t, tg.neighbour, bobEmail, "Arrived")
		}}
	})

	if got.code != 1 || !strings.Contains(got.stderr, bobEmail) || !strings.Contains(got.stderr, "another Household") || !strings.Contains(got.stderr, "Nothing was written.") {
		t.Errorf("exit %d, stderr %q; want 1 naming %s", got.code, got.stderr, bobEmail)
	}
	if n := tg.count(t, `SELECT count(*) FROM households WHERE id = ?1`, fx.household); n != 0 {
		t.Errorf("the Household was written (%d rows) beside an address that arrived first", n)
	}
	if n := tg.count(t, `SELECT count(*) FROM users WHERE household_id = ?1`, fx.household); n != 0 {
		t.Errorf("%d Users written, want none", n)
	}
}
