package dashboard

import (
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
)

// The wire conversions are unexported (the handler is their one caller); the
// external tests read them through these.
func (b Breakdown) CategoriesOnTheWireForTest() *[]api.CategoryFigure { return b.categoriesOnTheWire() }
func (b Breakdown) PocketsOnTheWireForTest() *[]api.PocketFigure      { return b.pocketsOnTheWire() }

func (b Breakdown) DailyTotalOnTheWireForTest(pool decimal.Decimal) *api.DailyTotal {
	return b.dailyTotalOnTheWire(pool)
}
func (b Breakdown) PeriodTotalOnTheWireForTest(monthly decimal.Decimal) *api.PeriodTotal {
	return b.periodTotalOnTheWire(monthly)
}

func (c Commitments) OnTheWireForTest() *api.Commitments { return c.onTheWire() }

func (a Assembly) TrajectoryOnTheWireForTest() *api.Trajectory { return a.trajectoryOnTheWire() }

func (a Assembly) OutcomeOnTheWireForTest() *api.PeriodOutcome { return a.outcomeOnTheWire() }

func ListedCommitmentsForTest(categories []db.Category, rows []db.PeriodSpendRow, allocations []db.CurrentAllocationsRow) []db.Category {
	return listedCommitments(categories, rows, allocations)
}
