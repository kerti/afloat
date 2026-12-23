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
		resetPassword: func(args []string) int {
			*ran = append(*ran, "reset-password "+strings.Join(args, "|"))
			return 9
		},
		restore: func(args []string) int {
			*ran = append(*ran, "restore "+strings.Join(args, "|"))
			return 8
		},
	}
}

// No argument is serve: `go run ./cmd/afloat` and the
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
	}{{"serve", "serve", 0}, {"healthcheck", "healthcheck", 7}, {"reset-password", "reset-password ", 9}, {"restore", "restore ", 8}} {
		var ran []string
		code := dispatch([]string{tc.arg}, &bytes.Buffer{}, fakeCommands(&ran))
		if code != tc.code || len(ran) != 1 || ran[0] != tc.want {
			t.Errorf("afloat %s: ran %v, exit %d; want [%s], exit %d (the subcommand's own)", tc.arg, ran, code, tc.want, tc.code)
		}
	}
}

// reset-password is the one subcommand that takes arguments, and it is handed
// all of them, in order, and nothing before its own name: judging them is its
// job (reset_password_test.go), and the dispatcher must not have consumed or
// refused any.
func TestResetPasswordGetsItsRemainingArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"reset-password", "a@example.test"}, "reset-password a@example.test"},
		{[]string{"reset-password", "a@example.test", "extra"}, "reset-password a@example.test|extra"},
		{[]string{"reset-password", "--flag", ""}, "reset-password --flag|"},
	} {
		var ran []string
		var stderr bytes.Buffer
		if code := dispatch(tc.args, &stderr, fakeCommands(&ran)); code != 9 {
			t.Errorf("afloat %q: exit = %d, want the subcommand's own 9", tc.args, code)
		}
		if len(ran) != 1 || ran[0] != tc.want {
			t.Errorf("afloat %q: ran %q, want [%q]", tc.args, ran, tc.want)
		}
		if stderr.Len() != 0 {
			t.Errorf("afloat %q: the dispatcher wrote %q, want nothing", tc.args, stderr.String())
		}
	}
}

// restore is the other subcommand that takes arguments: it is handed all of
// them, in order, and the dispatcher judges none.
func TestRestoreGetsItsRemainingArguments(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"restore", "/backups/household.json.gz"}, "restore /backups/household.json.gz"},
		{[]string{"restore", "a", "b"}, "restore a|b"},
		{[]string{"restore", "--flag", ""}, "restore --flag|"},
	} {
		var ran []string
		var stderr bytes.Buffer
		if code := dispatch(tc.args, &stderr, fakeCommands(&ran)); code != 8 {
			t.Errorf("afloat %q: exit = %d, want the subcommand's own 8", tc.args, code)
		}
		if len(ran) != 1 || ran[0] != tc.want {
			t.Errorf("afloat %q: ran %q, want [%q]", tc.args, ran, tc.want)
		}
		if stderr.Len() != 0 {
			t.Errorf("afloat %q: the dispatcher wrote %q, want nothing", tc.args, stderr.String())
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
		{"reset_password", "a@example.test"},
		{"Reset-Password", "a@example.test"},
		{"Restore", "f.json.gz"},
		{"restore_backup", "f.json.gz"},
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
		if got := stderr.String(); got != "usage: afloat [serve|healthcheck|reset-password <email>|restore <file>]\n" {
			t.Errorf("afloat %q: stderr = %q, want one usage line", args, got)
		}
	}
}
