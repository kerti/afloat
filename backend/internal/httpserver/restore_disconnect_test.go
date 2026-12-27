package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/email"
)

// A Restore and its undo, once the password is accepted, run to the end even if
// the client leaves (#408, ruled 27 Dec 2026).

// chanMailer hands each mail it is given to the test.
type chanMailer struct{ sent chan email.Message }

func (m chanMailer) Send(_ context.Context, msg email.Message) error {
	m.sent <- msg
	return nil
}

// leave sends body over a real server and drops the client from inside the
// Restore's transaction, at its first wipe: then, when set, runs once the server
// has seen the client gone. It returns when the handler has ended.
func (f restoreFixture) leave(t *testing.T, token, path, body string, then func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The request's own context, as the server holds it.
	requests := make(chan context.Context, 1)
	served := make(chan struct{})
	h := f.server(testHandlerTimeout, f.auth)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		requests <- r.Context()
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	left := make(chan struct{})
	drop := func() {
		request := <-requests
		cancel()
		select {
		case <-request.Done():
			close(left)
		case <-time.After(10 * time.Second):
			t.Error("the server never saw the client leave")
		}
		if then != nil {
			then()
		}
	}
	f.onWipe.Store(&drop)
	defer f.onWipe.Store(nil)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/api"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", auth.SessionCookieName+"="+token)
	if resp, err := srv.Client().Do(req); err == nil {
		_ = resp.Body.Close()
		t.Fatalf("POST %s answered %d to a client that should have left", path, resp.StatusCode)
	}
	select {
	case <-served:
	case <-time.After(30 * time.Second):
		t.Fatal("the handler never ended")
	}
	select {
	case <-left:
	default:
		t.Fatal("the client never left during the transaction")
	}
}

// restoreRecord is the record the offer to undo is made from, empty when there
// is none.
func (f backupsFixture) restoreRecord(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, "afloat-last-restore-"+f.mine.String()+".json"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestARestoreAndAnUndoRunToTheEndWhenTheClientLeaves(t *testing.T) {
	f := newRestoreFixture(t)
	mail := chanMailer{sent: make(chan email.Message, 8)}
	f.svc.ConfigureMail(backup.MailConfig{Mailer: mail, MaxAttachmentBytes: 20 << 20, SendNowGap: time.Minute})
	alerted := func(what string) {
		t.Helper()
		select {
		case msg := <-mail.sent:
			if msg.To != "a@example.com" {
				t.Errorf("%s alerted %s", what, msg.To)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("%s whose client left sent no Alert", what)
		}
	}
	before := f.rowsHash(t)
	restore := f.staged(t) // adds a Pocket the Backup does not hold
	changed := f.rowsHash(t)
	if changed == before {
		t.Fatal("setup: the rows did not change after the Backup")
	}
	sink := capture(t)

	f.leave(t, backupsToken, "/restore", restore, nil)
	if f.rowsHash(t) != before {
		t.Fatal("a Restore whose client left did not replace the rows with the Backup's")
	}
	record := f.restoreRecord(t)
	if record == "" {
		t.Fatal("a Restore whose client left wrote no undo record")
	}
	alerted("a Restore")
	// The renewal happened too: the old session is over, and there is one new one
	// whose cookie nobody received.
	if f.signedIn(t, backupsToken) || f.sessionsOf(t, f.mine) != 1 {
		t.Errorf("a Restore whose client left did not renew the restorer's session")
	}

	// The Member comes back, signs in and is offered the undo.
	const back = "signed-in-again"
	f.signIn(t, f.userID, back, 30*24*time.Hour)
	f.leave(t, back, "/restore/undo", f.undoBody(t, back), nil)
	if f.rowsHash(t) != changed {
		t.Fatal("an undo whose client left did not give back the rows")
	}
	if got := f.restoreRecord(t); got == "" || got == record {
		t.Error("an undo whose client left wrote no record of its own")
	}
	alerted("an undo")
	if f.signedIn(t, back) {
		t.Error("an undo whose client left did not renew the restorer's session")
	}
	if log := sink.String(); strings.Contains(log, "level=ERROR") {
		t.Errorf("a client that left was logged as an error: %s", log)
	}
}

// The transaction keeps its deadline whether or not the client is still there.
func TestARestoreWhoseClientLeftStillRollsBackPastItsDeadline(t *testing.T) {
	f := newRestoreFixture(t)
	restore := f.staged(t)
	changed := f.rowsHash(t)
	old := backup.RestoreDeadline
	// Long enough for a slow machine to reach the first wipe within it.
	backup.RestoreDeadline = 2 * time.Second
	t.Cleanup(func() { backup.RestoreDeadline = old })

	// The deadline is what is under test, so it has to pass.
	f.leave(t, backupsToken, "/restore", restore, func() { time.Sleep(2500 * time.Millisecond) })
	if f.rowsHash(t) != changed {
		t.Error("a Restore past its deadline changed rows")
	}
	if f.restoreRecord(t) != "" {
		t.Error("a Restore past its deadline left an undo record")
	}
	if !f.signedIn(t, backupsToken) {
		t.Error("a Restore past its deadline ended the session")
	}
}

// leavingVerifier proves the password and then drops the client, before the
// answer reaches the handler.
type leavingVerifier struct {
	inner backup.PasswordVerifier
	leave context.CancelFunc
}

func (v leavingVerifier) VerifyCurrentPassword(ctx context.Context, op string, userID uuid.UUID, password string) auth.CurrentPasswordResult {
	result := v.inner.VerifyCurrentPassword(ctx, op, userID, password)
	v.leave()
	return result
}

func TestAClientThatLeavesBeforeItsPasswordIsAcceptedStartsNothing(t *testing.T) {
	for _, op := range []string{"/restore", "/restore/undo"} {
		t.Run(op, func(t *testing.T) {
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
			before, record := f.rowsHash(t), f.restoreRecord(t)
			files, err := os.ReadDir(f.dir)
			if err != nil {
				t.Fatal(err)
			}
			sink := capture(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			f.srv = f.server(testHandlerTimeout, leavingVerifier{inner: f.auth, leave: cancel})

			rec := f.send(http.MethodPost, op, body, as(token), func(r *http.Request) { *r = *r.WithContext(ctx) })
			wantCode(t, rec, http.StatusInternalServerError, "INTERNAL")
			if f.rowsHash(t) != before || f.restoreRecord(t) != record {
				t.Error("a client gone before its password was accepted changed something")
			}
			if after, err := os.ReadDir(f.dir); err != nil || len(after) != len(files) {
				t.Errorf("the backup directory holds %d files, had %d (%v)", len(after), len(files), err)
			}
			if !f.signedIn(t, token) {
				t.Error("its session ended")
			}
			if log := sink.String(); !strings.Contains(log, "client left") || strings.Contains(log, "level=ERROR") {
				t.Errorf("log = %s, want a Warn that the client left", log)
			}
		})
	}
}
