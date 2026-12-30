-- Budgets (PRD S9, S12, S13). Tenant-scoped in SQL: every statement filters on
-- the authenticated User's household_id, never anything the request supplied
-- (BOOTSTRAP.md section 4). year_month is the Budget Period's label, derived by the
-- period package from the User's Today; nothing here works out a date.

-- Whether the Period has been materialised. A request that finds it writes
-- nothing, so only the first request after a boundary pays for the copy.
-- name: BudgetExists :one
SELECT CAST(EXISTS (
    SELECT 1 FROM budgets
    WHERE household_id = sqlc.arg(household_id) AND year_month = sqlc.arg(year_month)
) AS BOOLEAN) AS present;

-- The materialisation marker. ON CONFLICT DO NOTHING, not a SELECT then an
-- INSERT: a row back means THIS request is the materialiser and copies; no row
-- means another request is or was (or the Period was a gap with only its
-- marker), and this one copies only if the Period still holds no Monthly Budget
-- (Materialise), over nothing it holds. Two concurrent first reads are
-- serialised by the one writer: the second runs only once the first has
-- committed or rolled back, and a rollback makes the second the materialiser.
-- The marker and its copy are one transaction (see CopyMonthlyBudgetForward): a
-- marker committed alone would be a Period that looks materialised and is empty.
-- name: InsertBudget :one
INSERT INTO budgets (household_id, year_month, created_at)
VALUES (sqlc.arg(household_id), sqlc.arg(year_month), sqlc.arg(now))
ON CONFLICT (household_id, year_month) DO NOTHING
RETURNING year_month;

-- Where a Period being materialised copies from (PRD S12): the nearest EARLIER
-- Period that holds a Monthly Budget or an allocation, else the nearest LATER
-- one (reachable only after a period_start_day change re-labelled Today, #130
-- C3), else no row (the HAVING: an aggregate would otherwise answer one NULL),
-- which is the Household's first Period. A marker alone is
-- not a source, and a Period whose allocations were all cleared still is (each
-- is "none"). The target is never its own source: the comparisons
-- are strict and the WHERE excludes it, whether or not this request created its marker.
--
-- With a category_id the question is the same for ONE Category (a put-back carrying
-- a Category the Period's copy skipped while it was deleted, #130 C8): the nearest
-- earlier Period that holds an allocation row FOR IT, a Monthly Budget or another
-- Category's row not counting. The Period's copy may have come from a Period that
-- never held the Category (it was deleted there), and "as if it was never deleted"
-- is the Period that did.
--
-- The ORDER BY is the whole choice: earlier Periods first (the comparison is 1),
-- the nearest of them (the greatest label), and with none earlier the nearest
-- later (the least). No row is a Period with no source.
--
-- This is the ONE statement that chooses a source, for the Monthly Budget and the
-- allocations alike, whole Period or one Category. A standing default (Q-17) or an
-- annual plan (Q-20) would be consulted here, first, and no stored row would change.
-- name: CopySource :one
SELECT b.year_month
FROM budgets b
WHERE b.household_id = sqlc.arg(household_id) AND b.year_month <> sqlc.arg(year_month)
  AND CASE WHEN CAST(sqlc.narg(category_id) AS TEXT_NULLUUID) IS NULL
        THEN (EXISTS (SELECT 1 FROM monthly_budgets m WHERE m.household_id = b.household_id AND m.year_month = b.year_month)
           OR EXISTS (SELECT 1 FROM allocations x WHERE x.household_id = b.household_id AND x.year_month = b.year_month))
        ELSE EXISTS (SELECT 1 FROM allocations x WHERE x.household_id = b.household_id AND x.year_month = b.year_month
                       AND x.category_id = CAST(sqlc.narg(category_id) AS TEXT_NULLUUID))
      END
ORDER BY (b.year_month < sqlc.arg(year_month)) DESC,
         CASE WHEN b.year_month < sqlc.arg(year_month) THEN b.year_month END DESC,
         b.year_month ASC
LIMIT 1;

-- Carries the Monthly Budget from the source into the Period being materialised,
-- as it stands (PRD S12). Nothing when the source holds none, and nothing when
-- the Period already holds a Monthly Budget (ON CONFLICT: a copy never
-- overwrites, and two requests that meet on a gap leave one row).
-- name: CopyMonthlyBudgetForward :execrows
INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at)
SELECT m.household_id, sqlc.arg(year_month), m.monthly_budget, CAST(sqlc.arg(now) AS TEXT_INSTANT)
FROM monthly_budgets m
WHERE m.household_id = sqlc.arg(household_id) AND m.year_month = sqlc.arg(source)
ON CONFLICT (household_id, year_month) DO NOTHING;

-- Carries every allocation from the source into the Period being materialised,
-- as it stands: only the non-null ones (a Category whose allocation is "none" has
-- nothing to carry), and only Categories that
-- are not deleted, inactive ones included, so deactivating changes no figure
-- (#130 C8). A delete of a Category and this copy cannot interleave: both run in
-- a write transaction, and the one writer serialises them.
--
-- With a category_id it carries that Category alone, which is what a put-back does
-- (the source then comes from CopySource with the same category_id): the same
-- rule, so there is one place that decides what a Period starts with. A Category
-- that already has a row in the Period is left alone (nothing to carry: it was
-- deleted and put back within the Period, or the copy already took it), and ON
-- CONFLICT DO NOTHING on the natural key covers a copy and a put-back that meet on
-- the same row, so the second writes nothing and fails nothing.
-- name: CopyAllocationsForward :execrows
INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at)
SELECT c.household_id, sqlc.arg(year_month), c.id, a.allocation, CAST(sqlc.arg(now) AS TEXT_INSTANT)
FROM allocations a
JOIN categories c ON c.id = a.category_id AND c.household_id = sqlc.arg(household_id) AND c.deleted_at IS NULL
WHERE a.household_id = sqlc.arg(household_id) AND a.year_month = sqlc.arg(source)
  AND a.allocation IS NOT NULL
  AND (CAST(sqlc.narg(category_id) AS TEXT_NULLUUID) IS NULL OR c.id = CAST(sqlc.narg(category_id) AS TEXT_NULLUUID))
  AND NOT EXISTS (SELECT 1 FROM allocations e
                  WHERE e.household_id = c.household_id AND e.year_month = sqlc.arg(year_month) AND e.category_id = c.id)
ON CONFLICT (household_id, year_month, category_id) DO NOTHING;

-- The Period's allocations, for the Categories that are live, active or
-- inactive, non-null only (a Category with none is absent). bucket rides along
-- because the figures sum by it, and the name rides along so the caller can put
-- the rows in the Category list's order (by name, in Go: internal/namesort).
-- c.id keeps the SQL order deterministic.
-- name: CurrentAllocations :many
SELECT c.id AS category_id, c.category_display_name, c.bucket, a.allocation
FROM allocations a
JOIN categories c ON c.id = a.category_id AND c.household_id = sqlc.arg(household_id) AND c.deleted_at IS NULL
WHERE a.household_id = sqlc.arg(household_id) AND a.year_month = sqlc.arg(year_month)
  AND a.allocation IS NOT NULL
ORDER BY c.id;

-- One statement per field, keyed by Period and Category, so two writers of
-- different Categories both land and a second change overwrites the first. The
-- Category must be the Household's own and live, checked in the
-- same statement: zero rows means it is not.
--
-- updated_at moves only when the allocation does (#194, as #137 for the other
-- PATCHes), so resending the stored amount, or none over none, is a no-op. The
-- guard is a CASE, not a WHERE on the DO UPDATE: a WHERE would make a no-op
-- report zero rows, which the caller reads as "not live".
-- name: UpsertAllocation :execrows
INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at)
SELECT c.household_id, sqlc.arg(year_month), c.id, CAST(sqlc.narg(allocation) AS INTEGER_MONEY), CAST(sqlc.arg(now) AS TEXT_INSTANT)
FROM categories c
WHERE c.id = sqlc.arg(category_id) AND c.household_id = sqlc.arg(household_id) AND c.deleted_at IS NULL
ON CONFLICT (household_id, year_month, category_id)
DO UPDATE SET allocation = EXCLUDED.allocation,
              updated_at = CASE WHEN allocations.allocation IS NOT EXCLUDED.allocation
                                THEN EXCLUDED.updated_at ELSE allocations.updated_at END;

-- The Period's Monthly Budget. No row means the Period has no Monthly Budget yet.
-- name: CurrentMonthlyBudget :one
SELECT monthly_budget
FROM monthly_budgets
WHERE household_id = sqlc.arg(household_id) AND year_month = sqlc.arg(year_month);

-- Whether the Period holds a Monthly Budget: what makes it a gap when it does
-- not, and so whether Materialise copies into a Period whose marker exists.
-- name: HasMonthlyBudget :one
SELECT CAST(EXISTS (
    SELECT 1 FROM monthly_budgets
    WHERE household_id = sqlc.arg(household_id) AND year_month = sqlc.arg(year_month)
) AS BOOLEAN) AS present;

-- One statement per field, keyed by the Period, so two writers of different
-- fields both land (BOOTSTRAP.md section 4) and a second change overwrites the first.
-- updated_at moves only when the amount does (#194), so resending it is a no-op.
-- name: UpsertMonthlyBudget :exec
INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at)
VALUES (sqlc.arg(household_id), sqlc.arg(year_month), sqlc.arg(monthly_budget), sqlc.arg(now))
ON CONFLICT (household_id, year_month)
DO UPDATE SET monthly_budget = EXCLUDED.monthly_budget,
              updated_at = CASE WHEN monthly_budgets.monthly_budget IS NOT EXCLUDED.monthly_budget
                                THEN EXCLUDED.updated_at ELSE monthly_budgets.updated_at END;

-- The Periods that hold a Monthly Budget, oldest first (#172): what makes a
-- Period selectable, on Home and in the Budget (the first of them is the
-- earliest Period that can be named), and what marks a gap. "Has a Budget" is a
-- monthly_budgets row and nothing else: the budgets marker exists for a
-- Household's first read, which carries nothing, and an allocation without a
-- Monthly Budget is a gap. Labels sort as dates (YYYY-MM). household_id in SQL
-- like every statement in this file, so another Household's Periods are never listed.
-- name: BudgetedPeriods :many
SELECT m.year_month
FROM monthly_budgets m
WHERE m.household_id = sqlc.arg(household_id)
ORDER BY m.year_month;

-- The Periods that exist after a label, oldest first: those with a materialisation
-- marker, whether or not they hold a Monthly Budget or any allocation. What a
-- Category written into an earlier Period is carried into (#133): a Period that
-- exists has been read, so its own copy has already run and will not run again.
-- Labels sort as dates (YYYY-MM).
-- name: PeriodsAfter :many
SELECT b.year_month
FROM budgets b
WHERE b.household_id = sqlc.arg(household_id) AND b.year_month > sqlc.arg(year_month)
ORDER BY b.year_month;
