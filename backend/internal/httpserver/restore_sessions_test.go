package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Who stays signed in after a Restore and its undo (#406, ruled 27 Dec 2026):
// the Member who restored, on a new session, and nobody else of the Household.

// txSwitch alters the next transaction of a switchedBeginner, while it is set.
type txSwitch struct {
	set atomic.Pointer[func(*testutil.HookTx)]
}

func (s *txSwitch) to(fn func(*testutil.HookTx)) { s.set.Store(&fn) }
func (s *txSwitch) off()                         { s.set.Store(nil) }

type switchedBeginner struct {
	testutil.HookBeginner
	sw *txSwitch
}

func (b switchedBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	hooked := b.HookBeginner
	if fn := b.sw.set.Load(); fn != nil {
		(*fn)(&hooked.Tx)
	}
	return hooked.Begin(ctx)
}

const (
	secondDeviceToken   = "the-restorers-other-device"
	otherMemberToken    = "another-member-of-the-household"
	otherHouseholdToken = "a-member-of-another-household"
)

// as sends a request with the session token.
func as(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Cookie", auth.SessionCookieName+"="+token) }
}

func (f backupsFixture) signIn(t *testing.T, userID uuid.UUID, token string, expiresIn time.Duration) {
	t.Helper()
	if _, err := f.tdb.Queries.CreateSession(context.Background(), db.CreateSessionParams{
		ID: auth.HashToken(token), UserID: userID, Now: pgtypeTimestamptz(time.Now()),
		ExpiresAt: pgtypeTimestamptz(time.Now().Add(expiresIn)),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
}

// signedIn asks GET /me with the session token.
func (f backupsFixture) signedIn(t *testing.T, token string) bool {
	t.Helper()
	switch rec := f.send(http.MethodGet, "/me", "", as(token)); rec.Code {
	case http.StatusOK:
		return true
	case http.StatusUnauthorized:
		return false
	default:
		t.Fatalf("GET /me = %d (%s)", rec.Code, rec.Body.String())
		return false
	}
}

// sessionCookies are the session cookies an answer sets.
func sessionCookies(rec *httptest.ResponseRecorder) []*http.Cookie {
	var out []*http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			out = append(out, c)
		}
	}
	return out
}

// renewedSession is the token of the one session cookie an answer sets.
func renewedSession(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	set := sessionCookies(rec)
	if len(set) != 1 {
		t.Fatalf("the answer sets %d session cookies, want 1", len(set))
	}
	c := set[0]
	if len(c.Value) != 43 || c.Path != "/" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode ||
		c.MaxAge != int((30*24*time.Hour)/time.Second) || c.Domain != "" {
		t.Fatalf("the new session cookie is not a sign-in's: path %q, max-age %d, http-only %t, secure %t",
			c.Path, c.MaxAge, c.HttpOnly, c.Secure)
	}
	return c.Value
}

// sessionsOf counts the sessions of a Household's Users.
func (f backupsFixture) sessionsOf(t *testing.T, household uuid.UUID) int {
	t.Helper()
	var n int
	if err := f.tdb.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM sessions s JOIN users u ON u.id = s.user_id WHERE u.household_id = ?1`, household).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// household signs in the restorer's second device, another Member and a Member
// of the other Household, and answers the other Member.
func (f restoreFixture) household(t *testing.T) uuid.UUID {
	t.Helper()
	mate := f.tdb.CreateUser(t, f.mine, "c@example.com", "C")
	f.signIn(t, f.userID, secondDeviceToken, 30*24*time.Hour)
	f.signIn(t, mate, otherMemberToken, 30*24*time.Hour)
	f.signIn(t, f.otherID, otherHouseholdToken, 30*24*time.Hour)
	return mate
}

// onlyTheRestorerIsSignedIn: the new session works; the old one, the second
// device's and the other Member's do not; the other Household's does.
func (f restoreFixture) onlyTheRestorerIsSignedIn(t *testing.T, what, old, renewed string) {
	t.Helper()
	for _, tc := range []struct {
		who, token string
		want       bool
	}{
		{"the restorer's new session", renewed, true},
		{"the restorer's old session", old, false},
		{"the restorer's second device", secondDeviceToken, false},
		{"another Member", otherMemberToken, false},
		{"another Household", otherHouseholdToken, true},
	} {
		if got := f.signedIn(t, tc.token); got != tc.want {
			t.Errorf("after %s, %s is signed in: %t, want %t", what, tc.who, got, tc.want)
		}
	}
	if n := f.sessionsOf(t, f.mine); n != 1 {
		t.Errorf("after %s the Household has %d sessions, want the restorer's new one alone", what, n)
	}
	if n := f.sessionsOf(t, f.other); n != 1 {
		t.Errorf("after %s the other Household has %d sessions, want 1", what, n)
	}
}

func TestARestoreAndItsUndoEndEveryOtherSessionAndRenewTheRestorers(t *testing.T) {
	f := newRestoreFixture(t)
	mate := f.household(t)
	restore := f.staged(t)

	rec := f.send(http.MethodPost, "/restore", restore)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
	}
	renewed := renewedSession(t, rec)
	f.onlyTheRestorerIsSignedIn(t, "a Restore", backupsToken, renewed)

	// The restorer is still offered the undo (undoBody fails when not).
	undo := f.undoBody(t, renewed)

	f.signIn(t, f.userID, secondDeviceToken+"-2", 30*24*time.Hour)
	f.signIn(t, mate, otherMemberToken+"-2", 30*24*time.Hour)
	rec = f.send(http.MethodPost, "/restore/undo", undo, as(renewed))
	if rec.Code != http.StatusOK {
		t.Fatalf("undo = %d (%s)", rec.Code, rec.Body.String())
	}
	again := renewedSession(t, rec)
	f.onlyTheRestorerIsSignedIn(t, "an undo", renewed, again)
	for _, token := range []string{secondDeviceToken + "-2", otherMemberToken + "-2"} {
		if f.signedIn(t, token) {
			t.Error("a session signed in again after the Restore outlived the undo")
		}
	}
}

// A session past half its life is refreshed by the session middleware, which
// sets the OLD token again: the answer must leave the browser holding the new one.
func TestARestoreOnAHalfSpentSessionSetsOnlyTheNewOne(t *testing.T) {
	f := newRestoreFixture(t)
	restore := f.staged(t)
	if err := f.tdb.Queries.TouchSession(context.Background(), db.TouchSessionParams{
		ID: auth.HashToken(backupsToken), Now: pgtypeTimestamptz(time.Now()), ExpiresAt: pgtypeTimestamptz(time.Now().Add(time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	rec := f.send(http.MethodPost, "/restore", restore)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
	}
	if renewed := renewedSession(t, rec); renewed == backupsToken {
		t.Error("the answer sets the old session again")
	}
}

// A Restore or undo that is refused, told to retry or fails ends no session and
// sets none.
func TestARestoreThatDoesNotHappenEndsNoSession(t *testing.T) {
	// The Restore and the undo of a Household whose sessions are all signed in.
	for _, tc := range []struct {
		name   string
		status int
		code   string
		// sabotage returns the body to send and a clean-up.
		sabotage func(t *testing.T, f restoreFixture, body string) (string, func())
	}{
		{"a wrong password", http.StatusForbidden, "INVALID_CURRENT_PASSWORD",
			func(_ *testing.T, _ restoreFixture, body string) (string, func()) {
				return strings.Replace(body, backupsPassword, "not the password", 1), func() {}
			}},
		{"past the deadline", http.StatusConflict, "BACKUP_RETRY",
			func(_ *testing.T, f restoreFixture, body string) (string, func()) {
				old := backup.RestoreDeadline
				backup.RestoreDeadline = 100 * time.Millisecond
				f.wipeDelay.Store(int64(300 * time.Millisecond))
				return body, func() { backup.RestoreDeadline = old; f.wipeDelay.Store(0) }
			}},
		{"a failed commit", http.StatusInternalServerError, "INTERNAL",
			func(_ *testing.T, f restoreFixture, body string) (string, func()) {
				f.svcTx.to(func(tx *testutil.HookTx) { tx.FailCommit = true })
				return body, f.svcTx.off
			}},
		{"the sessions cannot be ended", http.StatusInternalServerError, "INTERNAL",
			func(_ *testing.T, f restoreFixture, body string) (string, func()) {
				f.svcTx.to(func(tx *testutil.HookTx) { tx.FailOn = testutil.Marker("DeleteHouseholdSessionsExcept") })
				return body, f.svcTx.off
			}},
	} {
		for _, op := range []string{"/restore", "/restore/undo"} {
			t.Run(tc.name+" "+op, func(t *testing.T) {
				f := newRestoreFixture(t)
				token := backupsToken
				body := f.staged(t)
				if op == "/restore/undo" {
					rec := f.send(http.MethodPost, "/restore", body)
					if rec.Code != http.StatusOK {
						t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
					}
					token = renewedSession(t, rec)
					body = f.undoBody(t, token)
				}
				f.household(t)
				before := f.sessionsOf(t, f.mine)
				body, restore := tc.sabotage(t, f, body)
				defer restore()

				rec := f.send(http.MethodPost, op, body, as(token))
				wantCode(t, rec, tc.status, tc.code)
				restore()
				f.stillSignedIn(t, rec, before, token)
			})
		}
	}

	t.Run("a refused file", func(t *testing.T) {
		f := newRestoreFixture(t)
		body := f.staged(t)
		f.household(t)
		staged, err := filepath.Glob(filepath.Join(f.dir, "*stage-*"))
		if err != nil || len(staged) != 1 {
			t.Fatalf("staging files = %v (%v), want one", staged, err)
		}
		if err := os.WriteFile(staged[0], []byte("not a Backup any more"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := f.sessionsOf(t, f.mine)
		rec := f.send(http.MethodPost, "/restore", body)
		wantCode(t, rec, http.StatusUnprocessableEntity, "BACKUP_UNREADABLE")
		f.stillSignedIn(t, rec, before, backupsToken)
	})

	t.Run("an undo that is not offered", func(t *testing.T) {
		f := newRestoreFixture(t)
		f.household(t)
		before := f.sessionsOf(t, f.mine)
		rec := f.send(http.MethodPost, "/restore/undo", `{"name":"`+stubBackupName+`","current_password":"`+backupsPassword+`"}`)
		wantCode(t, rec, http.StatusConflict, "RESTORE_UNDO_UNAVAILABLE")
		f.stillSignedIn(t, rec, before, backupsToken)
	})
}

// stillSignedIn: the answer set no session and every session of the Household is
// as it was.
func (f restoreFixture) stillSignedIn(t *testing.T, rec *httptest.ResponseRecorder, before int, token string) {
	t.Helper()
	if n := len(sessionCookies(rec)); n != 0 {
		t.Errorf("the answer sets %d session cookies, want none", n)
	}
	for who, tok := range map[string]string{
		"the restorer": token, "the second device": secondDeviceToken,
		"another Member": otherMemberToken, "another Household": otherHouseholdToken,
	} {
		if !f.signedIn(t, tok) {
			t.Errorf("%s was signed out", who)
		}
	}
	if n := f.sessionsOf(t, f.mine); n != before {
		t.Errorf("the Household has %d sessions, want the %d it had", n, before)
	}
}

// The renewal is after the commit: when it fails the Restore stands and is
// answered as done, and the old session is left as it was.
func TestARenewalThatFailsNeitherFailsTheRestoreNorEndsTheOldSession(t *testing.T) {
	for name, fail := range map[string]func(*testutil.HookTx){
		"the new session is not stored": func(tx *testutil.HookTx) { tx.FailOn = testutil.Marker("CreateSession") },
		"the commit fails":              func(tx *testutil.HookTx) { tx.FailCommit = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newRestoreFixture(t)
			restore := f.staged(t)
			f.household(t)
			before := f.rowsHash(t)

			undo := func(what, path, body string) {
				t.Helper()
				sink := capture(t)
				f.authTx.to(fail)
				defer f.authTx.off()
				rec := f.send(http.MethodPost, path, body)
				if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "pre_restore_backup") {
					t.Fatalf("%s = %d (%s), want it answered as done", what, rec.Code, rec.Body.String())
				}
				if n := len(sessionCookies(rec)); n != 0 {
					t.Errorf("%s sets %d session cookies, want none", what, n)
				}
				if !f.signedIn(t, backupsToken) {
					t.Errorf("after %s the old session does not work", what)
				}
				if f.signedIn(t, secondDeviceToken) || f.signedIn(t, otherMemberToken) {
					t.Errorf("after %s another session of the Household still works", what)
				}
				if n := f.sessionsOf(t, f.mine); n != 1 {
					t.Errorf("after %s the Household has %d sessions, want the old one alone", what, n)
				}
				log := sink.String()
				if !strings.Contains(log, "session was not renewed") {
					t.Errorf("%s: no line says the session was not renewed: %s", what, log)
				}
				if strings.Contains(log, backupsToken) || strings.Contains(log, auth.HashToken(backupsToken)) {
					t.Errorf("%s: the log holds a token or a session id", what)
				}
			}

			undo("a Restore", "/restore", restore)
			if f.rowsHash(t) == before {
				t.Fatal("the Restore changed no row")
			}
			undo("an undo", "/restore/undo", f.undoBody(t, backupsToken))
			if f.rowsHash(t) != before {
				t.Error("the undo did not give back the rows from before the Restore")
			}
		})
	}
}

// A session revoked while the Restore ran (a sign-out, a password change on
// another device) is not brought back by the renewal.
func TestASessionRevokedDuringARestoreIsNotRenewed(t *testing.T) {
	f := newRestoreFixture(t)
	restore := f.staged(t)
	f.authTx.to(func(*testutil.HookTx) {
		if err := f.tdb.Queries.DeleteSession(context.Background(), auth.HashToken(backupsToken)); err != nil {
			t.Error(err)
		}
	})
	rec := f.send(http.MethodPost, "/restore", restore)
	if rec.Code != http.StatusOK {
		t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
	}
	if n := len(sessionCookies(rec)); n != 0 {
		t.Errorf("the answer sets %d session cookies for a session that was revoked", n)
	}
	if n := f.sessionsOf(t, f.mine); n != 0 {
		t.Errorf("the Household has %d sessions, want none", n)
	}
}
