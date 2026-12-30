package sqlite_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

func deadline(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestQuickCheckPassesAHealthyDatabase(t *testing.T) {
	d := testutil.NewTestDB(t)
	if err := sqlite.QuickCheck(deadline(t), d.DB); err != nil {
		t.Fatalf("QuickCheck on a freshly migrated database = %v, want nil", err)
	}
}

func TestQuickCheckRefusesADamagedDatabase(t *testing.T) {
	d := testutil.NewTestDB(t)
	testutil.DamagePage(t, d.DB, d.Path, "sessions")
	damaged, err := sqlite.Open(deadline(t), d.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = damaged.Close() })

	err = sqlite.QuickCheck(deadline(t), damaged)
	if !errors.Is(err, sqlite.ErrIntegrity) || !sqlite.IsDamage(err) {
		t.Fatalf("QuickCheck on a damaged database = %v, want ErrIntegrity", err)
	}
}

// A badly damaged file lists far more problems than a log line should carry.
func TestQuickCheckReportsTheFirstProblemsAndCountsTheRest(t *testing.T) {
	d := testutil.NewEmptyDB(t)
	d.Exec(t, `CREATE TABLE t (n INTEGER CHECK (n > 0))`)
	d.Exec(t, `PRAGMA ignore_check_constraints = ON`)
	for range 12 {
		d.Exec(t, `INSERT INTO t (n) VALUES (0)`)
	}
	d.Exec(t, `PRAGMA ignore_check_constraints = OFF`)

	err := sqlite.QuickCheck(deadline(t), d.DB)
	if !errors.Is(err, sqlite.ErrIntegrity) {
		t.Fatalf("QuickCheck = %v, want ErrIntegrity", err)
	}
	if got := strings.Count(err.Error(), "CHECK constraint failed"); got != 5 || !strings.HasSuffix(err.Error(), " and at least 7 more") {
		t.Errorf("QuickCheck = %q, want 5 problems and at least 7 more", err)
	}
}

// Structural damage over many pages is one row of many lines, not a row each.
func TestQuickCheckCapsTheLinesOfOneRow(t *testing.T) {
	d := testutil.NewEmptyDB(t)
	d.Exec(t, `CREATE TABLE t (b BLOB)`)
	d.Exec(t, `WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM c WHERE n < 100)
		INSERT INTO t SELECT zeroblob(3000) FROM c`)
	var root, pageSize, pages int64
	for query, dest := range map[string]*int64{
		`SELECT rootpage FROM sqlite_schema WHERE name = 't'`: &root,
		`PRAGMA page_size`:  &pageSize,
		`PRAGMA page_count`: &pages,
	} {
		if err := d.DB.QueryRowContext(deadline(t), query).Scan(dest); err != nil {
			t.Fatal(err)
		}
	}
	d.Exec(t, `PRAGMA wal_checkpoint(TRUNCATE)`)
	if err := d.DB.Close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(d.Path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Every page after the table's root, which stays sound and points at them.
	for page := root + 1; page <= pages; page++ {
		if _, err := f.WriteAt([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, (page-1)*pageSize); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	damaged, err := sqlite.Open(deadline(t), d.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = damaged.Close() })

	err = sqlite.QuickCheck(deadline(t), damaged)
	if !errors.Is(err, sqlite.ErrIntegrity) {
		t.Fatalf("QuickCheck = %v, want ErrIntegrity", err)
	}
	msg := err.Error()
	if strings.Contains(msg, "\n") || strings.Contains(msg, "***") {
		t.Errorf("QuickCheck = %q, want one line without SQLite's header", msg)
	}
	if got := strings.Count(msg, "; "); got != 4 || !strings.Contains(msg, " and at least ") {
		t.Errorf("QuickCheck = %q, want 5 problems and a count of the rest", msg)
	}
}

// What stops the check without saying anything about the file is not damage.
func TestQuickCheckThatCannotRunIsNotDamage(t *testing.T) {
	d := testutil.NewTestDB(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	err := sqlite.QuickCheck(cancelled, d.DB)
	if !errors.Is(err, context.Canceled) || sqlite.IsDamage(err) {
		t.Errorf("with a cancelled context = %v, want context.Canceled and no damage", err)
	}
	err = sqlite.QuickCheck(txguard.Mark(deadline(t)), d.Pool)
	if !errors.Is(err, txguard.ErrNested) || sqlite.IsDamage(err) {
		t.Errorf("inside a transaction = %v, want ErrNested and no damage", err)
	}
}

func TestAFileThatIsNoDatabaseIsDamage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "afloat.db")
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(deadline(t), path)
	if err == nil {
		_ = db.Close()
		t.Fatal("Open of a file that is no database succeeded")
	}
	if !sqlite.IsDamage(err) {
		t.Errorf("IsDamage(%v) = false, want true", err)
	}
}
