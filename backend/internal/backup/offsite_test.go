package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// The secrets every test saves, distinct enough that finding one anywhere it
// does not belong is unmistakable.
const (
	testAccessKey  = "AKIAAFLOATFAKEKEY01"
	testSecretKey  = "wJalrFAKEsecretKEY/not+real/0001"
	testPassphrase = "a long passphrase for the tests"
)

func (f *fixture) goodSave() SaveInput {
	access, secret := testAccessKey, testSecretKey
	return SaveInput{
		Endpoint: "https://s3.fake.example.test", Bucket: "afloat-backups", Region: "auto", PathStyle: true,
		AccessKey: &access, SecretKey: &secret,
	}
}

func (f *fixture) offsite() *Offsite { return f.svc.Offsite() }

// setPassphrase sets the Household's Backup passphrase, which a save of off-site
// storage needs to find already there (#377, R4).
func (f *fixture) setPassphrase(p string) PassphraseState {
	f.t.Helper()
	st, err := f.offsite().SetPassphrase(context.Background(), f.hid, p)
	if err != nil {
		f.t.Fatalf("SetPassphrase: %v", err)
	}
	return st
}

// saveOffsite saves the destination, setting the test passphrase first when the
// Household has none yet.
func (f *fixture) saveOffsite(in SaveInput) offsite.Settings {
	f.t.Helper()
	if st, err := f.offsite().Passphrase(f.hid); err == nil && !st.Set {
		f.setPassphrase(testPassphrase)
	}
	s, err := f.offsite().Save(context.Background(), f.hid, in)
	if err != nil {
		f.t.Fatalf("Save: %v", err)
	}
	return s
}

// runUploader is every Household with settings looked at once, as a scheduler
// tick makes it: a Pass the test drives itself, on the injected clock.
func (f *fixture) runUploader() {
	f.t.Helper()
	f.offsite().KickAll()
	f.offsite().Pass(context.Background())
}

// makeBackups writes n manual Backups, a minute apart and each of a Household
// that has changed, and returns them oldest first.
func (f *fixture) makeBackups(n int) []Entry {
	f.t.Helper()
	var out []Entry
	for range n {
		f.change(f.hid)
		f.clock.Advance(time.Minute)
		e, created := f.take(f.hid)
		if !created {
			f.t.Fatal("a changed Household wrote no Backup")
		}
		out = append(out, e)
	}
	return out
}

func (f *fixture) puts() []string {
	var out []string
	for _, c := range f.s3.Calls() {
		if key, ok := strings.CutPrefix(c, "put "); ok {
			out = append(out, key)
		}
	}
	return out
}

func (f *fixture) lists() int {
	n := 0
	for _, c := range f.s3.Calls() {
		if strings.HasPrefix(c, "list ") {
			n++
		}
	}
	return n
}

func (f *fixture) settingsFile() string { return filepath.Join(f.offsiteDir, offsite.SettingsFileName) }

func (f *fixture) readSettingsFile() string {
	f.t.Helper()
	raw, err := os.ReadFile(f.settingsFile())
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}

func (f *fixture) localBytes(e Entry) []byte {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, e.FileName()))
	if err != nil {
		f.t.Fatal(err)
	}
	return raw
}

// ---- what uploads ----

func TestAnUploadRunSendsEveryBackupTheDestinationLacksNewestFirst(t *testing.T) {
	f := newFixture(t)
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("no scheduled Backup")
	}
	made := f.makeBackups(2)
	// A pre-restore Backup is on the volume too, and never leaves it.
	pre := Name{HouseholdID: f.hid, TakenAt: f.clock.Now().Truncate(time.Second), Kind: KindPreRestore, FormatVersion: FormatVersion, Hash12: "aaaaaaaaaaaa"}
	if err := WriteFileAtomic(f.dir, pre.String(), func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }); err != nil {
		t.Fatal(err)
	}
	before := f.files()

	f.saveOffsite(f.goodSave())
	f.runUploader()

	var want []string
	for _, e := range f.backups(f.hid) {
		if e.Name.Kind != KindPreRestore {
			want = append(want, ObjectKey(e.Name, 1))
		}
	}
	if got := f.puts(); !slices.Equal(got, want) {
		t.Fatalf("puts = %v, want every Backup that is not pre-restore, newest first: %v", got, want)
	}
	if len(want) != 3 || want[0] != ObjectKey(made[1].Name, 1) {
		t.Fatalf("the newest Backup is not first: %v", want)
	}
	for _, key := range f.s3.Objects() {
		if strings.Contains(key, "pre-restore") {
			t.Errorf("a pre-restore Backup was uploaded: %s", key)
		}
	}
	// Every object is age under the passphrase and holds the local file's bytes: the
	// Backup as written, so `age -d` gives back the file Restore reads.
	for _, e := range f.backups(f.hid) {
		if e.Name.Kind == KindPreRestore {
			continue
		}
		obj, ok := f.s3.Object(ObjectKey(e.Name, 1))
		if !ok {
			t.Fatalf("no object for %s", e.FileName())
		}
		var plain bytes.Buffer
		if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(obj), testPassphrase, 64<<20); err != nil {
			t.Fatalf("%s does not open with the passphrase: %v", e.FileName(), err)
		}
		if !bytes.Equal(plain.Bytes(), f.localBytes(e)) {
			t.Errorf("%s: the object is not the Backup file", e.FileName())
		}
	}
	// The temp files the encryption used are gone, and nothing else changed in the
	// Backup directory.
	if got := f.files(); !slices.Equal(got, before) {
		t.Errorf("Backup directory after = %v, want %v", got, before)
	}
}

func TestTheEncryptedCopyIsA0600TempFileInTheBackupDirectoryWhileItUploads(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	var seen []string
	f.s3.PutHook = func(context.Context, string) error {
		for _, name := range f.files() {
			if !strings.HasPrefix(name, TempPrefix+"offsite-") {
				continue
			}
			info, err := os.Stat(filepath.Join(f.dir, name))
			if err != nil {
				return err
			}
			seen = append(seen, fmt.Sprintf("%s %o", name[:len(TempPrefix)+8], info.Mode().Perm()))
		}
		return nil
	}
	f.saveOffsite(f.goodSave())
	f.runUploader()
	if len(seen) != 1 || !strings.HasSuffix(seen[0], " 600") {
		t.Errorf("temp files seen during the PUT = %v, want exactly one, mode 600, under the temp prefix", seen)
	}
}

// Until this process has listed the destination every row reads "server" and no
// off-site instant is claimed (S3); once it has, what it saw is labelled.
func TestNothingIsClaimedOffsiteUntilTheDestinationHasBeenListed(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())

	st := f.offsite().Status(f.hid)
	if st.State != OffsiteSet || !f.live().LastOffsiteAt.IsZero() || st.Holds(made[0]) || st.Holds(made[1]) {
		t.Fatalf("status before any run = %+v, want set, no instant, nothing held", st)
	}

	uploadedAt := f.clock.Now().Add(7 * time.Minute)
	f.clock.Set(uploadedAt)
	f.runUploader()
	st = f.offsite().Status(f.hid)
	if !st.Holds(made[0]) || !st.Holds(made[1]) {
		t.Errorf("after the run: held = %v, %v; want both", st.Holds(made[0]), st.Holds(made[1]))
	}
	// The instant is the newest held Backup's own (G7, #363), not when it went up.
	if got := f.live().LastOffsiteAt; !got.Equal(made[1].Name.TakenAt) {
		t.Errorf("last off-site instant = %v, want the newest Backup's taken_at %v (the upload was at %v)", got, made[1].Name.TakenAt, uploadedAt)
	}
}

func TestAfterARestartTheFirstRunListsBeforeClaimingAndUploadsNothingItAlreadyHas(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	uploaded := len(f.puts())

	// A new process: same volume, same settings file, same destination, no memory.
	f.svc = f.service("test-version")
	st := f.offsite().Status(f.hid)
	if st.State != OffsiteSet || st.Holds(made[1]) || !f.live().LastOffsiteAt.IsZero() {
		t.Fatalf("status after a restart = %+v, want set and nothing claimed", st)
	}

	callsBefore := len(f.s3.Calls())
	f.runUploader()
	after := f.s3.Calls()[callsBefore:]
	if len(after) != 1 || !strings.HasPrefix(after[0], "list ") {
		t.Errorf("calls of the first run after a restart = %v, want the listing and nothing else", after)
	}
	if len(f.puts()) != uploaded {
		t.Errorf("a Backup the destination already held was uploaded again")
	}
	st = f.offsite().Status(f.hid)
	if !st.Holds(made[0]) || !st.Holds(made[1]) {
		t.Error("the listing did not label what the destination holds")
	}
	// A listing is enough for the instant (G7, #363, replacing S3's "a listing is
	// not an upload"): the newest Backup the destination holds, with no upload.
	if got := f.live().LastOffsiteAt; !got.Equal(made[1].Name.TakenAt) {
		t.Errorf("the instant after a listing = %v, want the newest held Backup's %v", got, made[1].Name.TakenAt)
	}
}

func TestAFailedListingIsAFailedRunThatClaimsAndUploadsNothingAndIsRetried(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}

	f.runUploader()
	st := f.offsite().Status(f.hid)
	if st.State != OffsiteFailing || st.Holds(made[0]) || !f.live().LastOffsiteAt.IsZero() {
		t.Errorf("status after a failed listing = %+v, want failing and nothing claimed", st)
	}
	if len(f.puts()) != 0 {
		t.Errorf("uploaded %v before the destination was listed", f.puts())
	}

	f.s3.FailList = nil
	f.runUploader()
	st = f.offsite().Status(f.hid)
	if st.State != OffsiteSet || !st.Holds(made[0]) {
		t.Errorf("status after the retry = %+v, want set and held", st)
	}
}

func TestARunHealsGapsAndIgnoresWhatIsNotItsCurrentGeneration(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(3)
	// The destination holds the oldest (a previous run, generation 1) and, from before
	// the passphrase changed, the middle one under generation 0's neighbour.
	f.saveOffsite(f.goodSave())
	f.s3.Seed(ObjectKey(made[0].Name, 1), []byte("already there"))
	f.s3.Seed(ObjectKey(made[1].Name, 2), []byte("under a generation that is not the current one"))

	f.runUploader()
	want := []string{ObjectKey(made[2].Name, 1), ObjectKey(made[1].Name, 1)}
	if got := f.puts(); !slices.Equal(got, want) {
		t.Errorf("puts = %v, want %v: the gap and the newest, and not the one already held", got, want)
	}
	if obj, _ := f.s3.Object(ObjectKey(made[0].Name, 1)); string(obj) != "already there" {
		t.Error("an object the destination held was overwritten")
	}
}

func TestANetworkFailureEndsTheRunAndTheNextOneResumes(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(3)
	f.saveOffsite(f.goodSave())
	n := 0
	f.s3.PutHook = func(context.Context, string) error {
		n++
		if n == 2 {
			return &offsite.Error{Op: "PutObject", Category: offsite.CategoryCannotConnect}
		}
		return nil
	}
	f.runUploader()
	if got := len(f.puts()); got != 2 {
		t.Errorf("%d puts in a run that failed at the second, want 2: a network failure ends the run", got)
	}
	st := f.offsite().Status(f.hid)
	if st.State != OffsiteFailing || !st.Holds(made[2]) || st.Holds(made[1]) {
		t.Errorf("status = %+v, want failing, the newest held and the one that failed not", st)
	}

	f.s3.PutHook = nil
	f.runUploader()
	st = f.offsite().Status(f.hid)
	if st.State != OffsiteSet || !st.Holds(made[0]) || !st.Holds(made[1]) {
		t.Errorf("status after the next run = %+v, want set and everything held", st)
	}
}

// Take now on a Household that has not changed writes no file, and uploads the
// newest Backup if the destination lacks it (D5).
func TestTakeNowOnAnUnchangedHouseholdUploadsTheNewestBackupTheDestinationLacks(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.runUploader() // nothing to send yet
	entry := f.makeBackups(1)[0]
	f.offsite().Pass(context.Background())
	if _, ok := f.s3.Object(ObjectKey(entry.Name, 1)); !ok {
		t.Fatal("a manual Backup was not uploaded after Take now")
	}

	f.s3.Reset() // the destination lost it
	e, created := f.take(f.hid)
	if created || e.FileName() != entry.FileName() {
		t.Fatalf("Take on an unchanged Household = %v, %v; want the newest, not created", e.FileName(), created)
	}
	f.offsite().Pass(context.Background())
	if _, ok := f.s3.Object(ObjectKey(entry.Name, 1)); !ok {
		t.Error("the newest Backup was not uploaded though the destination lacked it")
	}
}

func TestASchedulerPassAsksTheUploaderToLookAtEveryHousehold(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.offsite().Pass(context.Background()) // drains the save's own request
	if len(f.puts()) != 0 {
		t.Fatal("nothing was there to upload")
	}
	NewScheduler(f.svc, nil).pass(context.Background())
	f.offsite().Pass(context.Background())
	sched, ok := f.scheduled(f.hid)
	if ok {
		t.Fatal("a second scheduled Backup was written inside the window")
	}
	if _, ok := f.s3.Object(ObjectKey(sched.Name, 1)); !ok {
		t.Errorf("the scheduled Backup was not uploaded by the pass the scheduler asked for; objects: %v", f.s3.Objects())
	}
}

// failingHouseholds is a Querier whose household list fails, as a database
// that is down would.
type failingHouseholds struct{ db.Querier }

func (failingHouseholds) ListHouseholdIDs(context.Context) ([]uuid.UUID, error) {
	return nil, errors.New("database is down")
}

// The uploader needs no database: a tick whose household list failed still
// retries what is waiting to go up.
func TestASchedulerPassWhoseHouseholdListFailsStillAsksTheUploaderToLook(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.offsite().Pass(context.Background()) // drains the save's own request
	f.s3.Reset()
	f.svc = f.service("test-version") // a new process holds nothing
	sched := f.svc
	sched.q = failingHouseholds{Querier: sched.q}

	NewScheduler(sched, nil).pass(context.Background())
	f.offsite().Pass(context.Background())
	if len(f.puts()) == 0 {
		t.Errorf("a failed household list kept the uploader from its tick; calls: %v", f.s3.Calls())
	}
}

// ---- changing and removing ----

func TestAChangedDestinationDropsWhatWasRememberedAndListsAgain(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	if !f.offsite().Status(f.hid).Holds(made[0]) {
		t.Fatal("not held after the first run")
	}

	in := f.goodSave()
	in.Bucket = "another-bucket"
	saved := f.saveOffsite(in)
	st := f.offsite().Status(f.hid)
	if st.Holds(made[0]) || !f.live().LastOffsiteAt.IsZero() || st.State != OffsiteSet {
		t.Errorf("status after the change = %+v, want the old destination's state dropped at once", st)
	}
	if saved.KeyGeneration != 2 {
		t.Errorf("key generation = %d, want 2: the fake holds one store whatever the bucket, so the listing finds objects at 1 (M15)", saved.KeyGeneration)
	}
	lists := f.lists()
	f.offsite().Pass(context.Background())
	if f.lists() != lists+1 {
		t.Error("the new destination was not listed before it was claimed")
	}
	if _, ok := f.s3.Object(ObjectKey(made[0].Name, 2)); !ok {
		t.Errorf("the Backup was not uploaded again under the new generation; objects: %v", f.s3.Objects())
	}
}

func TestARunWhoseDestinationIsReplacedWhileItRunsLearnsNothingAndStops(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	f.s3.Reset()

	inPut := make(chan struct{})
	release := make(chan struct{})
	f.s3.PutHook = func(ctx context.Context, _ string) error {
		close(inPut)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.svc = f.service("test-version") // a new process holds nothing
	f.offsite().KickAll()
	done := make(chan struct{})
	go func() { defer close(done); f.offsite().Pass(context.Background()) }()
	<-inPut

	in := f.goodSave()
	in.Bucket = "another-bucket"
	f.saveOffsite(in) // cancels the run that is uploading to the old one
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not stop when its destination was replaced")
	}
	close(release)
	if st := f.offsite().Status(f.hid); st.Holds(made[1]) || st.State == OffsiteFailing {
		t.Errorf("status = %+v: the replaced run's findings must be discarded, and it did not fail", st)
	}
}

func TestRemovingStopsUploadsKeepsTheGenerationAndTouchesNothingRemote(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	objects := f.s3.Objects()
	callsBefore := len(f.s3.Calls())

	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	if st := f.offsite().Status(f.hid); st.State != OffsiteNotSet {
		t.Errorf("state after removal = %s, want not_set", st.State)
	}
	if got := f.readSettingsFile(); strings.Contains(got, testAccessKey) || strings.Contains(got, testSecretKey) {
		t.Errorf("the settings file still holds a key after removal: %s", got)
	}
	// Remove clears the destination only: the passphrase and N stay (R1).
	s, err := f.offsite().Settings(f.hid)
	if err != nil || s != (offsite.Settings{Passphrase: testPassphrase, KeyGeneration: 1}) {
		t.Errorf("settings after removal = %+v, %v; want only the passphrase at generation 1", s, err)
	}
	if got := f.readSettingsFile(); strings.Contains(got, "endpoint") || strings.Contains(got, "bucket") || strings.Contains(got, "region") ||
		strings.Contains(got, "path_style") || strings.Contains(got, "access_key") || strings.Contains(got, "secret_key") ||
		!strings.Contains(got, `"passphrase":"`+testPassphrase+`","key_generation":1`) {
		t.Errorf("the entry after removal is not the flat passphrase-only shape: %s", got)
	}
	f.makeBackups(1)
	f.runUploader()
	if len(f.s3.Calls()) != callsBefore || !slices.Equal(f.s3.Objects(), objects) {
		t.Errorf("a removed Household still reached the destination: %v", f.s3.Calls()[callsBefore:])
	}
	// Removing what is not set is not an error, and changes nothing.
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Errorf("removing twice: %v", err)
	}
}

// M15: N is max(stored N, highest N found + 1), so a Remove then a new destination
// under the same passphrase keeps N, and a destination that holds objects at N
// or above takes the next one (a bucket never meets two passphrases under one N).
func TestSettingADestinationAgainAfterARemovalKeepsTheKeyGenerationUnlessTheListingFindsObjectsAtItOrAbove(t *testing.T) {
	t.Run("an empty destination keeps N", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		if err := f.offsite().Remove(f.hid); err != nil {
			t.Fatal(err)
		}
		in := f.goodSave()
		in.Endpoint = "https://s3.second.example.test" // another destination, which holds nothing
		if again := f.saveOffsite(in); again.KeyGeneration != 1 || again.Passphrase != testPassphrase {
			t.Errorf("after remove and a new destination = %+v, want generation 1 under the same passphrase", again)
		}
	})
	t.Run("a destination holding objects at N takes N+1", func(t *testing.T) {
		f := newFixture(t)
		made := f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		if _, ok := f.s3.Object(ObjectKey(made[0].Name, 1)); !ok {
			t.Fatalf("setup: nothing at generation 1: %v", f.s3.Objects())
		}
		if err := f.offsite().Remove(f.hid); err != nil {
			t.Fatal(err)
		}
		if again := f.saveOffsite(f.goodSave()); again.KeyGeneration != 2 {
			t.Errorf("generation after remove and the same destination = %d, want 2: its own objects sit at 1", again.KeyGeneration)
		}
	})
	t.Run("a destination holding objects above N takes the one past them", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		if err := f.offsite().Remove(f.hid); err != nil {
			t.Fatal(err)
		}
		f.s3.Seed(ObjectKey(Name{HouseholdID: f.hid, TakenAt: testNow, Kind: KindManual, FormatVersion: 1, Hash12: "cccccccccccc"}, 6), []byte("x"))
		if again := f.saveOffsite(f.goodSave()); again.KeyGeneration != 7 {
			t.Errorf("generation = %d, want 7", again.KeyGeneration)
		}
	})
}

// ---- save: the key generation, the shape, the secrets ----

func TestTheKeyGenerationIsChosenFromTheDestinationOnAFirstSaveAndAChangedOne(t *testing.T) {
	other := "0192f0a0-0000-7000-8000-000000000099"
	cases := []struct {
		name  string
		seed  func(f *fixture) // the destination before the save
		after func(f *fixture, first offsite.Settings) (offsite.Settings, int)
		want  int // generation after the first save
	}{
		{"an empty destination starts at 1", func(*fixture) {}, nil, 1},
		{"a destination holding generation 4 starts at 5", func(f *fixture) {
			f.s3.Seed(ObjectKey(Name{HouseholdID: f.hid, TakenAt: testNow, Kind: KindManual, FormatVersion: 1, Hash12: "aaaaaaaaaaaa"}, 4), []byte("x"))
		}, nil, 5},
		{"another Household's objects, the probe and foreign files are not read", func(f *fixture) {
			f.s3.Seed(ObjectKey(Name{HouseholdID: uuidOf(other), TakenAt: testNow, Kind: KindManual, FormatVersion: 1, Hash12: "bbbbbbbbbbbb"}, 9), []byte("x"))
			f.s3.Seed(offsite.ProbeKey(f.hid.String()), []byte("x"))
			f.s3.Seed("afloat-"+f.hid.String()+"-notes.k7.txt", []byte("x"))
		}, nil, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.seed(f)
			first := f.saveOffsite(f.goodSave())
			if first.KeyGeneration != c.want {
				t.Errorf("generation = %d, want %d", first.KeyGeneration, c.want)
			}
			if got := f.s3.Calls(); len(got) != 1 || got[0] != "list "+ObjectPrefix(f.hid) {
				t.Errorf("calls = %v, want one listing narrowed to the Household's own prefix", got)
			}
		})
	}
}

func TestOnlyAChangedEndpointOrBucketListsAndOnlyAChangedPassphraseRaisesTheGeneration(t *testing.T) {
	f := newFixture(t)
	first := f.saveOffsite(f.goodSave())
	lists := f.lists()

	// Nothing changed, and a blank secret: kept, no listing, same generation.
	same := f.goodSave()
	same.AccessKey, same.SecretKey = nil, nil
	if got := f.saveOffsite(same); got != first {
		t.Errorf("a save of the same settings = %+v, want %+v unchanged (blank secrets keep the stored ones)", got, first)
	}
	// A region or path-style change moves nothing and does not list.
	moved := same
	moved.Region, moved.PathStyle = "eu-west-1", false
	got := f.saveOffsite(moved)
	if got.Region != "eu-west-1" || got.PathStyle || got.KeyGeneration != 1 || got.Passphrase != testPassphrase {
		t.Errorf("after a region change = %+v", got)
	}
	// A new key pair is not a new destination.
	newKeys := moved
	ak, sk := "AKIAANOTHERKEY00002", "another/secret+key/0002"
	newKeys.AccessKey, newKeys.SecretKey = &ak, &sk
	if got := f.saveOffsite(newKeys); got.KeyGeneration != 1 || got.AccessKey != ak || got.SecretKey != sk || got.Passphrase != testPassphrase {
		t.Errorf("after new keys = %+v", got)
	}
	// The same passphrase typed again is not a change.
	if st := f.setPassphrase(testPassphrase); st.KeyGeneration != 1 {
		t.Errorf("the same passphrase raised the generation to %d", st.KeyGeneration)
	}
	if f.lists() != lists {
		t.Errorf("%d listings after the first save, want none: only a first save or a changed endpoint or bucket lists", f.lists()-lists)
	}
	// A new one is, lists the destination once (#389, K2), and the next save
	// keeps what it found.
	np := "a different passphrase entirely"
	if st := f.setPassphrase(np); st != (PassphraseState{Set: true, KeyGeneration: 2}) {
		t.Errorf("after a new passphrase = %+v, want set at generation 2", st)
	}
	if f.lists() != lists+1 {
		t.Errorf("a change of passphrase made %d listings, want one", f.lists()-lists)
	}
	lists = f.lists()
	changed := moved
	if got := f.saveOffsite(changed); got.KeyGeneration != 2 || got.Passphrase != np {
		t.Errorf("a save after a new passphrase = %+v, want generation 2 and the new passphrase", got)
	}
	if f.lists() != lists {
		t.Errorf("%d listings by a save after a new passphrase, want none", f.lists()-lists)
	}
	// A changed endpoint lists once; N is max(stored N, highest found + 1), so an
	// empty destination keeps it.
	moved2 := changed
	moved2.Endpoint = "https://s3.other.example.test"
	if got := f.saveOffsite(moved2); got.KeyGeneration != 2 || f.lists() != lists+1 {
		t.Errorf("after a new endpoint = generation %d, %d listings; want 2 and one", got.KeyGeneration, f.lists()-lists)
	}
}

func TestAListingThatFailsRefusesTheSaveWithACategoryAndStoresNothing(t *testing.T) {
	for host, reason := range map[string]offsite.Category{
		fakes3.HostUnreachable:   offsite.CategoryCannotConnect,
		fakes3.HostDenied:        offsite.CategoryAccessDenied,
		fakes3.HostMissing:       offsite.CategoryBucketMissing,
		fakes3.HostRefused:       offsite.CategoryAddressRefused,
		fakes3.HostBroken:        offsite.CategoryOther,
		fakes3.HostUseHTTPS:      offsite.CategoryUseHTTPS,
		fakes3.HostWrongRegion:   offsite.CategoryWrongRegion,
		fakes3.HostClockSkew:     offsite.CategoryClockSkew,
		fakes3.HostNotFound:      offsite.CategoryNotFound,
		fakes3.HostBadPassphrase: offsite.CategoryBadPassphrase,
	} {
		f := newFixture(t)
		f.setPassphrase(testPassphrase)
		before := f.readSettingsFile()
		in := f.goodSave()
		in.Endpoint = "https://" + host
		_, err := f.offsite().Save(context.Background(), f.hid, in)
		var un *UnreachableError
		if !errors.As(err, &un) || un.Reason != reason {
			t.Errorf("%s: err = %v, want unreachable with reason %s", host, err, reason)
		}
		if f.readSettingsFile() != before {
			t.Errorf("%s: a refused save wrote the settings file", host)
		}
	}
}

func TestAFirstSaveWithASecretMissingIsRefusedAndALaterOneKeepsTheStoredSecret(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	for field, mutate := range map[string]func(*SaveInput){
		"access_key": func(in *SaveInput) { in.AccessKey = nil },
		"secret_key": func(in *SaveInput) { in.SecretKey = nil },
	} {
		in := f.goodSave()
		mutate(&in)
		_, err := f.offsite().Save(context.Background(), f.hid, in)
		var fe *offsite.FieldError
		if !errors.As(err, &fe) || fe.Field != field || fe.Rule() != "required" {
			t.Errorf("%s missing on a first save: err = %v, want required", field, err)
		}
	}
	if f.lists() != 0 {
		t.Error("a save refused for its shape still listed the destination")
	}
}

func TestAShapeRefusalNamesTheFieldAndTheRule(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	before := f.readSettingsFile()
	for name, c := range map[string]struct {
		mutate      func(*SaveInput)
		field, rule string
	}{
		"a key with a space in it":           {func(in *SaveInput) { k := "AKIA FAKE"; in.AccessKey = &k }, "access_key", "pattern"},
		"a link-local endpoint":              {func(in *SaveInput) { in.Endpoint = "https://169.254.169.254" }, "endpoint", "pattern"},
		"plain http to a public address":     {func(in *SaveInput) { in.Endpoint = "http://8.8.8.8" }, "endpoint", "pattern"},
		"an endpoint with a path":            {func(in *SaveInput) { in.Endpoint = "https://s3.example.com/x" }, "endpoint", "pattern"},
		"an IP address without path-style":   {func(in *SaveInput) { in.Endpoint = "http://10.0.0.5:9000"; in.PathStyle = false }, "path_style", "pattern"},
		"a bucket that is not a bucket name": {func(in *SaveInput) { in.Bucket = "Not_A_Bucket" }, "bucket", "pattern"},
		"an empty region":                    {func(in *SaveInput) { in.Region = "" }, "region", "required"},
	} {
		in := f.goodSave()
		c.mutate(&in)
		_, err := f.offsite().Save(context.Background(), f.hid, in)
		var fe *offsite.FieldError
		if !errors.As(err, &fe) || fe.Field != c.field || fe.Rule() != c.rule {
			t.Errorf("%s: err = %v, want %s %s", name, err, c.field, c.rule)
		}
	}
	if f.readSettingsFile() != before {
		t.Error("a refused save wrote the settings file")
	}
}

// ---- the connection test ----

func TestTheConnectionTestProvesPutListAndGetOnAProbeNamedForTheHousehold(t *testing.T) {
	f := newFixture(t)
	if _, err := f.offsite().Test(context.Background(), f.hid); !errors.Is(err, ErrOffsiteNotSet) {
		t.Fatalf("Test with nothing set = %v, want ErrOffsiteNotSet", err)
	}
	f.saveOffsite(f.goodSave())
	check, err := f.offsite().Test(context.Background(), f.hid)
	if err != nil || !check.Passed() {
		t.Fatalf("Test = %+v, %v", check, err)
	}
	probe := offsite.ProbeKey(f.hid.String())
	if probe != "afloat-"+f.hid.String()+"-connection-test.age" {
		t.Errorf("probe key = %q", probe)
	}
	if got := f.s3.Objects(); !slices.Equal(got, []string{probe}) {
		t.Errorf("objects after a test = %v, want only the probe", got)
	}
	// The probe is one object per Household, overwritten, and the catch-up and the
	// key-generation listing ignore it.
	if _, err := f.offsite().Test(context.Background(), f.hid); err != nil || len(f.s3.Objects()) != 1 {
		t.Errorf("a second test left %v", f.s3.Objects())
	}
	f.runUploader()
	for _, key := range f.s3.Objects() {
		if key != probe && !strings.HasSuffix(key, ".k1.json.gz.age") {
			t.Errorf("unexpected object %q", key)
		}
	}

	// A failure is a category per permission, never a provider's words.
	f.s3.FailPut = &offsite.Error{Category: offsite.CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
	check, _ = f.offsite().Test(context.Background(), f.hid)
	if offsite.CategoryOf(check.Put) != offsite.CategoryAccessDenied || check.List != nil || check.Get == nil {
		t.Errorf("check with a refused put = %+v", check)
	}
}

// ---- boot, shutdown, the file ----

func TestAnUnreadableSettingsFileBootsWithOffsiteOffAndTheStatusSaysSo(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(f.offsiteDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const junk = `{"households": not json`
	if err := os.WriteFile(f.settingsFile(), []byte(junk), 0o600); err != nil {
		t.Fatal(err)
	}
	f.svc = f.service("test-version") // boots
	f.makeBackups(1)

	if st := f.offsite().Status(f.hid); st.State != OffsiteNeedsAttention || st.Holds(f.backups(f.hid)[0]) {
		t.Errorf("status = %+v, want needs_attention and nothing claimed", st)
	}
	f.runUploader() // never fails, never reaches the destination
	if len(f.s3.Calls()) != 0 {
		t.Errorf("an unreadable settings file still reached the destination: %v", f.s3.Calls())
	}
	if _, err := f.offsite().Save(context.Background(), f.hid, f.goodSave()); !errors.Is(err, ErrOffsiteNeedsAttention) {
		t.Errorf("Save over an unreadable file = %v, want ErrOffsiteNeedsAttention", err)
	}
	if got := f.readSettingsFile(); got != junk {
		t.Errorf("the file was overwritten with %q: other Households' entries may have been in it", got)
	}
	// An operator who repairs it needs no restart.
	if err := os.Remove(f.settingsFile()); err != nil {
		t.Fatal(err)
	}
	if st := f.offsite().Status(f.hid); st.State != OffsiteNotSet {
		t.Errorf("status after the repair = %s, want not_set", st.State)
	}
}

func TestAStuckUploadIsCancelledWhenTheServerIsToldToStop(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())

	inPut := make(chan struct{})
	cancelled := make(chan error, 1)
	f.s3.PutHook = func(ctx context.Context, _ string) error {
		close(inPut)
		<-ctx.Done() // a request that never ends
		cancelled <- ctx.Err()
		return ctx.Err()
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.offsite().Run(ctx) }()
	// The boot run only lists; the scheduler's pass at its minute is what kicks an upload.
	f.offsite().KickAll()
	select {
	case <-inPut:
	case <-time.After(10 * time.Second):
		t.Fatal("the uploader never reached the destination")
	}

	stop()
	// `serve` waits this long for the scheduler and the uploader together: the
	// whole of AFLOAT_SHUTDOWN_TIMEOUT's default is 30s, and a stuck upload must
	// not use it.
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the uploader did not stop within the shutdown budget")
	}
	if err := <-cancelled; !errors.Is(err, context.Canceled) {
		t.Errorf("the upload saw %v, want its context cancelled", err)
	}
	if st := f.offsite().Status(f.hid); st.State == OffsiteFailing {
		t.Error("an interrupted upload was reported as a failed run")
	}
	for _, name := range f.files() {
		if strings.HasPrefix(name, TempPrefix) {
			t.Errorf("a temp file was left behind: %s", name)
		}
	}
}

// A Restore replaces the Household's rows and nothing else: it never repoints
// where Backups go (ADR 0007, Q10).
func TestARestoreDoesNotTouchTheSettingsFileAndNeitherFileNorSecretsAreInTheBackupDirectory(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	backupBefore := f.takeStored()
	f.change(f.hid)

	before := f.readSettingsFile()
	info, err := os.Stat(f.settingsFile())
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backupBefore); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	after, err := os.Stat(f.settingsFile())
	if err != nil {
		t.Fatal(err)
	}
	if f.readSettingsFile() != before || !after.ModTime().Equal(info.ModTime()) {
		t.Error("a Restore changed the settings file")
	}
	if s, err := f.offsite().Settings(f.hid); err != nil || s.Bucket != "afloat-backups" {
		t.Errorf("settings after a Restore = %+v, %v", s, err)
	}

	for _, name := range f.files() {
		if name == offsite.SettingsFileName || name == offsite.SettingsDirName {
			t.Errorf("%s is in the Backup directory", name)
		}
	}
	// And no Backup, as written or as a Restore read it back, holds a secret.
	for _, e := range f.backups(f.hid) {
		zr, err := gzip.NewReader(bytes.NewReader(f.localBytes(e)))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{testAccessKey, testSecretKey, testPassphrase, "s3.fake.example.test"} {
			if bytes.Contains(plain, []byte(secret)) || bytes.Contains(f.localBytes(e), []byte(secret)) {
				t.Errorf("%s holds %q", e.FileName(), secret)
			}
		}
	}
}

func TestTheSettingsFileIsBesideTheDatabaseAndHoldsEachHouseholdsEntry(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	info, err := os.Stat(f.settingsFile())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file = %v, %v; want mode 600", info, err)
	}
	dir, err := os.Stat(f.offsiteDir)
	if err != nil || dir.Mode().Perm() != 0o700 {
		t.Fatalf("settings directory = %v, %v; want mode 700", dir, err)
	}
	if !strings.Contains(f.readSettingsFile(), `"`+f.hid.String()+`"`) {
		t.Errorf("the entry is not keyed by the household id: %s", f.readSettingsFile())
	}
	if filepath.Dir(f.settingsFile()) == f.dir {
		t.Error("the settings are in the Backup directory")
	}
}

// ---- secrets in logs, against a provider that echoes them ----

// logCapture is the process's default logger for the length of a test.
type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logCapture) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func captureLogs(t *testing.T) *logCapture {
	t.Helper()
	l := &logCapture{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return l
}

// A provider that echoes the credentials it was given, and writes a Message full
// of them, as a misconfigured proxy or a debug build of a store can: none of it
// may reach a log, an error text or an answer.
func echoingProvider(t *testing.T, status int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `<Error><Code>AccessDenied</Code><Message>key %s secret %s passphrase %s header %s</Message></Error>`,
			testAccessKey, testSecretKey, testPassphrase, auth)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNoLogOrErrorHoldsAKeyThePassphraseASignedHeaderOrAProvidersBody(t *testing.T) {
	logs := captureLogs(t)
	f := newFixture(t)
	f.makeBackups(2)
	srv := echoingProvider(t, http.StatusForbidden)
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
		OffsiteDir: f.offsiteDir, // the real client, over loopback http, which is allowed
	})

	f.setPassphrase(testPassphrase)
	// Seed the file directly: a save would list, and the listing is refused.
	in := f.goodSave()
	in.Endpoint = srv.URL
	_, err := f.offsite().Save(context.Background(), f.hid, in)
	var un *UnreachableError
	if !errors.As(err, &un) || un.Reason != offsite.CategoryAccessDenied {
		t.Fatalf("Save against a provider that denies = %v, want unreachable (denied)", err)
	}
	seen := []string{err.Error()}

	s := offsite.Settings{
		Endpoint: srv.URL, Bucket: "afloat-backups", Region: "auto", PathStyle: true,
		AccessKey: testAccessKey, SecretKey: testSecretKey, Passphrase: testPassphrase, KeyGeneration: 1,
	}
	if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), s); err != nil {
		t.Fatal(err)
	}
	f.runUploader()
	check, err := f.offsite().Test(context.Background(), f.hid)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []error{check.Put, check.List, check.Get} {
		if e != nil {
			seen = append(seen, e.Error(), string(offsite.CategoryOf(e)))
		}
	}
	if check.Passed() {
		t.Fatal("a provider that denies everything passed the test")
	}
	if st := f.offsite().Status(f.hid); st.State != OffsiteFailing {
		t.Errorf("state = %s, want failing", st.State)
	}

	text := logs.String() + strings.Join(seen, "\n")
	if !strings.Contains(logs.String(), "AccessDenied") {
		t.Fatalf("the failure was not logged with its S3 code:\n%s", logs.String())
	}
	for _, secret := range []string{testAccessKey, testSecretKey, testPassphrase, "AWS4-HMAC-SHA256", "Signature=", "SignedHeaders", "key ", "<Message>"} {
		if strings.Contains(text, secret) {
			t.Errorf("%q reached a log or an error text:\n%s", secret, text)
		}
	}
}

func uuidOf(s string) uuid.UUID { return uuid.MustParse(s) }

// A Remove, or a Save that replaces the destination, that lands after a run has
// read its settings must still stop that run before it sends anything: the
// read and the registration of its cancel are one step (S4: "stops uploads").
func TestARemovalOrReplacementAfterARunReadItsSettingsStopsItBeforeItSendsAnything(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(f *fixture)
	}{
		{"remove", func(f *fixture) {
			if err := f.offsite().Remove(f.hid); err != nil {
				t.Errorf("Remove: %v", err)
			}
		}},
		{"replace", func(f *fixture) {
			in := f.goodSave()
			in.Bucket = "another-bucket"
			f.saveOffsite(in)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.makeBackups(1)
			f.saveOffsite(f.goodSave())
			f.s3.Reset()
			f.svc = f.service("test-version") // a new process holds nothing

			f.offsite().afterRegister = func(uuid.UUID) { tc.change(f) }
			f.offsite().KickAll()
			f.offsite().Pass(context.Background())

			if puts := f.puts(); len(puts) != 0 {
				t.Errorf("a run that read the old destination uploaded after the change: %v", puts)
			}
		})
	}
}

// ---- the connection test ----

// A Household runs one connection test at a time (#356): a second is refused
// while the first is in flight, another Household's is not, and the next one runs
// once the first has ended, a failed one included.
func TestAHouseholdRunsOneConnectionTestAtATime(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	other := f.tdb.CreateHousehold(t, "Other")
	if _, err := f.offsite().SetPassphrase(context.Background(), other, testPassphrase); err != nil {
		t.Fatalf("setup: SetPassphrase: %v", err)
	}
	if _, err := f.offsite().Save(context.Background(), other, f.goodSave()); err != nil {
		t.Fatalf("setup: Save: %v", err)
	}

	inPut := make(chan struct{})
	release := make(chan struct{})
	mine := offsite.ProbeKey(f.hid.String())
	f.s3.PutHook = func(_ context.Context, key string) error {
		if key != mine {
			return nil
		}
		close(inPut)
		<-release
		return &offsite.Error{Op: "PutObject", Category: offsite.CategoryCannotConnect}
	}
	first := make(chan error, 1)
	go func() {
		_, err := f.offsite().Test(context.Background(), f.hid)
		first <- err
	}()
	<-inPut

	_, second := f.offsite().Test(context.Background(), f.hid)
	check, others := f.offsite().Test(context.Background(), other)
	close(release)
	if !errors.Is(second, ErrOffsiteTestRunning) {
		t.Errorf("a second test while one runs = %v, want ErrOffsiteTestRunning", second)
	}
	if others != nil || !check.Passed() {
		t.Errorf("another Household's test = %+v, %v, want it to pass", check, others)
	}
	if err := <-first; err != nil {
		t.Fatalf("the first test = %v", err)
	}

	f.s3.PutHook = nil
	if check, err := f.offsite().Test(context.Background(), f.hid); err != nil || !check.Passed() {
		t.Errorf("a test after the first ended = %+v, %v, want it to pass", check, err)
	}
}
