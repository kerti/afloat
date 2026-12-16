-- Categories (PRD S8). Tenant-scoped in SQL: every statement filters on the
-- authenticated User's household_id, never anything the request supplied
-- (BOOTSTRAP.md section 4). A Category carries no allocation: that is the Budget's
-- (queries/budget.sql).

-- Every Category not deleted, inactive ones included, the two buckets
-- together. Sent by name: the caller sorts in Go (internal/namesort), because
-- SQLite folds ASCII only. id here keeps the statement deterministic.
-- name: ListCategories :many
SELECT * FROM categories
WHERE household_id = sqlc.arg(household_id) AND deleted_at IS NULL
ORDER BY id;

-- ON CONFLICT (id) arbitrates the primary key only: a row back is a create, no
-- row is the id already being held (see GetLiveCategory). A name clash is not
-- arbitrated: the handler checks the name inside the transaction first, and
-- categories_household_name_idx is the backstop (a 500, never a guessed
-- NAME_TAKEN).
-- name: CreateCategory :one
INSERT INTO categories (id, household_id, category_display_name, bucket, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(category_display_name), sqlc.arg(bucket), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- The read-back of a create that found its id taken: a replay when the row is
-- the caller's own live Category, and no row for anything else (another
-- Household's, or a deleted one).
-- name: GetLiveCategory :one
SELECT * FROM categories
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- Rename, (de)activate and/or switch the Kind (bucket), merge-style, in one
-- statement so a rename and a deactivation sent by two writers both land. Every
-- argument is sqlc.narg so that a false for active is a value and not "absent";
-- no column is nullable, so coalesce cannot be mistaken for "clear". A switch of
-- bucket writes this one column and nothing else: no allocation and no Expense
-- row moves, and every figure of every Period reads the new bucket at once
-- (#312). A row that is another Household's, unknown or deleted is no row: the
-- caller answers all three NOT_FOUND. A rename into a held name is refused by
-- the handler before this statement runs. Deactivating touches no allocation,
-- so no figure moves.
--
-- updated_at moves only when a column's value does (#137; the row-wise IS NOT
-- as in UpdateExpense), bucket included, so a {} or a resend of the stored
-- values, a bucket equal to the stored one among them, is a no-op (BOOTSTRAP.md
-- section 4), and to the caller's clock (ADR 0006 R2).
-- name: UpdateCategory :one
UPDATE categories SET
    category_display_name = coalesce(sqlc.narg(category_display_name), category_display_name),
    active                = coalesce(CAST(sqlc.narg(active) AS INTEGER_NULLBOOL), active),
    bucket                = coalesce(sqlc.narg(bucket), bucket),
    updated_at            = CASE WHEN (category_display_name, active, bucket)
                                      IS NOT (
                                          coalesce(sqlc.narg(category_display_name), category_display_name),
                                          coalesce(CAST(sqlc.narg(active) AS INTEGER_NULLBOOL), active),
                                          coalesce(sqlc.narg(bucket), bucket)
                                      )
                                 THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;

-- The first statement of a delete, in the delete's own transaction (BEGIN
-- IMMEDIATE, so the one writer holds everything it reads until commit): answers
-- whether the row is deleted already. The guards that follow (CategoryHeldElsewhere,
-- and CategoryHasExpenses in expense.sql) are separate statements in the same
-- transaction, and what they read cannot change before the write (BOOTSTRAP.md
-- section 4, #130 C8). Another Household's or an unknown id is no row. This is
-- the one place that reads a deleted Category on purpose.
-- name: GetCategoryState :one
SELECT deleted_at FROM categories
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);

-- The in-use guard (#130 C8, R9): does the Category hold an allocation, a
-- non-null amount, in any Budget Period but the current one? Any Period's
-- amount counts: a Category an earlier Period holds an amount for is part of that
-- Period's record. Run after GetCategoryState, in the same transaction, and never
-- inside the UPDATE.
-- name: CategoryHeldElsewhere :one
SELECT CAST(EXISTS (
    SELECT 1 FROM allocations
    WHERE household_id = sqlc.arg(household_id)
      AND category_id = sqlc.arg(category_id)
      AND year_month <> sqlc.arg(year_month)
      AND allocation IS NOT NULL
) AS BOOLEAN) AS held;

-- A soft delete (BOOTSTRAP.md section 4), as SoftDeletePocket: the row stays, the first
-- deleted_at is kept, and updated_at moves only for the statement that did the
-- work. Called only after GetCategoryState and a clear guard. It touches no
-- allocation: a delete drops the Category out of every figure because reads join
-- live Categories, and a put-back brings the figures back exactly.
-- name: SoftDeleteCategory :execrows
UPDATE categories SET
    deleted_at = coalesce(deleted_at, CAST(sqlc.arg(now) AS TEXT_INSTANT)),
    updated_at = CASE WHEN deleted_at IS NULL THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);

-- The Undo of SoftDeleteCategory, as PutBackPocket: clears deleted_at and
-- returns the row, active as it was. Idempotent (a live Category is a row and
-- comes back unchanged). Another Household's or an unknown id is no row.
-- A held name is what re-entering the partial unique name index would trip: the
-- handler looks the name up first, inside the transaction, and answers
-- NAME_TAKEN with the row still deleted (the index is the backstop). This
-- statement writes no allocation: the handler carries the Category forward after it, in the same
-- transaction (budget.CarryCategoryForward).
-- name: PutBackCategory :one
UPDATE categories SET
    deleted_at = NULL,
    updated_at = CASE WHEN deleted_at IS NOT NULL THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id)
RETURNING *;

-- Is the name held by a live Category of the Household other than except_id,
-- across both buckets? The same comparison as categories_household_name_idx,
-- asked inside the writer's own transaction before the write that would trip the
-- index (docs/adr/go/0006, Mechanics). A create passes its own id as except_id.
-- name: CategoryNameHeld :one
SELECT CAST(EXISTS (
    SELECT 1 FROM categories
    WHERE household_id = sqlc.arg(household_id)
      AND lower(category_display_name) = lower(sqlc.arg(name))
      AND id <> sqlc.arg(except_id)
      AND deleted_at IS NULL
) AS BOOLEAN) AS held;

-- Does any Category, of any Household and in any state, hold the id? The one
-- read in this file not scoped to a Household, because the primary key is not;
-- it answers nothing but whether the id is spoken for.
-- name: CategoryIDHeld :one
SELECT CAST(EXISTS (SELECT 1 FROM categories WHERE id = sqlc.arg(id)) AS BOOLEAN) AS held;

-- The name a deleted Category will be put back under: the one it holds.
-- name: GetCategoryName :one
SELECT category_display_name FROM categories
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);
