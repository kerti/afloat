package httpserver

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/system"
)

// Take a Backup now has a ceiling of its own (#433): a press whose visit runs
// past AFLOAT_HTTP_WRITE_TIMEOUT still gets its real answer.

// pressServer is the whole stack under a real http.Server whose handler Timeout
// and connection deadlines are all ordinary, with onCheck run inside the visit
// of a press that is about to write. No connection is held while it runs.
func pressServer(t *testing.T, ordinary time.Duration, onCheck func()) *httptest.Server {
	t.Helper()
	f := newBackupsFixture(t)
	authHandlers := auth.New(auth.Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool,
		SessionTTL: 30 * 24 * time.Hour, SessionMaxLifetime: 90 * 24 * time.Hour,
		CookieSecure: true, FirstBackoff: time.Second, MaxBackoff: time.Minute,
	})
	svc := backup.NewService(backup.Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: func() time.Time { return backupsNow }, AppVersion: "test",
		Check: func(ctx context.Context) error {
			onCheck()
			return f.tdb.QuickCheck(ctx)
		},
		OffsiteDir: f.offsite, OffsiteDial: f.s3.Dial,
	})
	startScheduler(t, svc)

	srv := httptest.NewUnstartedServer(New(Deps{
		System:         system.New(system.Deps{Querier: f.tdb.Queries, Version: "test", LocalEnabled: true}),
		Auth:           authHandlers,
		Household:      household.New(household.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool}),
		Backup:         backup.NewHandlers(svc, authHandlers, authHandlers),
		HandlerTimeout: ordinary,
	}))
	srv.Config.ReadTimeout = ordinary
	srv.Config.WriteTimeout = ordinary
	srv.Config.IdleTimeout = time.Minute
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

// Neither the handler Timeout nor the connection's own deadlines cut a press
// off at AFLOAT_HTTP_WRITE_TIMEOUT. The contract declares no body for it, and
// one sent anyway is left unread, which keeps the server's read deadline armed.
func TestAPressOutlastsTheOrdinaryTimeouts(t *testing.T) {
	const ordinary = 500 * time.Millisecond
	for name, body := range map[string]string{"no body": "", "a body nothing reads": "{}"} {
		t.Run(name, func(t *testing.T) {
			srv := pressServer(t, ordinary, func() { time.Sleep(2 * ordinary) })

			status, answer, _ := post(t, srv, backupsToken, "/backups", body)

			if status != http.StatusCreated {
				t.Fatalf("status = %d, want 201 (%s)", status, answer)
			}
		})
	}
}

// At its own ceiling a press answers as a cut-off wait does, and the answer
// still gets out. It does not say that nothing was written: the visit goes on,
// and the Backup is there for the next press to find.
func TestAPressAtItsCeilingAnswers500AndItsBackupIsStillWritten(t *testing.T) {
	lowered(t, &backup.PressHandlerBound, 500*time.Millisecond)
	held := make(chan struct{})
	release := sync.OnceFunc(func() { close(held) })
	srv := pressServer(t, 200*time.Millisecond, func() { <-held })
	// Registered last, so it runs first: the scheduler cannot stop while held.
	t.Cleanup(release)

	status, answer, _ := post(t, srv, backupsToken, "/backups", "")
	if status != http.StatusInternalServerError || !strings.Contains(answer, `"INTERNAL"`) {
		t.Fatalf("at the ceiling: %d (%s), want 500 INTERNAL", status, answer)
	}

	release()
	backup.PressHandlerBound = 10 * time.Second
	// A press of its own visit, queued behind the one that was cut off: 200 says
	// that one wrote the Backup.
	if status, answer, _ := post(t, srv, backupsToken, "/backups", ""); status != http.StatusOK {
		t.Fatalf("the next press: %d (%s), want 200, nothing new", status, answer)
	}
}
