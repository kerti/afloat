package backup

import (
	"context"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"
)

// Retention never removes the Backup just written, whatever the clock says
// (#394): with a clock stepped back, it sorts behind the ones already there.

func (f *fixture) holds(name string) bool {
	f.t.Helper()
	return slices.ContainsFunc(f.backups(f.hid), func(e Entry) bool { return e.FileName() == name })
}

func (f *fixture) count(kind Kind) int {
	f.t.Helper()
	n := 0
	for _, e := range f.backups(f.hid) {
		if e.Name.Kind == kind {
			n++
		}
	}
	return n
}

func TestARestoreAfterAClockStepBackKeepsItsPreRestoreBackup(t *testing.T) {
	f := newFixture(t)
	f.restored()
	stored := f.mustOffer("after a Restore").Name
	f.refusedRestore(stored)
	f.refusedRestore(stored)
	if got := f.count(KindPreRestore); got != KindPreRestore.Quota() {
		t.Fatalf("%d pre-restore Backups before the step, want a full quota", got)
	}

	f.clock.Advance(-24 * time.Hour)
	f.change(f.hid)
	before := f.everything()
	in, err := f.svc.InspectStored(context.Background(), f.who(), stored)
	if err != nil {
		t.Fatal(err)
	}
	pre, err := f.svc.Restore(context.Background(), f.who(), in.Handle)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if !f.holdsPreRestore(pre.FileName()) {
		t.Fatal("retention removed the pre-restore Backup the Restore had just written")
	}

	if _, err := f.undo(); err != nil {
		t.Fatalf("the undo: %v", err)
	}
	if f.everything() != before {
		t.Error("the undo did not give back the rows from before the Restore")
	}
}

func TestTakeAfterAClockStepBackKeepsTheNewBackup(t *testing.T) {
	f := newFixture(t)
	for range KindManual.Quota() {
		f.change(f.hid)
		f.take(f.hid)
		f.clock.Advance(time.Minute)
	}

	f.clock.Advance(-24 * time.Hour)
	f.change(f.hid)
	e, created := f.take(f.hid)
	if !created || !f.holds(e.FileName()) {
		t.Fatalf("created = %v, on disk = %v; want the Backup just taken to be there", created, f.holds(e.FileName()))
	}
	// Beside the quota of those now dated in the future, which are counted apart
	// (#411), and the next one joins it.
	if got := f.count(KindManual); got != KindManual.Quota()+1 {
		t.Errorf("%d manual Backups, want %d", got, KindManual.Quota()+1)
	}
	f.clock.Advance(time.Minute)
	f.change(f.hid)
	next, _ := f.take(f.hid)
	if got := f.count(KindManual); got != KindManual.Quota()+2 || !f.holds(next.FileName()) || !f.holds(e.FileName()) {
		t.Errorf("%d manual Backups, the new two kept = %v, %v; want %d with both", got, f.holds(e.FileName()), f.holds(next.FileName()), KindManual.Quota()+2)
	}
}

// The 24 h window already stops a pass behind later-stamped Backups, so this is
// the write itself.
func TestAScheduledBackupBehindLaterStampsIsKept(t *testing.T) {
	f := newFixture(t)
	for i := range KindScheduled.Quota() {
		name := f.nameFor(KindScheduled, i+1, fmt.Sprintf("%012d", i))
		if err := WriteFileAtomic(f.dir, name, func(w io.Writer) error { _, err := w.Write([]byte("x")); return err }); err != nil {
			t.Fatal(err)
		}
	}
	e, wrote, err := f.svc.publish(f.hid, KindScheduled, f.clock.Now(), f.sections(f.hid), f.hash(f.hid)[:12])
	if err != nil || !wrote {
		t.Fatalf("publish = %v, wrote = %v", err, wrote)
	}
	if !f.holds(e.FileName()) {
		t.Error("retention removed the scheduled Backup just written")
	}
}

// The guard itself, which #411 left as a backstop: the tests above no longer need
// it.
func TestRetentionSparesTheBackupJustWrittenWhereverItSorts(t *testing.T) {
	f := newFixture(t)
	var names []string
	for i := range KindManual.Quota() + 2 {
		names = append(names, f.plantAt(KindManual, f.clock.Now().Add(-time.Duration(i)*time.Hour)))
	}
	written := names[len(names)-1]
	if err := f.svc.Store().Retain(f.hid, written, f.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if want := append(names[:KindManual.Quota():KindManual.Quota()], written); !slices.Equal(f.listed(KindManual), want) {
		t.Errorf("kept %v, want the newest %d and the one just written: %v", f.listed(KindManual), KindManual.Quota(), want)
	}
}
