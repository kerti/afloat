package testutil

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kerti/afloat/backend/internal/postgres"
)

// IsolatedDB is a database of its own, created for one test and dropped after
// it. NewTestDB's TRUNCATE isolation (docs/adr/go/0004) cannot serve a test
// that alters the schema: a damaged schema would be there for the next test.
// It lives in the shared container, so it costs a CREATE DATABASE and not a
// container start.
type IsolatedDB struct {
	// Name is the database's generated name.
	Name string
	// DSN connects to it as the container's superuser.
	DSN string
	// Pool is open on it as that superuser, and closed before the drop.
	Pool *pgxpool.Pool
}

// NewIsolatedDB returns a migrated database of its own: the schema the binary
// creates, no rows. A missing docker skips the test, or fails it under
// AFLOAT_REQUIRE_TEST_DB=1, as NewTestDB does.
func NewIsolatedDB(t *testing.T) *IsolatedDB {
	t.Helper()
	d := NewEmptyDB(t)
	if err := postgres.Migrate(context.Background(), d.DSN); err != nil {
		t.Fatalf("testutil: migrate %s: %v", d.Name, err)
	}
	return d
}

// NewEmptyDB returns a database of its own with nothing in it.
func NewEmptyDB(t *testing.T) *IsolatedDB {
	t.Helper()
	ctx := context.Background()

	once.Do(func() { sharedDB, sharedErr = startShared() })
	if sharedErr != nil {
		if os.Getenv("AFLOAT_REQUIRE_TEST_DB") == "1" {
			t.Fatalf("testutil: no test database, and AFLOAT_REQUIRE_TEST_DB=1 (%v)", sharedErr)
		}
		t.Skipf("testutil: no test database (%v)", sharedErr)
	}

	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("testutil: random name: %v", err)
	}
	name := "afloat_t_" + hex.EncodeToString(b)

	if _, err := sharedDB.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("testutil: create database %s: %v", name, err)
	}
	d := &IsolatedDB{Name: name, DSN: withDatabase(t, sharedDSN, name)}

	pool, err := pgxpool.New(ctx, d.DSN)
	if err != nil {
		t.Fatalf("testutil: open %s: %v", name, err)
	}
	d.Pool = pool

	t.Cleanup(func() {
		pool.Close()
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		// FORCE: a test that failed mid-way may leave a connection behind.
		if _, err := sharedDB.Exec(cctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Errorf("testutil: drop database %s: %v", name, err)
		}
	})
	return d
}

// DSNFor is the DSN of this database as another role.
func (d *IsolatedDB) DSNFor(t *testing.T, user, password string) string {
	t.Helper()
	return dsnFor(t, d.DSN, user, password, d.Name)
}

// Exec runs statements as the superuser and fails the test on an error.
func (d *IsolatedDB) Exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := d.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("testutil: %s\n-> %v", strings.TrimSpace(sql), err)
	}
}

// ExecAdmin runs a cluster-level statement (CREATE ROLE and the like) on the
// shared container's own database, outside this one.
func (d *IsolatedDB) ExecAdmin(t *testing.T, sql string) {
	t.Helper()
	if _, err := sharedDB.Exec(context.Background(), sql); err != nil {
		t.Fatalf("testutil: %s\n-> %v", strings.TrimSpace(sql), err)
	}
}

func withDatabase(t *testing.T, dsn, name string) string {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("testutil: parse DSN: %v", err)
	}
	return dsnFor(t, dsn, cfg.User, cfg.Password, name)
}

// dsnFor rebuilds a DSN at the same host and port with another role and
// database. The container's passwords are plain words, so nothing is escaped.
func dsnFor(t *testing.T, dsn, user, password, database string) string {
	t.Helper()
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("testutil: parse DSN: %v", err)
	}
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable", user, password, cfg.Host, cfg.Port, database)
}
