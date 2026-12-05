package main

import (
	"bytes"
	"strings"
	"testing"
)

// fakeCommands records which subcommand ran, so the dispatcher is tested
// without starting a server or probing one.
func fakeCommands(ran *[]string) commands {
	return commands{
		serve:       func() int { *ran = append(*ran, "serve"); return 0 },
		healthcheck: func() int { *ran = append(*ran, "healthcheck"); return 7 },
	}
}

// No argument is serve: `go run ./cmd/afloat`, scripts/conformance.sh and the
// README recipe all start the binary bare.
func TestNoArgumentIsServe(t *testing.T) {
	var ran []string
	var stderr bytes.Buffer
	if code := dispatch(nil, &stderr, fakeCommands(&ran)); code != 0 {
		t.Errorf("exit = %d, want serve's 0", code)
	}
	if len(ran) != 1 || ran[0] != "serve" {
		t.Errorf("ran %v, want [serve]", ran)
	}
	if stderr.Len() != 0 {
		t.Errorf("stderr = %q, want nothing", stderr.String())
	}
}

func TestSubcommandsRun(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want string
		code int
	}{{"serve", "serve", 0}, {"healthcheck", "healthcheck", 7}} {
		var ran []string
		code := dispatch([]string{tc.arg}, &bytes.Buffer{}, fakeCommands(&ran))
		if code != tc.code || len(ran) != 1 || ran[0] != tc.want {
			t.Errorf("afloat %s: ran %v, exit %d; want [%s], exit %d (the subcommand's own)", tc.arg, ran, code, tc.want, tc.code)
		}
	}
}

func TestUnknownSubcommandPrintsUsageAndExits2(t *testing.T) {
	for _, args := range [][]string{
		{"migrate"},
		{"Serve"},
		{"--help"},
		{""},
		{"serve", "extra"},
		{"healthcheck", "extra"},
		{"unknown", "serve"},
	} {
		var ran []string
		var stderr bytes.Buffer
		code := dispatch(args, &stderr, fakeCommands(&ran))
		if code != 2 {
			t.Errorf("afloat %q: exit = %d, want 2", args, code)
		}
		if len(ran) != 0 {
			t.Errorf("afloat %q ran %v, want nothing", args, ran)
		}
		if got := stderr.String(); !strings.HasPrefix(got, "usage: afloat [serve|healthcheck]") || strings.Count(got, "\n") != 1 {
			t.Errorf("afloat %q: stderr = %q, want one usage line", args, got)
		}
	}
}
