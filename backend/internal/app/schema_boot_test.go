package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// captureLog routes slog to a buffer for one test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

// bootConfig is a migrating boot's configuration over the database at dbPath: that file
// and a backup directory of its own, which a migrating boot requires.
func bootConfig(t *testing.T, dbPath string) config.Config {
	t.Helper()
	return config.Config{AutoMigrate: true, DatabasePath: dbPath, BackupDir: t.TempDir(), Version: "v-test"}
}

func tableExists(t *testing.T, d *testutil.IsolatedDB, name string) bool {
	t.Helper()
	var n int
	if err := d.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?1`, name).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n > 0
}

func TestAutoMigrateOffStillChecksTheSchema(t *testing.T) {
	t.Run("a current database passes, and the warning says it is checked", func(t *testing.T) {
		d := testutil.NewTestDB(t)
		logs := captureLog(t)
		if err := PrepareSchema(context.Background(), config.Config{AutoMigrate: false}, d.DB, time.Now); err != nil {
			t.Fatal(err)
		}
		out := logs.String()
		if strings.Contains(out, "assuming the schema is already current") {
			t.Errorf("the old warning is still there: %s", out)
		}
		for _, frag := range []string{"level=WARN", "AFLOAT_AUTO_MIGRATE is off", "schema is still checked", "schema matches"} {
			if !strings.Contains(out, frag) {
				t.Errorf("log lacks %q: %s", frag, out)
			}
		}
	})

	t.Run("a stale database is refused, and nothing is migrated", func(t *testing.T) {
		d := testutil.NewTestDB(t)
		if _, err := d.DB.Exec(`DROP INDEX users_email_idx`); err != nil {
			t.Fatal(err)
		}
		captureLog(t)
		err := PrepareSchema(context.Background(), config.Config{AutoMigrate: false}, d.DB, time.Now)
		var mm *sqlite.MismatchError
		if !errors.As(err, &mm) {
			t.Fatalf("got %v, want the schema refusal", err)
		}
	})

	t.Run("an empty database is refused, not migrated", func(t *testing.T) {
		d := testutil.NewEmptyDB(t)
		captureLog(t)
		err := PrepareSchema(context.Background(), config.Config{AutoMigrate: false}, d.DB, time.Now)
		var mm *sqlite.MismatchError
		if !errors.As(err, &mm) {
			t.Fatalf("got %v, want the schema refusal", err)
		}
		if tableExists(t, d, "households") {
			t.Error("AFLOAT_AUTO_MIGRATE=false migrated")
		}
	})
}

func TestAutoMigrateOnMigratesThenChecks(t *testing.T) {
	t.Run("an empty database is migrated and passes", func(t *testing.T) {
		d := testutil.NewEmptyDB(t)
		captureLog(t)
		if err := PrepareSchema(context.Background(), bootConfig(t, d.Path), d.DB, time.Now); err != nil {
			t.Fatal(err)
		}
		if !tableExists(t, d, "households") {
			t.Error("AFLOAT_AUTO_MIGRATE=true did not migrate")
		}
	})

	// The case the check exists for: goose says version 1 is applied and skips
	// it, and the database is on the old schema.
	t.Run("a database on an older baseline is refused although goose says current", func(t *testing.T) {
		d := testutil.NewTestDB(t)
		if _, err := d.DB.Exec(`DROP INDEX expenses_household_live_idx`); err != nil {
			t.Fatal(err)
		}
		captureLog(t)
		err := PrepareSchema(context.Background(), bootConfig(t, d.Path), d.DB, time.Now)
		var mm *sqlite.MismatchError
		if !errors.As(err, &mm) {
			t.Fatalf("got %v, want the schema refusal", err)
		}
		if !strings.Contains(err.Error(), "expenses_household_live_idx") {
			t.Errorf("the refusal does not name the index: %v", err)
		}
	})
}
