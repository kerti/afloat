-- Is the address a live User's? Soft-deleted Users are invisible, as in
-- GetUserByEmail, and the match is on the expression the unique index uses.
-- name: LiveUserHoldsEmail :one
SELECT CAST(EXISTS (
    SELECT 1 FROM users
    WHERE lower(email) = lower(sqlc.arg(email)) AND deleted_at IS NULL
) AS BOOLEAN) AS held;

-- The sweep: this Household's Invitations that lapsed unjoined. A joined row is
-- kept (accepted_at is the record that it was used).
-- name: SweepExpiredInvitations :exec
DELETE FROM invitations
WHERE household_id = sqlc.arg(household_id)
  AND accepted_at IS NULL
  AND expires_at <= sqlc.arg(now);

-- Replace on create: this Household's pending Invitation for the same address
-- dies, so its link stops working. A joined one is history and stays.
-- name: DeletePendingInvitationsForEmail :exec
DELETE FROM invitations
WHERE household_id = sqlc.arg(household_id)
  AND invited_email = sqlc.arg(invited_email)
  AND accepted_at IS NULL;

-- The id is minted by the server (BOOTSTRAP.md section 4), the expiry is the caller's
-- clock plus the TTL, worked out in Go, and the token itself never reaches this
-- statement: only its hash does. RETURNING names the columns the wire carries,
-- so the hash never comes back to the handler either.
-- name: CreateInvitation :one
INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, created_at, expires_at)
VALUES (
    sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(invited_email),
    sqlc.arg(token_hash), sqlc.arg(created_by), sqlc.arg(now), sqlc.arg(expires_at)
)
RETURNING id, invited_email, created_at, expires_at;

-- What is pending: unjoined, unexpired, and for an address no live User holds
-- now (a link whose address has since joined another way is not an offer any
-- more). Sent by invited email: the caller sorts in Go (internal/namesort); id
-- here keeps the statement deterministic. Selects
-- neither token_hash nor created_by, so neither can reach the wire.
-- name: ListPendingInvitations :many
SELECT i.id, i.invited_email, i.created_at, i.expires_at
FROM invitations i
WHERE i.household_id = sqlc.arg(household_id)
  AND i.accepted_at IS NULL
  AND i.expires_at > sqlc.arg(now)
  AND NOT EXISTS (
      SELECT 1 FROM users u
      WHERE lower(u.email) = lower(i.invited_email) AND u.deleted_at IS NULL
  )
ORDER BY i.id;

-- A real delete. Zero rows is the caller's NOT_FOUND, the same for an unknown
-- id, another Household's and a joined one. An expired row that a stale list
-- still showed is unjoined, so it is deleted too.
-- name: RevokeInvitation :execrows
DELETE FROM invitations
WHERE id = sqlc.arg(id)
  AND household_id = sqlc.arg(household_id)
  AND accepted_at IS NULL;

-- The cheap token check, and the lookup's whole answer: one indexed read (the
-- token_hash UNIQUE index) of a live Invitation, with the Household's name and
-- the inviter's name the invitee's page shows. Liveness is the caller's clock.
-- Advisory for a join: ConsumeInvitationByTokenHash decides.
--
-- TENANCY EXCEPTION (BOOTSTRAP.md section 4, section 5.1.2), the named one: no Household id
-- goes in and one comes out, because the token is all the caller has. The
-- Household is read from the row and is never one the request supplied. The
-- inviter's name is read whether or not that User has since been soft-deleted,
-- but an Invitation into a soft-deleted Household is not live (ruled).
-- name: GetLiveInvitationByTokenHash :one
SELECT h.household_display_name,
       u.user_display_name AS inviter_user_display_name,
       i.invited_email
FROM invitations i
JOIN households h ON h.id = i.household_id
JOIN users u ON u.id = i.created_by
WHERE i.token_hash = sqlc.arg(token_hash)
  AND i.accepted_at IS NULL
  AND i.expires_at > sqlc.arg(now)
  AND h.deleted_at IS NULL;

-- The consume: single use, decided here and not by the cheap check. Zero rows is
-- a concurrent join, a revoke or the clock having won. Run inside the join's
-- transaction, so a later failure puts accepted_at back with the rest.
--
-- TENANCY EXCEPTION, as above: it takes no Household id and returns the one the
-- row names, which is the only Household the join may create a User in. An
-- Invitation into a soft-deleted Household is not consumed, the same as an
-- unknown one (the cheap check refuses it too; this is the decider).
-- name: ConsumeInvitationByTokenHash :one
UPDATE invitations
SET accepted_at = sqlc.arg(now)
WHERE token_hash = sqlc.arg(token_hash)
  AND accepted_at IS NULL
  AND expires_at > sqlc.arg(now)
  AND EXISTS (
      SELECT 1 FROM households h
      WHERE h.id = invitations.household_id AND h.deleted_at IS NULL
  )
RETURNING id, household_id, invited_email, created_by;

-- About this file (kept last: sqlc attaches a file's leading comment to its first
-- query's generated function). Invitations, the inviter's side (PRD S2b,
-- BOOTSTRAP.md section 5.1.2): create, list and revoke, and the two token lookups the invitee's side makes (the lookup and the join, whose handlers live in auth).
--
-- invitations is instance-local auth state, so it hard-deletes (BOOTSTRAP.md
-- section 4). Every statement in it filters on the authenticated User's household_id,
-- never one the request supplied, with named exceptions: LiveUserHoldsEmail
-- asks about an address across the whole instance, because users_email_idx is
-- unique across it and an address held in another Household is as taken as one
-- held in this; and GetLiveInvitationByTokenHash and
-- ConsumeInvitationByTokenHash take a token and no Household, and return one.
--
-- Every liveness test is against the instant the caller passes in, its one
-- clock for the request (ADR 0006 R2); no statement here reads the database's.
