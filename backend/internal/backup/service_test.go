package backup

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/testutil/cheapscrypt"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// testNow is the instant tests start at, with a millisecond so that taken_at's
// precision is exercised.
var testNow = time.Date(2026, 12, 19, 3, 0, 0, 123*int(time.Millisecond), time.UTC)

// clock is the injected clock, stepped by the test (ADR 0006 R2): nothing in the
// code under test reads the system's.
type clock struct {
	mu     sync.Mutex
	t      time.Time
	timers []*testTimer
}

// testTimer is a timer on the test's clock. It fires from Advance, and never
// from Set, which is how a test makes a timer late.
type testTimer struct {
	at            time.Time
	f             func()
	stopped, done bool
}

func (c *clock) AfterFunc(d time.Duration, f func()) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &testTimer{at: c.t.Add(d), f: f}
	c.timers = append(c.timers, t)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		t.stopped = true
	}
}

// pending is how many timers are armed: neither fired nor stopped.
func (c *clock) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.done {
			n++
		}
	}
	return n
}

// fireEvery runs every callback ever armed, stopped ones too: a timer that had
// already fired when it was stopped.
func (c *clock) fireEvery() {
	c.mu.Lock()
	timers := slices.Clone(c.timers)
	c.mu.Unlock()
	for _, t := range timers {
		t.f()
	}
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// Advance moves the clock and fires the timers then due, on the caller's
// goroutine and outside the clock's lock.
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	var due []func()
	for _, t := range c.timers {
		if !t.stopped && !t.done && !t.at.After(c.t) {
			t.done = true
			due = append(due, t.f)
		}
	}
	c.mu.Unlock()
	for _, f := range due {
		f()
	}
}

type fixture struct {
	t     *testing.T
	tdb   *testutil.TestDB
	dir   string
	clock *clock
	svc   *Service
	hid   uuid.UUID
	n     int
	// The off-site layer's: the settings directory (never the Backup directory)
	// and the fake destination behind the Store seam.
	offsiteDir string
	s3         *fakes3.S3
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	dir := t.TempDir()
	clk := &clock{t: testNow}
	f := &fixture{t: t, tdb: tdb, dir: dir, clock: clk, offsiteDir: filepath.Join(t.TempDir(), "offsite"), s3: fakes3.New()}
	f.svc = f.service("test-version")
	f.hid = tdb.CreateHousehold(t, "Home")
	tdb.CreateUser(t, f.hid, "a@example.com", "A")
	tdb.CreatePocket(t, f.hid, "Cash")
	return f
}

func (f *fixture) service(version string) *Service {
	return f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: version,
		OffsiteDir: f.offsiteDir, OffsiteDial: f.s3.Dial,
	})
}

// newService is NewService as every test of this package builds one, unless it
// asks about the production factor: what it uploads and mails is encrypted at a
// cheap scrypt work factor. This is the one place that says so, and the one that
// gives it the real integrity check of the fixture's database.
func (f *fixture) newService(d Deps) *Service {
	if d.Check == nil {
		d.Check = f.tdb.QuickCheck
	}
	if d.After == nil {
		d.After = f.clock.AfterFunc
	}
	svc := NewService(d)
	svc.offsite.encrypt = cheapscrypt.Encrypt
	return svc
}

// change makes the Household's rows differ from what any Backup holds.
func (f *fixture) change(hid uuid.UUID) {
	f.t.Helper()
	f.n++
	f.tdb.CreatePocket(f.t, hid, fmt.Sprintf("Pocket %d %s", f.n, hid))
}

// files is the directory's file names, sorted.
func (f *fixture) files() []string {
	f.t.Helper()
	des, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	var names []string
	for _, de := range des {
		names = append(names, de.Name())
	}
	slices.Sort(names)
	return names
}

func (f *fixture) backups(hid uuid.UUID) []Entry {
	f.t.Helper()
	entries, err := f.svc.List(hid)
	if err != nil {
		f.t.Fatal(err)
	}
	return entries
}

// scheduledStep and manualStep are the scheduler's two visits, under the lock it
// makes them with, for a test that runs no scheduler.
func (f *fixture) scheduledStep(ctx context.Context, hid uuid.UUID) (Entry, bool, error) {
	defer f.svc.lock(hid)()
	return f.svc.scheduledStep(ctx, hid)
}

func (f *fixture) manualStep(ctx context.Context, hid uuid.UUID) (Entry, bool, error) {
	defer f.svc.lock(hid)()
	return f.svc.manualStep(ctx, hid)
}

func (f *fixture) scheduled(hid uuid.UUID) (Entry, bool) {
	f.t.Helper()
	e, wrote, err := f.scheduledStep(context.Background(), hid)
	if err != nil {
		f.t.Fatalf("Scheduled: %v", err)
	}
	return e, wrote
}

func (f *fixture) take(hid uuid.UUID) (Entry, bool) {
	f.t.Helper()
	e, created, err := f.manualStep(context.Background(), hid)
	if err != nil {
		f.t.Fatalf("Take: %v", err)
	}
	return e, created
}

func kinds(entries []Entry) []Kind {
	var out []Kind
	for _, e := range entries {
		out = append(out, e.Name.Kind)
	}
	return out
}

func TestAPassWritesTheFirstScheduledBackup(t *testing.T) {
	f := newFixture(t)
	NewScheduler(f.svc, nil).pass(context.Background())

	entries := f.backups(f.hid)
	if len(entries) != 1 || entries[0].Name.Kind != KindScheduled {
		t.Fatalf("after a pass the Household holds %v, want one scheduled Backup", kinds(entries))
	}
	// Its name is the injected clock's, to the second, in UTC.
	if want := testNow.Truncate(time.Second); !entries[0].Name.TakenAt.Equal(want) {
		t.Errorf("taken_at in the name = %s, want %s", entries[0].Name.TakenAt, want)
	}
}

// The file a Backup is: it decodes, proves itself, carries the clock's
// millisecond, and the hash in its name is the hash of its rows.
func TestAWrittenBackupDecodesAndItsNameCarriesItsHash(t *testing.T) {
	f := newFixture(t)
	f.change(f.hid)
	entry, created := f.take(f.hid)
	if !created {
		t.Fatal("Take on a Household with no Backup wrote nothing")
	}

	raw, err := os.ReadFile(filepath.Join(f.dir, entry.FileName()))
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(raw)) != entry.Size {
		t.Errorf("size = %d, the file holds %d", entry.Size, len(raw))
	}
	file, err := Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the Backup does not decode: %v", err)
	}
	if err := file.Verify(f.hid.String()); err != nil {
		t.Fatalf("the Backup does not prove itself: %v", err)
	}
	if file.TakenAt != "2026-12-19T03:00:00.123Z" || file.AppVersion != "test-version" || file.FormatVersion != 1 {
		t.Errorf("envelope = %s, %s, %d", file.TakenAt, file.AppVersion, file.FormatVersion)
	}
	hash, err := file.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	if hash[:12] != entry.Name.Hash12 {
		t.Errorf("hash12 in the name = %s, the rows hash to %s", entry.Name.Hash12, hash[:12])
	}
	if info, _ := os.Stat(filepath.Join(f.dir, entry.FileName())); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600: a Backup holds every Expense and every Member's email", info.Mode().Perm())
	}
	for _, name := range f.files() {
		if strings.HasPrefix(name, TempPrefix) {
			t.Errorf("a temporary file %s is left behind", name)
		}
	}
}

// The 24 h window less its tolerance, at its edge, on the injected clock: a
// nanosecond short of 23h55m writes nothing, 23h55m writes.
func TestTheScheduledWindowIsTwentyFourHoursLessTheToleranceAtItsEdge(t *testing.T) {
	f := newFixture(t)
	start := time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)
	f.clock.Set(start)
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("the first scheduled Backup was not written")
	}

	f.change(f.hid)
	edge := ScheduledWindow - WindowTolerance
	f.clock.Set(start.Add(edge - time.Nanosecond))
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Fatal("a scheduled Backup was written a nanosecond short of the window less its tolerance")
	}
	f.clock.Set(start.Add(edge))
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("no scheduled Backup was written at the window less its tolerance, with the Household changed")
	}
	if n := len(f.backups(f.hid)); n != 2 {
		t.Errorf("%d Backups, want 2", n)
	}
}

// A scheduled Backup dated after now was stamped by a clock that ran ahead: it
// cannot have been taken in the window, so it holds nothing, and one behind it
// that was taken in the window still does (#396).
func TestAScheduledBackupDatedInTheFutureDoesNotHoldTheWindow(t *testing.T) {
	f := newFixture(t)
	start := time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)
	f.clock.Set(start.AddDate(0, 1, 0))
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("the scheduled Backup of the clock that ran ahead was not written")
	}

	f.clock.Set(start)
	f.change(f.hid)
	e, wrote := f.scheduled(f.hid)
	if !wrote || !e.Name.TakenAt.Equal(start) {
		t.Fatalf("wrote = %v, taken at %s; want a scheduled Backup at the corrected clock", wrote, e.Name.TakenAt)
	}

	f.change(f.hid)
	f.clock.Advance(time.Hour)
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Fatal("a second scheduled Backup was written inside the window of the first")
	}
	f.clock.Set(start.Add(24 * time.Hour))
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Error("no scheduled Backup was written a day on")
	}
}

// Unchanged writes nothing, however old the newest is; and an upgrade alone (a
// different app version, a later clock) is not a change.
func TestAnUnchangedHouseholdWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.scheduled(f.hid)

	f.clock.Advance(72 * time.Hour)
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Fatal("a scheduled Backup of an unchanged Household was written")
	}
	// A new binary, as after an upgrade: its version is in no hash.
	f.svc = f.service("a-newer-version")
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Fatal("an upgrade alone wrote a Backup")
	}
	if n := len(f.backups(f.hid)); n != 1 {
		t.Errorf("%d Backups, want 1", n)
	}

	f.change(f.hid)
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("a changed Household, a day and more on, was not backed up")
	}
}

// A manual Backup does not reset the window (the seven scheduled ones keep
// standing for seven days), but it counts for "changed": an unchanged Household
// is never backed up twice.
func TestAManualBackupDoesNotResetTheWindowButCountsAsChanged(t *testing.T) {
	f := newFixture(t)
	start := time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)
	f.clock.Set(start)
	f.scheduled(f.hid)

	f.change(f.hid)
	f.clock.Set(start.Add(time.Hour))
	if _, created := f.take(f.hid); !created {
		t.Fatal("Take now on a changed Household wrote nothing")
	}

	// The Household is unchanged since the manual Backup: a day on, nothing.
	f.clock.Set(start.Add(25 * time.Hour))
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Fatal("a scheduled Backup was written for a Household the manual Backup already holds")
	}

	// Changed again: the newest scheduled one is 25 h old, and the newer manual
	// one does not make it younger.
	f.change(f.hid)
	f.clock.Set(start.Add(24 * time.Hour))
	f.clock.Advance(time.Hour)
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("the manual Backup reset the 24 h window")
	}
	got := kinds(f.backups(f.hid))
	if !slices.Equal(got, []Kind{KindScheduled, KindManual, KindScheduled}) {
		t.Errorf("Backups newest first = %v, want scheduled, manual, scheduled", got)
	}
}

// N1: "changed", Take now's "nothing is new" and the status line compare with the
// newest Backup that is not pre-restore. A pre-restore file never leaves the
// server, so it must not stand in for the Household's current state.
func TestAPreRestoreBackupDoesNotStandForTheCurrentState(t *testing.T) {
	f := newFixture(t)
	f.change(f.hid)
	// What a Restore would leave: a pre-restore Backup of exactly the current
	// rows, and no other.
	rows, err := ReadRows(context.Background(), f.tdb.Pool, f.hid)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := rows.Sections()
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := sections.ChangeHash()
	pre := Name{HouseholdID: f.hid, TakenAt: testNow.Truncate(time.Second), Kind: KindPreRestore, FormatVersion: 1, Hash12: hash[:12]}
	if err := os.WriteFile(filepath.Join(f.dir, pre.String()), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	entries := f.backups(f.hid)
	if _, ok := Status(entries, f.clock.Now()); ok {
		t.Error("the status line counts a pre-restore Backup")
	}
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("a pre-restore Backup of the current rows stopped the scheduled Backup")
	}
	if got := kinds(f.backups(f.hid)); !slices.Equal(got, []Kind{KindPreRestore, KindScheduled}) && !slices.Equal(got, []Kind{KindScheduled, KindPreRestore}) {
		t.Errorf("Backups = %v", got)
	}

	// Take now, with only a pre-restore Backup of the current rows, writes.
	g := newFixture(t)
	g.change(g.hid)
	preG := Name{HouseholdID: g.hid, TakenAt: testNow.Truncate(time.Second), Kind: KindPreRestore, FormatVersion: 1, Hash12: strings.Repeat("0", 12)}
	rowsG, _ := ReadRows(context.Background(), g.tdb.Pool, g.hid)
	sectionsG, _ := rowsG.Sections()
	hashG, _ := sectionsG.ChangeHash()
	preG.Hash12 = hashG[:12]
	if err := os.WriteFile(filepath.Join(g.dir, preG.String()), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, created := g.take(g.hid); !created {
		t.Fatal("Take now answered 'nothing is new' on the strength of a pre-restore Backup")
	}
}

// O6: Take now on an unchanged Household writes no file and answers the newest
// Backup, scheduled or manual.
func TestTakeNowOnAnUnchangedHouseholdWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.scheduled(f.hid)
	before := f.files()

	f.clock.Advance(5 * time.Minute)
	entry, created := f.take(f.hid)
	if created {
		t.Fatal("Take now on an unchanged Household reported a new Backup")
	}
	if entry.Name.Kind != KindScheduled {
		t.Errorf("the answer is a %s Backup, want the newest, the scheduled one", entry.Name.Kind)
	}
	if after := f.files(); !slices.Equal(before, after) {
		t.Errorf("the directory changed: %v then %v", before, after)
	}

	f.change(f.hid)
	if e, created := f.take(f.hid); !created || e.Name.Kind != KindManual {
		t.Fatalf("Take now on a changed Household = %v, %v", e.Name.Kind, created)
	}
	if _, created := f.take(f.hid); created {
		t.Fatal("a second Take now with nothing new wrote a file")
	}
}

// Retention keeps the newest 7 scheduled, 3 manual and 3 pre-restore per
// Household, and touches nothing else in the directory.
func TestRetentionTouchesOnlyTheAppsOwnNames(t *testing.T) {
	f := newFixture(t)
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreatePocket(t, other, "Cash")
	f.scheduled(other)
	otherBackups := f.backups(other)

	// Things that are not this Household's Backups, and that retention must leave.
	foreign := []string{
		"notes.txt",
		"afloat-boot-version",
		"afloat-pre-upgrade-20261201-000000_from-1_to-2.sqlite",
		f.nameFor(KindScheduled, 0, "aaaaaaaaaaaa") + ".bak",
		strings.ToUpper(f.nameFor(KindScheduled, 0, "bbbbbbbbbbbb")),
		strings.Replace(f.nameFor(KindScheduled, 0, "cccccccccccc"), "-fv1-", "-fv-", 1),
		strings.Replace(f.nameFor(KindScheduled, 0, "abababababab"), "-fv1-", "-fv01-", 1),
		strings.Replace(f.nameFor(KindScheduled, 0, "dddddddddddd"), "-scheduled-", "-nightly-", 1),
		"afloat-" + f.hid.String() + "-20261301-000000-scheduled-fv1-eeeeeeeeeeee.json.gz",
		TempPrefix + "12345",
		".afloat-write-check-1",
	}
	for _, name := range foreign {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A directory under a Backup's own name.
	dirName := f.nameFor(KindScheduled, -1, "ffffffffffff")
	if err := os.Mkdir(filepath.Join(f.dir, dirName), 0o700); err != nil {
		t.Fatal(err)
	}
	foreign = append(foreign, dirName)

	// Ten days of changes, a scheduled Backup a day: only the newest 7 stay.
	for range 10 {
		f.change(f.hid)
		f.scheduled(f.hid)
		f.clock.Advance(24 * time.Hour)
	}
	// Five manual Backups, five changes: 3 stay.
	for range 5 {
		f.change(f.hid)
		f.take(f.hid)
		f.clock.Advance(time.Minute)
	}
	// Five pre-restore Backups (the Restore slice's writer does not exist yet).
	for i := range 5 {
		name := Name{HouseholdID: f.hid, TakenAt: f.clock.Now().Add(time.Duration(i) * time.Second).Truncate(time.Second), Kind: KindPreRestore, FormatVersion: 1, Hash12: fmt.Sprintf("%012d", i)}
		if err := WriteFileAtomic(f.dir, name.String(), func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.svc.Store().Retain(f.hid, "", f.clock.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}

	count := map[Kind]int{}
	for _, e := range f.backups(f.hid) {
		count[e.Name.Kind]++
	}
	if count[KindScheduled] != 7 || count[KindManual] != 3 || count[KindPreRestore] != 3 {
		t.Fatalf("kept %v, want 7 scheduled, 3 manual and 3 pre-restore", count)
	}
	// The newest are the ones kept: no scheduled Backup is older than another
	// that was removed.
	entries := f.backups(f.hid)
	var oldestScheduled time.Time
	for _, e := range entries {
		if e.Name.Kind == KindScheduled {
			oldestScheduled = e.Name.TakenAt
		}
	}
	if want := testNow.Truncate(time.Second).Add(3 * 24 * time.Hour); !oldestScheduled.Equal(want) {
		t.Errorf("the oldest scheduled Backup kept is %s, want the 7th newest, %s", oldestScheduled, want)
	}

	for _, name := range foreign {
		if _, err := os.Lstat(filepath.Join(f.dir, name)); err != nil {
			t.Errorf("retention removed %s, which the app did not write: %v", name, err)
		}
	}
	if got := f.backups(other); !slices.Equal(got, otherBackups) {
		t.Errorf("another Household's Backups changed: %v then %v", otherBackups, got)
	}
	// And a garbage name never made the Household look backed up.
	for _, e := range entries {
		if !strings.HasPrefix(e.FileName(), "afloat-"+f.hid.String()) {
			t.Errorf("listed %s", e.FileName())
		}
	}
}

// nameFor is a well-formed name of this Household, days after testNow.
func (f *fixture) nameFor(kind Kind, days int, hash12 string) string {
	return Name{
		HouseholdID: f.hid, TakenAt: testNow.Truncate(time.Second).AddDate(0, 0, days), Kind: kind,
		FormatVersion: 1, Hash12: hash12,
	}.String()
}

// A garbage or foreign file is ignored: it is not listed, does not stop a Backup
// being written, and does not count as one.
func TestAGarbageOrForeignFileIsIgnored(t *testing.T) {
	f := newFixture(t)
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreatePocket(t, other, "Cash")
	f.scheduled(other)

	for _, name := range []string{"README", "x.json.gz", "afloat-.json.gz", ".DS_Store"} {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte("junk"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.backups(f.hid); len(got) != 0 {
		t.Fatalf("listed %d Backups of a Household with none: %v", len(got), got)
	}
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("another Household's Backup, or junk, stopped this Household's")
	}
	if got := f.backups(f.hid); len(got) != 1 {
		t.Fatalf("%d Backups, want 1", len(got))
	}
}

// A request's name only selects among the Household's own listed Backups: another
// Household's, an unknown one and a traversal are one answer.
func TestAnotherHouseholdsNameAnUnknownNameAndATraversalAreOneAnswer(t *testing.T) {
	f := newFixture(t)
	f.scheduled(f.hid)
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreatePocket(t, other, "Cash")
	otherEntry, _ := f.scheduled(other)
	mine := f.backups(f.hid)[0]

	// Something a join of "../" and a name would reach.
	secret := filepath.Join(filepath.Dir(f.dir), "secret.json.gz")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, requested := range map[string]string{
		"another Household's":  otherEntry.FileName(),
		"unknown, well-formed": strings.Replace(mine.FileName(), mine.Name.Hash12, "000000000000", 1),
		"traversal":            "../secret.json.gz",
		"traversal in a name":  "../" + filepath.Base(f.dir) + "/" + mine.FileName(),
		"absolute":             filepath.Join(f.dir, mine.FileName()),
		"with a suffix":        mine.FileName() + "/",
		"upper case":           strings.ToUpper(mine.FileName()),
		"empty":                "",
		"a NUL":                mine.FileName() + "\x00",
	} {
		t.Run(name, func(t *testing.T) {
			file, _, err := f.svc.Open(f.hid, requested)
			if file != nil {
				_ = file.Close()
			}
			if err != ErrNotFound { //nolint:errorlint // the sentinel itself: one answer
				t.Fatalf("Open(%q) = %v, want ErrNotFound", requested, err)
			}
		})
	}
	file, entry, err := f.svc.Open(f.hid, mine.FileName())
	if err != nil {
		t.Fatalf("Open of the Household's own Backup = %v", err)
	}
	defer func() { _ = file.Close() }()
	if entry.FileName() != mine.FileName() {
		t.Errorf("opened %s, want %s", entry.FileName(), mine.FileName())
	}
}

// The scheduler is the injected clock and a tick: one pass per tick, none
// before the first, and Run returns once the context is done, with no pass left
// running.
func TestTheSchedulerRunsOnePassPerTickAndIsJoined(t *testing.T) {
	f := newFixture(t)
	f.change(f.hid)
	tick := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-NewScheduler(f.svc, tick).Start(ctx, ctx.Done())
	}()

	// An unbuffered send is received only once the pass for the last tick is over.
	f.clock.Advance(time.Hour)
	tick <- f.clock.Now()
	tick <- f.clock.Now()
	if n := len(f.backups(f.hid)); n != 1 {
		t.Fatalf("%d Backups after the first tick, want 1", n)
	}

	f.change(f.hid)
	f.clock.Advance(24 * time.Hour)
	tick <- f.clock.Now()
	tick <- f.clock.Now()
	if n := len(f.backups(f.hid)); n != 2 {
		t.Fatalf("%d Backups after a tick a day on, want 2", n)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the scheduler did not stop when its context was done")
	}
}

// A Household in the Recycle Bin is not visited, and every Household is: the one
// query without a household_id returns ids and nothing else.
func TestThePassVisitsEveryLiveHousehold(t *testing.T) {
	f := newFixture(t)
	b := f.tdb.CreateHousehold(t, "B")
	f.tdb.CreatePocket(t, b, "Cash")
	gone := f.tdb.CreateHousehold(t, "Gone")
	f.tdb.CreatePocket(t, gone, "Cash")
	if _, err := f.tdb.Pool.Exec(context.Background(), `UPDATE households SET deleted_at = ?2 WHERE id = ?1`, gone, testutil.Stamp); err != nil {
		t.Fatal(err)
	}

	NewScheduler(f.svc, nil).pass(context.Background())

	for _, hid := range []uuid.UUID{f.hid, b} {
		if n := len(f.backups(hid)); n != 1 {
			t.Errorf("Household %s has %d Backups after a pass, want 1", hid, n)
		}
	}
	if n := len(f.backups(gone)); n != 0 {
		t.Errorf("a soft-deleted Household was backed up on a schedule")
	}
	// A Backup holds its own Household's rows and no other's.
	for _, hid := range []uuid.UUID{f.hid, b} {
		e := f.backups(hid)[0]
		raw, _ := os.ReadFile(filepath.Join(f.dir, e.FileName()))
		file, err := Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if file.HouseholdID != hid.String() {
			t.Errorf("a Backup named for %s is the file of %s", hid, file.HouseholdID)
		}
		for _, p := range file.Pockets {
			if strings.HasPrefix(p.PocketDisplayName, "Pocket ") {
				t.Errorf("another Household's Pocket %q is in this Backup", p.PocketDisplayName)
			}
		}
	}
}

// failingFor is a Beginner whose read of one Household's row fails, as that
// Household's data being unreadable would.
type failingFor struct {
	Beginner
	hid uuid.UUID
}

func (b failingFor) BeginRead(ctx context.Context) (txguard.Tx, error) {
	tx, err := b.Beginner.BeginRead(ctx)
	if err != nil {
		return nil, err
	}
	return failTx{Tx: tx, hid: b.hid}, nil
}

type failTx struct {
	txguard.Tx
	hid uuid.UUID
}

func (t failTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, testutil.Marker("BackupHousehold")) && len(args) > 0 && args[0] == any(t.hid) {
		dead, cancel := context.WithCancelCause(context.Background())
		cancel(testutil.ErrOutage)
		return t.Tx.QueryRowContext(dead, query, args...)
	}
	return t.Tx.QueryRowContext(ctx, query, args...)
}

// One Household that fails does not stop the others, and a cancelled context
// stops the pass between Households.
func TestAFailingHouseholdDoesNotStopThePass(t *testing.T) {
	f := newFixture(t)
	b := f.tdb.CreateHousehold(t, "B")
	f.tdb.CreatePocket(t, b, "Cash")
	// Households are visited in id order, so make the failing one first: ids are
	// UUIDv7, in the order they were made, and f.hid was made before b.
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: failingFor{Beginner: f.tdb.Pool, hid: f.hid},
		Dir: f.dir, Now: f.clock.Now, AppVersion: "v",
	})

	NewScheduler(f.svc, nil).pass(context.Background())

	if n := len(f.backups(b)); n != 1 {
		t.Fatalf("the other Household has %d Backups, want 1: one failing Household stopped the pass", n)
	}
	if n := len(f.backups(f.hid)); n != 0 {
		t.Errorf("the failing Household has %d Backups", n)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	g := newFixture(t)
	NewScheduler(g.svc, nil).pass(ctx)
	if n := len(g.backups(g.hid)); n != 0 {
		t.Errorf("a pass on a cancelled context wrote %d Backups", n)
	}
}
