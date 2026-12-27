package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/cheapscrypt"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// The Household's Backup passphrase, apart from off-site storage (ADR 0009,
// M14 to M17, #377 R1 to R4). It lives in the entry of the settings file beside
// the destination, never in the database.

const secondPassphrase = "a second long passphrase"

func (f *fixture) passphraseState() PassphraseState {
	f.t.Helper()
	st, err := f.offsite().Passphrase(f.hid)
	if err != nil {
		f.t.Fatalf("Passphrase: %v", err)
	}
	return st
}

func TestAHouseholdWithNothingSetHasNoPassphraseAtGenerationZero(t *testing.T) {
	f := newFixture(t)
	if st := f.passphraseState(); st != (PassphraseState{}) {
		t.Errorf("state = %+v, want not set at generation 0", st)
	}
}

func TestSettingAPassphraseWritesTheFlatEntryAtGenerationOne(t *testing.T) {
	f := newFixture(t)
	if st := f.setPassphrase(testPassphrase); st != (PassphraseState{Set: true, KeyGeneration: 1}) {
		t.Fatalf("state = %+v", st)
	}
	want := `{"households":{"` + f.hid.String() + `":{"passphrase":"` + testPassphrase + `","key_generation":1}}}`
	if got := strings.TrimSpace(f.readSettingsFile()); got != want {
		t.Errorf("file = %s, want %s", got, want)
	}
	// It is in the settings file, 0600 beside the database, and nowhere a Backup is.
	if st, err := os.Stat(f.settingsFile()); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("the settings file: %v, %v; want 0600", st, err)
	}
	// With no destination there is nothing off-site.
	if st := f.offsite().Status(f.hid); st.State != OffsiteNotSet {
		t.Errorf("status = %s, want not_set: a passphrase is not a destination", st.State)
	}
}

func TestTheSamePassphraseChangesNothingAndKeepsTheGeneration(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	before, _ := os.Stat(f.settingsFile())
	bytesBefore := f.readSettingsFile()
	time.Sleep(10 * time.Millisecond)
	if st := f.setPassphrase(testPassphrase); st.KeyGeneration != 1 {
		t.Errorf("the same passphrase gave %+v, want generation 1", st)
	}
	after, _ := os.Stat(f.settingsFile())
	if f.readSettingsFile() != bytesBefore || !after.ModTime().Equal(before.ModTime()) {
		t.Error("the same passphrase rewrote the settings file")
	}
}

func TestADifferentPassphraseRaisesTheGenerationByOne(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	if st := f.setPassphrase(secondPassphrase); st != (PassphraseState{Set: true, KeyGeneration: 2}) {
		t.Errorf("state = %+v, want set at generation 2", st)
	}
	if got := f.readSettingsFile(); strings.Contains(got, testPassphrase) || !strings.Contains(got, secondPassphrase) {
		t.Errorf("file = %s: only the current passphrase is stored", got)
	}
}

// The passphrase rules are the ones the off-site form always had, and they come
// after the file is read: an unreadable file is never judged against them.
func TestAPassphraseIsHeldToTheRulesAfterTheFileIsRead(t *testing.T) {
	f := newFixture(t)
	for name, c := range map[string]struct{ p, rule string }{
		"under 12 characters": {"short", "min"},
		"a trailing space":    {"a long passphrase ", "pattern"},
		"a leading space":     {" a long passphrase", "pattern"},
		"empty":               {"", "required"},
	} {
		_, err := f.offsite().SetPassphrase(context.Background(), f.hid, c.p)
		var fe *offsite.FieldError
		if !errors.As(err, &fe) || fe.Field != "passphrase" || fe.Rule() != c.rule {
			t.Errorf("%s: err = %v, want passphrase %s", name, err, c.rule)
		}
	}
	if _, err := os.Stat(f.settingsFile()); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused passphrase wrote the settings file")
	}

	f.breakSettingsFile()
	_, err := f.offsite().SetPassphrase(context.Background(), f.hid, "a long passphrase ")
	if !errors.Is(err, ErrOffsiteNeedsAttention) {
		t.Errorf("an unreadable file with a bad passphrase: err = %v, want the file's refusal first", err)
	}
	if _, err := f.offsite().Passphrase(f.hid); !errors.Is(err, ErrOffsiteNeedsAttention) {
		t.Errorf("reading with an unreadable file: err = %v", err)
	}
	if f.readSettingsFile() != `{"households": not json` {
		t.Error("an unreadable file was written over")
	}
}

func TestChangingThePassphraseOfAHouseholdWithADestinationStopsTheRunInFlightAndUploadsUnderTheNewOne(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	f.s3.Reset()

	inPut := make(chan struct{})
	f.s3.PutHook = func(ctx context.Context, _ string) error {
		close(inPut)
		<-ctx.Done()
		return ctx.Err()
	}
	f.svc = f.service("test-version") // a new process holds nothing
	f.offsite().KickAll()
	done := make(chan struct{})
	go func() { defer close(done); f.offsite().Pass(context.Background()) }()
	<-inPut

	f.setPassphrase(secondPassphrase)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the run did not stop when the passphrase changed")
	}
	if st := f.offsite().Status(f.hid); st.Holds(made[1]) || st.State == OffsiteFailing {
		t.Errorf("status = %+v: the stopped run's findings are dropped and it did not fail", st)
	}

	f.s3.PutHook = nil
	f.runUploader()
	obj, ok := f.s3.Object(ObjectKey(made[1].Name, 2))
	if !ok {
		t.Fatalf("nothing uploaded under generation 2: %v", f.s3.Objects())
	}
	var plain bytes.Buffer
	if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(obj), secondPassphrase, 64<<20); err != nil {
		t.Errorf("the new object does not open with the new passphrase: %v", err)
	}
}

// A change reads the destination's names, once (#389, K2), and nothing else.
func TestChangingThePassphraseOnlyListsTheDestination(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	calls := len(f.s3.Calls())
	f.setPassphrase(secondPassphrase)
	if got, want := f.s3.Calls()[calls:], []string{"list " + ObjectPrefix(f.hid)}; !slices.Equal(got, want) {
		t.Errorf("a passphrase change made %v, want only %v", got, want)
	}
}

// ---- clearing ----

func TestClearingLeavesTheEntryAtItsGenerationAndASetAfterItTakesTheNext(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	f.setPassphrase(secondPassphrase)
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Fatal(err)
	}
	want := `{"households":{"` + f.hid.String() + `":{"key_generation":2}}}`
	if got := strings.TrimSpace(f.readSettingsFile()); got != want {
		t.Errorf("file = %s, want %s", got, want)
	}
	if st := f.passphraseState(); st != (PassphraseState{KeyGeneration: 2}) {
		t.Errorf("state = %+v, want not set at generation 2", st)
	}
	// Only the current passphrase was ever stored, so setting one again, the same
	// or not, is a change: a file may exist under the earlier one at N.
	if st := f.setPassphrase(secondPassphrase); st != (PassphraseState{Set: true, KeyGeneration: 3}) {
		t.Errorf("state = %+v, want set at generation 3", st)
	}
}

func TestClearingWhatIsNotSetIsNothingAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Errorf("clear with nothing set: %v", err)
	}
	if _, err := os.Stat(f.settingsFile()); !errors.Is(err, os.ErrNotExist) {
		t.Error("clearing nothing wrote the settings file")
	}
	f.setPassphrase(testPassphrase)
	_ = f.offsite().ClearPassphrase(context.Background(), f.hid, true)
	before := f.readSettingsFile()
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil || f.readSettingsFile() != before {
		t.Errorf("clearing twice: %v, file changed = %v", err, f.readSettingsFile() != before)
	}
}

// R3: with off-site storage set the clear is refused, and nothing changes.
func TestClearingIsRefusedWhileOffsiteStorageIsSet(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	before := f.readSettingsFile()
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); !errors.Is(err, ErrPassphraseUsedByOffsite) {
		t.Errorf("clear with off-site set: err = %v, want ErrPassphraseUsedByOffsite", err)
	}
	if f.readSettingsFile() != before {
		t.Error("a refused clear changed the file")
	}
	// After Remove the destination is gone and the clear goes through.
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Errorf("clear after Remove: %v", err)
	}
	if st := f.passphraseState(); st != (PassphraseState{KeyGeneration: 1}) {
		t.Errorf("state = %+v, want not set at generation 1", st)
	}
}

func TestClearingWithAnUnreadableFileIsTheFilesRefusalAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.breakSettingsFile()
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); !errors.Is(err, ErrOffsiteNeedsAttention) {
		t.Errorf("err = %v, want ErrOffsiteNeedsAttention", err)
	}
	if f.readSettingsFile() != `{"households": not json` {
		t.Error("an unreadable file was written over")
	}
}

// The clear refused for mail (M17, ErrPassphraseUsedByMail) is tested in
// mail_test.go, beside the setting that triggers it.

// ---- a save of the destination needs a passphrase (R4) ----

func TestASaveWithNoPassphraseIsRefusedAndStoresAndListsNothing(t *testing.T) {
	f := newFixture(t)
	_, err := f.offsite().Save(context.Background(), f.hid, f.goodSave())
	if !errors.Is(err, ErrPassphraseNotSet) {
		t.Fatalf("err = %v, want ErrPassphraseNotSet", err)
	}
	if _, statErr := os.Stat(f.settingsFile()); !errors.Is(statErr, os.ErrNotExist) || f.lists() != 0 {
		t.Error("a refused save wrote the file or listed the destination")
	}

	// It comes before the settings are judged and before the destination is
	// listed: a bad endpoint and an unreachable one are not looked at.
	for name, mutate := range map[string]func(*SaveInput){
		"a bad endpoint":         func(in *SaveInput) { in.Endpoint = "https://169.254.169.254" },
		"an unreachable one":     func(in *SaveInput) { in.Endpoint = "https://" + fakes3.HostUnreachable },
		"a missing secret":       func(in *SaveInput) { in.SecretKey = nil },
		"nothing of a secret":    func(in *SaveInput) { in.AccessKey, in.SecretKey = nil, nil },
		"a bucket of the wrong ": func(in *SaveInput) { in.Bucket = "Not_A_Bucket" },
	} {
		in := f.goodSave()
		mutate(&in)
		if _, err := f.offsite().Save(context.Background(), f.hid, in); !errors.Is(err, ErrPassphraseNotSet) {
			t.Errorf("%s: err = %v, want ErrPassphraseNotSet", name, err)
		}
	}
	if len(f.s3.Calls()) != 0 {
		t.Errorf("a refused save reached the destination: %v", f.s3.Calls())
	}

	// After a clear, too: the entry holds only N.
	f.setPassphrase(testPassphrase)
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.offsite().Save(context.Background(), f.hid, f.goodSave()); !errors.Is(err, ErrPassphraseNotSet) {
		t.Errorf("save after a clear: err = %v, want ErrPassphraseNotSet", err)
	}
}

func TestAnUnreadableFileIsRefusedBeforeTheMissingPassphrase(t *testing.T) {
	f := newFixture(t)
	f.breakSettingsFile()
	if _, err := f.offsite().Save(context.Background(), f.hid, f.goodSave()); !errors.Is(err, ErrOffsiteNeedsAttention) || errors.Is(err, ErrPassphraseNotSet) {
		t.Errorf("err = %v, want the file's refusal and not the passphrase's", err)
	}
}

// ---- a passphrase with no destination: everything off-site is off ----

func TestAPassphraseWithNoDestinationIsNotOffsiteStorage(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.setPassphrase(testPassphrase)
	f.runUploader()
	if len(f.s3.Calls()) != 0 {
		t.Errorf("the uploader reached a destination that is not set: %v", f.s3.Calls())
	}
	if _, err := f.offsite().Test(context.Background(), f.hid); !errors.Is(err, ErrOffsiteNotSet) {
		t.Errorf("Test: err = %v, want ErrOffsiteNotSet", err)
	}
	if _, err := f.offsite().ListBackups(context.Background(), f.hid); !errors.Is(err, ErrOffsiteNotSet) {
		t.Errorf("ListBackups: err = %v, want ErrOffsiteNotSet", err)
	}
	// A press has nothing to wait for.
	f.offsite().Press(f.hid, true, f.makeBackups(1)[0])
	if live := f.live(); live.Pending || live.Button != nil {
		t.Errorf("live = %+v, want the blank answer", live)
	}
	// Remove has nothing to remove, and leaves the entry as it is.
	before := f.readSettingsFile()
	if err := f.offsite().Remove(f.hid); err != nil || f.readSettingsFile() != before {
		t.Errorf("Remove: %v, file changed = %v", err, f.readSettingsFile() != before)
	}
}

// The stored passphrase is read by the restore paths whatever the entry's shape
// (ADR 0007, T2): a passphrase-only entry holds it too.
func TestTheStoredPassphraseOpensAnObjectAfterARemoveAndANewDestination(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	in := f.goodSave()
	in.Endpoint = "https://s3.second.example.test"
	f.s3.Seed(ObjectKey(made[0].Name, 1), mustObject(t, f, made[0]))
	f.saveOffsite(in)
	body, stored, err := f.offsite().Fetch(context.Background(), f.hid, made[0].FileName())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	if stored != testPassphrase {
		t.Errorf("Fetch's stored passphrase differs from the one set")
	}
}

func mustObject(t *testing.T, f *fixture, e Entry) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := cheapscrypt.Encrypt(context.Background(), &out, bytes.NewReader(f.localBytes(e)), testPassphrase); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
