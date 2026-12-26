package httpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/email"
)

// POST /me/mail/send-now (#380, ruling P2) through the session check, the spec
// validator and the generated binding, over a real database and a fake mailer.

const sendBody = `{"current_password":"` + backupsPassword + `"}`

type routeMailer struct {
	mu   sync.Mutex
	to   []string
	fail email.Code
}

func (m *routeMailer) Send(_ context.Context, msg email.Message) error {
	for _, a := range msg.Attachments {
		if _, err := io.Copy(io.Discard, a.Content); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != "" {
		return &email.SendError{Code: m.fail}
	}
	m.to = append(m.to, msg.To)
	return nil
}

func (m *routeMailer) sent() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.to...)
}

func newSendFixture(t *testing.T) (backupsFixture, *routeMailer) {
	t.Helper()
	f := newMailFixture(t)
	m := &routeMailer{}
	f.svc.ConfigureMail(backup.MailConfig{Mailer: m, MaxAttachmentBytes: 20 << 20, SendNowGap: 10 * time.Minute})
	return f, m
}

func (f backupsFixture) sendNow(body string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	return f.send(http.MethodPost, "/me/mail/send-now", body, mutate...)
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d (%s), want %d %s", rec.Code, rec.Body.String(), status, code)
	}
	assertEnvelope(t, rec, code)
}

func TestSendNowWithMailOffIsMailNotEnabledBeforeThePasswordIsLookedAt(t *testing.T) {
	f := newBackupsFixture(t)
	wantCode(t, f.sendNow(`{"current_password":"`+wrongPass+`"}`), http.StatusConflict, "MAIL_NOT_ENABLED")
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent {
		t.Errorf("the password route after it = %d, want 204: MAIL_NOT_ENABLED must not spend an attempt", rec.Code)
	}
}

func TestSendNowNeedsASessionAndAPassword(t *testing.T) {
	f, m := newSendFixture(t)
	rec := f.sendNow(sendBody, func(r *http.Request) { r.Header.Del("Cookie") })
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no session = %d", rec.Code)
	}
	for name, body := range map[string]string{"missing": `{}`, "empty": `{"current_password":""}`} {
		rec := f.sendNow(body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d (%s)", name, rec.Code, rec.Body.String())
		}
	}
	if len(m.sent()) != 0 {
		t.Errorf("sent %v", m.sent())
	}
}

// The password is asked before every refusal about the Household, and on the key
// every password-asking route shares.
func TestSendNowAsksForThePasswordBeforeItsRefusalsOnTheSharedThrottle(t *testing.T) {
	f, _ := newSendFixture(t)
	wantCode(t, f.sendNow(`{"current_password":"`+wrongPass+`"}`), http.StatusForbidden, "INVALID_CURRENT_PASSWORD")
	rec := f.sendNow(sendBody)
	wantCode(t, rec, http.StatusTooManyRequests, "TOO_MANY_ATTEMPTS")
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusTooManyRequests {
		t.Errorf("another password route = %d, want 429: the key is shared", rec.Code)
	}
}

func TestSendNowRefusalsAndItsAnswers(t *testing.T) {
	f, m := newSendFixture(t)
	wantCode(t, f.sendNow(sendBody), http.StatusConflict, "SEND_NOW_NEEDS_PASSPHRASE")
	f.passphraseSet(t, offsitePassphrase)
	wantCode(t, f.sendNow(sendBody), http.StatusConflict, "SEND_NOW_NO_BACKUP")
	f.take(t, http.StatusCreated)

	m.fail = email.CodeRcpt
	rec := f.sendNow(sendBody)
	wantCode(t, rec, http.StatusBadGateway, "SEND_NOW_FAILED")
	if args := argsOf(t, rec); args["reason"] != "rcpt" || len(args) != 1 {
		t.Errorf("args = %v, want reason rcpt", args)
	}
	f.mailIs(t, `{"backup_alerts":true,"backups_by_mail":"off","last_failure":{"at":"2026-12-19T03:04:05.678Z","code":"rcpt"}}`)

	m.fail = ""
	rec = f.sendNow(sendBody)
	want := `{"attached":true,"backup_alerts":true,"backups_by_mail":"off","last_mailed_at":"2026-12-19T03:04:05.678Z"}`
	var got, expected map[string]any
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("send = %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal([]byte(want), &expected)
	if !jsonEqual(got, expected) {
		t.Errorf("answer = %s, want %s", strings.TrimSpace(rec.Body.String()), want)
	}
	if len(m.sent()) != 1 || m.sent()[0] != "a@example.com" {
		t.Errorf("sent %v, want the caller's address alone", m.sent())
	}

	rec = f.sendNow(sendBody)
	wantCode(t, rec, http.StatusTooManyRequests, "SEND_NOW_TOO_SOON")
	if got := rec.Header().Get("Retry-After"); got != "600" {
		t.Errorf("Retry-After = %q, want 600", got)
	}

	f.breakSettingsFile(t)
	wantCode(t, f.sendNow(sendBody), http.StatusConflict, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
}

func jsonEqual(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
