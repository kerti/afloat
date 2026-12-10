package sqlite_test

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// modernc.org/sqlite is a transpilation against one version of modernc.org/libc,
// and a libc that differs in more than a patch release can fail at run time in
// ways no compiler sees (the transpiled code reads libc's internals). ADR 0006
// pins the two together, and one Dependabot group moves them together. Another
// dependency's requirement can still raise libc by a patch (goose does today,
// v1.80.1 to v1.80.2): that is allowed, a different minor is not, and libc may
// never sit below what sqlite itself requires. This is the drift check, as a
// test, because nothing else compares the two.

func requirement(t *testing.T, gomod, module string) string {
	t.Helper()
	f, err := os.Open(gomod)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == module {
			return fields[1]
		}
		if len(fields) >= 3 && fields[0] == "require" && fields[1] == module {
			return fields[2]
		}
	}
	t.Fatalf("%s does not require %s", gomod, module)
	return ""
}

// parts is "v1.80.2" as 1, 80, 2.
func parts(t *testing.T, v string) [3]int {
	t.Helper()
	var out [3]int
	fields := strings.SplitN(strings.TrimPrefix(v, "v"), ".", 3)
	if len(fields) != 3 {
		t.Fatalf("version %q is not vMAJOR.MINOR.PATCH", v)
	}
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			t.Fatalf("version %q: %v", v, err)
		}
		out[i] = n
	}
	return out
}

func TestLibcDoesNotDriftFromTheOneSqliteRequires(t *testing.T) {
	ours := requirement(t, filepath.Join("..", "..", "go.mod"), "modernc.org/libc")

	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "modernc.org/sqlite").Output()
	if err != nil {
		t.Fatalf("go list modernc.org/sqlite: %v", err)
	}
	theirs := requirement(t, filepath.Join(strings.TrimSpace(string(out)), "go.mod"), "modernc.org/libc")

	o, w := parts(t, ours), parts(t, theirs)
	if o[0] != w[0] || o[1] != w[1] {
		t.Errorf("libc is %s and modernc.org/sqlite requires %s: the major and minor must match", ours, theirs)
	}
	if o[2] < w[2] {
		t.Errorf("libc is %s, below the %s modernc.org/sqlite requires", ours, theirs)
	}
}
