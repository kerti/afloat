package app

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
)

var bootClock = time.Date(2026, 12, 19, 3, 0, 0, 0, time.UTC)

func copiesIn(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		if _, ok := backup.ParseCopyName(de.Name()); ok {
			out = append(out, de.Name())
		}
	}
	slices.Sort(out)
	return out
}

// A database that has a schema and goose's ledger emptied is what a migration
// pending looks like to the boot, and the baseline then fails on the tables that
// exist: a real failing migration, rolled back by goose, which is a crash loop
// as an operator meets it.
func pendingAndFailing(t *testing.T, d *testutil.TestDB) {
	t.Helper()
	for _, q := range []string{`DELETE FROM goose_db_version WHERE version_id > 0`, `PRAGMA wal_checkpoint(TRUNCATE)`} {
		if _, err := d.DB.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
}

// The boot as `serve` runs it: PrepareSchema on the injected clock, retried by a
// supervisor that restarts a process that exits.
func TestACrashLoopThroughPrepareSchemaWritesOneCopyAndNeverMigrates(t *testing.T) {
	d := testutil.NewTestDB(t)
	pendingAndFailing(t, d)
	cfg := bootConfig(t, d.Path)
	captureLog(t)

	for i := 0; i < 5; i++ {
		now := bootClock.Add(time.Duration(i) * time.Second)
		err := PrepareSchema(context.Background(), cfg, d.DB, func() time.Time { return now })
		if err == nil || errors.Is(err, backup.ErrNoCopy) || !strings.Contains(err.Error(), "migrate") {
			t.Fatalf("boot %d = %v, want the migration's own failure (the copy was made)", i+1, err)
		}
	}
	got := copiesIn(t, cfg.BackupDir)
	want := []string{"afloat-pre-upgrade-20261219-030000_from-unknown_to-v-test.sqlite"}
	if !slices.Equal(got, want) {
		t.Fatalf("copies after five failed boots = %v, want %v", got, want)
	}
}

// The refusal: the copy is due and cannot be written, so the migration does not
// run, the error names the directory, and the file is as it was.
func TestAnUnwritableCopyRefusesToMigrateAndLeavesTheFileUntouched(t *testing.T) {
	d := testutil.NewTestDB(t)
	pendingAndFailing(t, d)
	before, err := os.ReadFile(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := bootConfig(t, d.Path)
	cfg.BackupDir = filepath.Join(t.TempDir(), "no-such-directory")
	captureLog(t)

	err = PrepareSchema(context.Background(), cfg, d.DB, func() time.Time { return bootClock })
	if !errors.Is(err, backup.ErrNoCopy) {
		t.Fatalf("PrepareSchema = %v, want the refusal", err)
	}
	if !strings.Contains(err.Error(), cfg.BackupDir) {
		t.Errorf("the refusal %q does not name %s", err, cfg.BackupDir)
	}
	after, err := os.ReadFile(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the database file changed")
	}
}

// A first run migrates with no copy and no marker; the marker comes when the
// boot has got through.
func TestAFirstRunThroughPrepareSchemaWritesNoCopy(t *testing.T) {
	d := testutil.NewEmptyDB(t)
	cfg := bootConfig(t, d.Path)
	captureLog(t)
	if err := PrepareSchema(context.Background(), cfg, d.DB, func() time.Time { return bootClock }); err != nil {
		t.Fatal(err)
	}
	if des, _ := os.ReadDir(cfg.BackupDir); len(des) != 0 {
		t.Errorf("the backup directory holds %d files after a first run, want none", len(des))
	}
}

// AFLOAT_AUTO_MIGRATE off migrates nothing and so copies nothing.
func TestAutoMigrateOffWritesNoCopy(t *testing.T) {
	d := testutil.NewTestDB(t)
	cfg := bootConfig(t, d.Path)
	cfg.AutoMigrate = false
	captureLog(t)
	if err := PrepareSchema(context.Background(), cfg, d.DB, func() time.Time { return bootClock }); err != nil {
		t.Fatal(err)
	}
	if des, _ := os.ReadDir(cfg.BackupDir); len(des) != 0 {
		t.Errorf("the backup directory holds %d files, want none", len(des))
	}
}

// The crash loop as separate processes meet it: each boot opens the file, fails
// its migration and closes, and the first starts from an unclean stop, with
// committed pages still in the WAL. Closing checkpoints them into the main file,
// so without the checkpoint before the hash the second boot would see the file
// changed and copy again (#323 review).
func TestACrashLoopAcrossProcessesFromAnUncleanStopWritesOneCopy(t *testing.T) {
	d := testutil.NewTestDB(t)
	ctx := context.Background()
	// Pending, and left in the WAL: no checkpoint.
	if _, err := d.DB.ExecContext(ctx, `DELETE FROM goose_db_version WHERE version_id > 0`); err != nil {
		t.Fatal(err)
	}
	// The crash: the files as they are on disk while the process still runs.
	crashed := filepath.Join(t.TempDir(), "afloat.db")
	for _, suffix := range []string{"", "-wal"} {
		b, err := os.ReadFile(d.Path + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if suffix == "-wal" && len(b) == 0 {
			t.Fatal("the WAL is empty: the test needs committed pages left in it")
		}
		if err := os.WriteFile(crashed+suffix, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := bootConfig(t, crashed)
	captureLog(t)

	for i := 0; i < 3; i++ {
		db, err := sqlite.Open(ctx, crashed)
		if err != nil {
			t.Fatal(err)
		}
		now := bootClock.Add(time.Duration(i) * time.Second)
		err = PrepareSchema(ctx, cfg, db, func() time.Time { return now })
		if cerr := db.Close(); cerr != nil {
			t.Fatal(cerr)
		}
		if err == nil || errors.Is(err, backup.ErrNoCopy) || !strings.Contains(err.Error(), "migrate") {
			t.Fatalf("boot %d = %v, want the migration's own failure (the copy was made)", i+1, err)
		}
	}
	if got := copiesIn(t, cfg.BackupDir); len(got) != 1 {
		t.Fatalf("copies after three failed boots in three processes = %v, want one", got)
	}
}
