package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/testutil"
)

// A damaged database (#427): `serve` refuses it before it copies or migrates, and
// `restore` loads nothing into it. The damage is in a table neither reads, so
// only the integrity check notices.

func TestServeRefusesToStartOnADamagedDatabase(t *testing.T) {
	d := testutil.NewTestDB(t)
	testutil.DamagePage(t, d.DB, d.Path, "sessions")
	// A schema and no marker: without the refusal a database copy would be due.
	backups := t.TempDir()
	t.Setenv("AFLOAT_DATABASE_PATH", d.Path)
	t.Setenv("AFLOAT_BACKUP_DIR", backups)
	t.Setenv("PORT", strconv.Itoa(freePort(t)))

	done := make(chan error, 1)
	go func() { done <- run() }()
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		<-done
		t.Fatal("serve started on a damaged database")
	}
	if err == nil {
		t.Fatal("serve() on a damaged database = nil, want a refusal")
	}
	for _, want := range []string{"integrity check failed", d.Path, "restore from a Backup", "SELF-HOSTING.md"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("serve() = %q, want it to mention %q", err, want)
		}
	}
	if des, derr := os.ReadDir(backups); derr != nil || len(des) != 0 {
		t.Errorf("the backup directory holds %v (%v), want nothing", des, derr)
	}
}

// A file too damaged to open is told of in the same words.
func TestServeSaysWhatToDoWithAFileThatIsNoDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "afloat.db")
	if err := os.WriteFile(path, []byte(strings.Repeat("not a database ", 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AFLOAT_DATABASE_PATH", path)
	t.Setenv("AFLOAT_BACKUP_DIR", t.TempDir())
	// Refused before any port is bound.
	err := run()
	if err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "SELF-HOSTING.md") {
		t.Fatalf("run = %v, want a refusal naming the file and SELF-HOSTING.md", err)
	}
}

func TestRestoreLoadsNothingIntoADamagedDatabase(t *testing.T) {
	fx := newRestoreFixture(t)
	tg := newTarget(t, false)
	testutil.DamagePage(t, tg.tdb.DB, tg.tdb.Path, "sessions")
	before := fileSum(t, tg.tdb.Path)

	got := tg.restore(t, fx.path, bothPasswords())

	if got.code != 1 {
		t.Fatalf("exit %d, stderr %q; want 1", got.code, got.stderr)
	}
	for _, want := range []string{"integrity check failed", "SELF-HOSTING.md", "Nothing was written."} {
		if !strings.Contains(got.stderr, want) {
			t.Errorf("stderr = %q, want it to mention %q", got.stderr, want)
		}
	}
	if fileSum(t, tg.tdb.Path) != before {
		t.Error("the database file changed")
	}
}
