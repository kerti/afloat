package backup

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// queries/load.sql is `afloat restore`'s alone, and its statements are not
// scoped to a session (there is none), so what keeps them harmless is that each
// is a plain INSERT, which fails on a key another Household holds, or a SELECT:
// never an upsert, an UPDATE, a DELETE or a REPLACE, and never the database's
// clock. The in-app guard (TestTheRestoreQueriesAreScopedAndPlain) reads
// restore.sql only.
func TestTheLoadQueriesAreOnlyPlainInsertsAndSelects(t *testing.T) {
	raw, err := os.ReadFile("../../queries/load.sql")
	if err != nil {
		t.Fatal(err)
	}
	statements := strings.Split(string(raw), "-- name: ")[1:]
	if len(statements) == 0 {
		t.Fatal("load.sql holds no statement: the guard reads nothing")
	}
	for _, stmt := range statements {
		name, body, _ := strings.Cut(stmt, "\n")
		name, _, _ = strings.Cut(name, " ")
		var code []string
		for _, line := range strings.Split(body, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "--") {
				code = append(code, line)
			}
		}
		if problem := loadSQLProblem(strings.Join(code, "\n")); problem != "" {
			t.Errorf("%s %s: only a plain INSERT or a SELECT may be in load.sql", name, problem)
		}
	}
	// The guard sees what it is for.
	for _, hostile := range []string{
		"INSERT INTO users (id) VALUES (1) ON CONFLICT (id) DO UPDATE SET id = 2",
		"INSERT OR REPLACE INTO users (id) VALUES (1)", "UPDATE users SET email = 'x'",
		"DELETE FROM users", "REPLACE INTO users (id) VALUES (1)",
		"INSERT INTO users (id, created_at) VALUES (1, now())",
		"INSERT INTO users (id) VALUES (1); PRAGMA writable_schema = 1",
		"SELECT 1 FROM users; ATTACH DATABASE 'x' AS y",
		"INSERT INTO users (id) VALUES (1); INSERT INTO credentials (user_id) VALUES (1)",
		"INSERT INTO users (id) VALUES (1) ON/**/CONFLICT (id) DO NOTHING",
	} {
		if loadSQLProblem(hostile) == "" {
			t.Errorf("the guard does not see %q", hostile)
		}
	}
}

var (
	loadBanned = regexp.MustCompile(`(?i)\b(ON\s+CONFLICT|UPDATE|DELETE|REPLACE|UPSERT|DROP|ALTER|CURRENT_TIMESTAMP)\b|\bnow\s*\(|datetime\s*\(\s*'now'`)
	loadStarts = regexp.MustCompile(`(?i)^\s*(INSERT\s+INTO|SELECT)\b`)
)

// loadSQLProblem says what keeps sql from being one plain INSERT or SELECT, or
// "" when nothing does.
func loadSQLProblem(sql string) string {
	if !loadStarts.MatchString(sql) {
		return "is not a plain INSERT or a SELECT"
	}
	if found := loadBanned.FindString(sql); found != "" {
		return "has " + strconv.Quote(found)
	}
	// A block comment can split a banned word the patterns above look for.
	if strings.Contains(sql, "/*") {
		return "has a block comment"
	}
	// A semicolon before the end lets a second statement ride after the first.
	if strings.Contains(strings.TrimRight(sql, " \t\n;"), ";") {
		return "holds more than one statement"
	}
	return ""
}
