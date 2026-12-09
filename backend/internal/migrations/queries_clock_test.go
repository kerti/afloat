package migrations_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// No statement reads the database's clock or does interval arithmetic (ADR 0006
// R2): the application reads its clock once per request and passes every
// instant in. This is a text guard over queries/*.sql, comments aside; the
// baseline's column DEFAULTs are the migration's and are not scanned.
var databaseClock = regexp.MustCompile(`(?i)\b(now\s*\(|interval\b|make_interval|current_timestamp|clock_timestamp|statement_timestamp|transaction_timestamp|localtimestamp|localtime|current_date|current_time|age\s*\(|'now'|'today')`)

func TestNoQueryReadsTheDatabaseClockOrDoesIntervalArithmetic(t *testing.T) {
	files, err := filepath.Glob("../../queries/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no query files found (%v): the guard would pass by not looking", err)
	}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if comment := strings.Index(line, "--"); comment >= 0 {
				line = line[:comment]
			}
			if m := databaseClock.FindString(line); m != "" {
				t.Errorf("%s:%d uses %q: pass the instant in as a parameter (ADR 0006 R2)", filepath.Base(file), i+1, m)
			}
		}
	}
}
