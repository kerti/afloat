package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

const (
	backupsToken    = "a-session-token-for-the-backup-tests"
	backupsPassword = "kucing oranye di atap"
)

// The injected clock the Backup tests run on: a fixed instant, so a name is exact.
var backupsNow = time.Date(2026, 12, 19, 3, 4, 5, 678*int(time.Millisecond), time.UTC)

// backupsFixture is the whole stack over a real database with two Households,
// each with a signed-in-able User and a Pocket, and a Backup directory of its
// own: the list, Take now and the download go through the session check, the
// spec validator and the generated binding, as a request does.
type backupsFixture struct {
	tdb     *testutil.TestDB
	srv     http.Handler
	dir     string
	svc     *backup.Service
	s3      *fakes3.S3
	offsite string // the settings directory, beside the "database", never in dir
	userID  uuid.UUID
	mine    uuid.UUID
	other   uuid.UUID
	otherID uuid.UUID
}

func newBackupsFixture(t *testing.T) backupsFixture {
	t.Helper()
	return newBackupsFixtureWith(t)
}

// newBackupsFixtureWith is the fixture with the Backup handlers' options: a test
// of the mail settings turns mail on.
func newBackupsFixtureWith(t *testing.T, opts ...backup.HandlerOption) backupsFixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	f := backupsFixture{tdb: tdb, dir: t.TempDir(), s3: fakes3.New(), offsite: filepath.Join(t.TempDir(), "offsite")}
	f.mine = tdb.CreateHousehold(t, "Mine")
	f.userID = tdb.CreateUser(t, f.mine, "a@example.com", "A")
	tdb.CreatePocket(t, f.mine, "Cash")
	f.other = tdb.CreateHousehold(t, "Other")
	f.otherID = tdb.CreateUser(t, f.other, "b@example.com", "B")
	tdb.CreatePocket(t, f.other, "Other cash")

	if err := tdb.Queries.UpsertCredential(context.Background(), db.UpsertCredentialParams{
		UserID: f.userID, PasswordHash: testutil.PasswordHash(t, backupsPassword), Now: pgtypeTimestamptz(time.Now()),
	}); err != nil {
		t.Fatalf("UpsertCredential: %v", err)
	}
	if _, err := tdb.Queries.CreateSession(context.Background(), db.CreateSessionParams{
		ID: auth.HashToken(backupsToken), UserID: f.userID, ExpiresAt: pgtypeTimestamptz(time.Now().Add(30 * 24 * time.Hour)),
		Now: pgtypeTimestamptz(time.Now()),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	authHandlers := auth.New(auth.Deps{
		Querier: tdb.Queries, Beginner: tdb.Pool,
		SessionTTL: 30 * 24 * time.Hour, SessionMaxLifetime: 90 * 24 * time.Hour,
		CookieSecure: true, FirstBackoff: time.Second, MaxBackoff: time.Minute,
	})
	f.svc = backup.NewService(backup.Deps{
		Querier: tdb.Queries, Beginner: tdb.Pool, Check: tdb.QuickCheck, Dir: f.dir, Now: func() time.Time { return backupsNow }, AppVersion: "test",
		OffsiteDir: f.offsite, OffsiteDial: f.s3.Dial,
	})
	startScheduler(t, f.svc)
	f.srv = New(Deps{
		System:         system.New(system.Deps{Querier: tdb.Queries, Version: "test", LocalEnabled: true}),
		Auth:           authHandlers,
		Household:      household.New(household.Deps{Querier: tdb.Queries, Beginner: tdb.Pool}),
		Backup:         backup.NewHandlers(f.svc, authHandlers, authHandlers, opts...),
		HandlerTimeout: testHandlerTimeout,
	})
	return f
}

// startScheduler runs the scheduler that Take a Backup now is served by, for the
// length of the test. No tick is ever sent: only presses are served.
func startScheduler(t *testing.T, svc *backup.Service) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := backup.NewScheduler(svc, nil).Start(ctx, ctx.Done())
	t.Cleanup(func() {
		stop()
		<-done
	})
}

func (f backupsFixture) send(method, path, body string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", auth.SessionCookieName+"="+backupsToken)
	for _, m := range mutate {
		m(req)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func (f backupsFixture) download(name, password string, mutate ...func(*http.Request)) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"name": name, "current_password": password})
	return f.send(http.MethodPost, "/backups/download", string(body), mutate...)
}

type wireBackup struct {
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	TakenAt       string `json:"taken_at"`
	FormatVersion int    `json:"format_version"`
	SizeBytes     int    `json:"size_bytes"`
	Location      string `json:"location"`
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	dec := json.NewDecoder(rec.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func (f backupsFixture) take(t *testing.T, want int) wireBackup {
	t.Helper()
	rec := f.send(http.MethodPost, "/backups", "")
	if rec.Code != want {
		t.Fatalf("POST /backups = %d, want %d (body %s)", rec.Code, want, rec.Body.String())
	}
	return decodeJSON[wireBackup](t, rec)
}

func TestTakeBackupAndTheList(t *testing.T) {
	f := newBackupsFixture(t)

	rec := f.send(http.MethodGet, "/backups", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /backups = %d (%s)", rec.Code, rec.Body.String())
	}
	var empty struct {
		Items        []wireBackup `json:"items"`
		LastBackupAt *string      `json:"last_backup_at"`
		OffsiteState string       `json:"offsite_state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if len(empty.Items) != 0 || empty.LastBackupAt != nil || empty.OffsiteState != "not_set" {
		t.Fatalf("an empty list = %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"items":null`) {
		t.Error("an empty list is null, not []")
	}

	created := f.take(t, http.StatusCreated)
	name := "afloat-" + f.mine.String() + "-20261219-030405-manual-fv1-"
	if !strings.HasPrefix(created.Name, name) || created.Kind != "manual" || created.FormatVersion != 1 ||
		created.Location != "server" || created.TakenAt != "2026-12-19T03:04:05Z" || created.SizeBytes <= 0 {
		t.Fatalf("Take = %+v, want a manual Backup named %s..., taken 03:04:05Z, on the server", created, name)
	}
	if info, err := os.Stat(filepath.Join(f.dir, created.Name)); err != nil || int(info.Size()) != created.SizeBytes {
		t.Errorf("the file: %v, size %v, the answer says %d", err, info, created.SizeBytes)
	}

	// Nothing is new: a 200 and the same Backup, and no second file.
	again := f.take(t, http.StatusOK)
	if again != created {
		t.Errorf("an unchanged Take = %+v, want the Backup it answered before: %+v", again, created)
	}
	if des, _ := os.ReadDir(f.dir); len(des) != 1 {
		t.Errorf("%d files after two Takes of an unchanged Household, want 1", len(des))
	}

	rec = f.send(http.MethodGet, "/backups", "")
	var list struct {
		Items         []wireBackup `json:"items"`
		LastBackupAt  string       `json:"last_backup_at"`
		LastOffsiteAt *string      `json:"last_offsite_at"`
		OffsiteState  string       `json:"offsite_state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0] != created || list.LastBackupAt != "2026-12-19T03:04:05Z" || list.LastOffsiteAt != nil {
		t.Fatalf("the list = %s", rec.Body.String())
	}
}

// A Backup dated after the clock's now is listed and is not the last one (#409).
func TestAFutureBackupIsListedAndIsNotTheLastBackup(t *testing.T) {
	f := newBackupsFixture(t)
	created := f.take(t, http.StatusCreated)
	future := strings.Replace(created.Name, "-20261219-", "-20270119-", 1)
	if err := os.Rename(filepath.Join(f.dir, created.Name), filepath.Join(f.dir, future)); err != nil {
		t.Fatal(err)
	}
	list := func() (names []string, last *string) {
		t.Helper()
		rec := f.send(http.MethodGet, "/backups", "")
		var got struct {
			Items        []wireBackup `json:"items"`
			LastBackupAt *string      `json:"last_backup_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		for _, b := range got.Items {
			names = append(names, b.Name)
		}
		return names, got.LastBackupAt
	}
	if names, last := list(); len(names) != 1 || names[0] != future || last != nil {
		t.Errorf("names = %v, last_backup_at = %v, want the future one listed and no last Backup", names, last)
	}
	again := f.take(t, http.StatusCreated)
	if names, last := list(); len(names) != 2 || last == nil || *last != again.TakenAt {
		t.Errorf("names = %v, last_backup_at = %v, want two and %s", names, last, again.TakenAt)
	}
}

// A Household sees its own Backups and no other's.
func TestTheListIsTheCallersHouseholdsOnly(t *testing.T) {
	f := newBackupsFixture(t)
	if _, _, err := f.svc.Take(context.Background(), f.other); err != nil {
		t.Fatal(err)
	}
	rec := f.send(http.MethodGet, "/backups", "")
	if strings.Contains(rec.Body.String(), f.other.String()) {
		t.Fatalf("the list names another Household: %s", rec.Body.String())
	}
	if got := decodeJSON[struct {
		Items        []wireBackup `json:"items"`
		OffsiteState string       `json:"offsite_state"`
	}](t, rec); len(got.Items) != 0 {
		t.Fatalf("the list holds %d Backups of another Household", len(got.Items))
	}
}

func TestEveryBackupRouteNeedsASessionAndTheWritingOnesTheSameOrigin(t *testing.T) {
	f := newBackupsFixture(t)
	for name, r := range map[string]struct{ method, path, body string }{
		"list":     {http.MethodGet, "/backups", ""},
		"take":     {http.MethodPost, "/backups", ""},
		"download": {http.MethodPost, "/backups/download", `{"name":"` + stubBackupName + `","current_password":"x"}`},
	} {
		t.Run(name+" without a session", func(t *testing.T) {
			rec := f.send(r.method, r.path, r.body, func(req *http.Request) { req.Header.Del("Cookie") })
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401 (%s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "UNAUTHORIZED")
		})
		if r.method == http.MethodGet {
			continue
		}
		t.Run(name+" cross-site", func(t *testing.T) {
			rec := f.send(r.method, r.path, r.body, func(req *http.Request) { req.Header.Set("Sec-Fetch-Site", "cross-site") })
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (%s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "CROSS_SITE_REQUEST_BLOCKED")
		})
	}
	if des, _ := os.ReadDir(f.dir); len(des) != 0 {
		t.Errorf("a refused request left %d files", len(des))
	}
}

// A Household over the writer's caps cannot be backed up: 422 with which cap and
// what it is, and nothing written.
func TestTakeBackupOverTheRowCapIsRefusedAndWritesNothing(t *testing.T) {
	f := newBackupsFixture(t)
	old := backup.RowsMaxPerTable
	backup.RowsMaxPerTable = 0
	t.Cleanup(func() { backup.RowsMaxPerTable = old })

	rec := f.send(http.MethodPost, "/backups", "")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_TOO_LARGE")
	var body struct {
		Args map[string]any `json:"args"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Args["limit"] != "rows" || body.Args["max"] != float64(0) || len(body.Args) != 2 {
		t.Errorf("args = %v, want {limit: rows, max: 0} and nothing of the Household's", body.Args)
	}
	if des, _ := os.ReadDir(f.dir); len(des) != 0 {
		t.Errorf("a refused Backup left %d files", len(des))
	}
}

func TestDownloadAnswersTheStoredFileByteForByte(t *testing.T) {
	f := newBackupsFixture(t)
	created := f.take(t, http.StatusCreated)

	rec := f.download(created.Name, backupsPassword)
	if rec.Code != http.StatusOK {
		t.Fatalf("download = %d (%s)", rec.Code, rec.Body.String())
	}
	onDisk, err := os.ReadFile(filepath.Join(f.dir, created.Name))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rec.Body.Bytes(), onDisk) {
		t.Error("the download is not the stored file's bytes")
	}
	if got := rec.Header().Get("Content-Type"); got != "application/gzip" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="`+created.Name+`"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if got := rec.Header().Get("Content-Length"); got != strconv.Itoa(len(onDisk)) {
		t.Errorf("Content-Length = %q, want %d", got, len(onDisk))
	}
	// And it is a Backup of this Household that proves itself.
	file, err := backup.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("the download does not decode: %v", err)
	}
	if err := file.Verify(f.mine.String()); err != nil {
		t.Errorf("the download does not prove itself: %v", err)
	}
	for _, u := range file.Users {
		if strings.Contains(u.Email, "b@example.com") {
			t.Error("another Household's Member is in this Backup")
		}
	}
}

// The password is asked before any file is opened (ADR 0007, D2): a wrong one is
// 403 whatever the name, so a caller without it learns nothing of which names
// exist, and one that is throttled is 429 with Retry-After.
func TestDownloadAsksThePasswordBeforeAnyName(t *testing.T) {
	f := newBackupsFixture(t)
	created := f.take(t, http.StatusCreated)
	unknown := strings.Replace(created.Name, created.Name[len(created.Name)-20:], "000000000000.json.gz", 1)

	// A wrong password with an unknown name is the password's refusal, not a 404.
	rec := f.download(unknown, "wrong wrong wrong")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong password, unknown name = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")

	// Inside the backoff window, even the right password is throttled.
	rec = f.download(created.Name, backupsPassword)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("a retry inside the window = %d, want 429 (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "TOO_MANY_ATTEMPTS")
	if ra, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || ra < 1 {
		t.Errorf("Retry-After = %q, want a positive number of seconds", rec.Header().Get("Retry-After"))
	}
	if rec.Body.Len() > 100 {
		t.Errorf("a refusal carries %d bytes of body", rec.Body.Len())
	}
}

// The directory is not touched before the password: with it unreadable, a wrong
// password is still 403 and not a 500 from a listing.
func TestDownloadDoesNotTouchTheDirectoryBeforeThePasswordIsRight(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any directory")
	}
	f := newBackupsFixture(t)
	if err := os.Chmod(f.dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(f.dir, 0o700) })

	rec := f.download(stubBackupName, "wrong wrong wrong")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: the directory was read before the password was checked (%s)", rec.Code, rec.Body.String())
	}
}

// One key, one gate: a wrong guess at a download arms the same backoff a password
// change meets, so the routes cannot double the guesses (O9).
func TestTheDownloadSharesTheCurrentPasswordBackoffWithAPasswordChange(t *testing.T) {
	f := newBackupsFixture(t)
	if rec := f.download(stubBackupName, "wrong wrong wrong"); rec.Code != http.StatusForbidden {
		t.Fatalf("setup: download with a wrong password = %d", rec.Code)
	}
	rec := f.send(http.MethodPost, "/auth/local/change-password",
		`{"current_password":"`+backupsPassword+`","new_password":"tikus putih di lumbung"}`)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("a password change after a failed download = %d, want 429 from the shared key (%s)", rec.Code, rec.Body.String())
	}
}

// A well-formed name the Household does not hold, and another Household's, are one
// 404, byte for byte; a name of another shape is the validator's, before the
// password. The service-level test says the same of a traversal.
func TestDownloadOfAnotherHouseholdsNameAndAnUnknownNameAreOneAnswer(t *testing.T) {
	f := newBackupsFixture(t)
	f.take(t, http.StatusCreated)
	theirs, _, err := f.svc.Take(context.Background(), f.other)
	if err != nil {
		t.Fatal(err)
	}
	unknown := "afloat-" + f.mine.String() + "-20200101-000000-manual-fv1-000000000000.json.gz"

	a := f.download(theirs.FileName(), backupsPassword)
	b := f.download(unknown, backupsPassword)
	for label, rec := range map[string]*httptest.ResponseRecorder{"another Household's": a, "unknown": b} {
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s name = %d, want 404 (%s)", label, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "NOT_FOUND")
	}
	if a.Body.String() != b.Body.String() {
		t.Errorf("the bodies differ: %q and %q", a.Body.String(), b.Body.String())
	}
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Disposition", "Cache-Control"} {
		if a.Header().Get(h) != b.Header().Get(h) {
			t.Errorf("header %s differs: %q and %q", h, a.Header().Get(h), b.Header().Get(h))
		}
	}
	if bytes.Contains(a.Body.Bytes(), []byte(f.other.String())) {
		t.Error("the 404 names the other Household")
	}

	for _, name := range []string{"../../etc/passwd", "../" + unknown, "afloat-x.json.gz", ""} {
		rec := f.download(name, backupsPassword)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("name %q = %d, want the validator's 400", name, rec.Code)
			continue
		}
		assertEnvelope(t, rec, "VALIDATION")
	}
}

func TestDownloadRefusesABodyThatIsNotTheDeclaredShape(t *testing.T) {
	f := newBackupsFixture(t)
	for name, body := range map[string]string{
		"no body":             "",
		"no password":         `{"name":"` + stubBackupName + `"}`,
		"an empty password":   `{"name":"` + stubBackupName + `","current_password":""}`,
		"an extra property":   `{"name":"` + stubBackupName + `","current_password":"x","path":"/etc"}`,
		"a number for a name": `{"name":1,"current_password":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := f.send(http.MethodPost, "/backups/download", body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%s)", rec.Code, rec.Body.String())
			}
		})
	}
}
