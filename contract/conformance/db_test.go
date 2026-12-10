package conformance_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kerti/afloat/conformance"
)

// A file with two tables joined by a foreign key and goose's ledger, standing in
// for a migrated database: enough to prove Reset empties in any order, applies
// the seed under the foreign keys and leaves the ledger alone.
const miniSchema = `
CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY, version_id INTEGER NOT NULL) STRICT;
INSERT INTO goose_db_version (id, version_id) VALUES (1, 1);
CREATE TABLE parents (id TEXT PRIMARY KEY NOT NULL) STRICT;
CREATE TABLE children (id TEXT PRIMARY KEY NOT NULL, parent_id TEXT NOT NULL REFERENCES parents (id), amount INTEGER) STRICT;
CREATE TABLE notes (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT) STRICT;
`

// newMini returns a harness DB on a file the test made, and a second handle on
// the same file for the test's own reads and writes.
func newMini(t *testing.T) (*conformance.DB, *sql.DB) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "afloat.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.Exec(miniSchema); err != nil {
		t.Fatal(err)
	}
	d, err := conformance.OpenDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d, raw
}

func writeSeed(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "seed.sql")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func count(t *testing.T, raw *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := raw.QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestOpenDBRefusesAFileThatHoldsAHousehold(t *testing.T) {
	path := filepath.Join(t.TempDir(), "afloat.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(miniSchema + `CREATE TABLE households (id TEXT PRIMARY KEY NOT NULL) STRICT;`); err != nil {
		t.Fatal(err)
	}
	d, err := conformance.OpenDB(context.Background(), path)
	if err != nil {
		t.Fatalf("OpenDB refused a file with no Household: %v", err)
	}
	d.Close()
	if _, err := raw.Exec(`INSERT INTO households (id) VALUES ('h1')`); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	if d, err := conformance.OpenDB(context.Background(), path); err == nil {
		d.Close()
		t.Fatal("OpenDB opened a file that holds a Household, which Reset would empty")
	}
	raw, err = sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if n := count(t, raw, "households"); n != 1 {
		t.Errorf("households = %d after the refusal, want 1: nothing is deleted", n)
	}
}

func TestOpenDBRefusesAFileNoServerMade(t *testing.T) {
	if _, err := conformance.OpenDB(context.Background(), filepath.Join(t.TempDir(), "absent.db")); err == nil {
		t.Fatal("OpenDB created or opened a file that does not exist")
	}
	if _, err := conformance.OpenDB(context.Background(), ""); err == nil {
		t.Fatal("OpenDB accepted an empty path")
	}
}

func TestResetEmptiesEveryTableAndAppliesTheSeedUnderForeignKeys(t *testing.T) {
	d, raw := newMini(t)
	ctx := context.Background()
	if _, err := raw.Exec(`INSERT INTO parents VALUES ('old'); INSERT INTO children VALUES ('c', 'old', 5); INSERT INTO notes (body) VALUES ('left over')`); err != nil {
		t.Fatal(err)
	}

	seed := writeSeed(t, `INSERT INTO children VALUES ('c2', 'p1', money('1.5')); INSERT INTO parents VALUES ('p1');`)
	if err := d.Reset(ctx, seed); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if n := count(t, raw, "parents"); n != 1 {
		t.Errorf("parents = %d rows, want 1 (the seed's)", n)
	}
	if n := count(t, raw, "children"); n != 1 {
		t.Errorf("children = %d rows, want 1 (the seed's)", n)
	}
	if n := count(t, raw, "notes"); n != 0 {
		t.Errorf("notes = %d rows, want 0: a table the seed does not name is emptied too", n)
	}
	if n := count(t, raw, "goose_db_version"); n != 1 {
		t.Errorf("goose_db_version = %d rows, want 1: the ledger is not Afloat data", n)
	}
}

func TestResetRefusesASeedThatBreaksAForeignKeyAndChangesNothing(t *testing.T) {
	d, raw := newMini(t)
	if _, err := raw.Exec(`INSERT INTO parents VALUES ('keep')`); err != nil {
		t.Fatal(err)
	}
	err := d.Reset(context.Background(), writeSeed(t, `INSERT INTO children VALUES ('c', 'nobody', 1);`))
	if err == nil {
		t.Fatal("Reset accepted a seed whose child has no parent")
	}
	if n := count(t, raw, "parents"); n != 1 {
		t.Errorf("parents = %d rows after a failed Reset, want the 1 it had: the transaction rolls back", n)
	}
	// The failure left no transaction open on the harness's connection, or the
	// next case's reset would fail for this one's seed.
	if err := d.Reset(context.Background(), writeSeed(t, `INSERT INTO parents VALUES ('p');`)); err != nil {
		t.Errorf("Reset after a failed Reset: %v", err)
	}
}

func TestResetFailsOnADatabaseWithNoTables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	raw, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec("CREATE TABLE goose_db_version (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()
	d, err := conformance.OpenDB(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Reset(context.Background(), writeSeed(t, "SELECT 1;")); err == nil {
		t.Fatal("Reset passed on a database nothing had migrated")
	}
}

func TestQueryReturnsIntegersTextAndNullAndRefusesTheRest(t *testing.T) {
	d, _ := newMini(t)
	ctx := context.Background()
	got, err := d.Query(ctx, `SELECT 7 AS n, 'x' AS s, NULL AS z, (1 = 1) AS b`)
	if err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{"n": float64(7), "s": "x", "z": nil, "b": float64(1)}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Query = %v, want %v (a boolean is 1)", got, want)
	}
	for _, q := range []string{`SELECT 1.5 AS r`, `SELECT x'00' AS blob`} {
		_, err := d.Query(ctx, q)
		if err == nil || !strings.Contains(err.Error(), "read it as text or an integer") {
			t.Errorf("Query(%s) err = %v, want a refusal naming the column", q, err)
		}
	}
}

// The money rule: written through money(), read through moneystr(), and the
// four-decimal string is what the wire carries.
func TestMoneyIsWrittenAndReadAsTheWireWritesIt(t *testing.T) {
	d, _ := newMini(t)
	ctx := context.Background()
	for _, tc := range []struct {
		in     string // as written into money()
		stored int64
		out    string // as moneystr() reads it back
	}{
		{"0", 0, "0.0000"},
		{"25000", 250000000, "25000.0000"},
		{"-25000", -250000000, "-25000.0000"},
		{"-0.5", -5000, "-0.5000"},
		{"0.0001", 1, "0.0001"},
		{"1.50", 15000, "1.5000"},
		{"999999999999.9999", 9999999999999999, "999999999999.9999"},
		{"-999999999999.9999", -9999999999999999, "-999999999999.9999"},
	} {
		rows, err := d.Query(ctx, `SELECT money('`+tc.in+`') AS stored, moneystr(money('`+tc.in+`')) AS out`)
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if rows[0]["stored"] != float64(tc.stored) || rows[0]["out"] != tc.out {
			t.Errorf("%s: stored %v, read %v; want %d, %s", tc.in, rows[0]["stored"], rows[0]["out"], tc.stored, tc.out)
		}
	}
	for _, bad := range []string{`'0.00001'`, `'abc'`, `'99999999999999999999'`} {
		if _, err := d.Query(ctx, `SELECT money(`+bad+`) AS x`); err == nil {
			t.Errorf("money(%s) was accepted", bad)
		}
	}
	rows, err := d.Query(ctx, `SELECT moneystr(NULL) AS n, money(NULL) AS m`)
	if err != nil || rows[0]["n"] != nil || rows[0]["m"] != nil {
		t.Errorf("NULL stays NULL: %v %v", rows, err)
	}
	if _, err := d.Query(ctx, `SELECT moneystr('25000') AS x`); err == nil {
		t.Error("moneystr read text: a money column holds an INTEGER, so that is a case reading the wrong column")
	}
}

func TestSha256HexIsAStoredToken(t *testing.T) {
	d, _ := newMini(t)
	rows, err := d.Query(context.Background(), `SELECT sha256hex('abc') AS h`)
	if err != nil {
		t.Fatal(err)
	}
	if want := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"; rows[0]["h"] != want {
		t.Errorf("sha256hex('abc') = %v, want %s", rows[0]["h"], want)
	}
}
