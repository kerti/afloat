package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/backup"
)

// The caller's own mail settings (#378, rulings L1 to L5): GET and PUT /me/mail,
// through the session check, the spec validator and the generated binding, over
// a real database.

const (
	defaultMail = `{"backup_alerts":true,"backups_by_mail":"off"}`
	wrongPass   = "not the password"
)

func newMailFixture(t *testing.T) backupsFixture {
	t.Helper()
	return newBackupsFixtureWith(t, backup.WithMailEnabled(true))
}

type wireMail struct {
	BackupAlerts  bool   `json:"backup_alerts"`
	BackupsByMail string `json:"backups_by_mail"`
	LastMailedAt  string `json:"last_mailed_at"`
	LastFailure   *struct {
		Code string `json:"code"`
		At   string `json:"at"`
	} `json:"last_failure"`
}

func mailBody(alerts bool, mode, password string) string {
	m := map[string]any{"backup_alerts": alerts, "backups_by_mail": mode}
	if password != "" {
		m["current_password"] = password
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func (f backupsFixture) putMail(alerts bool, mode, password string) *httptest.ResponseRecorder {
	return f.send(http.MethodPut, "/me/mail", mailBody(alerts, mode, password))
}

func (f backupsFixture) mailIs(t *testing.T, want string) {
	t.Helper()
	rec := f.send(http.MethodGet, "/me/mail", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Errorf("GET /me/mail = %d %s, want %s", rec.Code, rec.Body.String(), want)
	}
}

func (f backupsFixture) rowsOfMail(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM mail_settings`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// ---- mail off ----

func TestWithMailOffBothRoutesAreMailNotEnabledAndTheAnswerDoesNotLookAtThePassword(t *testing.T) {
	f := newBackupsFixture(t) // mail is off unless the operator set a host
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"get":                       f.send(http.MethodGet, "/me/mail", ""),
		"put":                       f.putMail(true, "off", ""),
		"put turning on":            f.putMail(true, "daily", ""),
		"put with a wrong password": f.putMail(true, "daily", wrongPass),
	} {
		if rec.Code != http.StatusConflict {
			t.Errorf("%s = %d (%s), want 409", name, rec.Code, rec.Body.String())
			continue
		}
		assertEnvelope(t, rec, "MAIL_NOT_ENABLED")
	}
	// A wrong password sent while mail is off armed nothing.
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent {
		t.Errorf("the password route after them = %d, want 204: MAIL_NOT_ENABLED must not spend an attempt", rec.Code)
	}
	if f.rowsOfMail(t) != 0 {
		t.Error("a refused write made a row")
	}
}

// ---- read ----

func TestAMemberWithNoRowReadsTheDefaultsAndNothingIsWritten(t *testing.T) {
	f := newMailFixture(t)
	f.mailIs(t, defaultMail)
	if f.rowsOfMail(t) != 0 {
		t.Error("a read made a row")
	}
}

func TestTheMarksAreReadBackAsTheLastMailedInstantAndTheLastFailure(t *testing.T) {
	f := newMailFixture(t)
	if rec := f.putMail(true, "off", ""); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	if _, err := f.tdb.DB.ExecContext(context.Background(),
		`UPDATE mail_settings SET last_mailed_hash12 = '0123456789ab', last_mailed_at = '2026-12-20T01:02:03.456Z',
		 last_failure_code = 'dial', last_failure_at = '2026-12-21T04:05:06.789Z' WHERE user_id = ?1`, f.userID); err != nil {
		t.Fatal(err)
	}
	f.mailIs(t, `{"backup_alerts":true,"backups_by_mail":"off","last_failure":{"at":"2026-12-21T04:05:06.789Z","code":"dial"},"last_mailed_at":"2026-12-20T01:02:03.456Z"}`)
}

func TestTheMailRoutesNeedASession(t *testing.T) {
	f := newMailFixture(t)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		body := ""
		if method == http.MethodPut {
			body = mailBody(true, "off", "")
		}
		rec := f.send(method, "/me/mail", body, func(r *http.Request) { r.Header.Del("Cookie") })
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d, want 401", method, rec.Code)
		}
	}
}

// ---- write: L1 and L2, the password ----

func TestSwitchingAlertsOffNeedsNoPasswordAndAnswersTheGetsShape(t *testing.T) {
	f := newMailFixture(t)
	rec := f.putMail(false, "off", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"backup_alerts":false,"backups_by_mail":"off"}` {
		t.Fatalf("PUT = %d %s", rec.Code, rec.Body.String())
	}
	f.mailIs(t, `{"backup_alerts":false,"backups_by_mail":"off"}`)
	if f.rowsOfMail(t) != 1 {
		t.Errorf("rows = %d, want 1", f.rowsOfMail(t))
	}
}

func TestTurningBackupsByMailOnNeedsThePasswordAMissingOneIsRequiredOnTheField(t *testing.T) {
	f := newMailFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	for name, body := range map[string]string{
		"missing": mailBody(true, "daily", ""),
		"empty":   `{"backup_alerts":true,"backups_by_mail":"weekly","current_password":""}`,
	} {
		rec := f.send(http.MethodPut, "/me/mail", body)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s = %d (%s)", name, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "VALIDATION")
		if args := argsOf(t, rec); args["field"] != "current_password" || args["rule"] != "required" {
			t.Errorf("%s: args = %v, want current_password required", name, args)
		}
	}
	f.mailIs(t, defaultMail)
	// A missing password attempts nothing: the right one is not throttled.
	if rec := f.putMail(true, "daily", backupsPassword); rec.Code != http.StatusOK {
		t.Errorf("turning on with the password = %d (%s)", rec.Code, rec.Body.String())
	}
	f.mailIs(t, `{"backup_alerts":true,"backups_by_mail":"daily"}`)
}

func TestDailyToWeeklyAndOffNeedNoPasswordAndAnyPasswordSentWithThemIsIgnored(t *testing.T) {
	f := newMailFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	if rec := f.putMail(true, "daily", backupsPassword); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	for _, c := range []struct{ mode, password string }{
		{"weekly", ""}, {"daily", ""}, {"weekly", wrongPass}, {"off", ""},
	} {
		rec := f.putMail(true, c.mode, c.password)
		if rec.Code != http.StatusOK || decodeJSON[wireMail](t, rec).BackupsByMail != c.mode {
			t.Errorf("to %s (password %q) = %d (%s)", c.mode, c.password, rec.Code, rec.Body.String())
		}
	}
	// The wrong password that was ignored attempted nothing.
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent {
		t.Errorf("clear after an ignored wrong password = %d (%s), want 204", rec.Code, rec.Body.String())
	}
}

// The off-site writes and /backups/passphrase check the password on one key, and
// so does turning Backups by mail on (L1): a wrong guess on any of them arms it
// for all.
func TestTheMailPasswordIsCheckedOnTheSharedThrottleKey(t *testing.T) {
	f := newMailFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	rec := f.putMail(true, "daily", wrongPass)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("a wrong password = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")
	f.mailIs(t, defaultMail)
	for name, again := range map[string]struct{ method, path, body string }{
		"mail":        {http.MethodPut, "/me/mail", mailBody(true, "daily", backupsPassword)},
		"set":         {http.MethodPut, "/backups/passphrase", passphraseBody(secondPassphrase, backupsPassword)},
		"clear":       {http.MethodPost, "/backups/passphrase/clear", clearBody},
		"remove":      {http.MethodPost, "/offsite/remove", clearBody},
		"change":      {http.MethodPost, "/auth/local/change-password", `{"current_password":"` + backupsPassword + `","new_password":"tikus putih di lumbung"}`},
		"change-mail": {http.MethodPost, "/auth/local/change-email", `{"current_password":"` + backupsPassword + `","email":"new@example.com"}`},
	} {
		rec := f.send(again.method, again.path, again.body)
		if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s after a failed turn-on = %d, want 429 with Retry-After", name, rec.Code)
			continue
		}
		assertEnvelope(t, rec, "TOO_MANY_ATTEMPTS")
		if ra, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || ra < 1 {
			t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
		}
	}
	f.mailIs(t, defaultMail)
}

func TestAWrongGuessElsewhereThrottlesTurningOnToo(t *testing.T) {
	f := newMailFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", `{"current_password":"`+wrongPass+`"}`); rec.Code != http.StatusForbidden {
		t.Fatalf("setup = %d", rec.Code)
	}
	if rec := f.putMail(true, "daily", backupsPassword); rec.Code != http.StatusTooManyRequests {
		t.Errorf("turn-on inside the window = %d (%s), want 429", rec.Code, rec.Body.String())
	}
	// Switching alerts needs no password and so is not throttled.
	if rec := f.putMail(false, "off", ""); rec.Code != http.StatusOK {
		t.Errorf("the alerts switch inside the window = %d, want 200", rec.Code)
	}
}

// ---- write: L3, the passphrase, and the order ----

func TestTurningOnWithNoBackupPassphraseIsRefusedAfterThePassword(t *testing.T) {
	f := newMailFixture(t)
	// With a wrong password the password's refusal comes first.
	rec := f.putMail(true, "daily", wrongPass)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong password, no passphrase = %d (%s), want 403", rec.Code, rec.Body.String())
	}
}

func TestTurningOnWithNoBackupPassphraseIsBackupsByMailNeedsPassphrase(t *testing.T) {
	f := newMailFixture(t)
	rec := f.putMail(false, "weekly", backupsPassword)
	if rec.Code != http.StatusConflict {
		t.Fatalf("= %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUPS_BY_MAIL_NEEDS_PASSPHRASE")
	if f.rowsOfMail(t) != 0 {
		t.Error("a refused turn-on wrote, the alerts switch included")
	}
	f.mailIs(t, defaultMail)
}

func TestTurningOnWithAnUnreadableSettingsFileIsTheFilesCode(t *testing.T) {
	f := newMailFixture(t)
	f.breakSettingsFile(t)
	rec := f.putMail(true, "daily", backupsPassword)
	if rec.Code != http.StatusConflict {
		t.Fatalf("= %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
	// Turning off, and the alerts switch, never read the file.
	if rec := f.putMail(false, "off", ""); rec.Code != http.StatusOK {
		t.Errorf("the alerts switch with an unreadable file = %d", rec.Code)
	}
	if f.settingsBytes() != "{{{" {
		t.Error("the unreadable file was written over")
	}
}

func TestABodyOfAnotherShapeIsTheValidatorsAndNamesNoUser(t *testing.T) {
	f := newMailFixture(t)
	for name, body := range map[string]string{
		"an unknown mode":        `{"backup_alerts":true,"backups_by_mail":"hourly"}`,
		"no mode":                `{"backup_alerts":true}`,
		"no alerts":              `{"backups_by_mail":"off"}`,
		"a User id":              `{"backup_alerts":true,"backups_by_mail":"off","user_id":"` + uuid.NewString() + `"}`,
		"the marks":              `{"backup_alerts":true,"backups_by_mail":"off","last_mailed_at":"2026-12-20T01:02:03.456Z"}`,
		"a string for the alert": `{"backup_alerts":"yes","backups_by_mail":"off"}`,
		"a null mode":            `{"backup_alerts":true,"backups_by_mail":null}`,
	} {
		rec := f.send(http.MethodPut, "/me/mail", body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d (%s), want 400", name, rec.Code, rec.Body.String())
		}
	}
	if f.rowsOfMail(t) != 0 {
		t.Error("a refused body wrote")
	}
}

// ---- only the caller's own ----

func TestAWriteTouchesOnlyTheCallersRowAndNeverAnotherHouseholds(t *testing.T) {
	f := newMailFixture(t)
	if _, err := f.tdb.DB.ExecContext(context.Background(),
		`INSERT INTO mail_settings (user_id, household_id, backup_alerts, backups_by_mail) VALUES (?1, ?2, 0, 'weekly')`, f.otherID, f.other); err != nil {
		t.Fatal(err)
	}
	if rec := f.putMail(true, "off", ""); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	var alerts int
	var mode string
	if err := f.tdb.DB.QueryRowContext(context.Background(),
		`SELECT backup_alerts, backups_by_mail FROM mail_settings WHERE user_id = ?1`, f.otherID).Scan(&alerts, &mode); err != nil || alerts != 0 || mode != "weekly" {
		t.Errorf("the other Household's Member: alerts %d, mode %s (%v); want 0 and weekly", alerts, mode, err)
	}
	// And the caller reads only their own.
	f.mailIs(t, defaultMail)
}

// ---- M1: a write never moves the change hash ----

func TestMailSettingsWritesNeverMakeTheHouseholdLookChanged(t *testing.T) {
	f := newMailFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	f.take(t, http.StatusCreated)
	for _, rec := range []*httptest.ResponseRecorder{
		f.putMail(false, "off", ""),
		f.putMail(false, "daily", backupsPassword),
		f.putMail(true, "weekly", ""),
		f.putMail(true, "off", ""),
	} {
		if rec.Code != http.StatusOK {
			t.Fatalf("setup = %d (%s)", rec.Code, rec.Body.String())
		}
	}
	// 200, not 201: the Household's rows are still those of the newest Backup.
	f.take(t, http.StatusOK)
}

// ---- M17 through the route ----

func TestClearingThePassphraseIsRefusedWhileAMemberHasBackupsByMailOn(t *testing.T) {
	f := newMailFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	if rec := f.putMail(true, "daily", backupsPassword); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	before := f.settingsBytes()
	rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody)
	if rec.Code != http.StatusConflict {
		t.Fatalf("clear = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_PASSPHRASE_USED_BY_MAIL")
	if f.settingsBytes() != before {
		t.Error("a refused clear changed the file")
	}
	if rec := f.putMail(true, "off", ""); rec.Code != http.StatusOK {
		t.Fatal(rec.Body.String())
	}
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent {
		t.Errorf("clear after turning mail off = %d (%s)", rec.Code, rec.Body.String())
	}
}
