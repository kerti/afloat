package backup

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Beginner opens the transactions the Backup service works in: a read-only one
// for a Backup's rows, and the write one (BEGIN IMMEDIATE) a Restore replaces
// them in.
type Beginner interface {
	BeginRead(ctx context.Context) (txguard.Tx, error)
	Begin(ctx context.Context) (txguard.Tx, error)
}

// Rows is what one snapshot of a Household holds: every row of the nine places a
// Backup covers, as the database returns them.
type Rows struct {
	Household      db.Household
	Users          []db.User
	Pockets        []db.Pocket
	Categories     []db.Category
	Budgets        []db.Budget
	MonthlyBudgets []db.MonthlyBudget
	Allocations    []db.Allocation
	Expenses       []db.Expense
}

// ReadRows reads every row of one Household in one BeginRead snapshot into
// memory and lets go of the connection before it returns (ADR 0007, G4): the
// single connection means file work must never run while it is held, or it holds
// up /api/health and every other Household. Every statement filters on
// householdID in SQL, soft-deleted rows included (the Recycle Bin is in the
// file).
func ReadRows(ctx context.Context, tx Beginner, householdID uuid.UUID) (Rows, error) {
	conn, err := tx.BeginRead(ctx)
	if err != nil {
		return Rows{}, fmt.Errorf("backup: begin read: %w", err)
	}
	// Nothing was written, so ending it is the same either way.
	defer func() { _ = conn.Rollback() }()
	return readRowsOn(txguard.Mark(ctx), db.New(conn), householdID)
}

// readRowsOn reads the same rows on a transaction the caller owns: the Restore
// reads them again inside its write transaction, to hash them under the lock.
// ctx must be marked.
func readRowsOn(ctx context.Context, q *db.Queries, householdID uuid.UUID) (Rows, error) {
	var err error
	var rows Rows
	if rows.Household, err = q.BackupHousehold(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read the household: %w", err)
	}
	if rows.Users, err = q.BackupUsers(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read users: %w", err)
	}
	if rows.Pockets, err = q.BackupPockets(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read pockets: %w", err)
	}
	if rows.Categories, err = q.BackupCategories(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read categories: %w", err)
	}
	if rows.Budgets, err = q.BackupBudgets(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read budgets: %w", err)
	}
	if rows.MonthlyBudgets, err = q.BackupMonthlyBudgets(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read monthly budgets: %w", err)
	}
	if rows.Allocations, err = q.BackupAllocations(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read allocations: %w", err)
	}
	if rows.Expenses, err = q.BackupExpenses(ctx, householdID); err != nil {
		return Rows{}, fmt.Errorf("backup: read expenses: %w", err)
	}
	return rows, nil
}

// Sections puts the rows on the file's terms: money as the wire string, ids
// lowercase canonical, instants in the stored form, every section in canonical
// order. A table over the writer's row cap is refused here, before any
// serialising (the writer refuses to make a file over its own caps).
func (r Rows) Sections() (Sections, error) {
	for table, n := range map[string]int{
		"users": len(r.Users), "pockets": len(r.Pockets), "categories": len(r.Categories),
		"budgets": len(r.Budgets), "monthly_budgets": len(r.MonthlyBudgets),
		"allocations": len(r.Allocations), "expenses": len(r.Expenses),
	} {
		if n > RowsMaxPerTable {
			return Sections{}, &TooLargeError{Limit: LimitRows, Max: int64(RowsMaxPerTable), Table: table}
		}
	}
	return r.sections()
}

// sections is Sections without the writer's row cap: what a Restore's preview
// and its hash re-check read, which must work on a Household the writer would
// refuse to back up.
func (r Rows) sections() (Sections, error) {
	h := r.Household
	dayStartsAt, err := hhmm(h.DayStartsAt)
	if err != nil {
		return Sections{}, fmt.Errorf("backup: day_starts_at: %w", err)
	}
	s := Sections{
		Household: Household{
			HouseholdDisplayName:  h.HouseholdDisplayName,
			ReportingCurrency:     h.ReportingCurrency,
			PeriodStartDay:        int(h.PeriodStartDay),
			DayStartsAt:           dayStartsAt,
			ExpectedMonthlyIncome: optMoney(h.ExpectedMonthlyIncome),
			AllowanceMode:         h.AllowanceMode,
			CreatedAt:             instant(h.CreatedAt),
			UpdatedAt:             instant(h.UpdatedAt),
			DeletedAt:             optInstant(h.DeletedAt),
		},
		Users:          make([]User, 0, len(r.Users)),
		Pockets:        make([]Pocket, 0, len(r.Pockets)),
		Categories:     make([]Category, 0, len(r.Categories)),
		Budgets:        make([]Budget, 0, len(r.Budgets)),
		MonthlyBudgets: make([]MonthlyBudget, 0, len(r.MonthlyBudgets)),
		Allocations:    make([]Allocation, 0, len(r.Allocations)),
		Expenses:       make([]Expense, 0, len(r.Expenses)),
	}
	for _, u := range r.Users {
		s.Users = append(s.Users, User{
			ID: u.ID.String(), Email: u.Email, UserDisplayName: u.UserDisplayName, Locale: u.Locale,
			TimeZone: u.TimeZone, Appearance: u.Appearance,
			CreatedAt: instant(u.CreatedAt), UpdatedAt: instant(u.UpdatedAt), DeletedAt: optInstant(u.DeletedAt),
		})
	}
	for _, p := range r.Pockets {
		s.Pockets = append(s.Pockets, Pocket{
			ID: p.ID.String(), PocketDisplayName: p.PocketDisplayName, Active: p.Active,
			CreatedAt: instant(p.CreatedAt), UpdatedAt: instant(p.UpdatedAt), DeletedAt: optInstant(p.DeletedAt),
		})
	}
	for _, c := range r.Categories {
		s.Categories = append(s.Categories, Category{
			ID: c.ID.String(), CategoryDisplayName: c.CategoryDisplayName, Bucket: c.Bucket, Active: c.Active,
			CreatedAt: instant(c.CreatedAt), UpdatedAt: instant(c.UpdatedAt), DeletedAt: optInstant(c.DeletedAt),
		})
	}
	for _, b := range r.Budgets {
		s.Budgets = append(s.Budgets, Budget{YearMonth: b.YearMonth, CreatedAt: instant(b.CreatedAt)})
	}
	for _, m := range r.MonthlyBudgets {
		s.MonthlyBudgets = append(s.MonthlyBudgets, MonthlyBudget{
			YearMonth: m.YearMonth, MonthlyBudget: money(m.MonthlyBudget), UpdatedAt: instant(m.UpdatedAt),
		})
	}
	for _, a := range r.Allocations {
		s.Allocations = append(s.Allocations, Allocation{
			YearMonth: a.YearMonth, CategoryID: a.CategoryID.String(),
			Allocation: optMoney(a.Allocation), UpdatedAt: instant(a.UpdatedAt),
		})
	}
	for _, e := range r.Expenses {
		occurredTime, err := optHHMM(e.OccurredTime)
		if err != nil {
			return Sections{}, fmt.Errorf("backup: occurred_time: %w", err)
		}
		s.Expenses = append(s.Expenses, Expense{
			ID: e.ID.String(), OccurredOn: e.OccurredOn, OccurredTime: occurredTime,
			CapturedAt: instant(e.CapturedAt), Amount: money(e.Amount), Currency: e.Currency,
			PocketID: e.PocketID.String(), CategoryID: optUUID(e.CategoryID), Description: e.Description,
			Ownership: e.Ownership, OwnerUserID: optUUID(e.OwnerUserID),
			CreatedAt: instant(e.CreatedAt), UpdatedAt: instant(e.UpdatedAt), DeletedAt: optInstant(e.DeletedAt),
		})
	}
	s.Canonicalise()
	return s, nil
}

// NewFile is the Backup of sections, taken at takenAt by appVersion: the
// envelope, with the totals re-summed from the very rows it holds. takenAt is
// the injected clock's, to the millisecond (ADR 0006 R2).
func NewFile(householdID uuid.UUID, takenAt time.Time, appVersion string, sections Sections) (*File, error) {
	totals, err := sections.NewTotals()
	if err != nil {
		return nil, fmt.Errorf("backup: totals: %w", err)
	}
	return &File{
		FormatVersion: FormatVersion,
		TakenAt:       sqlite.FormatInstant(takenAt),
		AppVersion:    appVersion,
		HouseholdID:   householdID.String(),
		Totals:        totals,
		Sections:      sections,
	}, nil
}

func instant(i sqlite.Instant) string { return sqlite.FormatInstant(i.Time) }

func optInstant(i sqlite.Instant) *string {
	if !i.Valid {
		return nil
	}
	s := sqlite.FormatInstant(i.Time)
	return &s
}

func money(m sqlite.Money) string { return m.Decimal.StringFixed(4) }

func optMoney(m sqlite.Money) *string {
	if !m.Valid {
		return nil
	}
	s := m.Decimal.StringFixed(4)
	return &s
}

func optUUID(u uuid.NullUUID) *string {
	if !u.Valid {
		return nil
	}
	s := u.UUID.String()
	return &s
}

// hhmm is a stored time of day (HH:MM or HH:MM:SS) as the HH:MM the file holds,
// the form the contract declares for it.
func hhmm(stored string) (string, error) {
	d, err := period.ParseTimeOfDay(stored)
	if err != nil {
		return "", err
	}
	return period.FormatHHMM(d), nil
}

func optHHMM(stored *string) (*string, error) {
	if stored == nil {
		return nil, nil
	}
	s, err := hhmm(*stored)
	if err != nil {
		return nil, err
	}
	return &s, nil
}
