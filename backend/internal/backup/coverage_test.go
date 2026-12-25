package backup

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/testutil"
)

// The schema-coverage test (ADR 0007, G6): it fails the build when a table of the
// baseline is neither in the Backup nor on the named exclusion list, so a table
// added later cannot be left out of a Backup silently; and, one level down, when
// a column of a backed-up table has no place in the file, which would be a value
// a Restore could never give back.

// inBackup maps each backed-up table to the Go type of its rows in the file.
var inBackup = map[string]reflect.Type{
	"households":      reflect.TypeFor[Household](),
	"users":           reflect.TypeFor[User](),
	"pockets":         reflect.TypeFor[Pocket](),
	"categories":      reflect.TypeFor[Category](),
	"budgets":         reflect.TypeFor[Budget](),
	"monthly_budgets": reflect.TypeFor[MonthlyBudget](),
	"allocations":     reflect.TypeFor[Allocation](),
	"expenses":        reflect.TypeFor[Expense](),
}

// notInBackup is the exclusion list: instance-local auth state (BOOTSTRAP.md §4)
// and a User's mail settings and marks (ADR 0009, M1: instance-local, not auth
// state): never a Household's data and never in a Backup (backup-format.md).
var notInBackup = []string{"credentials", "sessions", "invitations", "onboarding_handshakes", "login_attempts", "mail_settings"}

// notAColumn are columns a row does not carry in the file because the envelope
// does: a Household's own id is household_id, and every other table's
// household_id is the envelope's too (a Restore takes it from the session).
func notAColumn(table, column string) bool {
	if table == "households" {
		return column == "id"
	}
	return column == "household_id"
}

// uncovered is every table that is neither backed up nor excluded.
func uncovered(tables []string) []string {
	var out []string
	for _, table := range tables {
		if _, ok := inBackup[table]; ok || slices.Contains(notInBackup, table) {
			continue
		}
		out = append(out, table)
	}
	return out
}

func tablesOf(t *testing.T, tdb *testutil.TestDB) []string {
	t.Helper()
	rows, err := tdb.DB.QueryContext(context.Background(), `
		SELECT name FROM sqlite_schema
		WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name <> 'goose_db_version'
		ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return tables
}

func TestEveryTableIsInTheBackupOrOnTheExclusionList(t *testing.T) {
	tdb := testutil.NewTestDB(t)
	tables := tablesOf(t, tdb)
	// A test that found no tables would pass by not looking.
	for _, want := range []string{"households", "expenses", "credentials", "login_attempts"} {
		if !slices.Contains(tables, want) {
			t.Fatalf("the catalogue lists %v, which lacks %s: the coverage test is not looking at the baseline", tables, want)
		}
	}
	if gap := uncovered(tables); len(gap) != 0 {
		t.Fatalf("the baseline has table(s) %v that are neither in the Backup nor on the exclusion list: add them to the format (and the golden), or name them as instance-local auth state", gap)
	}
	for _, table := range notInBackup {
		if _, both := inBackup[table]; both {
			t.Errorf("%s is both in the Backup and excluded", table)
		}
		if !slices.Contains(tables, table) {
			t.Errorf("the exclusion list names %s, which the baseline no longer has", table)
		}
	}
	for table := range inBackup {
		if !slices.Contains(tables, table) {
			t.Errorf("the Backup names %s, which the baseline no longer has", table)
		}
	}
}

// The check itself fails on a table that is not covered.
func TestTheCoverageCheckFailsOnAnUncoveredTable(t *testing.T) {
	tdb := testutil.NewTestDB(t)
	if _, err := tdb.DB.ExecContext(context.Background(), `CREATE TABLE recurring_expenses (id TEXT PRIMARY KEY) STRICT`); err != nil {
		t.Fatal(err)
	}
	gap := uncovered(tablesOf(t, tdb))
	if len(gap) != 1 || gap[0] != "recurring_expenses" {
		t.Fatalf("uncovered = %v, want [recurring_expenses]", gap)
	}
}

// Every column of a backed-up table has a key in the file: nothing the schema
// holds is dropped by a Backup.
func TestEveryColumnOfABackedUpTableIsInTheFile(t *testing.T) {
	tdb := testutil.NewTestDB(t)
	for table, rowType := range inBackup {
		keys := map[string]bool{}
		for i := range rowType.NumField() {
			key, _, _ := strings.Cut(rowType.Field(i).Tag.Get("json"), ",")
			keys[key] = true
		}
		rows, err := tdb.DB.QueryContext(context.Background(), `SELECT name FROM pragma_table_info(?1)`, table)
		if err != nil {
			t.Fatal(err)
		}
		columns := map[string]bool{}
		for rows.Next() {
			var column string
			if err := rows.Scan(&column); err != nil {
				t.Fatal(err)
			}
			columns[column] = true
			if !notAColumn(table, column) && !keys[column] {
				t.Errorf("%s.%s is a column of the baseline with no key in the Backup: a Restore could never give it back", table, column)
			}
		}
		_ = rows.Close()
		if len(columns) == 0 {
			t.Fatalf("%s has no columns: the test would pass by not looking", table)
		}
		for key := range keys {
			if !columns[key] {
				t.Errorf("the Backup has %s.%s, which is no column of the baseline", table, key)
			}
		}
	}
}
