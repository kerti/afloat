-- Authentication queries. Instance-local auth state hard-deletes: revocation IS
-- the row delete (BOOTSTRAP.md section 4).

-- Email is the handle, never the identity. Matched case-insensitively against
-- the same expression the unique index uses, so a lookup cannot disagree with
-- what the index considers a duplicate. Soft-deleted Users are invisible here.
-- name: GetUserByEmail :one
SELECT * FROM users
WHERE lower(email) = lower(sqlc.arg(email)) AND deleted_at IS NULL;

-- name: GetUserByID :one
SELECT * FROM users
WHERE id = sqlc.arg(id) AND deleted_at IS NULL;

-- name: GetHouseholdByID :one
SELECT * FROM households
WHERE id = sqlc.arg(id) AND deleted_at IS NULL;

-- A User with no row here is DORMANT: present, owns data, cannot yet
-- authenticate. A legitimate state, so this returning no rows is not an error.
-- name: GetCredentialByUserID :one
SELECT * FROM credentials WHERE user_id = sqlc.arg(user_id);

-- name: UpsertCredential :exec
INSERT INTO credentials (user_id, password_hash, created_at, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(password_hash), sqlc.arg(now), sqlc.arg(now))
ON CONFLICT (user_id) DO UPDATE
SET password_hash = EXCLUDED.password_hash, updated_at = EXCLUDED.updated_at;

-- Compare-and-swap, for a password change: the new hash is written only if the
-- stored one is still the hash the current password was verified against. Zero
-- rows means another change landed since, so two concurrent submissions of the
-- same form cannot both win, and the loser's session revocation never runs.
-- Not UpsertCredential, which would let both through.
-- name: SwapCredentialPasswordHash :execrows
UPDATE credentials
SET password_hash = sqlc.arg(new_password_hash), updated_at = sqlc.arg(now)
WHERE user_id = sqlc.arg(user_id) AND password_hash = sqlc.arg(verified_password_hash);

-- sessions.id is the SHA-256 of the bearer token, never the token. Callers hash
-- before every read and write.
--
-- Both lifetimes are enforced here rather than in Go, so a caller cannot forget
-- one: expires_at is the sliding window, created_at the absolute cap that stops
-- a stolen cookie living forever on repeated use (BOOTSTRAP.md section 5.1). Both are
-- compared with instants the caller computed from its one clock: now, and
-- created_after, which is now less the absolute lifetime (ADR 0006 R2).
-- name: GetLiveSession :one
SELECT * FROM sessions
WHERE id = sqlc.arg(id)
  AND expires_at > sqlc.arg(now)
  AND created_at > sqlc.arg(created_after);

-- name: CreateSession :one
INSERT INTO sessions (id, user_id, created_at, expires_at, last_seen_at, user_agent)
VALUES (sqlc.arg(id), sqlc.arg(user_id), sqlc.arg(now), sqlc.arg(expires_at), sqlc.arg(now), sqlc.arg(user_agent))
RETURNING *;

-- name: TouchSession :exec
UPDATE sessions SET last_seen_at = sqlc.arg(now), expires_at = sqlc.arg(expires_at)
WHERE id = sqlc.arg(id);

-- name: DeleteSession :exec
DELETE FROM sessions WHERE id = sqlc.arg(id);

-- Revoke every session a User holds. Run on a password change, inside the same
-- transaction as the credential write and before the caller's new session is
-- minted, so the change boots every other session, and the one that made the
-- request, before the new one exists - the "reset because compromised"
-- guarantee (BOOTSTRAP.md section 5.1).
-- name: DeleteSessionsForUser :exec
DELETE FROM sessions WHERE user_id = sqlc.arg(user_id);

-- A Restore and its undo end every session of the Household's Users but the one
-- that asked, inside their own transaction (ADR 0007, #406). keep_id is that
-- session's id (the hash). The Household is reached through users, soft-deleted
-- ones included: no session of theirs is worth keeping.
-- name: DeleteHouseholdSessionsExcept :exec
DELETE FROM sessions
WHERE sessions.id <> sqlc.arg(keep_id)
  AND user_id IN (SELECT users.id FROM users WHERE users.household_id = sqlc.arg(household_id));

-- Whether the session a Restore was asked with is still there, asked inside the
-- Restore's transaction: one ended while the Restore waited (another Member's
-- Restore, a password change, a sign-out) must not restore (ADR 0007, #406).
-- name: CountUserSession :one
SELECT count(*) FROM sessions WHERE id = sqlc.arg(id) AND user_id = sqlc.arg(user_id);

-- The old half of a session's renewal after a Restore: the count says whether
-- there was still a session to replace. One revoked in the meantime (a sign-out,
-- a password change) must not be replaced by a new one.
-- name: DeleteReplacedSession :execrows
DELETE FROM sessions WHERE id = sqlc.arg(id);

-- name: DeleteExpiredSessions :exec
DELETE FROM sessions WHERE expires_at <= sqlc.arg(now);

-- Login backoff lives in the database, not process memory, so it survives a
-- restart and is shared by every process serving the instance (BOOTSTRAP.md
-- section 5.1).
--
-- The latest backoff_until among the keys, or no row when none of them has one.
-- Go subtracts its own clock from it, the one clock that also wrote the window
-- (ADR 0006 R2): a window is "active" when this is after now, and the seconds
-- left are the difference, both worked out in the caller (auth/backoff.go).
-- name: GetLoginBackoff :one
SELECT backoff_until
FROM login_attempts
WHERE key IN (sqlc.slice(keys)) AND backoff_until IS NOT NULL
ORDER BY backoff_until DESC
LIMIT 1;

-- The row of one key, for the read-modify-write of a failure
-- (auth/backoff.go, recordFailureTx). It runs inside the failure's own write
-- transaction (BEGIN IMMEDIATE), so no other writer can change the row between
-- this read and the write that follows: concurrent failures on one key count N
-- because they are serialised, not because a row is locked. No row is a key's
-- first failure.
-- name: GetLoginAttempt :one
SELECT key, failure_count, backoff_until, updated_at
FROM login_attempts
WHERE key = sqlc.arg(key);

-- A key's first failure, in the same transaction as the read that found no row.
-- Plain INSERT: nothing can have written the key since, so a conflict is a bug
-- and answers 500.
-- name: InsertLoginAttempt :exec
INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at)
VALUES (sqlc.arg(key), 1, sqlc.arg(backoff_until), sqlc.arg(now));

-- The next count and window of a key whose row was just read. The arithmetic is Go's
-- (auth/backoff.go), held to contract/testdata/login_backoff.json: this only
-- writes what it worked out.
-- name: UpdateLoginAttempt :exec
UPDATE login_attempts
SET failure_count = sqlc.arg(failure_count),
    backoff_until = sqlc.arg(backoff_until),
    updated_at    = sqlc.arg(now)
WHERE key = sqlc.arg(key);

-- The sweep: deletes the rows whose backoff ended longer ago than their kind is
-- retained, so the table does not grow for the life of the instance and
-- register's count decays (BOOTSTRAP.md section 5.1.1, #110). There are two
-- cutoffs, each the caller's now less a retention: `current_password_cutoff` for
-- the keys starting with `current_password_prefix`, `cutoff` for every other
-- kind (ip:, email:, register-ip:). `current_password_cutoff` is never the later
-- of the two (#448), so `cutoff` alone bounds the index range and the other test
-- only spares rows. It is applied inside the selection, never to a batch already
-- taken: spared rows would otherwise fill the batch and a stale row behind them
-- would never be reached. It runs on the write path, after a failure is recorded
-- and the Argon2 permit is given back (PRD Q-09: no scheduler).
-- Bounded: at most `batch` rows, so one request never holds the one writer for
-- long. A plain DELETE: nothing else can hold those rows. Every row written has
-- a backoff_until, so the predicate is served by the partial index
-- login_attempts_backoff_until_idx.
-- name: SweepLoginAttempts :execrows
DELETE FROM login_attempts
WHERE key IN (
    SELECT la.key FROM login_attempts la
    WHERE la.backoff_until < sqlc.arg(cutoff)
      AND (la.backoff_until < sqlc.arg(current_password_cutoff)
           OR instr(la.key, CAST(sqlc.arg(current_password_prefix) AS TEXT)) <> 1)
    ORDER BY la.key
    LIMIT sqlc.arg(batch)
);

-- name: ClearLoginAttempts :exec
DELETE FROM login_attempts WHERE key IN (sqlc.slice(keys));

-- Onboarding handshakes (BOOTSTRAP.md section 5.1): the gap between registering a
-- credential and having an account. Instance-local auth state, so it
-- hard-deletes. id is the SHA-256 of the cookie's token, like sessions.id.

-- The expiry is the caller's clock plus the TTL, worked out in Go, and every
-- read below tests it against the same clock (ADR 0006 R2).
-- name: CreateOnboardingHandshake :one
INSERT INTO onboarding_handshakes (id, email, user_display_name, locale, password_hash, created_at, expires_at)
VALUES (
    sqlc.arg(id), sqlc.arg(email), sqlc.arg(user_display_name), sqlc.arg(locale),
    sqlc.arg(password_hash), sqlc.arg(now), sqlc.arg(expires_at)
)
RETURNING *;

-- A read, not a claim: it lets a request be refused (400, 403) without
-- spending the handshake. The commit's own claim is ClaimOnboardingHandshake.
-- name: GetLiveOnboardingHandshake :one
SELECT * FROM onboarding_handshakes
WHERE id = sqlc.arg(id) AND expires_at > sqlc.arg(now);

-- The commit's claim. Run inside the founding transaction: a second concurrent
-- commit on the same handshake queues for the one writer until the first
-- commits, then finds the row gone and gets no row, so only one of them can found.
-- name: ClaimOnboardingHandshake :one
DELETE FROM onboarding_handshakes
WHERE id = sqlc.arg(id) AND expires_at > sqlc.arg(now)
RETURNING *;

-- name: DeleteExpiredOnboardingHandshakes :exec
DELETE FROM onboarding_handshakes WHERE expires_at <= sqlc.arg(now);

-- Founding. Ids are minted by the server, UUIDv7 (BOOTSTRAP.md section 4): founding is
-- an online auth flow, not an offline-capable write. Defaults the schema owns
-- (currency, period start, time zone) are left to it.
-- name: CreateHousehold :one
INSERT INTO households (id, household_display_name, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(household_display_name), sqlc.arg(now), sqlc.arg(now))
RETURNING *;

-- name: CreateUser :one
INSERT INTO users (id, household_id, email, user_display_name, locale, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(household_id), sqlc.arg(email), sqlc.arg(user_display_name), sqlc.arg(locale), sqlc.arg(now), sqlc.arg(now))
RETURNING *;

-- Plain INSERT, not UpsertCredential: a founding never overwrites one.
-- name: CreateCredential :exec
INSERT INTO credentials (user_id, password_hash, created_at, updated_at)
VALUES (sqlc.arg(user_id), sqlc.arg(password_hash), sqlc.arg(now), sqlc.arg(now));
