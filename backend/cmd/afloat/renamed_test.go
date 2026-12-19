package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/config"
)

// Until v1.0 an old, unprefixed name refuses every subcommand that reads the
// configuration (#337): a missed rename must not fall back to a default.
const renamedWant = "renamed settings are set: COOKIE_SECURE (now AFLOAT_COOKIE_SECURE)"

func TestServeRefusesAnOldSettingName(t *testing.T) {
	t.Setenv("COOKIE_SECURE", "")
	err := run()
	if err == nil || !strings.Contains(err.Error(), renamedWant) {
		t.Errorf("run() error = %v, want it to contain %q", err, renamedWant)
	}
}

func TestHealthcheckRefusesAnOldSettingName(t *testing.T) {
	t.Setenv("COOKIE_SECURE", "")
	var buf bytes.Buffer
	code := runHealthcheck(&buf, config.LoadPort, time.Second)
	if code != 1 || !strings.Contains(buf.String(), renamedWant) {
		t.Errorf("exit = %d, stderr %q; want 1 and %q", code, buf.String(), renamedWant)
	}
}

func TestResetPasswordRefusesAnOldSettingName(t *testing.T) {
	t.Setenv("COOKIE_SECURE", "")
	var stdout, stderr bytes.Buffer
	code := runResetPassword(context.Background(), []string{"alice@example.test"}, resetEnv{
		stdin:      strings.NewReader("a-long-enough-password\n"),
		stdout:     &stdout,
		stderr:     &stderr,
		loadConfig: config.Load,
		now:        time.Now,
	})
	if code != 1 || !strings.Contains(stderr.String(), renamedWant) {
		t.Errorf("exit = %d, stderr %q; want 1 and %q", code, stderr.String(), renamedWant)
	}
}
