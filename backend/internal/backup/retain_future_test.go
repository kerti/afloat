package backup

import (
	"context"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"
)

// Backups dated after now and those that are not are counted apart, each against
// the kind's quota (#411, ruled 27 Dec 2026): what a clock that ran ahead left
// cannot push out a real Backup, and does not pile up either.

// plantAt writes a file under a Backup's name of that kind and instant.
func (f *fixture) plantAt(kind Kind, at time.Time) string {
	f.t.Helper()
	f.n++
	name := Name{HouseholdID: f.hid, TakenAt: at.UTC().Truncate(time.Second), Kind: kind, FormatVersion: FormatVersion, Hash12: fmt.Sprintf("%012d", f.n)}
	if err := WriteFileAtomic(f.dir, name.String(), func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }); err != nil {
		f.t.Fatal(err)
	}
	return name.String()
}

func (f *fixture) retain() {
	f.t.Helper()
	if err := f.svc.Store().Retain(f.hid, "", f.clock.Now()); err != nil {
		f.t.Fatal(err)
	}
}

// listed is the names of the Household's Backups of a kind, newest first.
func (f *fixture) listed(kind Kind) []string {
	f.t.Helper()
	var out []string
	for _, e := range f.backups(f.hid) {
		if e.Name.Kind == kind {
			out = append(out, e.FileName())
		}
	}
	return out
}

func TestFutureBackupsAndRealOnesHaveAQuotaEach(t *testing.T) {
	for _, kind := range []Kind{KindScheduled, KindManual, KindPreRestore} {
		t.Run(string(kind), func(t *testing.T) {
			f := newFixture(t)
			now := f.clock.Now().Truncate(time.Second)
			f.clock.Set(now)
			quota := kind.Quota()
			// Newest first, one more than the quota on each side; the newest real one
			// is dated exactly now.
			var future, past []string
			for i := range quota + 1 {
				future = append(future, f.plantAt(kind, now.AddDate(0, 1, 0).Add(-time.Duration(i)*time.Hour)))
				past = append(past, f.plantAt(kind, now.Add(-time.Duration(i)*time.Hour)))
			}

			f.retain()
			if got, want := f.listed(kind), slices.Concat(future[:quota], past[:quota]); !slices.Equal(got, want) {
				t.Fatalf("kept %v\nwant the newest %d of each side: %v", got, quota, want)
			}

			// Time catches up: they are all real, and the kind is back at its quota.
			f.clock.Set(now.AddDate(0, 2, 0))
			f.retain()
			if got := f.listed(kind); !slices.Equal(got, future[:quota]) {
				t.Errorf("once their dates have passed, kept %v\nwant the newest %d: %v", got, quota, future[:quota])
			}
		})
	}
}

// The case that lost a good Backup: with the quotas full of future-dated ones, a
// Restore of the one real Backup, told to retry, writes its pre-restore copy, and
// that write's retention must not take the Backup being restored.
func TestARestoreDoesNotPushOutTheBackupItRestores(t *testing.T) {
	f := newFixture(t)
	f.rich()
	ahead := f.clock.Now().AddDate(0, 1, 0)
	for _, kind := range []Kind{KindScheduled, KindManual, KindPreRestore} {
		for i := range kind.Quota() {
			f.plantAt(kind, ahead.Add(time.Duration(i)*time.Hour))
		}
	}
	backup := f.takeStored()
	f.refusedRestore(backup.FileName())
	if !slices.Contains(f.listed(KindManual), backup.FileName()) {
		t.Fatal("the pre-restore copy of a refused Restore pushed out the Backup being restored")
	}

	// And a Restore that goes through keeps its own way back after the undo is over.
	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(time.Minute)
	pre, err := f.svc.Restore(context.Background(), f.who(), in.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.listed(KindManual), backup.FileName()) {
		t.Error("a Restore that went through pushed out the Backup it restored")
	}
	f.change(f.hid)
	f.mustNotOffer("after a write")
	f.clock.Advance(time.Minute)
	if !f.holdsPreRestore(pre.FileName()) {
		t.Fatal("setup: the pre-restore Backup is gone before the next write")
	}
	f.scheduled(f.hid)
	if !f.holdsPreRestore(pre.FileName()) {
		t.Error("the next Backup pushed out the pre-restore Backup of the last Restore")
	}
}
