package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// The Household's Backup passphrase routes (#377, R1 to R4), through the session
// check, the spec validator and the generated binding, over a real database and
// the fake destination behind the Store seam.

type wirePassphrase struct {
	Set           bool `json:"set"`
	KeyGeneration int  `json:"key_generation"`
}

const (
	secondPassphrase = "a second long passphrase"
	clearBody        = `{"current_password":"` + backupsPassword + `"}`
)

func (f backupsFixture) breakSettingsFile(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(f.offsite, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.offsite, "settings.json"), []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f backupsFixture) passphraseIs(t *testing.T, want wirePassphrase) {
	t.Helper()
	rec := f.send(http.MethodGet, "/backups/passphrase", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /backups/passphrase = %d (%s)", rec.Code, rec.Body.String())
	}
	if got := decodeJSON[wirePassphrase](t, rec); got != want {
		t.Errorf("passphrase = %+v, want %+v", got, want)
	}
}

func TestTheBackupPassphraseIsReadAsABooleanAndAGenerationNeverTheValue(t *testing.T) {
	f := newBackupsFixture(t)
	rec := f.send(http.MethodGet, "/backups/passphrase", "")
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"key_generation":0,"set":false}` {
		t.Fatalf("before any set = %d %s", rec.Code, rec.Body.String())
	}
	put := f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword))
	if put.Code != http.StatusOK || strings.TrimSpace(put.Body.String()) != `{"key_generation":1,"set":true}` {
		t.Fatalf("set = %d %s", put.Code, put.Body.String())
	}
	get := f.send(http.MethodGet, "/backups/passphrase", "")
	if get.Body.String() != put.Body.String() {
		t.Errorf("the set answered %s but the read %s", put.Body.String(), get.Body.String())
	}
	want := `{"households":{"` + f.mine.String() + `":{"passphrase":"` + offsitePassphrase + `","key_generation":1}}}`
	if got := strings.TrimSpace(f.settingsBytes()); got != want {
		t.Errorf("file = %s, want the flat passphrase-only entry", got)
	}
}

func TestNoResponseOfTheBackupRoutesEverCarriesThePassphrase(t *testing.T) {
	f := newBackupsFixture(t)
	f.take(t, http.StatusCreated)
	responses := map[string]*httptest.ResponseRecorder{
		"set":                 f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword)),
		"read":                f.send(http.MethodGet, "/backups/passphrase", ""),
		"the same again":      f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword)),
		"a wrong password":    f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase+" x", "not the password")),
		"a refused shape":     f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase+" ", backupsPassword)),
		"a destination save":  f.send(http.MethodPut, "/offsite", offsiteBody(nil)),
		"the destination":     f.send(http.MethodGet, "/offsite", ""),
		"the Backups":         f.send(http.MethodGet, "/backups", ""),
		"the off-site status": f.send(http.MethodGet, "/offsite/status", ""),
		"the clear refused":   f.send(http.MethodPost, "/backups/passphrase/clear", clearBody),
	}
	for what, rec := range responses {
		for _, secret := range []string{offsitePassphrase, offsiteSecretKey, offsiteAccessKey} {
			if strings.Contains(rec.Body.String(), secret) {
				t.Errorf("%s answered %q: %s", what, secret, rec.Body.String())
			}
		}
	}
}

func TestTheSamePassphraseChangesNothingAndADifferentOneRaisesTheGenerationByOne(t *testing.T) {
	f := newBackupsFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	before := f.settingsBytes()

	rec := f.send(http.MethodPut, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword))
	if rec.Code != http.StatusOK || decodeJSON[wirePassphrase](t, rec) != (wirePassphrase{Set: true, KeyGeneration: 1}) {
		t.Fatalf("the same again = %d %s", rec.Code, rec.Body.String())
	}
	if f.settingsBytes() != before {
		t.Error("the same passphrase rewrote the file")
	}

	rec = f.send(http.MethodPut, "/backups/passphrase", passphraseBody(secondPassphrase, backupsPassword))
	if rec.Code != http.StatusOK || decodeJSON[wirePassphrase](t, rec) != (wirePassphrase{Set: true, KeyGeneration: 2}) {
		t.Fatalf("a different one = %d %s", rec.Code, rec.Body.String())
	}
	if raw := f.settingsBytes(); strings.Contains(raw, offsitePassphrase) || !strings.Contains(raw, secondPassphrase) {
		t.Errorf("file = %s, want only the current passphrase", raw)
	}
}

func TestASetIsRefusedForEachRuleItBreaksAndTheOrderIsBodyPasswordFileSettings(t *testing.T) {
	f := newBackupsFixture(t)
	for name, c := range map[string]struct {
		passphrase  string
		field, rule string
	}{
		"11 characters":           {"elevenchars", "passphrase", "min"},
		"a trailing space":        {"a long passphrase ", "passphrase", "pattern"},
		"a leading space":         {" a long passphrase", "passphrase", "pattern"},
		"more than 1024 chars":    {strings.Repeat("a", 1025), "passphrase", "max"},
		"a trailing newline":      {"a long passphrase\n", "passphrase", "pattern"},
		"12 spaces, which is all": {strings.Repeat(" ", 12), "passphrase", "pattern"},
	} {
		rec := f.send(http.MethodPut, "/backups/passphrase", passphraseBody(c.passphrase, backupsPassword))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d (%s)", name, rec.Code, rec.Body.String())
			continue
		}
		assertEnvelope(t, rec, "VALIDATION")
		if args := argsOf(t, rec); args["field"] != c.field || args["rule"] != c.rule {
			t.Errorf("%s: args = %v, want %s %s", name, args, c.field, c.rule)
		}
	}
	if f.settingsBytes() != "" {
		t.Error("a refused passphrase wrote the settings file")
	}
	// The body's shape first: a field the contract does not have, and no password.
	if rec := f.send(http.MethodPut, "/backups/passphrase", `{"passphrase":"`+offsitePassphrase+`"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a body with no password = %d, want the validator's 400", rec.Code)
	}
	// The password before the settings: a bad passphrase beside a wrong password
	// is the password's refusal, so nothing is learned about the rules.
	rec := f.send(http.MethodPut, "/backups/passphrase", passphraseBody("a long passphrase ", "not the password"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("bad passphrase + wrong password = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")
	if f.settingsBytes() != "" {
		t.Error("a refused set wrote the settings file")
	}
}

func TestAWrongPasswordChangesNothingForTheBackupPassphraseAndTheNextTryIsThrottled(t *testing.T) {
	for name, r := range map[string]struct{ method, path, body string }{
		"set":   {http.MethodPut, "/backups/passphrase", passphraseBody(secondPassphrase, "not the password")},
		"clear": {http.MethodPost, "/backups/passphrase/clear", `{"current_password":"not the password"}`},
	} {
		f2 := newBackupsFixture(t) // each wrong password arms the shared key, so one route each
		f2.passphraseSet(t, offsitePassphrase)
		b2 := f2.settingsBytes()
		rec := f2.send(r.method, r.path, r.body)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s with a wrong password = %d (%s)", name, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")
		if f2.settingsBytes() != b2 {
			t.Errorf("%s with a wrong password changed the file", name)
		}
		// The shared key: the right password inside the window is a 429 on any route.
		for route, again := range map[string]struct{ method, path, body string }{
			"set":    {http.MethodPut, "/backups/passphrase", passphraseBody(secondPassphrase, backupsPassword)},
			"clear":  {http.MethodPost, "/backups/passphrase/clear", clearBody},
			"remove": {http.MethodPost, "/offsite/remove", clearBody},
			"change": {http.MethodPost, "/auth/local/change-password", `{"current_password":"` + backupsPassword + `","new_password":"tikus putih di lumbung"}`},
		} {
			rec := f2.send(again.method, again.path, again.body)
			if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
				t.Errorf("%s after a failed %s = %d, want 429 with Retry-After", route, name, rec.Code)
			}
		}
		if f2.settingsBytes() != b2 {
			t.Errorf("a throttled call after a failed %s changed the file", name)
		}
	}
}

func TestAnUnreadableSettingsFileIsTheOneCodeOnTheBackupPassphraseRoutesAndNothingIsWritten(t *testing.T) {
	f := newBackupsFixture(t)
	f.breakSettingsFile(t)
	// A bad passphrase beside an unreadable file: the file is looked at first.
	rec := f.send(http.MethodPut, "/backups/passphrase", passphraseBody("a long passphrase ", backupsPassword))
	if rec.Code != http.StatusConflict {
		t.Fatalf("set = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
	rec = f.send(http.MethodPost, "/backups/passphrase/clear", clearBody)
	if rec.Code != http.StatusConflict {
		t.Fatalf("clear = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
	// The read keeps its answer: the blank one.
	if rec := f.send(http.MethodGet, "/backups/passphrase", ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"set":false`) {
		t.Errorf("read = %d %s", rec.Code, rec.Body.String())
	}
	if f.settingsBytes() != "{{{" {
		t.Errorf("the unreadable file was written over: %q", f.settingsBytes())
	}
}

// ---- clear ----

func TestClearKeepsTheGenerationLeavesTheEntryAtItAndIsIdempotent(t *testing.T) {
	f := newBackupsFixture(t)
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("clear with nothing set = %d (%s)", rec.Code, rec.Body.String())
	}
	if f.settingsBytes() != "" {
		t.Error("clearing nothing wrote the file")
	}
	f.passphraseSet(t, offsitePassphrase)
	f.passphraseSet(t, secondPassphrase)
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("clear = %d (%s)", rec.Code, rec.Body.String())
	}
	if got, want := strings.TrimSpace(f.settingsBytes()), `{"households":{"`+f.mine.String()+`":{"key_generation":2}}}`; got != want {
		t.Errorf("file = %s, want %s", got, want)
	}
	f.passphraseIs(t, wirePassphrase{Set: false, KeyGeneration: 2})
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent {
		t.Errorf("clearing twice = %d", rec.Code)
	}
	// A set after a clear takes the next generation.
	f.passphraseSet(t, secondPassphrase)
	f.passphraseIs(t, wirePassphrase{Set: true, KeyGeneration: 3})
}

// R3: the password is asked before any refusal is waiting to be told. A wrong
// one is its own attempt on the throttle, so it has a fixture of its own.
func TestClearAsksThePasswordBeforeTheOffsiteRefusal(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	before := f.settingsBytes()

	rec := f.send(http.MethodPost, "/backups/passphrase/clear", `{"current_password":"not the password"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("clear with a wrong password = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "INVALID_CURRENT_PASSWORD")
	if f.settingsBytes() != before {
		t.Error("a refused clear changed the file")
	}
}

// R3: with off-site storage set the clear is refused first, and Remove first is
// the way out. The mail refusal (BACKUP_PASSPHRASE_USED_BY_MAIL, checked second)
// is tested in mail_test.go.
func TestClearIsRefusedWhileOffsiteStorageIsSet(t *testing.T) {
	f := newBackupsFixture(t)
	f.saved(t)
	before := f.settingsBytes()

	rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody)
	if rec.Code != http.StatusConflict {
		t.Fatalf("clear with off-site set = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_PASSPHRASE_USED_BY_OFFSITE")
	if f.settingsBytes() != before {
		t.Error("a refused clear changed the file")
	}
	f.passphraseIs(t, wirePassphrase{Set: true, KeyGeneration: 1})

	if rec := f.send(http.MethodPost, "/offsite/remove", clearBody); rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d", rec.Code)
	}
	if rec := f.send(http.MethodPost, "/backups/passphrase/clear", clearBody); rec.Code != http.StatusNoContent {
		t.Fatalf("clear after a remove = %d (%s)", rec.Code, rec.Body.String())
	}
	f.passphraseIs(t, wirePassphrase{Set: false, KeyGeneration: 1})
}

// ---- off-site storage needs the passphrase (R4) ----

func TestASaveWithNoPassphraseIsA409AndStoresAndListsNothing(t *testing.T) {
	f := newBackupsFixture(t)
	rec := f.send(http.MethodPut, "/offsite", offsiteBody(nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("save with no passphrase = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_PASSPHRASE_NOT_SET")

	// Before the settings are judged and before the destination is listed.
	for name, extra := range map[string]map[string]any{
		"a bad endpoint":  {"endpoint": "https://169.254.169.254"},
		"an unreachable":  {"endpoint": "https://unreachable.example.test"},
		"a missing key":   {"access_key_id": nil},
		"the old payload": {},
	} {
		rec := f.send(http.MethodPut, "/offsite", offsiteBody(extra))
		if rec.Code != http.StatusConflict {
			t.Errorf("%s with no passphrase = %d (%s)", name, rec.Code, rec.Body.String())
			continue
		}
		assertEnvelope(t, rec, "BACKUP_PASSPHRASE_NOT_SET")
	}
	if len(f.s3.Calls()) != 0 || f.settingsBytes() != "" {
		t.Errorf("a refused save reached the destination %v or the file", f.s3.Calls())
	}

	// After the password: a wrong one is the password's refusal.
	rec = f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"current_password": "not the password"}))
	if rec.Code != http.StatusForbidden {
		t.Errorf("no passphrase + wrong password = %d, want 403", rec.Code)
	}
}

func TestAnUnreadableFileIsTheSavesRefusalBeforeTheMissingPassphrase(t *testing.T) {
	f := newBackupsFixture(t)
	f.breakSettingsFile(t)
	rec := f.send(http.MethodPut, "/offsite", offsiteBody(nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("save = %d (%s)", rec.Code, rec.Body.String())
	}
	assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_UNREADABLE")
}

func TestASaveNoLongerTakesAPassphrase(t *testing.T) {
	f := newBackupsFixture(t)
	f.passphraseSet(t, offsitePassphrase)
	rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"passphrase": secondPassphrase}))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("a save with a passphrase = %d (%s), want the validator's 400", rec.Code, rec.Body.String())
	}
	f.passphraseIs(t, wirePassphrase{Set: true, KeyGeneration: 1})
}

// ---- a passphrase with no destination ----

func TestAPassphraseWithNoDestinationIsNotOffsiteStorageAndRestoresStillOpenAnAgeUpload(t *testing.T) {
	f := newBackupsFixture(t)
	f.passphraseSet(t, offsitePassphrase)

	if rec := f.send(http.MethodGet, "/offsite", ""); !strings.Contains(rec.Body.String(), `"configured":false`) {
		t.Errorf("read = %s, want configured false", rec.Body.String())
	}
	for what, r := range map[string]struct{ method, path string }{
		"test": {http.MethodPost, "/offsite/test"}, "list": {http.MethodGet, "/offsite/backups"},
	} {
		rec := f.send(r.method, r.path, "")
		if rec.Code != http.StatusConflict {
			t.Errorf("%s = %d (%s), want 409", what, rec.Code, rec.Body.String())
			continue
		}
		assertEnvelope(t, rec, "BACKUP_OFFSITE_NOT_SET")
	}
	if rec := f.send(http.MethodGet, "/backups", ""); !strings.Contains(rec.Body.String(), `"offsite_state":"not_set"`) {
		t.Errorf("list = %s, want offsite_state not_set", rec.Body.String())
	}
	if rec := f.send(http.MethodPost, "/offsite/remove", clearBody); rec.Code != http.StatusNoContent {
		t.Errorf("remove = %d", rec.Code)
	}
	f.passphraseIs(t, wirePassphrase{Set: true, KeyGeneration: 1})

	// An uploaded .age file is opened with the passphrase typed with it, as ever.
	taken := f.take(t, http.StatusCreated)
	plain, err := os.ReadFile(filepath.Join(f.dir, taken.Name))
	if err != nil {
		t.Fatal(err)
	}
	typed := offsitePassphrase
	if rec := f.upload(t, &typed, sealedBy(t, plain, offsitePassphrase)); rec.Code != http.StatusOK {
		t.Errorf("an .age upload with a passphrase-only entry = %d (%s)", rec.Code, rec.Body.String())
	}
}

// What was stored before #377 keeps opening: an entry with a destination, in the
// shape it always had, reads and works as before.
func TestAnEntryWrittenBeforeThePassphraseHadItsOwnPlaceStillReadsAndSaves(t *testing.T) {
	f := newBackupsFixture(t)
	set := offsite.Settings{
		Endpoint: "https://s3.fake.example.test", Bucket: "afloat-backups", Region: "auto", PathStyle: true,
		AccessKey: offsiteAccessKey, SecretKey: offsiteSecretKey, Passphrase: offsitePassphrase, KeyGeneration: 3,
	}
	if err := offsite.NewSettingsFile(f.offsite).Set(f.mine.String(), set); err != nil {
		t.Fatal(err)
	}
	f.passphraseIs(t, wirePassphrase{Set: true, KeyGeneration: 3})
	rec := f.send(http.MethodGet, "/offsite", "")
	if got := decodeJSON[offsiteWireSettings](t, rec); !got.Configured || !got.AccessKeyIDSet {
		t.Errorf("read = %s", rec.Body.String())
	}
	if rec := f.send(http.MethodPut, "/offsite", offsiteBody(map[string]any{"region": "eu-west-1"})); rec.Code != http.StatusOK {
		t.Errorf("save = %d (%s)", rec.Code, rec.Body.String())
	}
	f.passphraseIs(t, wirePassphrase{Set: true, KeyGeneration: 3})
}

// fillSettingsFile gives other Households entries until the file has no room for
// another whole entry, keeping what it already holds.
func (f backupsFixture) fillSettingsFile(t *testing.T) string {
	t.Helper()
	const limit = 4 << 20
	entries, err := offsite.LoadAll(f.offsite)
	if err != nil {
		t.Fatal(err)
	}
	add := func(i, n int) {
		entries[fmt.Sprintf("00000000-0000-7000-8000-%012x", i)] = offsite.Settings{Passphrase: strings.Repeat("a", n), KeyGeneration: 1}
	}
	size := func() int {
		raw, err := json.Marshal(map[string]any{"households": entries})
		if err != nil {
			t.Fatal(err)
		}
		return len(raw) + 1
	}
	add(0, 1024)
	one := size()
	add(1, 1024)
	each := size() - one
	n := (limit - one) / each
	for i := 1; i <= n; i++ {
		add(i, 1024)
	}
	// Shorter entries take what is left, down to less than the shortest one.
	for i, room := n+1, limit-size(); room >= each-1024+12; i, room = i+1, limit-size() {
		add(i, min(1024, room-(each-1024)))
	}
	if err := offsite.SaveAll(f.offsite, entries); err != nil {
		t.Fatal(err)
	}
	return f.settingsBytes()
}

func TestASaveTheSettingsFileHasNoRoomForIsRefusedAndLeavesItAsItWas(t *testing.T) {
	refused := func(t *testing.T, f backupsFixture, path, body string) {
		t.Helper()
		before := f.fillSettingsFile(t)
		rec := f.send(http.MethodPut, path, body)
		if rec.Code != http.StatusConflict {
			t.Fatalf("PUT %s = %d (%s)", path, rec.Code, rec.Body.String())
		}
		assertEnvelope(t, rec, "BACKUP_OFFSITE_SETTINGS_FULL")
		if f.settingsBytes() != before {
			t.Error("the refused save changed the file")
		}
		if rec := f.send(http.MethodGet, "/backups", ""); strings.Contains(rec.Body.String(), "needs_attention") {
			t.Errorf("off-site is off after a refused save: %s", rec.Body.String())
		}
	}
	t.Run("the Backup passphrase", func(t *testing.T) {
		f := newBackupsFixture(t)
		refused(t, f, "/backups/passphrase", passphraseBody(offsitePassphrase, backupsPassword))
		f.passphraseIs(t, wirePassphrase{})
	})
	t.Run("off-site storage", func(t *testing.T) {
		f := newBackupsFixture(t)
		f.passphraseSet(t, offsitePassphrase)
		refused(t, f, "/offsite", offsiteBody(nil))
	})
}
