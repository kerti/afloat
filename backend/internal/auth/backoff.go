package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// The login backoff's arithmetic (BOOTSTRAP.md §5.1), in Go since ADR 0006: it
// was SQL (interval, pow, log, ceil, extract(epoch ...)) and it does not port.
// contract/testdata/login_backoff.json is its oracle and the suite reads it.

// nextFailure is the count and the window end a key has after one more failure
// at now.
//
// prev is the key's stored row, or nil for its first failure. A row is stale
// when its backoff ended more than retention ago, or, for a row with no
// backoff_until, it was last touched that long ago: its count is forgotten
// (BOOTSTRAP.md §5.1.1, #110), so the failure is failure 1 again with the
// curve's first window. Otherwise the count goes up by one and the window is
// first * 2^n, n being the count BEFORE this failure, never longer than max.
// Backoff, never a hard lockout.
func nextFailure(prev *db.LoginAttempt, now time.Time, first, maxBackoff, retention time.Duration) (count int32, until time.Time) {
	n := int32(0)
	count = 1
	if prev != nil {
		basis := prev.UpdatedAt.Time
		if prev.BackoffUntil.Valid {
			basis = prev.BackoffUntil.Time
		}
		if !basis.Before(now.Add(-retention)) {
			n = prev.FailureCount
			// failure_count is an integer column: at its ceiling it stays there
			// rather than failing the write and leaving the key unthrottled.
			count = prev.FailureCount
			if count < math.MaxInt32 {
				count++
			}
		}
	}
	return count, now.Add(backoffWindow(n, first, maxBackoff))
}

// backoffWindow is first doubled n times, held at maxBackoff. The doubling stops
// the moment it reaches the cap, however large n is: unclamped, the doubling
// overflowed at failure 45 at 1s (the version that did this in SQL overflowed
// PostgreSQL's interval there), the write failed, the row stopped updating and
// its key was never throttled again; a duration overflows past 2^63 ns, so it is
// capped before it can.
func backoffWindow(n int32, first, maxBackoff time.Duration) time.Duration {
	window := min(first, maxBackoff)
	for i := int32(0); i < n && window < maxBackoff; i++ {
		if window > maxBackoff/2 {
			return maxBackoff
		}
		window *= 2
	}
	return min(window, maxBackoff)
}

// recordLoginFailure records one failure on a key at now: reads the row, works
// out the next count and window (nextFailure) and writes them, in one write
// transaction.
//
// Serialised write transactions are what make concurrent failures on one key
// count N: the one connection runs them one after the other (BEGIN IMMEDIATE
// orders them against a second process), so each reads the count the one before
// it wrote, where a bare read-modify-write would let them all read N and all
// write N+1.
// A key with no row is its first failure, an INSERT, and nothing can have
// written the key between that read and this insert, so a conflict is a bug and
// answers 500 (docs/adr/go/0006).
func (h *Handlers) recordLoginFailure(ctx context.Context, key string, now time.Time) error {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	ctx = txguard.Mark(ctx)
	// A no-op after Commit. Every other return rolls back.
	defer func() { _ = tx.Rollback() }()
	q := db.New(tx)

	retention := loginRetentionMultiple * h.maxBackoff
	at := sqlite.NewInstant(now)
	prev, err := q.GetLoginAttempt(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		_, until := nextFailure(nil, now, h.firstBackoff, h.maxBackoff, retention)
		if err := q.InsertLoginAttempt(ctx, db.InsertLoginAttemptParams{
			Key:          key,
			BackoffUntil: sqlite.NewInstant(until),
			Now:          at,
		}); err != nil {
			return fmt.Errorf("insert: %w", err)
		}
		return commit(tx)
	}
	if err != nil {
		return fmt.Errorf("read: %w", err)
	}

	count, until := nextFailure(&prev, now, h.firstBackoff, h.maxBackoff, retention)
	if err := q.UpdateLoginAttempt(ctx, db.UpdateLoginAttemptParams{
		Key:          key,
		FailureCount: count,
		BackoffUntil: sqlite.NewInstant(until),
		Now:          at,
	}); err != nil {
		return fmt.Errorf("update: %w", err)
	}
	return commit(tx)
}

func commit(tx txguard.Tx) error {
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
