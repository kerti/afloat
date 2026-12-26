-- A User's mail settings and marks (docs/adr/go/0009, #378). Every statement
-- filters household_id in SQL, as every Household-scoped query does
-- (BOOTSTRAP.md section 4), and both ids come from the authenticated User, never
-- from the request. None of them touches users: the change hash covers every
-- column of users, updated_at included, so a write here that moved it would make
-- the scheduler mail a Backup it had just mailed (ADR 0009, M1).
--
-- A User with no row has the defaults. No row is ever deleted.

-- name: GetMailSettings :one
SELECT * FROM mail_settings
WHERE user_id = sqlc.arg(user_id) AND household_id = sqlc.arg(household_id);

-- The one write of the two settings. It leaves the marks alone: a row made here
-- has none, and a row that exists keeps its own. household_id in the conflict
-- branch is the same filter, so a row of another Household is never rewritten.
-- name: UpsertMailSettings :one
INSERT INTO mail_settings (user_id, household_id, backup_alerts, backups_by_mail)
VALUES (sqlc.arg(user_id), sqlc.arg(household_id), sqlc.arg(backup_alerts), sqlc.arg(backups_by_mail))
ON CONFLICT (user_id) DO UPDATE SET
    backup_alerts   = excluded.backup_alerts,
    backups_by_mail = excluded.backups_by_mail
WHERE mail_settings.household_id = excluded.household_id
RETURNING *;

-- A change of the account email forgets what was mailed to the old address and
-- how a send to it failed (ADR 0009, L5 on #378). No row, nothing to clear.
-- name: ClearMailMarksForUser :exec
UPDATE mail_settings SET
    last_mailed_hash12 = NULL,
    last_mailed_at     = NULL,
    last_failure_code  = NULL,
    last_failure_at    = NULL
WHERE user_id = sqlc.arg(user_id) AND household_id = sqlc.arg(household_id);

-- A change of the Backup passphrase clears both last-mailed marks of every
-- Member of the Household, so the next pass mails each the newest Backup under
-- the new passphrase (ADR 0009, M16). The failure is left: it says why the last
-- send failed, and a passphrase does not change that.
-- name: ClearMailedMarksForHousehold :exec
UPDATE mail_settings SET
    last_mailed_hash12 = NULL,
    last_mailed_at     = NULL
WHERE household_id = sqlc.arg(household_id);

-- Does any live Member of the Household have Backups by mail on? A clear of the
-- Backup passphrase asks (ADR 0009, M17). A deleted User is not a Member.
-- name: CountMembersWithBackupsByMail :one
SELECT count(*) AS members
FROM mail_settings m
JOIN users u ON u.id = m.user_id AND u.household_id = m.household_id
WHERE m.household_id = sqlc.arg(household_id)
  AND m.backups_by_mail <> 'off'
  AND u.deleted_at IS NULL;

-- Who is mailed Backups (ADR 0009, *Backups by mail*): the live Members of the
-- Household with a frequency on. A deleted User is not a Member.
-- name: ListBackupMailRecipients :many
SELECT m.*
FROM mail_settings m
JOIN users u ON u.id = m.user_id AND u.household_id = m.household_id
WHERE m.household_id = sqlc.arg(household_id)
  AND m.backups_by_mail <> 'off'
  AND u.deleted_at IS NULL
ORDER BY m.user_id;

-- Where a mail to one Member goes and how it is written: the account email at
-- the moment of sending, and the Member's own locale and time zone. A deleted
-- User has no row here, so they are never mailed.
-- name: GetMailAddressee :one
SELECT email, locale, time_zone
FROM users
WHERE id = sqlc.arg(user_id) AND household_id = sqlc.arg(household_id) AND deleted_at IS NULL;

-- A send that succeeded moves both last-mailed marks and clears the failure. A
-- Member who sent a Backup now without ever setting anything has no row yet, and
-- the columns' defaults are the Member's defaults. household_id in the conflict
-- branch is the same filter. Never touches users.
-- name: RecordMailSent :exec
INSERT INTO mail_settings (user_id, household_id, last_mailed_hash12, last_mailed_at)
VALUES (sqlc.arg(user_id), sqlc.arg(household_id), sqlc.arg(hash12), CAST(sqlc.arg(mailed_at) AS TEXT_INSTANT))
ON CONFLICT (user_id) DO UPDATE SET
    last_mailed_hash12 = excluded.last_mailed_hash12,
    last_mailed_at     = excluded.last_mailed_at,
    last_failure_code  = NULL,
    last_failure_at    = NULL
WHERE mail_settings.household_id = excluded.household_id;

-- A send that failed leaves the last-mailed marks alone, so the Member stays
-- due. The code is a word of the server's own, never the relay's. Never touches
-- users.
-- name: RecordMailFailure :exec
INSERT INTO mail_settings (user_id, household_id, last_failure_code, last_failure_at)
VALUES (sqlc.arg(user_id), sqlc.arg(household_id), sqlc.arg(code), CAST(sqlc.arg(failed_at) AS TEXT_INSTANT))
ON CONFLICT (user_id) DO UPDATE SET
    last_failure_code = excluded.last_failure_code,
    last_failure_at   = excluded.last_failure_at
WHERE mail_settings.household_id = excluded.household_id;

-- Who an Alert goes to (ADR 0009, *Alerts*): every live Member of the Household,
-- with where the mail goes, how it is written and their Backup alerts switch. A
-- Member with no row has the default, which is on. The Restore alerts ignore the
-- switch; the off-site alert and its recovery honour it. A deleted User is not a
-- Member.
-- name: ListAlertRecipients :many
SELECT u.email, u.locale, u.time_zone,
       CAST(COALESCE(m.backup_alerts, 1) AS INTEGER) AS backup_alerts
FROM users u
LEFT JOIN mail_settings m ON m.user_id = u.id AND m.household_id = u.household_id
WHERE u.household_id = sqlc.arg(household_id)
  AND u.deleted_at IS NULL
ORDER BY u.email;
