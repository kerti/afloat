package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/postgres"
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

func tableExists(t *testing.T, d *testutil.IsolatedDB, name string) bool {
	t.Helper()
	var ok bool
	if err := d.Pool.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestAutoMigrateOffStillChecksTheSchema(t *testing.T) {
	t.Run("a current database passes, and the warning says it is checked", func(t *testing.T) {
		d := testutil.NewIsolatedDB(t)
		logs := captureLog(t)
		if err := prepareSchema(context.Background(), config.Config{DatabaseURL: d.DSN, AutoMigrate: false}); err != nil {
			t.Fatal(err)
		}
		out := logs.String()
		if strings.Contains(out, "assuming the schema is already current") {
			t.Errorf("the old warning is still there: %s", out)
		}
		for _, frag := range []string{"level=WARN", "AUTO_MIGRATE is off", "schema is still checked", "schema matches"} {
			if !strings.Contains(out, frag) {
				t.Errorf("log lacks %q: %s", frag, out)
			}
		}
	})

	t.Run("a stale database is refused, and nothing is migrated", func(t *testing.T) {
		d := testutil.NewIsolatedDB(t)
		d.Exec(t, `ALTER TABLE users DROP COLUMN time_zone`)
		captureLog(t)
		err := prepareSchema(context.Background(), config.Config{DatabaseURL: d.DSN, AutoMigrate: false})
		var mm *postgres.MismatchError
		if !errors.As(err, &mm) {
			t.Fatalf("got %v, want the schema refusal", err)
		}
	})

	t.Run("an empty database is refused, not migrated", func(t *testing.T) {
		d := testutil.NewEmptyDB(t)
		captureLog(t)
		err := prepareSchema(context.Background(), config.Config{DatabaseURL: d.DSN, AutoMigrate: false})
		var mm *postgres.MismatchError
		if !errors.As(err, &mm) {
			t.Fatalf("got %v, want the schema refusal", err)
		}
		if tableExists(t, d, "households") {
			t.Error("AUTO_MIGRATE=false migrated")
		}
	})
}

func TestAutoMigrateOnMigratesThenChecks(t *testing.T) {
	t.Run("an empty database is migrated and passes", func(t *testing.T) {
		d := testutil.NewEmptyDB(t)
		captureLog(t)
		if err := prepareSchema(context.Background(), config.Config{DatabaseURL: d.DSN, AutoMigrate: true}); err != nil {
			t.Fatal(err)
		}
		if !tableExists(t, d, "households") {
			t.Error("AUTO_MIGRATE=true did not migrate")
		}
	})

	// The case the check exists for: goose says version 1 is applied and skips
	// it, and the database is on the old schema.
	t.Run("a database on an older baseline is refused although goose says current", func(t *testing.T) {
		d := testutil.NewIsolatedDB(t)
		d.Exec(t, `ALTER TABLE expenses DROP COLUMN ownership`)
		captureLog(t)
		err := prepareSchema(context.Background(), config.Config{DatabaseURL: d.DSN, AutoMigrate: true})
		var mm *postgres.MismatchError
		if !errors.As(err, &mm) {
			t.Fatalf("got %v, want the schema refusal", err)
		}
		if !strings.Contains(err.Error(), "ownership") {
			t.Errorf("the refusal does not name the column: %v", err)
		}
	})
}
