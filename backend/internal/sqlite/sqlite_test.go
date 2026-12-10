package sqlite_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

func openTemp(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "afloat-sqlite-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "afloat.db")
	db, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db, path
}

func pragma(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	var v string
	if err := db.QueryRow("PRAGMA " + name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

// The pragmas are per connection, and nothing in the schema says they are set:
// a connection opened without them runs without foreign keys, silently. So they
// are read back from the live connection, not trusted from the DSN's text.
func TestOpenSetsThePragmasThisAppRelaysOn(t *testing.T) {
	db, _ := openTemp(t)
	for name, want := range map[string]string{
		"foreign_keys": "1",
		"journal_mode": "wal",
		"busy_timeout": "5000",
		"synchronous":  "2", // FULL
	} {
		if got := pragma(t, db, name); got != want {
			t.Errorf("PRAGMA %s = %s, want %s", name, got, want)
		}
	}
	if got := db.Stats().MaxOpenConnections; got != 1 {
		t.Errorf("MaxOpenConnections = %d, want the one connection (ADR 0006)", got)
	}
}

// A connection the pool opens again (after the one it holds is closed) has the
// pragmas too: they ride the DSN, not a one-off statement after the first open.
func TestAReopenedConnectionHasThePragmasToo(t *testing.T) {
	db, _ := openTemp(t)
	db.SetMaxIdleConns(0)
	db.SetConnMaxLifetime(time.Nanosecond)
	time.Sleep(5 * time.Millisecond)
	if got := pragma(t, db, "foreign_keys"); got != "1" {
		t.Errorf("foreign_keys = %s on a fresh connection, want 1", got)
	}
}

func TestDSNRefusesWhatTheURIFormCannotCarry(t *testing.T) {
	for _, path := range []string{"", "/data/a?b.db", "/data/a#b.db"} {
		if _, err := sqlite.DSN(path); !errors.Is(err, sqlite.ErrBadPath) {
			t.Errorf("DSN(%q) = %v, want ErrBadPath", path, err)
		}
	}
	dsn, err := sqlite.DSN("/data/afloat.db")
	if err != nil || !strings.HasPrefix(dsn, "file:/data/afloat.db?") || !strings.Contains(dsn, "_txlock=immediate") {
		t.Errorf("DSN = %q, %v", dsn, err)
	}
}

func TestCheckWritableDir(t *testing.T) {
	dir := t.TempDir()
	if err := sqlite.CheckWritableDir(filepath.Join(dir, "a.db")); err != nil {
		t.Errorf("a writable directory refused: %v", err)
	}
	if err := sqlite.CheckWritableDir(filepath.Join(dir, "missing", "a.db")); err == nil {
		t.Error("a missing directory accepted")
	}
	if err := sqlite.CheckWritableDir(""); !errors.Is(err, sqlite.ErrBadPath) {
		t.Errorf("an empty path: %v", err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if os.Geteuid() != 0 {
		if err := sqlite.CheckWritableDir(filepath.Join(dir, "a.db")); err == nil {
			t.Error("a read-only directory accepted")
		}
	}
}

// A second connection to the same file, with a short busy timeout so a refused
// lock shows in milliseconds.
func secondConn(t *testing.T, path string) *sql.Conn {
	t.Helper()
	other, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	conn, err := other.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(context.Background(), "PRAGMA busy_timeout = 50"); err != nil {
		t.Fatal(err)
	}
	return conn
}

func beginImmediate(conn *sql.Conn) error {
	_, err := conn.ExecContext(context.Background(), "BEGIN IMMEDIATE")
	return err
}

// A write transaction holds the writer's lock from BEGIN, before it has written
// anything: a read followed by a write inside it cannot lose the lock between
// the two (ADR 0006: the one writer). Without _txlock=immediate the lock is
// taken at the first write, which is where a handler's read-then-write would be
// refused or, worse, interleaved.
func TestAWriteTransactionHoldsTheLockFromBegin(t *testing.T) {
	db, path := openTemp(t)
	pool := txguard.Wrap(db)
	other := secondConn(t, path)

	tx, err := pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// Nothing written, and not even a statement run.
	err = beginImmediate(other)
	if code, ok := sqlite.ExtendedCode(err); !ok || code&0xff != 5 { // SQLITE_BUSY
		t.Fatalf("a second writer began while the first held a transaction it had not written in: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := beginImmediate(other); err != nil {
		t.Fatalf("the lock was not released by the rollback: %v", err)
	}
}

// A read-only transaction takes no lock: a snapshot of several reads does not
// hold the writer up, and WAL lets the writer commit without disturbing it. (The
// driver begins it deferred but does not make it read-only: a write inside one
// would take the lock. Nothing writes in one, and ADR 0006 says so.)
func TestAReadTransactionDoesNotHoldTheWriterUp(t *testing.T) {
	db, path := openTemp(t)
	pool := txguard.Wrap(db)
	other := secondConn(t, path)

	tx, err := pool.BeginRead(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var one int
	if err := tx.QueryRowContext(context.Background(), "SELECT 1").Scan(&one); err != nil {
		t.Fatal(err)
	}
	if err := beginImmediate(other); err != nil {
		t.Fatalf("a read transaction held the writer up: %v", err)
	}
}
