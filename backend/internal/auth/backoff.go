package auth

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kerti/afloat/backend/internal/db"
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
// the moment it reaches the cap, however large n is: unclamped, the product
// overflowed Postgres's interval at failure 45 at 1s, the statement failed, the
// row stopped updating and its key was never throttled again; a duration
// overflows the same way past 2^63 ns, so it is capped before it can.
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

// backoffLockAttempts bounds recordLoginFailure's retries. A retry happens only
// when the row it lost an insert race to is deleted again (by a sweep) before
// it can be locked, which twice in a row is not a thing a bounded sweep does.
const backoffLockAttempts = 3

// recordLoginFailure records one failure on a key at now: reads the row, works
// out the next count and window (nextFailure) and writes them, in one
// transaction.
//
// The read takes the row's lock (SELECT ... FOR UPDATE), so concurrent failures
// on one key count N: each waits for the one before it and then reads the count
// that one wrote, where a bare read-modify-write would let them all read N and
// all write N+1. A key with no row is its first failure, an INSERT; two first
// failures race for it, and INSERT ... ON CONFLICT DO NOTHING lets the loser
// through with no row written (it waits for the winner to commit first), after
// which it locks the winner's row and counts as a second failure. The lock is
// PostgreSQL's and goes with the engine (ADR 0006): SQLite's one writer
// serialises the same sequence.
func (h *Handlers) recordLoginFailure(ctx context.Context, key string, now time.Time) error {
	tx, err := h.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	// A no-op after Commit. Detached from ctx so a cancelled request still
	// releases the connection and the row lock with it.
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := db.New(tx)

	retention := loginRetentionMultiple * h.maxBackoff
	at := pgtype.Timestamptz{Time: now, Valid: true}
	for range backoffLockAttempts {
		prev, err := q.LockLoginAttempt(ctx, key)
		if errors.Is(err, pgx.ErrNoRows) {
			_, until := nextFailure(nil, now, h.firstBackoff, h.maxBackoff, retention)
			inserted, err := q.InsertLoginAttempt(ctx, db.InsertLoginAttemptParams{
				Key:          key,
				BackoffUntil: pgtype.Timestamptz{Time: until, Valid: true},
				Now:          at,
			})
			if err != nil {
				return fmt.Errorf("insert: %w", err)
			}
			if inserted == 0 {
				// Another failure on this key got there first: its row is
				// there now, and this one counts after it.
				continue
			}
			return commit(ctx, tx)
		}
		if err != nil {
			return fmt.Errorf("lock: %w", err)
		}

		count, until := nextFailure(&prev, now, h.firstBackoff, h.maxBackoff, retention)
		if err := q.UpdateLoginAttempt(ctx, db.UpdateLoginAttemptParams{
			Key:          key,
			FailureCount: count,
			BackoffUntil: pgtype.Timestamptz{Time: until, Valid: true},
			Now:          at,
		}); err != nil {
			return fmt.Errorf("update: %w", err)
		}
		return commit(ctx, tx)
	}
	return fmt.Errorf("login_attempts row for the key kept vanishing under the insert")
}

func commit(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
