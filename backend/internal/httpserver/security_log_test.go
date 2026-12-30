package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/clientip"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The security log lines (#426): one for each Restore, undo, download and
// backup-settings change, and one for each refused current password.

// httptest.NewRequest's RemoteAddr, without its port.
const testPeer = "192.0.2.1"

// secretWrongPassword is a password no User has, recognisable if it ever leaks.
const secretWrongPassword = "zz-wrong-password-marker"

// captureJSON routes the default logger to a sink, one JSON object a line.
func captureJSON(t *testing.T) *logSink {
	t.Helper()
	sink := &logSink{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return sink
}

func securityLines(t *testing.T, sink *logSink) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, raw := range strings.Split(strings.TrimSpace(sink.String()), "\n") {
		if raw == "" {
			continue
		}
		var line map[string]any
		if err := json.Unmarshal([]byte(raw), &line); err != nil {
			t.Fatalf("log line %q: %v", raw, err)
		}
		if line["msg"] == "security event" {
			out = append(out, line)
		}
	}
	return out
}

type wantLine struct {
	event, level, ip string
	// extra are the attributes beyond the ones every line has.
	extra map[string]any
}

// oneLine asserts that the sink holds exactly one security line, with exactly
// these attributes and no other.
func (f backupsFixture) oneLine(t *testing.T, sink *logSink, rec *httptest.ResponseRecorder, want wantLine) {
	t.Helper()
	lines := securityLines(t, sink)
	if len(lines) != 1 {
		t.Fatalf("%d security lines, want one %s: %v", len(lines), want.event, lines)
	}
	got := lines[0]
	all := map[string]any{
		"msg": "security event", "level": want.level, "event": want.event, "ip": want.ip,
		"household_id": f.mine.String(), "user_id": f.userID.String(),
	}
	maps.Copy(all, want.extra)
	if rec != nil {
		all["request_id"] = rec.Header().Get("X-Request-Id")
	} else {
		delete(got, "request_id")
	}
	delete(got, "time")
	if !maps.Equal(got, all) {
		t.Errorf("security line = %v, want %v", got, all)
	}
}

func noSecurityLine(t *testing.T, sink *logSink) {
	t.Helper()
	if lines := securityLines(t, sink); len(lines) != 0 {
		t.Errorf("security lines = %v, want none", lines)
	}
}

// newSecurityFixture is the whole stack with mail on, trusting these proxies.
func newSecurityFixture(t *testing.T, trusted string) restoreFixture {
	t.Helper()
	list, err := clientip.Parse(trusted)
	if err != nil {
		t.Fatalf("Parse(%q): %v", trusted, err)
	}
	f := newMailFixture(t)
	authHandlers := auth.New(auth.Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool,
		SessionTTL: 30 * 24 * time.Hour, SessionMaxLifetime: 90 * 24 * time.Hour,
		CookieSecure: true, FirstBackoff: time.Second, MaxBackoff: time.Minute, TrustedProxies: list,
	})
	f.srv = New(Deps{
		System:         system.New(system.Deps{Querier: f.tdb.Queries, Version: "test", LocalEnabled: true}),
		Auth:           authHandlers,
		Household:      household.New(household.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool}),
		Backup:         backup.NewHandlers(f.svc, authHandlers, authHandlers, backup.WithMailEnabled(true)),
		HandlerTimeout: testHandlerTimeout,
	})
	f.svc.ConfigureMail(backup.MailConfig{Mailer: &routeMailer{}, MaxAttachmentBytes: 20 << 20, SendNowGap: 10 * time.Minute})
	return restoreFixture{backupsFixture: f}
}

func jsonBody(t *testing.T, m map[string]any) string {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func ok(t *testing.T, rec *httptest.ResponseRecorder, status int) *httptest.ResponseRecorder {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (%s)", rec.Code, status, rec.Body.String())
	}
	return rec
}

// act readies what an action needs and answers the request that is the action.
type act func(t *testing.T, f restoreFixture) func(mutate ...func(*http.Request)) *httptest.ResponseRecorder

func request(method, path, payload string) act {
	return func(_ *testing.T, f restoreFixture) func(...func(*http.Request)) *httptest.ResponseRecorder {
		return func(mutate ...func(*http.Request)) *httptest.ResponseRecorder {
			return f.send(method, path, payload, mutate...)
		}
	}
}

type loggedAction struct {
	name   string
	do     act
	status int
	want   wantLine
}

func loggedActions() []loggedAction {
	info := func(event string, extra map[string]any) wantLine {
		return wantLine{event: event, level: "INFO", ip: testPeer, extra: extra}
	}
	warn := func(event string) wantLine { return wantLine{event: event, level: "WARN", ip: testPeer} }
	after := func(prepare func(*testing.T, restoreFixture), then act) act {
		return func(t *testing.T, f restoreFixture) func(...func(*http.Request)) *httptest.ResponseRecorder {
			prepare(t, f)
			return then(t, f)
		}
	}
	passphrase := func(t *testing.T, f restoreFixture) { f.passphraseSet(t, offsitePassphrase) }
	saved := func(t *testing.T, f restoreFixture) { f.saved(t) }
	password := `{"current_password":"` + backupsPassword + `"}`

	return []loggedAction{
		{name: "passphrase set", status: http.StatusOK, want: info("backup_passphrase_changed", nil),
			do: request(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword))},
		{name: "passphrase change", status: http.StatusOK, want: info("backup_passphrase_changed", nil),
			do: after(passphrase, request(http.MethodPut, "/backups/passphrase", passphraseBody("another long passphrase", backupsPassword)))},
		{name: "passphrase clear", status: http.StatusNoContent, want: info("backup_passphrase_cleared", nil),
			do: after(passphrase, request(http.MethodPost, "/backups/passphrase/clear", password))},
		{name: "off-site save", status: http.StatusOK, want: info("offsite_changed", nil),
			do: after(passphrase, request(http.MethodPut, "/offsite", offsiteBody(nil)))},
		{name: "off-site remove", status: http.StatusNoContent, want: info("offsite_removed", nil),
			do: after(saved, request(http.MethodPost, "/offsite/remove", password))},
		{name: "mail on, daily", status: http.StatusOK, want: info("backups_by_mail_turned_on", map[string]any{"mode": "daily"}),
			do: after(passphrase, request(http.MethodPut, "/me/mail", mailBody(true, "daily", backupsPassword)))},
		{name: "mail on, weekly", status: http.StatusOK, want: info("backups_by_mail_turned_on", map[string]any{"mode": "weekly"}),
			do: after(passphrase, request(http.MethodPut, "/me/mail", mailBody(true, "weekly", backupsPassword)))},
		// Its line names the file, which only wantFor knows.
		{name: "download", status: http.StatusOK,
			do: func(t *testing.T, f restoreFixture) func(...func(*http.Request)) *httptest.ResponseRecorder {
				name := f.take(t, http.StatusCreated).Name
				return func(mutate ...func(*http.Request)) *httptest.ResponseRecorder {
					return f.download(name, backupsPassword, mutate...)
				}
			}},
		{name: "restore", status: http.StatusOK, want: warn("restore_confirmed"),
			do: func(t *testing.T, f restoreFixture) func(...func(*http.Request)) *httptest.ResponseRecorder {
				payload := f.staged(t)
				return request(http.MethodPost, "/restore", payload)(t, f)
			}},
		{name: "undo", status: http.StatusOK, want: warn("restore_undone"),
			do: func(t *testing.T, f restoreFixture) func(...func(*http.Request)) *httptest.ResponseRecorder {
				token := renewedSession(t, ok(t, f.send(http.MethodPost, "/restore", f.staged(t)), http.StatusOK))
				payload := f.undoBody(t, token)
				return func(mutate ...func(*http.Request)) *httptest.ResponseRecorder {
					return f.send(http.MethodPost, "/restore/undo", payload, append(mutate, as(token))...)
				}
			}},
	}
}

// wantFor is the action's expected line; a download's names the file it made.
func wantFor(t *testing.T, f restoreFixture, a loggedAction) wantLine {
	t.Helper()
	if a.name != "download" {
		return a.want
	}
	entries, err := os.ReadDir(f.dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("the Backup directory: %v (%v), want the one file", entries, err)
	}
	return wantLine{event: "backup_downloaded", level: "INFO", ip: testPeer, extra: map[string]any{"name": entries[0].Name()}}
}

func TestEachBackupActionLogsOneSecurityLine(t *testing.T) {
	for _, a := range loggedActions() {
		t.Run(a.name, func(t *testing.T) {
			f := newSecurityFixture(t, "")
			do := a.do(t, f)
			want := wantFor(t, f, a)
			sink := captureJSON(t)
			rec := ok(t, do(), a.status)
			f.oneLine(t, sink, rec, want)
		})
	}
}

// The address is clientip's: what a trusted proxy forwarded, and never what an
// untrusted peer says about itself.
func TestTheSecurityLineCarriesTheAddressClientipResolves(t *testing.T) {
	for _, tc := range []struct {
		name, trusted, remote, xff, want string
	}{
		{"behind a trusted proxy", "10.0.0.0/8", "10.0.0.5:4000", "203.0.113.9", "203.0.113.9"},
		{"a forged header from an untrusted peer", "10.0.0.0/8", "198.51.100.7:4000", "203.0.113.9", "198.51.100.7"},
		{"no proxy trusted", "", "198.51.100.7:4000", "203.0.113.9", "198.51.100.7"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSecurityFixture(t, tc.trusted)
			sink := captureJSON(t)
			rec := ok(t, f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword),
				from(tc.remote, tc.xff)), http.StatusOK)
			f.oneLine(t, sink, rec, wantLine{event: "backup_passphrase_changed", level: "INFO", ip: tc.want})

			sink = captureJSON(t)
			rec = ok(t, f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, secretWrongPassword),
				from(tc.remote, tc.xff)), http.StatusForbidden)
			f.oneLine(t, sink, rec, wantLine{event: "backup_passphrase_change_refused", level: "WARN", ip: tc.want,
				extra: map[string]any{"reason": "wrong_password"}})
		})
	}
}

type gatedRequest struct {
	name, method, path, event string
	payload                   func(password string) map[string]any
}

// gatedRequests is every operation that asks for the current password, with a
// body that reaches the password check.
func gatedRequests() []gatedRequest {
	only := func(password string) map[string]any { return map[string]any{"current_password": password} }
	with := func(m map[string]any) func(string) map[string]any {
		return func(password string) map[string]any {
			out := maps.Clone(m)
			out["current_password"] = password
			return out
		}
	}
	stub := with(map[string]any{"name": stubBackupName})
	return []gatedRequest{
		{"download", http.MethodPost, "/backups/download", "backup_download_refused", stub},
		{"restore", http.MethodPost, "/restore", "restore_confirm_refused", with(map[string]any{"handle": uuid.Nil.String()})},
		{"undo", http.MethodPost, "/restore/undo", "restore_undo_refused", stub},
		{"passphrase set", http.MethodPut, "/backups/passphrase", "backup_passphrase_change_refused", with(map[string]any{"passphrase": offsitePassphrase})},
		{"passphrase clear", http.MethodPost, "/backups/passphrase/clear", "backup_passphrase_change_refused", only},
		{"off-site save", http.MethodPut, "/offsite", "offsite_change_refused", func(password string) map[string]any {
			var m map[string]any
			_ = json.Unmarshal([]byte(offsiteBody(map[string]any{"current_password": password})), &m)
			return m
		}},
		{"off-site remove", http.MethodPost, "/offsite/remove", "offsite_change_refused", only},
		{"mail on", http.MethodPut, "/me/mail", "backups_by_mail_change_refused", with(map[string]any{"backup_alerts": true, "backups_by_mail": "daily"})},
		{"send now", http.MethodPost, "/me/mail/send-now", "send_now_refused", only},
		{"password change", http.MethodPost, "/auth/local/change-password", "password_change_refused", with(map[string]any{"new_password": "zz a new password marker"})},
		{"email change", http.MethodPost, "/auth/local/change-email", "email_change_refused", with(map[string]any{"email": "zz-new-address@example.test"})},
	}
}

// A wrong current password logs once, and so does the try the backoff then
// refuses unchecked. The backoff is a second on the real clock and nothing here
// waits for it.
func TestEachRefusedCurrentPasswordLogsOneSecurityLine(t *testing.T) {
	for _, g := range gatedRequests() {
		t.Run(g.name, func(t *testing.T) {
			f := newSecurityFixture(t, "")
			for _, tc := range []struct {
				password, reason string
				status           int
			}{
				{secretWrongPassword, "wrong_password", http.StatusForbidden},
				// Inside the backoff even the right password is not looked at.
				{backupsPassword, "waiting", http.StatusTooManyRequests},
			} {
				sink := captureJSON(t)
				rec := ok(t, f.send(g.method, g.path, jsonBody(t, g.payload(tc.password))), tc.status)
				f.oneLine(t, sink, rec, wantLine{event: g.event, level: "WARN", ip: testPeer, extra: map[string]any{"reason": tc.reason}})
			}
		})
	}
}

func TestAnActionThatDidNotTakeEffectLogsNoSecurityLine(t *testing.T) {
	password := `{"current_password":"` + backupsPassword + `"}`
	put := func(path, payload string) func(restoreFixture) *httptest.ResponseRecorder {
		return func(f restoreFixture) *httptest.ResponseRecorder { return f.send(http.MethodPut, path, payload) }
	}
	post := func(path, payload string) func(restoreFixture) *httptest.ResponseRecorder {
		return func(f restoreFixture) *httptest.ResponseRecorder { return f.send(http.MethodPost, path, payload) }
	}
	nothing := func(*testing.T, restoreFixture) {}
	passphrase := func(t *testing.T, f restoreFixture) { f.passphraseSet(t, offsitePassphrase) }
	saved := func(t *testing.T, f restoreFixture) { f.saved(t) }
	mailOn := func(t *testing.T, f restoreFixture) {
		f.passphraseSet(t, offsitePassphrase)
		ok(t, f.putMail(true, "daily", backupsPassword), http.StatusOK)
	}
	for _, tc := range []struct {
		name    string
		prepare func(*testing.T, restoreFixture)
		do      func(restoreFixture) *httptest.ResponseRecorder
		status  int
	}{
		{"a passphrase too short", nothing, put("/backups/passphrase", passphraseBody("short", backupsPassword)), http.StatusBadRequest},
		{"the same passphrase again", passphrase, put("/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword)), http.StatusOK},
		{"clearing none", nothing, post("/backups/passphrase/clear", password), http.StatusNoContent},
		{"clearing one off-site storage uses", saved, post("/backups/passphrase/clear", password), http.StatusConflict},
		{"a save with no passphrase", nothing, put("/offsite", offsiteBody(nil)), http.StatusConflict},
		{"a save of a bad endpoint", passphrase, put("/offsite", offsiteBody(map[string]any{"endpoint": "not a url"})), http.StatusBadRequest},
		{"a save that cannot list the destination", func(t *testing.T, f restoreFixture) {
			passphrase(t, f)
			f.s3.FailList = &offsite.Error{Category: offsite.CategoryCannotConnect}
		}, put("/offsite", offsiteBody(nil)), http.StatusBadGateway},
		{"the same save again", saved, put("/offsite", offsiteBody(nil)), http.StatusOK},
		{"removing none", nothing, post("/offsite/remove", password), http.StatusNoContent},
		{"a download of no Backup", nothing, post("/backups/download", `{"name":"`+stubBackupName+`","current_password":"`+backupsPassword+`"}`), http.StatusNotFound},
		{"a download with no password", nothing, post("/backups/download", `{"name":"`+stubBackupName+`"}`), http.StatusBadRequest},
		{"a restore of a handle that is gone", nothing, post("/restore", `{"handle":"`+uuid.Nil.String()+`","current_password":"`+backupsPassword+`"}`), http.StatusGone},
		{"an undo that is not offered", nothing, post("/restore/undo", `{"name":"`+stubBackupName+`","current_password":"`+backupsPassword+`"}`), http.StatusGone},
		{"mail on with no password", passphrase, put("/me/mail", mailBody(true, "daily", "")), http.StatusBadRequest},
		{"mail on with no passphrase", nothing, put("/me/mail", mailBody(true, "daily", backupsPassword)), http.StatusConflict},
		{"daily to weekly", mailOn, put("/me/mail", mailBody(true, "weekly", "")), http.StatusOK},
		{"mail off", mailOn, put("/me/mail", mailBody(true, "off", "")), http.StatusOK},
		{"the alerts switch", nothing, put("/me/mail", mailBody(false, "off", "")), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSecurityFixture(t, "")
			tc.prepare(t, f)
			sink := captureJSON(t)
			ok(t, tc.do(f), tc.status)
			noSecurityLine(t, sink)
		})
	}

	t.Run("a restore of a damaged file", func(t *testing.T) {
		f := newSecurityFixture(t, "")
		payload := f.staged(t)
		staged, err := filepath.Glob(filepath.Join(f.dir, backup.TempPrefix+"*"))
		if err != nil || len(staged) != 1 {
			t.Fatalf("staging files = %v (%v), want one", staged, err)
		}
		if err := os.WriteFile(staged[0], []byte("not a Backup any more"), 0o600); err != nil {
			t.Fatal(err)
		}
		sink := captureJSON(t)
		ok(t, f.send(http.MethodPost, "/restore", payload), http.StatusUnprocessableEntity)
		noSecurityLine(t, sink)
	})

	t.Run("a restore that rolls back", func(t *testing.T) {
		f := newRestoreFixture(t)
		payload := f.staged(t)
		rows := f.rowsHash(t)
		f.svcTx.to(func(tx *testutil.HookTx) { tx.FailCommit = true })
		sink := captureJSON(t)
		if rec := f.send(http.MethodPost, "/restore", payload); rec.Code == http.StatusOK {
			t.Fatalf("a Restore whose commit fails = %d (%s)", rec.Code, rec.Body.String())
		}
		if f.rowsHash(t) != rows {
			t.Fatal("setup: the Restore did not roll back")
		}
		noSecurityLine(t, sink)
	})
}

// A Restore and its undo run to the end without their client (#408), and are
// logged with the address the request came from.
func TestARestoreWhoseClientLeftIsStillLogged(t *testing.T) {
	f := newRestoreFixture(t)
	restore := f.staged(t)
	for _, step := range []struct {
		path, event string
		payload     func() string
	}{
		{"/restore", "restore_confirmed", func() string { return restore }},
		{"/restore/undo", "restore_undone", func() string { return f.undoBody(t, backupsToken) }},
	} {
		payload := step.payload()
		sink := captureJSON(t)
		f.leave(t, backupsToken, step.path, payload, nil)
		f.oneLine(t, sink, nil, wantLine{event: step.event, level: "WARN", ip: "127.0.0.1"})
	}
}

// Nothing a Member typed, and nothing of the destination, is in any line the
// server logs while doing all of this.
func TestNoLogLineCarriesANameAnAddressOrASecret(t *testing.T) {
	const (
		name        = "Zz Member Name Marker"
		householdAs = "Zz Household Name Marker"
		address     = "zz-member-address@example.test"
		newAddress  = "zz-new-address@example.test"
		newPassword = "zz a new password marker"
		passphrase  = "zz first passphrase marker"
		second      = "zz second passphrase marker"
		accessKey   = "ZZACCESSKEYMARKER01"
		secretKey   = "zzzz/zzzz+zzzz/mark/zzzz"
		bucket      = "zz-bucket-marker"
		endpoint    = "zz-endpoint-marker.example.test"
		row         = "Zz Pocket Contents Marker"
	)
	f := newSecurityFixture(t, "")
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`UPDATE users SET user_display_name = ?, email = ? WHERE id = ?`, []any{name, address, f.userID.String()}},
		{`UPDATE households SET household_display_name = ? WHERE id = ?`, []any{householdAs, f.mine.String()}},
	} {
		if _, err := f.tdb.DB.ExecContext(context.Background(), stmt.query, stmt.args...); err != nil {
			t.Fatal(err)
		}
	}
	f.tdb.CreatePocket(t, f.mine, row)
	sink := captureJSON(t)

	destination := func(password string) string {
		return offsiteBody(map[string]any{
			"endpoint": "https://" + endpoint, "bucket_name": bucket,
			"access_key_id": accessKey, "secret_access_key": secretKey, "current_password": password,
		})
	}
	password := `{"current_password":"` + backupsPassword + `"}`
	forget := func() {
		if err := f.tdb.Queries.ClearLoginAttempts(context.Background(), []string{auth.CurrentPasswordKey(f.userID)}); err != nil {
			t.Fatal(err)
		}
	}
	// Every gated route refused, and refused again while it waits.
	for _, g := range gatedRequests() {
		payload := g.payload(secretWrongPassword)
		for k, v := range map[string]any{
			"passphrase": passphrase, "endpoint": "https://" + endpoint, "bucket_name": bucket,
			"access_key_id": accessKey, "secret_access_key": secretKey, "email": newAddress, "new_password": newPassword,
		} {
			if _, has := payload[k]; has {
				payload[k] = v
			}
		}
		ok(t, f.send(g.method, g.path, jsonBody(t, payload)), http.StatusForbidden)
		ok(t, f.send(g.method, g.path, jsonBody(t, payload)), http.StatusTooManyRequests)
		forget()
	}

	ok(t, f.send(http.MethodPut, "/backups/passphrase", passphraseBody(passphrase, backupsPassword)), http.StatusOK)
	ok(t, f.send(http.MethodPut, "/backups/passphrase", passphraseBody(second, backupsPassword)), http.StatusOK)
	f.s3.FailList = &offsite.Error{Category: offsite.CategoryCannotConnect}
	ok(t, f.send(http.MethodPut, "/offsite", destination(backupsPassword)), http.StatusBadGateway)
	f.s3.FailList = nil
	ok(t, f.send(http.MethodPut, "/offsite", destination(backupsPassword)), http.StatusOK)
	ok(t, f.send(http.MethodPut, "/me/mail", mailBody(true, "daily", backupsPassword)), http.StatusOK)
	// 200 or 201: the uploader may have taken the Backup first.
	rec := f.send(http.MethodPost, "/backups", "")
	taken := decodeJSON[wireBackup](t, rec)
	ok(t, f.send(http.MethodPost, "/me/mail/send-now", password), http.StatusOK)
	ok(t, f.download(taken.Name, backupsPassword), http.StatusOK)
	f.tdb.CreatePocket(t, f.mine, "Added since")
	inspected := ok(t, f.send(http.MethodPost, "/restore/inspect/stored", `{"name":"`+taken.Name+`"}`), http.StatusOK)
	restore := jsonBody(t, map[string]any{"handle": decodeJSON[wirePreview](t, inspected).Handle, "current_password": backupsPassword})
	token := renewedSession(t, ok(t, f.send(http.MethodPost, "/restore", restore), http.StatusOK))
	undo := f.undoBody(t, token)
	token = renewedSession(t, ok(t, f.send(http.MethodPost, "/restore/undo", undo, as(token)), http.StatusOK))
	ok(t, f.send(http.MethodPut, "/me/mail", mailBody(true, "off", ""), as(token)), http.StatusOK)
	ok(t, f.send(http.MethodPost, "/offsite/remove", password, as(token)), http.StatusNoContent)
	ok(t, f.send(http.MethodPost, "/backups/passphrase/clear", password, as(token)), http.StatusNoContent)

	var events []string
	for _, line := range securityLines(t, sink) {
		events = append(events, line["event"].(string))
	}
	for _, event := range []string{
		"backup_passphrase_changed", "offsite_changed", "backups_by_mail_turned_on", "backup_downloaded",
		"restore_confirmed", "restore_undone", "offsite_removed", "backup_passphrase_cleared",
	} {
		if !slices.Contains(events, event) {
			t.Errorf("setup: no %s line in %v", event, events)
		}
	}
	logged := strings.ToLower(sink.String())
	for _, secret := range []string{
		name, householdAs, address, newAddress, newPassword, backupsPassword, secretWrongPassword,
		passphrase, second, accessKey, secretKey, bucket, endpoint, row, backupsToken, token,
	} {
		if strings.Contains(logged, strings.ToLower(secret)) {
			t.Errorf("%q is in the log", secret)
		}
	}
}
