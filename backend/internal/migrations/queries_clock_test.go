package migrations_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// No statement reads the database's clock or does interval arithmetic (ADR 0006
// R2): the application reads its clock once per request and passes every
// instant in. This is a text guard over queries/*.sql and the baseline, comments
// aside, so a column DEFAULT of the database's own clock fails here too.
var databaseClock = regexp.MustCompile(`(?i)\b(now\s*\(|interval\b|make_interval|current_timestamp|clock_timestamp|statement_timestamp|transaction_timestamp|localtimestamp|localtime|current_date|current_time|age\s*\(|'now'|'today'|julianday|unixepoch)`)

func withoutComments(line string) string {
	if comment := strings.Index(line, "--"); comment >= 0 {
		return line[:comment]
	}
	return line
}

func queryFiles(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../queries/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no query files found (%v): the guard would pass by not looking", err)
	}
	return files
}

func TestNoQueryReadsTheDatabaseClockOrDoesIntervalArithmetic(t *testing.T) {
	for _, file := range queryFiles(t) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if m := databaseClock.FindString(withoutComments(line)); m != "" {
				t.Errorf("%s:%d uses %q: pass the instant in as a parameter (ADR 0006 R2)", filepath.Base(file), i+1, m)
			}
		}
	}
}

func TestTheBaselineDoesNotReadTheDatabaseClock(t *testing.T) {
	raw, err := os.ReadFile("00001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i, line := range strings.Split(string(raw), "\n") {
		if m := databaseClock.FindString(withoutComments(line)); m != "" {
			t.Errorf("00001_baseline.sql:%d uses %q: no column takes an instant from the database (ADR 0006 R2)", i+1, m)
		}
	}
}

// sqlc's SQLite engine parses a query file as UTF-8 text but counts bytes where
// it should count characters, so a multi-byte character in a query shifts every
// offset after it and the generated Go is cut in the wrong place (ADR 0006,
// Mechanics). The comments are checked too: it is the file that is miscounted.
func TestQueryFilesAreASCII(t *testing.T) {
	for _, file := range queryFiles(t) {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			for _, r := range line {
				if r > unicode.MaxASCII {
					t.Errorf("%s:%d has %q: queries are ASCII only (ADR 0006)", filepath.Base(file), i+1, r)
					break
				}
			}
		}
	}
}

// The baseline is run by the schema check as plain statements and read back by
// kind (table, index), so it must stay plain: no goose statement block, and no
// object kind the check does not compare.
func TestTheBaselineIsPlainTablesAndIndexes(t *testing.T) {
	raw, err := os.ReadFile("00001_baseline.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := string(raw)
	if loc := regexp.MustCompile(`(?m)^[ \t]*--[ \t]*\+goose[ \t]+Down\b`).FindStringIndex(up); loc != nil {
		up = up[:loc[0]]
	}
	if strings.Contains(up, "+goose StatementBegin") {
		t.Error("the baseline has a goose StatementBegin block: the schema check runs it as plain statements")
	}
	kind := regexp.MustCompile(`(?i)^\s*CREATE\s+(?:UNIQUE\s+)?(?:TEMP(?:ORARY)?\s+)?(\w+)`)
	for i, line := range strings.Split(up, "\n") {
		m := kind.FindStringSubmatch(withoutComments(line))
		if m == nil {
			continue
		}
		if k := strings.ToUpper(m[1]); k != "TABLE" && k != "INDEX" {
			t.Errorf("00001_baseline.sql:%d creates a %s: the schema check compares tables and indexes only", i+1, k)
		}
	}
}
