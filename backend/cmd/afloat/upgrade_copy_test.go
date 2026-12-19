package main

import (
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
)

// reset-password never migrates, so it never takes the database copy that
// precedes a migration, even on a database a boot would copy (a schema, and no
// marker in the directory): it writes nothing to AFLOAT_BACKUP_DIR.
func TestResetPasswordWritesNothingToTheBackupDirectory(t *testing.T) {
	w := newWorld(t)
	dir := t.TempDir()
	cfg := config.Config{DatabasePath: w.tdb.Path, BackupDir: dir, Version: "v-new"}
	got := runAgainst(t, cfg, []string{w.aliceEmail}, lines(newPassword), nil)
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	if des, err := os.ReadDir(dir); err != nil || len(des) != 0 {
		t.Errorf("the backup directory holds %v (%v) after reset-password, want nothing", des, err)
	}
}

// healthcheck reads PORT and nothing else, so it writes nothing to the backup
// directory either.
func TestHealthcheckWritesNothingToTheBackupDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AFLOAT_BACKUP_DIR", dir)
	srv := httptest.NewServer(nil)
	defer srv.Close()
	probeOn(t, serverPort(t, srv), time.Second)
	if des, err := os.ReadDir(dir); err != nil || len(des) != 0 {
		t.Errorf("the backup directory holds %v (%v) after healthcheck, want nothing", des, err)
	}
}

// The copy and the marker are `serve`'s alone: neither of the other commands'
// sources names them, so a later edit that wires one in fails here and not at an
// operator's volume.
func TestOnlyServeTakesTheCopyBeforeAnUpgrade(t *testing.T) {
	for _, file := range []string{"reset_password.go", "healthcheck.go"} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, word := range []string{"PrepareSchema", "PreUpgrade", "MarkBooted", "Migrate", "backup."} {
			if strings.Contains(string(src), word) {
				t.Errorf("%s mentions %s: only serve migrates, and only serve copies before it does", file, word)
			}
		}
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// bootAndStop runs `serve` to the point it is listening, as the real binary does,
// and stops it with the signal a supervisor sends.
func bootAndStop(t *testing.T, version string) {
	t.Helper()
	t.Setenv("AFLOAT_VERSION", version)
	port := freePort(t)
	t.Setenv("PORT", strconv.Itoa(port))
	done := make(chan error, 1)
	go func() { done <- run() }()

	// Listening means run has registered for the signal (it does so first) and
	// bound the port. A marker left by an earlier boot says nothing about this one.
	deadline := time.Now().Add(20 * time.Second)
	for {
		select {
		case err := <-done:
			t.Fatalf("serve stopped before it was listening: %v", err)
		default:
		}
		if c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("serve never listened")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve stopped with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("serve did not stop")
	}
}

// The whole binary's boot: a first run copies nothing; a restart of the same
// version copies nothing; the next version copies once, from the one that
// booted, and only then advances the marker.
func TestServeCopiesTheDatabaseOnceOnAVersionChange(t *testing.T) {
	dir := t.TempDir()
	backups := t.TempDir()
	t.Setenv("AFLOAT_DATABASE_PATH", filepath.Join(dir, "afloat.db"))
	t.Setenv("AFLOAT_BACKUP_DIR", backups)

	copies := func() []string {
		t.Helper()
		des, err := os.ReadDir(backups)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, de := range des {
			if _, ok := backup.ParseCopyName(de.Name()); ok {
				out = append(out, de.Name())
			}
		}
		slices.Sort(out)
		return out
	}

	bootAndStop(t, "v0.1.0")
	if got := copies(); len(got) != 0 {
		t.Fatalf("a first run wrote %v", got)
	}
	bootAndStop(t, "v0.1.0")
	if got := copies(); len(got) != 0 {
		t.Fatalf("a restart of the same version wrote %v", got)
	}
	bootAndStop(t, "v0.2.0")
	got := copies()
	if len(got) != 1 {
		t.Fatalf("a version change wrote %v, want one copy", got)
	}
	c, _ := backup.ParseCopyName(got[0])
	if c.From != "v0.1.0" || c.To != "v0.2.0" {
		t.Errorf("the copy is %+v, want from v0.1.0 to v0.2.0", c)
	}
	m, ok, err := backup.ReadMarker(backups)
	if err != nil || !ok || m.Booted != "v0.2.0" || m.Snapshotted != "v0.2.0" {
		t.Errorf("marker = %+v, %v, %v; want v0.2.0 booted", m, ok, err)
	}
	// And a rollback is one more version change: the old tag copies the
	// already-restored file and the marker follows it.
	bootAndStop(t, "v0.1.0")
	if got := copies(); len(got) != 2 {
		t.Fatalf("a rollback wrote %v, want a second copy", got)
	}
	if m, _, _ := backup.ReadMarker(backups); m.Booted != "v0.1.0" {
		t.Errorf("after the rollback booted = %q, want v0.1.0", m.Booted)
	}
}
