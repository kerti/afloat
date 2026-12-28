package backup

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/offsite"
)

func TestNextPassAfterIsTheNextAlignedMinuteInUTC(t *testing.T) {
	utc := func(y int, m time.Month, d, h, mi, s, ns int) time.Time {
		return time.Date(y, m, d, h, mi, s, ns, time.UTC)
	}
	for _, tc := range []struct {
		name   string
		now    time.Time
		minute int
		want   time.Time
	}{
		{"before the minute, same hour", utc(2026, 12, 24, 10, 5, 30, 0), 20, utc(2026, 12, 24, 10, 20, 0, 0)},
		{"after the minute, next hour", utc(2026, 12, 24, 10, 21, 0, 0), 20, utc(2026, 12, 24, 11, 20, 0, 0)},
		{"exactly on the minute is the next hour", utc(2026, 12, 24, 10, 20, 0, 0), 20, utc(2026, 12, 24, 11, 20, 0, 0)},
		{"a nanosecond before the minute", utc(2026, 12, 24, 10, 19, 59, 999999999), 20, utc(2026, 12, 24, 10, 20, 0, 0)},
		{"a nanosecond past the minute", utc(2026, 12, 24, 10, 20, 0, 1), 20, utc(2026, 12, 24, 11, 20, 0, 0)},
		{"minute 0 is the top of the next hour", utc(2026, 12, 24, 10, 0, 0, 0), 0, utc(2026, 12, 24, 11, 0, 0, 0)},
		{"minute 0 from mid-hour", utc(2026, 12, 24, 10, 30, 0, 0), 0, utc(2026, 12, 24, 11, 0, 0, 0)},
		{"minute 59 from the top of the hour", utc(2026, 12, 24, 10, 0, 0, 0), 59, utc(2026, 12, 24, 10, 59, 0, 0)},
		{"minute 59 exactly on it", utc(2026, 12, 24, 10, 59, 0, 0), 59, utc(2026, 12, 24, 11, 59, 0, 0)},
		{"day rollover", utc(2026, 12, 24, 23, 30, 0, 0), 20, utc(2026, 12, 25, 0, 20, 0, 0)},
		{"day rollover at minute 0", utc(2026, 12, 24, 23, 30, 0, 0), 0, utc(2026, 12, 25, 0, 0, 0, 0)},
		{"year rollover", utc(2026, 12, 31, 23, 59, 59, 0), 20, utc(2027, 1, 1, 0, 20, 0, 0)},
		{"a zone is read in UTC", time.Date(2026, 12, 24, 17, 5, 0, 0, time.FixedZone("WIB", 7*3600)), 20, utc(2026, 12, 24, 10, 20, 0, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := NextPassAfter(tc.now, tc.minute)
			if !got.Equal(tc.want) || got.Location() != time.UTC {
				t.Errorf("NextPassAfter(%s, %d) = %s, want %s", tc.now.Format(time.RFC3339Nano), tc.minute, got.Format(time.RFC3339Nano), tc.want.Format(time.RFC3339Nano))
			}
		})
	}
}

// The tick source sleeps to the aligned instant on the injected clock and
// sends it: never before the minute, once per hour, across the day's end.
func TestTheTickSourceFiresAtTheMinuteOfEveryHourAndOnlyThen(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 24, 22, 45, 0, 0, time.UTC)}
	var mu sync.Mutex
	var slept []time.Duration
	wait := func(_ context.Context, d time.Duration) bool {
		mu.Lock()
		slept = append(slept, d)
		mu.Unlock()
		clk.Set(clk.Now().Add(d))
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := ticks(ctx, 20, clk.Now, wait, time.Minute)

	want := []time.Time{
		time.Date(2026, 12, 24, 23, 20, 0, 0, time.UTC),
		time.Date(2026, 12, 25, 0, 20, 0, 0, time.UTC),
		time.Date(2026, 12, 25, 1, 20, 0, 0, time.UTC),
	}
	for i, w := range want {
		select {
		case got := <-ticks:
			if !got.Equal(w) {
				t.Errorf("tick %d = %s, want %s", i, got, w)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("tick %d never came", i)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if slept[0] != 35*time.Minute || slept[1] != time.Hour {
		t.Errorf("slept %v, want 35m then 1h", slept[:2])
	}
}

// A timer that fires a hair early, on a wall clock that has not reached the
// instant, must not make the next tick the same instant again.
func TestTheTickSourceNeverSendsTheSameInstantTwice(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	wait := func(_ context.Context, d time.Duration) bool {
		clk.Set(clk.Now().Add(d - time.Millisecond))
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := ticks(ctx, 20, clk.Now, wait, time.Minute)
	recv := func() time.Time {
		select {
		case at := <-ticks:
			return at
		case <-time.After(10 * time.Second):
			t.Fatal("a tick never came")
			return time.Time{}
		}
	}
	first, second := recv(), recv()
	if !second.After(first) {
		t.Errorf("ticks %s then %s: not strictly increasing", first, second)
	}
}

// A wall clock stepped back a day after a send (an NTP correction, a box with no
// clock of its own) must not hold the next pass back by the size of the step.
func TestAClockSteppedBackDoesNotHoldTheNextTickBack(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	var mu sync.Mutex
	var slept []time.Duration
	wait := func(_ context.Context, d time.Duration) bool {
		mu.Lock()
		slept = append(slept, d)
		first := len(slept) == 1
		mu.Unlock()
		clk.Set(clk.Now().Add(d))
		if first {
			// The step lands between the first send and the next sleep.
			clk.Set(clk.Now().Add(-24 * time.Hour))
		}
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := ticks(ctx, 20, clk.Now, wait, time.Minute)
	for i := range 2 {
		select {
		case <-ticks:
		case <-time.After(10 * time.Second):
			t.Fatalf("tick %d never came", i)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(slept) < 2 || slept[1] > time.Hour {
		t.Errorf("slept %v after the step back, want at most an hour", slept)
	}
}

// A tick the Scheduler cannot take within the limit (a pass still running) is
// dropped, so no pass runs late and off its minute; the next is still sent.
func TestATickNotTakenInTimeIsDropped(t *testing.T) {
	clk := &clock{t: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)}
	wait := func(_ context.Context, d time.Duration) bool {
		clk.Set(clk.Now().Add(d))
		return true
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := ticks(ctx, 20, clk.Now, wait, 20*time.Millisecond)
	time.Sleep(200 * time.Millisecond)
	select {
	case got := <-ticks:
		if !got.After(time.Date(2026, 12, 24, 10, 20, 0, 0, time.UTC)) {
			t.Errorf("got the stale tick %s, want a later one", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no tick came after the dropped one")
	}
}

// The tick source's goroutine ends with its context, waiting or sending.
func TestTheTickSourceStopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	waited := make(chan bool, 1)
	ch := ticks(ctx, 20, time.Now, func(ctx context.Context, d time.Duration) bool {
		slept := sleep(ctx, d)
		waited <- slept
		return slept
	}, time.Minute)
	cancel()
	select {
	case slept := <-waited:
		if slept {
			t.Fatal("the source slept out its wait after the cancel")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the source was still waiting after the cancel")
	}
	select {
	case _, open := <-ch:
		if open {
			t.Fatal("a tick came after cancel")
		}
	case <-time.After(200 * time.Millisecond):
	}
}

// ---- the scheduler waits for the minute ----

func TestNoSchedulerPassRunsBeforeTheFirstTick(t *testing.T) {
	f := newFixture(t)
	f.change(f.hid)
	tick := make(chan time.Time)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-NewScheduler(f.svc, tick).Start(ctx, ctx.Done())
	}()

	// Let Run start; nothing it does before a tick may write a Backup.
	time.Sleep(200 * time.Millisecond)
	if n := len(f.backups(f.hid)); n != 0 {
		t.Fatalf("%d Backups before the first tick, want 0: the boot pass waits for the minute", n)
	}

	tick <- f.clock.Now()
	// The next send is received only once the pass for the last tick is over.
	tick <- f.clock.Now()
	if n := len(f.backups(f.hid)); n != 1 {
		t.Fatalf("%d Backups after the first tick, want 1", n)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the scheduler did not stop when its context was done")
	}
}

// ---- the window's tolerance ----

func TestAScheduledBackupIsDueFiveMinutesBeforeTheWindowEnds(t *testing.T) {
	if WindowTolerance != 5*time.Minute {
		t.Fatalf("WindowTolerance = %s, want 5m", WindowTolerance)
	}
	for _, tc := range []struct {
		name string
		age  time.Duration
		due  bool
	}{
		{"23h54m is not due", 23*time.Hour + 54*time.Minute, false},
		{"a nanosecond short of 23h55m is not due", 23*time.Hour + 55*time.Minute - time.Nanosecond, false},
		{"23h55m is due", 23*time.Hour + 55*time.Minute, true},
		{"23h56m is due", 23*time.Hour + 56*time.Minute, true},
		{"24h is due", 24 * time.Hour, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			start := time.Date(2026, 12, 19, 3, 20, 0, 0, time.UTC)
			f.clock.Set(start)
			if _, wrote := f.scheduled(f.hid); !wrote {
				t.Fatal("the first scheduled Backup was not written")
			}
			f.change(f.hid)
			f.clock.Set(start.Add(tc.age))
			if _, wrote := f.scheduled(f.hid); wrote != tc.due {
				t.Errorf("a scheduled Backup %s old: written = %v, want %v", tc.age, wrote, tc.due)
			}
		})
	}
}

// ---- the boot run of the uploader lists and nothing else ----

func TestTheBootListingRefreshesTheStatusAndNeverUploads(t *testing.T) {
	f := newFixture(t)
	first := f.makeBackups(1)[0]
	f.saveOffsite(f.goodSave())
	f.runUploader() // the destination holds the first
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	later, _ := f.take(f.hid) // only on the volume: a full run would put it
	puts := len(f.puts())

	// A fresh process remembers nothing of the destination.
	f.svc = f.service("restarted")
	if st := f.offsite().Status(f.hid); st.Holds(later) {
		t.Fatal("a fresh process claims a Backup before it has listed")
	}
	f.offsite().ListPass(context.Background())

	if got := len(f.puts()); got != puts {
		t.Errorf("the boot run uploaded: %v", f.puts())
	}
	st := f.offsite().Status(f.hid)
	if st.State != OffsiteSet || !st.Holds(first) || st.Holds(later) {
		t.Errorf("status after the boot listing = %+v, want set, the held Backup claimed and the unuploaded one not", st)
	}
	if got := f.live().LastOffsiteAt; got.IsZero() {
		t.Error("last_offsite_at is still zero after the boot listing")
	}
	if f.live().Running {
		t.Error("the boot listing left the Household running")
	}
}

func TestTheBootListingClaimsNothingItDidNotSeeAndPutsNothing(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	f.saveOffsite(f.goodSave())
	f.runUploader() // both uploaded
	f.s3.Reset()    // the destination loses everything: a lifecycle rule, say
	f.svc = f.service("restarted")

	f.offsite().ListPass(context.Background())

	if got := f.puts(); len(got) != 0 {
		t.Errorf("the boot run uploaded: %v", got)
	}
	if f.lists() == 0 {
		t.Error("the boot run did not list the destination")
	}
	st := f.offsite().Status(f.hid)
	if st.Holds(made[0]) || st.Holds(made[1]) {
		t.Errorf("status claims Backups the destination does not hold: %+v", st)
	}
	if !f.live().LastOffsiteAt.IsZero() {
		t.Error("last_offsite_at is set with nothing held")
	}
}

func TestTheBootListingNeverEncrypts(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.svc = f.service("restarted")
	// An upload encrypts into a temp file in the Backup directory before its PUT;
	// a Put that blocks would show one. No Put may be reached and no temp file made.
	f.s3.PutHook = func(context.Context, string) error {
		t.Error("the boot run reached a PUT")
		return nil
	}
	f.offsite().ListPass(context.Background())
	for _, name := range f.files() {
		if len(name) >= len(TempPrefix) && name[:len(TempPrefix)] == TempPrefix {
			t.Errorf("the boot run made a temp file: %s", name)
		}
	}
}

// A failed listing at boot is a failed run, as at any tick.
func TestAFailedBootListingIsAFailedRun(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.svc = f.service("restarted")
	f.s3.FailList = &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryCannotConnect}

	f.offsite().ListPass(context.Background())

	if st := f.offsite().Status(f.hid); st.State != OffsiteFailing {
		t.Errorf("status after a failed boot listing = %+v, want failing", st)
	}
	if len(f.puts()) != 0 {
		t.Errorf("uploaded %v", f.puts())
	}
}

// A press that is waiting for its run is not answered by the boot listing, which
// uploads nothing: the first run that can upload answers it, and numbers above it.
func TestAPressIsNotAnsweredByTheBootListingButByTheNextFullRun(t *testing.T) {
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	f.svc = f.service("restarted")
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	fresh, created := f.take(f.hid) // a press, before any full run of this process
	if !created {
		t.Fatal("no Backup written")
	}

	f.offsite().ListPass(context.Background())
	if l := f.live(); !l.Pending || l.Button != nil {
		t.Fatalf("after the boot listing the press is %+v, want still pending and unanswered", l)
	}
	if len(f.puts()) != 1 {
		t.Fatalf("the boot listing uploaded: %v", f.puts())
	}

	f.pass()
	l := f.live()
	if l.Pending || l.Button == nil || l.Button.Result != ButtonUploadedFresh {
		t.Errorf("after the full run the press is %+v, want answered uploaded_fresh", l)
	}
	if st := f.offsite().Status(f.hid); !st.Holds(fresh) {
		t.Error("the fresh Backup was not uploaded by the full run")
	}
}

// Run lists at boot and then waits: the upload comes only with a kick, as the
// scheduler's pass makes at its minute.
func TestTheUploaderListsAtBootAndUploadsOnlyOnAKick(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.svc = f.service("restarted")

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); f.offsite().Run(ctx) }()
	defer func() {
		stop()
		<-done
	}()

	waitFor := func(what string, ok func() bool) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for !ok() {
			if time.Now().After(deadline) {
				t.Fatalf("never saw %s", what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitFor("the boot listing", func() bool { return f.lists() > 0 && !f.live().Running })
	time.Sleep(100 * time.Millisecond)
	if got := f.puts(); len(got) != 0 {
		t.Fatalf("the uploader put %v at boot", got)
	}

	f.offsite().KickAll()
	waitFor("the upload after a kick", func() bool { return len(f.puts()) == 1 })
	waitFor("the status after the upload", func() bool { return f.offsite().Status(f.hid).Holds(made[0]) })
}
