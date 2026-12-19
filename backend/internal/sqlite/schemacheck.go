package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/kerti/afloat/backend/internal/migrations"
)

// The boot-time schema check (docs/adr/go/0005, rebuilt for SQLite by
// docs/adr/go/0006; BOOTSTRAP.md section 7.1).
//
// goose records version numbers and nothing else, so a database that applied an
// older baseline reports itself current while holding the old schema. The check
// builds the schema the embedded baseline creates in an in-memory database on
// the same driver, reads it and the live file's through the same query, and
// compares.
//
// What is compared is the text SQLite stores for each object (sqlite_schema's
// sql column), with comments dropped and whitespace collapsed, and not the
// structured pragmas (table_xinfo, index_list, foreign_key_list). The stored
// text is the whole definition: STRICT, every CHECK and its name, every
// default, the composite foreign keys, a partial index's predicate. The pragmas
// would have to be taught each of those one at a time, and a check that does not
// know a thing cannot see it change. Both sides are built from one file by one
// driver, so their text is identical but for comments, which SQLite keeps inside
// a CREATE statement. The cost is that a change of spelling that changes no
// meaning is a difference, which below v1.0 is the right answer: the baseline is
// edited in place, and a database built from another spelling was not built from
// this file.

// baselineFile is the one migration there is below v1.0 (BOOTSTRAP.md section
// 7.1). v1.0 builds the expected schema from every Up section instead.
const baselineFile = "00001_baseline.sql"

// gooseTable is goose's own ledger: not part of the schema the baseline
// describes, and never compared.
const gooseTable = "goose_db_version"

// schemaCheckTimeout bounds the whole check, so a file that hangs cannot hang
// the boot. A var so a test can shorten it.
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

// Kinds of object the comparison knows: what sqlite_schema calls a table and an
// index. A baseline that creates anything else (a view, a trigger, a virtual
// table) fails a test (the migrations guard), so the comparison learns a kind
// before a release can ship using it.
const (
	KindTable = "table"
	KindIndex = "index"
)

// Difference is one object that differs. Everything in it is a schema fact: a
// kind and a name, never a definition's text and never a row.
type Difference struct {
	Class DiffClass
	Kind  string
	Name  string
}

// String is the one-clause form the refusal line uses.
func (d Difference) String() string {
	return fmt.Sprintf("%s %s %s", d.Class, d.Kind, d.Name)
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
		"Operators: see SELF-HOSTING.md, Upgrading. Developers: delete the database file and its -wal and -shm files",
		n, noun, list)
}

// CheckSchema refuses, with a *MismatchError, when the schema of db differs
// from the one the embedded baseline creates, and with another error when the
// check could not run. A nil return means the two match. It runs whatever
// AFLOAT_AUTO_MIGRATE says, and writes nothing to db.
func CheckSchema(ctx context.Context, db *sql.DB) error {
	up, err := baselineUp()
	if err != nil {
		return fmt.Errorf("schema check: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, schemaCheckTimeout)
	defer cancel()

	want, err := expectedSchema(ctx, up)
	if err != nil {
		return checkErr(ctx, err)
	}
	got, err := readSchema(ctx, db)
	if err != nil {
		return checkErr(ctx, err)
	}
	if diffs := compareSchemas(want, got); len(diffs) > 0 {
		return &MismatchError{Diffs: diffs}
	}
	return nil
}

func checkErr(ctx context.Context, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("schema check did not finish within %s: is the database answering? (%v)", schemaCheckTimeout, err)
	}
	return fmt.Errorf("schema check: %w", err)
}

func baselineUp() (string, error) {
	b, err := fs.ReadFile(migrations.FS, baselineFile)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", baselineFile, err)
	}
	return UpSection(string(b))
}

var gooseDown = regexp.MustCompile(`(?m)^[ \t]*--[ \t]*\+goose[ \t]+Down\b`)

// UpSection is the text of a goose migration before its `-- +goose Down` line.
// It is run as plain statements, so it must be plain: a
// `-- +goose StatementBegin` block would need goose's own parser, and the
// baseline has none (a test asserts that).
func UpSection(migration string) (string, error) {
	loc := gooseDown.FindStringIndex(migration)
	if loc == nil {
		return "", errors.New("no `-- +goose Down` line to cut the Up section at")
	}
	return migration[:loc[0]], nil
}

// object is one row of sqlite_schema that the comparison reads.
type object struct {
	Kind, Name, Table, SQL string
}

func (o object) key() string { return o.Kind + " " + o.Name }

// expectedSchema builds the Up section in a private in-memory database and
// reads it back. One connection, so ":memory:" is one database.
func expectedSchema(ctx context.Context, up string) ([]object, error) {
	dsn, err := DSN(":memory:")
	if err != nil {
		return nil, err
	}
	mem, err := sql.Open(driverName, dsn)
	if err != nil {
		return nil, fmt.Errorf("build the expected schema: %w", err)
	}
	defer func() { _ = mem.Close() }()
	mem.SetMaxOpenConns(1)
	if _, err := mem.ExecContext(ctx, up); err != nil {
		return nil, fmt.Errorf("build the expected schema: %w", err)
	}
	objs, err := readSchema(ctx, mem)
	if err != nil {
		return nil, err
	}
	if len(objs) == 0 {
		return nil, errors.New("the expected schema came out empty: the embedded migration built nothing")
	}
	return objs, nil
}

// readSchema returns the objects of db minus SQLite's own (sqlite_*, and an
// autoindex, whose sql is NULL because the table's text already says it) and
// goose's table, with their text normalised.
func readSchema(ctx context.Context, db *sql.DB) ([]object, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT type, name, tbl_name, sql FROM sqlite_schema
		  WHERE sql IS NOT NULL
		    AND name NOT LIKE 'sqlite\_%' ESCAPE '\'
		    AND name <> ? AND tbl_name <> ?
		  ORDER BY type, name`, gooseTable, gooseTable)
	if err != nil {
		return nil, fmt.Errorf("read the database schema: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []object
	for rows.Next() {
		var o object
		if err := rows.Scan(&o.Kind, &o.Name, &o.Table, &o.SQL); err != nil {
			return nil, fmt.Errorf("read the database schema: %w", err)
		}
		o.SQL = normalizeDDL(o.SQL)
		out = append(out, o)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read the database schema: %w", err)
	}
	return out, nil
}

// compareSchemas is the set-based comparison: want is what this binary creates,
// got is what the database holds. Objects are keyed by kind and name. The
// indexes of a table that is missing or unexpected are not listed apart from
// it: the table is the finding.
func compareSchemas(want, got []object) []Difference {
	gotBy := make(map[string]object, len(got))
	for _, o := range got {
		gotBy[o.key()] = o
	}
	wantBy := make(map[string]object, len(want))
	for _, o := range want {
		wantBy[o.key()] = o
	}

	missingTables := map[string]bool{}
	unexpectedTables := map[string]bool{}
	for _, w := range want {
		if _, ok := gotBy[w.key()]; !ok && w.Kind == KindTable {
			missingTables[w.Name] = true
		}
	}
	for _, g := range got {
		if _, ok := wantBy[g.key()]; !ok && g.Kind == KindTable {
			unexpectedTables[g.Name] = true
		}
	}

	var diffs []Difference
	for _, w := range want {
		if w.Kind != KindTable && missingTables[w.Table] {
			continue
		}
		g, ok := gotBy[w.key()]
		switch {
		case !ok:
			diffs = append(diffs, Difference{Class: Missing, Kind: w.Kind, Name: oneLine(w.Name)})
		case g.Table != w.Table || g.SQL != w.SQL:
			diffs = append(diffs, Difference{Class: Changed, Kind: w.Kind, Name: oneLine(w.Name)})
		}
	}
	for _, g := range got {
		if _, ok := wantBy[g.key()]; ok {
			continue
		}
		if g.Kind != KindTable && unexpectedTables[g.Table] {
			continue
		}
		diffs = append(diffs, Difference{Class: Unexpected, Kind: g.Kind, Name: oneLine(g.Name)})
	}

	kindRank := map[string]int{KindTable: 0, KindIndex: 1}
	classRank := map[DiffClass]int{Missing: 0, Changed: 1, Unexpected: 2}
	sort.Slice(diffs, func(i, j int) bool {
		a, b := diffs[i], diffs[j]
		if classRank[a.Class] != classRank[b.Class] {
			return classRank[a.Class] < classRank[b.Class]
		}
		if a.Kind != b.Kind {
			return kindRank[a.Kind] < kindRank[b.Kind]
		}
		return a.Name < b.Name
	})
	return diffs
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

// normalizeDDL drops SQL comments (-- to end of line, /* ... */) and collapses
// every whitespace run to one space, trimming the ends. Single-quoted strings
// and double-quoted, backtick and [bracketed] identifiers are copied untouched,
// so a '--' or a double space inside a literal survives.
func normalizeDDL(ddl string) string {
	var b strings.Builder
	b.Grow(len(ddl))
	pendingSpace := false

	emit := func(s string) {
		if pendingSpace && b.Len() > 0 {
			b.WriteByte(' ')
		}
		pendingSpace = false
		b.WriteString(s)
	}

	for i := 0; i < len(ddl); {
		c := ddl[i]
		switch {
		case c == '-' && i+1 < len(ddl) && ddl[i+1] == '-':
			for i < len(ddl) && ddl[i] != '\n' {
				i++
			}
			pendingSpace = true
		case c == '/' && i+1 < len(ddl) && ddl[i+1] == '*':
			end := strings.Index(ddl[i+2:], "*/")
			if end < 0 {
				i = len(ddl)
			} else {
				i += 2 + end + 2
			}
			pendingSpace = true
		case c == '\'' || c == '"' || c == '`' || c == '[':
			closer := c
			if c == '[' {
				closer = ']'
			}
			j := i + 1
			for j < len(ddl) {
				if ddl[j] == closer {
					// A doubled quote is an escaped quote, not the end.
					if closer != ']' && j+1 < len(ddl) && ddl[j+1] == closer {
						j += 2
						continue
					}
					j++
					break
				}
				j++
			}
			emit(ddl[i:j])
			i = j
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			pendingSpace = true
			i++
		default:
			emit(ddl[i : i+1])
			i++
		}
	}
	return b.String()
}
