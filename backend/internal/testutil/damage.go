package testutil

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// dbWait bounds a statement a correct run never waits for.
const dbWait = 10 * time.Second

// QuickCheck is sqlite.QuickCheck over this database, the shape backup.Deps.Check
// takes.
func (d *TestDB) QuickCheck(ctx context.Context) error { return sqlite.QuickCheck(ctx, d.DB) }

// DamagePage closes sqlDB and overwrites the head of the root page of the table
// or index called name in the file at path, which is what a torn write or a bad
// disk leaves: the file opens and its schema reads, and only what walks that page
// notices. A table nothing reads (sessions) is damage only a structural check
// finds.
func DamagePage(t *testing.T, sqlDB *sql.DB, path, name string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), dbWait)
	defer cancel()
	var rootPage, pageSize int64
	if err := sqlDB.QueryRowContext(ctx, `SELECT rootpage FROM sqlite_schema WHERE name = ?1`, name).Scan(&rootPage); err != nil {
		t.Fatalf("testutil: root page of %s: %v", name, err)
	}
	if err := sqlDB.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&pageSize); err != nil {
		t.Fatalf("testutil: page size: %v", err)
	}
	// The WAL folded back into the main file, so the damage is the only copy of
	// the page SQLite can read.
	if _, err := sqlDB.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatalf("testutil: checkpoint: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("testutil: close: %v", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("testutil: %v", err)
	}
	// 0xFF is no b-tree page type at all.
	if _, err := f.WriteAt([]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, (rootPage-1)*pageSize); err != nil {
		t.Fatalf("testutil: damage %s: %v", name, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("testutil: %v", err)
	}
}
