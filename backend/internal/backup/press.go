package backup

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/google/uuid"
)

// Take a Backup now (ADR 0007): the request asks the scheduler's goroutine to
// visit its Household and waits for how that visit ended. Only that goroutine
// writes scheduled and manual Backups.

// ErrSchedulerStopped is a press no scheduler can serve: none was started, or
// the server is past its shutdown drain.
var ErrSchedulerStopped = errors.New("backup: the scheduler is not running")

var errPressPanicked = errors.New("backup: the visit panicked")

// pressVisit is one asked-for visit of one Household, shared by every press that
// joined it before it started. The result is set before done is closed and is
// only read after.
type pressVisit struct {
	household uuid.UUID
	done      chan struct{}

	entry   Entry
	created bool
	// offsite is read once, by the visit, so that the presses sharing it are told
	// the same of where the Backup lives.
	offsite OffsiteStatus
	err     error
}

// presses is the queue between the requests and the scheduler's goroutine. mu is
// a leaf: nothing else is locked while it is held, and a waiting press holds no
// lock at all.
type presses struct {
	mu      sync.Mutex
	serving bool
	// queue is the visits asked for and not begun, oldest first, at most one for
	// a Household.
	queue []*pressVisit
	wake  chan struct{}
}

func newPresses() *presses { return &presses{wake: make(chan struct{}, 1)} }

func (p *presses) open() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.serving = true
}

// close refuses every later press. What is queued is still to be served.
func (p *presses) close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.serving = false
}

// ask joins the Household's queued visit, or queues one.
func (p *presses) ask(householdID uuid.UUID) (*pressVisit, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.serving {
		return nil, ErrSchedulerStopped
	}
	if i := slices.IndexFunc(p.queue, func(v *pressVisit) bool { return v.household == householdID }); i >= 0 {
		return p.queue[i], nil
	}
	v := &pressVisit{household: householdID, done: make(chan struct{})}
	p.queue = append(p.queue, v)
	p.nudge()
	return v, nil
}

// nudge makes the scheduler look at the queue.
func (p *presses) nudge() {
	select {
	case p.wake <- struct{}{}:
	default: // one is already waiting, and it will see the whole queue
	}
}

// queued is the visits asked for and not begun, oldest first. Only the scheduler's
// goroutine takes one off the queue, so each is still there when it begins it.
func (p *presses) queued() []*pressVisit {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.queue)
}

// begin takes v off the queue: from here a press of its Household queues another.
func (p *presses) begin(v *pressVisit) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = slices.DeleteFunc(p.queue, func(q *pressVisit) bool { return q == v })
}

// press asks for a visit of the Household and waits for how it ended. ctx ends
// only the wait: a visit asked for runs, whoever is still waiting for it.
func (s *Service) press(ctx context.Context, householdID uuid.UUID) (*pressVisit, error) {
	v, err := s.presses.ask(householdID)
	if err != nil {
		return nil, err
	}
	if s.afterAsk != nil {
		s.afterAsk()
	}
	select {
	case <-v.done:
		return v, v.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Take is Take a Backup now (ADR 0007, D5): a manual Backup, unless the
// Household's rows are those of the newest Backup that is not pre-restore (N1),
// in which case nothing is written and that Backup is the answer (O6).
// created says which. The scheduler's goroutine does the work; this waits.
func (s *Service) Take(ctx context.Context, householdID uuid.UUID) (entry Entry, created bool, err error) {
	v, err := s.press(ctx, householdID)
	if err != nil {
		return Entry{}, false, err
	}
	return v.entry, v.created, nil
}
