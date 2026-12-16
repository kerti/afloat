package budget

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/namesort"
)

// Current is the Budget in force for a Budget Period: the Monthly Budget and
// the allocations as they stand, never read as of a day (CONTEXT.md
// §Mid-period Budget changes). An edit anywhere in a Period therefore redraws
// the whole Period's figures.
type Current struct {
	HasMonthlyBudget bool
	MonthlyBudget    decimal.Decimal
	// Allocations are the live Categories' non-null allocations, in the
	// Category list's order (by name).
	Allocations []db.CurrentAllocationsRow
}

// ReadCurrent reads the Budget in force. It is the one place the rule is read:
// GET /budget and the dashboard both call it, so the plan screen and Home can
// never state two Daily Pools for one Household. It issues two statements, so a
// caller that must not see a concurrent edit half-applied runs it inside one
// snapshot.
func ReadCurrent(ctx context.Context, q db.Querier, householdID uuid.UUID, yearMonth string) (Current, error) {
	var c Current
	monthly, err := q.CurrentMonthlyBudget(ctx, db.CurrentMonthlyBudgetParams{
		HouseholdID: householdID,
		YearMonth:   yearMonth,
	})
	switch {
	case err == nil:
		c.HasMonthlyBudget, c.MonthlyBudget = true, monthly.Decimal
	case errors.Is(err, sql.ErrNoRows):
	default:
		return Current{}, fmt.Errorf("read the monthly budget: %w", err)
	}
	c.Allocations, err = q.CurrentAllocations(ctx, db.CurrentAllocationsParams{
		HouseholdID: householdID,
		YearMonth:   yearMonth,
	})
	if err != nil {
		return Current{}, fmt.Errorf("list allocations: %w", err)
	}
	namesort.Sort(c.Allocations, func(r db.CurrentAllocationsRow) string { return r.CategoryDisplayName }, func(r db.CurrentAllocationsRow) uuid.UUID { return r.CategoryID })
	return c, nil
}

// Sums are the two allocation totals the figures are made of: the Commitments
// Budget and what Daily Categories are planned at.
func (c Current) Sums() (commitments, daily decimal.Decimal, err error) {
	commitments, daily = decimal.Zero, decimal.Zero
	for _, row := range c.Allocations {
		switch api.Bucket(row.Bucket) {
		case api.Commitment:
			commitments = commitments.Add(row.Allocation.Decimal)
		case api.Daily:
			daily = daily.Add(row.Allocation.Decimal)
		default:
			// The CHECK on categories.bucket makes this unreachable; failing
			// loudly beats a figure that quietly leaves a Category out.
			return decimal.Zero, decimal.Zero, fmt.Errorf("a Category has the bucket %q", row.Bucket)
		}
	}
	return commitments, daily, nil
}
