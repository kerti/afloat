package sqlite_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

func mismatch(t *testing.T, err error) *sqlite.MismatchError {
	t.Helper()
	var mm *sqlite.MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("got %v, want a *MismatchError", err)
	}
	return mm
}

func hasDiff(mm *sqlite.MismatchError, class sqlite.DiffClass, kind, name string) bool {
	for _, d := range mm.Diffs {
		if d.Class == class && d.Kind == kind && d.Name == name {
			return true
		}
	}
	return false
}

func TestTheSchemaCheckPassesAFreshlyMigratedFile(t *testing.T) {
	db, _ := openTemp(t)
	if err := sqlite.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.CheckSchema(context.Background(), db); err != nil {
		t.Fatalf("a fresh file refused: %v", err)
	}
	// Migrating again changes nothing, and the check still passes: boot runs
	// both every time.
	if err := sqlite.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	if err := sqlite.CheckSchema(context.Background(), db); err != nil {
		t.Fatalf("a twice-migrated file refused: %v", err)
	}
}

func TestTheSchemaCheckRefusesAStaleFile(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name  string
		stmt  string
		class sqlite.DiffClass
		kind  string
		obj   string
	}{
		{"a missing index", `DROP INDEX expenses_household_live_idx`, sqlite.Missing, sqlite.KindIndex, "expenses_household_live_idx"},
		{"a missing table", `DROP TABLE login_attempts`, sqlite.Missing, sqlite.KindTable, "login_attempts"},
		{"an index defined differently", `DROP INDEX users_email_idx; CREATE UNIQUE INDEX users_email_idx ON users (email) WHERE deleted_at IS NULL`, sqlite.Changed, sqlite.KindIndex, "users_email_idx"},
		{"an index that lost its predicate", `DROP INDEX users_household_id_idx; CREATE INDEX users_household_id_idx ON users (household_id)`, sqlite.Changed, sqlite.KindIndex, "users_household_id_idx"},
		{"a table with another column", `ALTER TABLE sessions ADD COLUMN extra TEXT`, sqlite.Changed, sqlite.KindTable, "sessions"},
		{"an unexpected table", `CREATE TABLE strays (a INTEGER)`, sqlite.Unexpected, sqlite.KindTable, "strays"},
		{"an unexpected index", `CREATE INDEX strays_idx ON users (time_zone)`, sqlite.Unexpected, sqlite.KindIndex, "strays_idx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := openTemp(t)
			if err := sqlite.Migrate(ctx, db); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(ctx, tc.stmt); err != nil {
				t.Fatal(err)
			}
			mm := mismatch(t, sqlite.CheckSchema(ctx, db))
			if !hasDiff(mm, tc.class, tc.kind, tc.obj) {
				t.Errorf("diffs %v lack %s %s %s", mm.Diffs, tc.class, tc.kind, tc.obj)
			}
			if !strings.Contains(mm.Error(), tc.obj) {
				t.Errorf("the refusal does not name %s: %v", tc.obj, mm)
			}
		})
	}
}

// An empty file is the extreme of stale: goose's ledger is absent and so is
// everything it would have made.
func TestTheSchemaCheckRefusesAnEmptyFile(t *testing.T) {
	db, _ := openTemp(t)
	mm := mismatch(t, sqlite.CheckSchema(context.Background(), db))
	if !hasDiff(mm, sqlite.Missing, sqlite.KindTable, "households") {
		t.Errorf("diffs %v lack the missing households table", mm.Diffs)
	}
}

// The refusal is schema facts only: a kind and a name, never a definition's text
// and never a row.
func TestTheRefusalCarriesNoRowAndNoDefinition(t *testing.T) {
	ctx := context.Background()
	db, _ := openTemp(t)
	if err := sqlite.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES ('019212e0-0000-7000-8000-000000000001', 'Secret Household', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `DROP INDEX users_email_idx`); err != nil {
		t.Fatal(err)
	}
	err := sqlite.CheckSchema(ctx, db)
	_ = mismatch(t, err)
	for _, secret := range []string{"Secret Household", "CREATE", "lower(email)"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("the refusal carries %q: %v", secret, err)
		}
	}
}

// The check writes nothing: it reads the live file and builds the expected
// schema in memory.
func TestTheSchemaCheckWritesNothing(t *testing.T) {
	ctx := context.Background()
	db, _ := openTemp(t)
	if err := sqlite.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	version := func() string {
		var v string
		if err := db.QueryRowContext(ctx, `PRAGMA schema_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	var changes string
	read := func() string {
		if err := db.QueryRowContext(ctx, `SELECT total_changes()`).Scan(&changes); err != nil {
			t.Fatal(err)
		}
		return changes
	}
	before, beforeChanges := version(), read()
	if err := sqlite.CheckSchema(ctx, db); err != nil {
		t.Fatal(err)
	}
	if after := version(); after != before {
		t.Errorf("schema_version %s -> %s: the check changed the schema", before, after)
	}
	if after := read(); after != beforeChanges {
		t.Errorf("total_changes %s -> %s: the check wrote", beforeChanges, after)
	}
}

func TestUpSectionCutsAtTheDownLine(t *testing.T) {
	up, err := sqlite.UpSection("CREATE TABLE a (x);\n-- +goose Down\nDROP TABLE a;\n")
	if err != nil || strings.Contains(up, "DROP") || !strings.Contains(up, "CREATE TABLE a") {
		t.Errorf("UpSection = %q, %v", up, err)
	}
	if _, err := sqlite.UpSection("CREATE TABLE a (x);"); err == nil {
		t.Error("a migration with no Down line was cut anyway")
	}
}
