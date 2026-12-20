-- Restore (docs/adr/go/0007-backups.md, "Restore", "The exception to rule 4").
--
-- THIS FILE IS THE ONLY PLACE a DELETE FROM may name pockets, categories,
-- budgets, monthly_budgets, allocations or expenses, and no DELETE FROM anywhere
-- may name users or households (the guard test in internal/backup fails the
-- build otherwise). It is one function's: the Restore, in one BEGIN IMMEDIATE
-- transaction, wipes the restoring Household's rows in these six tables, children
-- first, and reloads them from the file with a plain INSERT, never REPLACE.
--
-- Every statement filters on the SESSION's household_id in SQL, never the
-- file's. A key another Household's row holds makes the plain INSERT fail with a
-- primary key refusal, which the Restore answers as the one code with no
-- arguments (BACKUP_ID_CLASH). Users are never written: a Restore only checks
-- that each User of the file exists here (ruled 19 Dec 2026, N2).
--
-- The wipe, children first. Foreign keys are on, and each table below is
-- referenced only by the ones before it: expenses reference pockets, categories
-- and users; allocations reference budgets and categories; monthly_budgets
-- reference budgets.

-- name: RestoreWipeExpenses :exec
DELETE FROM expenses WHERE household_id = sqlc.arg(household_id);

-- name: RestoreWipeAllocations :exec
DELETE FROM allocations WHERE household_id = sqlc.arg(household_id);

-- name: RestoreWipeMonthlyBudgets :exec
DELETE FROM monthly_budgets WHERE household_id = sqlc.arg(household_id);

-- name: RestoreWipeBudgets :exec
DELETE FROM budgets WHERE household_id = sqlc.arg(household_id);

-- name: RestoreWipeCategories :exec
DELETE FROM categories WHERE household_id = sqlc.arg(household_id);

-- name: RestoreWipePockets :exec
DELETE FROM pockets WHERE household_id = sqlc.arg(household_id);

-- The reload, parents first. Plain INSERT: a clash is an error, never a quiet
-- overwrite. Every column is the file's, instants included, so that the rows a
-- Restore leaves are byte for byte the rows the Backup holds.

-- name: RestoreInsertPocket :exec
INSERT INTO pockets (
    id, household_id, pocket_display_name, active, created_at, updated_at, deleted_at
) VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(pocket_display_name), sqlc.arg(active),
    sqlc.arg(created_at), sqlc.arg(updated_at), sqlc.arg(deleted_at)
);

-- name: RestoreInsertCategory :exec
INSERT INTO categories (
    id, household_id, category_display_name, bucket, active, created_at, updated_at, deleted_at
) VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(category_display_name), sqlc.arg(bucket),
    sqlc.arg(active), sqlc.arg(created_at), sqlc.arg(updated_at), sqlc.arg(deleted_at)
);

-- name: RestoreInsertBudget :exec
INSERT INTO budgets (household_id, year_month, created_at)
VALUES (sqlc.arg(household_id), sqlc.arg(year_month), sqlc.arg(created_at));

-- name: RestoreInsertMonthlyBudget :exec
INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at)
VALUES (sqlc.arg(household_id), sqlc.arg(year_month), sqlc.arg(monthly_budget), sqlc.arg(updated_at));

-- name: RestoreInsertAllocation :exec
INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at)
VALUES (
    sqlc.arg(household_id), sqlc.arg(year_month), sqlc.arg(category_id), sqlc.arg(allocation),
    sqlc.arg(updated_at)
);

-- name: RestoreInsertExpense :exec
INSERT INTO expenses (
    id, household_id, occurred_on, occurred_time, captured_at, amount, currency,
    pocket_id, category_id, description, ownership, owner_user_id,
    created_at, updated_at, deleted_at
) VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(occurred_on), sqlc.narg(occurred_time),
    sqlc.arg(captured_at), sqlc.arg(amount), sqlc.arg(currency),
    sqlc.arg(pocket_id), sqlc.narg(category_id), sqlc.narg(description), sqlc.arg(ownership),
    sqlc.narg(owner_user_id), sqlc.arg(created_at), sqlc.arg(updated_at), sqlc.arg(deleted_at)
);

-- The Household's own row returns to the file's settings (ruled 17 Dec 2026,
-- O12). deleted_at is not one of them and is not written: a Restore that
-- deleted the Household its Member is signed in to would lock every Member out
-- of it, and what a Household is is not a Backup's to decide, as a User's
-- deleted_at is not (N2).
-- name: RestoreHouseholdSettings :one
UPDATE households SET
    household_display_name  = sqlc.arg(household_display_name),
    reporting_currency      = sqlc.arg(reporting_currency),
    period_start_day        = sqlc.arg(period_start_day),
    day_starts_at           = sqlc.arg(day_starts_at),
    expected_monthly_income = sqlc.arg(expected_monthly_income),
    allowance_mode          = sqlc.arg(allowance_mode),
    created_at              = sqlc.arg(created_at),
    updated_at              = sqlc.arg(updated_at)
WHERE id = sqlc.arg(household_id)
RETURNING *;

-- The totals proof (ADR 0007, D6): what the transaction inserted, summed by the
-- database, to be compared with the file's own totals before the commit. A sum
-- of money can pass 64 bits (200,000 rows of the widest amount), so each is
-- taken in two exact halves, the whole units and the ten-thousandths, and the
-- caller adds them in arbitrary precision. SQLite's integer division truncates
-- toward zero and its remainder takes the dividend's sign, so for a refund
-- amount = whole * 10000 + frac holds, and the halves add up.

-- name: RestoreCountPockets :one
SELECT CAST(count(*) AS INTEGER) AS n FROM pockets WHERE household_id = sqlc.arg(household_id);

-- name: RestoreCountCategories :one
SELECT CAST(count(*) AS INTEGER) AS n FROM categories WHERE household_id = sqlc.arg(household_id);

-- name: RestoreCountBudgets :one
SELECT CAST(count(*) AS INTEGER) AS n FROM budgets WHERE household_id = sqlc.arg(household_id);

-- name: RestoreCountMonthlyBudgets :one
SELECT CAST(count(*) AS INTEGER) AS n FROM monthly_budgets WHERE household_id = sqlc.arg(household_id);

-- name: RestoreCountAllocations :one
SELECT CAST(count(*) AS INTEGER) AS n FROM allocations WHERE household_id = sqlc.arg(household_id);

-- name: RestoreCountExpenses :one
SELECT CAST(count(*) AS INTEGER) AS n FROM expenses WHERE household_id = sqlc.arg(household_id);

-- name: RestoreSumMonthlyBudgets :one
SELECT
    CAST(COALESCE(SUM(monthly_budget / 10000), 0) AS INTEGER) AS whole,
    CAST(COALESCE(SUM(monthly_budget % 10000), 0) AS INTEGER) AS frac
FROM monthly_budgets WHERE household_id = sqlc.arg(household_id);

-- name: RestoreSumAllocations :one
SELECT
    CAST(COALESCE(SUM(allocation / 10000), 0) AS INTEGER) AS whole,
    CAST(COALESCE(SUM(allocation % 10000), 0) AS INTEGER) AS frac
FROM allocations WHERE household_id = sqlc.arg(household_id);

-- name: RestoreSumExpenses :one
SELECT
    CAST(COALESCE(SUM(amount / 10000), 0) AS INTEGER) AS whole,
    CAST(COALESCE(SUM(amount % 10000), 0) AS INTEGER) AS frac
FROM expenses WHERE household_id = sqlc.arg(household_id);

-- name: RestoreSumExpensesByMonth :many
SELECT
    CAST(substr(occurred_on, 1, 7) AS TEXT) AS month,
    CAST(SUM(amount / 10000) AS INTEGER) AS whole,
    CAST(SUM(amount % 10000) AS INTEGER) AS frac
FROM expenses WHERE household_id = sqlc.arg(household_id)
GROUP BY substr(occurred_on, 1, 7)
ORDER BY substr(occurred_on, 1, 7);
