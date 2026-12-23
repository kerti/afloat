package backup

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// Scheduler is the one background job Afloat has (ADR 0007, G5): it ticks
// hourly, with one pass at boot, and for each Household in turn writes a
// scheduled Backup when there is one to write. It runs inside `afloat serve`,
// one process per database file, on the injected clock: it is handed a tick and
// the Service holds Now, and a test steps both. Rollover stays lazy; this job is
// for Backups only.
type Scheduler struct {
	svc  *Service
	tick <-chan time.Time
}

// NewScheduler is the scheduler over svc, running a pass for every receive from
// tick (an hourly time.Ticker's channel in `serve`, a test's own channel in a
// test). The value received is not read: the Service's clock is the time.
func NewScheduler(svc *Service, tick <-chan time.Time) *Scheduler {
	return &Scheduler{svc: svc, tick: tick}
}

// Run does one pass at boot, then one for each tick, until ctx is done, and returns only when
// the pass in progress has finished: serve waits for it, so the database is not
// closed under a Backup being read.
func (s *Scheduler) Run(ctx context.Context) {
	s.Pass(ctx)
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
