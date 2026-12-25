-- Baseline: identity and authentication (BOOTSTRAP.md §11 step 3), plus the
-- domain tables as their slices land in step 9, edited in place until
-- v1.0 (BOOTSTRAP.md §7.1).
-- Households, Users, credentials, sessions, onboarding handshakes, invitations,
-- login backoff, Pockets, Categories, Budgets, Expenses, and the per-User mail
-- settings. A database already at
-- version 1 does not gain a table or a constraint added here, so delete the
-- file (or run `make db-reset`) after pulling one, or the binary refuses to
-- start (the boot-time schema check, docs/adr/go/0005).
--
-- Canonical and hand-written: the binary embeds it, goose applies it, and sqlc
-- reads its Up section as the schema (BOOTSTRAP.md §7).
--
-- SQLite, and every table STRICT (docs/adr/go/0006 R8). STRICT forbids a
-- declared type of UUID, BOOLEAN, DATE or TIMESTAMP, so each of those is a
-- TEXT or an INTEGER here, with a CHECK that holds the shape, and sqlc is told
-- what each column is in Go (backend/sqlc.yaml, overrides by column).
--
-- Conventions this file is bound by (BOOTSTRAP.md §4):
--   * Ids are UUIDv7 and CLIENT-generated, so no column carries a DEFAULT. They
--     are TEXT, the lowercase canonical form, with a CHECK (ADR 0006 R3): the
--     backend canonicalises every id before it binds it, and the CHECK is the
--     net under that.
--   * Money is an INTEGER scaled by 10^4, at most 12 integer digits and 4
--     decimals (999999999999.9999 is 9999999999999999), ADR 0006 R1. The wire is
--     a string at four decimals.
--   * A boolean is an INTEGER, 0 or 1. A date is TEXT YYYY-MM-DD, checked by
--     date() and never by LIKE. A time of day is TEXT HH:MM or HH:MM:SS.
--   * An instant is TEXT in one form, UTC to the millisecond, YYYY-MM-DDTHH:MM:SS.sssZ,
--     so string order is time order (ADR 0006 P2). No column defaults to the
--     database's clock: the application's clock is passed in (ADR 0006 R2, P8),
--     so every INSERT names its instants.
--   * Soft delete on Household-scoped domain data. Instance-local auth state
--     (credentials, sessions, onboarding_handshakes, invitations,
--     login_attempts) hard-deletes:
--     revocation IS the row delete. mail_settings is instance-local too but is
--     not auth state: its rows are updated in place and never deleted. A table no operation deletes from
--     (budgets, monthly_budgets, allocations) has no deleted_at: a column nothing sets is
--     a filter every read must remember.
--   * Rows only the server creates, never addressed by id on the wire (the
--     Budget tables, allocations included), have composite natural keys and no id column. The first
--     rule above is about rows a client creates.
--   * lower() in an index is SQLite's built-in, which folds ASCII only: two
--     names that differ only in the case of a non-ASCII letter are two names.

-- +goose Up
-- ---------------------------------------------------------------------------
-- households
-- ---------------------------------------------------------------------------

CREATE TABLE households (
    id                      TEXT PRIMARY KEY NOT NULL,
    household_display_name  TEXT NOT NULL,
    -- PRD S3 defaults. They are declared here as well as in the application so
    -- a row inserted by a migration or a fixture gets the same Household as one
    -- inserted by onboarding.
    reporting_currency      TEXT NOT NULL DEFAULT 'IDR',
    period_start_day        INTEGER NOT NULL DEFAULT 1,
    -- Local wall-clock time a Period Day rolls over, HH:MM or HH:MM:SS. A
    -- recurring time of day, resolved against each User's time_zone
    -- server-side (BOOTSTRAP.md §4: the frontend never derives a Period Day).
    day_starts_at           TEXT NOT NULL DEFAULT '04:00',
    -- Nullable: the Household may never supply one (PRD S5). The sole field
    -- anything outside Afloat may write (VISION.md §5).
    expected_monthly_income INTEGER,
    allowance_mode          TEXT NOT NULL DEFAULT 'adaptive',
    created_at              TEXT NOT NULL,
    updated_at              TEXT NOT NULL,
    deleted_at              TEXT,

    CONSTRAINT households_id_uuid
        CHECK (id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT households_household_display_name_not_blank
        CHECK (trim(household_display_name) <> ''),
    CONSTRAINT households_reporting_currency_iso4217
        CHECK (length(reporting_currency) = 3 AND reporting_currency NOT GLOB '*[^A-Z]*'),
    -- 28 is the highest day that exists in every month; 29-31 would silently
    -- skip or clamp a Period in February.
    CONSTRAINT households_period_start_day_range
        CHECK (period_start_day BETWEEN 1 AND 28),
    -- time() is NULL for anything it cannot read, and it reads 24:00 as the next
    -- day's 00:00, which the comparison with the stored text then refuses.
    CONSTRAINT households_day_starts_at_shape
        CHECK (length(day_starts_at) IN (5, 8)
               AND time(day_starts_at) IS NOT NULL
               AND day_starts_at = substr(time(day_starts_at), 1, length(day_starts_at))),
    CONSTRAINT households_allowance_mode_known
        CHECK (allowance_mode IN ('adaptive', 'fixed')),
    -- Zero income is a real answer; negative is not.
    CONSTRAINT households_expected_monthly_income_non_negative
        CHECK (expected_monthly_income IS NULL OR expected_monthly_income >= 0),
    -- The most Afloat accepts and stores is 12 integer digits and 4 decimals
    -- (ADR 0006 R1); the contract's input patterns say the same above this net.
    CONSTRAINT households_expected_monthly_income_within_range
        CHECK (abs(expected_monthly_income) <= 9999999999999999),
    CONSTRAINT households_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT households_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at),
    CONSTRAINT households_deleted_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', deleted_at) IS deleted_at)
) STRICT;

-- ---------------------------------------------------------------------------
-- users
-- ---------------------------------------------------------------------------

CREATE TABLE users (
    id                TEXT PRIMARY KEY NOT NULL,
    -- A User belongs to exactly one Household and the binding is irreversible
    -- (PRD S1). All members have equal access, so there is no role column, and
    -- deliberately no founder flag: PRD S2 has no permission tiers to hang on it.
    household_id      TEXT NOT NULL REFERENCES households (id),
    email             TEXT NOT NULL,
    user_display_name TEXT NOT NULL,
    locale            TEXT NOT NULL DEFAULT 'en-GB',
    time_zone         TEXT NOT NULL DEFAULT 'Asia/Jakarta',
    -- Light or dark, per User (PRD S4); 'system' follows the device. Not the
    -- palette (CONTEXT: Appearance).
    appearance        TEXT NOT NULL DEFAULT 'system',
    created_at        TEXT NOT NULL,
    updated_at        TEXT NOT NULL,
    deleted_at        TEXT,

    CONSTRAINT users_id_uuid
        CHECK (id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT users_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT users_user_display_name_not_blank
        CHECK (trim(user_display_name) <> ''),
    -- Both locales are real from day one (PRD N12a). Widening this list is what
    -- adding a third language costs in the database.
    CONSTRAINT users_locale_known
        CHECK (locale IN ('en-GB', 'id-ID')),
    CONSTRAINT users_appearance_known
        CHECK (appearance IN ('system', 'light', 'dark')),
    CONSTRAINT users_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT users_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at),
    CONSTRAINT users_deleted_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', deleted_at) IS deleted_at),
    -- The target of expenses' composite foreign key (owner_user_id): an Expense
    -- naming another Household's User as its owner is impossible by construction.
    CONSTRAINT users_household_id_id_key UNIQUE (household_id, id)
) STRICT;

-- Soft-delete-aware: a deleted User's address frees up for reuse, and two
-- deleted rows may share one. Email is the handle and the invitation-match key,
-- never the identity (users.id is).
CREATE UNIQUE INDEX users_email_idx
    ON users (lower(email))
    WHERE deleted_at IS NULL;

CREATE INDEX users_household_id_idx
    ON users (household_id)
    WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------------------
-- credentials
-- ---------------------------------------------------------------------------

-- Users carry no credential column (BOOTSTRAP.md §5). Keeping the hash in its
-- own table is what makes Google OAuth later an additive provider rather than a
-- migration of the user model, and it makes "never serialise the secret"
-- structural rather than a per-column thing to remember.
--
-- A User with no row here is DORMANT: present, owns data, cannot yet
-- authenticate. That is a legitimate state (a join always sets a password, so
-- none is dormant today; it stays for a Google-only identity later), so
-- "reachable" is an application invariant, not a CHECK.
CREATE TABLE credentials (
    user_id       TEXT PRIMARY KEY NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Argon2id PHC string: $argon2id$v=19$m=19456,t=2,p=1$<salt>$<hash>.
    -- Salt and cost parameters travel inside it, so they retune with no
    -- migration and old hashes keep verifying against their own recorded cost
    -- (BOOTSTRAP.md §5.1).
    password_hash TEXT NOT NULL,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,

    CONSTRAINT credentials_user_id_uuid
        CHECK (user_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT credentials_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT credentials_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at)
) STRICT;

-- ---------------------------------------------------------------------------
-- sessions
-- ---------------------------------------------------------------------------

CREATE TABLE sessions (
    -- SHA-256 hex of the bearer token, never the token. The cookie carries the
    -- plaintext; a database leak yields nothing usable. Callers hash before
    -- every read and write.
    id           TEXT PRIMARY KEY NOT NULL,
    user_id      TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- Read, not decorative: the absolute lifetime is checked against this, so a
    -- sliding window cannot keep a stolen cookie alive forever (BOOTSTRAP.md
    -- §5.1).
    created_at   TEXT NOT NULL,
    expires_at   TEXT NOT NULL,
    last_seen_at TEXT NOT NULL,
    user_agent   TEXT,

    CONSTRAINT sessions_user_id_uuid
        CHECK (user_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT sessions_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT sessions_expires_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', expires_at) IS expires_at),
    CONSTRAINT sessions_last_seen_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', last_seen_at) IS last_seen_at)
) STRICT;

-- Supports revoke-all-for-user, which a password reset runs before minting the
-- replacement session.
CREATE INDEX sessions_user_id_idx ON sessions (user_id);

-- Supports the expired-session sweep.
CREATE INDEX sessions_expires_at_idx ON sessions (expires_at);

-- ---------------------------------------------------------------------------
-- onboarding_handshakes
-- ---------------------------------------------------------------------------

-- The gap between registering a credential and having an account (BOOTSTRAP.md
-- §5.1). Registration validates and hashes, then parks the would-be credential
-- here; the User, the Household and the credentials row are created together
-- when the person commits at the gate, in one transaction that claims this row
-- with DELETE ... RETURNING. So there is no household_id: nothing exists yet to
-- point at. An invited person never opens a handshake: a join creates the account
-- in one step (BOOTSTRAP.md §5.1.2).
--
-- Instance-local auth state, so it hard-deletes like sessions. Liveness is
-- decided by expires_at against the application's clock, passed in (ADR 0006 R2).
CREATE TABLE onboarding_handshakes (
    -- SHA-256 hex of the cookie's token, like sessions.id: the row carries a
    -- password hash, so a database leak must not yield a presentable token.
    id                TEXT PRIMARY KEY NOT NULL,
    -- Already trimmed and lower-cased by the registration handler.
    email             TEXT NOT NULL,
    user_display_name TEXT NOT NULL,
    locale            TEXT NOT NULL,
    -- Argon2id PHC string. Nullable for the day a Google identity opens a
    -- handshake with no password to hash.
    password_hash     TEXT,
    created_at        TEXT NOT NULL,
    expires_at        TEXT NOT NULL,

    CONSTRAINT onboarding_handshakes_locale_known
        CHECK (locale IN ('en-GB', 'id-ID')),
    CONSTRAINT onboarding_handshakes_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT onboarding_handshakes_expires_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', expires_at) IS expires_at)
) STRICT;

-- Supports the expired-handshake sweep.
CREATE INDEX onboarding_handshakes_expires_at_idx ON onboarding_handshakes (expires_at);

-- ---------------------------------------------------------------------------
-- invitations
-- ---------------------------------------------------------------------------

-- A one-time link generated and shown in the UI; no email in MVP (PRD S2b).
-- The token model is nonetheless built as though email will deliver it later,
-- so nothing here assumes the link is read off a screen.
-- Both foreign keys CASCADE, like credentials and sessions and for the same
-- reason: this is instance-local auth state, so it should never be what blocks
-- a hard delete. Users are soft-deleted in normal operation, so a DELETE here is
-- always something deliberate (test teardown, or an erasure path if Q-14 is
-- ever answered), and a pending invitation is not worth wedging either.
CREATE TABLE invitations (
    id            TEXT PRIMARY KEY NOT NULL,
    household_id  TEXT NOT NULL REFERENCES households (id) ON DELETE CASCADE,
    -- The new account's email: a join creates the User under this address, and
    -- the link is the proof of it (no email exists in MVP, BOOTSTRAP.md §5.1.2).
    -- Forwarding the link therefore joins whoever holds it, as this address.
    invited_email TEXT NOT NULL,
    -- SHA-256 hex of the link token, for the same reason sessions.id is hashed.
    token_hash    TEXT NOT NULL UNIQUE,
    created_by    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at    TEXT NOT NULL,
    expires_at    TEXT NOT NULL,
    -- Non-null means consumed. Single-use.
    accepted_at   TEXT,

    CONSTRAINT invitations_id_uuid
        CHECK (id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT invitations_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT invitations_created_by_uuid
        CHECK (created_by GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT invitations_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT invitations_expires_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', expires_at) IS expires_at),
    CONSTRAINT invitations_accepted_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', accepted_at) IS accepted_at)
) STRICT;

CREATE INDEX invitations_household_id_idx ON invitations (household_id);

-- ---------------------------------------------------------------------------
-- login_attempts
-- ---------------------------------------------------------------------------

-- Login backoff state, in the database rather than process memory
-- (BOOTSTRAP.md §5.1): a table survives a restart, and is shared by every
-- process serving the instance.
CREATE TABLE login_attempts (
    -- Namespaced key: 'ip:<addr>' or 'email:<lowercased address>'. One table for
    -- both, because the limiter treats them identically and a request checks the
    -- pair in a single read.
    key           TEXT PRIMARY KEY NOT NULL,
    failure_count INTEGER NOT NULL DEFAULT 0,
    -- Null means no active backoff. Backoff, never a hard lockout: a lockout on
    -- a self-hosted household app locks the household out of its own data.
    backoff_until TEXT,
    updated_at    TEXT NOT NULL,

    CONSTRAINT login_attempts_failure_count_non_negative
        CHECK (failure_count >= 0),
    CONSTRAINT login_attempts_backoff_until_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', backoff_until) IS backoff_until),
    CONSTRAINT login_attempts_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at)
) STRICT;

-- Supports the sweep that drops entries whose backoff has elapsed.
CREATE INDEX login_attempts_backoff_until_idx
    ON login_attempts (backoff_until)
    WHERE backoff_until IS NOT NULL;

-- ---------------------------------------------------------------------------
-- pockets
-- ---------------------------------------------------------------------------

-- A practical container the Household spends from (PRD S10, CONTEXT.md): a
-- name, and no balance, currency or kind (PRD S11). Belongs to the Household,
-- never to a User (PRD S2).
CREATE TABLE pockets (
    id                  TEXT PRIMARY KEY NOT NULL,
    household_id        TEXT NOT NULL REFERENCES households (id),
    pocket_display_name TEXT NOT NULL,
    -- Deactivated is not deleted: an inactive Pocket stays in the list, keeps
    -- labelling its Expenses and keeps its name. deleted_at is the delete.
    active              INTEGER NOT NULL DEFAULT 1,
    created_at          TEXT NOT NULL,
    updated_at          TEXT NOT NULL,
    deleted_at          TEXT,

    CONSTRAINT pockets_id_uuid
        CHECK (id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT pockets_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT pockets_pocket_display_name_not_blank
        CHECK (trim(pocket_display_name) <> ''),
    CONSTRAINT pockets_active_boolean
        CHECK (active IN (0, 1)),
    CONSTRAINT pockets_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT pockets_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at),
    CONSTRAINT pockets_deleted_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', deleted_at) IS deleted_at),
    -- The target of expenses' composite foreign key, as categories has it: an
    -- Expense naming another Household's Pocket is impossible by construction.
    CONSTRAINT pockets_household_id_id_key UNIQUE (household_id, id)
) STRICT;

-- Soft-delete-aware, like users_email_idx: a deleted Pocket releases its name,
-- an inactive one keeps it. Also serves the list's household_id and live
-- filter; a Household holds a handful, so no second index.
CREATE UNIQUE INDEX pockets_household_name_idx
    ON pockets (household_id, lower(pocket_display_name))
    WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------------------
-- categories
-- ---------------------------------------------------------------------------

-- A household-defined bucket an Expense is classified into (PRD S8,
-- CONTEXT.md): a name and a bucket, and no allocation: what is planned for a
-- Category is a value of each Budget Period (allocations below), not a column
-- here. Belongs to the Household, never to a User (PRD S2).
CREATE TABLE categories (
    id                    TEXT PRIMARY KEY NOT NULL,
    household_id          TEXT NOT NULL REFERENCES households (id),
    category_display_name TEXT NOT NULL,
    -- Switchable (#312): a flip moves the Category's allocation between the
    -- Commitments Budget and Unallocated, and its Expenses between daily spend
    -- and the Commitment's paid, in every Period at once, because every figure
    -- is read from this column on read and none is stored. Nothing else changes.
    bucket                TEXT NOT NULL,
    -- Deactivated is not deleted: an inactive Category stays in the list, keeps
    -- labelling its Expenses, keeps its name and keeps its allocation.
    active                INTEGER NOT NULL DEFAULT 1,
    created_at            TEXT NOT NULL,
    updated_at            TEXT NOT NULL,
    deleted_at            TEXT,

    CONSTRAINT categories_id_uuid
        CHECK (id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT categories_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT categories_category_display_name_not_blank
        CHECK (trim(category_display_name) <> ''),
    CONSTRAINT categories_bucket_known
        CHECK (bucket IN ('daily', 'commitment')),
    CONSTRAINT categories_active_boolean
        CHECK (active IN (0, 1)),
    CONSTRAINT categories_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT categories_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at),
    CONSTRAINT categories_deleted_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', deleted_at) IS deleted_at),
    -- The target of allocations' composite foreign key: an allocation naming
    -- another Household's Category is impossible by construction.
    CONSTRAINT categories_household_id_id_key UNIQUE (household_id, id)
) STRICT;

-- Soft-delete-aware, like pockets_household_name_idx: a deleted Category
-- releases its name, an inactive one keeps it, and the name is unique across
-- both buckets (#130 C7).
CREATE UNIQUE INDEX categories_household_name_idx
    ON categories (household_id, lower(category_display_name))
    WHERE deleted_at IS NULL;

-- ---------------------------------------------------------------------------
-- budgets, monthly_budgets, allocations
-- ---------------------------------------------------------------------------

-- One Budget per Household per Budget Period (CONTEXT, PRD S12, S13). The row
-- is the materialisation marker: it commits in the same transaction as whatever
-- is copied into the Period, so a Period that looks materialised never is
-- empty. year_month is the YYYY-MM of the calendar month in which the Period
-- starts; the window is derived from households.period_start_day each time and
-- stored nowhere (#113 D1). The server creates these; no request names one, so
-- there is no id and no deleted_at (BOOTSTRAP.md §4).
CREATE TABLE budgets (
    household_id TEXT NOT NULL REFERENCES households (id),
    year_month   TEXT NOT NULL,
    created_at   TEXT NOT NULL,

    PRIMARY KEY (household_id, year_month),
    CONSTRAINT budgets_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT budgets_year_month_shape
        CHECK (year_month GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]'
               AND substr(year_month, 6, 2) BETWEEN '01' AND '12'),
    CONSTRAINT budgets_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at)
) STRICT;

-- The Monthly Budget: one row per Period (CONTEXT §Mid-period Budget changes).
-- The Budget in force is that row, for the whole Period. An edit is an upsert on
-- the key, so a change overwrites the one before it and the Period keeps no
-- account of its edits. No currency column: the amount is in the Household's
-- reporting_currency, as expected_monthly_income is (PRD N3).
CREATE TABLE monthly_budgets (
    household_id   TEXT NOT NULL,
    year_month     TEXT NOT NULL,
    monthly_budget INTEGER NOT NULL,
    updated_at     TEXT NOT NULL,

    PRIMARY KEY (household_id, year_month),
    FOREIGN KEY (household_id, year_month) REFERENCES budgets (household_id, year_month),
    CONSTRAINT monthly_budgets_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    -- A plan is not a refund: zero is a real answer, negative is not.
    CONSTRAINT monthly_budgets_monthly_budget_non_negative
        CHECK (monthly_budget >= 0),
    CONSTRAINT monthly_budgets_monthly_budget_within_range
        CHECK (abs(monthly_budget) <= 9999999999999999),
    CONSTRAINT monthly_budgets_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at)
) STRICT;

-- What a Category is planned at: one row per Period and Category, overwritten by
-- an edit like monthly_budgets, and a NULL allocation is "none". No currency (PRD N3)
-- and no deleted_at (nothing deletes one). The composite foreign key onto
-- categories is what keeps a Household's allocations on its own Categories.
CREATE TABLE allocations (
    household_id TEXT NOT NULL,
    year_month   TEXT NOT NULL,
    category_id  TEXT NOT NULL,
    allocation   INTEGER,
    updated_at   TEXT NOT NULL,

    PRIMARY KEY (household_id, year_month, category_id),
    FOREIGN KEY (household_id, year_month) REFERENCES budgets (household_id, year_month),
    FOREIGN KEY (household_id, category_id) REFERENCES categories (household_id, id),
    CONSTRAINT allocations_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT allocations_category_id_uuid
        CHECK (category_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT allocations_allocation_non_negative
        CHECK (allocation IS NULL OR allocation >= 0),
    CONSTRAINT allocations_allocation_within_range
        CHECK (abs(allocation) <= 9999999999999999),
    CONSTRAINT allocations_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at)
) STRICT;

-- ---------------------------------------------------------------------------
-- expenses
-- ---------------------------------------------------------------------------

-- What the Household spent (PRD E1 to E10, CONTEXT.md). Client-generated id, as
-- every row a client creates (BOOTSTRAP.md §4). Nothing here is derived: no
-- Period label, no total, no usage counter (PRD N5, CLAUDE.md rule 6).
--
-- occurred_on is the Period Day the Expense belongs to and is stored as a date:
-- period_start_day re-cuts every window and rewrites no row. occurred_time is a
-- wall-clock time with no zone (R6, #140), optional. captured_at is the
-- instant the server stamped, never sent by a client.
CREATE TABLE expenses (
    id            TEXT PRIMARY KEY NOT NULL,
    household_id  TEXT NOT NULL REFERENCES households (id),
    occurred_on   TEXT NOT NULL,
    occurred_time TEXT,
    captured_at   TEXT NOT NULL,
    -- Signed: a negative amount is a refund with no recorded original (PRD E7,
    -- Q-07). Zero is not an Expense.
    amount        INTEGER NOT NULL,
    -- Stamped by the server from the Household's reporting_currency at the
    -- create and never changed (PRD N3).
    currency      TEXT NOT NULL,
    -- Every Expense has a Pocket (#140 R1); a Category is optional (PRD E4).
    pocket_id     TEXT NOT NULL,
    category_id   TEXT,
    description   TEXT,
    -- Stored and on the wire; the app's control appears once the Household has
    -- a second User (#140 R6, invitations).
    ownership     TEXT NOT NULL DEFAULT 'joint',
    owner_user_id TEXT,
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL,
    deleted_at    TEXT,

    -- Composite foreign keys, so a reference to another Household's row is
    -- impossible by construction. No ON DELETE: no row is ever hard-deleted,
    -- and a CASCADE would be a trap (#121 P8.1). MATCH SIMPLE leaves a null
    -- category_id or owner_user_id unchecked, which is the intent.
    FOREIGN KEY (household_id, pocket_id)     REFERENCES pockets    (household_id, id),
    FOREIGN KEY (household_id, category_id)   REFERENCES categories (household_id, id),
    FOREIGN KEY (household_id, owner_user_id) REFERENCES users      (household_id, id),
    CONSTRAINT expenses_id_uuid
        CHECK (id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT expenses_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT expenses_pocket_id_uuid
        CHECK (pocket_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT expenses_category_id_uuid
        CHECK (category_id IS NULL OR category_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT expenses_owner_user_id_uuid
        CHECK (owner_user_id IS NULL OR owner_user_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    -- date() is NULL for anything it cannot read, and a CHECK that evaluates to
    -- NULL is satisfied, so the IS NOT NULL half is what refuses 'not-a-date'.
    -- The equality refuses a spelling date() normalises ('2026-2-3').
    CONSTRAINT expenses_occurred_on_date
        CHECK (date(occurred_on) IS NOT NULL AND occurred_on = date(occurred_on)),
    CONSTRAINT expenses_occurred_time_shape
        CHECK (occurred_time IS NULL
               OR (length(occurred_time) IN (5, 8)
                   AND time(occurred_time) IS NOT NULL
                   AND occurred_time = substr(time(occurred_time), 1, length(occurred_time)))),
    CONSTRAINT expenses_captured_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', captured_at) IS captured_at),
    CONSTRAINT expenses_amount_nonzero
        CHECK (amount <> 0),
    CONSTRAINT expenses_amount_within_range
        CHECK (abs(amount) <= 9999999999999999),
    CONSTRAINT expenses_currency_iso4217
        CHECK (length(currency) = 3 AND currency NOT GLOB '*[^A-Z]*'),
    CONSTRAINT expenses_description_not_blank
        CHECK (description IS NULL OR trim(description) <> ''),
    CONSTRAINT expenses_ownership_known
        CHECK (ownership IN ('joint', 'sole_owner')),
    -- Balances' shape: a sole owner names a User, and a joint Expense names none.
    CONSTRAINT expenses_owner_matches_ownership
        CHECK ((ownership = 'sole_owner') = (owner_user_id IS NOT NULL)),
    CONSTRAINT expenses_created_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', created_at) IS created_at),
    CONSTRAINT expenses_updated_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', updated_at) IS updated_at),
    CONSTRAINT expenses_deleted_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', deleted_at) IS deleted_at)
) STRICT;

-- The seven indexes of #140 R7, all here so the later slices (Correct an
-- Expense, the Recycle Bin) need no second db-reset. The list's effective time
-- depends on mutable settings, so it is not indexed: the date is, and Go orders
-- within a day (ADR 0006). Every query on this table ships its plan in its PR
-- (BOOTSTRAP.md §4).

-- The live list, and later the trajectory's Period-window sums.
CREATE INDEX expenses_household_live_idx
    ON expenses (household_id, occurred_on DESC, captured_at DESC, id DESC)
    WHERE deleted_at IS NULL;

-- The uncategorised filter and count (#140 R8).
CREATE INDEX expenses_household_uncategorised_idx
    ON expenses (household_id, occurred_on DESC, id DESC)
    WHERE deleted_at IS NULL AND category_id IS NULL;

-- The last-used Pocket (#140 R3).
CREATE INDEX expenses_household_captured_idx
    ON expenses (household_id, captured_at DESC)
    WHERE deleted_at IS NULL;

-- The Recycle Bin (#140 R11).
CREATE INDEX expenses_household_bin_idx
    ON expenses (household_id, deleted_at DESC)
    WHERE deleted_at IS NOT NULL;

-- POCKET_IN_USE and LAST_POCKET's guards, which count live and deleted rows,
-- and the composite foreign key.
CREATE INDEX expenses_household_pocket_idx
    ON expenses (household_id, pocket_id);

-- CATEGORY_IN_USE's guard and the composite foreign key.
CREATE INDEX expenses_household_category_idx
    ON expenses (household_id, category_id)
    WHERE category_id IS NOT NULL;

-- The composite foreign key to users.
CREATE INDEX expenses_household_owner_idx
    ON expenses (household_id, owner_user_id)
    WHERE owner_user_id IS NOT NULL;

-- ---------------------------------------------------------------------------
-- mail_settings
-- ---------------------------------------------------------------------------

-- A User's mail settings and the marks that go with them (ADR 0009, #378, M1):
-- Backup alerts, Backups by mail, which Backup was last mailed to them and when,
-- and their last mail failure. INSTANCE-LOCAL, not auth state, never in a Backup
-- (it is on the coverage test's exclusion list), and never columns of `users`:
-- the change hash covers every column of `users`, `updated_at` included, so a
-- mark written through that row would change the hash with no change of data
-- and the scheduler would mail a Backup it had just mailed. A write here never
-- touches `users`.
--
-- A User with no row has the defaults (alerts on, Backups by mail off, no
-- marks), so nothing is backfilled and a row is made by the first write. Rows
-- are updated in place and NEVER deleted: no hard-delete exemption is needed or
-- claimed, and the foreign key to `users` has no cascade, so a hard delete of a
-- User who has a row is refused. household_id is here so every statement filters
-- it in SQL (BOOTSTRAP.md section 4), and the composite foreign key makes a row
-- naming a User of another Household impossible by construction.
--
-- The marks move only when a send succeeds (#380), or are cleared (a change of
-- the User's email, a change of the Backup passphrase). No instant defaults to
-- the database's clock: the application's is passed in (ADR 0006 R2).
CREATE TABLE mail_settings (
    user_id            TEXT PRIMARY KEY NOT NULL,
    household_id       TEXT NOT NULL,
    -- Covers only the off-site alert and its recovery (ADR 0009, M5).
    backup_alerts      INTEGER NOT NULL DEFAULT 1,
    backups_by_mail    TEXT NOT NULL DEFAULT 'off',
    -- The Backup last mailed to this User: the 12 hex digits of its change hash,
    -- as its file name carries them (hash12), and the instant it was mailed.
    -- Both or neither.
    last_mailed_hash12 TEXT,
    last_mailed_at     TEXT,
    -- The last failed send: its code and instant, cleared by the next success.
    -- Both or neither. The code is the mailer's own word for why (internal/email),
    -- never the relay's reply, an address or a host.
    last_failure_code  TEXT,
    last_failure_at    TEXT,

    FOREIGN KEY (household_id, user_id) REFERENCES users (household_id, id),
    CONSTRAINT mail_settings_user_id_uuid
        CHECK (user_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT mail_settings_household_id_uuid
        CHECK (household_id GLOB '[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f]-[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]'),
    CONSTRAINT mail_settings_backup_alerts_boolean
        CHECK (backup_alerts IN (0, 1)),
    CONSTRAINT mail_settings_backups_by_mail_known
        CHECK (backups_by_mail IN ('off', 'daily', 'weekly')),
    CONSTRAINT mail_settings_last_mailed_hash12_shape
        CHECK (last_mailed_hash12 IS NULL
               OR (length(last_mailed_hash12) = 12 AND last_mailed_hash12 NOT GLOB '*[^0-9a-f]*')),
    CONSTRAINT mail_settings_last_mailed_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', last_mailed_at) IS last_mailed_at),
    CONSTRAINT mail_settings_last_mailed_both_or_neither
        CHECK ((last_mailed_hash12 IS NULL) = (last_mailed_at IS NULL)),
    CONSTRAINT mail_settings_last_failure_code_not_blank
        CHECK (last_failure_code IS NULL OR trim(last_failure_code) <> ''),
    CONSTRAINT mail_settings_last_failure_at_instant
        CHECK (strftime('%Y-%m-%dT%H:%M:%fZ', last_failure_at) IS last_failure_at),
    CONSTRAINT mail_settings_last_failure_both_or_neither
        CHECK ((last_failure_code IS NULL) = (last_failure_at IS NULL))
) STRICT;

-- A passphrase clear asks whether any Member of the Household has Backups by
-- mail on, and the passphrase change clears every Member's marks: both by
-- household_id.
CREATE INDEX mail_settings_household_idx ON mail_settings (household_id);

-- +goose Down
-- Reverse order of creation, so foreign keys drop before their targets.

DROP TABLE IF EXISTS mail_settings;
DROP TABLE IF EXISTS expenses;
DROP TABLE IF EXISTS allocations;
DROP TABLE IF EXISTS monthly_budgets;
DROP TABLE IF EXISTS budgets;
DROP TABLE IF EXISTS categories;
DROP TABLE IF EXISTS pockets;
DROP TABLE IF EXISTS login_attempts;
DROP TABLE IF EXISTS invitations;
DROP TABLE IF EXISTS onboarding_handshakes;
DROP TABLE IF EXISTS sessions;
DROP TABLE IF EXISTS credentials;
DROP TABLE IF EXISTS users;
DROP TABLE IF EXISTS households;
