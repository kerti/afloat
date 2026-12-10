package txguard_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

func pool(t *testing.T) *txguard.Pool {
	t.Helper()
	dir, err := os.MkdirTemp("", "afloat-txguard-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	db, err := sqlite.Open(context.Background(), filepath.Join(dir, "afloat.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return txguard.Wrap(db)
}

func TestMarkIsOnTheContextItIsGivenTo(t *testing.T) {
	ctx := context.Background()
	if txguard.Marked(ctx) {
		t.Error("a fresh context is marked")
	}
	if !txguard.Marked(txguard.Mark(ctx)) {
		t.Error("a marked context is not")
	}
	if txguard.Marked(ctx) {
		t.Error("marking a context changed its parent")
	}
}

// The deadlock this exists to prevent: a transaction owns the only connection,
// so a pool call from inside it would wait for a connection its own caller
// holds. On a marked context it is an error, at once.
func TestAPoolCallInsideATransactionIsAnErrorNotAHang(t *testing.T) {
	p := pool(t)
	tx, err := p.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx := txguard.Mark(context.Background())

	// A deadline, so a regression fails the test instead of hanging it.
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if _, err := p.ExecContext(ctx, "SELECT 1"); !errors.Is(err, txguard.ErrNested) {
		t.Errorf("ExecContext: %v, want ErrNested", err)
	}
	if rows, err := p.QueryContext(ctx, "SELECT 1"); !errors.Is(err, txguard.ErrNested) {
		if rows != nil {
			_ = rows.Close()
		}
		t.Errorf("QueryContext: %v, want ErrNested", err)
	}
	if _, err := p.PrepareContext(ctx, "SELECT 1"); !errors.Is(err, txguard.ErrNested) {
		t.Errorf("PrepareContext: %v, want ErrNested", err)
	}
	if _, err := p.Begin(ctx); !errors.Is(err, txguard.ErrNested) {
		t.Errorf("Begin: %v, want ErrNested", err)
	}
	if _, err := p.BeginRead(ctx); !errors.Is(err, txguard.ErrNested) {
		t.Errorf("BeginRead: %v, want ErrNested", err)
	}
	if err := p.QueryRowContext(ctx, "SELECT 1").Scan(new(int)); !errors.Is(err, txguard.ErrNested) {
		t.Errorf("QueryRowContext: %v, want ErrNested", err)
	}
	// The transaction's own statements are not the pool's, and still work.
	var one int
	if err := tx.QueryRowContext(ctx, "SELECT 1").Scan(&one); err != nil || one != 1 {
		t.Errorf("the transaction's own query: %d, %v", one, err)
	}
}

// Without the mark the same call really does wait for the connection the
// transaction holds, which is why the mark and the wrapper travel together.
func TestWithoutTheMarkTheSameCallWaitsForever(t *testing.T) {
	p := pool(t)
	tx, err := p.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := p.ExecContext(ctx, "SELECT 1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("an unmarked pool call inside a transaction: %v, want it to wait out its deadline", err)
	}
}

func TestAfterTheTransactionTheMarkedContextIsStillRefused(t *testing.T) {
	// The mark is the caller's to drop: a context marked once stays marked, so a
	// goroutine that outlives the transaction on it is refused, not let through
	// to race the next writer.
	p := pool(t)
	ctx := txguard.Mark(context.Background())
	if _, err := p.ExecContext(ctx, "SELECT 1"); !errors.Is(err, txguard.ErrNested) {
		t.Errorf("a marked context with no transaction open: %v, want ErrNested", err)
	}
	if _, err := p.ExecContext(context.Background(), "SELECT 1"); err != nil {
		t.Errorf("an unmarked context: %v", err)
	}
}

func TestBeginReturnsANilInterfaceOnFailure(t *testing.T) {
	p := pool(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tx, err := p.Begin(ctx)
	if err == nil {
		_ = tx.Rollback()
		t.Fatal("Begin on a cancelled context succeeded")
	}
	if tx != nil {
		t.Errorf("a failed Begin returned a non-nil Tx holding %T", tx)
	}
}
