package testutil

import (
	"context"
	"strings"
	"testing"
)

// IsolatedDB is a database a test is free to damage. Every TestDB is already a
// file of its own, so this is the same thing under the name the schema tests
// use for "I will alter the schema": a damaged schema is gone with the test.
type IsolatedDB struct {
	*TestDB
}

// NewIsolatedDB returns a migrated database of its own: the schema the binary
// creates, no rows.
func NewIsolatedDB(t *testing.T) *IsolatedDB {
	t.Helper()
	return &IsolatedDB{TestDB: NewTestDB(t)}
}

// NewEmptyDB returns a database of its own with nothing in it, not even the
// schema or goose's ledger.
func NewEmptyDB(t *testing.T) *IsolatedDB {
	t.Helper()
	return &IsolatedDB{TestDB: open(t)}
}

// Exec runs statements and fails the test on an error.
func (d *IsolatedDB) Exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := d.DB.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("testutil: %s\n-> %v", strings.TrimSpace(query), err)
	}
}
