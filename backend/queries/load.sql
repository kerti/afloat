-- `afloat restore <file>` (docs/adr/go/0007-backups.md, "afloat restore <file>:
-- a lost instance"): the operator's command for an instance that lost its
-- Household. It shares the Restore's six INSERTs (queries/restore.sql) and adds
-- these three, which only it runs: the Household's own row, its Users, and the
-- question whether the instance already holds the file's Household. It runs no
-- DELETE and no UPDATE, and no statement here is the in-app Restore's, whose
-- queries stay scoped to the session's household_id (the guard test in
-- internal/backup reads restore.sql only).
--
-- None of them takes a household_id from a session, because there is none: the
-- command has no network surface and no Member, and the Household is the one the
-- file names. That is the exception to rule 3 the ADR names.

-- The Household with the file's id and settings. deleted_at is not one of them,
-- as in RestoreHouseholdSettings: a restored Household is live, because the
-- operator who rebuilds an instance is rebuilding it to sign in to.
-- name: LoadInsertHousehold :one
INSERT INTO households (
    id, household_display_name, reporting_currency, period_start_day, day_starts_at,
    expected_monthly_income, allowance_mode, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(household_display_name), sqlc.arg(reporting_currency),
    sqlc.arg(period_start_day), sqlc.arg(day_starts_at), sqlc.arg(expected_monthly_income),
    sqlc.arg(allowance_mode), sqlc.arg(created_at), sqlc.arg(updated_at)
)
RETURNING *;

-- A User of the file: every column the file carries and no credential (a Backup
-- holds none; the command sets one for each live Member in the same transaction
-- with CreateCredential). deleted_at is the file's: a soft-deleted User stays
-- deleted, and still owns the Expenses that name them.
-- name: LoadInsertUser :exec
INSERT INTO users (
    id, household_id, email, user_display_name, locale, time_zone, appearance,
    created_at, updated_at, deleted_at
) VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(email), sqlc.arg(user_display_name),
    sqlc.arg(locale), sqlc.arg(time_zone), sqlc.arg(appearance),
    sqlc.arg(created_at), sqlc.arg(updated_at), sqlc.arg(deleted_at)
);

-- Does this instance hold a Household with the file's id, soft-deleted or not.
-- name: LoadHouseholdHeld :one
SELECT CAST(EXISTS (SELECT 1 FROM households WHERE id = sqlc.arg(household_id)) AS BOOLEAN) AS held;
