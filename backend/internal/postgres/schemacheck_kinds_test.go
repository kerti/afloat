package postgres_test

import (
	"context"
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/kerti/afloat/backend/internal/migrations"
	"github.com/kerti/afloat/backend/internal/postgres"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The schema check knows four kinds of object: tables, columns, constraints
// (p, u, f, c, x) and indexes. A baseline that creates anything else would
// pass the check while the check ignored part of the schema, so these tests
// fail first, and the comparison has to learn the kind before a release can
// ship using it (docs/adr/go/0005, decision 7). A generated column is compared
// in full, so the baseline may use one. The check also reads identity and
// persistence, so a live database that gained either is refused, but the guard
// keeps both out of the baseline: an identity column's sequence is not
// compared, and an UNLOGGED table cannot be built in the temporary schema.

// unknownKindStatements finds, in the text of an Up section, a statement that
// creates a kind of object the comparison does not know. Comments are removed
// first, so a word in one does not count.
func unknownKindStatements(up string) []string {
	noLine := regexp.MustCompile(`(?m)--.*$`).ReplaceAllString(up, "")
	noBlock := regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(noLine, "")
	re := regexp.MustCompile(`(?i)\b(?:CREATE|ALTER)\s+(?:OR\s+REPLACE\s+)?(?:TEMP\w*\s+|UNLOGGED\s+|CONSTRAINT\s+|MATERIALIZED\s+|RECURSIVE\s+)*` +
		`(FUNCTION|PROCEDURE|TRIGGER|EVENT\s+TRIGGER|TYPE|SEQUENCE|VIEW|EXTENSION|DOMAIN|RULE|POLICY|STATISTICS|AGGREGATE|OPERATOR|COLLATION|SCHEMA|PUBLICATION|FOREIGN\s+TABLE)\b` +
		`|\bGENERATED\s+(?:ALWAYS|BY\s+DEFAULT)\s+AS\s+IDENTITY` +
		`|\bUNLOGGED\b` +
		`|\b(?:BIG|SMALL)?SERIAL\b` +
		`|\bENABLE\s+ROW\s+LEVEL\s+SECURITY\b` +
		`|\bINHERITS\b|\bPARTITION\s+(?:BY|OF)\b`)
	var out []string
	for _, m := range re.FindAllString(noBlock, -1) {
		out = append(out, strings.Join(strings.Fields(m), " "))
	}
	return out
}

// unknownKindObjects builds up in the session's temporary schema, as the check
// does, and reports every object there of a kind the comparison does not know,
// and any extension created. Catalogs see what the text cannot: a SERIAL column's
// sequence, a trigger the baseline gains through a statement the regexp misses.
func unknownKindObjects(t *testing.T, d *testutil.IsolatedDB, up string) []string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, d.DSN)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SET LOCAL search_path = pg_temp`); err != nil {
		t.Fatal(err)
	}
	var extsBefore, extsAfter int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_extension`).Scan(&extsBefore); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.PgConn().Exec(ctx, up).ReadAll(); err != nil {
		t.Fatalf("build: %v", err)
	}
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM pg_extension`).Scan(&extsAfter); err != nil {
		t.Fatal(err)
	}

	var found []string
	if extsAfter != extsBefore {
		found = append(found, "an extension")
	}
	for _, q := range []struct{ what, sql string }{
		{"a relation that is not a table or an index", `SELECT c.relkind::text || ' ' || c.relname FROM pg_class c
			WHERE c.relnamespace = pg_my_temp_schema() AND c.relkind NOT IN ('r', 'p', 'i', 'I')`},
		{"a function", `SELECT p.proname FROM pg_proc p WHERE p.pronamespace = pg_my_temp_schema()`},
		{"a trigger", `SELECT t.tgname FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
			WHERE c.relnamespace = pg_my_temp_schema() AND NOT t.tgisinternal`},
		{"a type", `SELECT t.typname FROM pg_type t
			WHERE t.typnamespace = pg_my_temp_schema() AND t.typtype NOT IN ('c') AND t.typcategory <> 'A'`},
		{"a rule or a view's rewrite", `SELECT r.rulename FROM pg_rewrite r JOIN pg_class c ON c.oid = r.ev_class
			WHERE c.relnamespace = pg_my_temp_schema()`},
		{"a policy", `SELECT p.polname FROM pg_policy p JOIN pg_class c ON c.oid = p.polrelid
			WHERE c.relnamespace = pg_my_temp_schema()`},
		{"row level security", `SELECT c.relname FROM pg_class c WHERE c.relnamespace = pg_my_temp_schema() AND c.relrowsecurity`},
		{"extended statistics", `SELECT s.stxname FROM pg_statistic_ext s WHERE s.stxnamespace = pg_my_temp_schema()`},
		{"an inheritance parent", `SELECT c.relname FROM pg_inherits i JOIN pg_class c ON c.oid = i.inhrelid
			WHERE c.relnamespace = pg_my_temp_schema()`},
		{"an identity column", `SELECT c.relname || '.' || a.attname FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid
			WHERE c.relnamespace = pg_my_temp_schema() AND a.attnum > 0 AND NOT a.attisdropped
			  AND a.attidentity::text <> ''`},
		{"a collation", `SELECT collname FROM pg_collation WHERE collnamespace = pg_my_temp_schema()`},
		{"an operator", `SELECT oprname FROM pg_operator WHERE oprnamespace = pg_my_temp_schema()`},
	} {
		rows, err := tx.Query(ctx, q.sql)
		if err != nil {
			t.Fatalf("%s: %v", q.what, err)
		}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatal(err)
			}
			found = append(found, q.what+": "+name)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	return found
}

func TestBaselineCreatesOnlyKindsTheCheckKnows(t *testing.T) {
	raw, err := fs.ReadFile(migrations.FS, "00001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := postgres.UpSection(string(raw))
	if err != nil {
		t.Fatal(err)
	}

	if got := unknownKindStatements(up); len(got) > 0 {
		t.Errorf("the baseline creates kinds of object the schema check does not compare: %v\n"+
			"teach internal/postgres/schemacheck.go the kind (and its tests) before shipping it", got)
	}

	d := testutil.NewEmptyDB(t)
	if got := unknownKindObjects(t, d, up); len(got) > 0 {
		t.Errorf("building the baseline creates objects the schema check does not compare: %v\n"+
			"teach internal/postgres/schemacheck.go the kind (and its tests) before shipping it", got)
	}
}

// The guard has teeth: each kind it exists to catch is caught, by the text
// scan, by the catalogs, or both.
func TestUnknownKindGuardCatchesEachKind(t *testing.T) {
	for _, tc := range []struct {
		name, up string
		// byText, byCatalog: which half of the guard must flag it. A kind
		// Postgres refuses in a temporary schema (an extension, a materialized
		// view) is the text scan's alone.
		byText, byCatalog bool
	}{
		{"a function", `CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1';`, true, true},
		{"a trigger", `CREATE TABLE t (id int); CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END';
			CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW EXECUTE FUNCTION pg_temp.f();`, true, true},
		{"an enum", `CREATE TYPE mood AS ENUM ('a', 'b');`, true, true},
		{"a domain", `CREATE DOMAIN positive AS int CHECK (VALUE > 0);`, true, true},
		{"a sequence", `CREATE SEQUENCE s;`, true, true},
		{"a serial column", `CREATE TABLE t (id serial PRIMARY KEY);`, true, true},
		{"an identity column", `CREATE TABLE t (id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY);`, true, true},
		{"a stored generated column, which the check compares", `CREATE TABLE t (a int, b int GENERATED ALWAYS AS (a * 2) STORED);`, false, false},
		{"an identity column by default", `CREATE TABLE t (id int GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY);`, true, true},
		// Postgres refuses it in a temporary schema, so only the text scan sees it.
		{"an unlogged table", `CREATE UNLOGGED TABLE t (id int);`, true, false},
		{"a view", `CREATE TABLE t (id int); CREATE VIEW v AS SELECT id FROM t;`, true, true},
		{"a materialized view", `CREATE TABLE t (id int); CREATE MATERIALIZED VIEW v AS SELECT id FROM t;`, true, false},
		{"an extension", `CREATE EXTENSION IF NOT EXISTS pgcrypto;`, true, false},
		{"a rule", `CREATE TABLE t (id int); CREATE RULE r AS ON INSERT TO t DO NOTHING;`, true, true},
		{"row level security", `CREATE TABLE t (id int); ALTER TABLE t ENABLE ROW LEVEL SECURITY;`, true, true},
		{"a policy", `CREATE TABLE t (id int); ALTER TABLE t ENABLE ROW LEVEL SECURITY; CREATE POLICY p ON t USING (true);`, true, true},
		{"inheritance", `CREATE TABLE a (id int); CREATE TABLE b () INHERITS (a);`, true, true},
		{"what the check knows", `CREATE TABLE t (id uuid PRIMARY KEY, n int NOT NULL DEFAULT 1 CHECK (n > 0));
			CREATE UNIQUE INDEX ON t (n) WHERE n > 1; ALTER TABLE t ADD CONSTRAINT u UNIQUE (id, n);
			-- CREATE FUNCTION in a comment is not one
			/* CREATE VIEW nor here */`, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(unknownKindStatements(tc.up)) > 0; got != tc.byText {
				t.Errorf("text scan flagged = %v, want %v", got, tc.byText)
			}
			if !tc.byText {
				d := testutil.NewEmptyDB(t)
				if got := unknownKindObjects(t, d, tc.up); len(got) > 0 {
					t.Errorf("the catalogs flagged what the check knows: %v", got)
				}
				return
			}
			if tc.byCatalog {
				d := testutil.NewEmptyDB(t)
				if got := unknownKindObjects(t, d, tc.up); len(got) == 0 {
					t.Errorf("the catalog scan missed %s", tc.name)
				}
			}
		})
	}
}
