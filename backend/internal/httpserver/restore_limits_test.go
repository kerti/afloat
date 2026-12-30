package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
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
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// The Restore's limits and its preview's instant, as the wire says them (#402).

// ---- the preview's taken_at ---------------------------------------------------

// stagedTakenAt is the taken_at of the one file the staging holds.
func (f backupsFixture) stagedTakenAt(t *testing.T) string {
	t.Helper()
	staged, err := filepath.Glob(filepath.Join(f.dir, "*stage-*"))
	if err != nil || len(staged) != 1 {
		t.Fatalf("staging files = %v (%v), want one", staged, err)
	}
	raw, err := os.Open(staged[0])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	file, err := backup.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	return file.TakenAt
}

// All three inspects answer taken_at to the second, as the lists do, from a file
// that keeps its milliseconds.
func TestEveryInspectAnswersTakenAtInWholeSecondsAndTheFileKeepsTheMilliseconds(t *testing.T) {
	const (
		inFile = "2026-12-19T03:04:05.678Z"
		onWire = "2026-12-19T03:04:05Z"
	)
	f := newBackupsFixture(t)
	f.saved(t)
	taken := f.take(t, http.StatusCreated)
	raw, err := os.ReadFile(filepath.Join(f.dir, taken.Name))
	if err != nil {
		t.Fatal(err)
	}
	f.uploadOffsite(t)

	for _, tc := range []struct {
		name    string
		inspect func() *httptest.ResponseRecorder
	}{
		{"an upload", func() *httptest.ResponseRecorder { return f.upload(t, nil, raw) }},
		{"a stored Backup", func() *httptest.ResponseRecorder {
			return f.send(http.MethodPost, "/restore/inspect/stored", `{"name":"`+taken.Name+`"}`)
		}},
		{"an off-site Backup", func() *httptest.ResponseRecorder { return f.inspectOffsite(taken.Name, nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.inspect()
			if rec.Code != http.StatusOK {
				t.Fatalf("inspect = %d (%s)", rec.Code, rec.Body.String())
			}
			if got := decodeJSON[wirePreview](t, rec).TakenAt; got != onWire {
				t.Errorf("taken_at = %q, want %q", got, onWire)
			}
			if got := f.stagedTakenAt(t); got != inFile {
				t.Errorf("the staged file's taken_at = %q, want %q", got, inFile)
			}
		})
	}
}

// ---- the limits ---------------------------------------------------------------

// restoreFixture is a backupsFixture whose Restore transaction can be slowed
// through the service's Beginner, and whose server can be built with any handler
// Timeout over that one service, so a staging handle from one is good on another.
type restoreFixture struct {
	backupsFixture
	// wipeDelay is how long the transaction's first wipe of the Pockets takes.
	wipeDelay *atomic.Int64
	// onWipe, when set, is called as that wipe starts.
	onWipe *atomic.Pointer[func()]
	server func(handlerTimeout time.Duration, password backup.PasswordVerifier) http.Handler
	auth   *auth.Handlers
	// svcTx and authTx, when set, alter the transaction about to begin: the
	// Restore's own, and the one that renews the restorer's session.
	svcTx, authTx *txSwitch
}

func newRestoreFixture(t *testing.T) restoreFixture {
	t.Helper()
	f := restoreFixture{
		backupsFixture: newBackupsFixture(t), wipeDelay: &atomic.Int64{}, onWipe: &atomic.Pointer[func()]{},
		svcTx: &txSwitch{}, authTx: &txSwitch{},
	}
	f.auth = auth.New(auth.Deps{
		Querier: f.tdb.Queries, Beginner: switchedBeginner{testutil.HookBeginner{Inner: f.tdb.Pool}, f.authTx},
		SessionTTL: 30 * 24 * time.Hour, SessionMaxLifetime: 90 * 24 * time.Hour,
		CookieSecure: true, FirstBackoff: time.Second, MaxBackoff: time.Minute,
	})
	f.svc = backup.NewService(backup.Deps{
		Querier: f.tdb.Queries, Check: f.tdb.QuickCheck, Dir: f.dir, Now: func() time.Time { return backupsNow }, AppVersion: "test",
		Beginner: switchedBeginner{testutil.HookBeginner{Inner: f.tdb.Pool, Raw: f.tdb.DB, Tx: testutil.HookTx{
			Before: func(_ txguard.Tx, query string, _ []any) {
				if strings.Contains(query, testutil.Marker("RestoreWipePockets")) {
					if fn := f.onWipe.Load(); fn != nil {
						(*fn)()
					}
					time.Sleep(time.Duration(f.wipeDelay.Load()))
				}
			},
		}}, f.svcTx},
		OffsiteDir: f.offsite, OffsiteDial: f.s3.Dial,
	})
	startScheduler(t, f.svc)
	f.server = func(handlerTimeout time.Duration, password backup.PasswordVerifier) http.Handler {
		return New(Deps{
			System:         system.New(system.Deps{Querier: f.tdb.Queries, Version: "test", LocalEnabled: true}),
			Auth:           f.auth,
			Backup:         backup.NewHandlers(f.svc, password, f.auth),
			HandlerTimeout: handlerTimeout,
		})
	}
	f.srv = f.server(testHandlerTimeout, f.auth)
	return f
}

// staged takes a Backup, adds a Pocket the Backup does not hold, and inspects
// it: the body of the Restore that would take the Pocket away again.
func (f restoreFixture) staged(t *testing.T) string {
	t.Helper()
	taken := f.take(t, http.StatusCreated)
	f.tdb.CreatePocket(t, f.mine, "Added since")
	rec := f.send(http.MethodPost, "/restore/inspect/stored", `{"name":"`+taken.Name+`"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect = %d (%s)", rec.Code, rec.Body.String())
	}
	body, _ := json.Marshal(map[string]string{"handle": decodeJSON[wirePreview](t, rec).Handle, "current_password": backupsPassword})
	return string(body)
}

// undoBody is the undo the list offers to the session token.
func (f restoreFixture) undoBody(t *testing.T, token string) string {
	t.Helper()
	rec := f.send(http.MethodGet, "/backups", "", as(token))
	var list struct {
		Undo *struct {
			Name string `json:"name"`
		} `json:"undo"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || list.Undo == nil {
		t.Fatalf("no undo offered: %s", rec.Body.String())
	}
	body, _ := json.Marshal(map[string]string{"name": list.Undo.Name, "current_password": backupsPassword})
	return string(body)
}

// post sends body to a real server with the session token, and answers the
// session the answer set, if it set one.
func post(t *testing.T, srv *httptest.Server, token, path, body string) (int, string, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/api"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", auth.SessionCookieName+"="+token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("POST %s: the answer was lost: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("POST %s: the answer was cut: %v", path, err)
	}
	for _, c := range resp.Cookies() {
		if c.Name == auth.SessionCookieName {
			return resp.StatusCode, string(raw), c.Value
		}
	}
	return resp.StatusCode, string(raw), ""
}

// A Restore and its undo that run longer than AFLOAT_HTTP_WRITE_TIMEOUT answer:
// neither the handler Timeout nor the connection's write deadline cuts them.
func TestARestoreAndItsUndoOutlastTheOrdinaryHandlerTimeout(t *testing.T) {
	const ordinary = 500 * time.Millisecond
	f := newRestoreFixture(t)
	restore := f.staged(t)
	before := f.rowsHash(t)

	srv := httptest.NewUnstartedServer(f.server(ordinary, f.auth))
	srv.Config.ReadTimeout = ordinary
	srv.Config.WriteTimeout = ordinary
	// Unset, it would be ReadTimeout, and the connection kept from the Restore
	// could close as the undo goes out on it.
	srv.Config.IdleTimeout = time.Minute
	srv.Start()
	t.Cleanup(srv.Close)

	f.wipeDelay.Store(int64(2 * ordinary))
	status, body, renewed := post(t, srv, backupsToken, "/restore", restore)
	if status != http.StatusOK || renewed == "" {
		t.Fatalf("restore = %d, a new session %t (%s)", status, renewed != "", body)
	}
	restored := f.rowsHash(t)
	if restored == before {
		t.Fatal("the Restore changed no row")
	}
	if status, body, _ := post(t, srv, renewed, "/restore/undo", f.undoBody(t, renewed)); status != http.StatusOK {
		t.Fatalf("undo = %d (%s)", status, body)
	}
	if got := f.rowsHash(t); got != before {
		t.Error("the undo did not give back the rows from before the Restore")
	}
}

// Past RestoreDeadline both answer 409 BACKUP_RETRY and change nothing.
func TestARestoreAndAnUndoPastTheirDeadlineAnswerBackupRetry(t *testing.T) {
	f := newRestoreFixture(t)
	token := backupsToken
	refused := func(what, path, body string) {
		t.Helper()
		before := f.rowsHash(t)
		old := backup.RestoreDeadline
		backup.RestoreDeadline = 100 * time.Millisecond
		f.wipeDelay.Store(int64(300 * time.Millisecond))
		defer func() {
			backup.RestoreDeadline = old
			f.wipeDelay.Store(0)
		}()
		rec := f.send(http.MethodPost, path, body, as(token))
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s = %d, want 409 (%s)", what, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "BACKUP_RETRY")
		if f.rowsHash(t) != before {
			t.Errorf("%s past its deadline changed rows", what)
		}
	}

	restore := f.staged(t)
	refused("a Restore", "/restore", restore)
	rec := f.send(http.MethodPost, "/restore", restore)
	if rec.Code != http.StatusOK {
		t.Fatalf("the same Restore again = %d (%s)", rec.Code, rec.Body.String())
	}
	token = renewedSession(t, rec)
	refused("an undo", "/restore/undo", f.undoBody(t, token))
}

// deadlineSpy records how long the handler of a request has left, at the
// password check, and refuses the password.
type deadlineSpy struct{ left *time.Duration }

func (s deadlineSpy) VerifyCurrentPassword(ctx context.Context, _, _ string, _ uuid.UUID, _ string) auth.CurrentPasswordResult {
	*s.left = 0
	if deadline, ok := ctx.Deadline(); ok {
		*s.left = time.Until(deadline)
	}
	return auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordWrong}
}

// The longer bound is the Restore's and its undo's: the password check of an
// unmarked route still runs under AFLOAT_HTTP_WRITE_TIMEOUT.
func TestOnlyTheRestoreAndItsUndoOutliveTheOrdinaryHandlerBound(t *testing.T) {
	const ordinary = 10 * time.Second
	f := newRestoreFixture(t)
	var left time.Duration
	srv := f.server(ordinary, deadlineSpy{left: &left})

	for _, tc := range []struct {
		path, body string
		bound      time.Duration
	}{
		{"/restore", `{"handle":"h","current_password":"x"}`, backup.TransferHandlerBound},
		{"/restore/undo", `{"name":"` + stubBackupName + `","current_password":"x"}`, backup.TransferHandlerBound},
		{"/offsite/remove", `{"current_password":"x"}`, ordinary},
		{"/backups/passphrase/clear", `{"current_password":"x"}`, ordinary},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api"+tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Cookie", auth.SessionCookieName+"="+backupsToken)
		rec := httptest.NewRecorder()
		left = -1
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s = %d, want the password refused (%s)", tc.path, rec.Code, rec.Body.String())
		}
		if left > tc.bound || left < tc.bound-5*time.Second {
			t.Errorf("%s: the handler had %v left, want about %v", tc.path, left, tc.bound)
		}
	}
}
