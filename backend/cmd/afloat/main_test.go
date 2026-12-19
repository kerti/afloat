package main

import (
	"bytes"
	"log/slog"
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
