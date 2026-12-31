// Adapted from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/settings_test.go).
// Afloat: the file holds an entry per Household, so the tests go through
// saveOne and loadOne (one entry under testHousehold) and the file literals are
// wrapped in the document; the per-Household tests at the end are Afloat's.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const goodPassphrase = "correct horse battery"

const testHousehold = "0192f0a0-0000-7000-8000-000000000001"

func saveOne(dir string, s Settings) error { return SaveAll(dir, Entries{testHousehold: s}) }

func loadOne(dir string) (Settings, error) {
	e, err := LoadAll(dir)
	if err != nil {
		return Settings{}, err
	}
	return e[testHousehold], nil
}

// wrapped is an entry's JSON inside the file's document.
func wrapped(entry string) string { return `{"households":{"` + testHousehold + `":` + entry + `}}` }

func goodSettings() Settings {
	return Settings{
		Endpoint:      "https://s3.example.com",
		Bucket:        "uruni-backups",
		Region:        "auto",
		AccessKey:     "AKIAEXAMPLE",
		SecretKey:     "secret-example-key",
		Passphrase:    goodPassphrase,
		KeyGeneration: 1,
	}
}

func settingsDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), SettingsDirName)
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

func TestSaveCreatesTheDirectory0700AndTheFile0600(t *testing.T) {
	// Not parallel: it changes the umask-independent bits only by chmod, but the
	// process umask is shared state other tests in this binary do not touch.
	dir := settingsDir(t)
	if err := saveOne(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	if got := mode(t, dir); got != 0o700 {
		t.Errorf("directory mode = %o, want 700", got)
	}
	file := filepath.Join(dir, SettingsFileName)
	if got := mode(t, file); got != 0o600 {
		t.Errorf("file mode = %o, want 600", got)
	}
	got, err := loadOne(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got != goodSettings() {
		t.Errorf("round trip = %+v, want %+v", got, goodSettings())
	}
}

func TestSaveTightensAnExistingLooseDirectoryAndKeepsTheFile0600OnOverwrite(t *testing.T) {
	dir := settingsDir(t)
	if err := os.Mkdir(dir, 0o755); err != nil { //nolint:gosec // the point: a directory that starts loose
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // as above, whatever the umask made of it
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		s := goodSettings()
		s.KeyGeneration = i + 1
		if err := saveOne(dir, s); err != nil {
			t.Fatal(err)
		}
		if got := mode(t, dir); got != 0o700 {
			t.Errorf("save %d: directory mode = %o, want 700", i, got)
		}
		if got := mode(t, filepath.Join(dir, SettingsFileName)); got != 0o600 {
			t.Errorf("save %d: file mode = %o, want 600", i, got)
		}
	}
}

func TestSaveLeavesNoTempFileBehind(t *testing.T) {
	dir := settingsDir(t)
	for i := 0; i < 3; i++ {
		if err := saveOne(dir, goodSettings()); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != SettingsFileName {
		t.Errorf("directory holds %v, want only %s", entries, SettingsFileName)
	}
}

// The order is the point of an atomic write: the temp file's bytes are on disk
// before it takes the final name, and the directory is synced after the rename.
func TestSaveSyncsTheFileThenRenamesThenSyncsTheDirectory(t *testing.T) {
	dir := settingsDir(t)
	var steps []string
	ops := fileOps{
		syncFile: func(f *os.File) error { steps = append(steps, "syncFile"); return f.Sync() },
		rename:   func(a, b string) error { steps = append(steps, "rename"); return os.Rename(a, b) },
		syncDir:  func(d string) error { steps = append(steps, "syncDir"); return syncDirectory(d) },
	}
	if err := saveSettings(ops, dir, Entries{testHousehold: goodSettings()}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(steps, ","); got != "syncFile,rename,syncDir" {
		t.Errorf("steps = %s, want syncFile,rename,syncDir", got)
	}
}

func TestAFailedWriteLeavesTheOldFileWholeAndNoTemp(t *testing.T) {
	dir := settingsDir(t)
	old := goodSettings()
	if err := saveOne(dir, old); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("disk full")
	for name, ops := range map[string]fileOps{
		"sync fails": {
			syncFile: func(*os.File) error { return boom },
			rename:   os.Rename,
			syncDir:  syncDirectory,
		},
		"rename fails": {
			syncFile: func(f *os.File) error { return f.Sync() },
			rename:   func(string, string) error { return boom },
			syncDir:  syncDirectory,
		},
	} {
		next := goodSettings()
		next.Bucket = "somewhere-else"
		if err := saveSettings(ops, dir, Entries{testHousehold: next}); !errors.Is(err, boom) {
			t.Errorf("%s: err = %v, want the failure", name, err)
		}
		got, err := loadOne(dir)
		if err != nil || got != old {
			t.Errorf("%s: file after = %+v, %v; want the old settings untouched", name, got, err)
		}
		entries, _ := os.ReadDir(dir)
		if len(entries) != 1 {
			t.Errorf("%s: directory holds %d entries, want only the settings file", name, len(entries))
		}
	}
}

func TestSaveWithNoDirectoryIsRefusedNotWrittenToTheWorkingDirectory(t *testing.T) {
	if err := saveOne("", goodSettings()); err == nil {
		t.Fatal("saveOne(\"\") succeeded")
	}
}

func TestLoadOfAMissingFileIsTheZeroSettings(t *testing.T) {
	got, err := loadOne(settingsDir(t))
	if err != nil || got != (Settings{}) {
		t.Errorf("LoadSettings = %+v, %v; want zero, nil", got, err)
	}
}

func TestLoadRefusesAFileItWillNotUse(t *testing.T) {
	good := goodSettings()
	cases := map[string]string{
		"empty file":          ``,
		"not json":            `{"households":`,
		"an entry at the top": `{"endpoint":"https://s3.example.com","key_generation":1}`,
		"unknown top field":   `{"households":{},"extra":1}`,
		"unknown field":       wrapped(`{"endpoint":"https://s3.example.com","extra":1,"key_generation":1}`),
		"two values":          `{"households":{}} {"households":{}}`,
		"wrong type":          wrapped(`{"key_generation":"1"}`),
		"negative generation": wrapped(`{"key_generation":-1}`),
		"partial settings":    wrapped(`{"endpoint":"https://s3.example.com","key_generation":1}`),
		"no generation":       wrapped(`{"endpoint":"` + good.Endpoint + `","bucket":"` + good.Bucket + `","region":"auto","access_key":"a","secret_key":"b","passphrase":"` + goodPassphrase + `"}`),
		"short passphrase":    wrapped(`{"endpoint":"` + good.Endpoint + `","bucket":"` + good.Bucket + `","region":"auto","access_key":"a","secret_key":"b","passphrase":"short","key_generation":1}`),
		"link-local address":  wrapped(`{"endpoint":"https://169.254.169.254","bucket":"` + good.Bucket + `","region":"auto","path_style":true,"access_key":"a","secret_key":"b","passphrase":"` + goodPassphrase + `","key_generation":1}`),
		"not a household id":  `{"households":{"Household-1":{"key_generation":1}}}`,
		"an upper-case id":    `{"households":{"0192F0A0-0000-7000-8000-000000000001":{"key_generation":1}}}`,
		"too large":           wrapped(`{"key_generation":1,"endpoint":"` + strings.Repeat("a", maxSettingsBytes) + `"}`),
	}
	for name, content := range cases {
		dir := settingsDir(t)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := loadOne(dir)
		if !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v, want ErrInvalidSettings", name, err)
		}
		if got != (Settings{}) {
			t.Errorf("%s: settings = %+v, want none from a file that is refused", name, got)
		}
	}
}

func TestLoadOfAnUnreadableFileIsAnErrorButNotInvalid(t *testing.T) {
	dir := settingsDir(t)
	if err := saveOne(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, SettingsFileName)
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(file, 0o600) })
	if f, err := os.Open(file); err == nil { //nolint:gosec // the test's own temp file; as root, mode 0 stops nobody
		_ = f.Close()
		t.Skip("file mode 0 is still readable here")
	}
	got, err := loadOne(dir)
	if err == nil || errors.Is(err, ErrInvalidSettings) {
		t.Errorf("err = %v, want a read error that is not ErrInvalidSettings", err)
	}
	if got != (Settings{}) {
		t.Errorf("settings = %+v, want none", got)
	}
}

func TestLoadOfADirectoryWhereTheFileShouldBeIsAnError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("directories open differently")
	}
	dir := settingsDir(t)
	if err := os.MkdirAll(filepath.Join(dir, SettingsFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOne(dir); err == nil {
		t.Error("LoadSettings succeeded on a directory")
	}
}

// A named pipe with no writer blocks a plain open for good (review of #436).
func TestLoadOfANamedPipeIsRefusedAndDoesNotWait(t *testing.T) {
	for _, tc := range []struct {
		name string
		pipe func(dir string) string
	}{
		{"under the file's name", func(dir string) string { return filepath.Join(dir, SettingsFileName) }},
		{"behind a symlink", func(dir string) string { return filepath.Join(dir, "pipe") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := settingsDir(t)
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			file, pipe := filepath.Join(dir, SettingsFileName), tc.pipe(dir)
			if err := syscall.Mkfifo(pipe, 0o600); err != nil {
				t.Fatal(err)
			}
			if pipe != file {
				if err := os.Symlink(pipe, file); err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan error, 1)
			go func() {
				_, err := LoadAll(dir)
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, ErrInvalidSettings) {
					t.Errorf("LoadAll = %v, want ErrInvalidSettings", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("LoadAll is still waiting on the pipe")
			}
		})
	}
}

// Remove leaves the file holding only key_generation (ADR-053).
func TestAnEmptySettingsFileHoldsOnlyTheKeyGeneration(t *testing.T) {
	dir := settingsDir(t)
	if err := saveOne(dir, Settings{KeyGeneration: 3}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, SettingsFileName)) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != wrapped(`{"key_generation":3}`) {
		t.Errorf("file = %s, want only the key generation", got)
	}
	got, err := loadOne(dir)
	if err != nil || got != (Settings{KeyGeneration: 3}) || !got.IsEmpty() {
		t.Errorf("LoadSettings = %+v, %v; want an empty Settings at generation 3", got, err)
	}
}

func TestValidateNamesTheFieldAtFault(t *testing.T) {
	cases := []struct {
		name  string
		edit  func(*Settings)
		field string
	}{
		{"valid", func(*Settings) {}, ""},
		{"endpoint missing", func(s *Settings) { s.Endpoint = "" }, "endpoint"},
		{"endpoint is not a url", func(s *Settings) { s.Endpoint = "s3.example.com" }, "endpoint"},
		{"endpoint ftp", func(s *Settings) { s.Endpoint = "ftp://s3.example.com" }, "endpoint"},
		{"endpoint with a path", func(s *Settings) { s.Endpoint = "https://s3.example.com/bucket" }, "endpoint"},
		{"endpoint with credentials", func(s *Settings) { s.Endpoint = "https://a:b@s3.example.com" }, "endpoint"},
		{"endpoint link-local", func(s *Settings) { s.Endpoint = "https://169.254.169.254"; s.PathStyle = true }, "endpoint"},
		{"endpoint plain http to a public address", func(s *Settings) { s.Endpoint = "http://8.8.8.8"; s.PathStyle = true }, "endpoint"},
		{"endpoint plain http to a private address", func(s *Settings) { s.Endpoint = "http://10.0.0.5:9000"; s.PathStyle = true }, ""},
		{"endpoint ip without path style", func(s *Settings) { s.Endpoint = "http://10.0.0.5:9000" }, "path_style"},
		{"endpoint plain http hostname is judged at dial time", func(s *Settings) { s.Endpoint = "http://minio.lan:9000" }, ""},
		{"bucket missing", func(s *Settings) { s.Bucket = "" }, "bucket"},
		{"bucket upper case", func(s *Settings) { s.Bucket = "Uruni" }, "bucket"},
		{"bucket too short", func(s *Settings) { s.Bucket = "ab" }, "bucket"},
		{"bucket with dots dots", func(s *Settings) { s.Bucket = "my..bucket" }, "bucket"},
		{"region missing", func(s *Settings) { s.Region = "" }, "region"},
		{"access key missing", func(s *Settings) { s.AccessKey = "" }, "access_key"},
		{"access key with a space", func(s *Settings) { s.AccessKey = "AK IA" }, "access_key"},
		{"secret key missing", func(s *Settings) { s.SecretKey = "" }, "secret_key"},
		{"secret key with a newline", func(s *Settings) { s.SecretKey = "abc\n" }, "secret_key"},
		{"passphrase missing", func(s *Settings) { s.Passphrase = "" }, "passphrase"},
		{"passphrase too short", func(s *Settings) { s.Passphrase = "eleven char" }, "passphrase"},
		{"passphrase twelve characters", func(s *Settings) { s.Passphrase = "twelve chars" }, ""},
		{"passphrase with a trailing space", func(s *Settings) { s.Passphrase = goodPassphrase + " " }, "passphrase"},
	}
	for _, c := range cases {
		s := goodSettings()
		c.edit(&s)
		err := s.Validate()
		var fe *FieldError
		switch {
		case c.field == "" && err != nil:
			t.Errorf("%s: err = %v, want valid", c.name, err)
		case c.field != "" && !errors.As(err, &fe):
			t.Errorf("%s: err = %v, want a FieldError for %s", c.name, err, c.field)
		case c.field != "" && fe.Field != c.field:
			t.Errorf("%s: field = %s, want %s", c.name, fe.Field, c.field)
		}
	}
}

func TestEmptySettingsAreValidToLoadButNotToSave(t *testing.T) {
	if err := (Settings{KeyGeneration: 2}).Validate(); err != nil {
		t.Errorf("Validate on empty settings = %v, want nil", err)
	}
	var fe *FieldError
	if err := (Settings{}).RequireComplete(); !errors.As(err, &fe) || fe.Field != "endpoint" {
		t.Errorf("RequireComplete on empty settings = %v, want a FieldError for endpoint", err)
	}
}

// The shape rules New enforces and Validate repeats must agree: a Settings that
// validates must always build a client.
func TestAValidSettingsAlwaysBuildsAClient(t *testing.T) {
	for _, s := range []Settings{
		goodSettings(),
		{Endpoint: "http://10.0.0.5:9000", Bucket: "bk1", Region: "us-east-1", PathStyle: true, AccessKey: "a", SecretKey: "b", Passphrase: goodPassphrase, KeyGeneration: 1},
		{Endpoint: "http://[fd12::1]:9000", Bucket: "bk1", Region: "us-east-1", PathStyle: true, AccessKey: "a", SecretKey: "b", Passphrase: goodPassphrase, KeyGeneration: 1},
	} {
		if err := s.Validate(); err != nil {
			t.Fatalf("%s: Validate = %v", s.Endpoint, err)
		}
		if _, err := New(s.Config()); err != nil {
			t.Errorf("%s: Validate passed but New refused: %v", s.Endpoint, err)
		}
	}
}

// A crash between CreateTemp and rename leaves a 0600 file with the secrets in it.
func TestSaveSweepsTempFilesAnInterruptedWriteLeft(t *testing.T) {
	dir := settingsDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := []string{SettingsFileName + ".123456.tmp", SettingsFileName + ".abc.tmp"}
	for _, n := range stale {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(`{"secret_key":"left behind"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Not ours: it stays.
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := saveOne(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, ","); got != "notes.txt,"+SettingsFileName {
		t.Errorf("directory holds %s, want only notes.txt and the settings file", got)
	}
}

func TestSweepTempsLeavesTheSettingsFileAndToleratesNoDirectory(t *testing.T) {
	dir := settingsDir(t)
	SweepTemps(dir) // missing directory: nothing to do
	SweepTemps("")
	if err := saveOne(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, SettingsFileName+".9.tmp"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	SweepTemps(dir)
	if _, err := loadOne(dir); err != nil {
		t.Errorf("the settings file did not survive the sweep: %v", err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("directory holds %d entries after the sweep, want 1", len(entries))
	}
}

// A directory fsync that fails after the rename: the new file is in place, and the
// error says so, so a caller can treat the save as having happened.
func TestAFailedDirectorySyncAfterTheRenameLeavesTheNewFileAndSaysSo(t *testing.T) {
	dir := settingsDir(t)
	if err := saveOne(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("EIO")
	ops := fileOps{
		syncFile: func(f *os.File) error { return f.Sync() },
		rename:   os.Rename,
		syncDir:  func(string) error { return boom },
	}
	next := goodSettings()
	next.Bucket = "another-bucket"
	err := saveSettings(ops, dir, Entries{testHousehold: next})
	if !errors.Is(err, ErrNotDurable) || !errors.Is(err, boom) {
		t.Fatalf("err = %v, want ErrNotDurable wrapping the sync failure", err)
	}
	got, lerr := loadOne(dir)
	if lerr != nil || got != next {
		t.Errorf("file after = %+v, %v; want the new settings in place", got, lerr)
	}
	// A failure BEFORE the rename is not "not durable": the old file stands.
	pre := fileOps{syncFile: func(*os.File) error { return boom }, rename: os.Rename, syncDir: syncDirectory}
	if err := saveSettings(pre, dir, Entries{testHousehold: goodSettings()}); errors.Is(err, ErrNotDurable) {
		t.Errorf("a failure before the rename was reported as not durable: %v", err)
	}
}

// ---- Afloat: one file, an entry per Household (ADR 0007, S1) ----

const otherHousehold = "0192f0a0-0000-7000-8000-000000000002"

func TestTheFileHoldsAnEntryPerHouseholdAndAWriteKeepsTheOthers(t *testing.T) {
	f := NewSettingsFile(settingsDir(t))
	a, b := goodSettings(), goodSettings()
	b.Bucket = "the-other-bucket"
	b.KeyGeneration = 4
	if err := f.Set(testHousehold, a); err != nil {
		t.Fatal(err)
	}
	if err := f.Set(otherHousehold, b); err != nil {
		t.Fatal(err)
	}
	// Changing one leaves the other as it was.
	a.Region = "eu-west-1"
	if err := f.Set(testHousehold, a); err != nil {
		t.Fatal(err)
	}
	gotA, errA := f.Get(testHousehold)
	gotB, errB := f.Get(otherHousehold)
	if errA != nil || errB != nil || gotA != a || gotB != b {
		t.Errorf("got %+v, %v and %+v, %v; want %+v and %+v", gotA, errA, gotB, errB, a, b)
	}
	// A Household with no entry has none, and no error.
	third, err := f.Get("0192f0a0-0000-7000-8000-000000000003")
	if err != nil || third != (Settings{}) {
		t.Errorf("a Household with no entry = %+v, %v", third, err)
	}
}

func TestSetRefusesToWriteOverAFileItCouldNotRead(t *testing.T) {
	dir := settingsDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, SettingsFileName)
	const junk = "not json at all"
	if err := os.WriteFile(path, []byte(junk), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewSettingsFile(dir)
	if err := f.Set(testHousehold, goodSettings()); !errors.Is(err, ErrInvalidSettings) {
		t.Fatalf("Set over an invalid file = %v, want ErrInvalidSettings", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != junk { //nolint:gosec // the test's own temp file
		t.Errorf("the file was changed to %q; another Household's entries may be in it", raw)
	}
	if _, err := f.Get(testHousehold); !errors.Is(err, ErrInvalidSettings) {
		t.Errorf("Get on an invalid file = %v, want ErrInvalidSettings", err)
	}
}

// A file the operator repaired is read at the next request, with no restart.
func TestAFileRepairedByHandIsReadAtTheNextAsk(t *testing.T) {
	dir := settingsDir(t)
	f := NewSettingsFile(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, SettingsFileName)
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get(testHousehold); err == nil {
		t.Fatal("a broken file was read")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Get(testHousehold); err != nil || got != (Settings{}) {
		t.Errorf("after the repair = %+v, %v; want none and no error", got, err)
	}
}

func TestSetRefusesAnIdThatIsNotCanonical(t *testing.T) {
	f := NewSettingsFile(settingsDir(t))
	for _, id := range []string{"", "x", "0192F0A0-0000-7000-8000-000000000001", testHousehold + " "} {
		if err := f.Set(id, goodSettings()); err == nil {
			t.Errorf("Set(%q) succeeded", id)
		}
	}
}

// Writes are serialised: concurrent saves of different Households all land.
func TestConcurrentSetsOfDifferentHouseholdsAllLand(t *testing.T) {
	f := NewSettingsFile(settingsDir(t))
	const n = 12
	ids := make([]string, n)
	var wg sync.WaitGroup
	for i := range ids {
		ids[i] = fmt.Sprintf("0192f0a0-0000-7000-8000-%012d", i+1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := goodSettings()
			s.KeyGeneration = i + 1
			if err := f.Set(ids[i], s); err != nil {
				t.Errorf("Set %d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	for i, id := range ids {
		got, err := f.Get(id)
		if err != nil || got.KeyGeneration != i+1 {
			t.Errorf("entry %d = %+v, %v; a concurrent write lost it", i, got, err)
		}
	}
}

// The Household's entry may hold a passphrase and no destination (ADR 0009,
// M14, #377 R1): a flat shape, the destination's keys absent.
func TestAPassphraseOnlyEntryIsValidAndRoundTrips(t *testing.T) {
	entry := Settings{Passphrase: goodPassphrase, KeyGeneration: 2}
	if err := entry.Validate(); err != nil {
		t.Fatalf("Validate = %v, want a passphrase-only entry valid", err)
	}
	if entry.IsEmpty() || entry.HasDestination() {
		t.Errorf("IsEmpty = %v, HasDestination = %v; want a passphrase and no destination", entry.IsEmpty(), entry.HasDestination())
	}
	dir := settingsDir(t)
	if err := saveOne(dir, entry); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, SettingsFileName)) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != wrapped(`{"passphrase":"`+goodPassphrase+`","key_generation":2}`) {
		t.Errorf("file = %s, want the flat passphrase-only shape", got)
	}
	got, err := loadOne(dir)
	if err != nil || got != entry {
		t.Errorf("load = %+v, %v; want %+v", got, err, entry)
	}
}

func TestAPassphraseOnlyEntryIsHeldToThePassphraseRulesAndNeedsAGeneration(t *testing.T) {
	var fe *FieldError
	for name, p := range map[string]string{
		"too short":       "eleven char",
		"trailing space":  goodPassphrase + " ",
		"leading newline": "\n" + goodPassphrase,
	} {
		if err := (Settings{Passphrase: p, KeyGeneration: 1}).Validate(); !errors.As(err, &fe) || fe.Field != "passphrase" {
			t.Errorf("%s: err = %v, want a FieldError for passphrase", name, err)
		}
	}
	dir := settingsDir(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"no generation":      wrapped(`{"passphrase":"` + goodPassphrase + `"}`),
		"a short passphrase": wrapped(`{"passphrase":"short","key_generation":1}`),
	} {
		if err := os.WriteFile(filepath.Join(dir, SettingsFileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadOne(dir); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: err = %v, want ErrInvalidSettings", name, err)
		}
	}
}

// The destination rules apply whenever any destination field is set, and a
// destination with no passphrase is never an entry (R1, R4).
func TestADestinationFieldBringsEveryDestinationRuleAndAPassphrase(t *testing.T) {
	cases := map[string]Settings{
		"a destination and no passphrase": func() Settings { s := goodSettings(); s.Passphrase = ""; return s }(),
		"an endpoint alone":               {Endpoint: "https://s3.example.com", Passphrase: goodPassphrase, KeyGeneration: 1},
		"a bucket alone":                  {Bucket: "bk1", Passphrase: goodPassphrase, KeyGeneration: 1},
		"a region alone":                  {Region: "auto", Passphrase: goodPassphrase, KeyGeneration: 1},
		"keys alone":                      {AccessKey: "a", SecretKey: "b", Passphrase: goodPassphrase, KeyGeneration: 1},
		"a secret key alone":              {SecretKey: "b", Passphrase: goodPassphrase, KeyGeneration: 1},
	}
	for name, s := range cases {
		var fe *FieldError
		if err := s.Validate(); !errors.As(err, &fe) {
			t.Errorf("%s: Validate = %v, want a FieldError", name, err)
		}
		if !s.HasDestination() {
			t.Errorf("%s: HasDestination = false", name)
		}
		// And a file holding it is refused whole, as a partial entry always was.
		dir := settingsDir(t)
		if err := saveOne(dir, s); err != nil {
			t.Fatal(err)
		}
		if _, err := loadOne(dir); !errors.Is(err, ErrInvalidSettings) {
			t.Errorf("%s: load err = %v, want ErrInvalidSettings", name, err)
		}
	}
	var fe *FieldError
	if err := cases["a destination and no passphrase"].Validate(); !errors.As(err, &fe) || fe.Field != "passphrase" || fe.Rule() != "required" {
		t.Errorf("destination without a passphrase: %v, want passphrase required", err)
	}
}

func TestPathStyleAloneIsNotADestination(t *testing.T) {
	if (Settings{PathStyle: true, KeyGeneration: 1}).HasDestination() {
		t.Error("HasDestination = true for the path-style flag alone")
	}
}

// What is stored now keeps reading as before (#377: migration of existing entries).
func TestAnEntryWithADestinationReadsAsItAlwaysDid(t *testing.T) {
	dir := settingsDir(t)
	if err := saveOne(dir, goodSettings()); err != nil {
		t.Fatal(err)
	}
	got, err := loadOne(dir)
	if err != nil || got != goodSettings() || !got.HasDestination() {
		t.Errorf("load = %+v, %v", got, err)
	}
}

// filledTo is entries whose file is exactly size bytes, the newline included.
func filledTo(t *testing.T, size int) Entries {
	t.Helper()
	encoded := func(e Entries) int {
		raw, err := json.Marshal(document{Households: e})
		if err != nil {
			t.Fatal(err)
		}
		return len(raw) + 1
	}
	const longest = 1024
	id := func(i int) string { return fmt.Sprintf("00000000-0000-7000-8000-%012x", i) }
	entry := func(n int) Settings {
		return Settings{Passphrase: strings.Repeat("a", n), KeyGeneration: 1}
	}
	out := Entries{id(0): entry(longest)}
	one := encoded(out)
	out[id(1)] = entry(longest)
	each := encoded(out) - one // an entry and its comma
	n := (size - one) / each
	for i := 1; i <= n; i++ {
		out[id(i)] = entry(longest)
	}
	// One more entry takes the file past size; two entries give up the excess.
	out[id(n+1)] = entry(longest)
	over := encoded(out) - size
	first := min(over, longest-12)
	out[id(0)] = entry(longest - first)
	out[id(1)] = entry(longest - (over - first))
	if got := encoded(out); got != size {
		t.Fatalf("the entries take %d bytes, want %d", got, size)
	}
	return out
}

func TestASaveMayFillTheFileToWhatAReadAcceptsAndNoFurther(t *testing.T) {
	dir := settingsDir(t)
	full := filledTo(t, maxSettingsBytes)
	if err := SaveAll(dir, full); err != nil {
		t.Fatalf("a save exactly at the limit = %v", err)
	}
	if got, err := LoadAll(dir); err != nil || len(got) != len(full) {
		t.Fatalf("read back %d entries, %v; want %d", len(got), err, len(full))
	}
	path := filepath.Join(dir, SettingsFileName)
	before, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
	if err != nil {
		t.Fatal(err)
	}

	if err := SaveAll(dir, filledTo(t, maxSettingsBytes+1)); !errors.Is(err, ErrSettingsTooLarge) {
		t.Fatalf("a save one byte over = %v, want ErrSettingsTooLarge", err)
	}
	after, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
	if err != nil || !bytes.Equal(before, after) {
		t.Errorf("the refused save changed the file (%v)", err)
	}
	if _, err := LoadAll(dir); err != nil {
		t.Errorf("the file after the refused save = %v, want it readable", err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 1 {
		t.Errorf("the directory holds %d entries, want only the settings file", len(left))
	}
}
