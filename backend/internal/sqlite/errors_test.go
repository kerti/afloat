package sqlite_test

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// refusal is a real constraint error from the driver: a CHECK, whose own text
// names the constraint and so is what the log must not carry.
func refusal(t *testing.T) error {
	t.Helper()
	db, _ := openTemp(t)
	if err := sqlite.Migrate(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	_, err := db.Exec(`INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES ('x', 'Secret Household Name', 'z', 'z')`)
	if err == nil {
		t.Fatal("the stand-in insert was accepted")
	}
	return err
}

func TestExtendedCodeReadsAConstraintRefusal(t *testing.T) {
	err := refusal(t)
	code, ok := sqlite.ExtendedCode(fmt.Errorf("wrapped: %w", err))
	if !ok || code != sqlite.CodeConstraintCheck {
		t.Errorf("ExtendedCode = %d, %v, want %d", code, ok, sqlite.CodeConstraintCheck)
	}
	if !sqlite.IsConstraint(err, sqlite.CodeConstraintCheck) || sqlite.IsConstraint(err, sqlite.CodeConstraintUnique) {
		t.Error("IsConstraint does not tell a CHECK from a UNIQUE")
	}
	if _, ok := sqlite.ExtendedCode(sql.ErrNoRows); ok {
		t.Error("sql.ErrNoRows has an extended code")
	}
	if _, ok := sqlite.ExtendedCode(nil); ok {
		t.Error("nil has an extended code")
	}
}

func logged(t *testing.T, err error) string {
	t.Helper()
	var buf bytes.Buffer
	slog.New(slog.NewTextHandler(&buf, nil)).Error("doing a thing", sqlite.ErrAttr(err))
	return buf.String()
}

// A driver error is logged as its code, never its text: the text names a
// constraint and, for some failures, carries a value.
func TestErrAttrLogsTheCodeAndNotTheDriversText(t *testing.T) {
	err := refusal(t)
	line := logged(t, fmt.Errorf("create household: %w", err))
	if !strings.Contains(line, "sqlite_code=275") {
		t.Errorf("the log has no code: %s", line)
	}
	if !strings.Contains(line, "create household") {
		t.Errorf("the log lost what the handler was doing: %s", line)
	}
	for _, text := range []string{"CHECK", "constraint failed", "households_", "Secret"} {
		if strings.Contains(line, text) {
			t.Errorf("the log carries driver text %q: %s", text, line)
		}
	}
}

func TestErrAttrLogsAnyOtherErrorAsItIs(t *testing.T) {
	line := logged(t, errors.New("the disk is on fire"))
	if !strings.Contains(line, "the disk is on fire") || strings.Contains(line, "sqlite_code") {
		t.Errorf("log = %s", line)
	}
}

// Opaque keeps the extended code and drops the chain and the text, so a handler
// that reads sql.ErrNoRows from one statement as an answer cannot read it out of
// a later step's failure.
func TestOpaqueKeepsTheCodeAndDropsTheChainAndTheText(t *testing.T) {
	driverErr := refusal(t)
	err := sqlite.Opaque("insert", driverErr)

	if code, ok := sqlite.ExtendedCode(err); ok {
		t.Errorf("an Opaque error is still a driver error (code %d): its chain is the thing it drops", code)
	}
	if errors.Is(sqlite.Opaque("read", sql.ErrNoRows), sql.ErrNoRows) {
		t.Error("an Opaque error unwraps to sql.ErrNoRows")
	}
	if text := err.Error(); strings.Contains(text, "CHECK") || strings.Contains(text, "constraint failed") || !strings.Contains(text, "insert") {
		t.Errorf("Error() = %q", text)
	}
	line := logged(t, err)
	if !strings.Contains(line, "sqlite_code=275") || strings.Contains(line, "CHECK") || strings.Contains(line, "Secret") {
		t.Errorf("log = %s", line)
	}

	other := sqlite.Opaque("read", errors.New("boom"))
	if other.Error() != "read: boom" {
		t.Errorf("Error() = %q, want the text kept for a non-driver error", other.Error())
	}
	if line := logged(t, other); strings.Contains(line, "sqlite_code") {
		t.Errorf("a non-driver Opaque error logged a code: %s", line)
	}
}
