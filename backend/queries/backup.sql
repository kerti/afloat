-- Backups (docs/adr/go/0007-backups.md). Every statement below but the first
-- filters on household_id in SQL, as every Household-scoped query does
-- (BOOTSTRAP.md section 4). A Backup holds every row a Household has,
-- soft-deleted ones included, so none of them filters on deleted_at: the Recycle
-- Bin is in the file. The rows come back in no promised order; the writer puts
-- each section into the format's canonical order (contract/backup-format.md).

-- The ONE named exception to the tenancy rule (ADR 0007, "Exceptions to the
-- rules"): the scheduler's list of every Household takes no household_id, as the
-- two Invitation token lookups are the exception in BOOTSTRAP.md section 5.1.2.
-- It returns ids and nothing else, and every statement after it is scoped to one
-- of them. A Household in the Recycle Bin is not backed up on a schedule.
-- name: ListHouseholdIDs :many
SELECT id FROM households WHERE deleted_at IS NULL ORDER BY id;

-- name: BackupHousehold :one
SELECT * FROM households WHERE id = sqlc.arg(household_id);

-- name: BackupUsers :many
SELECT * FROM users WHERE household_id = sqlc.arg(household_id);

-- name: BackupPockets :many
SELECT * FROM pockets WHERE household_id = sqlc.arg(household_id);

-- name: BackupCategories :many
SELECT * FROM categories WHERE household_id = sqlc.arg(household_id);

-- name: BackupBudgets :many
SELECT * FROM budgets WHERE household_id = sqlc.arg(household_id);

-- name: BackupMonthlyBudgets :many
SELECT * FROM monthly_budgets WHERE household_id = sqlc.arg(household_id);

-- name: BackupAllocations :many
SELECT * FROM allocations WHERE household_id = sqlc.arg(household_id);

-- name: BackupExpenses :many
SELECT * FROM expenses WHERE household_id = sqlc.arg(household_id);
