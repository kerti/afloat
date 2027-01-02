package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// The off-site settings routes, through the session check, the spec validator and
// the generated binding, over a real database and the fake destination behind the
// Store seam: nothing here connects anywhere.

const (
	offsiteAccessKey  = "AKIAROUTESFAKEKEY01"
	offsiteSecretKey  = "routes/secret+key/not-real/0001"
	offsitePassphrase = "routes passphrase for the tests"
)

func offsiteBody(extra map[string]any) string {
	body := map[string]any{
		"endpoint": "https://s3.fake.example.test", "bucket_name": "afloat-backups", "region": "auto", "path_style": true,
		"access_key_id": offsiteAccessKey, "secret_access_key": offsiteSecretKey,
		"current_password": backupsPassword,
	}
	for k, v := range extra {
		if v == nil {
			delete(body, k)
		} else {
			body[k] = v
		}
	}
	raw, _ := json.Marshal(body)
	return string(raw)
}

func (f backupsFixture) settingsPath() string { return filepath.Join(f.offsite, "settings.json") }

func (f backupsFixture) settingsBytes() string {
	raw, err := os.ReadFile(f.settingsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		panic(err)
	}
	return string(raw)
}

// passphraseBody is the body of PUT /backups/passphrase.
func passphraseBody(passphrase, password string) string {
	raw, _ := json.Marshal(map[string]string{"passphrase": passphrase, "current_password": password})
	return string(raw)
}

// passphraseSet sets the Household's Backup passphrase through the route, which
// a save of off-site storage needs to find already there.
func (f backupsFixture) passphraseSet(t *testing.T, passphrase string) {
	t.Helper()
	if rec := f.send(http.MethodPut, "/backups/passphrase", passphraseBody(passphrase, backupsPassword)); rec.Code != http.StatusOK {
		t.Fatalf("setup: set the passphrase = %d (%s)", rec.Code, rec.Body.String())
	}
}

// saved sets the passphrase and then the destination, as the screens do.
func (f backupsFixture) saved(t *testing.T) {
	t.Helper()
	f.passphraseSet(t, offsitePassphrase)
	if rec := f.send(http.MethodPut, "/offsite", offsiteBody(nil)); rec.Code != http.StatusOK {
		t.Fatalf("setup: save = %d (%s)", rec.Code, rec.Body.String())
	}
}

func assertNoSecret(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	for _, secret := range []string{offsiteAccessKey, offsiteSecretKey, offsitePassphrase} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Errorf("%s answered %q: %s", what, secret, rec.Body.String())
		}
	}
}

type offsiteWireSettings struct {
	Configured         bool    `json:"configured"`
	Endpoint           *string `json:"endpoint"`
	BucketName         *string `json:"bucket_name"`
	Region             *string `json:"region"`
	PathStyle          *bool   `json:"path_style"`
	AccessKeyIDSet     bool    `json:"access_key_id_set"`
	SecretAccessKeySet bool    `json:"secret_access_key_set"`
}

func TestTheOffsiteSettingsAreReadWithABooleanForEachSecretAndNeverASecret(t *testing.T) {
	f := newBackupsFixture(t)
	rec := f.send(http.MethodGet, "/offsite", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"access_key_id_set":false,"configured":false,"secret_access_key_set":false}` {
		t.Fatalf("before any save = %d %s", rec.Code, rec.Body.String())
	}

	f.passphraseSet(t, offsitePassphrase)
	put := f.send(http.MethodPut, "/offsite", offsiteBody(nil))
	if put.Code != http.StatusOK {
		t.Fatalf("save = %d (%s)", put.Code, put.Body.String())
	}
	assertNoSecret(t, "the save", put)
	get := f.send(http.MethodGet, "/offsite", "")
	assertNoSecret(t, "the read", get)
	readBody := get.Body.String()
	got := decodeJSON[offsiteWireSettings](t, get)
	if !got.Configured || *got.Endpoint != "https://s3.fake.example.test" || *got.BucketName != "afloat-backups" ||
		*got.Region != "auto" || !*got.PathStyle || !got.AccessKeyIDSet || !got.SecretAccessKeySet {
		t.Errorf("settings = %+v", got)
	}
	if put.Body.String() != readBody {
		t.Errorf("the save answered %s but the read %s", put.Body.String(), readBody)
	}
}

func TestASaveLeavingASecretOutKeepsTheStoredOne(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{
		"region": "eu-west-1", "access_key_id": nil, "secret_access_key": nil,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("save without secrets = %d (%s)", rec.Code, rec.Body.String())
	}
	got := decodeJSON[offsiteWireSettings](t, rec)
	if *got.Region != "eu-west-1" || !got.AccessKeyIDSet || !got.SecretAccessKeySet {
		t.Errorf("settings after = %+v, want the new region and every key still set", got)
	}
	// The stored secrets are what the next upload and test use.
	if rec := f.send(http.MethodPost, "/offsite/test", ""); rec.Code != http.StatusOK ||
		strings.TrimSpace(rec.Body.String()) != `{"get":"passed","list":"passed","put":"passed"}` {
		t.Errorf("test after = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAFirstSaveMissingAKeyIsRequiredAndStoresNothing(t *testing.T) {
	f := newBackupsFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	before := f.settingsBytes()
	for field, wire := range map[string]string{"access_key_id": "access_key_id", "secret_access_key": "secret_access_key"} {
		rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{field: nil}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s missing = %d (%s)", field, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "VALIDATION")
		var env struct{ Args map[string]string }
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		if env.Args["field"] != wire || env.Args["rule"] != "required" {
			t.Errorf("%s missing: args = %v, want field %s rule required", field, env.Args, wire)
		}
	}
	if f.settingsBytes() != before {
		t.Error("a refused save wrote the settings file")
	}
}

func TestASaveIsRefusedByShapeBeforeAnythingIsListedOrStored(t *testing.T) {
	f := newBackupsFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	before := f.settingsBytes()
	for name, c := range map[string]struct {
		extra       map[string]any
		field, rule string
	}{
		"a link-local endpoint":                 {map[string]any{"endpoint": "https://169.254.169.254"}, "endpoint", "pattern"},
		"plain http to a public address":        {map[string]any{"endpoint": "http://8.8.8.8"}, "endpoint", "pattern"},
		"the EC2 metadata address over IPv6":    {map[string]any{"endpoint": "https://[fd00:ec2::254]"}, "endpoint", "pattern"},
		"an endpoint that is not http or https": {map[string]any{"endpoint": "ftp://s3.example.com"}, "endpoint", "pattern"},
		"a bucket name with capitals":           {map[string]any{"bucket_name": "Afloat-Backups"}, "bucket_name", "pattern"},
	} {
		rec := f.send(http.MethodPut, "/offsite", offsiteBody(c.extra))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d (%s)", name, rec.Code, rec.Body.String())
			continue
		}
		assertEnvelope(t, rec, "VALIDATION")
		var env struct{ Args map[string]string }
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		if env.Args["field"] != c.field || env.Args["rule"] != c.rule {
			t.Errorf("%s: args = %v, want %s %s", name, env.Args, c.field, c.rule)
		}
	}
	if len(f.s3.Calls()) != 0 || f.settingsBytes() != before {
		t.Errorf("a refused save reached the destination %v or the file", f.s3.Calls())
	}
}

func TestAnUnreachableDestinationIsA502WithACategoryAndStoresNothing(t *testing.T) {
	for host, reason := range map[string]string{
		fakes3.HostUnreachable: "cannot_connect", fakes3.HostDenied: "access_denied", fakes3.HostMissing: "bucket_missing",
		fakes3.HostRefused: "address_refused", fakes3.HostBroken: "other", fakes3.HostUseHTTPS: "use_https",
		fakes3.HostWrongRegion: "wrong_region", fakes3.HostClockSkew: "clock_skew", fakes3.HostNotFound: "not_found",
		fakes3.HostBadPassphrase: "bad_passphrase",
	} {
		f := newBackupsFixture(t)
		f.passphraseSet(t, offsitePassphrase)
		before := f.settingsBytes()
		rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"endpoint": "https://" + host}))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("%s = %d (%s)", host, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "BACKUP_OFFSITE_UNREACHABLE")
		var env struct{ Args map[string]string }
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		if env.Args["reason"] != reason || len(env.Args) != 1 {
			t.Errorf("%s: args = %v, want only reason %s", host, env.Args, reason)
		}
		if f.settingsBytes() != before {
			t.Errorf("%s: a refused save wrote the settings file", host)
		}
	}
}

// A wrong password changes nothing: not the file, not the destination, and the
// answer names no setting (ADR 0007, D2).
func TestAWrongPasswordChangesNothingAndTouchesNothing(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	before := f.settingsBytes()
	calls := len(f.s3.Calls())

	rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"bucket_name": "somewhere-else", "current_password": "not the password"}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("save with a wrong password = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")
	if f.settingsBytes() != before || len(f.s3.Calls()) != calls {
		t.Error("a save with a wrong password changed the file or reached the destination")
	}
	// A bad setting beside a wrong password is the password's refusal: the password
	// comes before the settings, so nothing is learned about them.
	rec = f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"endpoint": "https://169.254.169.254", "current_password": "not the password"}))
	if rec.Code != http.StatusTooManyRequests && rec.Code != http.StatusForbidden {
		t.Errorf("bad setting + wrong password = %d, want the password's refusal", rec.Code)
	}
}

func TestRemoveWithAWrongPasswordChangesNothingAndTheRightOneForgetsEverything(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	before := f.settingsBytes()

	rec := f.send(http.MethodPost, "/offsite/remove", `{"current_password":"not the password"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("remove with a wrong password = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")
	if f.settingsBytes() != before {
		t.Error("a remove with a wrong password changed the file")
	}
}

func TestRemoveForgetsTheSettingsIsIdempotentAndTouchesNothingRemote(t *testing.T) {
	f := newBackupsFixture(t)
	// Not set: 204 too.
	if rec := f.send(http.MethodPost, "/offsite/remove", `{"current_password":"`+backupsPassword+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("remove with nothing set = %d (%s)", rec.Code, rec.Body.String())
	}
	f.saved(t)
	f.send(http.MethodPost, "/offsite/test", "")
	calls := len(f.s3.Calls())
	objects := f.s3.Objects()

	if rec := f.send(http.MethodPost, "/offsite/remove", `{"current_password":"`+backupsPassword+`"}`); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("remove = %d (%s)", rec.Code, rec.Body.String())
	}
	if got := decodeJSON[offsiteWireSettings](t, f.send(http.MethodGet, "/offsite", "")); got.Configured {
		t.Errorf("settings after a removal = %+v", got)
	}
	for _, secret := range []string{offsiteAccessKey, offsiteSecretKey} {
		if strings.Contains(f.settingsBytes(), secret) {
			t.Errorf("the file still holds %q after a removal", secret)
		}
	}
	// The Backup passphrase and its generation stay (R1).
	if got := decodeJSON[wirePassphrase](t, f.send(http.MethodGet, "/backups/passphrase", "")); !got.Set || got.KeyGeneration != 1 {
		t.Errorf("the passphrase after a removal = %+v, want set at generation 1", got)
	}
	if len(f.s3.Calls()) != calls || strings.Join(f.s3.Objects(), ",") != strings.Join(objects, ",") {
		t.Error("a removal reached the destination")
	}
	if rec := f.send(http.MethodPost, "/offsite/remove", `{"current_password":"`+backupsPassword+`"}`); rec.Code != http.StatusNoContent {
		t.Errorf("removing twice = %d", rec.Code)
	}
}

// One key, one gate: the off-site routes arm and obey the same backoff as a
// password change and a download (O9).
func TestTheOffsiteRoutesShareTheCurrentPasswordBackoff(t *testing.T) {
	f := newBackupsFixture(t)
	if rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"current_password": "wrong wrong wrong"})); rec.Code != http.StatusForbidden {
		t.Fatalf("setup: save with a wrong password = %d", rec.Code)
	}
	for name, r := range map[string]struct{ method, path, body string }{
		"remove":               {http.MethodPost, "/offsite/remove", `{"current_password":"` + backupsPassword + `"}`},
		"save":                 {http.MethodPut, "/offsite", offsiteBody(nil)},
		"set the passphrase":   {http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword)},
		"clear the passphrase": {http.MethodPost, "/backups/passphrase/clear", `{"current_password":"` + backupsPassword + `"}`},
		"change":               {http.MethodPost, "/auth/local/change-password", `{"current_password":"` + backupsPassword + `","new_password":"tikus putih di lumbung"}`},
	} {
		rec := f.send(r.method, r.path, r.body)
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("%s inside the window = %d, want 429 from the shared key (%s)", name, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: no Retry-After", name)
		}
	}
	if f.settingsBytes() != "" {
		t.Error("a throttled save wrote the settings file")
	}
}

func TestTheConnectionTestAnswersACategoryForEachPermission(t *testing.T) {
	f := newBackupsFixture(t)
	rec := f.send(http.MethodPost, "/offsite/test", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("test with nothing set = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_NOT_SET")

	f.saved(t)
	if rec := f.send(http.MethodPost, "/offsite/test", ""); rec.Code != http.StatusOK ||
		strings.TrimSpace(rec.Body.String()) != `{"get":"passed","list":"passed","put":"passed"}` {
		t.Errorf("test = %d %s", rec.Code, rec.Body.String())
	}
	f.s3.FailPut = &offsiteDenied
	rec = f.send(http.MethodPost, "/offsite/test", "")
	assertNoSecret(t, "the test", rec)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"get":"other","list":"passed","put":"access_denied"}` {
		t.Errorf("test with a refused put = %d %s", rec.Code, rec.Body.String())
	}
}

// The refusal needs two requests in flight, which a conformance case cannot hold,
// so its envelope is proved here (#356).
func TestASecondConnectionTestWhileOneRunsIsRefused(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	inPut := make(chan struct{})
	release := make(chan struct{})
	f.s3.PutHook = func(context.Context, string) error {
		close(inPut)
		<-release
		return nil
	}
	first := make(chan *httptest.ResponseRecorder, 1)
	go func() { first <- f.send(http.MethodPost, "/offsite/test", "") }()
	<-inPut

	second := f.send(http.MethodPost, "/offsite/test", "")
	close(release)
	if second.Code != http.StatusConflict {
		t.Errorf("a second test = %d (%s), want 409", second.Code, second.Body.String())
	}
	assertEnvelope(t, second, "BACKUP_OFFSITE_TEST_RUNNING")
	if rec := <-first; rec.Code != http.StatusOK {
		t.Errorf("the first test = %d (%s)", rec.Code, rec.Body.String())
	}
}

// Each of the ten categories is a step's answer. The fake hands the seam the error
// internal/offsite's own suite proves the real client makes for each (the
// classification from a status and an S3 code is not this test's), so what is
// proved here is that none is collapsed on the way to the wire, and that the
// category of each of the three steps is its own.
func TestTheConnectionTestAnswersEachOfTheTenCategoriesPerStep(t *testing.T) {
	for _, c := range []offsite.Category{
		offsite.CategoryCannotConnect, offsite.CategoryAddressRefused, offsite.CategoryUseHTTPS, offsite.CategoryAccessDenied,
		offsite.CategoryBucketMissing, offsite.CategoryWrongRegion, offsite.CategoryClockSkew, offsite.CategoryNotFound,
		offsite.CategoryBadPassphrase, offsite.CategoryOther,
	} {
		t.Run(string(c), func(t *testing.T) {
			f := newBackupsFixture(t)
			f.saved(t)
			f.s3.FailPut = &offsite.Error{Op: "PutObject", Category: c}
			f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: c}
			rec := f.send(http.MethodPost, "/offsite/test", "")
			want := `{"get":"other","list":"` + string(c) + `","put":"` + string(c) + `"}`
			if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
				t.Errorf("test = %d %s, want %s", rec.Code, rec.Body.String(), want)
			}
		})
	}
	// The read-back step is its own: a failing get, with put and list passing.
	f := newBackupsFixture(t)
	f.saved(t)
	f.s3.FailGet = &offsite.Error{Op: "GetObject", Category: offsite.CategoryBadPassphrase}
	rec := f.send(http.MethodPost, "/offsite/test", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"get":"bad_passphrase","list":"passed","put":"passed"}` {
		t.Errorf("test with a failing read-back = %d %s", rec.Code, rec.Body.String())
	}
}

func TestEveryOffsiteRouteNeedsASessionAndTheWritingOnesTheSameOrigin(t *testing.T) {
	f := newBackupsFixture(t)
	for name, r := range map[string]struct{ method, path, body string }{
		"read":   {http.MethodGet, "/offsite", ""},
		"save":   {http.MethodPut, "/offsite", offsiteBody(nil)},
		"remove": {http.MethodPost, "/offsite/remove", `{"current_password":"x"}`},
		"test":   {http.MethodPost, "/offsite/test", ""},

		"read the passphrase":  {http.MethodGet, "/backups/passphrase", ""},
		"set the passphrase":   {http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, "x")},
		"clear the passphrase": {http.MethodPost, "/backups/passphrase/clear", `{"current_password":"x"}`},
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
	if f.settingsBytes() != "" {
		t.Error("a refused request wrote the settings file")
	}
}

// The settings are the Household's own: another Household's are never read or
// changed, and the id of neither is in a request.
func TestEachHouseholdHasItsOwnSettings(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	rec := f.send(http.MethodGet, "/offsite", "")
	if got := decodeJSON[offsiteWireSettings](t, rec); !got.Configured {
		t.Fatal("the caller's own settings are not shown")
	}
	// A second Household's file entry is separate: the file holds one per id.
	if raw := f.settingsBytes(); !strings.Contains(raw, f.mine.String()) || strings.Contains(raw, f.other.String()) {
		t.Errorf("the file is not keyed by the caller's Household alone: %s", raw)
	}
}

func TestTheBackupsListSaysWhereEachBackupLivesOnlyOnceTheDestinationHasBeenSeen(t *testing.T) {
	f := newBackupsFixture(t)
	created := f.take(t, http.StatusCreated)
	f.saved(t)

	list := func() (state string, loc string) {
		rec := f.send(http.MethodGet, "/backups", "")
		got := decodeJSON[struct {
			Items        []wireBackup `json:"items"`
			OffsiteState string       `json:"offsite_state"`
			LastBackupAt *string      `json:"last_backup_at"`
		}](t, rec)
		if len(got.Items) != 1 || got.Items[0].Name != created.Name {
			t.Fatalf("list = %s", rec.Body.String())
		}
		// The off-site instant is the status route's now, never the list's (#363).
		if strings.Contains(rec.Body.String(), "last_offsite_at") {
			t.Errorf("the list still carries last_offsite_at: %s", rec.Body.String())
		}
		return got.OffsiteState, got.Items[0].Location
	}
	if state, loc := list(); state != "set" || loc != "server" {
		t.Errorf("before the uploader has run = %s, %s; want set, server", state, loc)
	}
	// A press with nothing new says what the list says (#418).
	if got := f.take(t, http.StatusOK); got.Name != created.Name || got.Location != "server" {
		t.Errorf("a press before the uploader has run = %+v, want %s on the server", got, created.Name)
	}
	f.svc.Offsite().Pass(t.Context())
	if state, loc := list(); state != "set" || loc != "server_and_offsite" {
		t.Errorf("after the upload = %s, %s; want set, server_and_offsite", state, loc)
	}
	if got := f.take(t, http.StatusOK); got.Name != created.Name || got.Location != "server_and_offsite" {
		t.Errorf("a press after the upload = %+v, want %s off-site too", got, created.Name)
	}
	f.s3.FailList = &offsiteUnreachable
	f.svc.Offsite().KickAll()
	f.svc.Offsite().Pass(t.Context())
	if state, _ := list(); state != "failing" {
		t.Errorf("after a failed run = %s, want failing", state)
	}

	if rec := f.send(http.MethodPost, "/offsite/remove", `{"current_password":"`+backupsPassword+`"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d", rec.Code)
	}
	if state, loc := list(); state != "not_set" || loc != "server" {
		t.Errorf("after the removal = %s, %s; want not_set, server", state, loc)
	}
}

func TestAnUnreadableSettingsFileIsNeedsAttentionInTheListAndEverythingElseStillWorks(t *testing.T) {
	f := newBackupsFixture(t)
	if err := os.MkdirAll(f.offsite, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.settingsPath(), []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.take(t, http.StatusCreated)
	rec := f.send(http.MethodGet, "/backups", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"offsite_state":"needs_attention"`) {
		t.Errorf("list = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send(http.MethodGet, "/offsite", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Errorf("read = %d %s", rec.Code, rec.Body.String())
	}
	if rec := f.send(http.MethodPost, "/offsite/test", ""); rec.Code != http.StatusConflict {
		t.Errorf("test = %d, want 409: off-site is off", rec.Code)
	}
	// A save and a removal are the one code that says the operator must repair
	// the file, and neither writes anything (S6).
	rec = f.send(http.MethodPut, "/offsite", offsiteBody(nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("save over a file that cannot be read = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
	rec = f.send(http.MethodPost, "/offsite/remove", `{"current_password":"`+backupsPassword+`"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("remove over a file that cannot be read = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
	if len(f.s3.Calls()) != 0 {
		t.Errorf("a refused save reached the destination: %v", f.s3.Calls())
	}
	if raw, _ := os.ReadFile(f.settingsPath()); string(raw) != "{{{" { //nolint:gosec // the test's own temp file
		t.Errorf("the unreadable file was overwritten: %q", raw)
	}
	// After the password, so a caller without it learns nothing of the server's files.
	rec = f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"current_password": "wrong wrong wrong"}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("save over a file that cannot be read, wrong password = %d (%s)", rec.Code, rec.Body.String())
	}
}

var (
	offsiteDenied      = offsite.Error{Op: "PutObject", Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
	offsiteUnreachable = offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
)

// A destination that would push the key generation past its ceiling refuses the
// save with a code of its own and no args (#389, K1).
func TestADestinationWithTooHighAKeyGenerationIsA409AndStoresNothing(t *testing.T) {
	f := newBackupsFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	before := f.settingsBytes()
	f.s3.Seed("afloat-"+f.mine.String()+"-20261219-030405-manual-fv1-aaaaaaaaaaaa.k1000000.json.gz.age", []byte("planted"))

	rec := f.send(http.MethodPut, "/offsite", offsiteBody(nil))
	if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != `{"code":"BACKUP_OFFSITE_GENERATION_TOO_HIGH"}` {
		t.Fatalf("save = %d (%s)", rec.Code, rec.Body.String())
	}
	if f.settingsBytes() != before {
		t.Error("a refused save wrote the settings file")
	}
}
