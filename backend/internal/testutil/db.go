// Package testutil provides a real SQLite database for integration tests
// (docs/adr/go/0004, 0006). Fakes cannot verify tenancy or session behaviour,
// which is most of what is worth testing here, and a database is a file in the
// test's temp directory, so there is nothing to start and nothing to skip.
package testutil

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	msqlite "modernc.org/sqlite"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Pool is the database the code under test is given: the one connection of
// internal/sqlite behind internal/txguard, the shape main wires, so a test
// exercises the guard the binary runs under. It is a Beginner and a db.DBTX
// (through the embedded txguard.Pool). Exec, Query and QueryRow are the
// shorthand tests use for fixtures and read-backs, context first.
type Pool struct {
	*txguard.Pool
}

// Exec runs one statement.
func (p Pool) Exec(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return p.ExecContext(ctx, query, Args(args)...)
}

// Query runs a query that returns rows.
func (p Pool) Query(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return p.QueryContext(ctx, query, Args(args)...)
}

// QueryRow runs a query that returns at most one row.
func (p Pool) QueryRow(ctx context.Context, query string, args ...any) *sql.Row {
	return p.QueryRowContext(ctx, query, Args(args)...)
}

// Args puts a fixture's arguments in the forms the columns store: a time.Time
// is the one instant text. A test that writes a row by hand then writes what the
// application would. (A money column is scaled by the money() SQL function,
// below, which takes the amount as the test thinks of it.)
func Args(args []any) []any {
	out := make([]any, len(args))
	for i, a := range args {
		switch v := a.(type) {
		case time.Time:
			out[i] = sqlite.FormatInstant(v)
		default:
			out[i] = a
		}
	}
	return out
}

// TestDB is a migrated, empty database of the test's own: a fresh file in its
// temp directory, so no test sees another's rows and none needs a cleanup, and
// the code under test is as transactional as in production (a BEGIN/ROLLBACK
// around it would mask what it does with the one connection).
type TestDB struct {
	// DB is the raw connection pool, for a test that must go around the guard.
	DB *sql.DB
	// Pool is what handlers are given.
	Pool    Pool
	Queries *db.Queries
	// Path is the database file.
	Path string
}

// NewTestDB returns a migrated, empty database, closed when the test ends. A
// failure to create it fails the test: there is no environment in which the
// suite quietly does not run.
//
// The schema is migrated once per process, into a template (migratedTemplate),
// and each call starts from a copy of it: the same bytes goose and the baseline
// produce, without running them again for every test.
func NewTestDB(t *testing.T) *TestDB {
	t.Helper()
	tpl, err := migratedTemplate()
	if err != nil {
		t.Fatalf("testutil: %v", err)
	}
	d := openWith(t, tpl.image)
	for _, view := range tpl.views {
		if _, err := d.DB.ExecContext(context.Background(), view); err != nil {
			t.Fatalf("testutil: %s\n-> %v", view, err)
		}
	}
	return d
}

// template is the migrated schema as the bytes of a database file, and the
// statements that give a connection its row views.
type template struct {
	image []byte
	views []string
}

// migratedTemplate migrates a database from scratch once per process and keeps
// its file as bytes, so there is no template directory to clean up at process
// end (a test binary has no hook for it) and no file for two packages' test
// binaries, which run at the same time, to share. A failure is kept and fails
// every test that asks.
//
// The bytes are taken after the one connection is closed, which checkpoints
// the WAL into the main file and removes the -wal and -shm files: a database
// file read before that would miss everything still in the WAL. The journal
// mode is a property of the file, so a copy opens in WAL as the pragma in the
// DSN asks anyway. A copy of the file rather than VACUUM INTO or the backup
// API: it is the cheapest, and a closed database file is complete by itself.
var migratedTemplate = sync.OnceValues(func() (template, error) {
	dir, err := os.MkdirTemp("", "afloat-test-template-")
	if err != nil {
		return template{}, fmt.Errorf("template temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "afloat.db")

	ctx := context.Background()
	sqlDB, err := sqlite.Open(ctx, path)
	if err != nil {
		return template{}, fmt.Errorf("open template %s: %w", path, err)
	}
	if err := sqlite.Migrate(ctx, sqlDB); err != nil {
		_ = sqlDB.Close()
		return template{}, fmt.Errorf("migrate template %s: %w", path, err)
	}
	views, err := rowViewStatements(ctx, sqlDB)
	if err != nil {
		_ = sqlDB.Close()
		return template{}, err
	}
	if err := sqlDB.Close(); err != nil {
		return template{}, fmt.Errorf("close template %s: %w", path, err)
	}
	if info, err := os.Stat(path + "-wal"); err == nil && info.Size() > 0 {
		return template{}, fmt.Errorf("template %s closed with an unchecked WAL of %d bytes", path, info.Size())
	}
	image, err := os.ReadFile(path)
	if err != nil {
		return template{}, fmt.Errorf("read template %s: %w", path, err)
	}
	return template{image: image, views: views}, nil
})

// rowViewStatements gives every table a temporary view, <table>_j, that is the
// table's columns and one more, j: the row as a JSON object. It is what a test
// compares to say a statement changed nothing (a row before and after), which
// Postgres spelled to_jsonb(row). A temporary view lives on one connection and
// in no schema file the schema check reads, so these are the statements to run
// on each test's own connection; the tables are read once, from the template.
func rowViewStatements(ctx context.Context, sqlDB *sql.DB) ([]string, error) {
	rows, err := sqlDB.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name <> 'goose_db_version'`)
	if err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan table name: %w", err)
		}
		tables = append(tables, name)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("list tables: %w", err)
	}
	var views []string
	for _, table := range tables {
		cols, err := sqlDB.QueryContext(ctx, `SELECT name FROM pragma_table_info(?1) ORDER BY cid`, table)
		if err != nil {
			return nil, fmt.Errorf("columns of %s: %w", table, err)
		}
		var pairs []string
		for cols.Next() {
			var name string
			if err := cols.Scan(&name); err != nil {
				_ = cols.Close()
				return nil, fmt.Errorf("scan column of %s: %w", table, err)
			}
			pairs = append(pairs, "'"+name+"', "+name)
		}
		if err := cols.Close(); err != nil {
			return nil, fmt.Errorf("columns of %s: %w", table, err)
		}
		views = append(views, "CREATE TEMP VIEW "+table+"_j AS SELECT *, json_object("+strings.Join(pairs, ", ")+") AS j FROM main."+table)
	}
	return views, nil
}

func open(t *testing.T) *TestDB { return openWith(t, nil) }

// openWith opens a database of the test's own, starting from image (the bytes
// of a database file) or, for nil, from nothing.
func openWith(t *testing.T, image []byte) *TestDB {
	t.Helper()
	// Not t.TempDir(): it carries the test's name, and a '#' in a subtest's name
	// is a character the database path cannot have (sqlite.DSN).
	dir, err := os.MkdirTemp("", "afloat-test-")
	if err != nil {
		t.Fatalf("testutil: temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "afloat.db")
	if image != nil {
		if err := os.WriteFile(path, image, 0o600); err != nil {
			t.Fatalf("testutil: write %s: %v", path, err)
		}
	}
	sqlDB, err := sqlite.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("testutil: open %s: %v", path, err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	pool := Pool{Pool: txguard.Wrap(sqlDB)}
	return &TestDB{DB: sqlDB, Pool: pool, Queries: db.New(pool), Path: path}
}

// WaitForConnectionWaiter blocks until some request is queued for the
// database's one connection, so a test releases the transaction that holds it
// only once the other side is provably waiting behind it. A TestDB is the
// test's own and nothing waits before the interleaving a test sets up, so any
// wait is it.
func (d *TestDB) WaitForConnectionWaiter(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if d.DB.Stats().WaitCount > 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("testutil: nothing ever waited for the connection: the interleaving the test needs did not happen")
}

func init() {
	// money(x) is a money column's stored integer for the amount x, as a test
	// writes it by hand: money(25000) is 250000000. It exists in test binaries
	// only; the application scales in Go (sqlite.Money).
	err := msqlite.RegisterDeterministicScalarFunction("money", 1, func(_ *msqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		var text string
		switch v := args[0].(type) {
		case nil:
			return nil, nil
		case int64:
			text = strconv.FormatInt(v, 10)
		case float64:
			text = strconv.FormatFloat(v, 'f', -1, 64)
		case string:
			text = v
		case []byte:
			text = string(v)
		default:
			return nil, fmt.Errorf("money(%T)", args[0])
		}
		d, err := decimal.NewFromString(text)
		if err != nil {
			return nil, err
		}
		return d.Shift(4).IntPart(), nil
	})
	if err != nil {
		panic(err)
	}
	// moneystr(x) is the reverse: a stored integer as the decimal string a test
	// compares against ("250000000" is "25000.0000"). NULL stays NULL.
	err = msqlite.RegisterDeterministicScalarFunction("moneystr", 1, func(_ *msqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case nil:
			return nil, nil
		case int64:
			return decimal.New(v, -4).StringFixed(4), nil
		default:
			return nil, fmt.Errorf("moneystr(%T): a money column holds an INTEGER", args[0])
		}
	})
	if err != nil {
		panic(err)
	}
	// newid() is a fresh UUIDv7, for a test that inserts a row by hand and does
	// not care about its id. Not deterministic: every call is a new id.
	err = msqlite.RegisterScalarFunction("newid", 0, func(*msqlite.FunctionContext, []driver.Value) (driver.Value, error) {
		id, err := uuid.NewV7()
		if err != nil {
			return nil, err
		}
		return id.String(), nil
	})
	if err != nil {
		panic(err)
	}
}
