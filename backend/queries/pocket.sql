-- Pockets (PRD S10). Tenant-scoped in SQL: every statement filters on the
-- authenticated User's household_id, never anything the request supplied
-- (BOOTSTRAP.md section 4).

-- Every Pocket not deleted, inactive ones included. created_at then id: a
-- rename or a deactivation must not reshuffle the list, and the order is
-- independent of the database's collation.
-- name: ListPockets :many
SELECT * FROM pockets
WHERE household_id = sqlc.arg(household_id) AND deleted_at IS NULL
ORDER BY created_at, id;

-- ON CONFLICT (id) arbitrates the primary key only: a row back is a create, no
-- row is the id already being held (see GetLivePocket). A name clash is not
-- arbitrated: the handler checks the name inside the transaction first, and
-- pockets_household_name_idx is the backstop (a 500, never a guessed
-- NAME_TAKEN).
-- name: CreatePocket :one
INSERT INTO pockets (id, household_id, pocket_display_name, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(pocket_display_name), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- The read-back of a create that found its id taken: a replay when the row is
-- the caller's own live Pocket, and no row for anything else (another
-- Household's, or a deleted one).
-- name: GetLivePocket :one
SELECT * FROM pockets
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- Merge semantics (BOOTSTRAP.md section 4): a NULL argument leaves its column alone,
-- in one statement, so a rename and a deactivation sent by two writers both
-- land. Both arguments are sqlc.narg so that a false for active is a value
-- and not "absent". Neither column is nullable, so coalesce cannot be mistaken
-- for "clear". A row that is another Household's, unknown or deleted is no row:
-- the caller answers all three NOT_FOUND. A rename into a held name is refused
-- by the handler before this statement runs.
--
-- updated_at moves only when a column's value does (#137; the row-wise IS NOT
-- as in UpdateExpense), so a {} or a resend of the stored values is a no-op
-- (BOOTSTRAP.md section 4), and to the caller's clock (ADR 0006 R2).
-- name: UpdatePocket :one
UPDATE pockets SET
    pocket_display_name = coalesce(sqlc.narg(pocket_display_name), pocket_display_name),
    active              = coalesce(CAST(sqlc.narg(active) AS INTEGER_NULLBOOL), active),
    updated_at          = CASE WHEN (pocket_display_name, active)
                                    IS NOT (
                                        coalesce(sqlc.narg(pocket_display_name), pocket_display_name),
                                        coalesce(CAST(sqlc.narg(active) AS INTEGER_NULLBOOL), active)
                                    )
                               THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;

-- A soft delete (BOOTSTRAP.md section 4): the row stays. Idempotent on the caller's own
-- Pocket and keeping the FIRST deletion instant, in one statement: coalesce
-- leaves an existing deleted_at alone, and updated_at moves only when this
-- statement is the one that deleted (a repeat changes no column). A row that
-- is another Household's or unknown is no row, and the caller answers NOT_FOUND;
-- a deleted one of the caller's own is a row, which is what makes a repeat a
-- success. No hard-delete statement exists in this directory, on purpose.
--
-- The guards are NOT here: the handler calls this last, in one write transaction
-- (BEGIN IMMEDIATE, so what the guards read cannot change before this write), of
-- statements in this order (BOOTSTRAP.md section 4): GetLiveHouseholdID,
-- GetPocketState, then the guards: OtherActivePocketExists (409 LAST_POCKET) and
-- PocketHasExpenses (409 POCKET_IN_USE, any Expense, live or deleted), then this
-- write. An Expense create runs in a write transaction too, so one that
-- committed before the delete is seen by the guard, and one that comes after
-- finds the Pocket deleted and is refused.
-- name: SoftDeletePocket :execrows
UPDATE pockets SET
    deleted_at = coalesce(deleted_at, CAST(sqlc.arg(now) AS TEXT_INSTANT)),
    updated_at = CASE WHEN deleted_at IS NULL THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);

-- The Undo of SoftDeletePocket: clears deleted_at and returns the row, active
-- as it was. Idempotent: a Pocket that is not deleted is a row and comes back
-- unchanged (updated_at moves only when this statement restored). A row that is
-- another Household's or unknown is no row. A held name is what re-entering the
-- partial unique index would trip: the handler looks the name up first, inside
-- the transaction, and answers NAME_TAKEN with the row still deleted (two
-- restores into one name are serialised by the one writer, so the second finds
-- the first's row, and the index is only the backstop).
-- name: RestorePocket :one
UPDATE pockets SET
    deleted_at = NULL,
    updated_at = CASE WHEN deleted_at IS NOT NULL THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id)
RETURNING *;

-- The Household's own row, read FIRST by every writer that can take a Pocket out
-- of the active set (delete, and PATCH with active = false), and by the currency
-- change (PATCH /household, #140 R12): "a Household always keeps one active
-- Pocket" (PRD S10, R1 of #140) is a count over several rows, and under the one
-- writer the count that follows this read is the count the write sees. No row is
-- a Household that is gone, which a live session cannot have.
-- name: GetLiveHouseholdID :one
SELECT id FROM households
WHERE id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- The Pocket's own row, after GetLiveHouseholdID, and what the writer decides
-- on: deleted or live, active or not. Another Household's or an unknown id is
-- no row (404). This is the one read of a deleted Pocket on purpose, because
-- deleting a deleted one is the idempotent success and is never refused.
-- name: GetPocketState :one
SELECT deleted_at, active FROM pockets
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);

-- Does the Household hold an active, live Pocket other than this one? A SEPARATE
-- statement run after GetLiveHouseholdID, never part of the write (see the
-- comment on SoftDeletePocket). False means removing this Pocket would leave
-- none: 409 LAST_POCKET.
-- name: OtherActivePocketExists :one
SELECT CAST(EXISTS (
    SELECT 1 FROM pockets
    WHERE household_id = sqlc.arg(household_id)
      AND id <> sqlc.arg(id)
      AND active = 1
      AND deleted_at IS NULL
) AS BOOLEAN) AS other_exists;

-- Is the name held by a live Pocket of the Household other than except_id?
-- The same comparison as pockets_household_name_idx (the lower() of the name,
-- live rows only), asked inside the writer's own transaction before the write
-- that would trip the index, so NAME_TAKEN is decided by a read and the index is
-- only the backstop (docs/adr/go/0006, Mechanics). A create passes its own id as
-- except_id, so a replay of it is not a clash with itself.
-- name: PocketNameHeld :one
SELECT CAST(EXISTS (
    SELECT 1 FROM pockets
    WHERE household_id = sqlc.arg(household_id)
      AND lower(pocket_display_name) = lower(sqlc.arg(name))
      AND id <> sqlc.arg(except_id)
      AND deleted_at IS NULL
) AS BOOLEAN) AS held;

-- Does any Pocket, of any Household and in any state, hold the id? An id names
-- one Pocket for ever, so a create under a held id that is not the caller's own
-- live Pocket is ID_TAKEN. The one read in this file that is not scoped to a
-- Household, because the primary key is not, and it answers nothing but whether
-- the id is spoken for.
-- name: PocketIDHeld :one
SELECT CAST(EXISTS (SELECT 1 FROM pockets WHERE id = sqlc.arg(id)) AS BOOLEAN) AS held;

-- The name a deleted Pocket will be restored under: the one it holds. Any state,
-- scoped to the Household, like GetPocketState.
-- name: GetPocketName :one
SELECT pocket_display_name FROM pockets
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);
