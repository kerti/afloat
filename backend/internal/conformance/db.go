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
	"os"
	"strconv"
	"strings"

	// The functions below are registered on the driver the backend's own
	// database handle uses, so every connection of the process has them.
	msqlite "modernc.org/sqlite"
)

// migrationHistory is goose's own bookkeeping table, which is not Afloat data
// and must survive a reset.
const migrationHistory = "goose_db_version"

// DB is the backend's database, as the harness sees it: something to reset to
// the seed before a case, to move with a given step, and to read after. It is
// the very handle the servers under test were built over (one connection, as
// in production: ADR 0006), so the harness's statements queue behind a
// server's and a reset never races an answer.
type DB struct {
	sql *sql.DB
}

// NewDB wraps the already-open, already-migrated database the servers use.
func NewDB(d *sql.DB) *DB { return &DB{sql: d} }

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
// The two are registered on the driver, so every connection of the test process
// has them, the server's included: the suite shares the server's one database
// handle. They exist in this test binary and never in the shipped one, so a
// query in backend/queries must never call them (it would pass here and fail
// in production).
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
