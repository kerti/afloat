package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kerti/afloat/backend/internal/migrations"
)

// The boot-time schema check (docs/adr/go/0005, BOOTSTRAP.md §7.1).
//
// goose records version numbers and nothing else, so a database that applied
// an older baseline reports itself current while holding the old schema. The
// check builds the schema the embedded baseline creates inside the session's
// own temporary schema, reads it and the live schema through one catalog
// query, rolls back, and compares. Nothing it builds outlives the
// transaction, and the role needs only the TEMP privilege.

// baselineFile is the one migration there is below v1.0 (BOOTSTRAP.md §7.1).
// v1.0 builds the expected schema from every Up section instead.
const baselineFile = "00001_baseline.sql"

// gooseTable is goose's own ledger: not part of the schema the baseline
// describes, and never compared.
const gooseTable = "goose_db_version"

// schemaCheckTimeout bounds the whole check, connection included, so a
// database that accepts a connection and never answers cannot hang the boot.
// A var so a test can shorten it.
var schemaCheckTimeout = 30 * time.Second

// maxReported is how many differences the refusal names.
const maxReported = 5

// DiffClass says how the live schema departs from the expected one.
type DiffClass string

const (
	// Missing: expected, and absent from the database.
	Missing DiffClass = "missing"
	// Changed: in both, defined differently.
	Changed DiffClass = "changed"
	// Unexpected: in the database, and not in the expected schema.
	Unexpected DiffClass = "unexpected"
)

// Kinds of object the comparison knows. A baseline that creates anything else
// fails a test (migrations guard), so the comparison learns a kind before a
// release can ship using it.
const (
	KindTable      = "table"
	KindColumn     = "column"
	KindConstraint = "constraint"
	KindIndex      = "index"
)

// Difference is one object that differs. Everything in it is a schema fact: a
// name or a definition, never a row.
type Difference struct {
	Class DiffClass
	Kind  string
	Table string
	// Name is empty for a table, and the column, constraint or index name
	// otherwise.
	Name string
	// Drop is the statement that removes the object, set for Unexpected only.
	Drop string
}

// String is the one-clause form the refusal line uses.
func (d Difference) String() string {
	var s string
	switch d.Kind {
	case KindTable:
		s = fmt.Sprintf("%s table %s", d.Class, d.Table)
	case KindColumn:
		s = fmt.Sprintf("%s column %s.%s", d.Class, d.Table, d.Name)
	default:
		s = fmt.Sprintf("%s %s %s on %s", d.Class, d.Kind, d.Name, d.Table)
	}
	if d.Drop != "" {
		s += " (remove with " + d.Drop + ")"
	}
	return s
}

// MismatchError is the refusal: the live schema is not the one this binary
// expects. Error is one line.
type MismatchError struct {
	Diffs []Difference
}

func (e *MismatchError) Error() string {
	n := len(e.Diffs)
	shown := e.Diffs
	if n > maxReported {
		shown = shown[:maxReported]
	}
	parts := make([]string, len(shown))
	for i, d := range shown {
		parts[i] = d.String()
	}
	list := strings.Join(parts, "; ")
	if n > len(shown) {
		list += fmt.Sprintf("; and %d more", n-len(shown))
	}
	noun := "differences"
	if n == 1 {
		noun = "difference"
	}
	return fmt.Sprintf("the database schema does not match this version of afloat: %d %s (%s). "+
		"Operators: see SELF-HOSTING.md, Upgrading. Developers: run make db-reset",
		n, noun, list)
}

// TempPrivilegeError is the refusal for a role that cannot create temporary
// tables: the check builds the expected schema in a temporary schema, so it
// needs the TEMP privilege, which Postgres grants to everyone by default.
type TempPrivilegeError struct {
	Role, Database string
}

func (e *TempPrivilegeError) Error() string {
	return oneLine(fmt.Sprintf("the schema check needs the TEMP privilege on database %s, which role %s lacks: "+
		"grant it with GRANT TEMP ON DATABASE %s TO %s (BOOTSTRAP.md section 12, DATABASE_URL)",
		e.Database, e.Role,
		pgx.Identifier{e.Database}.Sanitize(), pgx.Identifier{e.Role}.Sanitize()))
}

// CheckSchema refuses, with a *MismatchError, when the schema in the current
// schema of databaseURL differs from the one the embedded baseline creates;
// with a *TempPrivilegeError when the role cannot build the comparison; and
// with another error when the check could not run. A nil return means the two
// match. It runs whatever AUTO_MIGRATE says, and leaves nothing behind.
func CheckSchema(ctx context.Context, databaseURL string) error {
	up, err := baselineUp()
	if err != nil {
		return fmt.Errorf("schema check: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, schemaCheckTimeout)
	defer cancel()

	diffs, err := compareSchema(ctx, databaseURL, up)
	if err != nil {
		var tp *TempPrivilegeError
		if errors.As(err, &tp) {
			return err
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return fmt.Errorf("schema check did not finish within %s: is the database answering? (%v)",
				schemaCheckTimeout, err)
		}
		return fmt.Errorf("schema check: %w", err)
	}
	if len(diffs) > 0 {
		return &MismatchError{Diffs: diffs}
	}
	return nil
}

func baselineUp() (string, error) {
	b, err := fs.ReadFile(migrations.FS, baselineFile)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", baselineFile, err)
	}
	return UpSection(string(b))
}

var gooseDown = regexp.MustCompile(`(?m)^[ \t]*--[ \t]*\+goose[ \t]+Down\b`)

// UpSection is the text of a goose migration before its `-- +goose Down`
// line. It is run through the simple protocol, so it must be plain statements:
// a `-- +goose StatementBegin` block would need goose's own parser, and the
// baseline has none (a test asserts that).
func UpSection(migration string) (string, error) {
	loc := gooseDown.FindStringIndex(migration)
	if loc == nil {
		return "", errors.New("no `-- +goose Down` line to cut the Up section at")
	}
	return migration[:loc[0]], nil
}

// compareSchema builds the expected schema in pg_temp, reads both sides and
// returns the differences, sorted. The transaction is always rolled back.
func compareSchema(ctx context.Context, databaseURL, up string) ([]Difference, error) {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}
	// A name for pg_stat_activity, and the one name the check creates in any
	// namespace it shares. It is random so that two instances starting
	// together, or a developer's own session, cannot be mistaken for each other
	// or collide. The expected schema's tables carry the baseline's names but
	// live in this connection's private temporary schema, which no other
	// session can see.
	suffix, err := randomSuffix()
	if err != nil {
		return nil, err
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["application_name"] = "afloat-schema-check-" + suffix

	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	defer func() {
		// Detached: ctx may be the very thing that expired. Closing the
		// connection ends the session, and with it the temporary schema.
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}()

	// Read before the search_path changes: current_schema() is the first
	// existing schema on it, which inside the transaction below is pg_temp.
	var live, liveQ, role, dbName string
	var hasTemp bool
	err = conn.QueryRow(ctx, `
		SELECT current_schema()::text, quote_ident(current_schema()), current_user::text, current_database()::text,
		       has_database_privilege(current_user, current_database(), 'TEMP')`).
		Scan(&live, &liveQ, &role, &dbName, &hasTemp)
	if err != nil {
		// current_schema() is NULL when nothing on the search_path exists.
		return nil, fmt.Errorf("read the current schema: %w", err)
	}
	if !hasTemp {
		return nil, &TempPrivilegeError{Role: role, Database: dbName}
	}
	if strings.HasPrefix(live, "pg_temp") || strings.HasPrefix(live, "pg_toast_temp") {
		return nil, fmt.Errorf("the connection's current schema is %s, a temporary one", live)
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = tx.Rollback(cctx)
	}()

	if _, err := tx.Exec(ctx, `SET LOCAL search_path = pg_temp`); err != nil {
		return nil, fmt.Errorf("set search_path: %w", err)
	}
	// The simple protocol: the Up section is several statements.
	if _, err := conn.PgConn().Exec(ctx, up).ReadAll(); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42501" {
			// Raced a revoke, or a TEMP check the privilege function missed.
			return nil, &TempPrivilegeError{Role: role, Database: dbName}
		}
		return nil, fmt.Errorf("build the expected schema: %w", err)
	}

	objs, err := readObjects(ctx, tx, live, liveQ)
	if err != nil {
		return nil, err
	}
	if err := tx.Rollback(ctx); err != nil {
		return nil, fmt.Errorf("rollback: %w", err)
	}
	return diffObjects(objs), nil
}

func randomSuffix() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("random suffix: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// catalogQuery reads both schemas at once: the live one (named by $1) and this
// session's temporary one. One statement is one snapshot, so the two sides
// cannot disagree about a moment.
//
// Tables are ordinary and partitioned ones that no extension owns, and carry
// their persistence: the baseline is built in a temporary schema, where
// relpersistence is 't', so a temporary table stands for the permanent one the
// baseline describes and only UNLOGGED is told apart. Columns are by name,
// never attnum, so column order is not compared; a column is its type, its
// collation (only when it is not the type's own, so a column that names the
// default collation is the expected column), nullability, default, generation
// expression and identity. An index is its definition, and INVALID when
// indisvalid is false, which is what a failed CREATE INDEX CONCURRENTLY leaves. Constraints are
// p, u, f, c and x: not n. Nullability comes from attnotnull, one source, not a
// second one in pg_constraint (PG 18 and later list NOT NULL there; PG 17 did
// not). An index that backs a p, u or x constraint is that constraint, and is
// not reported a second time.
// goose's table is excluded.
const catalogQuery = `
WITH rels AS (
	SELECT c.oid, c.relname, n.nspname, c.relpersistence::text AS persistence,
	       CASE WHEN n.oid = pg_my_temp_schema() THEN 'expected' ELSE 'live' END AS side
	FROM pg_class c
	JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE c.relkind IN ('r', 'p')
	  AND (n.oid = pg_my_temp_schema() OR n.nspname = $1::text)
	  AND c.relname <> '` + gooseTable + `'
	  AND NOT EXISTS (SELECT 1 FROM pg_depend d
	                  WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')
)
SELECT side, 'table' AS kind, relname::text AS tbl, ''::text AS name,
       CASE persistence WHEN 'u' THEN 'UNLOGGED' ELSE 'LOGGED' END AS def,
       nspname::text AS nsp, quote_ident(relname) AS qtbl, ''::text AS qname
FROM rels
UNION ALL
SELECT r.side, 'column', r.relname::text, a.attname::text,
       format_type(a.atttypid, a.atttypmod)
         || CASE WHEN co.oid IS NULL THEN ''
                 ELSE ' COLLATE ' || quote_ident(cn.nspname) || '.' || quote_ident(co.collname) END
         || CASE WHEN a.attnotnull THEN ' NOT NULL' ELSE ' NULL' END
         || ' DEFAULT ' || CASE WHEN a.attgenerated::text <> '' THEN '(none)'
                                ELSE coalesce(pg_get_expr(d.adbin, d.adrelid), '(none)') END
         || CASE a.attgenerated::text
                 WHEN 's' THEN ' GENERATED ALWAYS AS (' || pg_get_expr(d.adbin, d.adrelid) || ') STORED'
                 WHEN 'v' THEN ' GENERATED ALWAYS AS (' || pg_get_expr(d.adbin, d.adrelid) || ') VIRTUAL'
                 ELSE '' END
         || CASE a.attidentity::text
                 WHEN 'a' THEN ' GENERATED ALWAYS AS IDENTITY'
                 WHEN 'd' THEN ' GENERATED BY DEFAULT AS IDENTITY'
                 ELSE '' END,
       r.nspname::text, quote_ident(r.relname), quote_ident(a.attname)
FROM rels r
JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum > 0 AND NOT a.attisdropped
JOIN pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
LEFT JOIN pg_collation co ON co.oid = a.attcollation AND a.attcollation <> t.typcollation
LEFT JOIN pg_namespace cn ON cn.oid = co.collnamespace
UNION ALL
SELECT r.side, 'constraint', r.relname::text, k.conname::text,
       pg_get_constraintdef(k.oid), r.nspname::text, quote_ident(r.relname), quote_ident(k.conname)
FROM rels r
JOIN pg_constraint k ON k.conrelid = r.oid AND k.contype IN ('p', 'u', 'f', 'c', 'x')
UNION ALL
SELECT r.side, 'index', r.relname::text, ic.relname::text,
       pg_get_indexdef(i.indexrelid) || CASE WHEN i.indisvalid THEN '' ELSE ' INVALID' END,
       r.nspname::text, quote_ident(r.relname), quote_ident(ic.relname)
FROM rels r
JOIN pg_index i ON i.indrelid = r.oid
JOIN pg_class ic ON ic.oid = i.indexrelid
WHERE NOT EXISTS (SELECT 1 FROM pg_constraint k
                  WHERE k.conindid = i.indexrelid AND k.conrelid = i.indrelid
                    AND k.contype IN ('p', 'u', 'x'))
  AND NOT EXISTS (SELECT 1 FROM pg_depend d
                  WHERE d.classid = 'pg_class'::regclass AND d.objid = i.indexrelid AND d.deptype = 'e')`

// object is one row of the catalog query, keyed by (kind, table, name).
type object struct {
	side, kind, table, name, def string
	nsp, qtable, qname           string
}

type objectKey struct{ kind, table, name string }

func (o object) key() objectKey { return objectKey{o.kind, o.table, o.name} }

type objects struct {
	expected, live map[objectKey]object
	// liveQ is the live schema as Postgres renders it in a definition and as it
	// must be written in a statement: quote_ident's answer, not Go's guess.
	liveQ string
	// The temporary schema's name, as the catalogs spell it (pg_temp_<n>).
	tempSchemas map[string]bool
}

func readObjects(ctx context.Context, tx pgx.Tx, live, liveQ string) (objects, error) {
	rows, err := tx.Query(ctx, catalogQuery, live)
	if err != nil {
		return objects{}, fmt.Errorf("read the catalog: %w", err)
	}
	defer rows.Close()

	out := objects{
		expected:    map[objectKey]object{},
		live:        map[objectKey]object{},
		liveQ:       liveQ,
		tempSchemas: map[string]bool{},
	}
	for rows.Next() {
		var o object
		if err := rows.Scan(&o.side, &o.kind, &o.table, &o.name, &o.def, &o.nsp, &o.qtable, &o.qname); err != nil {
			return objects{}, fmt.Errorf("scan the catalog: %w", err)
		}
		if o.side == "expected" {
			out.tempSchemas[o.nsp] = true
			out.expected[o.key()] = o
		} else {
			out.live[o.key()] = o
		}
	}
	if err := rows.Err(); err != nil {
		return objects{}, fmt.Errorf("read the catalog: %w", err)
	}
	if len(out.expected) == 0 {
		return objects{}, errors.New("the expected schema came out empty: the embedded migration built nothing")
	}
	return out, nil
}

// diffObjects classifies every difference. The children of a missing or
// unexpected table are not listed apart from it: the table is the finding.
func diffObjects(objs objects) []Difference {
	norm := newNormaliser(objs.liveQ, objs.tempSchemas)

	missingTables := map[string]bool{}
	unexpectedTables := map[string]bool{}
	for k := range objs.expected {
		if k.kind == KindTable {
			if _, ok := objs.live[k]; !ok {
				missingTables[k.table] = true
			}
		}
	}
	for k := range objs.live {
		if k.kind == KindTable {
			if _, ok := objs.expected[k]; !ok {
				unexpectedTables[k.table] = true
			}
		}
	}

	var diffs []Difference
	for k, want := range objs.expected {
		if k.kind != KindTable && missingTables[k.table] {
			continue
		}
		got, ok := objs.live[k]
		switch {
		case !ok:
			diffs = append(diffs, Difference{Class: Missing, Kind: k.kind, Table: oneLine(k.table), Name: oneLine(k.name)})
		case norm(k.kind, want.def) != norm(k.kind, got.def):
			diffs = append(diffs, Difference{Class: Changed, Kind: k.kind, Table: oneLine(k.table), Name: oneLine(k.name)})
		}
	}
	for k, got := range objs.live {
		if k.kind != KindTable && unexpectedTables[k.table] {
			continue
		}
		if _, ok := objs.expected[k]; ok {
			continue
		}
		diffs = append(diffs, Difference{
			Class: Unexpected, Kind: k.kind, Table: oneLine(k.table), Name: oneLine(k.name),
			Drop: oneLine(dropFor(got, objs.liveQ)),
		})
	}

	kindRank := map[string]int{KindTable: 0, KindColumn: 1, KindConstraint: 2, KindIndex: 3}
	classRank := map[DiffClass]int{Missing: 0, Changed: 1, Unexpected: 2}
	sort.Slice(diffs, func(i, j int) bool {
		a, b := diffs[i], diffs[j]
		if classRank[a.Class] != classRank[b.Class] {
			return classRank[a.Class] < classRank[b.Class]
		}
		if a.Table != b.Table {
			return a.Table < b.Table
		}
		if kindRank[a.Kind] != kindRank[b.Kind] {
			return kindRank[a.Kind] < kindRank[b.Kind]
		}
		return a.Name < b.Name
	})
	return diffs
}

// dropFor is the statement that removes an unexpected object. Identifiers come
// quoted from the database, never assembled from a raw name.
func dropFor(o object, schema string) string {
	switch o.kind {
	case KindTable:
		return fmt.Sprintf("DROP TABLE %s.%s", schema, o.qtable)
	case KindColumn:
		return fmt.Sprintf("ALTER TABLE %s.%s DROP COLUMN %s", schema, o.qtable, o.qname)
	case KindConstraint:
		return fmt.Sprintf("ALTER TABLE %s.%s DROP CONSTRAINT %s", schema, o.qtable, o.qname)
	default:
		return fmt.Sprintf("DROP INDEX %s.%s", schema, o.qname)
	}
}

// oneLine keeps a name from breaking the refusal's single line: a quoted
// identifier may legally hold a newline or a control character.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

var (
	// reloptions of an index (and of the index behind a p, u or x constraint):
	// `... (cols) WITH (fillfactor='70') WHERE (...)`. Storage parameters are
	// not compared. Option values hold no parentheses.
	storageParams = regexp.MustCompile(`\) WITH \([^()]*\)`)
	// An index (or constraint) in a non-default tablespace. Not compared.
	tablespace = regexp.MustCompile(` (USING INDEX )?TABLESPACE (?:"(?:[^"]|"")*"|[^\s"]+)`)
	// pg_temp_<n>, whatever backend number this session got, and plain pg_temp:
	// pg_get_indexdef renders the temporary schema by the alias.
	tempSchema = regexp.MustCompile(`\bpg_temp(?:_[0-9]+)?\.`)
)

// newNormaliser returns the function that makes a rendered definition
// comparable across the two schemas: it strips `public.`, the target schema
// and the temporary schema (qualified or not depending on search_path at
// rendering time, which differs between the two sides), and the parts of an
// index or constraint that are storage rather than shape.
func newNormaliser(liveQ string, tempSchemas map[string]bool) func(kind, def string) string {
	// Each is how a rendering spells the schema: liveQ is quote_ident's own
	// answer, and public and pg_temp_<n> never need quoting. Preceded by
	// something that is not part of a longer identifier.
	forms := []string{"public", liveQ}
	for s := range tempSchemas {
		forms = append(forms, s)
	}
	var res []*regexp.Regexp
	for _, form := range forms {
		res = append(res, regexp.MustCompile(`(^|[^A-Za-z0-9_$."])`+regexp.QuoteMeta(form)+`\.`))
	}
	return func(kind, def string) string {
		for _, re := range res {
			def = re.ReplaceAllString(def, "$1")
		}
		def = tempSchema.ReplaceAllString(def, "")
		if kind == KindConstraint || kind == KindIndex {
			def = storageParams.ReplaceAllString(def, ")")
			def = tablespace.ReplaceAllString(def, "")
		}
		return def
	}
}
