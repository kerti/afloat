package testutil

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/kerti/afloat/backend/internal/txguard"
)

// ErrOutage is the error a hooked statement fails with, as a database that went
// away would.
var ErrOutage = errors.New("the database went away")

// Marker is the name comment sqlc leaves at the head of every statement, so a
// hook finds a statement by the query's name and a reflow of the SQL under it
// does not silently stop a match.
func Marker(query string) string { return "-- name: " + query }

// MatchesAny reports whether sql carries any of on's "|"-separated markers.
func MatchesAny(sql, on string) bool {
	for _, m := range strings.Split(on, "|") {
		if m != "" && strings.Contains(sql, m) {
			return true
		}
	}
	return false
}

// Beginner is what a handler is given to open a write transaction.
type Beginner interface {
	Begin(ctx context.Context) (txguard.Tx, error)
}

// HookTx wraps a real transaction so a test can see, break or alter what a
// handler runs inside it. Before sees every statement first (with the real
// transaction, to run one of its own); a statement matching FailOn fails as an
// outage would; an Exec matching ZeroRowsOn reports no row touched without
// running; and a commit can fail.
type HookTx struct {
	txguard.Tx
	Before     func(raw txguard.Tx, query string, args []any)
	FailOn     string
	ZeroRowsOn string
	FailCommit bool
}

func (tx HookTx) see(query string, args []any) {
	if tx.Before != nil {
		tx.Before(tx.Tx, query, args)
	}
}

// ExecContext implements txguard.Tx.
func (tx HookTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	tx.see(query, args)
	if tx.FailOn != "" && MatchesAny(query, tx.FailOn) {
		return nil, ErrOutage
	}
	if tx.ZeroRowsOn != "" && MatchesAny(query, tx.ZeroRowsOn) {
		return zeroRows{}, nil
	}
	return tx.Tx.ExecContext(ctx, query, args...)
}

// QueryContext implements txguard.Tx.
func (tx HookTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	tx.see(query, args)
	if tx.FailOn != "" && MatchesAny(query, tx.FailOn) {
		return nil, ErrOutage
	}
	return tx.Tx.QueryContext(ctx, query, args...)
}

// QueryRowContext implements txguard.Tx. It cannot return an error and *sql.Row
// has no constructor, so a failing statement is run on a context that is already
// cancelled, and Scan reports that.
func (tx HookTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	tx.see(query, args)
	if tx.FailOn != "" && MatchesAny(query, tx.FailOn) {
		dead, cancel := context.WithCancelCause(context.Background())
		cancel(ErrOutage)
		return tx.Tx.QueryRowContext(dead, query, args...)
	}
	return tx.Tx.QueryRowContext(ctx, query, args...)
}

// Commit implements txguard.Tx.
func (tx HookTx) Commit() error {
	if tx.FailCommit {
		_ = tx.Rollback()
		return ErrOutage
	}
	return tx.Tx.Commit()
}

type zeroRows struct{}

func (zeroRows) LastInsertId() (int64, error) { return 0, nil }
func (zeroRows) RowsAffected() (int64, error) { return 0, nil }

// HookBeginner begins real transactions on Inner and wraps them in Tx.
// Unserialised begins none: every statement is its own autocommitted statement
// on Raw, which is the variant a red proof runs, a handler whose reads and
// writes are not one transaction. Armed, when set, switches the hooks on and
// off, so a test sets its fixtures up through the same handlers first.
type HookBeginner struct {
	Inner        Beginner
	Raw          *sql.DB
	Tx           HookTx
	FailBegin    bool
	Unserialised bool
	Armed        *bool
}

// Begin implements the handlers' Beginner.
func (b HookBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	if b.Armed != nil && !*b.Armed {
		return b.Inner.Begin(ctx)
	}
	if b.FailBegin {
		return nil, ErrOutage
	}
	t := b.Tx
	if b.Unserialised {
		t.Tx = autocommitTx{db: b.Raw}
		return t, nil
	}
	tx, err := b.Inner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	t.Tx = tx
	return t, nil
}

// BeginRead is the read-only transaction of the handlers that read a snapshot.
func (b HookBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	inner, ok := b.Inner.(interface {
		BeginRead(context.Context) (txguard.Tx, error)
	})
	if !ok {
		return nil, errors.New("testutil: the wrapped Beginner has no BeginRead")
	}
	if b.Armed != nil && !*b.Armed {
		return inner.BeginRead(ctx)
	}
	if b.FailBegin {
		return nil, ErrOutage
	}
	if b.Unserialised {
		t := b.Tx
		t.Tx = autocommitTx{db: b.Raw}
		return t, nil
	}
	tx, err := inner.BeginRead(ctx)
	if err != nil {
		return nil, err
	}
	t := b.Tx
	t.Tx = tx
	return t, nil
}

// autocommitTx is the "no transaction" a non-serialised handler would have:
// statements go to the connection one by one, and Commit and Rollback do nothing.
type autocommitTx struct{ db *sql.DB }

func (a autocommitTx) ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return a.db.ExecContext(ctx, q, args...)
}
func (a autocommitTx) PrepareContext(ctx context.Context, q string) (*sql.Stmt, error) {
	return a.db.PrepareContext(ctx, q)
}
func (a autocommitTx) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return a.db.QueryContext(ctx, q, args...)
}
func (a autocommitTx) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return a.db.QueryRowContext(ctx, q, args...)
}
func (autocommitTx) Commit() error   { return nil }
func (autocommitTx) Rollback() error { return nil }

// Meet makes n callers wait for each other, up to 500ms. A test uses it to hold
// one handler's transaction at a chosen statement until another handler has
// reached its own: the interleaving a guard is there to prevent. Where the guard
// holds, the other caller cannot get there and the wait times out.
type Meet struct {
	mu      sync.Mutex
	arrived int
	n       int
	all     chan struct{}
}

// NewMeet is a Meet of n callers.
func NewMeet(n int) *Meet { return &Meet{n: n, all: make(chan struct{})} }

// Arrive records the caller and waits for the others.
func (m *Meet) Arrive() {
	m.mu.Lock()
	m.arrived++
	if m.arrived == m.n {
		close(m.all)
	}
	m.mu.Unlock()
	select {
	case <-m.all:
	case <-time.After(500 * time.Millisecond):
	}
}
