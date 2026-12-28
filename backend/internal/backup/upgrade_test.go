package backup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/testutil"
)

// upgradeFixture is a migrated database on disk, a backup directory of its own
// and a stepped clock: a boot of `serve` as far as the copy, run as often as a
// test says.
type upgradeFixture struct {
	t     *testing.T
	tdb   *testutil.TestDB
	dir   string
	clock *clock
}

func newUpgradeFixture(t *testing.T) *upgradeFixture {
	t.Helper()
	return &upgradeFixture{t: t, tdb: testutil.NewTestDB(t), dir: t.TempDir(), clock: &clock{t: testNow}}
}

// boot is one `serve` boot of version up to the migration: the copy step, and
// a second of the clock after it so two boots never share a name.
func (f *upgradeFixture) boot(version string) error {
	f.t.Helper()
	err := f.pre(version).Run(context.Background())
	f.clock.Advance(time.Second)
	return err
}

func (f *upgradeFixture) pre(version string) PreUpgrade {
	return PreUpgrade{DB: f.tdb.DB, Path: f.tdb.Path, Dir: f.dir, Version: version, Now: f.clock.Now}
}

// succeed is the end of a boot that got all the way through.
func (f *upgradeFixture) succeed(version string) { MarkBooted(f.dir, version) }

func (f *upgradeFixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.tdb.DB.ExecContext(context.Background(), query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

// makePending makes a migration pending the way a real one is: goose's ledger
// does not list the baseline, so Migrate would run it (and fail on the tables
// that exist, which is a crash loop's failing migration, rolled back).
func (f *upgradeFixture) makePending() {
	f.t.Helper()
	f.exec(`DELETE FROM goose_db_version WHERE version_id > 0`)
	f.checkpoint()
}

// checkpoint puts everything committed in the main file, as a clean shutdown
// leaves it, so a test reads the file's bytes as the database.
func (f *upgradeFixture) checkpoint() {
	f.t.Helper()
	f.exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
}

func (f *upgradeFixture) copies() []string {
	f.t.Helper()
	var out []string
	des, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, de := range des {
		if _, ok := ParseCopyName(de.Name()); ok {
			out = append(out, de.Name())
		}
	}
	slices.Sort(out)
	return out
}

func (f *upgradeFixture) marker() Marker {
	f.t.Helper()
	m, ok, err := ReadMarker(f.dir)
	if err != nil || !ok {
		f.t.Fatalf("ReadMarker = %+v, %v, %v; want a marker", m, ok, err)
	}
	return m
}

func (f *upgradeFixture) dirEntries() []string {
	f.t.Helper()
	des, err := os.ReadDir(f.dir)
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		out = append(out, de.Name())
	}
	return out
}

func (f *upgradeFixture) households() int {
	f.t.Helper()
	var n int
	if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM households`).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

// householdsIn counts the Households in a copy, opened read-only on its own, and
// returns what PRAGMA integrity_check said of it.
func householdsIn(t *testing.T, path string) (n int, integrity string) {
	t.Helper()
	c, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity_check on %s: %v", path, err)
	}
	if err := c.QueryRow(`SELECT count(*) FROM households`).Scan(&n); err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return n, integrity
}

// A first boot of a version that follows another makes exactly one copy; it
// opens, passes integrity_check, holds what the database held, is named for the
// versions and the injected clock, and is for the owner alone (0600).
func TestAVersionChangeMakesOneCopyThatOpensAndPassesIntegrityCheck(t *testing.T) {
	f := newUpgradeFixture(t)
	f.tdb.CreateHousehold(t, "The Ones")
	f.tdb.CreateHousehold(t, "The Twos")
	f.succeed("v0.1.0")
	if err := f.boot("v0.2.0"); err != nil {
		t.Fatal(err)
	}

	want := "afloat-pre-upgrade-20261219-030000_from-v0.1.0_to-v0.2.0.sqlite"
	if got := f.copies(); !slices.Equal(got, []string{want}) {
		t.Fatalf("copies = %v, want [%s]", got, want)
	}
	path := filepath.Join(f.dir, want)
	n, integrity := householdsIn(t, path)
	if integrity != "ok" || n != 2 {
		t.Errorf("the copy: integrity_check %q, %d Households; want ok, 2", integrity, n)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the copy's mode = %v, %v; want 0600", info, err)
	}
	for _, name := range f.dirEntries() {
		if strings.HasPrefix(name, TempPrefix) {
			t.Errorf("a temporary file is left behind: %s", name)
		}
	}
	// The marker follows the copy: snapshotted is the new version, booted still
	// the one the database was last booted by.
	if m := f.marker(); m.Booted != "v0.1.0" || m.Snapshotted != "v0.2.0" || m.Checksum != "" {
		t.Errorf("marker = %+v, want booted v0.1.0, snapshotted v0.2.0, no checksum (nothing was pending, so nothing was hashed)", m)
	}
}

// A retried boot of one version writes nothing: the loop of a version that
// crashes after its copy is one copy in all.
func TestACrashLoopOfOneVersionWritesOneCopy(t *testing.T) {
	f := newUpgradeFixture(t)
	f.succeed("v0.1.0")
	for i := 0; i < 6; i++ {
		if err := f.boot("v0.2.0"); err != nil {
			t.Fatalf("boot %d: %v", i+1, err)
		}
		// The failed boot did not get all the way through: no MarkBooted.
		// What it half-did to the database is what the copy is for.
		f.tdb.CreateHousehold(t, "written by a boot that then died")
	}
	if got := f.copies(); len(got) != 1 {
		t.Fatalf("a crash loop wrote %d copies %v, want 1", len(got), got)
	}
	// And the one copy is the clean one, from before the loop's first boot.
	if n, _ := householdsIn(t, filepath.Join(f.dir, f.copies()[0])); n != 0 {
		t.Errorf("the surviving copy holds %d Households, want 0 (the clean file)", n)
	}
	if m := f.marker(); m.Booted != "v0.1.0" {
		t.Errorf("booted = %q after a loop that never got through, want v0.1.0", m.Booted)
	}
}

// The red proof of the marker: the same loop with the marker taken away before
// every boot rotates the clean copy out, which is what the marker is for.
func TestWithoutTheMarkerACrashLoopRotatesTheCleanCopyOut(t *testing.T) {
	f := newUpgradeFixture(t)
	for i := 0; i < 5; i++ {
		if err := os.Remove(filepath.Join(f.dir, MarkerName)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := f.boot("v0.2.0"); err != nil {
			t.Fatalf("boot %d: %v", i+1, err)
		}
		f.tdb.CreateHousehold(t, "written by a boot that then died")
	}
	got := f.copies()
	if len(got) != CopyQuota {
		t.Fatalf("copies = %v, want %d (the quota)", got, CopyQuota)
	}
	for _, name := range got {
		if n, _ := householdsIn(t, filepath.Join(f.dir, name)); n == 0 {
			t.Errorf("%s is still the clean copy: the loop was meant to rotate it out", name)
		}
	}
}

// A crash loop with a migration pending is one copy in all, because a failed
// migration rolls back and leaves the file as it was, so the file still hashes to
// what the marker holds. O11b, amended: "copy whenever a migration is pending"
// would copy every time.
func TestACrashLoopWithAMigrationPendingWritesOneCopy(t *testing.T) {
	f := newUpgradeFixture(t)
	f.succeed("v0.1.0")
	f.makePending()
	for i := 0; i < 6; i++ {
		if err := f.boot("v0.2.0"); err != nil {
			t.Fatalf("boot %d: %v", i+1, err)
		}
	}
	if got := f.copies(); len(got) != 1 {
		t.Fatalf("a crash loop with a migration pending wrote %d copies %v, want 1", len(got), got)
	}
	if m := f.marker(); len(m.Checksum) != 64 {
		t.Errorf("marker checksum = %q, want the file's SHA-256", m.Checksum)
	}
}

// Red proof of the amendment: copying whenever a migration is pending, whatever
// the marker says (the first reading of O11b), rotates the clean copy out. The
// loop here makes that reading by clearing the checksum before each boot, and
// the clean copy is gone after the quota.
func TestCopyingWheneverAMigrationIsPendingWouldRotateTheCleanCopyOut(t *testing.T) {
	f := newUpgradeFixture(t)
	f.succeed("v0.1.0")
	f.makePending()
	for i := 0; i < 5; i++ {
		if err := f.boot("v0.2.0"); err != nil {
			t.Fatal(err)
		}
		m := f.marker()
		m.Checksum = ""
		if err := writeMarker(f.dir, m); err != nil {
			t.Fatal(err)
		}
		// The file changes under the loop, as a crashed upgrade may leave it, and
		// a migration is pending still.
		f.tdb.CreateHousehold(t, "what the upgrade did before it died")
		f.checkpoint()
	}
	if got := f.copies(); len(got) != CopyQuota {
		t.Fatalf("copies = %v, want %d (the quota)", got, CopyQuota)
	}
	for _, name := range f.copies() {
		if n, _ := householdsIn(t, filepath.Join(f.dir, name)); n == 0 {
			t.Errorf("%s is the clean copy, still here: the proof proves nothing", name)
		}
	}
}

// A file put back from an older copy under the marker's own version, with a
// migration pending, is copied once before it is migrated; the same file again
// is not copied twice.
func TestAPutBackFileUnderTheMarkersOwnVersionIsCopiedOnce(t *testing.T) {
	f := newUpgradeFixture(t)
	f.succeed("v1.0.0")
	if err := f.boot("v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if got := f.copies(); len(got) != 0 {
		t.Fatalf("a restart of the version that booted wrote %v, want none", got)
	}

	// The operator puts an older file back: it has a migration pending and is
	// not the file the marker last saw (the marker holds no checksum yet).
	f.makePending()
	if err := f.boot("v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if got := f.copies(); len(got) != 1 || !strings.Contains(got[0], "_from-v1.0.0_to-v1.0.0.sqlite") {
		t.Fatalf("a put-back file with a migration pending: copies = %v, want one, from v1.0.0 to v1.0.0", got)
	}
	// It fails to migrate and is retried: one copy in all.
	if err := f.boot("v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if got := f.copies(); len(got) != 1 {
		t.Fatalf("a retry copied again: %v", got)
	}

	// Put back a different file, the same version and a migration still pending:
	// a second copy, and the first one is still there.
	f.tdb.CreateHousehold(t, "another file, put back by hand")
	f.checkpoint()
	if err := f.boot("v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if got := f.copies(); len(got) != 2 {
		t.Fatalf("a different file put back: copies = %v, want 2", got)
	}
}

// The hash is taken only on a boot with a migration pending: with nothing
// pending the database file is not even opened.
func TestNothingIsHashedWithoutAMigrationPending(t *testing.T) {
	f := newUpgradeFixture(t)
	f.succeed("v1.0.0")
	pre := f.pre("v1.0.0")
	pre.Path = filepath.Join(f.dir, "there-is-no-such-database-file")
	if err := pre.Run(context.Background()); err != nil {
		t.Fatalf("a boot with nothing pending and the version already booted read the file: %v", err)
	}
	if got := f.copies(); len(got) != 0 {
		t.Errorf("copies = %v, want none", got)
	}

	// And when the version changes with nothing pending, the copy is taken and the
	// file is still not hashed.
	pre = f.pre("v1.1.0")
	pre.Path = filepath.Join(f.dir, "there-is-no-such-database-file")
	if err := pre.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if m := f.marker(); m.Checksum != "" {
		t.Errorf("checksum = %q, want none: nothing was pending", m.Checksum)
	}
}

// A first run: the database file has no schema, there is nothing to lose, and
// nothing is written, not even the marker (MarkBooted writes it once the boot
// has got through).
func TestAFirstRunOnAnEmptyDatabaseWritesNoCopy(t *testing.T) {
	d := testutil.NewEmptyDB(t)
	dir := t.TempDir()
	pre := PreUpgrade{DB: d.DB, Path: d.Path, Dir: dir, Version: "v0.1.0", Now: (&clock{t: testNow}).Now}
	if err := pre.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	des, err := os.ReadDir(dir)
	if err != nil || len(des) != 0 {
		t.Errorf("the backup directory holds %v (%v), want nothing", des, err)
	}
	MarkBooted(dir, "v0.1.0")
	m, ok, err := ReadMarker(dir)
	if err != nil || !ok || m.Booted != "v0.1.0" || m.Snapshotted != "v0.1.0" {
		t.Errorf("after the boot got through, marker = %+v, %v, %v; want booted and snapshotted v0.1.0", m, ok, err)
	}
	// The next boot of the same version finds a schema and the marker: no copy.
	if err := pre.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A database with a schema and no marker is copied from "unknown", and so is one
// whose marker is not one this app wrote.
func TestASchemaAndNoMarkerCopiesFromUnknown(t *testing.T) {
	for name, marker := range map[string]string{
		"no marker":       "",
		"garbage":         "v0.1.0",
		"a short marker":  "booted=v0.1.0\nsnapshotted=v0.2.0\n",
		"a bad checksum":  "booted=v0.1.0\nsnapshotted=v0.2.0\nchecksum=zz\n",
		"an extra line":   "booted=v0.1.0\nsnapshotted=v0.2.0\nchecksum=\nmore=1\n",
		"unsanitised":     "booted=v0.1/x\nsnapshotted=v0.2.0\nchecksum=\n",
		"swapped fields":  "snapshotted=v0.2.0\nbooted=v0.1.0\nchecksum=\n",
		"an empty marker": "\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpgradeFixture(t)
			if marker != "" {
				if err := os.WriteFile(filepath.Join(f.dir, MarkerName), []byte(marker), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.boot("v0.2.0"); err != nil {
				t.Fatal(err)
			}
			want := "afloat-pre-upgrade-20261219-030000_from-unknown_to-v0.2.0.sqlite"
			if got := f.copies(); !slices.Equal(got, []string{want}) {
				t.Fatalf("copies = %v, want [%s]", got, want)
			}
		})
	}
}

// An unwritable directory refuses: the error names the directory and says what
// failed, wraps ErrNoCopy, and the database file is byte for byte as it was.
func TestACopyThatCannotBeWrittenRefusesAndLeavesTheFileUntouched(t *testing.T) {
	for name, setup := range map[string]func(t *testing.T, dir string) string{
		"a directory that is gone": func(_ *testing.T, dir string) string {
			return filepath.Join(dir, "gone")
		},
		"a directory that is a file": func(t *testing.T, dir string) string {
			p := filepath.Join(dir, "file")
			if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			return p
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newUpgradeFixture(t)
			f.tdb.CreateHousehold(t, "kept")
			f.makePending()
			before, err := os.ReadFile(f.tdb.Path)
			if err != nil {
				t.Fatal(err)
			}
			bad := setup(t, f.dir)
			pre := f.pre("v0.2.0")
			pre.Dir = bad
			err = pre.Run(context.Background())
			if !errors.Is(err, ErrNoCopy) {
				t.Fatalf("Run = %v, want ErrNoCopy", err)
			}
			if !strings.Contains(err.Error(), bad) || !strings.Contains(err.Error(), "refusing to migrate") {
				t.Errorf("the refusal %q does not name the directory %s and say it will not migrate", err, bad)
			}
			after, err := os.ReadFile(f.tdb.Path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Error("the database file changed")
			}
			if got := f.households(); got != 1 {
				t.Errorf("%d Households, want 1", got)
			}
		})
	}
}

// A marker that cannot be read (a directory is in its place) refuses too: with
// no way to know what was copied, the crash-loop guard could not hold.
func TestAMarkerThatCannotBeReadRefuses(t *testing.T) {
	f := newUpgradeFixture(t)
	if err := os.Mkdir(filepath.Join(f.dir, MarkerName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := f.boot("v0.2.0"); !errors.Is(err, ErrNoCopy) {
		t.Fatalf("Run = %v, want ErrNoCopy", err)
	}
	if got := f.copies(); len(got) != 0 {
		t.Errorf("copies = %v", got)
	}
}

func TestRunNeedsEverythingItReads(t *testing.T) {
	f := newUpgradeFixture(t)
	for name, mutate := range map[string]func(*PreUpgrade){
		"no directory": func(p *PreUpgrade) { p.Dir = "" },
		"no path":      func(p *PreUpgrade) { p.Path = "" },
		"no database":  func(p *PreUpgrade) { p.DB = nil },
		"no clock":     func(p *PreUpgrade) { p.Now = nil },
	} {
		p := f.pre("v0.2.0")
		mutate(&p)
		if err := p.Run(context.Background()); !errors.Is(err, ErrNoCopy) {
			t.Errorf("%s: Run = %v, want a refusal rather than a copy written somewhere unintended", name, err)
		}
	}
	if got := f.dirEntries(); len(got) != 0 {
		t.Errorf("directory holds %v", got)
	}
}

// The newest 3 are kept across versions, and only by the copy's own pattern.
func TestOnlyTheNewestThreeCopiesAreKept(t *testing.T) {
	f := newUpgradeFixture(t)
	versions := []string{"v1", "v2", "v3", "v4", "v5"}
	f.succeed(versions[0])
	for _, v := range versions[1:] {
		if err := f.boot(v); err != nil {
			t.Fatal(err)
		}
		f.succeed(v)
	}
	want := []string{
		"afloat-pre-upgrade-20261219-030001_from-v2_to-v3.sqlite",
		"afloat-pre-upgrade-20261219-030002_from-v3_to-v4.sqlite",
		"afloat-pre-upgrade-20261219-030003_from-v4_to-v5.sqlite",
	}
	if got := f.copies(); !slices.Equal(got, want) {
		t.Errorf("copies = %v, want %v", got, want)
	}
	if m := f.marker(); m.Booted != "v5" || m.Snapshotted != "v5" {
		t.Errorf("marker = %+v", m)
	}
}

func TestPruneCopiesNeverTouchesANameOutsideItsPattern(t *testing.T) {
	dir := t.TempDir()
	touch := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var copies []string
	for i, stamp := range []string{"20261201-010101", "20261202-010101", "20261203-010101", "20261204-010101", "20261205-010101"} {
		name := "afloat-pre-upgrade-" + stamp + "_from-v" + string(rune('1'+i)) + "_to-v9.sqlite"
		touch(name)
		copies = append(copies, name)
	}
	outside := []string{
		MarkerName,
		"afloat-" + aHousehold + "-20261201-010101-scheduled-fv1-3f2a9c01d4be.json.gz",
		TempPrefix + "pre-upgrade-123",
		"afloat-pre-upgrade-20261340-010101_from-v1_to-v2.sqlite",     // not a date
		"afloat-pre-upgrade-20261201-010101_from-v1_to-v2.sqlite.bak", // a suffix
		"afloat-pre-upgrade-20261201-010101_from-v 1_to-v2.sqlite",    // a character no version has
		"AFLOAT-PRE-UPGRADE-20261201-010101_from-v1_to-v2.sqlite",     // case
		"afloat-pre-upgrade-20261201-010101_from-_to-v2.sqlite",       // no version
		"notes.txt",
	}
	for _, name := range outside {
		touch(name)
	}
	// A directory under a copy's name is not a copy either.
	if err := os.Mkdir(filepath.Join(dir, "afloat-pre-upgrade-20261101-010101_from-d_to-d.sqlite"), 0o700); err != nil {
		t.Fatal(err)
	}
	outside = append(outside, "afloat-pre-upgrade-20261101-010101_from-d_to-d.sqlite")

	if err := PruneCopies(dir, copies[4], testNow); err != nil {
		t.Fatal(err)
	}
	for _, name := range outside {
		if _, err := os.Lstat(filepath.Join(dir, name)); err != nil {
			t.Errorf("PruneCopies removed %s, which is not a database copy: %v", name, err)
		}
	}
	for i, name := range copies {
		_, err := os.Lstat(filepath.Join(dir, name))
		if kept := i >= 2; kept != (err == nil) {
			t.Errorf("%s: kept = %v, want %v", name, err == nil, kept)
		}
	}
}

// A clock set back must not make the copy just written the oldest and rotate it
// out: it is the one the operator needs.
func TestTheCopyJustWrittenIsNeverPruned(t *testing.T) {
	f := newUpgradeFixture(t)
	for _, v := range []string{"v1", "v2", "v3"} {
		if err := f.boot(v); err != nil {
			t.Fatal(err)
		}
		f.succeed(v)
	}
	f.clock.Set(testNow.Add(-48 * time.Hour))
	if err := f.boot("v4"); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, name := range f.copies() {
		found = found || strings.HasSuffix(name, "_to-v4.sqlite")
	}
	if !found {
		t.Errorf("the copy for v4 was pruned by the clock: %v", f.copies())
	}
}

// What a clock that ran ahead left cannot push out a real copy: the previous
// upgrade's copy survives the next upgrade, whatever is dated after it (#413).
func TestFutureCopiesDoNotPushOutThePreviousRealOne(t *testing.T) {
	f := newUpgradeFixture(t)
	f.succeed("v1")
	upgrade := func(versions ...string) {
		t.Helper()
		for _, v := range versions {
			if err := f.boot(v); err != nil {
				t.Fatal(err)
			}
			f.succeed(v)
		}
	}
	// A year back, so every date here is long past by the machine's own clock: only
	// the injected one tells the two sides apart.
	now := testNow.AddDate(-1, 0, 0)
	f.clock.Set(now.AddDate(0, 1, 0))
	upgrade("v2", "v3", "v4")
	f.clock.Set(now)
	upgrade("v5", "v6")
	want := []string{
		"afloat-pre-upgrade-20251219-030000_from-v4_to-v5.sqlite",
		"afloat-pre-upgrade-20251219-030001_from-v5_to-v6.sqlite",
		"afloat-pre-upgrade-20260119-030000_from-v1_to-v2.sqlite",
		"afloat-pre-upgrade-20260119-030001_from-v2_to-v3.sqlite",
		"afloat-pre-upgrade-20260119-030002_from-v3_to-v4.sqlite",
	}
	if got := f.copies(); !slices.Equal(got, want) {
		t.Errorf("copies = %v\nwant %v", got, want)
	}
}

// Copies dated after now and those that are not have a quota each; one dated
// exactly now is not after it, and once their dates pass they are all counted
// together.
func TestFutureCopiesAndRealOnesHaveAQuotaEach(t *testing.T) {
	f := newUpgradeFixture(t)
	now := testNow.Truncate(time.Second) // a name holds whole seconds, so the newest real copy is dated exactly now
	plant := func(at time.Time) string {
		t.Helper()
		name := CopyName{At: at, From: "v1", To: "v2"}.String()
		if err := os.WriteFile(filepath.Join(f.dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return name
	}
	prune := func(keep string, now time.Time) {
		t.Helper()
		if err := PruneCopies(f.dir, keep, now); err != nil {
			t.Fatal(err)
		}
	}
	// Oldest first, one more than the quota on each side.
	var past, future []string
	for i := CopyQuota; i >= 0; i-- {
		past = append(past, plant(now.Add(-time.Duration(i)*time.Hour)))
		future = append(future, plant(now.AddDate(0, 1, 0).Add(-time.Duration(i)*time.Hour)))
	}

	prune("", now)
	if got, want := f.copies(), slices.Concat(past[1:], future[1:]); !slices.Equal(got, want) {
		t.Fatalf("kept %v\nwant the newest %d of each side: %v", got, CopyQuota, want)
	}
	// Time catches up. The copy just written is spared wherever it sorts.
	prune(past[1], now.AddDate(0, 2, 0))
	if got, want := f.copies(), slices.Concat(past[1:2], future[1:]); !slices.Equal(got, want) {
		t.Errorf("once their dates have passed, kept %v\nwant the newest %d and the one just written: %v", got, CopyQuota, want)
	}
	prune("", now.AddDate(0, 2, 0))
	if got := f.copies(); !slices.Equal(got, future[1:]) {
		t.Errorf("on the next prune, kept %v\nwant the newest %d: %v", got, CopyQuota, future[1:])
	}
}

// A Backup's listing and retention never see a copy, and a copy's retention
// never sees a Backup: two quotas, two patterns.
func TestBackupListingAndRetentionIgnoreCopies(t *testing.T) {
	f := newFixture(t)
	// Five manual Backups against a quota of 3: retention has work to do.
	for i := 0; i < 5; i++ {
		f.clock.Advance(time.Hour)
		f.change(f.hid)
		f.take(f.hid)
	}
	copyNames := []string{
		"afloat-pre-upgrade-20261201-010101_from-v1_to-v2.sqlite",
		"afloat-pre-upgrade-20261202-010101_from-v2_to-v3.sqlite",
		"afloat-pre-upgrade-20261203-010101_from-v3_to-v4.sqlite",
		"afloat-pre-upgrade-20261204-010101_from-v4_to-v5.sqlite",
		MarkerName,
	}
	for _, name := range copyNames {
		if err := os.WriteFile(filepath.Join(f.dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := f.svc.Store().List(f.hid)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, ok := ParseCopyName(e.FileName()); ok {
			t.Errorf("the Backup listing shows a database copy: %s", e.FileName())
		}
	}
	nBackups := len(entries)
	if nBackups != 3 {
		t.Fatalf("the fixture holds %d Backups, want 3", nBackups)
	}
	if err := f.svc.Store().Retain(f.hid, "", f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	for _, name := range copyNames {
		if _, err := os.Lstat(filepath.Join(f.dir, name)); err != nil {
			t.Errorf("Backup retention removed %s: %v", name, err)
		}
	}
	// And the copy's retention leaves every Backup.
	if err := PruneCopies(f.dir, "", f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	after, err := f.svc.Store().List(f.hid)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != nBackups {
		t.Errorf("Backups before and after the copy's retention: %d, %d", nBackups, len(after))
	}
}

func TestMarkBootedAdvancesBothVersionsAndKeepsTheChecksum(t *testing.T) {
	dir := t.TempDir()
	sum := strings.Repeat("ab", 32)
	if err := writeMarker(dir, Marker{Booted: "v1", Snapshotted: "v2", Checksum: sum}); err != nil {
		t.Fatal(err)
	}
	MarkBooted(dir, "v2")
	m, ok, err := ReadMarker(dir)
	if err != nil || !ok || m != (Marker{Booted: "v2", Snapshotted: "v2", Checksum: sum}) {
		t.Errorf("marker = %+v, %v, %v", m, ok, err)
	}
	if des, _ := os.ReadDir(dir); len(des) != 1 {
		t.Errorf("directory holds %d files, want only the marker", len(des))
	}
}

func TestSanitizeVersionAndTheCopyName(t *testing.T) {
	for in, want := range map[string]string{
		"v0.1.0-alpha.5+build.7": "v0.1.0-alpha.5+build.7",
		"dev":                    "dev",
		"":                       "unknown",
		"a b/c_d":                "a-b-c-d",
		"é":                      "-",
	} {
		if got := SanitizeVersion(in); got != want {
			t.Errorf("SanitizeVersion(%q) = %q, want %q", in, got, want)
		}
	}
	n := CopyName{At: time.Date(2026, 12, 19, 3, 4, 5, 0, time.FixedZone("x", 7*3600)), From: "a b", To: "v1"}
	if got, want := n.String(), "afloat-pre-upgrade-20261218-200405_from-a-b_to-v1.sqlite"; got != want {
		t.Errorf("String = %q, want %q (UTC)", got, want)
	}
	back, ok := ParseCopyName(n.String())
	if !ok || back.From != "a-b" || back.To != "v1" {
		t.Errorf("ParseCopyName = %+v, %v", back, ok)
	}
}
