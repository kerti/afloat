package budget

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
)

// ErrInvalidPeriod is a `period` the Household cannot name (#172): in the
// future, or before its first Period with a Monthly Budget. It is the answer's
// `VALIDATION {period, invalid}`, and nothing is written for it.
var ErrInvalidPeriod = errors.New("budget: the Period cannot be named")

// FirstPeriod is the label of the earliest Period that can be named: the first
// that holds a Monthly Budget, or the current one when none does or when a
// re-cut of period_start_day put the first Budget after Today's label. budgeted
// is BudgetedPeriods' answer, oldest first. The dashboard's `periods` starts here
// and so does what GET and PATCH /budget accept, so what can be named and what
// is offered are one rule.
func FirstPeriod(budgeted []string, current string) string {
	if len(budgeted) > 0 && budgeted[0] < current {
		return budgeted[0]
	}
	return current
}

// Named is the Position of the Period a request names: the caller's own when
// label is nil or is the current Period's, otherwise the earlier Period it
// labels, cut by the Household's current period_start_day (the same
// period.Window the dashboard's list is cut by), with Today unchanged. A label
// in the future, or before FirstPeriod, is ErrInvalidPeriod. Labels are
// zero-padded YYYY-MM, which sort as the months do, and the contract's pattern
// has already refused anything else.
//
// It writes nothing and does not bring the Period into being: that is the
// caller's to do, for the current Period on a read and for any Period on a
// write. The answer is as of the rows q reads. The first Period only ever moves
// earlier (nothing is hard-deleted and a write to a Period before it is
// refused), but Today's Period and every window move with period_start_day, so
// a caller that writes must call Named again inside its write transaction, on
// the Household's row locked FOR SHARE (UpdateBudget does); a check made
// outside it is only the cheap early refusal.
func Named(ctx context.Context, q db.Querier, householdID pgtype.UUID, at Position, startDay int, label *string) (Position, error) {
	if label == nil || *label == at.Period.YearMonth {
		return at, nil
	}
	if *label > at.Period.YearMonth {
		return Position{}, ErrInvalidPeriod
	}
	budgeted, err := q.BudgetedPeriods(ctx, householdID)
	if err != nil {
		return Position{}, fmt.Errorf("list the periods with a budget: %w", err)
	}
	if *label < FirstPeriod(budgeted, at.Period.YearMonth) {
		return Position{}, ErrInvalidPeriod
	}
	window, err := period.Window(*label, startDay)
	if err != nil {
		return Position{}, err
	}
	return Position{Today: at.Today, Period: window}, nil
}
