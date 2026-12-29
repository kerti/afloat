package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The integrity check boot and every Backup run (#427), ported from Uruni's
// internal/db/integrity.go.

// ErrIntegrity is returned by QuickCheck when SQLite reports the file damaged.
var ErrIntegrity = errors.New("sqlite: database integrity check failed")

// quickCheckReportLimit caps how many of SQLite's problem rows reach the error.
// The first few say what kind of damage it is, and the next step (restore a
// Backup) is the same however many there are.
const quickCheckReportLimit = 5

// RowsQuerier is what QuickCheck reads through: *sql.DB, or txguard's wrapper of
// it, which refuses a call made while a transaction holds the one connection.
type RowsQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// QuickCheck runs PRAGMA quick_check, SQLite's O(N) structural check of the file
// (it skips integrity_check's index-content comparison, which keeps it cheap
// enough for boot and before every Backup). A healthy file answers one row,
// "ok"; anything else is a list of problems, returned wrapped in ErrIntegrity.
func QuickCheck(ctx context.Context, db RowsQuerier) error {
	rows, err := db.QueryContext(ctx, "PRAGMA quick_check")
	if err != nil {
		return quickCheckError("run", err)
	}
	defer func() { _ = rows.Close() }()

	var problems []string
	total := 0
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return quickCheckError("read", err)
		}
		if line == "ok" {
			continue
		}
		total++
		if len(problems) < quickCheckReportLimit {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		return quickCheckError("read", err)
	}
	if total == 0 {
		return nil
	}
	more := ""
	if total > len(problems) {
		more = fmt.Sprintf(" and %d more", total-len(problems))
	}
	return fmt.Errorf("%w: %s%s", ErrIntegrity, strings.Join(problems, "; "), more)
}

// SQLite's primary result codes for a damaged file. Damage bad enough to stop a
// statement surfaces as one of these errors and not as problem rows.
const (
	codeCorrupt = 11 // SQLITE_CORRUPT
	codeNotADB  = 26 // SQLITE_NOTADB
)

// IsDamage reports whether err says the file itself is damaged: ErrIntegrity, or
// SQLite's SQLITE_CORRUPT or SQLITE_NOTADB from any statement. A busy,
// unopenable or out-of-space error is not damage.
func IsDamage(err error) bool {
	if errors.Is(err, ErrIntegrity) {
		return true
	}
	code, ok := ExtendedCode(err)
	// An extended code keeps the primary one in its low byte.
	return ok && (code&0xff == codeCorrupt || code&0xff == codeNotADB)
}

// quickCheckError wraps err in ErrIntegrity when SQLite says the file is
// damaged, and leaves anything else (a cancelled context, a busy database)
// plain, so a caller never reports damage that isn't.
func quickCheckError(step string, err error) error {
	if IsDamage(err) {
		return fmt.Errorf("%w: %v", ErrIntegrity, err) //nolint:errorlint // ErrIntegrity is what callers match
	}
	return fmt.Errorf("%s the integrity check: %w", step, err)
}
