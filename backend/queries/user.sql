-- User settings (PRD S4). A User changes only their own row, so every statement
-- here filters on BOTH ids in SQL: users is Household-scoped, and a query that
-- filtered on household_id alone would rewrite every member's row once a
-- Household has more than one (BOOTSTRAP.md section 4). Both ids come from the
-- authenticated User, never from the request.

-- Merge semantics (BOOTSTRAP.md section 4): a NULL argument leaves its column alone,
-- in one statement, so two writers of different fields both land. None of the
-- four columns is nullable, so coalesce cannot be mistaken for "clear".
--
-- updated_at moves only when a column's value does (#137; the row-wise IS NOT
-- as in UpdateExpense), so a {} or a resend of the stored values is a no-op
-- (BOOTSTRAP.md section 4), and to the caller's clock (ADR 0006 R2).
-- name: UpdateUser :one
UPDATE users SET
    user_display_name = coalesce(sqlc.narg(user_display_name), user_display_name),
    locale            = coalesce(sqlc.narg(locale), locale),
    time_zone         = coalesce(sqlc.narg(time_zone), time_zone),
    appearance        = coalesce(sqlc.narg(appearance), appearance),
    updated_at        = CASE WHEN (user_display_name, locale, time_zone, appearance)
                              IS NOT (
                                  coalesce(sqlc.narg(user_display_name), user_display_name),
                                  coalesce(sqlc.narg(locale), locale),
                                  coalesce(sqlc.narg(time_zone), time_zone),
                                  coalesce(sqlc.narg(appearance), appearance)
                              )
                         THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(user_id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;

-- The sign-in handle. Whether the address is taken is read inside the write
-- transaction first (LiveUserHoldsEmail), where nothing can change it before this
-- statement; the unique index users_email_idx (lower(email), live rows only) is
-- the backstop (BOOTSTRAP.md section 5.1.1).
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

-- Is the address held by a live User other than this one? The change of address
-- asks it inside its write transaction, before UpdateUserEmail: the caller's own
-- current address is their own row and no conflict, and the match is on the
-- expression the unique index uses. Across the whole instance, like
-- LiveUserHoldsEmail, because users_email_idx is.
-- name: EmailHeldByOther :one
SELECT CAST(EXISTS (
    SELECT 1 FROM users
    WHERE lower(email) = lower(sqlc.arg(email)) AND id <> sqlc.arg(user_id) AND deleted_at IS NULL
) AS BOOLEAN) AS held;
