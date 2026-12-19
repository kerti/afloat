package sqlite

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"
	"testing/fstest"
)

func TestHasSchemaIsFalseForAFileWithNothingInIt(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "afloat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if has, err := HasSchema(ctx, db); err != nil || has {
		t.Fatalf("HasSchema on a new file = %v, %v; want false", has, err)
	}
	if _, err := db.ExecContext(ctx, `CREATE TABLE anything (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	if has, err := HasSchema(ctx, db); err != nil || !has {
		t.Fatalf("HasSchema with a table = %v, %v; want true", has, err)
	}
}

// MigrationPending reads and never writes: goose's own HasPending would create
// its ledger table in a database that has none, before the copy.
func TestMigrationPendingReadsTheLedgerAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "afloat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	one := `-- +goose Up
CREATE TABLE one (id INTEGER PRIMARY KEY);
-- +goose Down
DROP TABLE one;
`
	two := `-- +goose Up
CREATE TABLE two (id INTEGER PRIMARY KEY);
-- +goose Down
DROP TABLE two;
`
	both := fstest.MapFS{"00001_one.sql": {Data: []byte(one)}, "00002_two.sql": {Data: []byte(two)}}
	first := fstest.MapFS{"00001_one.sql": {Data: []byte(one)}}

	pending := func(fsys fs.FS) bool {
		t.Helper()
		p, err := pendingIn(ctx, db, fsys)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if !pending(first) {
		t.Error("a database with no ledger has everything pending")
	}
	if has, _ := HasSchema(ctx, db); has {
		t.Error("asking what is pending wrote a ledger into the database")
	}

	p, err := provider(db, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	if pending(first) {
		t.Error("everything is applied and a migration is pending")
	}
	if !pending(both) {
		t.Error("a later migration is embedded and none is pending")
	}
	// A migration rolled back is pending again: the latest row for its version
	// is a Down.
	if _, err := p.Down(ctx); err != nil {
		t.Fatal(err)
	}
	if !pending(first) {
		t.Error("a rolled-back migration is not pending")
	}
}
