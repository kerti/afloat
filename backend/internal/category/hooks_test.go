package category_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

var errOutage = testutil.ErrOutage

func marker(query string) string { return testutil.Marker(query) }

// breakingBeginner begins real transactions and breaks what a test names: the
// statements whose sqlc name is in failOn ("|"-separated markers) fail as an
// outage would, the ones in zeroRowsOn report no row touched, and begin or
// commit can fail. armed, when set, holds the hooks off until a test has set its
// fixtures up through the same handlers.
type breakingBeginner struct {
	budget.Beginner
	failOn     string
	zeroRowsOn string
	failCommit bool
	failBegin  bool
	armed      *bool
}

func (b breakingBeginner) hook() testutil.HookBeginner {
	return testutil.HookBeginner{
		Inner:     b.Beginner,
		FailBegin: b.failBegin,
		Armed:     b.armed,
		Tx:        testutil.HookTx{FailOn: b.failOn, ZeroRowsOn: b.zeroRowsOn, FailCommit: b.failCommit},
	}
}

func (b breakingBeginner) Begin(ctx context.Context) (txguard.Tx, error) { return b.hook().Begin(ctx) }
func (b breakingBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	return b.hook().BeginRead(ctx)
}

type recorded struct {
	sql  string
	args []any
}

// recordingBeginner records every statement of every transaction it begins.
type recordingBeginner struct {
	budget.Beginner
	seen *[]recorded
}

func (b recordingBeginner) hook() testutil.HookBeginner {
	return testutil.HookBeginner{Inner: b.Beginner, Tx: testutil.HookTx{
		Before: func(_ txguard.Tx, query string, args []any) {
			*b.seen = append(*b.seen, recorded{query, args})
		},
	}}
}

func (b recordingBeginner) Begin(ctx context.Context) (txguard.Tx, error) { return b.hook().Begin(ctx) }
func (b recordingBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	return b.hook().BeginRead(ctx)
}

// zeroRowsBeginner answers that the soft delete touched no row.
type zeroRowsBeginner struct{ budget.Beginner }

func (b zeroRowsBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	return breakingBeginner{Beginner: b.Beginner, zeroRowsOn: marker("SoftDeleteCategory")}.Begin(ctx)
}

func (b zeroRowsBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	return breakingBeginner{Beginner: b.Beginner}.BeginRead(ctx)
}

// conflictBefore runs, inside the handler's own transaction and just before the
// statement named, an insert of a live Category under the name given: the
// handler's pre-check has passed by then, so the statement meets the unique
// index itself, which is a 500 that logs only the extended code.
func conflictBefore(statement, name string) func(txguard.Tx, string, []any) {
	return func(raw txguard.Tx, query string, _ []any) {
		if !strings.Contains(query, marker(statement)) {
			return
		}
		if _, err := raw.ExecContext(context.Background(),
			`INSERT INTO categories (id, household_id, category_display_name, bucket, created_at, updated_at)
			 SELECT '01900000-0000-7000-8000-000000000001', id, ?1, 'daily', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z' FROM households`,
			name); err != nil {
			panic(err)
		}
	}
}

// hooked wraps every transaction in tx.
type hooked struct {
	budget.Beginner
	tx testutil.HookTx
}

func (b hooked) hook() testutil.HookBeginner {
	return testutil.HookBeginner{Inner: b.Beginner, Tx: b.tx}
}
func (b hooked) Begin(ctx context.Context) (txguard.Tx, error) { return b.hook().Begin(ctx) }
func (b hooked) BeginRead(ctx context.Context) (txguard.Tx, error) {
	return b.hook().BeginRead(ctx)
}

// newFixtureHooked is a fixture whose transactions are wrapped by tx.
func newFixtureHooked(t *testing.T, wrapQ func(db.Querier) db.Querier, tx testutil.HookTx) fixture {
	t.Helper()
	return newFixtureWith(t, wrapQ, func(b budget.Beginner) budget.Beginner { return hooked{Beginner: b, tx: tx} })
}
