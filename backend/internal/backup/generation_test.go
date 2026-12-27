package backup

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/offsite"
)

// The ceiling on the key generation and the listing a change of passphrase makes
// (#389, rulings K1 and K2).

// plant puts in the destination an object of this Household's under key
// generation gen, as another writer, hostile or not, would.
func (f *fixture) plant(gen int) {
	f.s3.Seed(ObjectKey(Name{
		HouseholdID: f.hid, TakenAt: testNow.Truncate(time.Second), Kind: KindManual,
		FormatVersion: FormatVersion, Hash12: "aaaaaaaaaaaa",
	}, gen), []byte("planted"))
}

func (f *fixture) storedGeneration(n int) {
	f.t.Helper()
	s, err := f.offsite().Settings(f.hid)
	if err != nil {
		f.t.Fatal(err)
	}
	s.KeyGeneration = n
	if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), s); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) otherBucket() SaveInput {
	in := f.goodSave()
	in.Bucket = "another-bucket"
	return in
}

// ---- K1: the ceiling ----

func TestASaveMayTakeTheGenerationToTheCeilingAndNotPastIt(t *testing.T) {
	f := newFixture(t)
	f.plant(999_999)
	if s := f.saveOffsite(f.goodSave()); s.KeyGeneration != 1_000_000 {
		t.Errorf("highest 999999 gave N = %d, want 1000000", s.KeyGeneration)
	}

	for _, highest := range []int{1_000_000, 999_999_999} {
		f := newFixture(t)
		f.setPassphrase(testPassphrase)
		f.plant(highest)
		before := f.readSettingsFile()
		_, err := f.offsite().Save(context.Background(), f.hid, f.goodSave())
		if !errors.Is(err, ErrOffsiteGenerationTooHigh) {
			t.Errorf("highest %d: err = %v, want ErrOffsiteGenerationTooHigh", highest, err)
		}
		if f.readSettingsFile() != before {
			t.Errorf("highest %d: a refused first save changed the file", highest)
		}
		if st := f.offsite().Status(f.hid); st.State != OffsiteNotSet {
			t.Errorf("highest %d: status = %s, want not_set", highest, st.State)
		}
	}
}

func TestARefusedSaveLeavesTheSettingsTheStatusAndTheRunInFlightAlone(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	made := f.makeBackups(1)

	inPut, release := make(chan struct{}), make(chan struct{})
	f.s3.PutHook = func(ctx context.Context, _ string) error {
		close(inPut)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.offsite().KickAll()
	done := make(chan struct{})
	go func() { defer close(done); f.offsite().Pass(context.Background()) }()
	<-inPut

	f.plant(1_000_000)
	before, status := f.readSettingsFile(), f.offsite().Status(f.hid)
	if _, err := f.offsite().Save(context.Background(), f.hid, f.otherBucket()); !errors.Is(err, ErrOffsiteGenerationTooHigh) {
		t.Errorf("err = %v, want ErrOffsiteGenerationTooHigh", err)
	}
	if f.readSettingsFile() != before {
		t.Error("a refused save changed the file")
	}
	if got := f.offsite().Status(f.hid); got.State != status.State || !maps.Equal(got.held, status.held) {
		t.Errorf("status = %+v, want it as before %+v", got, status)
	}
	close(release)
	<-done
	if !f.offsite().Status(f.hid).Holds(made[0]) {
		t.Error("the run in flight did not finish its upload")
	}
}

// The refusal needs both: past the ceiling and past what is stored. A Household
// already there by its own changes of passphrase may still use other storage.
func TestAGenerationStoredPastTheCeilingIsRefusedOnlyForAHigherOne(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.storedGeneration(1_000_001)
	f.plant(1_000_000)
	s, err := f.offsite().Save(context.Background(), f.hid, f.otherBucket())
	if err != nil || s.KeyGeneration != 1_000_001 {
		t.Errorf("save = %d, %v; want the stored 1000001 kept", s.KeyGeneration, err)
	}
	// Its own newest objects are past both, so moving to where they are is refused.
	f.plant(1_000_001)
	if _, err := f.offsite().Save(context.Background(), f.hid, f.goodSave()); !errors.Is(err, ErrOffsiteGenerationTooHigh) {
		t.Errorf("err = %v, want ErrOffsiteGenerationTooHigh", err)
	}
}

func TestASaveThatDoesNotListIsNeverRefusedForTheGeneration(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.plant(999_999_999)
	lists := f.lists()
	in := f.goodSave()
	in.Region = "eu-west-1"
	if s := f.saveOffsite(in); s.KeyGeneration != 1 || f.lists() != lists {
		t.Errorf("N = %d with %d listings, want 1 and none", s.KeyGeneration, f.lists()-lists)
	}
}

// ---- K2: a change of passphrase lists the destination ----

func TestAChangeOfPassphraseTakesTheGenerationPastWhatTheDestinationHolds(t *testing.T) {
	for name, c := range map[string]struct{ highest, want int }{
		"nothing there":          {0, 2},
		"older only":             {1, 2},
		"the next one taken":     {2, 3},
		"another writer far on":  {41, 42},
		"up to the ceiling":      {999_999, 1_000_000},
		"past the ceiling":       {1_000_000, 2},
		"as far as the names go": {999_999_999, 2},
	} {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		if c.highest > 0 {
			f.plant(c.highest)
		}
		lists := f.lists()
		if st := f.setPassphrase(secondPassphrase); st.KeyGeneration != c.want {
			t.Errorf("%s: N = %d, want %d", name, st.KeyGeneration, c.want)
		}
		if got := f.lists() - lists; got != 1 {
			t.Errorf("%s: %d listings, want one", name, got)
		}
		if s, err := f.offsite().Settings(f.hid); err != nil || s.Passphrase != secondPassphrase || s.KeyGeneration != c.want {
			t.Errorf("%s: stored N = %d, %v", name, s.KeyGeneration, err)
		}
	}
}

// markSpy says when the last-mailed marks were cleared, and clears them whatever
// the context says, so that only SetPassphrase's own check stops a write.
type markSpy struct {
	db.Querier
	cleared int
}

func (s *markSpy) ClearMailedMarksForHousehold(ctx context.Context, hid uuid.UUID) error {
	s.cleared++
	return s.Querier.ClearMailedMarksForHousehold(context.WithoutCancel(ctx), hid)
}

func (f *fixture) spyOnMarks() *markSpy {
	spy := &markSpy{Querier: f.tdb.Queries}
	f.offsite().q = spy
	return spy
}

func TestTheListingOfAChangeComesBeforeTheMarksAreClearedAndOutsideTheSettingsLock(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	spy := f.spyOnMarks()
	listed := false
	f.s3.ListHook = func(ctx context.Context) error {
		listed = true
		if spy.cleared != 0 {
			t.Error("the marks were cleared before the listing")
		}
		if !f.offsite().cfg.TryLock() {
			t.Error("the listing was made under the settings lock")
		} else {
			f.offsite().cfg.Unlock()
		}
		deadline, ok := ctx.Deadline()
		if left := time.Until(deadline); !ok || left > 10*time.Second || left < 9*time.Second {
			t.Errorf("the listing's limit = %v (set %v), want 10 s", left, ok)
		}
		return nil
	}
	f.setPassphrase(secondPassphrase)
	if !listed || spy.cleared != 1 {
		t.Errorf("listed %v, cleared %d times", listed, spy.cleared)
	}
}

func TestAChangeOfPassphraseGoesOnWhenTheListingFailsAndLogsItByCodeOnly(t *testing.T) {
	const theirs = "https://s3.fake.example.test/afloat-backups said " + testSecretKey
	for name, fail := range map[string]error{
		"a refusal":              &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAccessDenied, Status: http.StatusForbidden, Code: "AccessDenied"},
		"an error with its text": errors.New(theirs),
	} {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.plant(41)
		f.s3.FailList = fail
		logs := captureLogs(t)
		if st := f.setPassphrase(secondPassphrase); st.KeyGeneration != 2 {
			t.Errorf("%s: N = %d, want 2", name, st.KeyGeneration)
		}
		got := logs.String()
		if !strings.Contains(got, "passphrase change") || !strings.Contains(got, "category=") || strings.Contains(got, "save failed") {
			t.Errorf("%s: log = %s", name, got)
		}
		for _, banned := range []string{"s3.fake", "afloat-backups", testSecretKey, testAccessKey, secondPassphrase, "said", ".json.gz"} {
			if strings.Contains(got, banned) {
				t.Errorf("%s: the log holds %q: %s", name, banned, got)
			}
		}
	}
}

// The real client over loopback, so that the limit is proven to end a request a
// destination never answers.
func TestAHangingDestinationDoesNotHoldUpAChangeOfPassphrase(t *testing.T) {
	release := make(chan struct{})
	asked := make(chan struct{}, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })

	f := newFixture(t)
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
		OffsiteDir: f.offsiteDir,
	})
	f.setPassphrase(testPassphrase)
	s := offsite.Settings{
		Endpoint: srv.URL, Bucket: "afloat-backups", Region: "auto", PathStyle: true,
		AccessKey: testAccessKey, SecretKey: testSecretKey, Passphrase: testPassphrase, KeyGeneration: 1,
	}
	if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), s); err != nil {
		t.Fatal(err)
	}
	f.offsite().changeListTimeout = 100 * time.Millisecond
	logs := captureLogs(t)

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := f.offsite().SetPassphrase(ctx, f.hid, secondPassphrase)
	if err != nil || st.KeyGeneration != 2 {
		t.Fatalf("change against a destination that never answers = %+v, %v; want generation 2", st, err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the change took %v", took)
	}
	if len(asked) == 0 {
		t.Error("the destination was never asked")
	}
	got := logs.String()
	if !strings.Contains(got, "passphrase change") || !strings.Contains(got, "category=cannot_connect") {
		t.Errorf("log = %s", got)
	}
	for _, banned := range []string{srv.URL, "127.0.0.1", testSecretKey, testAccessKey, secondPassphrase} {
		if strings.Contains(got, banned) {
			t.Errorf("the log holds %q: %s", banned, got)
		}
	}
}

// With a write timeout shorter than the listing's limit the request would end
// with the listing, every time: the listing takes half of what is left.
func TestAHangingDestinationLeavesTheRequestTimeToChangeThePassphrase(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.s3.ListHook = func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}
	lists := f.lists()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	st, err := f.offsite().SetPassphrase(ctx, f.hid, secondPassphrase)
	if err != nil || st.KeyGeneration != 2 {
		t.Errorf("change = %+v, %v; want generation 2", st, err)
	}
	if got := f.lists() - lists; got != 1 {
		t.Errorf("%d listings, want one", got)
	}
}

func TestAChangeOfPassphraseWithNoDestinationOrNoChangeMakesNoRequest(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	f.setPassphrase(secondPassphrase)
	if calls := f.s3.Calls(); len(calls) != 0 {
		t.Errorf("a change with no destination asked: %v", calls)
	}
	f.saveOffsite(f.goodSave())
	calls := f.s3.Calls()
	f.setPassphrase(secondPassphrase)
	if got := f.s3.Calls(); !slices.Equal(got, calls) {
		t.Errorf("the same passphrase asked: %v", got[len(calls):])
	}
}

func TestACancelledChangeOfPassphraseWritesNothing(t *testing.T) {
	for name, answer := range map[string]func(context.Context) error{
		"the listing fails with the request": func(context.Context) error { return context.Canceled },
		"the listing still answers":          func(context.Context) error { return nil },
	} {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		before := f.readSettingsFile()
		spy := f.spyOnMarks()
		ctx, cancel := context.WithCancel(context.Background())
		f.s3.ListHook = func(listing context.Context) error {
			cancel()
			return answer(listing)
		}
		logs := captureLogs(t)
		_, err := f.offsite().SetPassphrase(ctx, f.hid, secondPassphrase)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: err = %v, want context.Canceled", name, err)
		}
		if f.readSettingsFile() != before || spy.cleared != 0 {
			t.Errorf("%s: wrote after the request ended (marks cleared %d times)", name, spy.cleared)
		}
		if got := logs.String(); strings.Contains(got, "listing") {
			t.Errorf("%s: a cancelled request is not an outage: %s", name, got)
		}
	}
}

// ---- one Household's passphrase is not another's ----

func TestOneHouseholdsSetChangeAndClearLeaveAnothersEntryAndRunAlone(t *testing.T) {
	f := newFixture(t)
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreateUser(t, other, "b@example.com", "B")
	f.tdb.CreatePocket(t, other, "Cash")
	f.change(other)
	made, _ := f.take(other)
	if _, err := f.offsite().SetPassphrase(context.Background(), other, "the other long passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.offsite().Save(context.Background(), other, f.goodSave()); err != nil {
		t.Fatal(err)
	}
	entry, err := f.offsite().Settings(other)
	if err != nil {
		t.Fatal(err)
	}

	inPut, release := make(chan struct{}), make(chan struct{})
	f.s3.PutHook = func(ctx context.Context, _ string) error {
		close(inPut)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.offsite().Kick(other)
	done := make(chan struct{})
	go func() { defer close(done); f.offsite().Pass(context.Background()) }()
	<-inPut

	untouched := func(after string) {
		t.Helper()
		if got, err := f.offsite().Settings(other); err != nil || got != entry {
			t.Errorf("after %s the other Household's entry changed (%v)", after, err)
		}
		select {
		case <-done:
			t.Fatalf("after %s the other Household's run had ended", after)
		default:
		}
	}
	f.setPassphrase(testPassphrase)
	untouched("a set")
	f.setPassphrase(secondPassphrase)
	untouched("a change")
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Fatal(err)
	}
	untouched("a clear")
	f.saveOffsite(f.goodSave())
	f.setPassphrase(secondPassphrase)
	untouched("a change with a destination")

	close(release)
	<-done
	if st := f.offsite().Status(other); !st.Holds(made) || st.State != OffsiteSet {
		t.Errorf("the other Household's run did not finish its upload: %+v", st)
	}
}
