-- Household settings (PRD S3). Tenant-scoped in SQL: the id is the
-- authenticated User's household_id, never anything the request supplied
-- (BOOTSTRAP.md section 4).

-- Merge semantics (BOOTSTRAP.md section 4): a NULL argument leaves its column alone,
-- in one statement, so two writers of different fields both land. A
-- read-modify-write would let the second overwrite the first's field. None of
-- the other coalesce columns is nullable, so coalesce cannot be mistaken for "clear".
--
-- A column that null must clear (expected_monthly_income, PRD S7) cannot use
-- coalesce, which reads a NULL argument as "leave alone". It takes an explicit
-- set flag beside its value: the handler sets the flag when the property was
-- sent, and the value is then NULL for a clear. Same one statement, same
-- last-write-wins per field; the pattern for every later clearable column.
--
-- updated_at moves only when a column's value does (#137; the row-wise IS NOT
-- as in UpdateExpense), so a {} or a resend of the stored values is a no-op
-- (BOOTSTRAP.md section 4), and to the caller's clock (ADR 0006 R2).
-- name: UpdateHousehold :one
UPDATE households SET
    household_display_name = coalesce(sqlc.narg(household_display_name), household_display_name),
    reporting_currency     = coalesce(sqlc.narg(reporting_currency), reporting_currency),
    period_start_day       = coalesce(CAST(sqlc.narg(period_start_day) AS INTEGER_NULLINT32), period_start_day),
    allowance_mode         = coalesce(sqlc.narg(allowance_mode), allowance_mode),
    expected_monthly_income = CASE WHEN CAST(sqlc.arg(set_expected_monthly_income) AS BOOLEAN)
                                   THEN CAST(sqlc.narg(expected_monthly_income) AS INTEGER_MONEY)
                                   ELSE expected_monthly_income END,
    updated_at             = CASE WHEN (household_display_name, reporting_currency, period_start_day, allowance_mode, expected_monthly_income)
                                   IS NOT (
                                       coalesce(sqlc.narg(household_display_name), household_display_name),
                                       coalesce(sqlc.narg(reporting_currency), reporting_currency),
                                       coalesce(CAST(sqlc.narg(period_start_day) AS INTEGER_NULLINT32), period_start_day),
                                       coalesce(sqlc.narg(allowance_mode), allowance_mode),
                                       CASE WHEN CAST(sqlc.arg(set_expected_monthly_income) AS BOOLEAN)
                                            THEN CAST(sqlc.narg(expected_monthly_income) AS INTEGER_MONEY)
                                            ELSE expected_monthly_income END
                                   )
                              THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;
