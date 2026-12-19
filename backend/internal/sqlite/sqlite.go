// Package sqlite owns the database handle, the pragmas every connection
// carries, the migration run and the boot-time schema check. It is
// hand-written; internal/db beside it is sqlc's output and is not
// (docs/adr/go/0002, 0006).
//
// SQLite is the only engine through 0.x (docs/adr/go/0006 R5): no
// DATABASE_URL, no dialect abstraction, nothing written to be portable.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/pressly/goose/v3"

	// The pure-Go driver, registered as "sqlite": it lets the image build with
	// CGO_ENABLED=0 and cross-compile for linux/arm64 without emulation
	// (BOOTSTRAP.md section 14.4). modernc.org/libc keeps this one's major and
	// minor and the two move together (libc_test.go, ADR 0006).
	_ "modernc.org/sqlite"

	"github.com/kerti/afloat/backend/internal/migrations"
)

// driverName is what modernc.org/sqlite registers itself as.
const driverName = "sqlite"

// busyTimeoutMillis is how long a statement waits for a lock another process
// holds, before it fails with SQLITE_BUSY. A constant and not a section 12
// variable (docs/adr/go/0006 P7).
const busyTimeoutMillis = 5000

// pragmas are set on every connection through the DSN; the driver replays them
// each time the pool opens one (docs/adr/go/0006, Mechanics):
//
//   - journal_mode(WAL): readers do not block the writer.
//   - busy_timeout: a second process on the file (afloat reset-password, a
//     copy) waits for a lock rather than failing. It does not wait for a lock
//     upgrade, which is why every write transaction begins IMMEDIATE (_txlock).
//   - foreign_keys(ON): SQLite leaves it off by default, per connection, and the
//     composite foreign keys that back tenancy mean nothing without it.
//   - synchronous(FULL): under WAL, NORMAL can lose the last committed
//     transactions to an operating-system crash or power loss, and FULL does
//     not. It costs an fsync per commit, which a Household's write rate does
//     not notice (docs/adr/go/0006 P7).
//
// SQLite ignores a misspelt pragma without a word, so a test reads each back.
var pragmas = []string{
	"journal_mode(WAL)",
	fmt.Sprintf("busy_timeout(%d)", busyTimeoutMillis),
	"foreign_keys(ON)",
	"synchronous(FULL)",
}

// ErrBadPath is a database path the driver's URI form cannot carry.
var ErrBadPath = errors.New("sqlite: bad database path")

// DSN is the connection string for path: the file in SQLite's URI form with
// the pragmas as query parameters, and _txlock=immediate so every write
// transaction takes the write lock at BEGIN, where busy_timeout applies. A
// read-only transaction (sql.TxOptions.ReadOnly) begins deferred.
//
// path is passed through as written. A '?' or '#' would need escaping to
// survive URI parsing, and no database file is named so: they are refused.
func DSN(path string) (string, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return "", fmt.Errorf("%w: %q", ErrBadPath, path)
	}
	q := url.Values{}
	for _, p := range pragmas {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	return "file:" + path + "?" + q.Encode(), nil
}

// Open opens the database at path, creating the file if absent, and verifies
// the connection, so an unwritable path or a corrupt file fails at boot and not
// at the first query. Nothing here migrates.
//
// One connection: every statement and transaction in the process serialises, so
// SQLITE_BUSY between two requests cannot happen. The cost is that a function
// holding a transaction owns the only connection, which internal/txguard turns
// from a hang into an error.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	dsn, err := DSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("open the database at %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("open the database at %s: %w", path, err)
	}
	return db, nil
}

// CheckWritableDir refuses, naming it, a database path whose directory is
// missing or cannot be written by this process. SQLite creates the file but
// not its directory, and needs to write beside it (the -wal and -shm files), so
// a read-only directory would open and then fail at the first write.
func CheckWritableDir(path string) error {
	if path == "" {
		return fmt.Errorf("%w: empty", ErrBadPath)
	}
	dir := filepath.Dir(path)
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("the database directory %s cannot be used: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the database directory %s is not a directory", dir)
	}
	f, err := os.CreateTemp(dir, ".afloat-write-check-*")
	if err != nil {
		return fmt.Errorf("the database directory %s is not writable by this process: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("the database directory %s is not writable by this process: %w", dir, err)
	}
	return nil
}

// Migrate applies the embedded goose migrations to db. Idempotent, and run on
// every boot (BOOTSTRAP.md section 3).
func Migrate(ctx context.Context, db *sql.DB) error {
	p, err := provider(db, migrations.FS)
	if err != nil {
		return err
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	return nil
}

// provider is goose's provider API over db: the package-level functions carry
// global state (a dialect, a registry), letting two databases in one process,
// the live one and the schema check's in-memory one, interfere.
func provider(db *sql.DB, fsys fs.FS) (*goose.Provider, error) {
	p, err := goose.NewProvider(goose.DialectSQLite3, db, fsys,
		goose.WithLogger(gooseLogger{}),
		goose.WithDisableGlobalRegistry(true),
	)
	if err != nil {
		return nil, fmt.Errorf("prepare the migration runner: %w", err)
	}
	return p, nil
}

// gooseLogger routes goose's output through slog instead of the standard
// logger, so boot output has one format (docs/adr/go/0003).
type gooseLogger struct{}

func (gooseLogger) Printf(format string, v ...any) {
	slog.Info(fmt.Sprintf(format, v...), "source", "goose")
}

func (gooseLogger) Fatalf(format string, v ...any) {
	slog.Error(fmt.Sprintf(format, v...), "source", "goose")
}

// HasSchema reports whether db holds any schema at all: a table, an index or
// anything else of its own, SQLite's own objects aside. A database file that
// has just been created has none, and a first run needs no copy of it before it
// is migrated (ADR 0007, the database copy before an upgrade). It reads and
// writes nothing else.
func HasSchema(ctx context.Context, db *sql.DB) (bool, error) {
	var n int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_schema WHERE name NOT LIKE 'sqlite\_%' ESCAPE '\'`).Scan(&n); err != nil {
		return false, fmt.Errorf("look for a schema: %w", err)
	}
	return n > 0, nil
}

// MigrationPending reports whether Migrate would apply a migration: whether any
// migration this binary embeds is not recorded as applied in goose's ledger. It
// only reads: goose's own HasPending creates the ledger table when it is absent,
// and a write is the one thing the caller (the copy made before an upgrade) must
// not do before it has its copy.
func MigrationPending(ctx context.Context, db *sql.DB) (bool, error) {
	return pendingIn(ctx, db, migrations.FS)
}

func pendingIn(ctx context.Context, db *sql.DB, fsys fs.FS) (bool, error) {
	p, err := provider(db, fsys)
	if err != nil {
		return false, err
	}
	applied := map[int64]bool{}
	var n int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, gooseTable).Scan(&n); err != nil {
		return false, fmt.Errorf("look for the migration ledger: %w", err)
	}
	if n > 0 {
		// A version's latest row says whether it is applied now: a rolled-back
		// migration leaves its Up row and adds a Down one.
		rows, err := db.QueryContext(ctx,
			`SELECT g.version_id FROM `+gooseTable+` g
			  WHERE g.is_applied = 1
			    AND g.id = (SELECT max(id) FROM `+gooseTable+` WHERE version_id = g.version_id)`)
		if err != nil {
			return false, fmt.Errorf("read the migration ledger: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var v int64
			if err := rows.Scan(&v); err != nil {
				return false, fmt.Errorf("read the migration ledger: %w", err)
			}
			applied[v] = true
		}
		if err := rows.Err(); err != nil {
			return false, fmt.Errorf("read the migration ledger: %w", err)
		}
	}
	for _, s := range p.ListSources() {
		if !applied[s.Version] {
			return true, nil
		}
	}
	return false, nil
}
