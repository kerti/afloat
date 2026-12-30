package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
)

// A Restore or an undo whose session ended while it waited is refused, and
// changes nothing (#406, ruled 27 Dec 2026).

// heldPassword accepts the password of one User, and holds that request until
// released: a Restore that is past its password and not yet at its transaction.
type heldPassword struct {
	inner            backup.PasswordVerifier
	who              uuid.UUID
	arrived, release chan struct{}
}

func (p heldPassword) VerifyCurrentPassword(ctx context.Context, op, refusedEvent string, userID uuid.UUID, password string) auth.CurrentPasswordResult {
	if userID != p.who {
		return p.inner.VerifyCurrentPassword(ctx, op, refusedEvent, userID, password)
	}
	close(p.arrived)
	<-p.release
	return auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordVerified}
}

// whileWaiting sends the request, runs meanwhile once its password is accepted,
// and answers what the request got in the end.
func (f *restoreFixture) whileWaiting(t *testing.T, who uuid.UUID, token, path, body string, meanwhile func()) *httptest.ResponseRecorder {
	t.Helper()
	p := heldPassword{inner: f.auth, who: who, arrived: make(chan struct{}), release: make(chan struct{})}
	held := f.server(testHandlerTimeout, p)
	done := make(chan *httptest.ResponseRecorder, 1)
	waiting := f.backupsFixture
	waiting.srv = held
	go func() { done <- waiting.send(http.MethodPost, path, body, as(token)) }()
	select {
	case <-p.arrived:
	case rec := <-done:
		t.Fatalf("POST %s answered %d (%s) before its password was checked", path, rec.Code, rec.Body.String())
	}
	func() {
		defer close(p.release)
		meanwhile()
	}()
	select {
	case rec := <-done:
		return rec
	case <-time.After(30 * time.Second):
		t.Fatalf("POST %s never answered", path)
		return nil
	}
}

// Two Members restore at once. The first ends the second's session; the second,
// already past its password, must not replace the first's rows or end the
// session the first was just given.
func TestARestoreQueuedBehindAnotherMembersIsRefused(t *testing.T) {
	f := newRestoreFixture(t)
	mate := f.household(t)
	first := f.staged(t)
	second := f.stagedBy(t, otherMemberToken)

	var renewed, rows, record string
	var files int
	rec := f.whileWaiting(t, mate, otherMemberToken, "/restore", second, func() {
		done := f.send(http.MethodPost, "/restore", first)
		if done.Code != http.StatusOK {
			t.Fatalf("the first Restore = %d (%s)", done.Code, done.Body.String())
		}
		renewed = renewedSession(t, done)
		f.tdb.CreatePocket(t, f.mine, "Added after the first Restore")
		rows, record, files = f.rowsHash(t), f.restoreRecord(t), f.preRestoreFiles(t)
	})

	wantCode(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")
	if n := len(sessionCookies(rec)); n != 0 {
		t.Errorf("the refusal sets %d session cookies, want none", n)
	}
	if f.rowsHash(t) != rows {
		t.Error("the refused Restore replaced rows")
	}
	if f.restoreRecord(t) != record {
		t.Error("the refused Restore changed the first one's undo record")
	}
	if n := f.preRestoreFiles(t); n != files {
		t.Errorf("the refused Restore left %d pre-restore Backups, want the %d there were", n, files)
	}
	f.onlyTheRestorerIsSignedIn(t, "a refused second Restore", backupsToken, renewed)
}

// The Member's password changes on another device while their Restore waits: the
// change ends the session that asked, and so the Restore.
func TestARestoreWaitingWhenThePasswordChangesIsRefused(t *testing.T) {
	for _, op := range []string{"/restore", "/restore/undo"} {
		t.Run(op, func(t *testing.T) {
			f := newRestoreFixture(t)
			token, body := backupsToken, f.staged(t)
			if op == "/restore/undo" {
				rec := f.send(http.MethodPost, "/restore", body)
				if rec.Code != http.StatusOK {
					t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
				}
				token = renewedSession(t, rec)
				body = f.undoBody(t, token)
			}
			f.household(t)
			rows, record := f.rowsHash(t), f.restoreRecord(t)

			var changed string
			rec := f.whileWaiting(t, f.userID, token, op, body, func() {
				done := f.send(http.MethodPost, "/auth/local/change-password",
					`{"current_password":"`+backupsPassword+`","new_password":"an entirely new passphrase"}`, as(secondDeviceToken))
				if done.Code >= 300 {
					t.Fatalf("change-password = %d (%s)", done.Code, done.Body.String())
				}
				changed = renewedSession(t, done)
			})

			wantCode(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")
			if n := len(sessionCookies(rec)); n != 0 {
				t.Errorf("the refusal sets %d session cookies, want none", n)
			}
			if f.rowsHash(t) != rows {
				t.Error("the refused request replaced rows")
			}
			if f.restoreRecord(t) != record {
				t.Error("the refused request changed the undo record")
			}
			for who, tok := range map[string]string{
				"the device that changed the password": changed, "another Member": otherMemberToken,
				"another Household": otherHouseholdToken,
			} {
				if !f.signedIn(t, tok) {
					t.Errorf("%s was signed out", who)
				}
			}
			if f.signedIn(t, token) {
				t.Error("the session that the password change ended works again")
			}
		})
	}
}

// An undo that waits asks about its session before it asks about its offer: a
// Member signed out meanwhile is told so, and the record is left as it is, even
// where the offer is over too.
func TestAnUndoWhoseSessionEndedIsNotAskedAboutItsOffer(t *testing.T) {
	for name, tc := range map[string]struct {
		meanwhile func(t *testing.T, f restoreFixture, token string)
	}{
		"another Member's undo came first": {func(t *testing.T, f restoreFixture, token string) {
			if rec := f.send(http.MethodPost, "/restore/undo", f.undoBody(t, token), as(token)); rec.Code != http.StatusOK {
				t.Fatalf("the first undo = %d (%s)", rec.Code, rec.Body.String())
			}
		}},
		"signed out, and the rows changed": {func(t *testing.T, f restoreFixture, _ string) {
			if err := f.tdb.Queries.DeleteSession(context.Background(), auth.HashToken(otherMemberToken)); err != nil {
				t.Fatal(err)
			}
			f.tdb.CreatePocket(t, f.mine, "Added since the Restore")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newRestoreFixture(t)
			mate := f.tdb.CreateUser(t, f.mine, "c@example.com", "C")
			rec := f.send(http.MethodPost, "/restore", f.staged(t))
			if rec.Code != http.StatusOK {
				t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
			}
			token := renewedSession(t, rec)
			f.signIn(t, mate, otherMemberToken, 30*24*time.Hour)

			var rows, record string
			rec = f.whileWaiting(t, mate, otherMemberToken, "/restore/undo", f.undoBody(t, otherMemberToken), func() {
				tc.meanwhile(t, f, token)
				rows, record = f.rowsHash(t), f.restoreRecord(t)
			})
			wantCode(t, rec, http.StatusUnauthorized, "UNAUTHORIZED")
			if record == "" {
				t.Fatal("setup: there is no undo record to keep")
			}
			if f.rowsHash(t) != rows || f.restoreRecord(t) != record {
				t.Error("the refused undo changed the rows or the undo record")
			}
		})
	}
}

func (f restoreFixture) preRestoreFiles(t *testing.T) int {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(f.dir, "*-pre-restore-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(found)
}

// stagedBy inspects the newest listed Backup as the session's Member, and is the
// body of their Restore.
func (f restoreFixture) stagedBy(t *testing.T, token string) string {
	t.Helper()
	rec := f.send(http.MethodGet, "/backups", "", as(token))
	var list struct{ Items []wireBackup }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Items) == 0 {
		t.Fatalf("GET /backups = %d (%v, %s)", rec.Code, err, rec.Body.String())
	}
	rec = f.send(http.MethodPost, "/restore/inspect/stored", `{"name":"`+list.Items[0].Name+`"}`, as(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect = %d (%s)", rec.Code, rec.Body.String())
	}
	body, err := json.Marshal(map[string]string{
		"handle": decodeJSON[wirePreview](t, rec).Handle, "current_password": backupsPassword,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
