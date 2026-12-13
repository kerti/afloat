-- The rows every case starts from. The runner empties
-- every Afloat table and applies this file before each case, so no case
-- depends on what ran before it.
--
-- Fixed UUIDv7s rather than generated ones, because /me echoes them and a case
-- asserts its body by value. Column defaults are left to the schema - a
-- Household's reporting_currency, a User's locale - so /me also pins that
-- the backend reads the defaults as the schema sets them. The instants are the
-- exception: no column defaults to one (the application's clock is passed in,
-- ADR 0006 R2), so every row names its own, all one fixed moment in the past.
--
-- Every seeded password is `conformance-correct-horse`. The hash is Argon2id
-- at the cheapest cost it allows (m=8, t=1, p=1), the form testutil's
-- PasswordHash mints: the backend verifies a PHC string by the parameters
-- inside it, so the suite does not pay the production cost per sign-in. Hashes
-- the handlers write stay at the section 5.1 cost.

INSERT INTO households (id, household_display_name, created_at, updated_at) VALUES
    ('0192f0a0-0000-7000-8000-000000000001', 'Conformance Household',
     '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');

INSERT INTO users (id, household_id, email, user_display_name, created_at, updated_at) VALUES
    -- Can sign in.
    ('0192f0a0-0000-7000-8000-0000000000a1', '0192f0a0-0000-7000-8000-000000000001',
     'alice@example.com', 'Alice', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'),
    -- A User with no credential: signs in with nothing, and must be refused
    -- exactly like an unknown address (contract: localLogin).
    ('0192f0a0-0000-7000-8000-0000000000b1', '0192f0a0-0000-7000-8000-000000000001',
     'bob@example.com', 'Bob', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');

-- Soft-deleted, with a credential that would otherwise verify: a deleted User
-- is not a User (non-negotiable 4).
INSERT INTO users (id, household_id, email, user_display_name, created_at, updated_at, deleted_at) VALUES
    ('0192f0a0-0000-7000-8000-0000000000c1', '0192f0a0-0000-7000-8000-000000000001',
     'carol@example.com', 'Carol', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z',
     '2026-01-02T00:00:00.000Z');

INSERT INTO credentials (user_id, password_hash, created_at, updated_at) VALUES
    ('0192f0a0-0000-7000-8000-0000000000a1',
     '$argon2id$v=19$m=8,t=1,p=1$w8HI8VSw5dlDn4EfAGVkYA$SwyCYUbsmL/vs0TcGJtAWtoQz6icqehkREPMEUJMsXM',
     '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z'),
    ('0192f0a0-0000-7000-8000-0000000000c1',
     '$argon2id$v=19$m=8,t=1,p=1$w8HI8VSw5dlDn4EfAGVkYA$SwyCYUbsmL/vs0TcGJtAWtoQz6icqehkREPMEUJMsXM',
     '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z');
