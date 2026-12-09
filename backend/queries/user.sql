-- User settings (PRD S4). A User changes only their own row, so every statement
-- here filters on BOTH ids in SQL: users is Household-scoped, and a query that
-- filtered on household_id alone would rewrite every member's row once a
-- Household has more than one (BOOTSTRAP.md §4). Both ids come from the
-- authenticated User, never from the request.

-- Merge semantics (BOOTSTRAP.md §4): a NULL argument leaves its column alone,
-- in one statement, so two writers of different fields both land. None of the
-- four columns is nullable, so coalesce cannot be mistaken for "clear".
--
-- updated_at moves only when a column's value does (#137; the row-wise IS DISTINCT FROM
-- as in UpdateExpense), so a {} or a resend of the stored values is a no-op
-- (BOOTSTRAP.md §4), and to the caller's clock (ADR 0006 R2).
-- name: UpdateUser :one
UPDATE users SET
    user_display_name = coalesce(sqlc.narg(user_display_name), user_display_name),
    locale            = coalesce(sqlc.narg(locale), locale),
    time_zone         = coalesce(sqlc.narg(time_zone), time_zone),
    appearance        = coalesce(sqlc.narg(appearance), appearance),
    updated_at        = CASE WHEN (user_display_name, locale, time_zone, appearance)
                              IS DISTINCT FROM (
                                  coalesce(sqlc.narg(user_display_name), user_display_name),
                                  coalesce(sqlc.narg(locale), locale),
                                  coalesce(sqlc.narg(time_zone), time_zone),
                                  coalesce(sqlc.narg(appearance), appearance)
                              )
                         THEN sqlc.arg(now)::timestamptz ELSE updated_at END
WHERE id = sqlc.arg(user_id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;

-- The sign-in handle. The unique index users_email_idx (lower(email), live rows
-- only) is the race-free answer to "is it taken": a violation is EMAIL_TAKEN,
-- and there is no lookup beforehand for it to race (BOOTSTRAP.md §5.1.1).
-- name: UpdateUserEmail :one
UPDATE users SET
    email      = sqlc.arg(email),
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(user_id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;

-- The Household's live Users, oldest first (GET /users). The Household is the
-- authenticated User's, never the request's; users_household_id_idx serves the
-- filter. created_at then id: independent of the database's collation, and a
-- rename never reorders the list. Never selects email: the list's wire shape
-- has none (D14 of #199), and the row type would otherwise carry one to the
-- handler for nothing.
-- name: ListUsersByHousehold :many
SELECT id, user_display_name
FROM users
WHERE household_id = sqlc.arg(household_id) AND deleted_at IS NULL
ORDER BY created_at, id;
