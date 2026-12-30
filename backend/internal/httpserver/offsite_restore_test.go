package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/testutil/cheapscrypt"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// The off-site read path over HTTP (#328): the destination's listing, the pick
// that is decrypted into a staging file and previewed, and the .age half of the
// upload, through the session check, the spec validator and the generated binding.
// The destination is the fake behind the Store seam; nothing here connects.

const (
	olderPassphrase = "the passphrase of an older generation"
	wrongPassphrase = "a passphrase that opens nothing here"
)

type wireOffsiteBackup struct {
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	TakenAt           string `json:"taken_at"`
	SizeBytes         int    `json:"size_bytes"`
	CurrentPassphrase bool   `json:"current_passphrase"`
}

type wireCount struct {
	Leave    int `json:"leave"`
	ComeBack int `json:"come_back"`
	Changed  int `json:"changed"`
}

type wirePreview struct {
	Handle    string `json:"handle"`
	ExpiresAt string `json:"expires_at"`
	TakenAt   string `json:"taken_at"`
	Rows      struct {
		Pockets    wireCount `json:"pockets"`
		Categories wireCount `json:"categories"`
		Budgets    wireCount `json:"budgets"`
		Expenses   wireCount `json:"expenses"`
	} `json:"rows"`
}

func (f backupsFixture) pocket() uuid.UUID {
	var id uuid.UUID
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT id FROM pockets WHERE household_id = ?1 LIMIT 1`, f.mine).Scan(&id); err != nil {
		panic(err)
	}
	return id
}

// rowsHash is the change hash of the Household's rows: the same when they are,
// byte for byte, the same.
func (f backupsFixture) rowsHash(t *testing.T) string {
	t.Helper()
	rows, err := backup.ReadRows(context.Background(), f.tdb.Pool, f.mine)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := rows.Sections()
	if err != nil {
		t.Fatal(err)
	}
	h, err := sections.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (f backupsFixture) uploadOffsite(t *testing.T) {
	t.Helper()
	f.svc.Offsite().KickAll()
	f.svc.Offsite().Pass(context.Background())
}

func (f backupsFixture) inspectOffsite(name string, passphrase *string) *httptest.ResponseRecorder {
	body := map[string]any{"name": name}
	if passphrase != nil {
		body["passphrase"] = *passphrase
	}
	raw, _ := json.Marshal(body)
	return f.send(http.MethodPost, "/restore/inspect/offsite", string(raw))
}

func argsOf(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var env struct {
		Args map[string]any `json:"args"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	return env.Args
}

// ageUpload is a multipart body as the contract orders it: the passphrase part,
// when there is one, then the file.
func ageUpload(t *testing.T, passphrase *string, file []byte) (contentType, body string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if passphrase != nil {
		if err := w.WriteField("passphrase", *passphrase); err != nil {
			t.Fatal(err)
		}
	}
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="backup.json.gz.age"`)
	h.Set("Content-Type", "application/octet-stream")
	part, err := w.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(file); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), buf.String()
}

func (f backupsFixture) upload(t *testing.T, passphrase *string, file []byte) *httptest.ResponseRecorder {
	t.Helper()
	ct, body := ageUpload(t, passphrase, file)
	return f.send(http.MethodPost, "/restore/inspect/upload", body, func(r *http.Request) { r.Header.Set("Content-Type", ct) })
}

func sealedBy(t *testing.T, plain []byte, pass string) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := cheapscrypt.Encrypt(context.Background(), &out, bytes.NewReader(plain), pass); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "offsite", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// ---- the session, the guard, and "off-site is off" ----

func TestTheOffsiteReadsNeedASessionAndTheWriteGuard(t *testing.T) {
	f := newBackupsFixture(t)
	name := "afloat-" + f.mine.String() + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"
	for id, r := range map[string]backupRequest{
		"list":    {http.MethodGet, "/offsite/backups", "", ""},
		"inspect": {http.MethodPost, "/restore/inspect/offsite", "application/json", `{"name":"` + name + `"}`},
	} {
		t.Run(id, func(t *testing.T) {
			rec := r.send(f.srv, "")
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("no session = %d (%s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "UNAUTHORIZED")
			if r.method == http.MethodPost {
				rec := r.send(f.srv, backupsCookie(), func(req *http.Request) { req.Header.Set("Sec-Fetch-Site", "cross-site") })
				if rec.Code != http.StatusForbidden {
					t.Fatalf("cross-site = %d (%s)", rec.Code, rec.Body.String())
				}
				assertEnvelope(t, rec, "CROSS_SITE_REQUEST_BLOCKED")
			}
		})
	}
}

func backupsCookie() string { return "afloat_session=" + backupsToken }

func TestWithNoSettingsOrAnUnreadableFileTheListAndThePickAreNotSet(t *testing.T) {
	f := newBackupsFixture(t)
	name := "afloat-" + f.mine.String() + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"
	check := func(what string) {
		t.Helper()
		rec := f.send(http.MethodGet, "/offsite/backups", "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: list = %d (%s)", what, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "BACKUP_OFFSITE_NOT_SET")
		rec = f.inspectOffsite(name, nil)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: inspect = %d (%s)", what, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "BACKUP_OFFSITE_NOT_SET")
		rec = f.send(http.MethodPost, "/offsite/test", "")
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s: test = %d (%s)", what, rec.Code, rec.Body.String())
		}
	}
	check("no settings")
	if err := os.MkdirAll(f.offsite, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.settingsPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("an unreadable settings file")
	if calls := f.s3.Calls(); len(calls) != 0 {
		t.Errorf("the destination was asked %v", calls)
	}
}

func TestAnUnreachableDestinationIsABadGatewayWithACategory(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	name := "afloat-" + f.mine.String() + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz"
	// Settings that name each kind of broken destination, written as the file
	// (a save would list, and be refused).
	for host, reason := range map[string]string{
		fakes3.HostUnreachable: "cannot_connect", fakes3.HostDenied: "access_denied", fakes3.HostMissing: "bucket_missing",
		fakes3.HostRefused: "address_refused", fakes3.HostBroken: "other", fakes3.HostUseHTTPS: "use_https",
		fakes3.HostWrongRegion: "wrong_region", fakes3.HostClockSkew: "clock_skew", fakes3.HostNotFound: "not_found",
		fakes3.HostBadPassphrase: "bad_passphrase",
	} {
		set := offsite.Settings{
			Endpoint: "https://" + host, Bucket: "afloat-backups", Region: "auto", PathStyle: true,
			AccessKey: offsiteAccessKey, SecretKey: offsiteSecretKey, Passphrase: offsitePassphrase, KeyGeneration: 1,
		}
		if err := offsite.NewSettingsFile(f.offsite).Set(f.mine.String(), set); err != nil {
			t.Fatal(err)
		}
		for what, rec := range map[string]*httptest.ResponseRecorder{
			"list": f.send(http.MethodGet, "/offsite/backups", ""), "inspect": f.inspectOffsite(name, nil),
		} {
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("%s %s = %d (%s)", host, what, rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "BACKUP_OFFSITE_UNREACHABLE")
			if got := argsOf(t, rec)["reason"]; got != reason {
				t.Errorf("%s %s: reason = %v, want %s", host, what, got, reason)
			}
			assertNoSecret(t, what, rec)
		}
	}
}

// ---- the round trip ----

// Take, upload, delete locally, list, pick, decrypt, preview, Restore: the rows
// are the Backup's.
func TestABackupRoundTripsThroughTheDestinationAndTheRowsAreEqual(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	pocket := f.pocket()
	f.tdb.CreateExpense(t, f.mine, pocket, testutil.ExpenseOpts{})
	f.tdb.CreateExpense(t, f.mine, pocket, testutil.ExpenseOpts{Deleted: true})
	taken := f.take(t, http.StatusCreated)
	want := f.rowsHash(t)

	f.uploadOffsite(t)
	var held []string
	for _, k := range f.s3.Objects() {
		if strings.HasSuffix(k, ".json.gz.age") {
			held = append(held, k)
		}
	}
	if len(held) != 1 || !strings.HasPrefix(held[0], strings.TrimSuffix(taken.Name, ".json.gz")+".k1.") {
		t.Fatalf("the destination holds %v after an upload, want the Backup at generation 1", held)
	}

	// Rows change, and the Backup is deleted from the server: the destination is
	// the only copy.
	f.tdb.CreateExpense(t, f.mine, pocket, testutil.ExpenseOpts{})
	f.tdb.CreatePocket(t, f.mine, "Another")
	if err := os.Remove(filepath.Join(f.dir, taken.Name)); err != nil {
		t.Fatal(err)
	}
	if got := f.rowsHash(t); got == want {
		t.Fatal("the rows did not change")
	}

	rec := f.send(http.MethodGet, "/offsite/backups", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list = %d (%s)", rec.Code, rec.Body.String())
	}
	list := decodeJSON[struct {
		Items []wireOffsiteBackup `json:"items"`
	}](t, rec)
	if len(list.Items) != 1 || list.Items[0].Name != taken.Name || list.Items[0].Kind != "manual" ||
		list.Items[0].TakenAt != taken.TakenAt || !list.Items[0].CurrentPassphrase || list.Items[0].SizeBytes <= taken.SizeBytes {
		t.Fatalf("the destination's list = %+v, want the one Backup, taken %s, under the current passphrase", list.Items, taken.TakenAt)
	}
	assertNoSecret(t, "the list", rec)
	if local := f.send(http.MethodGet, "/backups", ""); strings.Contains(local.Body.String(), taken.Name) {
		t.Errorf("the local list still holds the deleted Backup: %s", local.Body.String())
	}

	rec = f.inspectOffsite(list.Items[0].Name, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("inspect = %d (%s)", rec.Code, rec.Body.String())
	}
	preview := decodeJSON[wirePreview](t, rec)
	if preview.Rows.Expenses.Leave != 1 || preview.Rows.Pockets.Leave != 1 || preview.Handle == "" {
		t.Errorf("preview = %+v, want the Expense and the Pocket added since to leave", preview)
	}
	if got := f.rowsHash(t); got == want {
		t.Fatal("an inspect changed the Household")
	}

	body, _ := json.Marshal(map[string]string{"handle": preview.Handle, "current_password": backupsPassword})
	if rec := f.send(http.MethodPost, "/restore", string(body)); rec.Code != http.StatusOK {
		t.Fatalf("restore = %d (%s)", rec.Code, rec.Body.String())
	}
	if got := f.rowsHash(t); got != want {
		t.Errorf("rows after the Restore hash %s, want the Backup's %s", got, want)
	}
}

func TestAPickOfAnOlderGenerationAsksForItsPassphraseAndTheOneGivenIsNotKept(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	taken := f.take(t, http.StatusCreated)
	raw, err := os.ReadFile(filepath.Join(f.dir, taken.Name))
	if err != nil {
		t.Fatal(err)
	}
	// Generation 1 was locked with a passphrase the Member has since replaced.
	f.s3.Seed(strings.TrimSuffix(taken.Name, ".json.gz")+".k1.json.gz.age", sealedBy(t, raw, olderPassphrase))
	rec := f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase+" second", backupsPassword))
	if rec.Code != http.StatusOK {
		t.Fatalf("set the passphrase = %d (%s)", rec.Code, rec.Body.String())
	}

	list := decodeJSON[struct {
		Items []wireOffsiteBackup `json:"items"`
	}](t, f.send(http.MethodGet, "/offsite/backups", ""))
	if len(list.Items) != 1 || list.Items[0].CurrentPassphrase {
		t.Fatalf("list = %+v, want the one object, not under the current passphrase", list.Items)
	}
	rec = f.inspectOffsite(taken.Name, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("the stored passphrase on an older object = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_PASSPHRASE_REQUIRED")
	wrong := wrongPassphrase
	if rec := f.inspectOffsite(taken.Name, &wrong); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("a wrong passphrase = %d (%s)", rec.Code, rec.Body.String())
	} else {
		assertEnvelope(t, rec, "BACKUP_WRONG_PASSPHRASE")
	}
	// An empty one is the validator's (minLength 1), and never reaches the file.
	empty := ""
	if rec := f.inspectOffsite(taken.Name, &empty); rec.Code != http.StatusBadRequest {
		t.Errorf("an empty passphrase = %d (%s)", rec.Code, rec.Body.String())
	} else {
		assertEnvelope(t, rec, "VALIDATION")
	}
	given := olderPassphrase
	if rec := f.inspectOffsite(taken.Name, &given); rec.Code != http.StatusOK {
		t.Fatalf("the older passphrase = %d (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(f.settingsBytes(), olderPassphrase) {
		t.Error("a passphrase typed for one pick was stored")
	}
}

func TestAPickThatIsNotThisHouseholdsOrNotThereIsNotFound(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	f.s3.Seed("afloat-"+f.other.String()+"-20261218-030405-manual-fv1-3f2a9c01d4be.k1.json.gz.age", []byte("theirs"))
	for name, want := range map[string]string{
		"afloat-" + f.mine.String() + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz":      "NOT_FOUND",
		"afloat-" + f.other.String() + "-20261218-030405-manual-fv1-3f2a9c01d4be.json.gz":     "NOT_FOUND",
		"afloat-" + f.mine.String() + "-20261218-030405-pre-restore-fv1-3f2a9c01d4be.json.gz": "NOT_FOUND",
	} {
		rec := f.inspectOffsite(name, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s = %d (%s)", name, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, want)
	}
	if rec := f.inspectOffsite("../../etc/passwd", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a name of no shape = %d, want the validator's 400", rec.Code)
	} else {
		assertEnvelope(t, rec, "VALIDATION")
	}
	for _, c := range f.s3.Calls() {
		if strings.HasPrefix(c, "get ") {
			t.Errorf("fetched %s", c)
		}
	}
}

func TestAnObjectOverTheCapIsA413AndIsNeverFetched(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	taken := f.take(t, http.StatusCreated)
	f.uploadOffsite(t)
	lowered(t, &backup.UploadMaxBytes, 512)

	rec := f.inspectOffsite(taken.Name, nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("an object over the cap = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_TOO_LARGE")
	if args := argsOf(t, rec); args["limit"] != "upload_bytes" || args["max"] != float64(512) {
		t.Errorf("args = %v, want limit upload_bytes, max 512", args)
	}
	for _, c := range f.s3.Calls() {
		if strings.HasPrefix(c, "get ") {
			t.Errorf("fetched %s", c)
		}
	}
}

// ---- the .age half of the upload ----

func TestAnAgeUploadIsOpenedWithItsPassphraseAndRefusedForEachWayItCannotBe(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	taken := f.take(t, http.StatusCreated)
	plain, err := os.ReadFile(filepath.Join(f.dir, taken.Name))
	if err != nil {
		t.Fatal(err)
	}
	f.tdb.CreatePocket(t, f.mine, "Added since")
	good := sealedBy(t, plain, olderPassphrase)
	older, wrong, empty, golden := olderPassphrase, wrongPassphrase, "", "golden vector passphrase"

	for _, tc := range []struct {
		name       string
		passphrase *string
		file       []byte
		status     int
		code       string
	}{
		{"the right passphrase", &older, good, http.StatusOK, ""},
		{"a plain file ignores one", &older, plain, http.StatusOK, ""},
		{"a wrong passphrase", &wrong, good, http.StatusUnprocessableEntity, "BACKUP_WRONG_PASSPHRASE"},
		{"no passphrase part", nil, good, http.StatusUnprocessableEntity, "BACKUP_PASSPHRASE_REQUIRED"},
		{"an empty passphrase part", &empty, good, http.StatusUnprocessableEntity, "BACKUP_PASSPHRASE_REQUIRED"},
		{"work factor 18, which age -p makes", &golden, testdata(t, "cli-default-wf18.age"), http.StatusUnprocessableEntity, "BACKUP_WORK_FACTOR_TOO_HIGH"},
		{"a truncated stream", &older, good[:len(good)-40], http.StatusUnprocessableEntity, "BACKUP_UNREADABLE"},
		{"a flipped byte", &older, func() []byte { b := bytes.Clone(good); b[len(b)-30] ^= 1; return b }(), http.StatusUnprocessableEntity, "BACKUP_UNREADABLE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.upload(t, tc.passphrase, tc.file)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.status, rec.Body.String())
			}
			if tc.code != "" {
				assertEnvelope(t, rec, tc.code)
			}
		})
	}
	if rec := f.upload(t, &older, good); rec.Code != http.StatusOK {
		t.Fatal("the file no longer opens")
	} else if p := decodeJSON[wirePreview](t, rec); p.Rows.Pockets.Leave != 1 {
		t.Errorf("preview = %+v, want the Pocket added since to leave", p)
	}
}

// staged is what is left under the staging prefix in the Backup directory.
func (f backupsFixture) staged(t *testing.T) []string {
	t.Helper()
	des, err := os.ReadDir(f.dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, de := range des {
		if strings.HasPrefix(de.Name(), backup.TempPrefix) {
			out = append(out, de.Name())
		}
	}
	return out
}

// A passphrase over 1024 characters is the JSON pick's refusal in the multipart
// upload too (ruled 23 Dec 2026, T3): 400 VALIDATION {field: passphrase, rule:
// max}, whether the file is encrypted or plain, and counted in characters (the
// contract's), not bytes. 1024 characters is not over it.
func TestAPassphraseOver1024CharactersIsValidationAtTheUploadAndThePick(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	taken := f.take(t, http.StatusCreated)
	plain, err := os.ReadFile(filepath.Join(f.dir, taken.Name))
	if err != nil {
		t.Fatal(err)
	}
	good := sealedBy(t, plain, olderPassphrase)

	over := strings.Repeat("a", 1025)
	overWide := strings.Repeat("\u00e9", 1025) // 2050 bytes
	veryLong := strings.Repeat("a", 8<<20)     // far past anything a read may take
	edge := strings.Repeat("\u00e9", 1024)     // 2048 bytes, 1024 characters
	for _, tc := range []struct {
		name string
		pass string
		file []byte
	}{
		{"1025 characters, encrypted file", over, good},
		{"1025 characters, plain file", over, plain},
		{"1025 two-byte characters", overWide, good},
		{"8 MiB", veryLong, good},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pass := tc.pass
			rec := f.upload(t, &pass, tc.file)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (%.200s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "VALIDATION")
			if args := argsOf(t, rec); args["field"] != "passphrase" || args["rule"] != "max" {
				t.Errorf("args = %v, want field passphrase, rule max", args)
			}
			if got := f.staged(t); len(got) != 0 {
				t.Errorf("a refused upload left %v", got)
			}
		})
	}

	// The JSON pick answers the same.
	pick := f.inspectOffsite(taken.Name, &over)
	if pick.Code != http.StatusBadRequest {
		t.Fatalf("the pick: status = %d, want 400 (%.200s)", pick.Code, pick.Body.String())
	}
	assertEnvelope(t, pick, "VALIDATION")
	if args := argsOf(t, pick); args["field"] != "passphrase" || args["rule"] != "max" {
		t.Errorf("the pick: args = %v, want field passphrase, rule max", args)
	}

	// The limit itself is no refusal of the length: a wrong passphrase of 1024
	// characters is a wrong passphrase, and a plain file ignores it.
	if rec := f.upload(t, &edge, good); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("1024 characters, encrypted: status = %d, want 422 (%s)", rec.Code, rec.Body.String())
	} else {
		assertEnvelope(t, rec, "BACKUP_WRONG_PASSPHRASE")
	}
	if rec := f.upload(t, &edge, plain); rec.Code != http.StatusOK {
		t.Errorf("1024 characters, plain: status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
}

// ---- a request that ends while it works (review R-b) ----

// capture routes the default logger to a sink for the test.
func capture(t *testing.T) *logSink {
	t.Helper()
	sink := &logSink{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return sink
}

// A pick whose request ends while the object is being read. The answer is the
// 500 login gives when the request ends while it waits for its Argon2 permit
// (there is nobody to read it when the client left, and the server's own deadline
// is the server's), and the log is login's too: a client that left is a Warn, a
// deadline that passed is an Error. Nothing is left in the staging directory.
func TestAPickWhoseRequestEndsWhileItWorksIsLoggedAsLoginsIs(t *testing.T) {
	for _, tc := range []struct {
		name      string
		ctx       func() (context.Context, context.CancelFunc)
		hook      func(cancel context.CancelFunc, ctx context.Context) error
		wantLevel string
		wantText  string
	}{
		{
			name: "the client leaves",
			ctx:  func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
			hook: func(cancel context.CancelFunc, _ context.Context) error { cancel(); return nil },
			// A Warn, never an Error: a stream of closed tabs is no stream of failures.
			wantLevel: "level=WARN", wantText: "inspect an off-site backup: client left",
		},
		{
			name: "the deadline passes",
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), time.Second)
			},
			hook:      func(_ context.CancelFunc, ctx context.Context) error { <-ctx.Done(); return nil },
			wantLevel: "level=ERROR", wantText: "inspect an off-site backup",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newBackupsFixture(t)
			f.saved(t)
			taken := f.take(t, http.StatusCreated)
			f.uploadOffsite(t)
			sink := capture(t)

			ctx, cancel := tc.ctx()
			defer cancel()
			f.s3.GetHook = func(_ context.Context, _ string) error { return tc.hook(cancel, ctx) }
			body, _ := json.Marshal(map[string]string{"name": taken.Name})
			rec := f.send(http.MethodPost, "/restore/inspect/offsite", string(body), func(r *http.Request) {
				*r = *r.WithContext(ctx)
			})
			if rec.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want 500 (%s)", rec.Code, rec.Body.String())
			}
			assertEnvelope(t, rec, "INTERNAL")
			log := sink.String()
			if !strings.Contains(log, tc.wantLevel) || !strings.Contains(log, tc.wantText) {
				t.Errorf("log = %s, want %s and %q", log, tc.wantLevel, tc.wantText)
			}
			if tc.wantLevel == "level=WARN" && strings.Contains(log, "level=ERROR") {
				t.Errorf("a client that left was logged as an error: %s", log)
			}
			if got := f.staged(t); len(got) != 0 {
				t.Errorf("an ended request left %v", got)
			}
		})
	}
}

// ---- the passphrase is in no answer and no log ----

type logSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logSink) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logSink) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func TestNoPassphraseTypedToTheServerIsInAnAnswerOrALog(t *testing.T) {
	sink := &logSink{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(sink, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	f := newBackupsFixture(t)
	f.saved(t)
	taken := f.take(t, http.StatusCreated)
	plain, _ := os.ReadFile(filepath.Join(f.dir, taken.Name))
	good := sealedBy(t, plain, olderPassphrase)
	f.s3.Seed(strings.TrimSuffix(taken.Name, ".json.gz")+".k1.json.gz.age", good)
	older, wrong := olderPassphrase, wrongPassphrase

	var answers []string
	for _, rec := range []*httptest.ResponseRecorder{
		f.inspectOffsite(taken.Name, &wrong),
		f.inspectOffsite(taken.Name, &older),
		f.upload(t, &wrong, good),
		f.upload(t, &older, good[:len(good)-40]),
		f.upload(t, &older, testdata(t, "cli-default-wf18.age")),
		f.upload(t, nil, good),
		f.send(http.MethodGet, "/offsite/backups", ""),
	} {
		answers = append(answers, rec.Body.String())
	}
	text := sink.String() + strings.Join(answers, "\n")
	for _, secret := range []string{olderPassphrase, wrongPassphrase, offsitePassphrase, offsiteSecretKey, offsiteAccessKey} {
		if strings.Contains(text, secret) {
			t.Errorf("%q reached an answer or a log: %s", secret, text)
		}
	}
	if !strings.Contains(strings.Join(answers, ""), "BACKUP_WRONG_PASSPHRASE") {
		t.Errorf("the refusals were not exercised: %v", answers)
	}
}
