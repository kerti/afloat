package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// `afloat restore`'s Restore Alert (ADR 0009, *Alerts*, #379). The mailer is a
// fake in the process: nothing here connects anywhere.

type cliMailer struct {
	mu    sync.Mutex
	sent  []email.Message
	tried int
	fail  func(to string) error
	// deadlines are how long each send was given.
	deadlines []time.Duration
}

func (m *cliMailer) Send(ctx context.Context, msg email.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tried++
	if until, ok := ctx.Deadline(); ok {
		m.deadlines = append(m.deadlines, time.Until(until))
	}
	if m.fail != nil {
		if err := m.fail(msg.To); err != nil {
			return err
		}
	}
	m.sent = append(m.sent, msg)
	return nil
}

func mailOn(cfg config.Config) config.Config {
	cfg.SMTPHost, cfg.SMTPPort, cfg.EmailFromAddress = "smtp.example.test", "587", "afloat@example.test"
	cfg.SMTPPassword = "rahasia relay sekali"
	return cfg
}

func (tg *instance) restoreMailing(t *testing.T, cfg config.Config, m *cliMailer, stdin string, wrap func(beginner) beginner) result {
	t.Helper()
	fx := newRestoreFixture(t)
	var stdout, stderr bytes.Buffer
	code := runRestore(context.Background(), []string{fx.path}, restoreEnv{
		stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr,
		loadConfig: func() (config.Config, error) { return cfg, nil },
		now:        func() time.Time { return restoreNow },
		wrapBegin:  wrap,
		newMailer:  func(config.Mail) (email.Mailer, error) { return m, nil },
	})
	for _, secret := range []string{passAlice, passBob, "rahasia relay sekali", "$argon2id"} {
		if strings.Contains(stdout.String()+stderr.String(), secret) {
			t.Errorf("the output holds %q", secret)
		}
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

const noOne = "no one was told about this Restore by mail"

func TestRestoreTellsEveryLiveMemberNamingTheOperator(t *testing.T) {
	tg := newTarget(t, true)
	m := &cliMailer{}
	res := tg.restoreMailing(t, mailOn(tg.config(true)), m, bothPasswords(), nil)
	if res.code != 0 {
		t.Fatalf("code = %d: %s", res.code, res.stderr)
	}
	var to []string
	for _, msg := range m.sent {
		to = append(to, msg.To)
		if msg.Subject != "Afloat: Your Household was restored from a Backup" {
			t.Errorf("subject = %q", msg.Subject)
		}
		for _, want := range []string{
			"When: 23 December 2026 at 17:00 WIB",
			"By: the server's operator, at the command line",
			", a file on the server",
			"If you didn't expect this, ask whoever runs the server.",
			"Every Member gets this mail after a Restore, whatever their settings.",
		} {
			if !strings.Contains(msg.Text, want) {
				t.Errorf("the mail lacks %q:\n%s", want, msg.Text)
			}
		}
		if strings.Contains(msg.Text, "Undo last Restore") {
			t.Error("the mail offers an undo the command line does not leave")
		}
	}
	// The soft-deleted User and the other Household's Member get nothing.
	if want := []string{aliceEmail, bobEmail}; !slices.Equal(to, want) {
		t.Errorf("told %v, want %v", to, want)
	}
	for _, d := range m.deadlines {
		if d <= 0 || d > time.Minute {
			t.Errorf("a send was given %s, want at most a minute", d)
		}
	}
	if len(m.deadlines) != len(m.sent) {
		t.Error("a send was not bounded")
	}
	if strings.Contains(res.stderr, noOne) || strings.Contains(res.stderr, "could not be told") {
		t.Errorf("stderr = %q", res.stderr)
	}
}

func TestRestoreSaysNoOneWasToldAndWhy(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*config.Config)
		why    string
	}{
		"mail off":  {func(c *config.Config) { c.SMTPHost = "" }, "mail is off (AFLOAT_SMTP_HOST is not set)"},
		"no port":   {func(c *config.Config) { c.SMTPPort = "" }, "AFLOAT_SMTP_PORT"},
		"no sender": {func(c *config.Config) { c.EmailFromAddress = "" }, "AFLOAT_EMAIL_FROM_ADDRESS"},
	} {
		t.Run(name, func(t *testing.T) {
			tg := newTarget(t, false)
			cfg := mailOn(tg.config(true))
			tc.change(&cfg)
			m := &cliMailer{}
			res := tg.restoreMailing(t, cfg, m, bothPasswords(), nil)
			if res.code != 0 || !strings.Contains(res.stdout, "Restored the Household") {
				t.Fatalf("code = %d, stdout = %q: mail never refuses a restore", res.code, res.stdout)
			}
			line := lineHolding(res.stderr, noOne)
			if !strings.Contains(line, tc.why) {
				t.Errorf("stderr = %q, want one line saying %q and %q", res.stderr, noOne, tc.why)
			}
			if m.tried != 0 {
				t.Errorf("%d sends were tried", m.tried)
			}
		})
	}
}

// A limit no Alert uses does not keep the Members from being told.
func TestRestoreTellsThemThoughALimitOfBackupsByMailIsWrong(t *testing.T) {
	tg := newTarget(t, false)
	cfg := mailOn(tg.config(true))
	cfg.MailSendNowGapMinutes, cfg.MailMaxAttachmentMB = "soon", "-1"
	m := &cliMailer{}
	if res := tg.restoreMailing(t, cfg, m, bothPasswords(), nil); res.code != 0 || len(m.sent) != 2 {
		t.Fatalf("code = %d, sent %d, stderr = %q", res.code, len(m.sent), res.stderr)
	}
}

func TestRestoreSaysAFailedSendWithoutTheRelaysWordsOrAnAddress(t *testing.T) {
	failing := func(only string) func(string) error {
		return func(to string) error {
			if only != "" && to != only {
				return nil
			}
			return errors.Join(&email.SendError{Code: email.CodeRcpt}, errors.New("550 "+to+" unknown"))
		}
	}
	for name, tc := range map[string]struct {
		only, want string
	}{
		"all": {"", "afloat restore: no one was told about this Restore by mail, because the mail could not be sent (rcpt)."},
		"one": {bobEmail, "afloat restore: 1 of 2 Members could not be told about this Restore by mail (rcpt)."},
	} {
		t.Run(name, func(t *testing.T) {
			tg := newTarget(t, false)
			m := &cliMailer{fail: failing(tc.only)}
			res := tg.restoreMailing(t, mailOn(tg.config(true)), m, bothPasswords(), nil)
			if res.code != 0 {
				t.Fatalf("code = %d, want the load's", res.code)
			}
			if line := lineHolding(res.stderr, "told"); line != tc.want {
				t.Errorf("line = %q, want %q", line, tc.want)
			}
			// The addresses printed are the piped prompt's list, never a failure's.
			after := res.stderr[strings.LastIndex(res.stderr, bobEmail)+len(bobEmail):]
			if strings.Contains(after, "@") || strings.Contains(res.stderr, "550") {
				t.Errorf("stderr = %q", res.stderr)
			}
		})
	}
}

func TestARestoreThatWritesNothingTellsNoOne(t *testing.T) {
	for name, tc := range map[string]struct {
		stdin string
		wrap  func(beginner) beginner
	}{
		"a weak password":     {"short\nshort\n", nil},
		"a commit that fails": {bothPasswords(), func(inner beginner) beginner { return failingCommit{inner} }},
	} {
		t.Run(name, func(t *testing.T) {
			tg := newTarget(t, false)
			m := &cliMailer{}
			res := tg.restoreMailing(t, mailOn(tg.config(true)), m, tc.stdin, tc.wrap)
			if res.code != 1 {
				t.Fatalf("code = %d, stderr = %q", res.code, res.stderr)
			}
			if m.tried != 0 || strings.Contains(res.stderr, noOne) {
				t.Errorf("tried %d, stderr = %q", m.tried, res.stderr)
			}
		})
	}
}

// failingCommit is a database that takes every statement and refuses the commit.
type failingCommit struct{ beginner }

type failingCommitTx struct{ txguard.Tx }

func (t failingCommitTx) Commit() error {
	_ = t.Rollback()
	return errors.New("disk I/O error")
}

func (f failingCommit) Begin(ctx context.Context) (txguard.Tx, error) {
	tx, err := f.beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return failingCommitTx{tx}, nil
}

// lineHolding is the first line of out that holds needle.
func lineHolding(out, needle string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	return ""
}

// interruptedMailer is an operator's Ctrl-C while the relay hangs.
type interruptedMailer struct{ t *testing.T }

func (m interruptedMailer) Send(ctx context.Context, _ email.Message) error {
	if ctx.Err() == nil {
		if err := syscall.Kill(syscall.Getpid(), syscall.SIGINT); err != nil {
			m.t.Error(err)
		}
	}
	select {
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
		m.t.Error("the interrupt did not reach the send")
	}
	return &email.SendError{Code: email.CodeCanceled}
}

func TestAnInterruptDuringTheAlertStillSaysNoOneWasToldAndExitsWithTheLoadsCode(t *testing.T) {
	tg := newTarget(t, true)
	fx := newRestoreFixture(t)
	var stdout, stderr bytes.Buffer
	cfg := mailOn(tg.config(true))
	code := runRestore(context.Background(), []string{fx.path}, restoreEnv{
		stdin: strings.NewReader(bothPasswords()), stdout: &stdout, stderr: &stderr,
		loadConfig: func() (config.Config, error) { return cfg, nil },
		now:        func() time.Time { return restoreNow },
		newMailer:  func(config.Mail) (email.Mailer, error) { return interruptedMailer{t}, nil },
	})
	if code != 0 || !strings.Contains(stderr.String(), noOne) {
		t.Errorf("code = %d, stderr = %q; want 0 and that no one was told", code, stderr.String())
	}
}
