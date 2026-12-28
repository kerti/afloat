package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// The uploader's live state (ADR 0007, Off-site storage, #363): the press of Take
// a Backup now and the result that answers it, the failure's category and
// streak, the instant of the newest Backup the destination holds, and the
// refresh that keeps it from expiring. Every instant is the injected clock's.

func (f *fixture) live() OffsiteLive { return f.offsite().Live(f.hid) }

// pass is one Pass of the uploader the test drives itself.
func (f *fixture) pass() { f.offsite().Pass(context.Background()) }

// setOffsiteSettingsFileTo replaces the settings file with junk, as an operator's
// bad hand edit would.
func (f *fixture) breakSettingsFile() {
	f.t.Helper()
	if err := os.MkdirAll(f.offsiteDir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.settingsFile(), []byte(`{"households": not json`), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// holdARun starts a Pass that stops inside its first PUT, so a run is in flight,
// and returns what lets it go and what waits for it to end.
func (f *fixture) holdARun() (release, wait func()) {
	f.t.Helper()
	inPut, released := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.s3.PutHook = func(ctx context.Context, _ string) error {
		once.Do(func() { close(inPut) })
		select {
		case <-released:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.offsite().KickAll()
	done := make(chan struct{})
	go func() { defer close(done); f.pass() }()
	select {
	case <-inPut:
	case <-time.After(5 * time.Second):
		f.t.Fatal("the run never reached its first PUT")
	}
	return func() { close(released) }, func() {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			f.t.Fatal("the run did not end")
		}
		f.s3.PutHook = nil
	}
}

func (f *fixture) wantBlank() {
	f.t.Helper()
	if got := f.live(); got.Running || got.Pending || got.Button != nil || got.Failure != nil || !got.LastOffsiteAt.IsZero() {
		f.t.Errorf("live = %+v, want the blank answer", got)
	}
}

func (f *fixture) wantButton(result ButtonResult, category offsite.Category) {
	f.t.Helper()
	got := f.live()
	if got.Pending {
		f.t.Errorf("live = %+v, want no longer pending", got)
	}
	if got.Button == nil {
		f.t.Fatalf("live = %+v, want a button of %s", got, result)
	}
	if got.Button.Result != result || got.Button.Category != category {
		f.t.Errorf("button = %+v, want %s %q", *got.Button, result, category)
	}
	if !got.Button.At.Equal(f.clock.Now()) {
		f.t.Errorf("button at = %v, want the injected clock's %v", got.Button.At, f.clock.Now())
	}
}

// failingBeginner is a database that cannot start a read, as one that is down.
type failingBeginner struct{ Beginner }

func (failingBeginner) BeginRead(context.Context) (txguard.Tx, error) {
	return nil, errors.New("database is down")
}

// ---- the press ----

func TestAPressWithOffsiteSetIsPendingBeforeTheAnswerAndTheNextRunAnswersIt(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.runUploader() // lists; nothing to send
	f.change(f.hid)
	f.clock.Advance(time.Minute)

	entry, created := f.take(f.hid)
	if !created {
		t.Fatal("a changed Household wrote no Backup")
	}
	// No run has started: the press is in the state before Take has answered.
	if got := f.live(); !got.Pending || got.Button != nil || got.Running {
		t.Fatalf("live straight after the press = %+v, want pending, no button, not running", got)
	}

	f.clock.Advance(time.Second)
	f.pass()
	f.wantButton(ButtonUploadedFresh, "")
	if _, ok := f.s3.Object(ObjectKey(entry.Name, 1)); !ok {
		t.Error("the new Backup is not at the destination")
	}
}

func TestAPressWithNoOffsiteSetIsNoPressAndAnUnreadableFileIsNoneEither(t *testing.T) {
	t.Run("not set", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.change(f.hid)
		f.take(f.hid)
		f.wantBlank()
		f.pass()
		f.wantBlank()
	})
	t.Run("removed", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		if err := f.offsite().Remove(f.hid); err != nil {
			t.Fatal(err)
		}
		f.change(f.hid)
		f.take(f.hid)
		f.wantBlank()
	})
	t.Run("unreadable", func(t *testing.T) {
		f := newFixture(t)
		f.breakSettingsFile()
		f.change(f.hid)
		f.take(f.hid)
		f.wantBlank()
		f.pass()
		f.wantBlank()
	})
	t.Run("a failed Take presses nothing", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.pass()
		f.svc.tx = failingBeginner{Beginner: f.svc.tx} // the read of the Household's rows fails
		if _, _, err := f.manualStep(context.Background(), f.hid); err == nil {
			t.Fatal("Take did not fail")
		}
		f.wantBlank()
	})
}

func TestEachResultOfAPress(t *testing.T) {
	t.Run("nothing_new: the Household is unchanged and the destination holds everything", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		if _, created := f.take(f.hid); created {
			t.Fatal("an unchanged Household wrote a Backup")
		}
		f.clock.Advance(time.Second)
		f.pass()
		f.wantButton(ButtonNothingNew, "")
	})
	t.Run("uploaded_existing: the destination lacked Backups that were already there", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(2)
		f.saveOffsite(f.goodSave())
		if _, created := f.take(f.hid); created {
			t.Fatal("an unchanged Household wrote a Backup")
		}
		f.pass()
		f.wantButton(ButtonUploadedExisting, "")
		if len(f.puts()) != 2 {
			t.Errorf("puts = %v, want both", f.puts())
		}
	})
	t.Run("uploaded_fresh wins over what else the run uploaded", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.change(f.hid)
		f.clock.Advance(time.Minute)
		if _, created := f.take(f.hid); !created {
			t.Fatal("no new Backup")
		}
		f.pass()
		f.wantButton(ButtonUploadedFresh, "")
		if len(f.puts()) != 2 {
			t.Errorf("puts = %v, want the new one and the older one", f.puts())
		}
	})
	t.Run("failed carries the category", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.s3.FailPut = &offsite.Error{Op: "PutObject", Category: offsite.CategoryAccessDenied, Status: 403}
		f.take(f.hid)
		f.pass()
		f.wantButton(ButtonFailed, offsite.CategoryAccessDenied)
	})
	t.Run("failed: a listing that fails", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryWrongRegion}
		f.change(f.hid)
		f.take(f.hid)
		f.pass()
		f.wantButton(ButtonFailed, offsite.CategoryWrongRegion)
	})
	t.Run("failed wins: the new Backup went up and an older one then failed", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.change(f.hid)
		f.clock.Advance(time.Minute)
		entry, _ := f.take(f.hid)
		n := 0
		f.s3.PutHook = func(context.Context, string) error {
			if n++; n == 2 {
				return &offsite.Error{Op: "PutObject", Category: offsite.CategoryCannotConnect}
			}
			return nil
		}
		f.pass()
		f.wantButton(ButtonFailed, offsite.CategoryCannotConnect)
		if _, ok := f.s3.Object(ObjectKey(entry.Name, 1)); !ok {
			t.Error("the new Backup was not uploaded before the older one failed")
		}
	})
}

// A press is answered only by a run that starts after it: the run already in
// flight read the Household's Backups before the press and says nothing of it.
func TestARunInFlightWhenTheButtonIsPressedDoesNotAnswerIt(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	release, wait := f.holdARun()
	if !f.live().Running {
		t.Error("the run in flight is not reported as running")
	}

	f.change(f.hid)
	f.clock.Advance(time.Minute)
	entry, created := f.take(f.hid)
	if !created {
		t.Fatal("no new Backup")
	}
	release()
	wait()
	if got := f.live(); !got.Pending || got.Button != nil || got.Running {
		t.Fatalf("live after the run that was already going = %+v, want still pending, no button", got)
	}

	f.clock.Advance(time.Second)
	f.pass()
	f.wantButton(ButtonUploadedFresh, "")
	if _, ok := f.s3.Object(ObjectKey(entry.Name, 1)); !ok {
		t.Error("the new Backup is not at the destination")
	}
}

func TestASecondPressWhilePendingReArmsItAndClearsTheLastButton(t *testing.T) {
	t.Run("two presses before any run: one run answers both", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		f.change(f.hid)
		f.take(f.hid)
		f.take(f.hid) // 200: nothing new, and not refused
		if got := f.live(); !got.Pending {
			t.Fatal("not pending")
		}
		f.pass()
		// The Backup the first press wrote is held after the run: still a fresh one.
		f.wantButton(ButtonUploadedFresh, "")
	})
	t.Run("a press clears the button of the one before", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		f.take(f.hid)
		f.pass()
		f.wantButton(ButtonNothingNew, "")
		f.take(f.hid)
		if got := f.live(); !got.Pending || got.Button != nil {
			t.Errorf("live after the next press = %+v, want pending and no button", got)
		}
	})
	t.Run("a press while the run that would answer is in flight re-arms for the next", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(2)
		f.saveOffsite(f.goodSave())
		f.take(f.hid) // 200, first press
		release, wait := f.holdARun()
		f.take(f.hid) // second press, while the run that started after the first is in flight
		release()
		wait()
		if got := f.live(); !got.Pending || got.Button != nil {
			t.Fatalf("live after the run = %+v, want it not to have answered the second press", got)
		}
		f.clock.Advance(time.Second)
		f.pass()
		// The run that was in flight put both Backups after the second press, and
		// "uploaded since the press" is anything put since it.
		f.wantButton(ButtonUploadedExisting, "")
	})
	// #372: the first press's Backup is still a fresh one when the run that answers
	// comes after a re-arm, and another run put it.
	t.Run("a Backup the first press wrote stays fresh across a re-arm", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		f.change(f.hid)
		if _, created := f.take(f.hid); !created { // 201, first press
			t.Fatal("the first press wrote no Backup")
		}
		release, wait := f.holdARun()
		if _, created := f.take(f.hid); created { // 200, second press
			t.Fatal("the second press wrote a Backup")
		}
		release()
		wait()
		if got := f.live(); !got.Pending || got.Button != nil {
			t.Fatalf("live after the run in flight = %+v, want it not to have answered", got)
		}
		f.clock.Advance(time.Second)
		f.pass()
		f.wantButton(ButtonUploadedFresh, "")
	})
}

// A change of destination or passphrase answers the press before it stops the run.
// Stopped first, the run can end and answer the press itself in between, and that
// answer is then dropped as one about the old destination: the Member sees the
// press end with no result.
func TestAChangeAnswersThePressBeforeItStopsTheRun(t *testing.T) {
	for name, change := range map[string]func(f *fixture){
		"a Save that replaces the destination": func(f *fixture) {
			in := f.goodSave()
			in.Bucket = "another-bucket"
			f.saveOffsite(in)
		},
		"a change of passphrase": func(f *fixture) { f.setPassphrase(secondPassphrase) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.makeBackups(1)
			f.saveOffsite(f.goodSave())
			f.take(f.hid)

			run := make(chan context.Context, 1)
			f.s3.PutHook = func(ctx context.Context, _ string) error {
				run <- ctx
				<-ctx.Done()
				return ctx.Err()
			}
			// The clock is read when a press is answered.
			var armed, stoppedFirst atomic.Bool
			var runCtx context.Context
			now := f.offsite().now
			f.offsite().now = func() time.Time {
				if armed.Load() && runCtx.Err() != nil {
					stoppedFirst.Store(true)
				}
				return now()
			}
			f.offsite().KickAll()
			done := make(chan struct{})
			go func() { defer close(done); f.pass() }()
			runCtx = <-run
			armed.Store(true)

			change(f)
			<-done
			if stoppedFirst.Load() {
				t.Error("the run was stopped before the press was answered")
			}
			f.wantButton(ButtonFailed, offsite.CategoryOther)
		})
	}
}

// Pending never sticks: whatever ends the run that was to answer it answers it.
func TestPendingNeverSticks(t *testing.T) {
	press := func(t *testing.T) *fixture {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		f.take(f.hid)
		if !f.live().Pending {
			t.Fatal("the press did not register")
		}
		return f
	}
	t.Run("unreadable settings when the run starts", func(t *testing.T) {
		f := press(t)
		f.breakSettingsFile()
		f.pass()
		f.wantButton(ButtonFailed, offsite.CategoryOther)
	})
	t.Run("unreadable settings at a pass over every Household", func(t *testing.T) {
		f := press(t)
		f.breakSettingsFile()
		f.offsite().KickAll()
		f.pass()
		f.wantButton(ButtonFailed, offsite.CategoryOther)
	})
	t.Run("a Save that replaces the destination mid-run", func(t *testing.T) {
		f := press(t)
		release, wait := f.holdARun()
		in := f.goodSave()
		in.Bucket = "another-bucket"
		f.saveOffsite(in)
		// Answered by the Save itself, as Uruni: never pending, then failed.
		if got := f.live(); got.Pending {
			t.Errorf("live straight after the Save = %+v, want the press answered", got)
		}
		wait()
		release()
		f.wantButton(ButtonFailed, offsite.CategoryOther)
		if f.live().Running {
			t.Error("still running")
		}
	})
	t.Run("a Remove mid-run", func(t *testing.T) {
		f := press(t)
		release, wait := f.holdARun()
		if err := f.offsite().Remove(f.hid); err != nil {
			t.Fatal(err)
		}
		wait()
		release()
		// Remove drops the press at once, so the run it stopped has nothing to
		// answer: the blank status, as Uruni (no failed button that a later
		// setup would bring back).
		f.wantBlank()
	})
	t.Run("a Remove before the run starts leaves nothing to answer", func(t *testing.T) {
		f := press(t)
		if err := f.offsite().Remove(f.hid); err != nil {
			t.Fatal(err)
		}
		f.pass()
		f.wantBlank()
	})
	t.Run("a panic in the run", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		var boom atomic.Bool
		f.svc = f.newService(Deps{
			Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
			OffsiteDir: f.offsiteDir,
			OffsiteDial: func(c offsite.Config) (offsite.Store, error) {
				if boom.Load() {
					panic("boom")
				}
				return f.s3.Dial(c)
			},
		})
		f.saveOffsite(f.goodSave())
		f.pass()
		boom.Store(true)
		f.take(f.hid)
		if !f.live().Pending {
			t.Fatal("the press did not register")
		}
		f.pass() // the panic is recovered by the visit
		f.wantButton(ButtonFailed, offsite.CategoryOther)
		if f.live().Running {
			t.Error("a panicked run is still reported as running")
		}
	})
}

// ---- the failure ----

func TestAFailureKeepsItsCategoryItsSinceAndItsLatestInstantAndACleanRunEndsIt(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	if got := f.live(); got.Failure != nil {
		t.Fatalf("failure before any run = %+v", got.Failure)
	}

	first := f.clock.Now()
	f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
	f.runUploader()
	got := f.live().Failure
	if got == nil || got.Category != offsite.CategoryCannotConnect || !got.Since.Equal(first) || !got.At.Equal(first) {
		t.Fatalf("first failure = %+v, want cannot_connect with since = at = %v", got, first)
	}

	f.clock.Advance(90 * time.Minute)
	later := f.clock.Now()
	f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryAccessDenied, Status: 403}
	f.runUploader()
	got = f.live().Failure
	if got == nil || got.Category != offsite.CategoryAccessDenied || !got.Since.Equal(first) || !got.At.Equal(later) {
		t.Fatalf("second failure = %+v, want access_denied, since %v, at %v", got, first, later)
	}
	if st := f.offsite().Status(f.hid); st.State != OffsiteFailing {
		t.Errorf("list state = %s, want failing", st.State)
	}

	f.s3.FailList = nil
	f.runUploader()
	if got := f.live().Failure; got != nil {
		t.Errorf("failure after a clean run = %+v, want none", got)
	}
	if st := f.offsite().Status(f.hid); st.State != OffsiteSet {
		t.Errorf("list state after a clean run = %s, want set", st.State)
	}

	// A new streak starts its own since.
	f.clock.Advance(time.Hour)
	again := f.clock.Now()
	f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
	f.runUploader()
	if got := f.live().Failure; got == nil || !got.Since.Equal(again) {
		t.Errorf("a new streak = %+v, want since %v", got, again)
	}
}

func TestAChangedDestinationAndARemovalDropWhatWasRemembered(t *testing.T) {
	for name, change := range map[string]func(f *fixture){
		"a changed bucket": func(f *fixture) {
			in := f.goodSave()
			in.Bucket = "another-bucket"
			f.saveOffsite(in)
		},
		"a changed passphrase": func(f *fixture) {
			f.setPassphrase("a different passphrase entirely")
		},
		"a removal": func(f *fixture) {
			if err := f.offsite().Remove(f.hid); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.makeBackups(1)
			f.saveOffsite(f.goodSave())
			f.runUploader()
			if f.live().LastOffsiteAt.IsZero() {
				t.Fatal("no instant after the first run")
			}
			f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}
			f.runUploader()
			if f.live().Failure == nil {
				t.Fatal("no failure to drop")
			}
			f.s3.FailList = nil // a save of a new bucket lists it
			change(f)
			if got := f.live(); got.Failure != nil || !got.LastOffsiteAt.IsZero() {
				t.Errorf("live after the change = %+v, want the failure and the instant dropped", got)
			}
		})
	}
}

func TestEachOfTheTenCategoriesIsAFailuresCategoryAndALocalErrorIsOther(t *testing.T) {
	for _, c := range []offsite.Category{
		offsite.CategoryCannotConnect, offsite.CategoryAddressRefused, offsite.CategoryUseHTTPS, offsite.CategoryAccessDenied,
		offsite.CategoryBucketMissing, offsite.CategoryWrongRegion, offsite.CategoryClockSkew, offsite.CategoryNotFound,
		offsite.CategoryBadPassphrase, offsite.CategoryOther,
	} {
		t.Run(string(c), func(t *testing.T) {
			f := newFixture(t)
			f.saveOffsite(f.goodSave())
			f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: c}
			f.runUploader()
			if got := f.live().Failure; got == nil || got.Category != c {
				t.Errorf("failure = %+v, want %s", got, c)
			}
		})
	}
	t.Run("a local failure: the Backup directory cannot be listed", func(t *testing.T) {
		f := newFixture(t)
		f.makeBackups(1)
		f.saveOffsite(f.goodSave())
		if err := os.RemoveAll(f.dir); err != nil {
			t.Fatal(err)
		}
		f.runUploader()
		if got := f.live().Failure; got == nil || got.Category != offsite.CategoryOther {
			t.Errorf("failure = %+v, want other for a local error", got)
		}
	})
	t.Run("an error that is not the destination's", func(t *testing.T) {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.svc = f.newService(Deps{
			Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
			OffsiteDir:  f.offsiteDir,
			OffsiteDial: func(offsite.Config) (offsite.Store, error) { return nil, errors.New("no client") },
		})
		f.runUploader()
		if got := f.live().Failure; got == nil || got.Category != offsite.CategoryOther {
			t.Errorf("failure = %+v, want other", got)
		}
	})
}

// ---- the instant ----

func TestTheOffsiteInstantIsTheNewestBackupTheDestinationHoldsFromAListingOrAnUpload(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	f.wantBlank()

	f.runUploader()
	if got := f.live().LastOffsiteAt; !got.Equal(made[1].Name.TakenAt) {
		t.Errorf("after an upload = %v, want the newest Backup's taken_at %v", got, made[1].Name.TakenAt)
	}

	// A restart forgets it, and the first run's listing brings it back with no upload.
	f.svc = f.service("test-version")
	f.wantBlank()
	puts := len(f.puts())
	f.runUploader()
	if len(f.puts()) != puts {
		t.Error("the listing after a restart uploaded something")
	}
	if got := f.live().LastOffsiteAt; !got.Equal(made[1].Name.TakenAt) {
		t.Errorf("after a restart's first listing = %v, want %v with no upload", got, made[1].Name.TakenAt)
	}
}

func TestTheOffsiteInstantFollowsALifecycleRuleThatTookTheNewest(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	// The local newest is gone too, so nothing re-uploads it.
	if err := os.Remove(filepath.Join(f.dir, made[1].FileName())); err != nil {
		t.Fatal(err)
	}
	f.s3.Reset()
	f.s3.Seed(ObjectKey(made[0].Name, 1), []byte("x"))
	f.runUploader()
	if got := f.live().LastOffsiteAt; !got.Equal(made[0].Name.TakenAt) {
		t.Errorf("instant = %v, want the older Backup's %v: the newest is no longer held", got, made[0].Name.TakenAt)
	}
}

func TestOnlyBackupsUnderTheCurrentGenerationCountForTheOffsiteInstant(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	// The newest is at the destination under another generation only, and the
	// upload that would put it under this one fails.
	f.s3.Seed(ObjectKey(made[0].Name, 1), []byte("x"))
	f.s3.Seed(ObjectKey(made[1].Name, 2), []byte("y"))
	f.s3.FailPut = &offsite.Error{Op: "PutObject", Category: offsite.CategoryCannotConnect}
	f.runUploader()
	if got := f.live().LastOffsiteAt; !got.Equal(made[0].Name.TakenAt) {
		t.Errorf("instant = %v, want the older Backup's %v: a held name under another generation is not held", got, made[0].Name.TakenAt)
	}
}

// A destination that holds a name dated later than the server's clock is one
// whose clock, or whose clerk, is wrong: the name stays listed and restorable and
// does not say when the last copy was made.
func TestAHeldNameDatedAfterTheServersClockIsIgnoredForTheInstantAndStaysListed(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	future := Name{HouseholdID: f.hid, TakenAt: f.clock.Now().Add(48 * time.Hour).Truncate(time.Second), Kind: KindManual, FormatVersion: FormatVersion, Hash12: "cccccccccccc"}
	f.s3.Seed(ObjectKey(future, 1), []byte("from the future"))

	f.runUploader()
	if got := f.live().LastOffsiteAt; !got.Equal(made[0].Name.TakenAt) {
		t.Errorf("instant = %v, want %v: the future-dated name is ignored", got, made[0].Name.TakenAt)
	}
	if _, ok := f.offsite().Status(f.hid).held[future.String()]; !ok {
		t.Error("the future-dated name is not held: it must stay listed")
	}
	remote, err := f.offsite().ListBackups(context.Background(), f.hid)
	if err != nil || !slices.ContainsFunc(remote, func(b RemoteBackup) bool { return b.Name == future }) {
		t.Errorf("the destination's list = %v, %v; want the future-dated Backup in it", remote, err)
	}

	// When the clock reaches it, it counts.
	f.clock.Advance(49 * time.Hour)
	f.runUploader()
	if got := f.live().LastOffsiteAt; !got.Equal(future.TakenAt) {
		t.Errorf("instant once the clock passed it = %v, want %v", got, future.TakenAt)
	}
}

func TestTheLiveStateIsMemoryOnly(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	want := f.live()
	if want.LastOffsiteAt.IsZero() {
		t.Fatal("no instant to hold on to")
	}
	calls := len(f.s3.Calls())
	f.breakSettingsFile() // an operator's hand edit shows at the next run, not here
	if got := f.live(); got.LastOffsiteAt != want.LastOffsiteAt || got.Pending || got.Running {
		t.Errorf("live after a hand edit = %+v, want it unchanged: %+v", got, want)
	}
	if len(f.s3.Calls()) != calls {
		t.Error("reading the live state called the destination")
	}
}

func TestTheLiveStateIsEachHouseholdsOwn(t *testing.T) {
	f := newFixture(t)
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreatePocket(t, other, "Other cash")
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	if _, err := f.offsite().SetPassphrase(context.Background(), other, testPassphrase); err != nil {
		t.Fatal(err)
	}
	if _, err := f.offsite().Save(context.Background(), other, f.goodSave()); err != nil {
		t.Fatal(err)
	}
	// Only the other Household presses, and only its destination fails.
	s, err := f.offsite().Settings(other)
	if err != nil {
		t.Fatal(err)
	}
	s.Endpoint = "https://" + fakes3.HostDenied
	if err := offsite.NewSettingsFile(f.offsiteDir).Set(other.String(), s); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.manualStep(context.Background(), other); err != nil {
		t.Fatal(err)
	}
	if !f.offsite().Live(other).Pending {
		t.Fatal("the other Household's press did not register")
	}
	f.wantBlank()
	f.pass()

	got := f.offsite().Live(other)
	if got.Failure == nil || got.Failure.Category != offsite.CategoryAccessDenied || got.Button == nil || got.Button.Result != ButtonFailed {
		t.Errorf("the other Household's live = %+v, want its own failure", got)
	}
	mine := f.live()
	if mine.Failure != nil || mine.Pending || mine.Button != nil {
		t.Errorf("my live = %+v: the other Household's press and failure leaked", mine)
	}
	if mine.LastOffsiteAt.IsZero() {
		t.Error("my own run did not set my instant")
	}
}

// ---- the refresh ----

// The newest Backup's copy is put again once it is more than RefreshAfter old, so
// a lifecycle rule that expires objects never takes the last copy.
func TestTheNewestCopyIsPutAgainOnceItIsMoreThanSevenDaysOld(t *testing.T) {
	setup := func(t *testing.T) (*fixture, Entry, string) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		e := f.makeBackups(1)[0]
		f.saveOffsite(f.goodSave())
		f.runUploader()
		key := ObjectKey(e.Name, 1)
		if len(f.puts()) != 1 {
			t.Fatalf("puts after the first run = %v", f.puts())
		}
		return f, e, key
	}
	if RefreshAfter != 7*24*time.Hour {
		t.Errorf("RefreshAfter = %v, want seven days", RefreshAfter)
	}
	for name, c := range map[string]struct {
		age     time.Duration
		refresh bool
	}{
		"six days":            {6 * 24 * time.Hour, false},
		"exactly seven days":  {7 * 24 * time.Hour, false},
		"seven days a minute": {7*24*time.Hour + time.Minute, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, key := setup(t)
			first, _ := f.s3.Object(key)
			f.clock.Advance(c.age)
			f.runUploader()
			puts := f.puts()
			if c.refresh {
				if len(puts) != 2 || puts[1] != key {
					t.Fatalf("puts = %v, want the same key again", puts)
				}
				second, _ := f.s3.Object(key)
				if bytes.Equal(first, second) {
					t.Error("the refreshed object is the same ciphertext: age must use a fresh file key")
				}
				var plain bytes.Buffer
				if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(second), testPassphrase, 64<<20); err != nil || !bytes.Equal(plain.Bytes(), f.localBytes(e)) {
					t.Errorf("the refreshed object does not open to the local Backup: %v", err)
				}
				// It is fresh now: the next run leaves it.
				f.runUploader()
				if len(f.puts()) != 2 {
					t.Errorf("puts = %v: a copy refreshed a moment ago was put again", f.puts())
				}
			} else if len(puts) != 1 {
				t.Errorf("puts = %v, want none beyond the first upload", puts)
			}
		})
	}

	t.Run("only the newest is refreshed, and the instant does not move", func(t *testing.T) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		made := f.makeBackups(3)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		f.clock.Advance(8 * 24 * time.Hour)
		f.runUploader()
		if got := f.puts()[3:]; !slices.Equal(got, []string{ObjectKey(made[2].Name, 1)}) {
			t.Errorf("refresh puts = %v, want the newest only", got)
		}
		if got := f.live().LastOffsiteAt; !got.Equal(made[2].Name.TakenAt) {
			t.Errorf("instant = %v: a refresh is not a new Backup", got)
		}
	})
	t.Run("a Backup uploaded in the run is the newest and needs no refresh of the old one", func(t *testing.T) {
		f, _, _ := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		f.change(f.hid)
		fresh, created := f.take(f.hid)
		if !created {
			t.Fatal("no new Backup")
		}
		f.pass()
		if got := f.puts()[1:]; !slices.Equal(got, []string{ObjectKey(fresh.Name, 1)}) {
			t.Errorf("puts = %v, want only the new Backup", got)
		}
	})
	t.Run("a copy the server no longer holds locally is not refreshed", func(t *testing.T) {
		f, e, _ := setup(t)
		if err := os.Remove(filepath.Join(f.dir, e.FileName())); err != nil {
			t.Fatal(err)
		}
		f.clock.Advance(8 * 24 * time.Hour)
		f.runUploader()
		if len(f.puts()) != 1 {
			t.Errorf("puts = %v: a Backup retention took is not put again", f.puts())
		}
		if f.live().Failure != nil {
			t.Errorf("failure = %+v: skipping is not failing", f.live().Failure)
		}
	})
	t.Run("a refresh-only run answers a press nothing_new", func(t *testing.T) {
		f, _, _ := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		if _, created := f.take(f.hid); created {
			t.Fatal("an unchanged Household wrote a Backup")
		}
		f.pass()
		if len(f.puts()) != 2 {
			t.Fatalf("puts = %v, want the refresh", f.puts())
		}
		f.wantButton(ButtonNothingNew, "")
	})
	t.Run("a failed refresh is a failed run", func(t *testing.T) {
		f, _, _ := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		f.s3.FailPut = &offsite.Error{Op: "PutObject", Category: offsite.CategoryAccessDenied, Status: 403}
		f.take(f.hid)
		f.pass()
		f.wantButton(ButtonFailed, offsite.CategoryAccessDenied)
		if got := f.live().Failure; got == nil || got.Category != offsite.CategoryAccessDenied {
			t.Errorf("failure = %+v", got)
		}
	})
	t.Run("a copy with no known age is left alone", func(t *testing.T) {
		f := newFixture(t)
		e := f.makeBackups(1)[0]
		f.saveOffsite(f.goodSave())
		f.s3.Seed(ObjectKey(e.Name, 1), []byte("x")) // listed with no LastModified
		f.clock.Advance(30 * 24 * time.Hour)
		f.runUploader()
		if len(f.puts()) != 0 {
			t.Errorf("puts = %v", f.puts())
		}
	})
}

// The refresh target is the newest LOCAL Backup (never pre-restore) whose name is
// not dated after the application's clock, whatever else the destination holds:
// it is the newest copy this server can put again (ADR 0007 G8, ruled 24 Dec 2026,
// #371).
func TestTheRefreshTargetIsTheNewestLocalBackupNotTheNewestHeldName(t *testing.T) {
	// seedHeld puts a name the server has no local file for at the destination,
	// last written at the given instant.
	seedHeld := func(f *fixture, kind Kind, takenAt time.Time, hash12 string, modified time.Time) Name {
		n := Name{HouseholdID: f.hid, TakenAt: takenAt.Truncate(time.Second), Kind: kind, FormatVersion: FormatVersion, Hash12: hash12}
		f.s3.SeedAt(ObjectKey(n, 1), []byte("held elsewhere"), modified)
		return n
	}
	// writeLocal puts a file of that name on the volume.
	writeLocal := func(f *fixture, n Name) {
		t.Helper()
		if err := WriteFileAtomic(f.dir, n.String(), func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }); err != nil {
			t.Fatal(err)
		}
	}
	setup := func(t *testing.T) (*fixture, Entry) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		e := f.makeBackups(1)[0]
		f.saveOffsite(f.goodSave())
		f.runUploader()
		if len(f.puts()) != 1 {
			t.Fatalf("puts after the first run = %v", f.puts())
		}
		return f, e
	}

	t.Run("a newer held name with no local file does not stop the older local Backup being refreshed", func(t *testing.T) {
		f, e := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		now := f.clock.Now()
		seedHeld(f, KindManual, now.Add(-time.Hour), "bbbbbbbbbbbb", now) // newer, not future, fresh copy
		f.runUploader()
		if got := f.puts()[1:]; !slices.Equal(got, []string{ObjectKey(e.Name, 1)}) {
			t.Errorf("refresh puts = %v, want the newest local Backup, whose copy is 8 days old", got)
		}
		if got := f.live().Failure; got != nil {
			t.Errorf("failure = %+v", got)
		}
	})
	t.Run("the instant is still the newest held name", func(t *testing.T) {
		f, _ := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		now := f.clock.Now()
		held := seedHeld(f, KindManual, now.Add(-time.Hour), "bbbbbbbbbbbb", now)
		f.runUploader()
		if got := f.live().LastOffsiteAt; !got.Equal(held.TakenAt) {
			t.Errorf("instant = %v, want the newest held name %v", got, held.TakenAt)
		}
	})
	t.Run("a fresh copy of the newest local Backup is not put again, whatever an older one's copy is", func(t *testing.T) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		made := f.makeBackups(2)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		if len(f.puts()) != 2 {
			t.Fatalf("puts after the first run = %v", f.puts())
		}
		f.clock.Advance(8 * 24 * time.Hour)
		// The older local Backup's held copy is 8 days old; the newest's is fresh.
		f.s3.SetModified(ObjectKey(made[1].Name, 1), f.clock.Now().Add(-time.Hour))
		f.runUploader()
		if len(f.puts()) != 2 {
			t.Errorf("puts = %v, want none beyond the first run: only the newest local Backup is considered", f.puts())
		}
	})
	t.Run("a newest local Backup this run uploads is not refreshed, nor is an older stale one", func(t *testing.T) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		made := f.makeBackups(2)
		f.saveOffsite(f.goodSave())
		now := f.clock.Now()
		f.s3.SeedAt(ObjectKey(made[0].Name, 1), []byte("held"), now.Add(-8*24*time.Hour))
		f.runUploader()
		if got := f.puts(); !slices.Equal(got, []string{ObjectKey(made[1].Name, 1)}) {
			t.Errorf("puts = %v, want the upload of the newest only", got)
		}
	})
	t.Run("a refresh put that finds the Backup gone is skipped without a failure", func(t *testing.T) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		made := f.makeBackups(2)
		f.saveOffsite(f.goodSave())
		now := f.clock.Now()
		// The newest is held and stale; the older is not held, so the run uploads
		// it first, and retention takes the newest's file meanwhile.
		f.s3.SeedAt(ObjectKey(made[1].Name, 1), []byte("held"), now.Add(-8*24*time.Hour))
		f.s3.PutHook = func(context.Context, string) error {
			return os.Remove(filepath.Join(f.dir, made[1].FileName()))
		}
		f.runUploader()
		if got := f.puts(); !slices.Equal(got, []string{ObjectKey(made[0].Name, 1)}) {
			t.Errorf("puts = %v, want the older upload only", got)
		}
		if got := f.live().Failure; got != nil {
			t.Errorf("failure = %+v: a Backup retention took is skipped, not failed", got)
		}
		if f.live().LastOffsiteAt.IsZero() {
			t.Error("the run did not end cleanly")
		}
	})
	t.Run("a held copy of the target with no known age is not refreshed, though an older one is stale", func(t *testing.T) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		made := f.makeBackups(2)
		f.saveOffsite(f.goodSave())
		now := f.clock.Now()
		f.s3.SeedAt(ObjectKey(made[0].Name, 1), []byte("held"), now.Add(-8*24*time.Hour))
		f.s3.Seed(ObjectKey(made[1].Name, 1), []byte("held")) // listed with no LastModified
		f.clock.Advance(30 * 24 * time.Hour)
		f.runUploader()
		if len(f.puts()) != 0 {
			t.Errorf("puts = %v, want none", f.puts())
		}
	})
	t.Run("a future-dated local Backup is never the target", func(t *testing.T) {
		f, e := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		now := f.clock.Now()
		future := seedHeld(f, KindManual, now.Add(48*time.Hour), "cccccccccccc", now.Add(-9*24*time.Hour))
		writeLocal(f, future)
		f.runUploader()
		if got := f.puts()[1:]; !slices.Equal(got, []string{ObjectKey(e.Name, 1)}) {
			t.Errorf("refresh puts = %v, want the newest local Backup that is not future-dated", got)
		}
	})
	t.Run("with only a future-dated local Backup nothing is refreshed", func(t *testing.T) {
		f := newFixture(t)
		f.s3.Clock = f.clock.Now
		f.saveOffsite(f.goodSave())
		now := f.clock.Now()
		future := seedHeld(f, KindManual, now.Add(48*time.Hour), "cccccccccccc", now.Add(-9*24*time.Hour))
		writeLocal(f, future)
		f.runUploader()
		if len(f.puts()) != 0 {
			t.Errorf("puts = %v: a name dated after the clock is not a refresh target", f.puts())
		}
	})
	t.Run("a pre-restore Backup is never the target", func(t *testing.T) {
		f, e := setup(t)
		f.clock.Advance(8 * 24 * time.Hour)
		now := f.clock.Now()
		pre := seedHeld(f, KindPreRestore, now.Add(-time.Hour), "aaaaaaaaaaaa", now.Add(-9*24*time.Hour))
		writeLocal(f, pre)
		f.runUploader()
		if got := f.puts()[1:]; !slices.Equal(got, []string{ObjectKey(e.Name, 1)}) {
			t.Errorf("refresh puts = %v, want the newest local Backup that is not pre-restore", got)
		}
	})
}

// A run that finds the Household's settings gone or unusable forgets what it
// remembered of the destination it no longer has, so the status route is the
// blank answer rather than a failure or an instant the Member cannot act on.
func TestARunThatFindsTheSettingsUnusableForgetsTheDestination(t *testing.T) {
	for name, damage := range map[string]func(f *fixture){
		"a settings file that cannot be read": func(f *fixture) { f.breakSettingsFile() },
		"an entry an operator emptied": func(f *fixture) {
			if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), offsite.Settings{KeyGeneration: 1}); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.makeBackups(1)
			f.saveOffsite(f.goodSave())
			f.runUploader()
			if f.live().LastOffsiteAt.IsZero() {
				t.Fatal("no instant to forget")
			}
			damage(f)
			f.offsite().Kick(f.hid)
			f.pass()
			f.wantBlank()
		})
	}
}

// An answered press is part of what the uploader remembers of a Household: with
// no off-site storage set any more, the status is the blank answer (G2), not the
// last button.
func TestAnAnsweredPressIsForgottenOnceNothingIsSet(t *testing.T) {
	for name, unset := range map[string]func(f *fixture){
		"a removal, with no run after it": func(f *fixture) {
			if err := f.offsite().Remove(f.hid); err != nil {
				f.t.Fatal(err)
			}
		},
		"an entry an operator emptied, then a run": func(f *fixture) {
			if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), offsite.Settings{KeyGeneration: 1}); err != nil {
				f.t.Fatal(err)
			}
			f.offsite().Kick(f.hid)
			f.pass()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.saveOffsite(f.goodSave())
			f.runUploader()
			f.change(f.hid)
			f.clock.Advance(time.Minute)
			f.take(f.hid)
			f.pass()
			f.wantButton(ButtonUploadedFresh, "")

			unset(f)
			f.wantBlank()
		})
	}
}

// A pass over every Household rebuilds its list from the settings file; a
// Household that was kicked but whose entry is gone from the file is still
// visited, so its pending press is settled rather than left pending.
func TestAPendingPressWhoseEntryIsGoneIsSettledByAPassOverEveryHousehold(t *testing.T) {
	f := newFixture(t)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	f.take(f.hid)
	if !f.live().Pending {
		t.Fatal("the press did not register")
	}
	if err := os.WriteFile(f.settingsFile(), []byte(`{"households":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.offsite().KickAll()
	f.pass()
	f.wantBlank()
}

// An answered press belongs to the destination its run used: a change of
// destination clears it (Uruni), while a Save that keeps the destination keeps it.
func TestAChangeOfDestinationClearsAnAnsweredPress(t *testing.T) {
	answered := func(t *testing.T) *fixture {
		f := newFixture(t)
		f.saveOffsite(f.goodSave())
		f.runUploader()
		f.change(f.hid)
		f.clock.Advance(time.Minute)
		f.take(f.hid)
		f.pass()
		f.wantButton(ButtonUploadedFresh, "")
		return f
	}
	t.Run("another bucket clears it", func(t *testing.T) {
		f := answered(t)
		in := f.goodSave()
		in.Bucket = "another-bucket"
		f.saveOffsite(in)
		if got := f.live().Button; got != nil {
			t.Errorf("button after a change of destination = %+v, want none", got)
		}
	})
	t.Run("a new secret key, the same destination, keeps it", func(t *testing.T) {
		f := answered(t)
		in := f.goodSave()
		sk := "a-rotated-secret-key"
		in.SecretKey = &sk
		f.saveOffsite(in)
		f.wantButton(ButtonUploadedFresh, "")
	})
}

// A press still waiting when a Save replaces the destination is answered by the
// Save, failed with category other, before any run (Uruni's adopt).
func TestAChangeOfDestinationAnswersAPendingPressAtOnce(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.take(f.hid)
	if !f.live().Pending {
		t.Fatal("the press did not register")
	}
	in := f.goodSave()
	in.Bucket = "another-bucket"
	f.saveOffsite(in)
	f.wantButton(ButtonFailed, offsite.CategoryOther)
	// The next run has no press left to answer: the button stays the Save's.
	f.pass()
	f.wantButton(ButtonFailed, offsite.CategoryOther)
}
