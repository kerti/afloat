package budget_test

import (
	"context"
	"database/sql"

	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

func marker(query string) string { return testutil.Marker(query) }

// breakingBeginner begins real transactions (write and read) and breaks what a
// test names: the statements whose sqlc name is in failOn ("|"-separated) fail as
// an outage would, and begin or commit can fail.
type breakingBeginner struct {
	budget.Beginner
	failOn     string
	failCommit bool
	failBegin  bool
}

func (b breakingBeginner) hook() testutil.HookBeginner {
	return testutil.HookBeginner{
		Inner:     b.Beginner,
		FailBegin: b.failBegin,
		Tx:        testutil.HookTx{FailOn: b.failOn, FailCommit: b.failCommit},
	}
}

func (b breakingBeginner) Begin(ctx context.Context) (txguard.Tx, error) { return b.hook().Begin(ctx) }
func (b breakingBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	return b.hook().BeginRead(ctx)
}

// hookBeginner wraps every transaction, write or read, in tx. With unserialised
// it begins none: every statement is its own autocommitted statement on raw, the
// variant a red proof runs.
type hookBeginner struct {
	budget.Beginner
	tx           testutil.HookTx
	raw          *sql.DB
	unserialised bool
}

func (b hookBeginner) hook() testutil.HookBeginner {
	return testutil.HookBeginner{Inner: b.Beginner, Raw: b.raw, Unserialised: b.unserialised, Tx: b.tx}
}

func (b hookBeginner) Begin(ctx context.Context) (txguard.Tx, error) { return b.hook().Begin(ctx) }
func (b hookBeginner) BeginRead(ctx context.Context) (txguard.Tx, error) {
	return b.hook().BeginRead(ctx)
}
