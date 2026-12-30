package backup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// A Member's mail settings and the marks that go with them (ADR 0009, *Per-Member
// settings*; rulings L1 to L5 on #378). They are in a table of their own, keyed
// on the User, instance-local and in no Backup, and a write to them never
// touches `users`: the change hash covers every column of that table, so a mark
// written through it would make the scheduler mail a Backup it had just mailed.
// A User with no row has the defaults, and nothing is backfilled.

// MailMode is how often a Member wants the newest Backup mailed to them.
type MailMode string

const (
	MailOff    MailMode = "off"
	MailDaily  MailMode = "daily"
	MailWeekly MailMode = "weekly"
)

func (m MailMode) valid() bool { return m == MailOff || m == MailDaily || m == MailWeekly }

// MailFailure is a Member's last failed mail: its code (the mailer's own word or
// the send's, never the relay's reply) and the instant.
type MailFailure struct {
	Code string
	At   time.Time
}

// MailSettings is one Member's settings and the marks the app keeps for them.
// LastMailedAt is the zero time when no Backup has been mailed to them, and
// LastFailure is nil after a success. The mark of which Backup was last mailed
// (its hash12) is the send's alone (mailsend.go) and is not part of the answer.
type MailSettings struct {
	BackupAlerts  bool
	BackupsByMail MailMode
	LastMailedAt  time.Time
	LastFailure   *MailFailure
}

// MailInput is the two settings a Member sets.
type MailInput struct {
	BackupAlerts  bool
	BackupsByMail MailMode
}

// ErrMailPasswordRequired is a turn-on of Backups by mail whose password was not
// checked. The handler asks first, so this is the net under it: the decision is
// taken again inside the write's transaction, where nothing can change the
// current mode between the question and the write.
var ErrMailPasswordRequired = errors.New("backup: the current password is required to turn Backups by mail on")

// ErrBackupsByMailNeedsPassphrase is turning Backups by mail on while the
// Household has no Backup passphrase (ADR 0009, M6: a code of its own, apart
// from off-site storage's ErrPassphraseNotSet).
var ErrBackupsByMailNeedsPassphrase = errors.New("backup: Backups by mail need a Backup passphrase")

// defaultMailSettings is what a User with no row has: alerts on, Backups by mail
// off, no marks.
func defaultMailSettings() MailSettings {
	return MailSettings{BackupAlerts: true, BackupsByMail: MailOff}
}

func mailSettingsFrom(row db.MailSetting) (MailSettings, error) {
	mode := MailMode(row.BackupsByMail)
	if !mode.valid() {
		return MailSettings{}, fmt.Errorf("backup: a mail setting holds %q, which is no mode", row.BackupsByMail)
	}
	out := MailSettings{BackupAlerts: row.BackupAlerts, BackupsByMail: mode}
	if row.LastMailedAt.Valid {
		out.LastMailedAt = row.LastMailedAt.Time
	}
	if row.LastFailureCode != nil && row.LastFailureAt.Valid {
		out.LastFailure = &MailFailure{Code: *row.LastFailureCode, At: row.LastFailureAt.Time}
	}
	return out, nil
}

// readMail is the Member's row, or the defaults when there is none. The Household
// is in the statement's WHERE as well as the User, so a User id under another
// Household's finds nothing.
func readMail(ctx context.Context, q db.Querier, householdID, userID uuid.UUID) (MailSettings, error) {
	row, err := q.GetMailSettings(ctx, db.GetMailSettingsParams{UserID: userID, HouseholdID: householdID})
	if errors.Is(err, sql.ErrNoRows) {
		return defaultMailSettings(), nil
	}
	if err != nil {
		return MailSettings{}, fmt.Errorf("backup: read mail settings: %w", err)
	}
	return mailSettingsFrom(row)
}

// MailSettings is the Member's own settings and marks. Reading writes nothing.
func (s *Service) MailSettings(ctx context.Context, householdID, userID uuid.UUID) (MailSettings, error) {
	return readMail(ctx, s.q, householdID, userID)
}

// MailNeedsPassword says whether setting the Member's Backups by mail to `to`
// needs the current password: only when it goes from off to daily or weekly
// (L1). Changing between daily and weekly, turning it off and the alerts switch
// need none (L2), since nothing new leaves the server.
func (s *Service) MailNeedsPassword(ctx context.Context, householdID, userID uuid.UUID, to MailMode) (bool, error) {
	cur, err := readMail(ctx, s.q, householdID, userID)
	if err != nil {
		return false, err
	}
	return turnsOn(cur.BackupsByMail, to), nil
}

func turnsOn(from, to MailMode) bool { return from == MailOff && to != MailOff }

// SetMailSettings writes the Member's two settings and answers the whole. The
// password has been checked by the caller when MailNeedsPassword said it was
// needed: passwordVerified says so.
//
// Turning Backups by mail on, in this order: the password
// (ErrMailPasswordRequired), an unreadable settings file
// (ErrOffsiteNeedsAttention), then a Household with no Backup passphrase
// (ErrBackupsByMailNeedsPassphrase, M6), each refusing before anything is written. It runs
// under the Household's passphrase lock, so a clear of the passphrase, which
// asks whether anyone has Backups by mail on, and a turn-on cannot both pass
// their checks and leave Backups by mail on with no passphrase.
func (s *Service) SetMailSettings(ctx context.Context, householdID, userID uuid.UUID, in MailInput, passwordVerified bool, onTurnOn ...func()) (MailSettings, error) {
	if !in.BackupsByMail.valid() {
		return MailSettings{}, fmt.Errorf("backup: %q is no mail mode", in.BackupsByMail)
	}
	defer s.offsite.lock(householdID)()

	// The passphrase is read before the transaction, so the file read never
	// holds the one connection; the Household lock keeps it from changing until
	// the write commits. Its error is reported in the order below.
	var st PassphraseState
	var stErr error
	if in.BackupsByMail != MailOff {
		st, stErr = s.offsite.Passphrase(householdID)
	}

	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return MailSettings{}, fmt.Errorf("backup: begin mail settings write: %w", err)
	}
	// A no-op after Commit; every other return rolls the write back.
	defer func() { _ = tx.Rollback() }()
	ctx = txguard.Mark(ctx)
	q := db.New(tx)

	cur, err := readMail(ctx, q, householdID, userID)
	if err != nil {
		return MailSettings{}, err
	}
	turningOn := turnsOn(cur.BackupsByMail, in.BackupsByMail)
	if turningOn {
		if !passwordVerified {
			return MailSettings{}, ErrMailPasswordRequired
		}
		if stErr != nil {
			return MailSettings{}, stErr
		}
		if !st.Set {
			return MailSettings{}, ErrBackupsByMailNeedsPassphrase
		}
	}
	row, err := q.UpsertMailSettings(ctx, db.UpsertMailSettingsParams{
		UserID: userID, HouseholdID: householdID, BackupAlerts: in.BackupAlerts, BackupsByMail: string(in.BackupsByMail),
	})
	if err != nil {
		return MailSettings{}, fmt.Errorf("backup: write mail settings: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return MailSettings{}, fmt.Errorf("backup: commit mail settings: %w", err)
	}
	if turningOn {
		changed(onTurnOn)
	}
	return mailSettingsFrom(row)
}
