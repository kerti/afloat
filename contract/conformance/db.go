package conformance

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"net/url"
	"os"
	"strconv"
	"strings"

	// The pure-Go driver: no cgo, so the harness builds wherever the backend
	// does. This is the harness's own copy of it, in its own module; it is not
	// the backend's handle and shares nothing with it but the file.
	msqlite "modernc.org/sqlite"
)

// migrationHistory is goose's own bookkeeping table, which is not Afloat data
// and must survive a reset.
const migrationHistory = "goose_db_version"

// busyTimeoutMillis is how long the harness waits for a lock another process
// holds. The servers are idle whenever the harness writes, so this is a
// ceiling and never a wait; it is what turns a surprise into a message.
const busyTimeoutMillis = 5000

// DB is the backend's database file, as the harness sees it: something to
// reset to the seed before a case, to move with a given step, and to read
// after. It is a connection of the harness's own to the file the servers use.
type DB struct {
	sql *sql.DB
}

// OpenDB opens the database file at path, which a server has created: the
// harness never makes one, because an empty file with no schema is not what
// any case is about. The one connection carries busy_timeout and foreign_keys,
// as the backend's do, and _txlock=immediate so a reset's transaction takes
// the write lock when it begins.
func OpenDB(ctx context.Context, path string) (*DB, error) {
	if path == "" || strings.ContainsAny(path, "?#") {
		return nil, fmt.Errorf("the database path %q cannot be used", path)
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("the database file: %w", err)
	}
	q := url.Values{}
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeoutMillis))
	q.Add("_pragma", "foreign_keys(ON)")
	q.Set("_txlock", "immediate")
	d, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	if err := d.PingContext(ctx); err != nil {
		_ = d.Close()
		return nil, err
	}
	if err := refuseHeldData(ctx, d, path); err != nil {
		_ = d.Close()
		return nil, err
	}
	return &DB{sql: d}, nil
}

// refuseHeldData keeps Reset off a database someone uses. A server-made file is
// migrated whether it is the harness's or a developer's, so the schema cannot
// tell them apart; a Household can. The servers make none at boot, so the file
// the harness is meant for holds none when it opens it.
func refuseHeldData(ctx context.Context, d *sql.DB, path string) error {
	var hasTable bool
	if err := d.QueryRowContext(ctx,
		`SELECT count(*) > 0 FROM sqlite_schema WHERE type = 'table' AND name = 'households'`,
	).Scan(&hasTable); err != nil {
		return fmt.Errorf("read the catalogue: %w", err)
	}
	if !hasTable {
		return nil
	}
	var held bool
	if err := d.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM households)`).Scan(&held); err != nil {
		return fmt.Errorf("look for a Household: %w", err)
	}
	if held {
		return fmt.Errorf("%s already holds a Household, and the harness empties every table: "+
			"it runs only on a file its servers have just made (`make conformance` makes one)", path)
	}
	return nil
}

func (d *DB) Close() { _ = d.sql.Close() }

// tables lists every Afloat table, discovered from the database's own catalogue
// so a migration's new table is covered the day it lands. SQLite's own tables
// and goose's ledger are not Afloat's.
func (d *DB) tables(ctx context.Context) ([]string, error) {
	rows, err := d.sql.QueryContext(ctx, `
		SELECT name FROM sqlite_schema
		WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name <> ?1
		ORDER BY name`, migrationHistory)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out = append(out, name)
	}
	return out, rows.Err()
}

// Reset empties every Afloat table and applies the seed, so each case starts
// from the same rows whatever ran before it. It is one transaction with foreign
// keys deferred to its end, so the tables can be emptied in any order and the
// seed is held to the schema's foreign keys when it commits.
func (d *DB) Reset(ctx context.Context, seedFile string) (err error) {
	tables, err := d.tables(ctx)
	if err != nil {
		return fmt.Errorf("list tables: %w", err)
	}
	if len(tables) == 0 {
		return errors.New("the database has no tables: the default server migrates it before the harness runs")
	}
	seed, err := os.ReadFile(seedFile) //nolint:gosec // fixed path from the caller
	if err != nil {
		return err
	}
	tx, err := d.sql.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	if _, err = tx.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return fmt.Errorf("defer foreign keys: %w", err)
	}
	for _, t := range tables {
		if _, err = tx.ExecContext(ctx, "DELETE FROM "+quoteIdent(t)); err != nil {
			return fmt.Errorf("empty %s: %w", t, err)
		}
	}
	if _, err = tx.ExecContext(ctx, string(seed)); err != nil {
		return fmt.Errorf("seed %s: %w", seedFile, err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit the seed: %w", err)
	}
	return nil
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Exec runs a given step's SQL. No arguments, and a step may hold several
// statements.
func (d *DB) Exec(ctx context.Context, sql string) error {
	_, err := d.sql.ExecContext(ctx, sql)
	return err
}

// Query runs an expect.rows query and returns its rows as JSON-shaped maps.
// Only text, integers and NULL come back; anything else (a REAL, a BLOB) is
// refused with the column named, so a case reads it as text or an integer in
// SQL rather than leaning on how a driver renders it. A boolean is an INTEGER
// in the schema and is read as 0 or 1.
func (d *DB) Query(ctx context.Context, sql string) ([]map[string]any, error) {
	rows, err := d.sql.QueryContext(ctx, sql)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		row := make(map[string]any, len(vals))
		for i, v := range vals {
			switch v := v.(type) {
			case nil, string:
				row[cols[i]] = v
			case int64:
				row[cols[i]] = float64(v)
			default:
				return nil, fmt.Errorf("column %q is %T; read it as text or an integer in the query", cols[i], v)
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// The money rule for every case: a money column holds an INTEGER scaled by
// 10^4, and a case never states that scale. It writes an amount as the wire
// does, money(25000) or money('999999999999.9999'), and reads one back as the
// wire does, moneystr(amount), which is the four-decimal string "25000.0000".
// The two are registered on every connection of this process, which is the
// harness's own and no server's.
//
// sha256hex(x) is a session or Invitation token's stored form: SQLite has no
// hash function of its own.
func init() {
	must := func(err error) {
		if err != nil {
			panic(err)
		}
	}
	must(msqlite.RegisterDeterministicScalarFunction("money", 1, func(_ *msqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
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
		return scaleMoney(text)
	}))
	must(msqlite.RegisterDeterministicScalarFunction("moneystr", 1, func(_ *msqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case nil:
			return nil, nil
		case int64:
			return formatMoney(v)
		default:
			return nil, fmt.Errorf("moneystr(%T): a money column holds an INTEGER", args[0])
		}
	}))
	must(msqlite.RegisterDeterministicScalarFunction("sha256hex", 1, func(_ *msqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			sum := sha256.Sum256([]byte(v))
			return hex.EncodeToString(sum[:]), nil
		default:
			return nil, fmt.Errorf("sha256hex(%T): a token is text", args[0])
		}
	}))
}

// scaleMoney is the stored integer for an amount written as a decimal: at most
// four decimals, or it is not an amount a column could hold.
func scaleMoney(text string) (int64, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(text))
	if !ok {
		return 0, fmt.Errorf("money(%q): not a decimal", text)
	}
	r.Mul(r, big.NewRat(10000, 1))
	if !r.IsInt() || !r.Num().IsInt64() {
		return 0, fmt.Errorf("money(%q): not an amount of at most four decimals that fits an INTEGER", text)
	}
	return r.Num().Int64(), nil
}

// formatMoney is the four-decimal string for a stored integer.
func formatMoney(v int64) (string, error) {
	if v == math.MinInt64 {
		return "", errors.New("moneystr: not an amount")
	}
	sign := ""
	if v < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%04d", sign, v/10000, v%10000), nil
}
