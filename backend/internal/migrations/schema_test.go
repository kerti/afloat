package migrations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The schema's own rules, asserted against the migrated database (#12). A
// refusal must name the extended result code and, where SQLite says which, the
// constraint: a typo in a statement errors too, and only an exact match tells
// the two apart. SQLite names a CHECK by its constraint's name, a unique index
// by "index '<name>'", a table's key by its columns, and says nothing of a
// foreign key or of the NOT NULL a column carries beyond its column.
//
// Applying, editing in place and rolling back stay in
// scripts/test-migrations.sh, which drives the goose CLI.

const (
	checkViolation      = sqlite.CodeConstraintCheck
	uniqueViolation     = sqlite.CodeConstraintUnique
	primaryKeyViolation = sqlite.CodeConstraintPrimaryKey
	fkViolation         = sqlite.CodeConstraintForeignKey
	notNullViolation    = sqlite.CodeConstraintNotNull

	hh      = "019212e0-0000-7000-8000-000000000001"
	hhOther = "019212e0-0000-7000-8000-0000000000bb"
	u1      = "019212e0-0000-7000-8000-000000000002"
	u2      = "019212e0-0000-7000-8000-000000000003"
	p1      = "019212e0-0000-7000-8000-000000000011"
	c1      = "019212e0-0000-7000-8000-000000000021"
	c2      = "019212e0-0000-7000-8000-000000000022"
	e1      = "019212e0-0000-7000-8000-000000000031"
	e2      = "019212e0-0000-7000-8000-000000000032"

	// ts is an instant in the one form the schema accepts.
	ts = `'2026-11-23T00:00:00.000Z'`
)

// The inserts below fill what the schema no longer defaults (ADR 0006: the
// application supplies every id and every instant). Extra columns come as two
// parallel strings, the names and the SQL values, each starting with a comma
// (or both empty).

func householdInsert(id, name, extraCols, extraVals string) string {
	return `INSERT INTO households (id, household_display_name, created_at, updated_at` + extraCols + `) VALUES ('` + id + `', '` + name + `', ` + ts + `, ` + ts + extraVals + `)`
}

func userInsert(id, household, email, name, extraCols, extraVals string) string {
	return `INSERT INTO users (id, household_id, email, user_display_name, created_at, updated_at` + extraCols + `) VALUES ('` + id + `', '` + household + `', '` + email + `', '` + name + `', ` + ts + `, ` + ts + extraVals + `)`
}

func sessionInsert(id, user, extraCols, extraVals string) string {
	return `INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at` + extraCols + `) VALUES ('` + id + `', '` + user + `', ` + ts + `, ` + ts + `, ` + ts + extraVals + `)`
}

func invitationInsert(id, household, token, createdBy string) string {
	return `INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, created_at, expires_at) VALUES ('` + id + `', '` + household + `', 's@example.com', '` + token + `', '` + createdBy + `', ` + ts + `, ` + ts + `)`
}

func handshakeInsert(id, email, locale string) string {
	return `INSERT INTO onboarding_handshakes (id, email, user_display_name, locale, created_at, expires_at) VALUES ('` + id + `', '` + email + `', 'H', '` + locale + `', ` + ts + `, ` + ts + `)`
}

func categoryInsert(id, household, name, bucket string) string {
	return categoryInsertWith(id, household, name, bucket, "", "")
}

func categoryInsertWith(id, household, name, bucket, extraCols, extraVals string) string {
	return `INSERT INTO categories (id, household_id, category_display_name, bucket, created_at, updated_at` + extraCols + `) VALUES ('` + id + `', '` + household + `', '` + name + `', '` + bucket + `', ` + ts + `, ` + ts + extraVals + `)`
}

func pocketInsert(id, household, name string) string {
	return pocketInsertWith(id, household, name, "", "")
}

func pocketInsertWith(id, household, name, extraCols, extraVals string) string {
	return `INSERT INTO pockets (id, household_id, pocket_display_name, created_at, updated_at` + extraCols + `) VALUES ('` + id + `', '` + household + `', '` + name + `', ` + ts + `, ` + ts + extraVals + `)`
}

// budgetInsert is the INSERT of a Budget row of hh, the marker a Monthly Budget
// hangs from.
func budgetInsert(yearMonth string) string { return budgetInsertFor(hh, yearMonth) }

func budgetInsertFor(household, yearMonth string) string {
	return `INSERT INTO budgets (household_id, year_month, created_at) VALUES ('` + household + `', '` + yearMonth + `', ` + ts + `)`
}

// monthlyInsert is the INSERT of a Monthly Budget; amount is SQL for the stored
// integer (money(9000000) is the amount 9000000).
func monthlyInsert(household, yearMonth, amount string) string {
	return `INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES ('` + household + `', '` + yearMonth + `', ` + amount + `, ` + ts + `)`
}

// allocationInsert is the INSERT of one allocation row, for Period 2026-11.
func allocationInsert(household, category, amount string) string {
	return `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES ('` + household + `', '2026-11', '` + category + `', ` + amount + `, ` + ts + `)`
}

// expenseInsert is the INSERT of a live Expense on Pocket p1 for 2026-11-23,
// with the given amount (SQL for the stored integer).
func expenseInsert(id, household, amount, extraCols, extraVals string) string {
	return `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at` + extraCols + `)
		VALUES ('` + id + `', '` + household + `', '2026-11-23', ` + ts + `, ` + amount + `, 'IDR', '` + p1 + `', ` + ts + `, ` + ts + extraVals + `)`
}

// mailInsert is the INSERT of a mail_settings row of u1 in hh; extra columns come
// as two parallel strings, as the inserts above.
func mailInsert(user, household, extraCols, extraVals string) string {
	return `INSERT INTO mail_settings (user_id, household_id` + extraCols + `) VALUES ('` + user + `', '` + household + `'` + extraVals + `)`
}

// seeded is a clean database holding one Household and one User with a
// credential: what most statements below need to exist first.
func seeded(t *testing.T) *testutil.TestDB {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	mustExec(t, tdb, householdInsert(hh, "Test Household", "", ""))
	mustExec(t, tdb, userInsert(u1, hh, "a@example.com", "A", "", ""))
	mustExec(t, tdb, `INSERT INTO credentials (user_id, password_hash, created_at, updated_at) VALUES ('`+u1+`', 'x', `+ts+`, `+ts+`)`)
	return tdb
}

func mustExec(t *testing.T, tdb *testutil.TestDB, sql string) {
	t.Helper()
	if _, err := tdb.Pool.Exec(context.Background(), sql); err != nil {
		t.Fatalf("%s\n-> %v", sql, err)
	}
}

func scalar(t *testing.T, tdb *testutil.TestDB, sql string) string {
	t.Helper()
	var s string
	if err := tdb.Pool.QueryRow(context.Background(), sql).Scan(&s); err != nil {
		t.Fatalf("%s\n-> %v", sql, err)
	}
	return s
}

func TestSchemaRefuses(t *testing.T) {
	long := strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, sql string
		code      int
		// detail is what SQLite's own message must carry: a CHECK's name, a unique
		// index, or a key's columns. Empty for a foreign key, which names nothing.
		detail string
	}{
		{"period_start_day 29", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", period_start_day", ", 29"),
			checkViolation, "households_period_start_day_range"},
		{"period_start_day 0", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", period_start_day", ", 0"),
			checkViolation, "households_period_start_day_range"},
		{"lower-case reporting_currency", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", reporting_currency", ", 'idr'"),
			checkViolation, "households_reporting_currency_iso4217"},
		{"negative expected income", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", expected_monthly_income", ", -1"),
			checkViolation, "households_expected_monthly_income_non_negative"},
		// One past the 12 integer digits Afloat stores (ADR 0006 R1): the net
		// CHECK is what refuses it.
		{"expected income one past 12 integer digits", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", expected_monthly_income", ", money(1000000000000)"),
			checkViolation, "households_expected_monthly_income_within_range"},
		{"expected income the largest 64-bit integer", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", expected_monthly_income", ", 9223372036854775807"),
			checkViolation, "households_expected_monthly_income_within_range"},
		{"blank household_display_name", householdInsert("019212e0-0000-7000-8000-0000000000a1", "   ", "", ""),
			checkViolation, "households_household_display_name_not_blank"},
		{"unknown allowance_mode", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", allowance_mode", ", 'strict'"),
			checkViolation, "households_allowance_mode_known"},
		// The spelling this schema once had; CONTEXT and PRD §4 say `fixed`.
		{"retired allowance_mode flat", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", allowance_mode", ", 'flat'"),
			checkViolation, "households_allowance_mode_known"},
		{"day_starts_at past midnight", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", day_starts_at", ", '24:00'"),
			checkViolation, "households_day_starts_at_shape"},
		{"an id that is not a UUID", householdInsert("not-a-uuid", "x", "", ""),
			checkViolation, "households_id_uuid"},
		{"an upper-case UUID", householdInsert("019212E0-0000-7000-8000-0000000000A1", "x", "", ""),
			checkViolation, "households_id_uuid"},
		{"a created_at that is not an instant", `INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES ('019212e0-0000-7000-8000-0000000000a1', 'x', '2026-11-23', ` + ts + `)`,
			checkViolation, "households_created_at_instant"},
		{"a created_at in seconds, not milliseconds", `INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES ('019212e0-0000-7000-8000-0000000000a1', 'x', '2026-11-23T00:00:00Z', ` + ts + `)`,
			checkViolation, "households_created_at_instant"},
		{"a created_at in another zone", `INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES ('019212e0-0000-7000-8000-0000000000a1', 'x', '2026-11-23T07:00:00.000+07:00', ` + ts + `)`,
			checkViolation, "households_created_at_instant"},
		{"no created_at: the clock is the application's, not a default", `INSERT INTO households (id, household_display_name, updated_at) VALUES ('019212e0-0000-7000-8000-0000000000a1', 'x', ` + ts + `)`,
			notNullViolation, "households.created_at"},
		{"unknown locale", userInsert("019212e0-0000-7000-8000-0000000000a2", hh, "q@example.com", "x", ", locale", ", 'fr-FR'"),
			checkViolation, "users_locale_known"},
		{"unknown appearance", userInsert("019212e0-0000-7000-8000-0000000000a2", hh, "q@example.com", "x", ", appearance", ", 'auto'"),
			checkViolation, "users_appearance_known"},
		{"an appearance in the wrong case", `UPDATE users SET appearance = 'Dark' WHERE id = '` + u1 + `'`,
			checkViolation, "users_appearance_known"},
		{"blank user_display_name", userInsert("019212e0-0000-7000-8000-0000000000a2", hh, "q@example.com", "  ", "", ""),
			checkViolation, "users_user_display_name_not_blank"},
		{"live email taken, other case", userInsert("019212e0-0000-7000-8000-0000000000a2", hh, "A@EXAMPLE.COM", "dup", "", ""),
			uniqueViolation, "index 'users_email_idx'"},
		{"household must exist", userInsert("019212e0-0000-7000-8000-0000000000a2", "019212e0-0000-7000-8000-0000000000a3", "z@example.com", "x", "", ""),
			fkViolation, ""},
		{"session for a user that doesn't exist", sessionInsert(long, "019212e0-0000-7000-8000-0000000000a3", "", ""),
			fkViolation, ""},
		{"a session expiring at a time that is not an instant", `INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at) VALUES ('` + long + `', '` + u1 + `', ` + ts + `, 'tomorrow', ` + ts + `)`,
			checkViolation, "sessions_expires_at_instant"},
		{"invitation into a household that doesn't exist", invitationInsert("019212e0-0000-7000-8000-0000000000a4", "019212e0-0000-7000-8000-0000000000a3", long, u1),
			fkViolation, ""},
		{"invitation from a user that doesn't exist", invitationInsert("019212e0-0000-7000-8000-0000000000a4", hh, long, "019212e0-0000-7000-8000-0000000000a3"),
			fkViolation, ""},
		{"handshake with an unknown locale", handshakeInsert(long, "h@example.com", "fr-FR"),
			checkViolation, "onboarding_handshakes_locale_known"},
		{"second handshake under one token", handshakeInsert(long, "h@example.com", "en-GB") + `;` + handshakeInsert(long, "i@example.com", "en-GB"),
			primaryKeyViolation, "onboarding_handshakes.id"},
		{"second credential for one user", `INSERT INTO credentials (user_id, password_hash, created_at, updated_at) VALUES ('` + u1 + `', 'y', ` + ts + `, ` + ts + `)`,
			primaryKeyViolation, "credentials.user_id"},
		{"negative failure_count", `INSERT INTO login_attempts (key, failure_count, updated_at) VALUES ('email:x@example.com', -1, ` + ts + `)`,
			checkViolation, "login_attempts_failure_count_non_negative"},
		{"blank pocket_display_name", pocketInsert("019212e0-0000-7000-8000-0000000000a5", hh, "   "),
			checkViolation, "pockets_pocket_display_name_not_blank"},
		{"a Pocket's active that is not a boolean", pocketInsertWith("019212e0-0000-7000-8000-0000000000a5", hh, "x", ", active", ", 2"),
			checkViolation, "pockets_active_boolean"},
		{"second Pocket under the same name, other case", pocketInsert(p1, hh, "OVO") + `;` + pocketInsert("019212e0-0000-7000-8000-0000000000a5", hh, "ovo"),
			uniqueViolation, "index 'pockets_household_name_idx'"},
		// Inactive is not deleted: the Pocket is still on screen and still
		// labels history, so it keeps its name.
		{"name held by an inactive Pocket", pocketInsertWith(p1, hh, "OVO", ", active", ", 0") + `;` + pocketInsert("019212e0-0000-7000-8000-0000000000a5", hh, "ovo"),
			uniqueViolation, "index 'pockets_household_name_idx'"},
		{"Pocket for a Household that doesn't exist", pocketInsert("019212e0-0000-7000-8000-0000000000a5", "019212e0-0000-7000-8000-0000000000a3", "x"),
			fkViolation, ""},
		{"a Budget for a Household that doesn't exist", budgetInsertFor("019212e0-0000-7000-8000-0000000000a3", "2026-11"),
			fkViolation, ""},
		{"a second Budget for one Household and Period", budgetInsert("2026-11") + `;` + budgetInsert("2026-11"),
			primaryKeyViolation, "budgets.household_id, budgets.year_month"},
		{"a malformed year_month", budgetInsert("2026-1"),
			checkViolation, "budgets_year_month_shape"},
		{"a year_month with month 13", budgetInsert("2026-13"),
			checkViolation, "budgets_year_month_shape"},
		{"a year_month with month 00", budgetInsert("2026-00"),
			checkViolation, "budgets_year_month_shape"},
		{"a year_month with a date's day on it", budgetInsert("2026-11-01"),
			checkViolation, "budgets_year_month_shape"},
		{"a negative Monthly Budget", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "-1"),
			checkViolation, "monthly_budgets_monthly_budget_non_negative"},
		{"a Monthly Budget for a Period with no Budget row", monthlyInsert(hh, "2026-11", "money(1)"),
			fkViolation, ""},
		{"a Monthly Budget under another Household's Budget", budgetInsert("2026-11") + `;` + householdInsert(hhOther, "Other", "", "") + `;` +
			monthlyInsert(hhOther, "2026-11", "money(1)"),
			fkViolation, ""},
		{"two Monthly Budgets for one Period", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "money(1)") + `;` + monthlyInsert(hh, "2026-11", "money(2)"),
			primaryKeyViolation, "monthly_budgets.household_id, monthly_budgets.year_month"},
		// A Monthly Budget that is more than the stored integer allows is refused,
		// not wrapped or rounded: the 64-bit INTEGER cannot overflow in SQL
		// (arithmetic past it is a REAL, which a STRICT INTEGER column refuses),
		// and the CHECK refuses everything past 12 integer digits.
		{"a Monthly Budget one past 12 integer digits", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "money(1000000000000)"),
			checkViolation, "monthly_budgets_monthly_budget_within_range"},
		{"a Monthly Budget of the largest 64-bit integer", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "9223372036854775807"),
			checkViolation, "monthly_budgets_monthly_budget_within_range"},
		{"blank category_display_name", categoryInsert("019212e0-0000-7000-8000-0000000000a6", hh, "   ", "daily"),
			checkViolation, "categories_category_display_name_not_blank"},
		{"an unknown bucket", categoryInsert(c1, hh, "Rent", "weekly"),
			checkViolation, "categories_bucket_known"},
		{"a bucket in the wrong case", categoryInsert(c1, hh, "Rent", "Daily"),
			checkViolation, "categories_bucket_known"},
		{"second Category under the same name, other case", categoryInsert(c1, hh, "Rent", "commitment") + `;` + categoryInsert(c2, hh, "rent", "commitment"),
			uniqueViolation, "index 'categories_household_name_idx'"},
		// The name is unique across both buckets: one real thing, one row.
		{"the same name in the other bucket", categoryInsert(c1, hh, "Insurance", "commitment") + `;` + categoryInsert(c2, hh, "insurance", "daily"),
			uniqueViolation, "index 'categories_household_name_idx'"},
		// Inactive is not deleted: the Category is still on screen and still holds
		// its allocation, so it keeps its name.
		{"name held by an inactive Category", categoryInsertWith(c1, hh, "Rent", "commitment", ", active", ", 0") + `;` + categoryInsert(c2, hh, "rent", "commitment"),
			uniqueViolation, "index 'categories_household_name_idx'"},
		// (household_id, id) is unique too, for the composite foreign keys, and it is
		// the one SQLite reports first.
		{"a second Category under one id", categoryInsert(c1, hh, "Rent", "commitment") + `;` + categoryInsert(c1, hh, "Food", "daily"),
			uniqueViolation, "categories.household_id, categories.id"},
		{"Category for a Household that doesn't exist", categoryInsert("019212e0-0000-7000-8000-0000000000a6", "019212e0-0000-7000-8000-0000000000a3", "x", "daily"),
			fkViolation, ""},
		{"a negative allocation", categoryInsert(c1, hh, "Rent", "commitment") + `;` + budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "-1"),
			checkViolation, "allocations_allocation_non_negative"},
		{"an allocation for a Period with no Budget row", categoryInsert(c1, hh, "Rent", "commitment") + `;` + allocationInsert(hh, c1, "money(1)"),
			fkViolation, ""},
		{"an allocation for a Category that doesn't exist", budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "money(1)"),
			fkViolation, ""},
		// The composite foreign key: the Household's own Budget row and another
		// Household's Category, which a plain category_id key would accept.
		{"an allocation for another Household's Category", budgetInsert("2026-11") + `;` + householdInsert(hhOther, "Other", "", "") + `;` +
			categoryInsert(c1, hhOther, "Theirs", "commitment") + `;` + allocationInsert(hh, c1, "money(1)"),
			fkViolation, ""},
		{"two allocations for one Category in one Period", categoryInsert(c1, hh, "Rent", "commitment") + `;` + budgetInsert("2026-11") + `;` +
			allocationInsert(hh, c1, "money(1)") + `;` + allocationInsert(hh, c1, "money(2)"),
			primaryKeyViolation, "allocations.household_id, allocations.year_month, allocations.category_id"},
		{"an allocation one past 12 integer digits", categoryInsert(c1, hh, "Rent", "commitment") + `;` + budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "money(1000000000000)"),
			checkViolation, "allocations_allocation_within_range"},
		// Expenses (#140). Every refusal is named by its code and constraint.
		{"an amount one past 12 integer digits", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "money(1000000000000)", "", ""),
			checkViolation, "expenses_amount_within_range"},
		{"a refund one past 12 integer digits", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "money(-1000000000000)", "", ""),
			checkViolation, "expenses_amount_within_range"},
		{"the largest 64-bit amount", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "9223372036854775807", "", ""),
			checkViolation, "expenses_amount_within_range"},
		// abs() of the smallest 64-bit integer overflows, so the CHECK errors
		// instead of failing: the row is refused all the same, with the generic code.
		{"the smallest 64-bit amount", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "-9223372036854775808", "", ""),
			1, "integer overflow"},
		{"a zero amount", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "0", "", ""),
			checkViolation, "expenses_amount_nonzero"},
		{"an amount below the scale is stored as zero and refused", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "money(0.00004)", "", ""),
			checkViolation, "expenses_amount_nonzero"},
		{"a lower-case currency", pocketInsert(p1, hh, "OVO") + `;` + `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at) VALUES ('` + e1 + `', '` + hh + `', '2026-11-23', ` + ts + `, 1, 'idr', '` + p1 + `', ` + ts + `, ` + ts + `)`,
			checkViolation, "expenses_currency_iso4217"},
		{"a two-letter currency", pocketInsert(p1, hh, "OVO") + `;` + `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at) VALUES ('` + e1 + `', '` + hh + `', '2026-11-23', ` + ts + `, 1, 'ID', '` + p1 + `', ` + ts + `, ` + ts + `)`,
			checkViolation, "expenses_currency_iso4217"},
		{"a blank description", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", description", ", '   '"),
			checkViolation, "expenses_description_not_blank"},
		{"an unknown ownership", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", ownership", ", 'shared'"),
			checkViolation, "expenses_ownership_known"},
		{"a sole_owner with no owner", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", ownership", ", 'sole_owner'"),
			checkViolation, "expenses_owner_matches_ownership"},
		{"a joint Expense with an owner", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", owner_user_id", ", '"+u1+"'"),
			checkViolation, "expenses_owner_matches_ownership"},
		// A date is text here, so the schema, not the type, says what a date is.
		{"an occurred_on that is not a calendar day", pocketInsert(p1, hh, "OVO") + `;` +
			`INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at) VALUES ('` + e1 + `', '` + hh + `', '2026-02-30', ` + ts + `, 1, 'IDR', '` + p1 + `', ` + ts + `, ` + ts + `)`,
			checkViolation, "expenses_occurred_on_date"},
		{"an occurred_on that is not in YYYY-MM-DD", pocketInsert(p1, hh, "OVO") + `;` +
			`INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at) VALUES ('` + e1 + `', '` + hh + `', '2026-1-5', ` + ts + `, 1, 'IDR', '` + p1 + `', ` + ts + `, ` + ts + `)`,
			checkViolation, "expenses_occurred_on_date"},
		{"an occurred_time past the day", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", occurred_time", ", '24:00'"),
			checkViolation, "expenses_occurred_time_shape"},
		{"an occurred_time with a stray character", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", occurred_time", ", '9:05'"),
			checkViolation, "expenses_occurred_time_shape"},
		{"an Expense with no Pocket", `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, created_at, updated_at) VALUES ('` + e1 + `', '` + hh + `', '2026-11-23', ` + ts + `, 1, 'IDR', ` + ts + `, ` + ts + `)`,
			notNullViolation, "expenses.pocket_id"},
		{"an Expense on a Pocket that doesn't exist", expenseInsert(e1, hh, "1", "", ""),
			fkViolation, ""},
		// The composite foreign keys: the Household's own id beside another
		// Household's row, which a single-column key would accept.
		{"an Expense on another Household's Pocket", householdInsert(hhOther, "Other", "", "") + `;` +
			pocketInsert(p1, hhOther, "Theirs") + `;` + expenseInsert(e1, hh, "1", "", ""),
			fkViolation, ""},
		{"an Expense in another Household's Category", householdInsert(hhOther, "Other", "", "") + `;` +
			pocketInsert(p1, hh, "OVO") + `;` + categoryInsert(c1, hhOther, "Theirs", "daily") + `;` + expenseInsert(e1, hh, "1", ", category_id", ", '"+c1+"'"),
			fkViolation, ""},
		{"an Expense owned by another Household's User", householdInsert(hhOther, "Other", "", "") + `;` +
			userInsert(u2, hhOther, "b@example.com", "B", "", "") + `;` +
			pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", ownership, owner_user_id", ", 'sole_owner', '"+u2+"'"),
			fkViolation, ""},
		{"a second Expense under one id", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", "", "") + `;` + expenseInsert(e1, hh, "2", "", ""),
			primaryKeyViolation, "expenses.id"},
		{"a second Pocket under one id", pocketInsert(p1, hh, "OVO") + `;` + pocketInsert(p1, hh, "Other name"),
			uniqueViolation, "pockets.household_id, pockets.id"},
		// No row is ever hard-deleted, and nothing cascades: a referenced Pocket,
		// Category or User cannot be removed from under an Expense.
		{"a hard delete of a Pocket an Expense references", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", "", "") + `;DELETE FROM pockets WHERE id = '` + p1 + `'`,
			fkViolation, ""},
		{"a hard delete of a Category an Expense references", pocketInsert(p1, hh, "OVO") + `;` + categoryInsert(c1, hh, "Food", "daily") + `;` + expenseInsert(e1, hh, "1", ", category_id", ", '"+c1+"'") + `;DELETE FROM categories WHERE id = '` + c1 + `'`,
			fkViolation, ""},
		// A User's mail settings and marks (ADR 0009, #378).
		{"alerts that are not a boolean", mailInsert(u1, hh, ", backup_alerts", ", 2"),
			checkViolation, "mail_settings_backup_alerts_boolean"},
		{"an unknown mail mode", mailInsert(u1, hh, ", backups_by_mail", ", 'hourly'"),
			checkViolation, "mail_settings_backups_by_mail_known"},
		{"a mail mode in the wrong case", mailInsert(u1, hh, ", backups_by_mail", ", 'Daily'"),
			checkViolation, "mail_settings_backups_by_mail_known"},
		{"a last-mailed hash of 11 digits", mailInsert(u1, hh, ", last_mailed_hash12, last_mailed_at", ", '0123456789a', "+ts),
			checkViolation, "mail_settings_last_mailed_hash12_shape"},
		{"a last-mailed hash in upper case", mailInsert(u1, hh, ", last_mailed_hash12, last_mailed_at", ", '0123456789AB', "+ts),
			checkViolation, "mail_settings_last_mailed_hash12_shape"},
		{"a last-mailed hash that is not hex", mailInsert(u1, hh, ", last_mailed_hash12, last_mailed_at", ", '0123456789ag', "+ts),
			checkViolation, "mail_settings_last_mailed_hash12_shape"},
		{"a last-mailed instant that is not one", mailInsert(u1, hh, ", last_mailed_hash12, last_mailed_at", ", '0123456789ab', '2026-11-23'"),
			checkViolation, "mail_settings_last_mailed_at_instant"},
		{"a last-mailed hash with no instant", mailInsert(u1, hh, ", last_mailed_hash12", ", '0123456789ab'"),
			checkViolation, "mail_settings_last_mailed_both_or_neither"},
		{"a last-mailed instant with no hash", mailInsert(u1, hh, ", last_mailed_at", ", "+ts),
			checkViolation, "mail_settings_last_mailed_both_or_neither"},
		{"a failure code with no instant", mailInsert(u1, hh, ", last_failure_code", ", 'dial'"),
			checkViolation, "mail_settings_last_failure_both_or_neither"},
		{"a failure instant with no code", mailInsert(u1, hh, ", last_failure_at", ", "+ts),
			checkViolation, "mail_settings_last_failure_both_or_neither"},
		{"a blank failure code", mailInsert(u1, hh, ", last_failure_code, last_failure_at", ", '  ', "+ts),
			checkViolation, "mail_settings_last_failure_code_not_blank"},
		{"a failure instant that is not one", mailInsert(u1, hh, ", last_failure_code, last_failure_at", ", 'dial', 'yesterday'"),
			checkViolation, "mail_settings_last_failure_at_instant"},
		{"mail settings for a user id that is not a UUID", mailInsert("not-a-uuid", hh, "", ""),
			checkViolation, "mail_settings_user_id_uuid"},
		{"mail settings for a User that does not exist", mailInsert("019212e0-0000-7000-8000-0000000000a3", hh, "", ""),
			fkViolation, ""},
		// The composite foreign key: a row naming a User under another Household is
		// impossible by construction, whichever column is the wrong one.
		{"mail settings for a User under another Household", householdInsert(hhOther, "Other", "", "") + `;` + mailInsert(u1, hhOther, "", ""),
			fkViolation, ""},
		{"a second row for one User", mailInsert(u1, hh, "", "") + `;` + mailInsert(u1, hh, "", ""),
			primaryKeyViolation, "mail_settings.user_id"},
		// No row is deleted and nothing cascades: a User with settings cannot be
		// hard-deleted from under them. (Users are soft-deleted.)
		{"a hard delete of a User who has mail settings", mailInsert(u1, hh, "", "") + `;DELETE FROM users WHERE id = '` + u1 + `'`,
			fkViolation, ""},
		// Users are soft-deleted, so a live one always holds its Household.
		{"household delete under live users", `DELETE FROM households WHERE id = '` + hh + `'`,
			fkViolation, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tdb := seeded(t)
			_, err := tdb.Pool.Exec(context.Background(), tc.sql)
			if err == nil {
				t.Fatalf("accepted, want code %d (%s)", tc.code, tc.detail)
			}
			code, ok := sqlite.ExtendedCode(err)
			if !ok {
				t.Fatalf("refused with %v, which is not a driver error", err)
			}
			if code != tc.code || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("refused with %v, want code %d naming %q", err, tc.code, tc.detail)
			}
		})
	}
}

// A STRICT INTEGER column does not take a fraction: a Monthly Budget or an
// Expense amount written as 1.5 or '1.5' is refused by the type, not stored as
// a float or truncated. The refusal is SQLITE_CONSTRAINT_DATATYPE (3091).
func TestSchemaRefusesANonIntegerMoney(t *testing.T) {
	for _, tc := range []struct{ name, sql string }{
		{"a fractional Monthly Budget", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "1.5")},
		{"a text amount", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "'1.5'", "", "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := seeded(t).Pool.Exec(context.Background(), tc.sql)
			code, ok := sqlite.ExtendedCode(err)
			if !ok || code != 3091 {
				t.Fatalf("got %v, want a datatype refusal (3091)", err)
			}
		})
	}
}

func TestDuplicateInvitationTokenIsRefused(t *testing.T) {
	tdb := seeded(t)
	token := strings.Repeat("b", 64)
	mustExec(t, tdb, invitationInsert("019212e0-0000-7000-8000-0000000000a4", hh, token, u1))
	_, err := tdb.Pool.Exec(context.Background(), invitationInsert("019212e0-0000-7000-8000-0000000000a5", hh, token, u1))
	code, _ := sqlite.ExtendedCode(err)
	if code != uniqueViolation || !strings.Contains(err.Error(), "invitations.token_hash") {
		t.Fatalf("got %v, want %d on invitations.token_hash", err, uniqueViolation)
	}
}

func TestSchemaAccepts(t *testing.T) {
	other := "019212e0-0000-7000-8000-0000000000aa"
	for _, tc := range []struct{ name, sql string }{
		{"period_start_day 28", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", period_start_day", ", 28")},
		{"allowance_mode fixed", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", allowance_mode", ", 'fixed'")},
		{"zero expected income", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", expected_monthly_income", ", 0")},
		{"day_starts_at with seconds", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", day_starts_at", ", '04:30:15'")},
		{"session", sessionInsert(strings.Repeat("a", 64), u1, "", "")},
		// No password: the handshake a Google identity will open.
		{"handshake without a password hash", handshakeInsert(strings.Repeat("c", 64), "h@example.com", "id-ID")},
		{"the same Pocket name in another Household", householdInsert(other, "Other", "", "") + `;` +
			pocketInsert(p1, hh, "OVO") + `;` + pocketInsert("019212e0-0000-7000-8000-000000000012", other, "OVO")},
		{"a name whose earlier holder is soft-deleted", pocketInsertWith(p1, hh, "OVO", ", deleted_at", ", "+ts) + `;` +
			pocketInsert("019212e0-0000-7000-8000-000000000012", hh, "ovo")},
		{"two soft-deleted Pockets under one name", pocketInsertWith(p1, hh, "OVO", ", deleted_at", ", "+ts) + `;` +
			pocketInsertWith("019212e0-0000-7000-8000-000000000012", hh, "OVO", ", deleted_at", ", "+ts)},
		{"a Monthly Budget of zero: a real answer", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "0")},
		{"the largest Monthly Budget the column holds", budgetInsert("2026-11") + `;` + monthlyInsert(hh, "2026-11", "money(999999999999.9999)")},
		{"a Monthly Budget in each of two Periods", budgetInsert("2026-11") + `;` + budgetInsert("2026-12") + `;` +
			monthlyInsert(hh, "2026-11", "money(1)") + `;` + monthlyInsert(hh, "2026-12", "money(2)")},
		{"the same Period for two Households", householdInsert(hhOther, "Other", "", "") + `;` +
			budgetInsert("2026-11") + `;` + budgetInsertFor(hhOther, "2026-11")},
		{"a December Period and the January after it", budgetInsert("2026-12") + `;` + budgetInsert("2027-01")},
		{"the same Category name in another Household", householdInsert(hhOther, "Other", "", "") + `;` +
			categoryInsert(c1, hh, "Rent", "commitment") + `;` + categoryInsert(c2, hhOther, "Rent", "commitment")},
		{"a Category name whose earlier holder is soft-deleted", categoryInsertWith(c1, hh, "Rent", "commitment", ", deleted_at", ", "+ts) + `;` + categoryInsert(c2, hh, "rent", "daily")},
		{"two soft-deleted Categories under one name", categoryInsertWith(c1, hh, "Rent", "daily", ", deleted_at", ", "+ts) + `;` +
			categoryInsertWith(c2, hh, "Rent", "daily", ", deleted_at", ", "+ts)},
		{"an allocation of zero: how a retired Commitment is freed", categoryInsert(c1, hh, "Rent", "commitment") + `;` + budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "0")},
		{"a NULL allocation: none", categoryInsert(c1, hh, "Rent", "commitment") + `;` + budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "NULL")},
		{"the largest allocation the column holds", categoryInsert(c1, hh, "Rent", "commitment") + `;` + budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "money(999999999999.9999)")},
		{"two Categories' allocations in one Period", categoryInsert(c1, hh, "Rent", "commitment") + `;` + categoryInsert(c2, hh, "Food", "daily") + `;` + budgetInsert("2026-11") + `;` +
			allocationInsert(hh, c1, "money(1)") + `;` + allocationInsert(hh, c2, "money(2)")},
		{"an allocation for a deleted Category: nothing in the schema forbids keeping it", categoryInsertWith(c1, hh, "Rent", "commitment", ", deleted_at", ", "+ts) + `;` +
			budgetInsert("2026-11") + `;` + allocationInsert(hh, c1, "money(1)")},
		// Expenses (#140).
		{"an Expense with only what is required", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "money(25000)", "", "")},
		{"a negative amount: a refund with no recorded original", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "money(-25000)", "", "")},
		{"the smallest amount the column holds, either sign", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", "", "") + `;` + expenseInsert(e2, hh, "-1", "", "")},
		{"the largest amount the column holds", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "money(999999999999.9999)", "", "") + `;` + expenseInsert(e2, hh, "money(-999999999999.9999)", "", "")},
		{"the largest expected income the column holds", householdInsert("019212e0-0000-7000-8000-0000000000a1", "x", ", expected_monthly_income", ", money(999999999999.9999)")},
		{"a null Category, time and description", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", category_id, occurred_time, description", ", NULL, NULL, NULL")},
		{"an Expense with a Category, a time and a description", pocketInsert(p1, hh, "OVO") + `;` + categoryInsert(c1, hh, "Food", "daily") + `;` +
			expenseInsert(e1, hh, "1", ", category_id, occurred_time, description", ", '"+c1+"', '19:05', 'Lunch'")},
		{"an Expense whose time has seconds", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", occurred_time", ", '19:05:30'")},
		{"a sole_owner naming a User of the Household", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", ", ownership, owner_user_id", ", 'sole_owner', '"+u1+"'")},
		// A date text can name the first and last day of the year range the wire
		// allows, and a leap day.
		{"a leap day and the far future", pocketInsert(p1, hh, "OVO") + `;` + expenseInsert(e1, hh, "1", "", "") + `;UPDATE expenses SET occurred_on = '2028-02-29'` + `;UPDATE expenses SET occurred_on = '2999-01-01'`},
		{"an inactive, soft-deleted Pocket still referenced by a deleted Expense", pocketInsertWith(p1, hh, "OVO", ", active, deleted_at", ", 0, "+ts) + `;` +
			expenseInsert(e1, hh, "1", ", deleted_at", ", "+ts)},
		{"mail settings with nothing but the User", mailInsert(u1, hh, "", "")},
		{"mail settings, every mark set", mailInsert(u1, hh, ", backup_alerts, backups_by_mail, last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at",
			", 0, 'weekly', '0123456789ab', "+ts+", 'dial', "+ts)},
		{"mail settings for a User who is soft-deleted", mailInsert(u1, hh, "", "") + `;UPDATE users SET deleted_at = ` + ts + ` WHERE id = '` + u1 + `'`},
		{"login_attempts row", `INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES ('ip:203.0.113.7', 3, ` + ts + `, ` + ts + `)`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mustExec(t, seeded(t), tc.sql)
		})
	}
}

// PRD §5's defaults are the schema's, not the backend's. Ids and instants are
// not among them: the application supplies both (ADR 0006).
func TestSchemaDefaults(t *testing.T) {
	tdb := seeded(t)
	if got := scalar(t, tdb, `SELECT reporting_currency || ' / ' || period_start_day || ' / ' || day_starts_at || ' / ' || allowance_mode
		FROM households WHERE id = '`+hh+`'`); got != "IDR / 1 / 04:00 / adaptive" {
		t.Errorf("household defaults = %q", got)
	}
	if got := scalar(t, tdb, `SELECT locale || ' / ' || time_zone FROM users WHERE id = '`+u1+`'`); got != "en-GB / Asia/Jakarta" {
		t.Errorf("user defaults = %q", got)
	}
	if got := scalar(t, tdb, `SELECT appearance FROM users WHERE id = '`+u1+`'`); got != "system" {
		t.Errorf("user appearance default = %q, want system", got)
	}
	mustExec(t, tdb, pocketInsert(p1, hh, "OVO"))
	if got := scalar(t, tdb, `SELECT active || ' / ' || (deleted_at IS NULL) FROM pockets WHERE id = '`+p1+`'`); got != "1 / 1" {
		t.Errorf("pocket defaults (active / deleted_at null) = %q", got)
	}
	mustExec(t, tdb, categoryInsert(c1, hh, "Rent", "commitment"))
	if got := scalar(t, tdb, `SELECT active || ' / ' || (deleted_at IS NULL) || ' / ' || (created_at = `+ts+`) FROM categories WHERE id = '`+c1+`'`); got != "1 / 1 / 1" {
		t.Errorf("category defaults (active / deleted_at null / created_at as written) = %q", got)
	}
	mustExec(t, tdb, `INSERT INTO login_attempts (key, updated_at) VALUES ('email:x@example.com', `+ts+`)`)
	if got := scalar(t, tdb, `SELECT failure_count || ' / ' || (backoff_until IS NULL) FROM login_attempts`); got != "0 / 1" {
		t.Errorf("login_attempts defaults = %q", got)
	}
}

// No column takes its id or its instant from the database: a statement that
// leaves one out is refused, so a forgotten clock is an error and not a silent
// wall-clock read.
func TestNoColumnDefaultsAnIdOrAnInstant(t *testing.T) {
	tdb := seeded(t)
	rows, err := tdb.DB.QueryContext(context.Background(), `
		SELECT m.name, p.name, p.dflt_value
		FROM sqlite_schema m, pragma_table_info(m.name) p
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND m.name <> 'goose_db_version'
		  AND p.dflt_value IS NOT NULL`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	allowed := map[string]bool{
		"households.reporting_currency": true, "households.period_start_day": true, "households.day_starts_at": true,
		"households.allowance_mode": true, "users.locale": true, "users.time_zone": true, "users.appearance": true,
		"pockets.active": true, "categories.active": true, "expenses.ownership": true, "login_attempts.failure_count": true,
		// A User with no mail row has these (ADR 0009, #378); no instant is among them.
		"mail_settings.backup_alerts": true, "mail_settings.backups_by_mail": true,
	}
	for rows.Next() {
		var table, column, dflt string
		if err := rows.Scan(&table, &column, &dflt); err != nil {
			t.Fatal(err)
		}
		if !allowed[table+"."+column] {
			t.Errorf("%s.%s has DEFAULT %s: ids and instants are the application's, and a new default is a decision", table, column, dflt)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// The Expense defaults are the schema's: the Household's own joint ownership,
// and nothing deleted.
func TestExpenseDefaults(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, pocketInsert(p1, hh, "OVO"))
	mustExec(t, tdb, expenseInsert(e1, hh, "money(25000)", "", ""))
	if got := scalar(t, tdb, `SELECT ownership || ' / ' || (owner_user_id IS NULL) || ' / ' || (deleted_at IS NULL) || ' / ' ||
		(occurred_time IS NULL) || ' / ' || (category_id IS NULL) || ' / ' || (description IS NULL)
		FROM expenses WHERE id = '`+e1+`'`); got != "joint / 1 / 1 / 1 / 1 / 1" {
		t.Errorf("expense defaults = %q", got)
	}
	// Stored as the scaled integer, and a refund keeps its sign.
	mustExec(t, tdb, expenseInsert(e2, hh, "money(-25000)", "", ""))
	if got := scalar(t, tdb, `SELECT amount FROM expenses WHERE id = '`+e2+`'`); got != "-250000000" {
		t.Errorf("amount = %s, want -250000000", got)
	}
	if got := scalar(t, tdb, `SELECT moneystr(amount) FROM expenses WHERE id = '`+e2+`'`); got != "-25000.0000" {
		t.Errorf("amount = %s, want -25000.0000", got)
	}
}

// The seven indexes of #140 R7 are all in the baseline, so the later slices
// need no second db-reset; a dropped or renamed one should fail here, not in a
// plan nobody reads. Their definitions are pinned as well: the partial
// predicates and the sort directions are what make each one serve its query.
func TestExpenseIndexes(t *testing.T) {
	tdb := seeded(t)
	for name, want := range map[string]string{
		"expenses_household_live_idx":          "ON expenses (household_id, occurred_on DESC, captured_at DESC, id DESC) WHERE deleted_at IS NULL",
		"expenses_household_uncategorised_idx": "ON expenses (household_id, occurred_on DESC, id DESC) WHERE deleted_at IS NULL AND category_id IS NULL",
		"expenses_household_captured_idx":      "ON expenses (household_id, captured_at DESC) WHERE deleted_at IS NULL",
		"expenses_household_bin_idx":           "ON expenses (household_id, deleted_at DESC) WHERE deleted_at IS NOT NULL",
		"expenses_household_pocket_idx":        "ON expenses (household_id, pocket_id)",
		"expenses_household_category_idx":      "ON expenses (household_id, category_id) WHERE category_id IS NOT NULL",
		"expenses_household_owner_idx":         "ON expenses (household_id, owner_user_id) WHERE owner_user_id IS NOT NULL",
	} {
		got := scalar(t, tdb, `SELECT coalesce((SELECT sql FROM sqlite_schema WHERE type = 'index' AND name = '`+name+`'), 'MISSING')`)
		if got != "MISSING" {
			got = strings.Join(strings.Fields(got), " ")
			got = got[strings.Index(got, "ON "):]
		}
		if got != want {
			t.Errorf("%s = %s, want %s", name, got, want)
		}
	}
}

// A deleted Category releases its name, and putting it back into a name another
// live Category now holds is refused by the same index.
func TestSoftDeletedCategoriesReleaseTheirName(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, categoryInsert(c1, hh, "Rent", "commitment"))
	mustExec(t, tdb, `UPDATE categories SET deleted_at = `+ts+` WHERE id = '`+c1+`'`)
	mustExec(t, tdb, categoryInsert(c2, hh, "rent", "daily"))
	_, err := tdb.Pool.Exec(context.Background(), `UPDATE categories SET deleted_at = NULL WHERE id = '`+c1+`'`)
	code, _ := sqlite.ExtendedCode(err)
	if code != uniqueViolation || !strings.Contains(err.Error(), "categories_household_name_idx") {
		t.Fatalf("put back into a taken name: got %v, want %d on categories_household_name_idx", err, uniqueViolation)
	}
}

// A deleted Pocket releases its name, and putting it back into a name another live
// Pocket now holds is refused by the same index.
func TestSoftDeletedPocketsReleaseTheirName(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, pocketInsert(p1, hh, "OVO"))
	mustExec(t, tdb, `UPDATE pockets SET deleted_at = `+ts+` WHERE id = '`+p1+`'`)
	mustExec(t, tdb, pocketInsert("019212e0-0000-7000-8000-000000000012", hh, "ovo"))
	_, err := tdb.Pool.Exec(context.Background(), `UPDATE pockets SET deleted_at = NULL WHERE id = '`+p1+`'`)
	code, _ := sqlite.ExtendedCode(err)
	if code != uniqueViolation || !strings.Contains(err.Error(), "pockets_household_name_idx") {
		t.Fatalf("put back into a taken name: got %v, want %d on pockets_household_name_idx", err, uniqueViolation)
	}
}

// The email index ignores soft-deleted Users: an address is free again once
// its holder is deleted, however many deleted Users shared it.
func TestSoftDeletedUsersReleaseTheirEmail(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, userInsert(u2, hh, "b@example.com", "B", "", ""))
	mustExec(t, tdb, `UPDATE users SET deleted_at = `+ts+` WHERE id IN ('`+u1+`', '`+u2+`')`)
	mustExec(t, tdb, `UPDATE users SET email = 'same@example.com' WHERE id IN ('`+u1+`', '`+u2+`')`)
	mustExec(t, tdb, userInsert("019212e0-0000-7000-8000-0000000000a2", hh, "same@example.com", "live", "", ""))
	mustExec(t, tdb, `UPDATE users SET deleted_at = NULL, email = 'a@example.com' WHERE id = '`+u1+`'`)
}

// A hard DELETE of a User is always deliberate (test teardown, or erasure if
// Q-14 is ever answered); instance-local auth state must never block one.
func TestHardDeletingAUserCascadesItsAuthState(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, sessionInsert(strings.Repeat("a", 64), u1, "", ""))
	mustExec(t, tdb, invitationInsert("019212e0-0000-7000-8000-0000000000a4", hh, strings.Repeat("b", 64), u1))

	mustExec(t, tdb, `DELETE FROM users WHERE id = '`+u1+`'`)

	if got := scalar(t, tdb, `SELECT (SELECT count(*) FROM credentials) || '/' || (SELECT count(*) FROM sessions) || '/' || (SELECT count(*) FROM invitations)`); got != "0/0/0" {
		t.Errorf("credentials/sessions/invitations left = %s, want 0/0/0", got)
	}
}

// The Budget tables' shape is a set of rulings (#130 R11, R14): composite
// natural keys with no id, no deleted_at because nothing deletes from
// them, and no currency because a plan is in the Household's reporting_currency.
// A column added to one of them by a later edit should be a decision, so the
// columns are pinned.
func TestBudgetTablesHaveExactlyTheRuledColumns(t *testing.T) {
	tdb := seeded(t)
	for table, want := range map[string]string{
		"budgets":         "created_at,household_id,year_month",
		"monthly_budgets": "household_id,monthly_budget,updated_at,year_month",
		"allocations":     "allocation,category_id,household_id,updated_at,year_month",
	} {
		got := scalar(t, tdb, `SELECT group_concat(name, ',') FROM (SELECT name FROM pragma_table_info('`+table+`') ORDER BY name)`)
		if got != want {
			t.Errorf("%s columns = %s, want %s", table, got, want)
		}
	}
}

func TestBudgetStorage(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, budgetInsert("2026-11"))
	mustExec(t, tdb, monthlyInsert(hh, "2026-11", "money(9000000)"))
	if got := scalar(t, tdb, `SELECT created_at FROM budgets`); got != "2026-11-23T00:00:00.000Z" {
		t.Errorf("budgets.created_at = %s, want the instant written", got)
	}
	// Stored as the scaled integer; the decimal string is the application's to
	// make.
	if got := scalar(t, tdb, `SELECT monthly_budget FROM monthly_budgets`); got != "90000000000" {
		t.Errorf("monthly_budget = %s, want 90000000000", got)
	}
	mustExec(t, tdb, categoryInsert(c1, hh, "Rent", "commitment"))
	mustExec(t, tdb, allocationInsert(hh, c1, "money(3000000)"))
	if got := scalar(t, tdb, `SELECT moneystr(allocation) FROM allocations`); got != "3000000.0000" {
		t.Errorf("allocation = %s, want 3000000.0000", got)
	}
}

// A User with no mail row has the defaults, and a row made with nothing but the
// User carries them: alerts on, Backups by mail off, no mark (ADR 0009, #378).
func TestMailSettingsDefaults(t *testing.T) {
	tdb := seeded(t)
	mustExec(t, tdb, mailInsert(u1, hh, "", ""))
	if got := scalar(t, tdb, `SELECT backup_alerts || ' / ' || backups_by_mail || ' / ' || (last_mailed_hash12 IS NULL) || (last_mailed_at IS NULL) || (last_failure_code IS NULL) || (last_failure_at IS NULL)
		FROM mail_settings WHERE user_id = '`+u1+`'`); got != "1 / off / 1111" {
		t.Errorf("mail_settings defaults = %q, want 1 / off / 1111", got)
	}
}

// The table is the ruled one: the two settings and the marks, keyed on the User,
// with household_id, and no updated_at or deleted_at (a row is updated in place
// and never deleted). A column added later should be a decision.
func TestMailSettingsHasExactlyTheRuledColumns(t *testing.T) {
	tdb := seeded(t)
	got := scalar(t, tdb, `SELECT group_concat(name, ',') FROM (SELECT name FROM pragma_table_info('mail_settings') ORDER BY name)`)
	want := "backup_alerts,backups_by_mail,household_id,last_failure_at,last_failure_code,last_mailed_at,last_mailed_hash12,user_id"
	if got != want {
		t.Errorf("mail_settings columns = %s, want %s", got, want)
	}
	// Never columns of users: the change hash covers every one of them.
	for _, column := range []string{"backup_alerts", "backups_by_mail", "last_mailed_hash12", "last_mailed_at", "last_failure_code", "last_failure_at"} {
		if n := scalar(t, tdb, `SELECT count(*) FROM pragma_table_info('users') WHERE name = '`+column+`'`); n != "0" {
			t.Errorf("users has a %s column: a mail setting is never a column of users (ADR 0009, M1)", column)
		}
	}
}
