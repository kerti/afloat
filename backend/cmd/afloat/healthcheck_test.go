package main

import (
	"bytes"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serverPort(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	_, p, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(p)
	return n
}

// probeOn probes the server on its port, as `afloat healthcheck` does with PORT.
func probeOn(t *testing.T, port int, timeout time.Duration) (code int, stderr string) {
	t.Helper()
	var buf bytes.Buffer
	code = runHealthcheck(&buf, func() (int, error) { return port, nil }, timeout)
	return code, buf.String()
}

func TestHealthcheckPassesOnlyOnOK(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   int
	}{
		{"200 ok", 200, `{"status":"ok","version":"1.2.3"}`, 0},
		{"503 degraded", 503, `{"status":"degraded","version":"1.2.3"}`, 1},
		// A 503 that says ok is still a 503.
		{"503 ok", 503, `{"status":"ok"}`, 1},
		{"200 degraded", 200, `{"status":"degraded"}`, 1},
		{"200 no status", 200, `{"version":"x"}`, 1},
		{"200 not json", 200, `<html>welcome</html>`, 1},
		{"200 empty", 200, ``, 1},
		{"404", 404, `{"status":"ok"}`, 1},
		{"500", 500, `{"status":"ok"}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/health" || r.Method != http.MethodGet {
					t.Errorf("probed %s %s, want GET /api/health", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			code, stderr := probeOn(t, serverPort(t, srv), 3*time.Second)
			if code != tc.want {
				t.Errorf("exit = %d, want %d (stderr %q)", code, tc.want, stderr)
			}
			if tc.want == 0 && stderr != "" {
				t.Errorf("a healthy probe wrote %q", stderr)
			}
			if tc.want != 0 {
				if strings.Count(stderr, "\n") != 1 || !strings.HasPrefix(stderr, "healthcheck: ") {
					t.Errorf("stderr = %q, want exactly one healthcheck line", stderr)
				}
				// The body is the server's: never echoed.
				for _, leak := range []string{"welcome", "degraded", "1.2.3", "html"} {
					if strings.Contains(stderr, leak) {
						t.Errorf("stderr echoes the response body (%q): %q", leak, stderr)
					}
				}
			}
		})
	}
}

func TestHealthcheckFollowsNoRedirect(t *testing.T) {
	var followed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Store(true)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer srv.Close()

	code, stderr := probeOn(t, serverPort(t, srv), 3*time.Second)
	if code != 1 || !strings.Contains(stderr, "302") {
		t.Errorf("exit = %d, stderr %q; want 1 naming the 302", code, stderr)
	}
	if followed.Load() {
		t.Error("the redirect was followed")
	}
}

func TestHealthcheckConnectionRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	code, stderr := probeOn(t, port, 3*time.Second)
	if code != 1 || strings.Count(stderr, "\n") != 1 {
		t.Errorf("exit = %d, stderr %q; want 1 and one line", code, stderr)
	}
}

func TestHealthcheckTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)

	start := time.Now()
	code, stderr := probeOn(t, serverPort(t, srv), 200*time.Millisecond)
	if code != 1 || strings.Count(stderr, "\n") != 1 {
		t.Errorf("exit = %d, stderr %q; want 1 and one line", code, stderr)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("took %s: the timeout does not bound the probe", took)
	}
}

// The compiled-in bound is the image's HEALTHCHECK --timeout.
func TestHealthcheckTimeoutIsThreeSeconds(t *testing.T) {
	if healthcheckTimeout != 3*time.Second {
		t.Errorf("healthcheckTimeout = %s, want 3s", healthcheckTimeout)
	}
}

func TestHealthcheckBadPortIsExit1(t *testing.T) {
	var buf bytes.Buffer
	code := runHealthcheck(&buf, func() (int, error) { return 0, errors.New("PORT 70000 is not a valid port") }, time.Second)
	if code != 1 || !strings.Contains(buf.String(), "PORT 70000") {
		t.Errorf("exit = %d, stderr %q", code, buf.String())
	}
}

// AFLOAT_DATABASE_PATH is not the healthcheck's: it runs where only PORT is set. A
// real call through the production wiring, with the variable absent.
func TestHealthcheckNeedsNoDatabasePath(t *testing.T) {
	t.Setenv("AFLOAT_DATABASE_PATH", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()
	t.Setenv("PORT", strconv.Itoa(serverPort(t, srv)))

	if code := healthcheck(); code != 0 {
		t.Errorf("healthcheck() = %d with AFLOAT_DATABASE_PATH unset, want 0", code)
	}
}
