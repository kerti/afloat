package backup

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// FormatVersion is the one version this binary writes and reads. It stays 1
// until v1.0 (ADR 0007, G6): until then the format is edited in place with the
// schema and the golden file regenerated.
const FormatVersion = 1

// The Backup file as the spec states it (contract/backup-format.md, the
// authority on the bytes). The structs are the spec's shape: the field order is
// the key order a writer produces, every key is always written, and an absent
// value is a pointer that marshals as null. Money is the wire string at four
// decimals and never the stored scaled integer; ids are lowercase canonical
// UUIDs; instants are the stored fixed UTC form, to the millisecond.

// File is one Backup as a reader sees it.
type File struct {
	FormatVersion int    `json:"format_version"`
	TakenAt       string `json:"taken_at"`
	AppVersion    string `json:"app_version"`
	HouseholdID   string `json:"household_id"`
	Totals        Totals `json:"totals"`
	Sections
}

// Sections is the eight sections of a Backup, in the order the file writes them
// and the change hash reads them. The hash input is this struct, marshalled.
type Sections struct {
	Household      Household       `json:"household"`
	Users          []User          `json:"users"`
	Pockets        []Pocket        `json:"pockets"`
	Categories     []Category      `json:"categories"`
	Budgets        []Budget        `json:"budgets"`
	MonthlyBudgets []MonthlyBudget `json:"monthly_budgets"`
	Allocations    []Allocation    `json:"allocations"`
	Expenses       []Expense       `json:"expenses"`
}

// Household is the Household's own settings row, without its id (the envelope
// has it).
type Household struct {
	HouseholdDisplayName  string  `json:"household_display_name"`
	ReportingCurrency     string  `json:"reporting_currency"`
	PeriodStartDay        int     `json:"period_start_day"`
	DayStartsAt           string  `json:"day_starts_at"`
	ExpectedMonthlyIncome *string `json:"expected_monthly_income"`
	AllowanceMode         string  `json:"allowance_mode"`
	CreatedAt             string  `json:"created_at"`
	UpdatedAt             string  `json:"updated_at"`
	DeletedAt             *string `json:"deleted_at"`
}

// User carries a name and an email and never a credential (ADR 0007, D4).
type User struct {
	ID              string  `json:"id"`
	Email           string  `json:"email"`
	UserDisplayName string  `json:"user_display_name"`
	Locale          string  `json:"locale"`
	TimeZone        string  `json:"time_zone"`
	Appearance      string  `json:"appearance"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
	DeletedAt       *string `json:"deleted_at"`
}

type Pocket struct {
	ID                string  `json:"id"`
	PocketDisplayName string  `json:"pocket_display_name"`
	Active            bool    `json:"active"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
	DeletedAt         *string `json:"deleted_at"`
}

type Category struct {
	ID                  string  `json:"id"`
	CategoryDisplayName string  `json:"category_display_name"`
	Bucket              string  `json:"bucket"`
	Active              bool    `json:"active"`
	CreatedAt           string  `json:"created_at"`
	UpdatedAt           string  `json:"updated_at"`
	DeletedAt           *string `json:"deleted_at"`
}

// Budget is a Budget Period's marker.
type Budget struct {
	YearMonth string `json:"year_month"`
	CreatedAt string `json:"created_at"`
}

type MonthlyBudget struct {
	YearMonth     string `json:"year_month"`
	MonthlyBudget string `json:"monthly_budget"`
	UpdatedAt     string `json:"updated_at"`
}

type Allocation struct {
	YearMonth  string  `json:"year_month"`
	CategoryID string  `json:"category_id"`
	Allocation *string `json:"allocation"`
	UpdatedAt  string  `json:"updated_at"`
}

type Expense struct {
	ID           string  `json:"id"`
	OccurredOn   string  `json:"occurred_on"`
	OccurredTime *string `json:"occurred_time"`
	CapturedAt   string  `json:"captured_at"`
	Amount       string  `json:"amount"`
	Currency     string  `json:"currency"`
	PocketID     string  `json:"pocket_id"`
	CategoryID   *string `json:"category_id"`
	Description  *string `json:"description"`
	Ownership    string  `json:"ownership"`
	OwnerUserID  *string `json:"owner_user_id"`
	CreatedAt    string  `json:"created_at"`
	UpdatedAt    string  `json:"updated_at"`
	DeletedAt    *string `json:"deleted_at"`
}

// Totals is the proof written into a file and checked, never stored in the
// database and never read as a figure (PRD N5). It counts and sums every row in
// the file, soft-deleted ones included.
type Totals struct {
	Rows            RowCounts    `json:"rows"`
	Sums            Sums         `json:"sums"`
	ExpensesByMonth []MonthTotal `json:"expenses_by_month"`
}

type RowCounts struct {
	Households     int `json:"households"`
	Users          int `json:"users"`
	Pockets        int `json:"pockets"`
	Categories     int `json:"categories"`
	Budgets        int `json:"budgets"`
	MonthlyBudgets int `json:"monthly_budgets"`
	Allocations    int `json:"allocations"`
	Expenses       int `json:"expenses"`
}

type Sums struct {
	ExpectedMonthlyIncome string `json:"expected_monthly_income"`
	MonthlyBudgets        string `json:"monthly_budgets"`
	Allocations           string `json:"allocations"`
	Expenses              string `json:"expenses"`
}

// MonthTotal is the sum of the Expenses whose occurred_on falls in one calendar
// month. It deliberately does not read Budget Periods (ADR 0007, D6).
type MonthTotal struct {
	Month  string `json:"month"`
	Amount string `json:"amount"`
}

// marshal writes v exactly as the spec's Serialisation says: compact, keys in
// struct order, no trailing newline, and none of encoding/json's default HTML
// escaping, so `&`, `<` and `>` are written as they are. The escapes it does
// make (U+0008, U+000C, other controls, U+2028, U+2029) are the spec's.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, fmt.Errorf("backup: encode: %w", err)
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Encode is the file's bytes: the JSON a writer produces, before gzip.
func (f *File) Encode() ([]byte, error) { return marshal(f) }

// Canonicalise puts every section into the canonical row order, compared as
// bytes of the ASCII strings, ascending (backup-format.md, "Canonical row
// order"). The order depends on no column a User can edit, and is total, so two
// Backups of the same rows are the same bytes.
func (s *Sections) Canonicalise() {
	slices.SortFunc(s.Users, func(a, b User) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(s.Pockets, func(a, b Pocket) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(s.Categories, func(a, b Category) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(s.Expenses, func(a, b Expense) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(s.Budgets, func(a, b Budget) int { return strings.Compare(a.YearMonth, b.YearMonth) })
	slices.SortFunc(s.MonthlyBudgets, func(a, b MonthlyBudget) int { return strings.Compare(a.YearMonth, b.YearMonth) })
	slices.SortFunc(s.Allocations, func(a, b Allocation) int {
		if c := strings.Compare(a.YearMonth, b.YearMonth); c != 0 {
			return c
		}
		return strings.Compare(a.CategoryID, b.CategoryID)
	})
}

// ChangeHash is what the scheduler asks of a Household: has anything changed
// since the newest Backup? It is SHA-256 of the eight sections, in canonical
// order, serialised as the file serialises them and wrapped in one object and
// nothing else, as 64 lowercase hex digits. It leaves out format_version,
// taken_at, app_version, household_id and totals, so an upgrade alone, or a
// clock tick, makes no new Backup. The sections must be canonical already.
func (s *Sections) ChangeHash() (string, error) {
	raw, err := marshal(s)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// ChangeHash is the hash of the file's rows, put into canonical order first
// whatever order the file held them in: a file out of order is valid, and its
// hash is the writer's.
func (f *File) ChangeHash() (string, error) {
	sections := f.Sections
	sections.Users = slices.Clone(sections.Users)
	sections.Pockets = slices.Clone(sections.Pockets)
	sections.Categories = slices.Clone(sections.Categories)
	sections.Budgets = slices.Clone(sections.Budgets)
	sections.MonthlyBudgets = slices.Clone(sections.MonthlyBudgets)
	sections.Allocations = slices.Clone(sections.Allocations)
	sections.Expenses = slices.Clone(sections.Expenses)
	sections.Canonicalise()
	return sections.ChangeHash()
}

// scale is one unit of money: the stored integer is the amount times 10^4.
const scale = 10000

var errBadMoney = errors.New("backup: not a money string")

// parseMoney reads a money string at exactly four decimals into units of one
// ten-thousandth, in arbitrary precision: a sum of rows can exceed 64 bits (the
// golden's expenses sum does), so nothing here is an int64.
func parseMoney(s string) (*big.Int, error) {
	neg := strings.HasPrefix(s, "-")
	digits := strings.TrimPrefix(s, "-")
	whole, frac, ok := strings.Cut(digits, ".")
	if !ok || whole == "" || len(frac) != 4 || !allDigits(whole) || !allDigits(frac) {
		return nil, errBadMoney
	}
	n, ok := new(big.Int).SetString(whole+frac, 10)
	if !ok {
		return nil, errBadMoney
	}
	if neg {
		n.Neg(n)
	}
	return n, nil
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// formatMoney is units of one ten-thousandth as the wire writes money: at four
// decimals, with as many integer digits as the number needs, and zero is
// "0.0000", never "-0.0000".
func formatMoney(n *big.Int) string {
	abs := new(big.Int).Abs(n)
	whole, frac := new(big.Int).QuoRem(abs, big.NewInt(scale), new(big.Int))
	sign := ""
	if n.Sign() < 0 {
		sign = "-"
	}
	return fmt.Sprintf("%s%s.%04d", sign, whole.String(), frac.Int64())
}

// NewTotals re-sums the rows. It is the totals proof: the writer calls it on the
// rows it read, in the same snapshot as the rows, and the reader calls it on the
// rows it decoded and compares. A money string that is not one is an error here,
// and a reader maps it to an unreadable file.
func (s *Sections) NewTotals() (Totals, error) {
	t := Totals{
		Rows: RowCounts{
			Households:     1,
			Users:          len(s.Users),
			Pockets:        len(s.Pockets),
			Categories:     len(s.Categories),
			Budgets:        len(s.Budgets),
			MonthlyBudgets: len(s.MonthlyBudgets),
			Allocations:    len(s.Allocations),
			Expenses:       len(s.Expenses),
		},
		ExpensesByMonth: []MonthTotal{},
	}
	var income, budgets, allocations, expenses big.Int
	if s.Household.ExpectedMonthlyIncome != nil {
		n, err := parseMoney(*s.Household.ExpectedMonthlyIncome)
		if err != nil {
			return Totals{}, err
		}
		income.Add(&income, n)
	}
	for _, mb := range s.MonthlyBudgets {
		n, err := parseMoney(mb.MonthlyBudget)
		if err != nil {
			return Totals{}, err
		}
		budgets.Add(&budgets, n)
	}
	for _, a := range s.Allocations {
		if a.Allocation == nil {
			continue
		}
		n, err := parseMoney(*a.Allocation)
		if err != nil {
			return Totals{}, err
		}
		allocations.Add(&allocations, n)
	}
	months := map[string]*big.Int{}
	for _, e := range s.Expenses {
		n, err := parseMoney(e.Amount)
		if err != nil {
			return Totals{}, err
		}
		expenses.Add(&expenses, n)
		// A calendar month of occurred_on: its first seven characters.
		if len(e.OccurredOn) < 7 {
			return Totals{}, errBadMoney
		}
		month := e.OccurredOn[:7]
		if months[month] == nil {
			months[month] = new(big.Int)
		}
		months[month].Add(months[month], n)
	}
	t.Sums = Sums{
		ExpectedMonthlyIncome: formatMoney(&income),
		MonthlyBudgets:        formatMoney(&budgets),
		Allocations:           formatMoney(&allocations),
		Expenses:              formatMoney(&expenses),
	}
	keys := make([]string, 0, len(months))
	for k := range months {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	// A month with no Expense is left out: only months that hold a row are here.
	for _, k := range keys {
		t.ExpensesByMonth = append(t.ExpensesByMonth, MonthTotal{Month: k, Amount: formatMoney(months[k])})
	}
	return t, nil
}
