-- Is the address a live User's? Soft-deleted Users are invisible, as in
-- GetUserByEmail, and the match is on the expression the unique index uses.
-- name: LiveUserHoldsEmail :one
SELECT EXISTS (
    SELECT 1 FROM users
    WHERE lower(email) = lower(sqlc.arg(email)) AND deleted_at IS NULL
);

-- The sweep: this Household's Invitations that lapsed unjoined. A joined row is
-- kept (accepted_at is the record that it was used).
-- name: SweepExpiredInvitations :exec
DELETE FROM invitations
WHERE household_id = sqlc.arg(household_id)
  AND accepted_at IS NULL
  AND expires_at <= now();

-- Replace on create: this Household's pending Invitation for the same address
-- dies, so its link stops working. A joined one is history and stays.
-- name: DeletePendingInvitationsForEmail :exec
DELETE FROM invitations
WHERE household_id = sqlc.arg(household_id)
  AND invited_email = sqlc.arg(invited_email)
  AND accepted_at IS NULL;

-- The id is minted by the server (BOOTSTRAP.md §4), the expiry is the
-- database's now() plus the TTL, and the token itself never reaches this
-- statement: only its hash does. RETURNING names the columns the wire carries,
-- so the hash never comes back to the handler either.
-- name: CreateInvitation :one
INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, expires_at)
VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(invited_email),
    sqlc.arg(token_hash), sqlc.arg(created_by), now() + sqlc.arg(ttl)::interval
)
RETURNING id, invited_email, created_at, expires_at;

-- What is pending: unjoined, unexpired, and for an address no live User holds
-- now (a link whose address has since joined another way is not an offer any
-- more). created_at then id: independent of the database's collation. Selects
-- neither token_hash nor created_by, so neither can reach the wire.
-- name: ListPendingInvitations :many
SELECT i.id, i.invited_email, i.created_at, i.expires_at
FROM invitations i
WHERE i.household_id = sqlc.arg(household_id)
  AND i.accepted_at IS NULL
  AND i.expires_at > now()
  AND NOT EXISTS (
      SELECT 1 FROM users u
      WHERE lower(u.email) = lower(i.invited_email) AND u.deleted_at IS NULL
  )
ORDER BY i.created_at, i.id;

-- A real delete. Zero rows is the caller's NOT_FOUND, the same for an unknown
-- id, another Household's and a joined one. An expired row that a stale list
-- still showed is unjoined, so it is deleted too.
-- name: RevokeInvitation :execrows
DELETE FROM invitations
WHERE id = sqlc.arg(id)
  AND household_id = sqlc.arg(household_id)
  AND accepted_at IS NULL;

-- About this file (kept last: sqlc attaches a file's leading comment to its first
-- query's generated function). Invitations, the inviter's side (PRD S2b,
-- BOOTSTRAP.md §5.1.2): create, list and revoke. The lookup and the join are slice 04's and live in auth.
--
-- invitations is instance-local auth state, so it hard-deletes (BOOTSTRAP.md
-- §4). Every statement in it filters on the authenticated User's household_id,
-- never one the request supplied, with one named exception: LiveUserHoldsEmail
-- asks about an address across the whole instance, because users_email_idx is
-- unique across it and an address held in another Household is as taken as one
-- held in this.
--
-- Every liveness test is on the database's own clock (BOOTSTRAP.md §5.1), never
-- one the application passes in.
