package backup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// Scheduler is the one background job Afloat has (ADR 0007, G5): it ticks at
// AFLOAT_SCHEDULE_MINUTE of every hour, aligned to the clock and not to boot,
// and for each Household in turn writes a scheduled Backup when there is one to
// write. There is no pass at boot: the first is the first aligned tick (ADR 0009,
// M24). It runs inside `afloat serve`, one process per database file, on the
// injected clock: it is handed a tick and the Service holds Now, and a test
// steps both. Rollover stays lazy; this job is for Backups only.
type Scheduler struct {
	svc  *Service
	tick <-chan time.Time
}

// NewScheduler is the scheduler over svc, running a pass for every receive from
// tick (Ticks' channel in `serve`, a test's own channel in a test). The value
// received is not read: the Service's clock is the time.
func NewScheduler(svc *Service, tick <-chan time.Time) *Scheduler {
	return &Scheduler{svc: svc, tick: tick}
}

// Run does one pass for each tick until ctx is done, and returns only when the
// pass in progress has finished: serve waits for it, so the database is not
// closed under a Backup being read.
func (s *Scheduler) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, open := <-s.tick:
			if !open {
				return
			}
			s.Pass(ctx)
		}
	}
}

// Pass visits every Household once. A Household that fails is logged and the
// rest are still visited: one broken Household must not stop the others'
// Backups. A panic is the same, because a panic in this goroutine would end the
// process, and every request with it.
func (s *Scheduler) Pass(ctx context.Context) {
	// The uploader looks at every Household that has off-site settings: a
	// Backup written just now goes up, and a run that failed is retried on this
	// tick (ADR 0007). It needs no database, so a tick whose household list
	// failed still asks, and it never waits for the answer.
	defer s.svc.offsite.KickAll()
	// And the mailer, in a goroutine of its own: who is due is decided there,
	// after this pass has written its Backups (ADR 0009).
	defer s.svc.KickMail()
	ids, err := s.svc.HouseholdIDs(ctx)
	if err != nil {
		slog.Error("backup: list households", sqlite.ErrAttr(err))
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		s.visit(ctx, id)
	}
}

func (s *Scheduler) visit(ctx context.Context, id uuid.UUID) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("backup: scheduled Backup panicked", "household_id", id, "panic", r)
		}
	}()
	entry, wrote, err := s.svc.Scheduled(ctx, id)
	var tooLarge *TooLargeError
	switch {
	case errors.As(err, &tooLarge):
		// The Household outgrew a cap: it stays so until someone acts, so it is
		// a warning each hour, not an error page in the logs.
		slog.Warn("backup: scheduled Backup skipped, too large", "household_id", id, sqlite.ErrAttr(err))
	case err != nil:
		// Never a row, an amount or a name in the log: the Household and the error.
		slog.Error("backup: scheduled Backup failed", "household_id", id, sqlite.ErrAttr(err))
	case wrote:
		slog.Info("backup: scheduled Backup written", "household_id", id, "bytes", entry.Size)
	}
}

// WindowTolerance is what every window of the scheduler is short by: a scheduled
// Backup is due once the newest is ScheduledWindow less this old, so the time of
// day does not creep an hour later when a pass reaches a Household a moment
// sooner than the day before (ADR 0009, M24). The mail windows and the off-site
// alert's 24 hours take it too.
const WindowTolerance = 5 * time.Minute

// NextPassAfter is the first instant strictly after now that is minute past an
// hour in UTC. Exactly on the minute is the next hour, so a tick source that asks
// again at the instant it just sent never gets the same one back.
func NextPassAfter(now time.Time, minute int) time.Time {
	hour := now.UTC().Truncate(time.Hour)
	next := hour.Add(time.Duration(minute) * time.Minute)
	if !next.After(now) {
		next = next.Add(time.Hour)
	}
	return next
}

// Ticks is the tick source `serve` hands the Scheduler: the aligned instant, sent
// at that instant on the application's clock, once for every hour at minute. It
// stops with ctx. A tick the Scheduler has not taken within a minute (a pass
// still running) is dropped, so no pass runs late and off its minute.
func Ticks(ctx context.Context, minute int, now func() time.Time) <-chan time.Time {
	return ticks(ctx, minute, now, sleep, time.Minute)
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func ticks(ctx context.Context, minute int, now func() time.Time, wait func(context.Context, time.Duration) bool, takeWithin time.Duration) <-chan time.Time {
	out := make(chan time.Time)
	go func() {
		var last time.Time
		for {
			// From the last send when the clock is a hair behind it, so a timer that
			// fires before the wall clock reaches its instant cannot send it twice;
			// a clock stepped back further than that is believed, so the step does
			// not hold the next pass back by its own size.
			from := now()
			if last.After(from) && last.Sub(from) < time.Minute {
				from = last
			}
			next := NextPassAfter(from, minute)
			if !wait(ctx, next.Sub(now())) {
				return
			}
			drop := time.NewTimer(takeWithin)
			select {
			case out <- next:
				last = next
			case <-drop.C:
			case <-ctx.Done():
				drop.Stop()
				return
			}
			drop.Stop()
		}
	}()
	return out
}
