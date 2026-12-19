package main

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/config"
)

// Boot says how many proxies are trusted, and never which (#110): the entries
// describe the operator's network.
func TestBootLogsTheTrustedProxyCount(t *testing.T) {
	t.Setenv("AFLOAT_TRUSTED_PROXIES", "172.16.0.0/12,192.168.0.0/16")
	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var buf bytes.Buffer
	logTrustedProxies(slog.New(slog.NewTextHandler(&buf, nil)), cfg)

	line := buf.String()
	if !strings.Contains(line, "level=INFO") || !strings.Contains(line, "count=2") {
		t.Errorf("log line %q: want an info line with count=2", line)
	}
	if strings.Contains(line, "172.16") || strings.Contains(line, "192.168") {
		t.Errorf("log line %q names an entry", line)
	}
}

// An unwritable AFLOAT_BACKUP_DIR refuses boot and names itself, before a database
// is opened or a port is listened on (ADR 0007, G5): every Backup would otherwise
// fail at its first write, and the operator would learn it from a missing file.
func TestServeRefusesAnUnwritableBackupDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AFLOAT_DATABASE_PATH", filepath.Join(dir, "afloat.db"))
	t.Setenv("PORT", "1")

	missing := filepath.Join(dir, "no-such-backups")
	t.Setenv("AFLOAT_BACKUP_DIR", missing)
	err := run()
	if err == nil || !strings.Contains(err.Error(), "AFLOAT_BACKUP_DIR") || !strings.Contains(err.Error(), missing) {
		t.Fatalf("run with a missing backup directory = %v, want a refusal naming AFLOAT_BACKUP_DIR and %s", err, missing)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "afloat.db")); statErr == nil {
		t.Error("the database was created before the backup directory was refused")
	}

	if os.Geteuid() != 0 {
		readOnly := filepath.Join(dir, "read-only")
		if err := os.Mkdir(readOnly, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Setenv("AFLOAT_BACKUP_DIR", readOnly)
		err := run()
		if err == nil || !strings.Contains(err.Error(), "AFLOAT_BACKUP_DIR") || !strings.Contains(err.Error(), readOnly) || !strings.Contains(err.Error(), "not writable") {
			t.Fatalf("run with a read-only backup directory = %v, want a refusal that names it", err)
		}
	}
}
