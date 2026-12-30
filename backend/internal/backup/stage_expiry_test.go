package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// A staged file is gone when its time is up, with nobody asking, and a Restore
// that was accepted in time reads all of it (#429, ruled 28 Dec 2026).

// staged is a fixture with a Backup to restore and rows that have moved since,
// and nothing staged yet. want is the Backup's hash.
func stagedFixture(t *testing.T) (f *fixture, e Entry, want string) {
	t.Helper()
	f = newFixture(t)
	f.rich()
	e = f.takeStored()
	want = f.hash(f.hid)
	f.change(f.hid)
	return f, e, want
}

func (f *fixture) inspectStored(who Who, e Entry) Inspected {
	f.t.Helper()
	in, err := f.svc.InspectStored(context.Background(), who, e.FileName())
	if err != nil {
		f.t.Fatal(err)
	}
	return in
}

func TestAStagedFileIsDeletedAfterTenMinutesWithNoFurtherRequest(t *testing.T) {
	if StagingExpiry != 10*time.Minute {
		t.Fatalf("StagingExpiry = %s, ruled 10 minutes", StagingExpiry)
	}
	for _, tc := range []struct {
		name    string
		inspect func(f *fixture, e Entry) error
	}{
		{"a stored Backup", func(f *fixture, e Entry) error {
			_, err := f.svc.InspectStored(context.Background(), f.who(), e.FileName())
			return err
		}},
		{"a plain upload", func(f *fixture, e Entry) error {
			_, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(f.localBytes(e)))
			return err
		}},
		{"an age upload, decrypted on disk", func(f *fixture, e Entry) error {
			file := sealed(f.t, f.localBytes(e), olderPassphrase)
			_, err := f.svc.InspectUploadWith(context.Background(), f.who(), bytes.NewReader(file), olderPassphrase)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, e, _ := stagedFixture(t)
			if err := tc.inspect(f, e); err != nil {
				t.Fatal(err)
			}
			f.clock.Advance(StagingExpiry - time.Nanosecond)
			if got := f.stagingFiles(); len(got) != 1 {
				t.Fatalf("staging files a moment before the expiry = %v, want the one", got)
			}
			f.clock.Advance(time.Nanosecond)
			if got := f.stagingFiles(); len(got) != 0 {
				t.Errorf("staging files at the expiry = %v, want none", got)
			}
		})
	}
}

func TestEachStagedFileHasItsOwnTime(t *testing.T) {
	f, e, _ := stagedFixture(t)
	other := Who{Member: f.tdb.CreateUser(t, f.hid, "later@example.com", "L"), Household: f.hid}
	// The second Member is not in the Backup taken before they joined.
	e2, _ := f.take(f.hid)
	f.inspectStored(f.who(), e)
	f.clock.Advance(4 * time.Minute)
	f.inspectStored(other, e2)
	f.clock.Advance(StagingExpiry - 4*time.Minute)
	if got := f.stagingFiles(); len(got) != 1 {
		t.Fatalf("staging files at the first's expiry = %v, want the second's", got)
	}
	f.clock.Advance(4 * time.Minute)
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files at the second's expiry = %v, want none", got)
	}
}

func TestAReplacedStagesTimerLeavesTheLaterFile(t *testing.T) {
	f, e, _ := stagedFixture(t)
	f.inspectStored(f.who(), e)
	f.clock.Advance(StagingExpiry - time.Minute)
	f.inspectStored(f.who(), e)
	later := f.stagingFiles()
	if n := f.clock.pending(); n != 1 {
		t.Errorf("%d timers armed after a replacement, want the later file's alone", n)
	}
	f.clock.Advance(time.Minute)
	if got := f.stagingFiles(); !slices.Equal(got, later) {
		t.Fatalf("staging files at the replaced stage's expiry = %v, want %v", got, later)
	}
	// Even a timer that had fired already when the replacement stopped it. The
	// first callback armed is the replaced file's.
	f.clock.timers[0].f()
	if got := f.stagingFiles(); !slices.Equal(got, later) {
		t.Fatalf("the replaced stage's timer took the later file: %v", got)
	}
	f.clock.Advance(StagingExpiry - time.Minute)
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files = %v, want none", got)
	}
}

// The expiry comes while a Restore holds the file: the name leaves the disk at
// once and the Restore reads all of it, whether it had begun to or not.
func TestExpiryDuringARestoreTakesNothingFromIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		arm  func(f *fixture, expire func())
	}{
		{"before the file is read, waiting for the lock", func(f *fixture, expire func()) {
			f.svc.afterClaim = expire
		}},
		{"as the file is read", func(f *fixture, expire func()) {
			f.svc.decode = func(r io.Reader) (*File, error) {
				expire()
				return Decode(r)
			}
		}},
		{"with another confirm after it, which is refused", func(f *fixture, expire func()) {
			f.svc.afterClaim = func() {
				f.svc.afterClaim = nil
				expire()
				if _, err := f.svc.Restore(context.Background(), f.who(), f.currentHandle(f.t)); !errors.Is(err, ErrHandleGone) {
					f.t.Errorf("a confirm after the expiry = %v, want ErrHandleGone", err)
				}
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, e, want := stagedFixture(t)
			in := f.inspectStored(f.who(), e)
			fired := false
			tc.arm(f, func() {
				fired = true
				f.clock.Advance(StagingExpiry)
				if got := f.stagingFiles(); len(got) != 0 {
					f.t.Errorf("staging files at the expiry = %v, want none", got)
				}
			})
			if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
				t.Fatalf("Restore = %v, want the whole file restored", err)
			}
			if !fired {
				t.Fatal("the expiry never came")
			}
			if got := f.hash(f.hid); got != want {
				t.Errorf("rows hash %s, want the Backup's %s", got, want)
			}
		})
	}
}

// A confirm and the expiry at the same moment: the whole file, or 410.
func TestAConfirmRacingTheExpiry(t *testing.T) {
	f, e, want := stagedFixture(t)
	for i := range 20 {
		f.change(f.hid)
		before := f.hash(f.hid)
		in := f.inspectStored(f.who(), e)
		done := make(chan error, 1)
		start := make(chan struct{})
		go func() {
			<-start
			_, err := f.svc.Restore(context.Background(), f.who(), in.Handle)
			done <- err
		}()
		close(start)
		f.clock.Advance(StagingExpiry)
		err := <-done
		switch {
		case err == nil:
			if got := f.hash(f.hid); got != want {
				t.Fatalf("run %d: restored rows hash %s, want %s", i, got, want)
			}
		case errors.Is(err, ErrHandleGone):
			if got := f.hash(f.hid); got != before {
				t.Fatalf("run %d: a refused Restore changed the rows", i)
			}
		default:
			t.Fatalf("run %d: %v, want a Restore or ErrHandleGone", i, err)
		}
		if got := f.stagingFiles(); len(got) != 0 {
			t.Fatalf("run %d: staging files = %v", i, got)
		}
	}
}

// Replaced and used are still refusals for a confirm that is waiting, as they
// are for one that comes later.
func TestAWaitingConfirmIsRefusedWhenItsStageIsReplacedOrUsed(t *testing.T) {
	t.Run("replaced", func(t *testing.T) {
		f, e, _ := stagedFixture(t)
		in := f.inspectStored(f.who(), e)
		f.svc.afterClaim = func() { f.inspectStored(f.who(), e) }
		if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrHandleGone) {
			t.Errorf("Restore = %v, want ErrHandleGone", err)
		}
		if got := f.stagingFiles(); len(got) != 1 {
			t.Errorf("staging files = %v, want the later stage's", got)
		}
	})
	t.Run("replaced after its expiry", func(t *testing.T) {
		f, e, _ := stagedFixture(t)
		in := f.inspectStored(f.who(), e)
		f.svc.afterClaim = func() {
			f.clock.Advance(StagingExpiry)
			f.inspectStored(f.who(), e)
		}
		if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrHandleGone) {
			t.Errorf("Restore = %v, want ErrHandleGone", err)
		}
	})
	t.Run("used by a second confirm", func(t *testing.T) {
		f, e, _ := stagedFixture(t)
		in := f.inspectStored(f.who(), e)
		f.svc.afterClaim = func() {
			f.svc.afterClaim = nil
			if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
				t.Errorf("the second confirm = %v", err)
			}
		}
		if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrHandleGone) {
			t.Errorf("the first confirm = %v, want ErrHandleGone", err)
		}
	})
}

// A timer that is late (a machine that slept, a clock that jumped) changes
// nothing about when the handle stops working.
func TestALateTimerDoesNotExtendTheHandle(t *testing.T) {
	f, e, _ := stagedFixture(t)
	in := f.inspectStored(f.who(), e)
	f.clock.Set(f.clock.Now().Add(StagingExpiry))
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrHandleGone) {
		t.Errorf("Restore = %v, want ErrHandleGone", err)
	}
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files = %v, want none", got)
	}
}

// Go compares two instants by their monotonic readings, which stand still while
// a machine sleeps: the expiry is held to the wall clock, as expires_at says.
func TestTheExpiryIsAWallClockInstant(t *testing.T) {
	f, e, _ := stagedFixture(t)
	f.svc = f.newService(Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: time.Now})
	t.Cleanup(f.svc.CloseStaging)
	in := f.inspectStored(f.who(), e)
	if in.ExpiresAt != in.ExpiresAt.Round(0) {
		t.Errorf("expires_at = %s carries a monotonic reading", in.ExpiresAt)
	}
}

// A delete that fails is tried again. A directory that is not empty is one that
// nothing, root included, removes with os.Remove.
func TestAFailedDeleteIsTriedAgain(t *testing.T) {
	f, e, _ := stagedFixture(t)
	f.inspectStored(f.who(), e)
	path := filepath.Join(f.dir, f.stagingFiles()[0])
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(StagingExpiry)
	if n := f.clock.pending(); n != 1 {
		t.Fatalf("%d timers armed after a failed delete, want the retry", n)
	}
	if err := os.Remove(filepath.Join(path, "held")); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(removeRetry)
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files after the retry = %v, want none", got)
	}
	if n := f.clock.pending(); n != 0 {
		t.Errorf("%d timers armed after the retry succeeded", n)
	}
}

// Shutdown leaves no timer and no staged file, and nothing fires or is staged
// afterwards.
func TestClosingTheStagingEndsTimersAndDeletesTheFiles(t *testing.T) {
	f, e, _ := stagedFixture(t)
	f.inspectStored(f.who(), e)
	path := filepath.Join(f.dir, f.stagingFiles()[0])

	f.svc.CloseStaging()
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("staging files after closing = %v, want none", got)
	}
	if n := f.clock.pending(); n != 0 {
		t.Errorf("%d timers armed after closing", n)
	}
	// A callback that was already on its way does nothing.
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.clock.fireEvery()
	if _, err := os.Stat(path); err != nil {
		t.Errorf("a timer acted after closing: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	// A request the drain did not wait for stages nothing.
	if _, err := f.svc.InspectStored(context.Background(), f.who(), e.FileName()); err == nil {
		t.Error("an inspect after closing succeeded")
	}
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("an inspect after closing left %v", got)
	}
	if n := f.clock.pending(); n != 0 {
		t.Errorf("%d timers armed after closing", n)
	}
}

// Nothing is timed until something is staged, so nothing of this can run before
// the boot sweep, which `serve` does before it takes a request.
func TestAServiceArmsNoTimerUntilSomethingIsStaged(t *testing.T) {
	f := newFixture(t)
	if n := f.clock.pending(); n != 0 {
		t.Errorf("%d timers armed by a new Service", n)
	}
}

// `serve` hands no timer of its own: a nil After is time.AfterFunc.
func TestWithNoTimerHandedInTheStagerUsesTheRuntimes(t *testing.T) {
	fired := make(chan struct{})
	stop := newStager(t.TempDir(), time.Now, nil).after(0, func() { close(fired) })
	defer stop()
	<-fired
}
