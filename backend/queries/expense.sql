-- Expenses (PRD E1 to E10). Tenant-scoped in SQL: every statement filters on the
-- authenticated User's household_id, never anything the request supplied
-- (BOOTSTRAP.md section 4). No statement here hard-deletes, on purpose.

-- ---- the create ------------------------------------------------------------
--
-- A create is one write transaction (BEGIN IMMEDIATE) of statements in this
-- order (BOOTSTRAP.md section 4, "Idempotent create"; #140 X4): GetLiveExpense,
-- then GetHouseholdCurrency, GetLivePocketActive, GetLiveCategoryActive and
-- GetLiveUserID as the body needs them, then CreateExpense. Under the one writer
-- what a statement reads cannot change before the ones after it, so there is no
-- lock to take and no order to keep for the sake of one.
--
-- Each check is its own statement because "no row" is the refusal: the
-- liveness predicate is in the statement, so a writer that comes after a delete
-- finds the row deleted and refuses, and one that came first is seen by the
-- delete's guard.

-- The read-back of a create: the caller's own live Expense is a replay, and no
-- row is anything else (another Household's, or a deleted one). The edit reads
-- the Expense it is about to change with the same statement.
-- name: GetLiveExpense :one
SELECT * FROM expenses
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- The reporting_currency an Expense is stamped with, and the same Household
-- read the currency change decides on (CURRENCY_LOCKED): read in the same write
-- transaction as the create or the change, so one cannot slip between the
-- other's read and write.
-- name: GetHouseholdCurrency :one
SELECT reporting_currency FROM households
WHERE id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- The Pocket an Expense names, checked in the statement that says it is the
-- caller's own and live (BOOTSTRAP.md section 4). active says whether it is
-- still offered for new capture. No row is unknown, another Household's or
-- deleted: one answer.
-- name: GetLivePocketActive :one
SELECT active FROM pockets
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- The same for a Category.
-- name: GetLiveCategoryActive :one
SELECT active FROM categories
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- The same for the User an Expense is attributed to (ownership).
-- name: GetLiveUserID :one
SELECT id FROM users
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- ON CONFLICT (id) arbitrates the primary key only: a row back is a create, and
-- no row is the id already being held, which the caller reads back. The
-- references were checked before this statement, so no row here never means "a reference failed"
-- (#140 X4: an INSERT ... SELECT that checked its references would make
-- ErrNoRows mean two things). captured_at, created_at and updated_at are the
-- caller's clock, one value for the three (ADR 0006 R2). currency is the
-- Household's, read under the lock above.
-- name: CreateExpense :one
INSERT INTO expenses (
    id, household_id, occurred_on, occurred_time, captured_at, amount, currency,
    pocket_id, category_id, description, ownership, owner_user_id, created_at, updated_at
) VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(occurred_on), sqlc.narg(occurred_time), sqlc.arg(now),
    sqlc.arg(amount), sqlc.arg(currency), sqlc.arg(pocket_id), sqlc.narg(category_id),
    sqlc.narg(description), sqlc.arg(ownership), sqlc.narg(owner_user_id), sqlc.arg(now), sqlc.arg(now)
)
ON CONFLICT (id) DO NOTHING
RETURNING *;

-- ---- the edit -------------------------------------------------------------
--
-- A PATCH is one write transaction of statements in this order (BOOTSTRAP.md
-- section 4, "Updates are PATCH"; #140 X9): GetLiveExpense, then, for each
-- reference the body CHANGES, GetHouseholdCurrency, GetLivePocketActive,
-- GetLiveCategoryActive and GetLiveUserID in that order, then UpdateExpense. A
-- reference the body leaves as stored is not looked at.
--
-- The merge itself does not need the read: UpdateExpense is one statement of
-- coalesce and flags, so two writers of different columns both land. The read is
-- for the decision made BEFORE it, "is this reference different from the stored
-- one", which holds until the write because the transaction owns the one
-- writer from BEGIN.

-- Merge semantics: a NULL argument leaves a column alone (coalesce) where the
-- column cannot be cleared, and a column that can (occurred_time, category_id,
-- description, owner_user_id) takes an explicit set flag beside its value, which
-- is NULL for a clear. One statement, so two writers of different columns both
-- land and the last write to one wins; never a read-modify-write.
--
-- updated_at moves only when something does (#140 R9; the other PATCHes' no-op
-- is #137's): the row-wise IS NOT compares what is stored with what the SET list
-- is about to store, NULLs included (IS NOT treats two NULLs as equal, which is
-- what a no-op needs). The statement still answers the
-- row on a no-op, so no row can only mean "not the caller's, or deleted".
-- name: UpdateExpense :one
UPDATE expenses SET
    amount        = coalesce(sqlc.narg(amount), amount),
    occurred_on   = coalesce(sqlc.narg(occurred_on), occurred_on),
    occurred_time = CASE WHEN CAST(sqlc.arg(set_occurred_time) AS BOOLEAN)
                         THEN sqlc.narg(occurred_time) ELSE occurred_time END,
    pocket_id     = coalesce(CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID), pocket_id),
    category_id   = CASE WHEN CAST(sqlc.arg(set_category_id) AS BOOLEAN)
                         THEN CAST(sqlc.narg(category_id) AS TEXT_NULLUUID) ELSE category_id END,
    description   = CASE WHEN CAST(sqlc.arg(set_description) AS BOOLEAN)
                         THEN sqlc.narg(description) ELSE description END,
    ownership     = coalesce(sqlc.narg(ownership), ownership),
    owner_user_id = CASE WHEN CAST(sqlc.arg(set_owner_user_id) AS BOOLEAN)
                         THEN CAST(sqlc.narg(owner_user_id) AS TEXT_NULLUUID) ELSE owner_user_id END,
    updated_at    = CASE WHEN (amount, occurred_on, occurred_time, pocket_id, category_id, description, ownership, owner_user_id)
                              IS NOT (
                                  coalesce(sqlc.narg(amount), amount),
                                  coalesce(sqlc.narg(occurred_on), occurred_on),
                                  CASE WHEN CAST(sqlc.arg(set_occurred_time) AS BOOLEAN)
                                       THEN sqlc.narg(occurred_time) ELSE occurred_time END,
                                  coalesce(CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID), pocket_id),
                                  CASE WHEN CAST(sqlc.arg(set_category_id) AS BOOLEAN)
                                       THEN CAST(sqlc.narg(category_id) AS TEXT_NULLUUID) ELSE category_id END,
                                  CASE WHEN CAST(sqlc.arg(set_description) AS BOOLEAN)
                                       THEN sqlc.narg(description) ELSE description END,
                                  coalesce(sqlc.narg(ownership), ownership),
                                  CASE WHEN CAST(sqlc.arg(set_owner_user_id) AS BOOLEAN)
                                       THEN CAST(sqlc.narg(owner_user_id) AS TEXT_NULLUUID) ELSE owner_user_id END
                              )
                         THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL
RETURNING *;

-- ---- the list --------------------------------------------------------------
--
-- Newest first, keyset-paged (#140 R7). The order is occurred_on DESC, then the
-- effective time DESC, then captured_at DESC, then id DESC, so a page boundary
-- is exact, and it is Go's to apply (expense/list.go, ADR 0006): the effective
-- time depends on the Household's mutable day_starts_at and the User's zone and
-- is computed there, with the period package, as every other Period Day figure
-- is. It is never stored, shown or indexed.
--
-- What SQL does is page by WHOLE occurred_on days and nothing finer. It names
-- the newest day_limit days, at or before on_or_before, that hold a live row,
-- and answers every live row of them: a day is never cut to a row limit, so
-- Go always sorts a complete day. The caller asks for the page size plus two
-- days, which is enough whatever the cursor's day has left: each day named
-- holds at least one row, the cursor's day may have none after the cursor, and
-- a page needs one row more than it shows. The index
-- (household_id, occurred_on DESC, captured_at DESC, id DESC) WHERE
-- deleted_at IS NULL serves both the day lookup and the row read.
--
-- The cursor's date is on_or_before (the caller passes a date past every
-- Expense for a first page); the rows of that day already shown come back too,
-- and Go drops them by the cursor's tuple.
-- The optional filters (#192, PRD E11): category_id, pocket_id and the Period's
-- window (starts_on, ends_on, both inclusive). A NULL one filters nothing, so
-- one statement serves every combination; a value is canonical lowercase text
-- bound through the same TEXT_NULLUUID the keyset uses. The day lookup carries
-- the same predicates as the row read, so a page's days are days that have a
-- matching Expense and limit counts those. household_id sits in both WHEREs and
-- is never optional: an id naming nothing in this Household is no row.
--
-- The search (#309, PRD E12): q is the caller's trimmed text, NULL for none, and
-- a row matches when it is contained, case-insensitively, in the description or
-- in the Category's, the Pocket's or (sole_owner only) the owner's name, or when
-- amount_pos / amount_neg, the whole units q spells in either sign, are the
-- amount (the handler fills them for an all-digit q only). INSTR(LOWER(..),
-- LOWER(..)) and not LIKE: no wildcard to escape, and LOWER folds ASCII only,
-- which is the documented limit. The names are correlated EXISTS inside the q
-- predicate and not joins, so a read with q NULL is the filters' own plan plus a
-- NULL check, and an Expense with no Category or no owner is not dropped. Every
-- subquery carries household_id. An inactive or deleted Category or Pocket still
-- names its Expenses. A NULL column makes INSTR NULL, which is no match and never
-- an error.
-- name: ListExpenses :many
SELECT e.* FROM expenses e
WHERE e.household_id = sqlc.arg(household_id)
  AND e.deleted_at IS NULL
  AND (CAST(sqlc.narg(category_id) AS TEXT_NULLUUID) IS NULL OR e.category_id = CAST(sqlc.narg(category_id) AS TEXT_NULLUUID))
  AND (CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID) IS NULL OR e.pocket_id = CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID))
  AND (CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING) IS NULL OR e.occurred_on >= CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING))
  AND (CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING) IS NULL OR e.occurred_on <= CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING))
  AND (CAST(sqlc.narg(q) AS TEXT_NULLSTRING) IS NULL
       OR INSTR(LOWER(e.description), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0
       OR EXISTS (SELECT 1 FROM categories c
                  WHERE c.household_id = e.household_id AND c.id = e.category_id
                    AND INSTR(LOWER(c.category_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0)
       OR EXISTS (SELECT 1 FROM pockets p
                  WHERE p.household_id = e.household_id AND p.id = e.pocket_id
                    AND INSTR(LOWER(p.pocket_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0)
       OR (e.ownership = 'sole_owner' AND EXISTS (SELECT 1 FROM users u
                  WHERE u.household_id = e.household_id AND u.id = e.owner_user_id
                    AND INSTR(LOWER(u.user_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0))
       OR e.amount = CAST(sqlc.narg(amount_pos) AS INTEGER_MONEY)
       OR e.amount = CAST(sqlc.narg(amount_neg) AS INTEGER_MONEY))
  AND e.occurred_on IN (
      SELECT d.occurred_on FROM expenses d
      WHERE d.household_id = sqlc.arg(household_id)
        AND d.deleted_at IS NULL
        AND (CAST(sqlc.narg(category_id) AS TEXT_NULLUUID) IS NULL OR d.category_id = CAST(sqlc.narg(category_id) AS TEXT_NULLUUID))
        AND (CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID) IS NULL OR d.pocket_id = CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID))
        AND (CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING) IS NULL OR d.occurred_on >= CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING))
        AND (CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING) IS NULL OR d.occurred_on <= CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING))
        AND (CAST(sqlc.narg(q) AS TEXT_NULLSTRING) IS NULL
             OR INSTR(LOWER(d.description), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0
             OR EXISTS (SELECT 1 FROM categories c
                        WHERE c.household_id = d.household_id AND c.id = d.category_id
                          AND INSTR(LOWER(c.category_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0)
             OR EXISTS (SELECT 1 FROM pockets p
                        WHERE p.household_id = d.household_id AND p.id = d.pocket_id
                          AND INSTR(LOWER(p.pocket_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0)
             OR (d.ownership = 'sole_owner' AND EXISTS (SELECT 1 FROM users u
                        WHERE u.household_id = d.household_id AND u.id = d.owner_user_id
                          AND INSTR(LOWER(u.user_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0))
             OR d.amount = CAST(sqlc.narg(amount_pos) AS INTEGER_MONEY)
             OR d.amount = CAST(sqlc.narg(amount_neg) AS INTEGER_MONEY))
        AND d.occurred_on <= sqlc.arg(on_or_before)
      GROUP BY d.occurred_on
      ORDER BY d.occurred_on DESC
      LIMIT sqlc.arg(day_limit)
  )
ORDER BY e.occurred_on DESC, e.captured_at DESC, e.id DESC;

-- ---- the uncategorised list and its count -----------------------------------
--
-- GET /expenses?uncategorised=true (#140 R8): ListExpenses with one more
-- predicate, `category_id IS NULL`, in the day lookup and in the row read, and
-- everything else the same (the whole days, the order Go applies, the keyset), so
-- a cursor from either list resumes in the other. It takes the Pocket and Period
-- filters of ListExpenses (#192) and not a Category one: `category_id` beside
-- `uncategorised=true` is refused before any statement runs. A statement of its
-- own and not a boolean argument on ListExpenses, on purpose: the predicate has
-- to be a literal in the text for the planner to choose the partial index
-- (household_id, occurred_on DESC, id DESC) WHERE deleted_at IS NULL AND
-- category_id IS NULL (expenses_household_uncategorised_idx), which a prepared
-- statement's generic plan, with the flag as a parameter, cannot promise. Keep
-- the two bodies in step; the search (#309) is the same minus the Category's name,
-- which this list has none of to match.
-- name: ListUncategorisedExpenses :many
SELECT e.* FROM expenses e
WHERE e.household_id = sqlc.arg(household_id)
  AND e.deleted_at IS NULL
  AND e.category_id IS NULL
  AND (CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID) IS NULL OR e.pocket_id = CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID))
  AND (CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING) IS NULL OR e.occurred_on >= CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING))
  AND (CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING) IS NULL OR e.occurred_on <= CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING))
  AND (CAST(sqlc.narg(q) AS TEXT_NULLSTRING) IS NULL
       OR INSTR(LOWER(e.description), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0
       OR EXISTS (SELECT 1 FROM pockets p
                  WHERE p.household_id = e.household_id AND p.id = e.pocket_id
                    AND INSTR(LOWER(p.pocket_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0)
       OR (e.ownership = 'sole_owner' AND EXISTS (SELECT 1 FROM users u
                  WHERE u.household_id = e.household_id AND u.id = e.owner_user_id
                    AND INSTR(LOWER(u.user_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0))
       OR e.amount = CAST(sqlc.narg(amount_pos) AS INTEGER_MONEY)
       OR e.amount = CAST(sqlc.narg(amount_neg) AS INTEGER_MONEY))
  AND e.occurred_on IN (
      SELECT d.occurred_on FROM expenses d
      WHERE d.household_id = sqlc.arg(household_id)
        AND d.deleted_at IS NULL
        AND d.category_id IS NULL
        AND (CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID) IS NULL OR d.pocket_id = CAST(sqlc.narg(pocket_id) AS TEXT_NULLUUID))
        AND (CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING) IS NULL OR d.occurred_on >= CAST(sqlc.narg(starts_on) AS TEXT_NULLSTRING))
        AND (CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING) IS NULL OR d.occurred_on <= CAST(sqlc.narg(ends_on) AS TEXT_NULLSTRING))
        AND (CAST(sqlc.narg(q) AS TEXT_NULLSTRING) IS NULL
             OR INSTR(LOWER(d.description), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0
             OR EXISTS (SELECT 1 FROM pockets p
                        WHERE p.household_id = d.household_id AND p.id = d.pocket_id
                          AND INSTR(LOWER(p.pocket_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0)
             OR (d.ownership = 'sole_owner' AND EXISTS (SELECT 1 FROM users u
                        WHERE u.household_id = d.household_id AND u.id = d.owner_user_id
                          AND INSTR(LOWER(u.user_display_name), LOWER(CAST(sqlc.narg(q) AS TEXT_NULLSTRING))) > 0))
             OR d.amount = CAST(sqlc.narg(amount_pos) AS INTEGER_MONEY)
             OR d.amount = CAST(sqlc.narg(amount_neg) AS INTEGER_MONEY))
        AND d.occurred_on <= sqlc.arg(on_or_before)
      GROUP BY d.occurred_on
      ORDER BY d.occurred_on DESC
      LIMIT sqlc.arg(day_limit)
  )
ORDER BY e.occurred_on DESC, e.captured_at DESC, e.id DESC;

-- The Household's day_starts_at, which the list's effective time is an offset
-- from, and its period_start_day, which cuts the window of the `period` filter
-- (#192) as the dashboard cuts it. Not filtered on deleted_at, as the join it
-- replaces was not. The id is the authenticated User's household_id, never the
-- request's.
-- name: GetHouseholdListSettings :one
SELECT day_starts_at, period_start_day FROM households
WHERE id = sqlc.arg(household_id);

-- How many live Expenses of the Household have no Category: the figure behind
-- "Needs a category (N)", independent of the page and the filter. Derived on
-- every read (N5), never stored. Served by the same partial index.
-- name: CountUncategorisedExpenses :one
SELECT count(*) FROM expenses
WHERE household_id = sqlc.arg(household_id)
  AND deleted_at IS NULL
  AND category_id IS NULL;

-- ---- delete, the Recycle Bin and put-back ----------------------------------
--
-- A soft delete: the row stays and the bin never empties (#140 R11). No
-- statement in this file hard-deletes, on purpose.

-- The delete is ONE statement, no transaction of its own: nothing references
-- an Expense, so no guard applies and nothing needs protecting. Idempotent on
-- the caller's own Expense and keeping the FIRST deletion instant, as a
-- Pocket's: coalesce leaves an existing deleted_at alone, and updated_at moves
-- only when this statement is the one that deleted (a repeat changes no
-- column). A row that is another Household's or unknown is no row (0 rows
-- affected), and the caller answers NOT_FOUND; a deleted one of the caller's own
-- is a row, which is what makes a repeat a success. A concurrent PATCH is
-- serialised with it by the one writer, and this UPDATE then runs on the row's
-- new version, which is the delete the caller asked for.
-- name: SoftDeleteExpense :execrows
UPDATE expenses SET
    deleted_at = coalesce(deleted_at, CAST(sqlc.arg(now) AS TEXT_INSTANT)),
    updated_at = CASE WHEN deleted_at IS NULL THEN CAST(sqlc.arg(now) AS TEXT_INSTANT) ELSE updated_at END
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);

-- The Recycle Bin (GET /expenses?deleted=true): only the Household's deleted
-- Expenses, deleted_at DESC then id DESC, keyset-paged. The order is declared,
-- and ends in id so a page boundary is exact over rows deleted in one instant.
-- deleted_at is an instant in the one stored form (UTC, to the millisecond), so
-- its text order is its time order, and the cursor carries it.
--
-- The keyset is one row comparison, (deleted_at, id) < (cursor), with an absent
-- cursor standing for the top of the order (the last instant the form can hold
-- and the greatest id). It is NOT written as `deleted_at < x OR id < y`, which
-- looks equivalent and is not: it would read every deleted row below the cursor
-- before it sorted them. As a row comparison the bound is taken on deleted_at,
-- and expenses_household_bin_idx (household_id, deleted_at DESC) WHERE
-- deleted_at IS NOT NULL serves the walk. `deleted_at IS NOT NULL` is a literal
-- in the text, so the index's predicate is provable. page_size is the page plus
-- one.
-- name: ListDeletedExpenses :many
SELECT * FROM expenses
WHERE household_id = sqlc.arg(household_id)
  AND deleted_at IS NOT NULL
  AND (deleted_at, id) < (
        coalesce(CAST(sqlc.narg(after_deleted_at) AS TEXT_INSTANT), '9999-12-31T23:59:59.999Z'),
        coalesce(CAST(sqlc.narg(after_id) AS TEXT_NULLUUID), 'ffffffff-ffff-ffff-ffff-ffffffffffff')
  )
ORDER BY deleted_at DESC, id DESC
LIMIT sqlc.arg(page_size);

-- A put-back is one write transaction of statements in this order (#140 X10,
-- X11): GetExpense, then, only when the Expense is deleted, GetLivePocketActive
-- and GetLiveCategoryActive (the create's own statements, the Pocket first), then
-- PutBackExpense. There is no Household read: a put-back reads no currency (the
-- Expense already carries its own) and changes no Pocket or Category.

-- The Expense in ANY state, scoped by household_id. This is the one read of a
-- deleted Expense besides the bin, on purpose: putting back a live one is the
-- idempotent success and a deleted one is what is being put back. No row is
-- unknown or another Household's.
-- name: GetExpense :one
SELECT * FROM expenses
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id);

-- The Undo of SoftDeleteExpense: clears deleted_at and returns the row, every
-- other column as it was. Called only for a row GetExpense found deleted, with
-- its references checked, so no row here would be a statement that disagrees with
-- its own read. updated_at is the caller's clock and moves
-- because this statement did the work.
-- name: PutBackExpense :one
UPDATE expenses SET
    deleted_at = NULL,
    updated_at = sqlc.arg(now)
WHERE id = sqlc.arg(id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NOT NULL
RETURNING *;

-- ---- the default Pocket ----------------------------------------------------

-- The Pocket capture offers first (#140 R3): that of the Household's most recent
-- live Expense by captured_at whose Pocket is active and live. Derived on read;
-- no row is no default. Served by (household_id, captured_at DESC) WHERE live.
-- name: LastUsedPocket :one
SELECT e.pocket_id
FROM expenses e
JOIN pockets p ON p.household_id = e.household_id AND p.id = e.pocket_id
WHERE e.household_id = sqlc.arg(household_id)
  AND e.deleted_at IS NULL
  AND p.active = 1
  AND p.deleted_at IS NULL
ORDER BY e.captured_at DESC, e.id DESC
LIMIT 1;

-- ---- the guards ------------------------------------------------------------
--
-- Each is a SEPARATE statement, run in the writer's own transaction before the
-- write it guards (BOOTSTRAP.md section 4). Deleted rows count: the Recycle Bin
-- never empties, and a deleted Expense still labels its Pocket and Category and
-- is in the currency it was recorded in.

-- Does any Expense, live or deleted, reference the Pocket? POCKET_IN_USE.
-- Served by (household_id, pocket_id).
-- name: PocketHasExpenses :one
SELECT CAST(EXISTS (
    SELECT 1 FROM expenses
    WHERE household_id = sqlc.arg(household_id) AND pocket_id = sqlc.arg(pocket_id)
) AS BOOLEAN) AS in_use;

-- Does any Expense, live or deleted, reference the Category? CATEGORY_IN_USE.
-- Served by (household_id, category_id) WHERE category_id IS NOT NULL.
-- name: CategoryHasExpenses :one
SELECT CAST(EXISTS (
    SELECT 1 FROM expenses
    WHERE household_id = sqlc.arg(household_id) AND category_id = sqlc.arg(category_id)
) AS BOOLEAN) AS in_use;

-- Does the Household hold any Expense, live or deleted? CURRENCY_LOCKED.
-- Served by the leading household_id of any of the table's indexes.
-- name: HouseholdHasExpenses :one
SELECT CAST(EXISTS (
    SELECT 1 FROM expenses WHERE household_id = sqlc.arg(household_id)
) AS BOOLEAN) AS holds;
