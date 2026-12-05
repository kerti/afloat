package postgres_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/migrations"
	"github.com/kerti/afloat/backend/internal/postgres"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The boot-time schema check (docs/adr/go/0005). Every test gets a database of
// its own (testutil.NewIsolatedDB): these tests damage the schema, and the
// shared container's TRUNCATE isolation would hand the damage to the next one.

func check(d *testutil.IsolatedDB) error {
	return postgres.CheckSchema(context.Background(), d.DSN)
}

// diffs asserts err is a refusal and returns what it names.
func diffs(t *testing.T, err error) []postgres.Difference {
	t.Helper()
	var mm *postgres.MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("got %v (%T), want a *MismatchError", err, err)
	}
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("the refusal is not one line: %q", err.Error())
	}
	return mm.Diffs
}

func TestRunsOnTheRequestedPostgres(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	var major int
	if err := d.Pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int / 10000`).Scan(&major); err != nil {
		t.Fatal(err)
	}
	t.Logf("running on PostgreSQL %d", major)
	m := regexp.MustCompile(`^postgres:(\d+)`).FindStringSubmatch(os.Getenv(testutil.ImageEnv))
	if m == nil {
		return
	}
	if want, _ := strconv.Atoi(m[1]); major != want {
		t.Fatalf("%s asks for PostgreSQL %d, the container is %d: the suite would claim a version it did not run on",
			testutil.ImageEnv, want, major)
	}
}

func TestFreshDatabasePasses(t *testing.T) {
	d := testutil.NewEmptyDB(t)
	if err := postgres.Migrate(context.Background(), d.DSN); err != nil {
		t.Fatal(err)
	}
	if err := check(d); err != nil {
		t.Fatalf("a freshly migrated database was refused: %v", err)
	}
}

func TestUpToDateDatabasePasses(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	// Migrating again, as every boot does, changes nothing.
	if err := postgres.Migrate(context.Background(), d.DSN); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := check(d); err != nil {
			t.Fatalf("an up-to-date database was refused: %v", err)
		}
	}
}

// want is what a refusal must name, and how.
type want struct {
	class       postgres.DiffClass
	kind, table string
	name        string
	drop        string // a substring of the DROP, for Unexpected
}

func TestEachDifferenceRefusesAndIsNamed(t *testing.T) {
	for _, tc := range []struct {
		name string
		sql  string
		want []want
	}{
		{"a missing column", `ALTER TABLE users DROP COLUMN time_zone`,
			[]want{{class: postgres.Missing, kind: postgres.KindColumn, table: "users", name: "time_zone"}}},
		{"an extra column", `ALTER TABLE users ADD COLUMN nickname text`,
			[]want{{class: postgres.Unexpected, kind: postgres.KindColumn, table: "users", name: "nickname", drop: "DROP COLUMN nickname"}}},
		{"a changed type", `ALTER TABLE users ALTER COLUMN time_zone TYPE varchar(64)`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "users", name: "time_zone"}}},
		{"a changed numeric precision", `ALTER TABLE monthly_budgets ALTER COLUMN monthly_budget TYPE numeric(20,2)`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "monthly_budgets", name: "monthly_budget"}}},
		{"a column made nullable", `ALTER TABLE users ALTER COLUMN time_zone DROP NOT NULL`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "users", name: "time_zone"}}},
		{"a column made NOT NULL", `ALTER TABLE sessions ALTER COLUMN user_agent SET NOT NULL`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "sessions", name: "user_agent"}}},
		{"a changed default", `ALTER TABLE users ALTER COLUMN locale SET DEFAULT 'id-ID'`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "users", name: "locale"}}},
		{"a dropped default", `ALTER TABLE users ALTER COLUMN time_zone DROP DEFAULT`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "users", name: "time_zone"}}},
		{"an added default", `ALTER TABLE sessions ALTER COLUMN user_agent SET DEFAULT 'x'`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "sessions", name: "user_agent"}}},

		{"a changed collation", `ALTER TABLE users ALTER COLUMN time_zone TYPE text COLLATE "C"`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "users", name: "time_zone"}}},
		{"a generated column", `ALTER TABLE sessions DROP COLUMN user_agent;
			ALTER TABLE sessions ADD COLUMN user_agent text GENERATED ALWAYS AS (id || 'x') STORED`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "sessions", name: "user_agent"}}},
		// The default goes with it: an identity column cannot carry one.
		{"an identity column", `ALTER TABLE login_attempts ALTER COLUMN failure_count DROP DEFAULT;
			ALTER TABLE login_attempts ALTER COLUMN failure_count ADD GENERATED BY DEFAULT AS IDENTITY`,
			[]want{{class: postgres.Changed, kind: postgres.KindColumn, table: "login_attempts", name: "failure_count"}}},
		{"an unlogged table", `ALTER TABLE login_attempts SET UNLOGGED`,
			[]want{{class: postgres.Changed, kind: postgres.KindTable, table: "login_attempts"}}},
		{"an invalid index", `UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'sessions_user_id_idx'::regclass`,
			[]want{{class: postgres.Changed, kind: postgres.KindIndex, table: "sessions", name: "sessions_user_id_idx"}}},

		{"a missing primary key", `ALTER TABLE login_attempts DROP CONSTRAINT login_attempts_pkey`,
			[]want{{class: postgres.Missing, kind: postgres.KindConstraint, table: "login_attempts", name: "login_attempts_pkey"}}},
		{"a changed primary key", `ALTER TABLE onboarding_handshakes DROP CONSTRAINT onboarding_handshakes_pkey;
			ALTER TABLE onboarding_handshakes ADD CONSTRAINT onboarding_handshakes_pkey PRIMARY KEY (id, email)`,
			[]want{{class: postgres.Changed, kind: postgres.KindConstraint, table: "onboarding_handshakes", name: "onboarding_handshakes_pkey"}}},
		{"a missing unique constraint", `ALTER TABLE invitations DROP CONSTRAINT invitations_token_hash_key`,
			[]want{{class: postgres.Missing, kind: postgres.KindConstraint, table: "invitations", name: "invitations_token_hash_key"}}},
		{"a changed unique constraint", `ALTER TABLE invitations DROP CONSTRAINT invitations_token_hash_key;
			ALTER TABLE invitations ADD CONSTRAINT invitations_token_hash_key UNIQUE (token_hash, household_id)`,
			[]want{{class: postgres.Changed, kind: postgres.KindConstraint, table: "invitations", name: "invitations_token_hash_key"}}},
		{"a missing foreign key", `ALTER TABLE sessions DROP CONSTRAINT sessions_user_id_fkey`,
			[]want{{class: postgres.Missing, kind: postgres.KindConstraint, table: "sessions", name: "sessions_user_id_fkey"}}},
		{"a changed foreign key", `ALTER TABLE sessions DROP CONSTRAINT sessions_user_id_fkey;
			ALTER TABLE sessions ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES users (id)`,
			[]want{{class: postgres.Changed, kind: postgres.KindConstraint, table: "sessions", name: "sessions_user_id_fkey"}}},
		{"a missing check", `ALTER TABLE users DROP CONSTRAINT users_locale_known`,
			[]want{{class: postgres.Missing, kind: postgres.KindConstraint, table: "users", name: "users_locale_known"}}},
		{"a changed check", `ALTER TABLE users DROP CONSTRAINT users_locale_known;
			ALTER TABLE users ADD CONSTRAINT users_locale_known CHECK (locale IN ('en-GB', 'id-ID', 'fr-FR'))`,
			[]want{{class: postgres.Changed, kind: postgres.KindConstraint, table: "users", name: "users_locale_known"}}},
		{"an extra check", `ALTER TABLE users ADD CONSTRAINT users_email_short CHECK (length(email) < 400)`,
			[]want{{class: postgres.Unexpected, kind: postgres.KindConstraint, table: "users", name: "users_email_short", drop: "DROP CONSTRAINT users_email_short"}}},
		{"an extra exclusion constraint", `ALTER TABLE sessions ADD CONSTRAINT sessions_no_overlap
			EXCLUDE USING gist (tstzrange(created_at, expires_at) WITH &&)`,
			[]want{{class: postgres.Unexpected, kind: postgres.KindConstraint, table: "sessions", name: "sessions_no_overlap", drop: "DROP CONSTRAINT sessions_no_overlap"}}},

		{"a missing index", `DROP INDEX sessions_user_id_idx`,
			[]want{{class: postgres.Missing, kind: postgres.KindIndex, table: "sessions", name: "sessions_user_id_idx"}}},
		{"a missing partial unique index", `DROP INDEX users_email_idx`,
			[]want{{class: postgres.Missing, kind: postgres.KindIndex, table: "users", name: "users_email_idx"}}},
		{"an extra index", `CREATE INDEX users_extra_idx ON users (time_zone)`,
			[]want{{class: postgres.Unexpected, kind: postgres.KindIndex, table: "users", name: "users_extra_idx", drop: "DROP INDEX public.users_extra_idx"}}},
		{"a changed index", `DROP INDEX sessions_expires_at_idx; CREATE INDEX sessions_expires_at_idx ON sessions (expires_at DESC)`,
			[]want{{class: postgres.Changed, kind: postgres.KindIndex, table: "sessions", name: "sessions_expires_at_idx"}}},
		{"a changed index predicate", `DROP INDEX users_email_idx; CREATE UNIQUE INDEX users_email_idx ON users (lower(email))`,
			[]want{{class: postgres.Changed, kind: postgres.KindIndex, table: "users", name: "users_email_idx"}}},

		// A table is one finding: its columns, constraints and indexes are not
		// listed again beside it.
		{"an extra table", `CREATE TABLE operator_notes (id int PRIMARY KEY, body text); CREATE INDEX ON operator_notes (body)`,
			[]want{{class: postgres.Unexpected, kind: postgres.KindTable, table: "operator_notes", drop: "DROP TABLE public.operator_notes"}}},
		{"a missing table", `DROP TABLE allocations`,
			[]want{{class: postgres.Missing, kind: postgres.KindTable, table: "allocations"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testutil.NewIsolatedDB(t)
			d.Exec(t, tc.sql)

			got := diffs(t, check(d))
			for _, w := range tc.want {
				found := false
				for _, g := range got {
					if g.Class == w.class && g.Kind == w.kind && g.Table == w.table && g.Name == w.name {
						found = true
						if !strings.Contains(g.Drop, w.drop) || (w.class == postgres.Unexpected) != (g.Drop != "") {
							t.Errorf("%v: Drop = %q, want it to contain %q (and be set for Unexpected only)", g, g.Drop, w.drop)
						}
					}
				}
				if !found {
					t.Errorf("not named, or named with the wrong class: want %+v in %v", w, got)
				}
			}
			if len(got) != len(tc.want) {
				t.Errorf("got %d differences %v, want exactly %d", len(got), got, len(tc.want))
			}
		})
	}
}

// The refusal says how many, names the first few with their class, and says
// where to go. The names are schema facts; nothing from a row can reach it.
func TestRefusalIsOneLineWithCountClassAndPointer(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	d.Exec(t, `INSERT INTO households (id, household_display_name) VALUES (gen_random_uuid(), 'Secret Household Name')`)
	d.Exec(t, `
		ALTER TABLE users DROP COLUMN time_zone;
		ALTER TABLE users ADD COLUMN nickname text;
		ALTER TABLE users ALTER COLUMN locale SET DEFAULT 'id-ID';
		DROP INDEX sessions_user_id_idx;
		CREATE INDEX extra_one ON sessions (user_agent);
		CREATE INDEX extra_two ON sessions (last_seen_at);
		CREATE TABLE extra_table (id int)`)

	err := check(d)
	diffs(t, err)
	msg := err.Error()
	for _, frag := range []string{
		"7 differences",
		"missing column users.time_zone",
		"changed column users.locale",
		"SELF-HOSTING.md",
		"Upgrading",
		"make db-reset",
		"and 2 more", // five are named, the rest are counted
	} {
		if !strings.Contains(msg, frag) {
			t.Errorf("refusal lacks %q: %s", frag, msg)
		}
	}
	if strings.Contains(msg, "Secret Household Name") {
		t.Errorf("the refusal carries row data: %s", msg)
	}
	if strings.Count(msg, ";") != 5 { // four separators between five named, one before "and 2 more"
		t.Errorf("want five differences named and the rest counted: %s", msg)
	}
}

func TestDifferencesThatAreNotSchemaDoNotRefuse(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"column order", `ALTER TABLE sessions DROP COLUMN user_agent; ALTER TABLE sessions ADD COLUMN user_agent text;
			ALTER TABLE users DROP COLUMN updated_at; ALTER TABLE users ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now()`},
		{"comments", `COMMENT ON TABLE users IS 'a note'; COMMENT ON COLUMN users.email IS 'another';
			COMMENT ON CONSTRAINT users_locale_known ON users IS 'and one more'; COMMENT ON INDEX users_email_idx IS 'last'`},
		{"an index storage parameter", `ALTER INDEX users_household_id_idx SET (fillfactor = 70)`},
		{"a primary key's storage parameter", `ALTER INDEX users_pkey SET (fillfactor = 70);
			ALTER INDEX invitations_token_hash_key SET (fillfactor = 60)`},
		{"a table storage parameter", `ALTER TABLE users SET (fillfactor = 80, autovacuum_enabled = false)`},
		{"statistics targets", `ALTER TABLE users ALTER COLUMN email SET STATISTICS 500`},
		{"rows", `INSERT INTO households (id, household_display_name) VALUES (gen_random_uuid(), 'A Household')`},
		{"another schema's tables", `CREATE SCHEMA tenant_x; CREATE TABLE tenant_x.users (id int)`},
		{"goose's own table", `INSERT INTO goose_db_version (version_id, is_applied) VALUES (99, true)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := testutil.NewIsolatedDB(t)
			d.Exec(t, tc.sql)
			if err := check(d); err != nil {
				t.Fatalf("refused over %s: %v", tc.name, err)
			}
		})
	}
}

// What a failed CREATE INDEX CONCURRENTLY leaves behind: an index that exists,
// carries the expected name, and answers no query.
func TestFailedConcurrentIndexBuildIsAnExtraInvalidIndex(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	d.Exec(t, `INSERT INTO login_attempts (key, failure_count) VALUES ('k', 0)`)
	// Not in a transaction: CONCURRENTLY cannot be. 1/0 fails on the row above.
	if _, err := d.Pool.Exec(context.Background(), `CREATE INDEX CONCURRENTLY login_attempts_div_idx ON login_attempts ((1 / failure_count))`); err == nil {
		t.Fatal("the index build was meant to fail")
	}
	var valid bool
	if err := d.Pool.QueryRow(context.Background(), `SELECT indisvalid FROM pg_index WHERE indexrelid = 'login_attempts_div_idx'::regclass`).Scan(&valid); err != nil || valid {
		t.Fatalf("setup: want an invalid index left behind, got valid=%v err=%v", valid, err)
	}
	got := diffs(t, check(d))
	if len(got) != 1 || got[0].Kind != postgres.KindIndex || got[0].Class != postgres.Unexpected || got[0].Name != "login_attempts_div_idx" {
		t.Fatalf("got %v, want the one extra index", got)
	}
}

// PostgreSQL 18 only: a virtual generated column.
func TestVirtualGeneratedColumnRefuses(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	var ver int
	if err := d.Pool.QueryRow(context.Background(), `SELECT current_setting('server_version_num')::int`).Scan(&ver); err != nil {
		t.Fatal(err)
	}
	if ver < 180000 {
		t.Skip("virtual generated columns arrived in PostgreSQL 18")
	}
	d.Exec(t, `ALTER TABLE sessions DROP COLUMN user_agent;
		ALTER TABLE sessions ADD COLUMN user_agent text GENERATED ALWAYS AS (id || 'x') VIRTUAL`)
	got := diffs(t, check(d))
	if len(got) != 1 || got[0].Class != postgres.Changed || got[0].Kind != postgres.KindColumn || got[0].Name != "user_agent" {
		t.Fatalf("got %v, want the one changed column", got)
	}
}

// A column that names the type's own default collation is the expected column.
func TestDefaultCollationDoesNotRefuse(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	d.Exec(t, `ALTER TABLE users ALTER COLUMN time_zone TYPE text COLLATE "default"`)
	if err := check(d); err != nil {
		t.Fatalf("refused over the default collation: %v", err)
	}
}

func TestOwnerAndPrivilegesDoNotRefuse(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	role := newRole(t, d, "owner_")
	d.Exec(t, `ALTER TABLE users OWNER TO `+role)
	d.Exec(t, `ALTER INDEX users_email_idx OWNER TO `+role)
	d.Exec(t, `GRANT SELECT ON households TO `+role)
	d.Exec(t, `REVOKE ALL ON sessions FROM PUBLIC`)

	if err := check(d); err != nil {
		t.Fatalf("refused over an owner or a privilege: %v", err)
	}
}

// The live schema is current_schema(), and nothing is hard-coded to public.
func TestChecksTheConnectionsCurrentSchema(t *testing.T) {
	d := testutil.NewEmptyDB(t)
	d.Exec(t, `CREATE SCHEMA app`)
	dsn := d.DSN + "&search_path=app"

	ctx := context.Background()
	if err := postgres.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	if err := postgres.CheckSchema(ctx, dsn); err != nil {
		t.Fatalf("a database whose schema is app was refused: %v", err)
	}

	// An unrelated table in public is not this schema's business.
	d.Exec(t, `CREATE TABLE public.junk (id int)`)
	if err := postgres.CheckSchema(ctx, dsn); err != nil {
		t.Fatalf("a table in public refused a database that lives in app: %v", err)
	}

	d.Exec(t, `ALTER TABLE app.users DROP COLUMN time_zone; CREATE INDEX stray ON app.users (email)`)
	got := diffs(t, postgres.CheckSchema(ctx, dsn))
	if len(got) != 2 {
		t.Fatalf("got %v, want a missing column and an extra index", got)
	}
	for _, g := range got {
		if g.Class == postgres.Unexpected && g.Drop != "DROP INDEX app.stray" {
			t.Errorf("Drop = %q, want it qualified with the live schema", g.Drop)
		}
	}
}

// A schema named like a reserved word renders quoted in every definition and
// every DROP, and Go must not guess how Postgres quotes.
func TestChecksASchemaNamedLikeAReservedWord(t *testing.T) {
	for _, schema := range []string{"user", "order", "Mixed Case"} {
		t.Run(schema, func(t *testing.T) {
			d := testutil.NewEmptyDB(t)
			quoted := `"` + schema + `"`
			d.Exec(t, `CREATE SCHEMA `+quoted)
			dsn := d.DSN + "&search_path=" + url.PathEscape(quoted)

			ctx := context.Background()
			if err := postgres.Migrate(ctx, dsn); err != nil {
				t.Fatal(err)
			}
			if err := postgres.CheckSchema(ctx, dsn); err != nil {
				t.Fatalf("a correct database whose schema is %s was refused: %v", quoted, err)
			}

			d.Exec(t, `ALTER TABLE `+quoted+`.users DROP COLUMN time_zone; CREATE INDEX stray ON `+quoted+`.users (email);
				CREATE TABLE `+quoted+`.operator_notes (id int)`)
			got := diffs(t, postgres.CheckSchema(ctx, dsn))
			if len(got) != 3 {
				t.Fatalf("got %v, want a missing column, an extra index and an extra table", got)
			}
			for _, g := range got {
				if g.Class != postgres.Unexpected {
					continue
				}
				if !strings.Contains(g.Drop, quoted+".") {
					t.Errorf("Drop = %q, want the schema quoted as %s", g.Drop, quoted)
				}
			}
		})
	}
}

// A database that holds only goose's ledger, as one migrated by something that
// then lost its tables does, is refused for what is missing.
func TestEmptyDatabaseWithAMigrationLedgerIsRefused(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	d.Exec(t, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`)
	d.Exec(t, `CREATE TABLE goose_db_version (id serial PRIMARY KEY, version_id bigint, is_applied boolean, tstamp timestamp DEFAULT now())`)
	got := diffs(t, check(d))
	for _, g := range got {
		if g.Class != postgres.Missing || g.Kind != postgres.KindTable {
			t.Errorf("%v: want only missing tables", g)
		}
	}
	raw, err := fs.ReadFile(migrations.FS, "00001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := postgres.UpSection(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	tables := len(regexp.MustCompile(`(?m)^CREATE TABLE `).FindAllString(up, -1))
	if len(got) != tables {
		t.Errorf("got %d differences, want one per table of the baseline (%d): %v", len(got), tables, got)
	}
}

func TestRoleWithoutTempIsRefusedNamingThePrivilege(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	role := newRole(t, d, "notemp_")
	// TEMP is held by PUBLIC by default, and a role holds it through PUBLIC:
	// both have to go.
	d.Exec(t, `REVOKE TEMP ON DATABASE `+d.Name+` FROM PUBLIC`)
	d.Exec(t, `REVOKE TEMP ON DATABASE `+d.Name+` FROM `+role)
	d.Exec(t, `GRANT CONNECT ON DATABASE `+d.Name+` TO `+role)

	before := snapshot(t, d)
	err := postgres.CheckSchema(context.Background(), d.DSNFor(t, role, "test-pw"))
	var tp *postgres.TempPrivilegeError
	if !errors.As(err, &tp) {
		t.Fatalf("got %v (%T), want a *TempPrivilegeError", err, err)
	}
	for _, frag := range []string{"TEMP", role, d.Name} {
		if !strings.Contains(err.Error(), frag) {
			t.Errorf("message %q does not name %q", err, frag)
		}
	}
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("not one line: %q", err)
	}
	if after := snapshot(t, d); after != before {
		t.Errorf("the catalog changed:\n%s", firstDifference(before, after))
	}
}

// has_database_privilege can say yes and the build still be refused: a revoke
// that lands between the two, or a rule of the operator's own. An event trigger
// stands in for it, firing only for the check's session.
func TestPermissionErrorDuringTheBuildIsATempPrivilegeError(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	d.Exec(t, `CREATE FUNCTION deny_check_ddl() RETURNS event_trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF current_setting('application_name') LIKE 'afloat-schema-check-%' THEN
				RAISE EXCEPTION 'permission denied for database' USING ERRCODE = '42501';
			END IF;
		END $$`)
	d.Exec(t, `CREATE EVENT TRIGGER deny_check_ddl_trg ON ddl_command_start EXECUTE FUNCTION deny_check_ddl()`)

	before := snapshot(t, d)
	err := check(d)
	var tp *postgres.TempPrivilegeError
	if !errors.As(err, &tp) {
		t.Fatalf("got %v (%T), want a *TempPrivilegeError", err, err)
	}
	if tp.Database != d.Name || tp.Role == "" {
		t.Errorf("got role %q and database %q, want the connection's own", tp.Role, tp.Database)
	}
	if after := snapshot(t, d); after != before {
		t.Errorf("the catalog changed:\n%s", firstDifference(before, after))
	}
	assertNoCheckSessionLeft(t, d)
}

// The GRANT in the hint is pasted into psql: a name that needs quoting is quoted.
func TestTempPrivilegeHintQuotesIdentifiers(t *testing.T) {
	err := (&postgres.TempPrivilegeError{Role: `Odd Role`, Database: `my"db`}).Error()
	const want = `GRANT TEMP ON DATABASE "my""db" TO "Odd Role"`
	if !strings.Contains(err, want) {
		t.Errorf("message %q lacks %q", err, want)
	}
	if one := (&postgres.TempPrivilegeError{Role: "a\nb", Database: "d"}).Error(); strings.ContainsAny(one, "\r\n") {
		t.Errorf("not one line: %q", one)
	}
}

// The point of building in pg_temp: a role with CONNECT and TEMP and nothing
// else, no CREATE on any schema, runs the check.
func TestRoleWithOnlyTempPasses(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	role := newRole(t, d, "tempish_")
	d.Exec(t, `REVOKE CREATE ON SCHEMA public FROM PUBLIC`)
	d.Exec(t, `REVOKE CREATE ON DATABASE `+d.Name+` FROM PUBLIC`)
	d.Exec(t, `GRANT CONNECT, TEMP ON DATABASE `+d.Name+` TO `+role)

	dsn := d.DSNFor(t, role, "test-pw")
	if err := postgres.CheckSchema(context.Background(), dsn); err != nil {
		t.Fatalf("a role holding only TEMP was refused: %v", err)
	}
	d.Exec(t, `ALTER TABLE users DROP COLUMN time_zone`)
	diffs(t, postgres.CheckSchema(context.Background(), dsn))
}

func TestCatalogAndGooseTableAreUntouched(t *testing.T) {
	t.Run("on a pass", func(t *testing.T) {
		d := testutil.NewIsolatedDB(t)
		before := snapshot(t, d)
		if err := check(d); err != nil {
			t.Fatal(err)
		}
		if after := snapshot(t, d); after != before {
			t.Errorf("the check left a trace:\n%s", firstDifference(before, after))
		}
		assertNoCheckSessionLeft(t, d)
	})
	t.Run("on a refusal", func(t *testing.T) {
		d := testutil.NewIsolatedDB(t)
		d.Exec(t, `ALTER TABLE users DROP COLUMN time_zone; CREATE TABLE operator_notes (id int)`)
		before := snapshot(t, d)
		diffs(t, check(d))
		if after := snapshot(t, d); after != before {
			t.Errorf("the check left a trace:\n%s", firstDifference(before, after))
		}
		assertNoCheckSessionLeft(t, d)
	})
	t.Run("when the check cannot run", func(t *testing.T) {
		d := testutil.NewIsolatedDB(t)
		before := snapshot(t, d)
		// A deadline already past: the check dies wherever it happens to be.
		ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
		defer cancel()
		if err := postgres.CheckSchema(ctx, d.DSN); err == nil {
			t.Fatal("the check passed under an expired deadline")
		}
		if after := snapshot(t, d); after != before {
			t.Errorf("the check left a trace:\n%s", firstDifference(before, after))
		}
	})
}

func assertNoCheckSessionLeft(t *testing.T, d *testutil.IsolatedDB) {
	t.Helper()
	var n int
	err := d.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM pg_stat_activity WHERE application_name LIKE 'afloat-schema-check-%' AND datname = $1`,
		d.Name).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d schema-check sessions are still connected", n)
	}
}

// Two instances starting together, as a rolling restart or two replicas do.
func TestConcurrentChecksBothPass(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	const n = 4
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs[i] = check(d)
		}()
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("check %d: %v", i, err)
		}
	}

	// And both refuse the same way when the schema is wrong.
	d.Exec(t, `ALTER TABLE users DROP COLUMN time_zone`)
	for i := range n {
		wg.Add(1)
		go func() { defer wg.Done(); errs[i] = check(d) }()
	}
	wg.Wait()
	for i, err := range errs {
		var mm *postgres.MismatchError
		if !errors.As(err, &mm) || len(mm.Diffs) != 1 {
			t.Errorf("check %d: got %v, want the one refusal", i, err)
		}
	}
}

// A database that accepts the connection and never speaks.
func TestDeadlineBoundsADatabaseThatDoesNotAnswer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var conns []net.Conn
	var mu sync.Mutex
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c) // held open, never read or answered
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	})

	restore := postgres.SetSchemaCheckTimeout(300 * time.Millisecond)
	defer restore()

	dsn := fmt.Sprintf("postgres://afloat:afloat@%s/afloat?sslmode=disable", ln.Addr())
	done := make(chan error, 1)
	go func() { done <- postgres.CheckSchema(context.Background(), dsn) }()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the check passed against a database that never answered")
		}
		if !strings.Contains(err.Error(), "did not finish within") {
			t.Errorf("error %q does not say the deadline passed", err)
		}
		var mm *postgres.MismatchError
		if errors.As(err, &mm) {
			t.Errorf("a deadline is not a mismatch: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the check hung: the deadline does not bound it")
	}
}

// A database that answers until the catalog is asked for, then goes quiet: the
// deadline lands in the middle of the read, after the build, inside the
// transaction.
func TestDeadlineCutsTheCheckShortMidRead(t *testing.T) {
	d := testutil.NewIsolatedDB(t)
	before := snapshot(t, d)

	u, err := url.Parse(d.DSN)
	if err != nil {
		t.Fatal(err)
	}
	upstream := u.Host
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var open []net.Conn
	closeAll := func() {
		mu.Lock()
		defer mu.Unlock()
		for _, c := range open {
			_ = c.Close()
		}
	}
	t.Cleanup(func() { _ = ln.Close(); closeAll() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s, err := net.Dial("tcp", upstream)
			if err != nil {
				_ = c.Close()
				continue
			}
			mu.Lock()
			open = append(open, c, s)
			mu.Unlock()
			go relayUntilCatalogRead(c, s)
		}
	}()
	u.Host = ln.Addr().String()

	restore := postgres.SetSchemaCheckTimeout(time.Second)
	defer restore()

	done := make(chan error, 1)
	go func() { done <- postgres.CheckSchema(context.Background(), u.String()) }()
	select {
	case err := <-done:
		var mm *postgres.MismatchError
		if err == nil || errors.As(err, &mm) || !strings.Contains(err.Error(), "did not finish within") {
			t.Fatalf("got %v, want the deadline error, neither a pass nor a mismatch", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the check hung: the deadline does not bound the read")
	}

	// The build is uncommitted, so no other session sees it.
	if after := snapshot(t, d); after != before {
		t.Errorf("the check left a trace:\n%s", firstDifference(before, after))
	}

	// Cut the network, as a dying process would: the session ends, and the
	// temporary schema with it.
	closeAll()
	deadline := time.Now().Add(5 * time.Second)
	for {
		var n int
		if err := d.Pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE application_name LIKE 'afloat-schema-check-%' AND datname = $1`,
			d.Name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d schema-check sessions are still connected", n)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if after := snapshot(t, d); after != before {
		t.Errorf("the check left a trace:\n%s", firstDifference(before, after))
	}
}

// relayUntilCatalogRead relays client and server, and from the moment the
// client sends the catalog query on, drops everything the server says.
func relayUntilCatalogRead(client, server net.Conn) {
	var silent atomic.Bool
	go func() {
		_, _ = io.Copy(client, &gate{r: server, silent: &silent})
	}()

	needle := []byte("pg_my_temp_schema")
	var tail []byte
	buf := make([]byte, 32*1024)
	for {
		n, err := client.Read(buf)
		if n > 0 {
			window := append(tail, buf[:n]...)
			if bytes.Contains(window, needle) {
				silent.Store(true)
			}
			tail = append([]byte(nil), window[max(0, len(window)-len(needle)+1):]...)
			if _, werr := server.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// gate is a reader that, once silent, swallows what it reads.
type gate struct {
	r      io.Reader
	silent *atomic.Bool
}

func (g *gate) Read(p []byte) (int, error) {
	for {
		n, err := g.r.Read(p)
		if n > 0 && g.silent.Load() {
			if err != nil {
				return 0, err
			}
			continue
		}
		return n, err
	}
}

func TestUnreachableDatabaseIsAnErrorNotARefusal(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	err = postgres.CheckSchema(context.Background(), "postgres://afloat:afloat@"+addr+"/afloat?sslmode=disable")
	var mm *postgres.MismatchError
	if err == nil || errors.As(err, &mm) {
		t.Fatalf("got %v, want a plain connection error", err)
	}
}

// ---- the Up section ---------------------------------------------------------

func TestUpSectionCutsAtGooseDown(t *testing.T) {
	up, err := postgres.UpSection("-- header\n-- +goose Up\nCREATE TABLE a (id int);\n-- +goose Down\nDROP TABLE a;\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(up, "DROP TABLE") || !strings.Contains(up, "CREATE TABLE a") {
		t.Errorf("Up = %q", up)
	}
	if _, err := postgres.UpSection("CREATE TABLE a (id int);"); err == nil {
		t.Error("a migration with no Down marker was cut anyway")
	}
}

func TestUpSectionOfTheRealBaseline(t *testing.T) {
	raw, err := fs.ReadFile(migrations.FS, "00001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, err := postgres.UpSection(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(up, "CREATE TABLE households") || !strings.Contains(up, "CREATE TABLE expenses") {
		t.Error("the Up section lost a table")
	}
	if strings.Contains(up, "DROP TABLE") || strings.Contains(up, "+goose Down") {
		t.Error("the Up section runs into the Down section")
	}
	if len(up) > len(raw) || !strings.HasPrefix(string(raw), up) {
		t.Error("the Up section is not a prefix of the file")
	}
	// The simple protocol runs the section as plain statements; goose's own
	// parser would be needed for a block it delimits.
	if strings.Contains(string(raw), "+goose StatementBegin") {
		t.Error("the baseline has a StatementBegin: the check would have to parse goose's annotations")
	}
}

// ---- helpers ---------------------------------------------------------------

// newRole creates a login role with a plain test password and removes it, and
// everything it came to own or hold, when the test ends. Cleanups run last in,
// first out, so this one runs while the database still exists.
func newRole(t *testing.T, d *testutil.IsolatedDB, prefix string) string {
	t.Helper()
	b := make([]byte, 5)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	role := prefix + hex.EncodeToString(b)
	d.ExecAdmin(t, `CREATE ROLE `+role+` LOGIN PASSWORD 'test-pw'`)
	t.Cleanup(func() {
		d.Exec(t, `REASSIGN OWNED BY `+role+` TO CURRENT_USER`)
		d.Exec(t, `DROP OWNED BY `+role)
		d.ExecAdmin(t, `DROP ROLE `+role)
	})
	return role
}

// snapshotQueries each return one text value: the rows of a catalog, in a
// fixed order. Together they are "the persistent catalog": every schema except
// the system's and the temporary ones, with each object's oid, so a table
// created and dropped again would show as a changed oid in the sequence it
// consumed, and a rewritten one as a new relfilenode.
var snapshotQueries = []string{
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT c.oid, n.nspname, c.relname, c.relkind, c.relpersistence, c.relnatts, c.relfilenode, c.relhasindex, c.relrowsecurity, c.reloptions
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT a.attrelid, a.attnum, a.attname, a.atttypid, a.atttypmod, a.attnotnull, a.attisdropped
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT k.oid, k.conname, k.conrelid, k.contype, pg_get_constraintdef(k.oid)
		FROM pg_constraint k JOIN pg_namespace n ON n.oid = k.connamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT i.indexrelid, i.indrelid, pg_get_indexdef(i.indexrelid)
		FROM pg_index i JOIN pg_class c ON c.oid = i.indrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT d.oid, d.adrelid, d.adnum, pg_get_expr(d.adbin, d.adrelid)
		FROM pg_attrdef d JOIN pg_class c ON c.oid = d.adrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT t.oid, t.typname, t.typnamespace::regnamespace FROM pg_type t
		WHERE t.typnamespace::regnamespace::text NOT IN ('pg_catalog', 'information_schema') AND t.typnamespace::regnamespace::text !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT p.oid, p.proname FROM pg_proc p
		WHERE p.pronamespace::regnamespace::text NOT IN ('pg_catalog', 'information_schema')) x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (
		SELECT oid, nspname FROM pg_namespace WHERE nspname !~ '^pg_(toast_)?temp_') x`,
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM (SELECT oid, extname FROM pg_extension) x`,
	// Goose's ledger, every column, rows included.
	`SELECT coalesce(string_agg(x::text, E'\n' ORDER BY x::text), '') FROM goose_db_version x`,
	// Nothing temporary is left behind in any schema, the check's included.
	`SELECT count(*)::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname ~ '^pg_(toast_)?temp_' AND c.relkind IN ('r', 'i', 'S', 'v')`,
}

func snapshot(t *testing.T, d *testutil.IsolatedDB) string {
	t.Helper()
	var parts []string
	for i, q := range snapshotQueries {
		var s string
		if err := d.Pool.QueryRow(context.Background(), q).Scan(&s); err != nil {
			t.Fatalf("snapshot query %d: %v", i, err)
		}
		parts = append(parts, fmt.Sprintf("-- %d\n%s", i, s))
	}
	return strings.Join(parts, "\n")
}

func firstDifference(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(al) && i < len(bl); i++ {
		if al[i] != bl[i] {
			return fmt.Sprintf("before: %s\nafter:  %s", al[i], bl[i])
		}
	}
	return fmt.Sprintf("before has %d lines, after has %d", len(al), len(bl))
}
