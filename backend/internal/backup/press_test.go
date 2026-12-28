package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Take a Backup now is served by the scheduler's goroutine (#417): the request
// asks it and waits for how that visit ended.

// safety bounds a wait that a correct run never reaches.
const safety = 10 * time.Second

func receive[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(safety):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

// heldReads stops a visit once it has read a Household's rows and let go of the
// connection, before it writes anything: the test learns which Household it is
// and lets it go on. It can panic in a Household's read instead.
type heldReads struct {
	Beginner
	holding atomic.Bool
	reached chan uuid.UUID
	release chan struct{}
	panics  atomic.Pointer[uuid.UUID]
	over    chan struct{}
}

func (h *heldReads) BeginRead(ctx context.Context) (txguard.Tx, error) {
	tx, err := h.Beginner.BeginRead(ctx)
	if err != nil {
		return nil, err
	}
	return &heldTx{Tx: tx, h: h}, nil
}

type heldTx struct {
	txguard.Tx
	h   *heldReads
	hid uuid.UUID
}

func (t *heldTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, testutil.Marker("BackupHousehold")) {
		hid, _ := args[0].(uuid.UUID)
		// Before t.hid is set, so the Rollback the panic unwinds through is not held.
		if p := t.h.panics.Load(); p != nil && *p == hid {
			panic("a read that panics")
		}
		t.hid = hid
	}
	return t.Tx.QueryRowContext(ctx, query, args...)
}

func (t *heldTx) Rollback() error {
	err := t.Tx.Rollback()
	if t.hid != uuid.Nil && t.h.holding.Load() {
		select {
		case t.h.reached <- t.hid:
		case <-t.h.over:
			return err
		}
		select {
		case <-t.h.release:
		case <-t.h.over:
		}
	}
	return err
}

// pressFixture is a fixture with its scheduler running.
type pressFixture struct {
	*fixture
	reads *heldReads
	// asked has one value for every press that armed or joined a visit.
	asked chan struct{}
	tick  chan time.Time
	// sigterm ends the hourly passes, drain ends the scheduler.
	sigterm context.CancelFunc
	drain   func()
	done    <-chan struct{}
}

func newPressFixture(t *testing.T) *pressFixture {
	t.Helper()
	f := newFixture(t)
	reads := &heldReads{
		Beginner: f.svc.tx, reached: make(chan uuid.UUID), release: make(chan struct{}), over: make(chan struct{}),
	}
	reads.holding.Store(true)
	f.svc.tx = reads
	p := &pressFixture{fixture: f, reads: reads, asked: make(chan struct{}, 64), tick: make(chan time.Time, 1)}
	f.svc.afterAsk = func() { p.asked <- struct{}{} }

	ctx, cancel := context.WithCancel(context.Background())
	drained := make(chan struct{})
	p.sigterm, p.drain = cancel, sync.OnceFunc(func() { close(drained) })
	p.done = NewScheduler(f.svc, p.tick).Start(ctx, drained)
	t.Cleanup(func() {
		close(reads.over)
		p.stop()
	})
	return p
}

// stop ends the scheduler and joins it: what was asked for has been served.
func (p *pressFixture) stop() {
	p.t.Helper()
	p.sigterm()
	p.drain()
	select {
	case <-p.done:
	case <-time.After(safety):
		p.t.Error("the scheduler did not stop")
	}
}

// ticks sends one tick, which the channel holds until the scheduler takes it.
func (p *pressFixture) ticks() {
	p.t.Helper()
	select {
	case p.tick <- p.clock.Now():
	case <-time.After(safety):
		p.t.Error("the scheduler does not take its ticks")
	}
}

// aPass returns once a whole pass has run: the channel holds one tick, so the
// second is accepted when the first is taken, and the third when its pass is over.
func (p *pressFixture) aPass() {
	p.t.Helper()
	for range 3 {
		p.ticks()
	}
}

// reach waits for the next visit to have read its Household.
func (p *pressFixture) reach(want uuid.UUID) {
	p.t.Helper()
	if got := receive(p.t, "a visit to read "+want.String(), p.reads.reached); got != want {
		p.t.Fatalf("the scheduler is visiting %s, want %s", got, want)
	}
}

func (p *pressFixture) goOn() {
	p.t.Helper()
	select {
	case p.reads.release <- struct{}{}:
	case <-time.After(safety):
		p.t.Fatal("no visit is held")
	}
}

type pressAnswer struct {
	entry   Entry
	created bool
	err     error
}

// press is Take as a request makes it, returning once the press is queued.
func (p *pressFixture) press(ctx context.Context, hid uuid.UUID) <-chan pressAnswer {
	p.t.Helper()
	out := make(chan pressAnswer, 1)
	go func() {
		e, created, err := p.svc.Take(ctx, hid)
		out <- pressAnswer{e, created, err}
	}()
	receive(p.t, "the press to be queued", p.asked)
	return out
}

// post is POST /backups for a Member of hid, returning once the press is queued.
// Its answer is the Go type, which names the status, and the name or the code.
func (p *pressFixture) post(ctx context.Context, hid uuid.UUID) <-chan string {
	p.t.Helper()
	out := make(chan string, 1)
	go func() { out <- takeAnswer(ctx, p.svc, hid) }()
	receive(p.t, "the press to be queued", p.asked)
	return out
}

func takeAnswer(ctx context.Context, svc *Service, hid uuid.UUID) string {
	h := NewHandlers(svc, fakeVerifier{}, noRenewal{})
	resp, err := h.TakeBackup(auth.WithUser(ctx, db.User{HouseholdID: hid}), api.TakeBackupRequestObject{})
	if err != nil {
		return err.Error()
	}
	switch r := resp.(type) {
	case api.TakeBackup201JSONResponse:
		return "201 " + r.Name
	case api.TakeBackup200JSONResponse:
		return "200 " + r.Name
	case api.TakeBackup500JSONResponse:
		return "500 " + string(r.Code)
	}
	return fmt.Sprintf("%T", resp)
}

// household is one more Household with something to back up.
func (p *pressFixture) household(name string) uuid.UUID {
	p.t.Helper()
	hid := p.tdb.CreateHousehold(p.t, name)
	p.tdb.CreatePocket(p.t, hid, "Cash")
	return hid
}

// busy keeps the scheduler inside a visit of another Household until goOn, so
// that presses made meanwhile have not started.
func (p *pressFixture) busy() <-chan pressAnswer {
	p.t.Helper()
	other := p.household("Busy")
	out := p.press(context.Background(), other)
	p.reach(other)
	return out
}

func (p *pressFixture) manualNames(hid uuid.UUID) []string {
	p.t.Helper()
	var names []string
	for _, e := range p.backups(hid) {
		if e.Name.Kind == KindManual {
			names = append(names, e.FileName())
		}
	}
	return names
}

func TestPressesBeforeTheVisitStartsShareOneBackup(t *testing.T) {
	p := newPressFixture(t)
	p.saveOffsite(p.goodSave())
	busy := p.busy()
	first := p.post(context.Background(), p.hid)
	second := p.post(context.Background(), p.hid)

	p.goOn()
	receive(t, "the other press", busy)
	p.reach(p.hid)
	p.goOn()

	a, b := receive(t, "the first press", first), receive(t, "the second press", second)
	names := p.manualNames(p.hid)
	if len(names) != 1 {
		t.Fatalf("%d manual Backups, want 1: %v", len(names), names)
	}
	if want := "201 " + names[0]; a != want || b != want {
		t.Fatalf("answers = %q and %q, want both %q", a, b, want)
	}
	if !p.offsite().Live(p.hid).Pending {
		t.Error("the press is not recorded by the time it is answered")
	}
	p.pass()
	p.wantButton(ButtonUploadedFresh, "")
}

func TestPressesOfAnUnchangedHouseholdShareANothingNew(t *testing.T) {
	p := newPressFixture(t)
	p.reads.holding.Store(false)
	entry, _ := p.take(p.hid)
	p.reads.holding.Store(true)
	busy := p.busy()
	first := p.post(context.Background(), p.hid)
	second := p.post(context.Background(), p.hid)

	p.goOn()
	receive(t, "the other press", busy)
	p.reach(p.hid)
	p.goOn()

	want := "200 " + entry.FileName()
	if a, b := receive(t, "the first press", first), receive(t, "the second press", second); a != want || b != want {
		t.Fatalf("answers = %q and %q, want both %q", a, b, want)
	}
}

func TestAPressAfterTheVisitStartedGetsItsOwnAnswer(t *testing.T) {
	for name, changed := range map[string]bool{"nothing changed": false, "something changed": true} {
		t.Run(name, func(t *testing.T) {
			p := newPressFixture(t)
			first := p.post(context.Background(), p.hid)
			p.reach(p.hid)
			// The running visit has its rows: what changes now is not in them.
			if changed {
				p.change(p.hid)
				p.clock.Advance(time.Minute)
			}
			second := p.post(context.Background(), p.hid)
			p.goOn()
			a := receive(t, "the first press", first)
			p.reach(p.hid)
			p.goOn()
			b := receive(t, "the second press", second)

			status, firstName, _ := strings.Cut(a, " ")
			if status != "201" {
				t.Fatalf("the first press = %q, want a 201", a)
			}
			if !changed {
				if want := "200 " + firstName; b != want {
					t.Fatalf("the second press = %q, want %q", b, want)
				}
				return
			}
			status, secondName, _ := strings.Cut(b, " ")
			if status != "201" || secondName == firstName {
				t.Fatalf("the second press = %q after %q, want a Backup of its own", b, a)
			}
		})
	}
}

func TestAClientThatLeavesStillGetsItsBackupWrittenAndUploaded(t *testing.T) {
	// written is what every case ends with: the Backup on the volume, and at the
	// destination after the upload the press asked for.
	written := func(p *pressFixture) {
		p.t.Helper()
		p.stop()
		entries := p.backups(p.hid)
		if len(entries) != 1 || entries[0].Name.Kind != KindManual {
			p.t.Fatalf("Backups = %v, want one manual one", p.files())
		}
		p.pass()
		p.wantButton(ButtonUploadedFresh, "")
		if len(p.puts()) != 1 {
			p.t.Errorf("puts = %v, want the Backup", p.puts())
		}
	}
	left := func(p *pressFixture, got <-chan pressAnswer) {
		p.t.Helper()
		if a := receive(p.t, "the client that left", got); !errors.Is(a.err, context.Canceled) {
			p.t.Fatalf("the client that left got %+v, want its own context's end", a)
		}
	}

	t.Run("before the visit starts", func(t *testing.T) {
		p := newPressFixture(t)
		p.saveOffsite(p.goodSave())
		busy := p.busy()
		ctx, leave := context.WithCancel(context.Background())
		got := p.press(ctx, p.hid)
		leave()
		left(p, got) // while the scheduler is still busy
		p.goOn()
		receive(t, "the other press", busy)
		p.reach(p.hid)
		p.goOn()
		written(p)
	})
	t.Run("after the visit starts", func(t *testing.T) {
		p := newPressFixture(t)
		p.saveOffsite(p.goodSave())
		ctx, leave := context.WithCancel(context.Background())
		got := p.press(ctx, p.hid)
		p.reach(p.hid)
		leave()
		left(p, got) // while the visit is still running
		p.goOn()
		written(p)
	})
	t.Run("the request's deadline had passed", func(t *testing.T) {
		p := newPressFixture(t)
		p.saveOffsite(p.goodSave())
		ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
		defer cancel()
		got := p.post(ctx, p.hid)
		// The wait ends as any handler's does past its deadline.
		if a := receive(t, "the answer", got); a != "500 INTERNAL" {
			t.Fatalf("answer = %q, want 500 INTERNAL", a)
		}
		p.reach(p.hid)
		p.goOn()
		written(p)
	})
}

// A press waits for the Household being visited and no longer, and presses that
// keep coming do not stop the pass.
func TestAPressDuringAPassIsServedBeforeTheNextHousehold(t *testing.T) {
	p := newPressFixture(t)
	second, third := p.household("Second"), p.household("Third")

	p.ticks()
	p.reach(p.hid)
	a := p.press(context.Background(), third)
	p.goOn()

	p.reach(third) // the press, before the pass goes on to the second
	b := p.press(context.Background(), third)
	p.goOn()
	if got := receive(t, "the first press", a); got.err != nil || !got.created {
		t.Fatalf("the first press = %+v, want a new Backup", got)
	}

	p.reach(second) // the pass, although a press is waiting
	p.goOn()
	p.reach(third) // that press
	p.goOn()
	if got := receive(t, "the second press", b); got.err != nil || got.created {
		t.Fatalf("the second press = %+v, want nothing new", got)
	}
	p.reach(third) // and the pass's own visit
	p.goOn()
	p.stop()

	for _, hid := range []uuid.UUID{p.hid, second} {
		if got := p.backups(hid); len(got) != 1 || got[0].Name.Kind != KindScheduled {
			t.Errorf("Household %s: %v, want the pass's scheduled Backup", hid, got)
		}
	}
	if got := p.backups(third); len(got) != 1 || got[0].Name.Kind != KindManual {
		t.Errorf("the pressed Household: %v, want the press's manual Backup", got)
	}
}

// A Restore holds its Household's lock for its whole run. A press or a pass that
// meets it leaves that Household for later and serves the others.
func TestARunningRestoreHoldsUpNoOtherHousehold(t *testing.T) {
	t.Run("a press", func(t *testing.T) {
		p := newPressFixture(t)
		p.reads.holding.Store(false)
		other := p.household("Other")
		restored := p.svc.lock(p.hid)
		first := p.press(context.Background(), p.hid)
		theirs := p.press(context.Background(), other)
		if a := receive(t, "the other Household's press", theirs); a.err != nil || !a.created {
			t.Fatalf("the other Household's press = %+v, want a new Backup", a)
		}
		// Not begun, so a second one still shares it.
		second := p.press(context.Background(), p.hid)
		select {
		case a := <-first:
			t.Fatalf("the press was answered during the Restore: %+v", a)
		default:
		}
		if n := len(p.backups(p.hid)); n != 0 {
			t.Fatalf("%d Backups were written during the Restore", n)
		}

		restored()
		a, b := receive(t, "the press", first), receive(t, "the one that joined it", second)
		if a.err != nil || !a.created || b != a {
			t.Errorf("after the Restore = %+v and %+v, want one new Backup for both", a, b)
		}
	})
	t.Run("a pass", func(t *testing.T) {
		p := newPressFixture(t)
		p.reads.holding.Store(false)
		other := p.household("Other")
		restored := p.svc.lock(p.hid)
		p.aPass()
		if n := len(p.backups(other)); n != 1 {
			t.Errorf("%d Backups of the other Household, want the pass's", n)
		}
		if n := len(p.backups(p.hid)); n != 0 {
			t.Errorf("%d Backups of the Household being restored", n)
		}
		restored()
		p.aPass()
		if n := len(p.backups(p.hid)); n != 1 {
			t.Errorf("%d Backups after the Restore, want the next pass's", n)
		}
	})
	t.Run("the end of the drain waits for it", func(t *testing.T) {
		// Rounds: the scheduler may take the drain's end or a queued press's signal
		// first.
		for round := range 8 {
			t.Run(fmt.Sprint(round), func(t *testing.T) {
				p := newPressFixture(t)
				other := p.household("Other")
				restored := p.svc.lock(p.hid)
				busy := p.busy()
				got := p.press(context.Background(), p.hid)
				theirs := p.press(context.Background(), other) // behind it in the queue
				p.reads.holding.Store(false)
				p.sigterm()
				p.drain()
				p.goOn()
				receive(t, "the running press", busy)
				if a := receive(t, "the other Household's press", theirs); a.err != nil || !a.created {
					t.Errorf("the other Household's press = %+v, want a new Backup before the wait", a)
				}
				select {
				case <-p.done:
					t.Fatal("the scheduler ended with a press still queued")
				case <-time.After(100 * time.Millisecond):
				}
				restored()
				if a := receive(t, "the press", got); a.err != nil || !a.created {
					t.Errorf("the press = %+v, want a new Backup", a)
				}
				receive(t, "the scheduler to end", p.done)
			})
		}
	})
}

func TestAPressNeverVisitsAnotherHousehold(t *testing.T) {
	p := newPressFixture(t)
	other := p.household("Other")

	got := p.press(context.Background(), p.hid)
	p.reach(p.hid)
	p.goOn()
	receive(t, "the press", got)
	p.stop() // a visit of the other would be held, and the scheduler would not stop

	if n := len(p.backups(other)); n != 0 {
		t.Errorf("%d Backups of a Household nobody pressed for", n)
	}
}

func TestTwoHouseholdsPressingAtOnceEachGetTheirOwnAnswer(t *testing.T) {
	p := newPressFixture(t)
	other := p.household("Other")
	busy := p.busy()
	mine := p.press(context.Background(), p.hid)
	theirs := p.press(context.Background(), other)

	p.goOn()
	receive(t, "the other press", busy)
	p.reach(p.hid)
	p.goOn()
	p.reach(other)
	p.goOn()

	for hid, ch := range map[uuid.UUID]<-chan pressAnswer{p.hid: mine, other: theirs} {
		a := receive(t, "a press", ch)
		if a.err != nil || !a.created || a.entry.Name.HouseholdID != hid {
			t.Errorf("Household %s was answered %+v", hid, a)
		}
	}
}

func TestAPanickingPressAnswersItsWaitersAndTheSchedulerLivesOn(t *testing.T) {
	p := newPressFixture(t)
	other := p.household("Other")
	busy := p.busy()
	first := p.post(context.Background(), p.hid)
	second := p.press(context.Background(), p.hid)
	p.reads.panics.Store(&p.hid)
	p.goOn()
	receive(t, "the other press", busy)

	if a := receive(t, "the first waiter", first); a != "500 INTERNAL" {
		t.Errorf("answer = %q, want 500 INTERNAL", a)
	}
	if a := receive(t, "the second waiter", second); a.err == nil {
		t.Errorf("the second waiter got %+v, want an error", a)
	}

	p.reads.panics.Store(nil)
	p.reads.holding.Store(false)
	if a := receive(t, "a press after the panic", p.press(context.Background(), other)); a.err != nil {
		t.Errorf("a press after the panic: %v", a.err)
	}
	// And the lock of the Household whose visit panicked was let go.
	if a := receive(t, "the same Household again", p.press(context.Background(), p.hid)); a.err != nil || !a.created {
		t.Errorf("the same Household after the panic = %+v", a)
	}
}

// answersAtOnce is a press that no scheduler can serve.
func answersAtOnce(t *testing.T, svc *Service, hid uuid.UUID) {
	t.Helper()
	out := make(chan error, 1)
	go func() {
		_, _, err := svc.Take(context.Background(), hid)
		out <- err
	}()
	if err := receive(t, "a press nothing can serve", out); !errors.Is(err, ErrSchedulerStopped) {
		t.Errorf("Take = %v, want ErrSchedulerStopped", err)
	}
	// Nothing is wrong with the volume.
	got := make(chan string, 1)
	go func() { got <- takeAnswer(context.Background(), svc, hid) }()
	if a := receive(t, "the request", got); a != "500 INTERNAL" {
		t.Errorf("answer = %q, want 500 INTERNAL", a)
	}
}

func TestAPressWithNoSchedulerAnswersAtOnce(t *testing.T) {
	t.Run("never started", func(t *testing.T) {
		f := newFixture(t)
		NewScheduler(f.svc, nil) // built and not started
		answersAtOnce(t, f.svc, f.hid)
		if n := len(f.files()); n != 0 {
			t.Errorf("%d files", n)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		p := newPressFixture(t)
		p.stop()
		answersAtOnce(t, p.svc, p.hid)
		if n := len(p.files()); n != 0 {
			t.Errorf("%d files", n)
		}
	})
}

// serve cancels the scheduler's context on SIGTERM and then drains the requests:
// the passes stop, the presses do not.
func TestAPressDuringTheShutdownDrainIsStillServed(t *testing.T) {
	t.Run("asked for during the drain", func(t *testing.T) {
		p := newPressFixture(t)
		other := p.household("Other")
		p.sigterm()
		p.ticks()
		got := p.post(context.Background(), p.hid)
		p.reach(p.hid)
		p.goOn()
		if a := receive(t, "the press", got); !strings.HasPrefix(a, "201 ") {
			t.Fatalf("answer = %q, want a 201", a)
		}
		p.stop()
		if n := len(p.backups(other)); n != 0 {
			t.Errorf("a pass ran after SIGTERM: %d Backups", n)
		}
	})
	t.Run("still queued when the drain ends", func(t *testing.T) {
		// Rounds: the drain's end and the queued press's signal are ready at once,
		// and the scheduler may take either first.
		for round := range 12 {
			t.Run(fmt.Sprint(round), func(t *testing.T) {
				p := newPressFixture(t)
				busy := p.busy()
				got := p.press(context.Background(), p.hid)
				p.sigterm()
				p.drain()
				p.goOn()
				p.reach(p.hid)
				p.goOn()
				if a := receive(t, "the running press", busy); a.err != nil {
					t.Errorf("the running press: %v", a.err)
				}
				if a := receive(t, "the queued press", got); a.err != nil || !a.created {
					t.Errorf("the queued press = %+v", a)
				}
				receive(t, "the scheduler to end", p.done)
				answersAtOnce(t, p.svc, p.hid)
			})
		}
	})
	t.Run("asked for during a pass that SIGTERM ends", func(t *testing.T) {
		p := newPressFixture(t)
		second, third := p.household("Second"), p.household("Third")
		p.ticks()
		p.reach(p.hid)
		got := p.press(context.Background(), third)
		p.sigterm()
		p.goOn()
		p.reach(third)
		p.goOn()
		if a := receive(t, "the press", got); a.err != nil || !a.created {
			t.Errorf("the press = %+v", a)
		}
		p.stop()
		if n := len(p.backups(second)); n != 0 {
			t.Errorf("the pass went on after SIGTERM: %d Backups", n)
		}
	})
}

// Presses and a pass at once write one file: one goroutine writes both.
func TestPressesRacingAPassWriteOneFile(t *testing.T) {
	for round := range 8 {
		t.Run(fmt.Sprint(round), func(t *testing.T) {
			p := newPressFixture(t)
			p.reads.holding.Store(false)
			p.svc.afterAsk = nil // replaced before anything asks
			p.change(p.hid)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range 6 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					if i == 0 {
						p.ticks()
						return
					}
					if _, _, err := p.svc.Take(context.Background(), p.hid); err != nil {
						t.Errorf("Take: %v", err)
					}
				}()
			}
			close(start)
			wg.Wait()
			p.aPass()
			p.stop()
			if n := len(p.backups(p.hid)); n != 1 {
				t.Fatalf("%d Backups after a race, want exactly one: %v", n, p.files())
			}
		})
	}
}
