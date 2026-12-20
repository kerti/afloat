package backup

import (
	"regexp"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/category"
	"github.com/kerti/afloat/backend/internal/expense"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/period"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// What a valid file is (contract/backup-format.md, "What a valid file is"): the
// rules a Restore re-runs on every row, and they are the requests' own rules and
// never a second copy of them (ADR 0007, G3).
//
// There are two kinds, and each is reached the way the request reaches it. A rule
// the Go handlers make (a name's trim and length, an amount's zero, a date's
// calendar, a currency, a time zone, the ownership pair) is the exported function
// the handler calls: auth.CheckBoundedName and its three callers,
// category.CheckDisplayName, expense.CheckAmount and the others,
// household.CheckCurrency, auth.CheckTimeZone, auth.IsEmailAddress. A rule the
// contract makes (an id's UUIDv7 pattern, a money string's digits, a closed
// vocabulary, a year_month, a range) is the contract's own schema property,
// loaded from the embedded openapi.yaml the request validator reads, so a change
// to the contract changes what a Restore accepts in the same commit. The one
// thing this file states itself is what only a file has: that money is written
// at exactly four decimals, that an id is lowercase, that an instant is the
// stored form, and the rules across rows.

// contractRules is the contract's schema properties that a row is judged by,
// resolved once. A name that does not resolve is a contract that drifted from
// this file, which a test catches and which stops the process like an unknown
// security scheme does (httpserver/session_required.go).
var contractRules = sync.OnceValue(func() map[string]*openapi3.Schema {
	spec, err := api.GetSpec()
	if err != nil {
		panic("backup: load embedded openapi spec: " + err.Error())
	}
	rules := map[string]*openapi3.Schema{}
	for key, ref := range map[string][2]string{
		"id":                      {"CreatePocketRequest", "id"},
		"pocket name":             {"CreatePocketRequest", "pocket_display_name"},
		"category name":           {"CreateCategoryRequest", "category_display_name"},
		"bucket":                  {"CreateCategoryRequest", "bucket"},
		"household name":          {"UpdateHouseholdRequest", "household_display_name"},
		"reporting currency":      {"UpdateHouseholdRequest", "reporting_currency"},
		"period start day":        {"UpdateHouseholdRequest", "period_start_day"},
		"allowance mode":          {"UpdateHouseholdRequest", "allowance_mode"},
		"expected monthly income": {"UpdateHouseholdRequest", "expected_monthly_income"},
		"day starts at":           {"Household", "day_starts_at"},
		"user name":               {"UpdateMeRequest", "user_display_name"},
		"locale":                  {"UpdateMeRequest", "locale"},
		"time zone":               {"UpdateMeRequest", "time_zone"},
		"appearance":              {"UpdateMeRequest", "appearance"},
		"email":                   {"ChangeEmailRequest", "email"},
		"amount":                  {"CreateExpenseRequest", "amount"},
		"occurred on":             {"CreateExpenseRequest", "occurred_on"},
		"occurred time":           {"CreateExpenseRequest", "occurred_time"},
		"description":             {"CreateExpenseRequest", "description"},
		"ownership":               {"CreateExpenseRequest", "ownership"},
		"year month":              {"BudgetPeriod", "year_month"},
		"monthly budget":          {"UpdateBudgetRequest", "monthly_budget"},
		"allocation":              {"AllocationChange", "allocation"},
	} {
		schema := spec.Components.Schemas[ref[0]]
		if schema == nil || schema.Value == nil {
			panic("backup: the contract has no schema " + ref[0])
		}
		prop := schema.Value.Properties[ref[1]]
		if prop == nil || prop.Value == nil {
			panic("backup: the contract's " + ref[0] + " has no property " + ref[1])
		}
		rules[key] = prop.Value
	}
	return rules
})

// meets is whether value satisfies the contract's rule of that name.
func meets(rule string, value any) bool {
	return contractRules()[rule].VisitJSON(value) == nil
}

// money is the file's spelling of money: a string at exactly four decimals. The
// contract's patterns allow fewer, which a request may send and a file may not.
var fourDecimals = regexp.MustCompile(`^-?[0-9]+\.[0-9]{4}$`)

// moneyOK judges a money string by the file's spelling and by the contract's
// rule of that name (its digits, its sign, its twelve integer digits).
func moneyOK(rule, s string) bool {
	return fourDecimals.MatchString(s) && meets(rule, s)
}

func idOK(s string) bool {
	id, err := uuid.Parse(s)
	// uuid.Parse accepts four spellings; the file has the one canonical.
	return err == nil && id.String() == s && meets("id", s)
}

func instantOK(s string) bool {
	t, err := sqlite.ParseInstant(s)
	return err == nil && sqlite.FormatInstant(t) == s
}

func optInstantOK(s *string) bool { return s == nil || instantOK(*s) }

// nameOK is the one name rule, applied as the request applies it: the name must
// be what the request would store, so a name that would be trimmed on write is
// refused and not trimmed.
func nameOK(check func(string) (string, string), s string) bool {
	name, rule := check(s)
	return rule == "" && name == s
}

// asciiLower is lower() as SQLite's index applies it: ASCII only, so that two
// names that differ in the case of a non-ASCII letter are two names here as they
// are in the database.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// CheckRows judges every row of a decoded file by the rules of a valid file. Any
// break is ErrUnreadable, and says nothing of which row or why: a refusal never
// carries a row's content. It does not look at the envelope (Verify does) and
// asks nothing of the instance (a Restore does).
func (f *File) CheckRows() error {
	if !instantOK(f.TakenAt) {
		return ErrUnreadable
	}
	if err := f.checkHousehold(); err != nil {
		return err
	}
	if err := f.checkUsers(); err != nil {
		return err
	}
	pockets, categories, err := f.checkPocketsAndCategories()
	if err != nil {
		return err
	}
	if err := f.checkBudgets(categories); err != nil {
		return err
	}
	return f.checkExpenses(pockets, categories)
}

func (f *File) checkHousehold() error {
	h := f.Household
	if !nameOK(auth.CheckHouseholdDisplayName, h.HouseholdDisplayName) || !meets("household name", h.HouseholdDisplayName) {
		return ErrUnreadable
	}
	if !meets("reporting currency", h.ReportingCurrency) || !household.CheckCurrency(h.ReportingCurrency) {
		return ErrUnreadable
	}
	if !meets("period start day", int64(h.PeriodStartDay)) {
		return ErrUnreadable
	}
	if _, err := period.ParseDayStartsAt(h.DayStartsAt); err != nil || !meets("day starts at", h.DayStartsAt) {
		return ErrUnreadable
	}
	if h.ExpectedMonthlyIncome != nil && !moneyOK("expected monthly income", *h.ExpectedMonthlyIncome) {
		return ErrUnreadable
	}
	if !meets("allowance mode", h.AllowanceMode) {
		return ErrUnreadable
	}
	if !instantOK(h.CreatedAt) || !instantOK(h.UpdatedAt) || !optInstantOK(h.DeletedAt) {
		return ErrUnreadable
	}
	return nil
}

func (f *File) checkUsers() error {
	ids := map[string]bool{}
	emails := map[string]bool{}
	for _, u := range f.Users {
		if !idOK(u.ID) || ids[u.ID] {
			return ErrUnreadable
		}
		ids[u.ID] = true
		if u.Email != auth.NormalizeEmail(u.Email) || !meets("email", u.Email) || !auth.IsEmailAddress(u.Email) {
			return ErrUnreadable
		}
		if !nameOK(auth.CheckUserDisplayName, u.UserDisplayName) || !meets("user name", u.UserDisplayName) {
			return ErrUnreadable
		}
		if !meets("locale", u.Locale) || !meets("appearance", u.Appearance) {
			return ErrUnreadable
		}
		if !meets("time zone", u.TimeZone) || !auth.CheckTimeZone(u.TimeZone) {
			return ErrUnreadable
		}
		if !instantOK(u.CreatedAt) || !instantOK(u.UpdatedAt) || !optInstantOK(u.DeletedAt) {
			return ErrUnreadable
		}
		// users_email_idx: unique among live Users, case-insensitively.
		if u.DeletedAt == nil {
			key := asciiLower(u.Email)
			if emails[key] {
				return ErrUnreadable
			}
			emails[key] = true
		}
	}
	return nil
}

// checkPocketsAndCategories returns the ids of each, deleted ones included: a
// deleted Pocket still labels its Expenses.
func (f *File) checkPocketsAndCategories() (pockets, categories map[string]bool, err error) {
	pockets = map[string]bool{}
	liveNames := map[string]bool{}
	activeLive := false
	for _, p := range f.Pockets {
		if !idOK(p.ID) || pockets[p.ID] {
			return nil, nil, ErrUnreadable
		}
		pockets[p.ID] = true
		if !nameOK(auth.CheckPocketDisplayName, p.PocketDisplayName) || !meets("pocket name", p.PocketDisplayName) {
			return nil, nil, ErrUnreadable
		}
		if !instantOK(p.CreatedAt) || !instantOK(p.UpdatedAt) || !optInstantOK(p.DeletedAt) {
			return nil, nil, ErrUnreadable
		}
		if p.DeletedAt == nil {
			key := asciiLower(p.PocketDisplayName)
			if liveNames[key] {
				return nil, nil, ErrUnreadable
			}
			liveNames[key] = true
			activeLive = activeLive || p.Active
		}
	}
	// A Household always keeps one active Pocket (LAST_POCKET).
	if !activeLive {
		return nil, nil, ErrUnreadable
	}

	categories = map[string]bool{}
	liveNames = map[string]bool{}
	for _, c := range f.Categories {
		if !idOK(c.ID) || categories[c.ID] {
			return nil, nil, ErrUnreadable
		}
		categories[c.ID] = true
		if !nameOK(category.CheckDisplayName, c.CategoryDisplayName) || !meets("category name", c.CategoryDisplayName) {
			return nil, nil, ErrUnreadable
		}
		if !meets("bucket", c.Bucket) {
			return nil, nil, ErrUnreadable
		}
		if !instantOK(c.CreatedAt) || !instantOK(c.UpdatedAt) || !optInstantOK(c.DeletedAt) {
			return nil, nil, ErrUnreadable
		}
		// categories_household_name_idx: unique across both Kinds.
		if c.DeletedAt == nil {
			key := asciiLower(c.CategoryDisplayName)
			if liveNames[key] {
				return nil, nil, ErrUnreadable
			}
			liveNames[key] = true
		}
	}
	return pockets, categories, nil
}

func (f *File) checkBudgets(categories map[string]bool) error {
	periods := map[string]bool{}
	for _, b := range f.Budgets {
		if !meets("year month", b.YearMonth) || periods[b.YearMonth] || !instantOK(b.CreatedAt) {
			return ErrUnreadable
		}
		periods[b.YearMonth] = true
	}
	seen := map[string]bool{}
	for _, m := range f.MonthlyBudgets {
		if !periods[m.YearMonth] || seen[m.YearMonth] {
			return ErrUnreadable
		}
		seen[m.YearMonth] = true
		if !moneyOK("monthly budget", m.MonthlyBudget) || !instantOK(m.UpdatedAt) {
			return ErrUnreadable
		}
	}
	pairs := map[string]bool{}
	for _, a := range f.Allocations {
		key := a.YearMonth + "/" + a.CategoryID
		if !periods[a.YearMonth] || !categories[a.CategoryID] || pairs[key] {
			return ErrUnreadable
		}
		pairs[key] = true
		if a.Allocation != nil && !moneyOK("allocation", *a.Allocation) {
			return ErrUnreadable
		}
		if !instantOK(a.UpdatedAt) {
			return ErrUnreadable
		}
	}
	return nil
}

func (f *File) checkExpenses(pockets, categories map[string]bool) error {
	users := map[string]bool{}
	for _, u := range f.Users {
		users[u.ID] = true
	}
	ids := map[string]bool{}
	for _, e := range f.Expenses {
		if !idOK(e.ID) || ids[e.ID] {
			return ErrUnreadable
		}
		ids[e.ID] = true
		if !moneyOK("amount", e.Amount) {
			return ErrUnreadable
		}
		if _, rule := expense.CheckAmount(e.Amount); rule != "" {
			return ErrUnreadable
		}
		if on, ok := expense.CheckOccurredOn(e.OccurredOn); !ok || on != e.OccurredOn || !meets("occurred on", e.OccurredOn) {
			return ErrUnreadable
		}
		if e.OccurredTime != nil {
			if t, ok := expense.CheckOccurredTime(*e.OccurredTime); !ok || t != *e.OccurredTime || !meets("occurred time", *e.OccurredTime) {
				return ErrUnreadable
			}
		}
		if e.Description != nil {
			if !nameOK(expense.CheckDescription, *e.Description) || !meets("description", *e.Description) {
				return ErrUnreadable
			}
		}
		// Every Expense carries the Household's currency, soft-deleted ones too
		// (the currency is locked once an Expense exists).
		if e.Currency != f.Household.ReportingCurrency {
			return ErrUnreadable
		}
		if !meets("ownership", e.Ownership) || !expense.OwnershipPairHolds(e.Ownership == string(api.SoleOwner), e.OwnerUserID != nil) {
			return ErrUnreadable
		}
		if !pockets[e.PocketID] {
			return ErrUnreadable
		}
		if e.CategoryID != nil && !categories[*e.CategoryID] {
			return ErrUnreadable
		}
		if e.OwnerUserID != nil && !users[*e.OwnerUserID] {
			return ErrUnreadable
		}
		if !instantOK(e.CapturedAt) || !instantOK(e.CreatedAt) || !instantOK(e.UpdatedAt) || !optInstantOK(e.DeletedAt) {
			return ErrUnreadable
		}
	}
	return nil
}
