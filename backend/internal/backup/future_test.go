package backup

import (
	"context"
	"testing"
	"time"
)

// A Backup dated after now was stamped by a clock that ran ahead. It is never the
// latest one (#409, ruled 27 Dec 2026): it stays listed, can be restored and
// counts in a quota of its own (#411).

// ahead writes a Backup of the current rows with the clock a month ahead, and
// sets the clock right again.
func (f *fixture) ahead(kind Kind) Entry {
	f.t.Helper()
	right := f.clock.Now()
	f.clock.Set(right.AddDate(0, 1, 0))
	defer f.clock.Set(right)
	if kind == KindScheduled {
		e, wrote := f.scheduled(f.hid)
		if !wrote {
			f.t.Fatal("setup: no scheduled Backup was written")
		}
		return e
	}
	e, created := f.take(f.hid)
	if !created {
		f.t.Fatal("setup: no manual Backup was written")
	}
	return e
}

func TestAFutureBackupIsNotTheBaselineOfAPress(t *testing.T) {
	f := newFixture(t)
	future := f.ahead(KindManual)

	// The live rows are the future Backup's alone: a Backup is due.
	e, created := f.take(f.hid)
	if !created || e.FileName() == future.FileName() {
		t.Fatal("a press took the future Backup for the latest and wrote nothing")
	}
	// The live rows are the newest past Backup's, and not the future one's.
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	if _, created := f.take(f.hid); !created {
		t.Fatal("a press wrote nothing after a change")
	}
	f.clock.Advance(time.Minute)
	if _, created := f.take(f.hid); created {
		t.Error("a press on unchanged rows wrote a second Backup")
	}
}

func TestAFutureBackupIsNotTheBaselineOfAPass(t *testing.T) {
	// A manual one, so that the 24-hour window, which asks about scheduled ones,
	// decides nothing.
	f := newFixture(t)
	f.ahead(KindManual)
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("a pass took the future Backup for the latest and wrote nothing")
	}
	f.change(f.hid)
	f.clock.Advance(25 * time.Hour)
	if _, wrote := f.scheduled(f.hid); !wrote {
		t.Fatal("a pass wrote nothing after a change")
	}
	f.clock.Advance(25 * time.Hour)
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Error("a pass on unchanged rows wrote a second Backup")
	}
}

func TestTheLastBackupIsNeverInTheFuture(t *testing.T) {
	f := newFixture(t)
	f.ahead(KindManual)
	now := f.clock.Now()
	if at, ok := Status(f.backups(f.hid), now); ok {
		t.Errorf("the last Backup is %s, want none: the only one is in the future", at)
	}
	e, created := f.take(f.hid)
	if !created {
		t.Fatal("no Backup was written")
	}
	if at, ok := Status(f.backups(f.hid), now); !ok || !at.Equal(e.Name.TakenAt) {
		t.Errorf("the last Backup is %s (%v), want %s", at, ok, e.Name.TakenAt)
	}
	// Dated exactly now, it counts; a second before, it is the future's.
	if _, ok := Status(f.backups(f.hid), e.Name.TakenAt); !ok {
		t.Error("a Backup dated exactly now does not count")
	}
	if _, ok := Status(f.backups(f.hid), e.Name.TakenAt.Add(-time.Second)); ok {
		t.Error("a Backup dated a second after now counts")
	}
}

func TestAFutureBackupIsStillListedAndRestored(t *testing.T) {
	f := newFixture(t)
	f.rich()
	future := f.ahead(KindManual)
	want := f.hash(f.hid)
	f.change(f.hid)
	f.take(f.hid)

	if got := f.backups(f.hid); len(got) != 2 || got[0].FileName() != future.FileName() {
		t.Fatalf("Backups = %v, want the future one first and the new one", got)
	}
	if _, err := f.restoreFrom(future); err != nil {
		t.Fatalf("restoring the future Backup: %v", err)
	}
	if f.hash(f.hid) != want {
		t.Error("the Restore did not give back the future Backup's rows")
	}
}

// A pre-restore Backup from a clock that ran ahead does not hide the one a
// refused Restore left, which the next try reuses.
func TestAFuturePreRestoreBackupDoesNotHideAnEqualOne(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()

	right := f.clock.Now()
	f.change(f.hid)
	f.clock.Set(right.AddDate(0, 1, 0))
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	f.clock.Set(right.Add(time.Minute))

	f.change(f.hid)
	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.afterPreRestore = func() { f.exec(`UPDATE pockets SET pocket_display_name = 'In the gap' WHERE id = ?1`, f.onlyPocket()) }
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err == nil {
		t.Fatal("setup: the Restore was not refused")
	}
	f.svc.afterPreRestore = nil
	left := f.preRestores()
	if len(left) != 2 {
		t.Fatalf("setup: %d pre-restore Backups, want the future one and the refused Restore's", len(left))
	}
	held, err := f.decodeBackup(left[1]).ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := f.svc.newestPreRestoreHolding(context.Background(), f.hid, held); !ok || got.FileName() != left[1].FileName() {
		t.Error("the future pre-restore Backup hid the equal one behind it")
	}
}
