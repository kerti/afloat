package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// `afloat restore <file>` (docs/adr/go/0007-backups.md, "afloat restore <file>:
// a lost instance"): the operator's command that puts a Household on an
// instance that lost it. It is the in-app Restore's mirror image, and shares its
// judgement and its INSERTs: the same Decode, Verify and CheckRows, the same
// loadSet and the same totals proof, so that no two of them can disagree about
// what a valid file is. What differs is what the instance holds. The in-app
// Restore replaces rows in a Household that is there and writes no User; this
// loads a Household that is not there, with the file's ids, and writes its
// Users, which is the one place that does.
//
// It takes an io.Reader, so that an encrypted file's decrypted staging file
// (DecryptToFile, which `afloat restore` uses for an `.age` file) can stand where
// a file does.

// ErrHouseholdHeld is the refusal that says to use the in-app Restore: this
// instance already holds the file's Household, so there is nothing to load and,
// by ruling (17 Dec 2026, O3), nothing is replaced.
var ErrHouseholdHeld = errors.New("backup: this instance already holds the file's Household")

// ErrNoMember is a file whose Household has no live User (ruled 23 Dec 2026,
// R4): nobody could ever sign in to it, and `reset-password` refuses a User with
// no credential, so loading it would leave a Household no one can reach.
var ErrNoMember = errors.New("backup: the file's Household has no live Member")

// EmailTakenError is an address of the file that a live User of another
// Household holds. It carries the address: the operator already sees every row
// of the instance, and the in-app one-code rule is about a Member probing.
type EmailTakenError struct{ Email string }

func (e *EmailTakenError) Error() string {
	return "backup: the address " + e.Email + " is held by a live User of another Household"
}

// CommitError is a commit that failed: the one failure after which the outcome
// is not known to the caller, so it is never reported as "nothing was written".
type CommitError struct{ Err error }

func (e *CommitError) Error() string { return "commit: " + e.Err.Error() }
func (e *CommitError) Unwrap() error { return e.Err }

// Member is a live User of the file: a person the command must give a password,
// because a Backup holds none.
type Member struct {
	ID    uuid.UUID
	Email string
	Name  string
}

// Loadable is a Backup that was read and judged for loading into an instance
// that lacks its Household.
type Loadable struct {
	file      *File
	household uuid.UUID
	load      loadSet
	users     []db.LoadInsertUserParams
	members   []Member
}

// ReadLoadable reads a plain Backup from r and judges it: the cap on what is
// read, then Decode, then the file's own totals, then every row against the
// rules of a valid file, the order the in-app Restore refuses in. It asks
// nothing of the instance. A file over UploadMaxBytes is *TooLargeError, as an
// upload of the same size is.
func ReadLoadable(r io.Reader) (*Loadable, error) {
	raw, err := io.ReadAll(io.LimitReader(r, UploadMaxBytes+1))
	if err != nil {
		// The bytes failed, not the file: a path that is not a file, a read that
		// failed. The caller says which, as the upload's does with the same type.
		return nil, &SourceError{Err: err}
	}
	if int64(len(raw)) > UploadMaxBytes {
		return nil, &TooLargeError{Limit: LimitUploadBytes, Max: UploadMaxBytes}
	}
	file, err := Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	// The in-app Restore holds the file to the session's Household; here the
	// Household is the file's own, so what is asked of its id is only that it is
	// one. Verify then proves the totals against the rows.
	if !idOK(file.HouseholdID) {
		return nil, ErrUnreadable
	}
	if err := file.Verify(file.HouseholdID); err != nil {
		return nil, err
	}
	if err := file.CheckRows(); err != nil {
		return nil, err
	}
	household, err := uuid.Parse(file.HouseholdID)
	if err != nil {
		return nil, ErrUnreadable
	}
	load, err := prepare(file, household)
	if err != nil {
		return nil, err
	}
	users, members, err := prepareUsers(file, household)
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		return nil, ErrNoMember
	}
	return &Loadable{file: file, household: household, load: load, users: users, members: members}, nil
}

// prepareUsers is the file's Users as the INSERT takes them, and its live ones
// as Members, in the order the command lists them: by email, as bytes, which are
// lowercase already (a file's address is normalised, and unique among live
// Users).
func prepareUsers(f *File, household uuid.UUID) ([]db.LoadInsertUserParams, []Member, error) {
	inst := func(s string) (sqlite.Instant, error) {
		t, err := sqlite.ParseInstant(s)
		return sqlite.NewInstant(t), err
	}
	users := make([]db.LoadInsertUserParams, 0, len(f.Users))
	var members []Member
	for _, u := range f.Users {
		id, err1 := uuid.Parse(u.ID)
		c, err2 := inst(u.CreatedAt)
		up, err3 := inst(u.UpdatedAt)
		var d sqlite.Instant
		var err4 error
		if u.DeletedAt != nil {
			d, err4 = inst(*u.DeletedAt)
		}
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			return nil, nil, ErrUnreadable
		}
		users = append(users, db.LoadInsertUserParams{
			ID: id, HouseholdID: household, Email: u.Email, UserDisplayName: u.UserDisplayName,
			Locale: u.Locale, TimeZone: u.TimeZone, Appearance: u.Appearance,
			CreatedAt: c, UpdatedAt: up, DeletedAt: d,
		})
		if u.DeletedAt == nil {
			members = append(members, Member{ID: id, Email: u.Email, Name: u.UserDisplayName})
		}
	}
	slices.SortFunc(members, func(a, b Member) int { return strings.Compare(a.Email, b.Email) })
	return users, members, nil
}

// TakenAt is when the file's Backup was taken. ReadLoadable has judged it, so it
// parses.
func (l *Loadable) TakenAt() time.Time {
	t, _ := sqlite.ParseInstant(l.file.TakenAt)
	return t
}

// HouseholdID is the Household the file holds.
func (l *Loadable) HouseholdID() uuid.UUID { return l.household }

// Members are the file's live Users, by email: who is to be given a password.
func (l *Loadable) Members() []Member { return slices.Clone(l.members) }

// Counts are the file's own, for what the command says it did.
func (l *Loadable) Counts() RowCounts { return l.file.Totals.Rows }

// Check asks the instance what only it can answer, in the order the command
// refuses: does it hold the file's Household (ErrHouseholdHeld), and does a live
// User of another Household hold an address of the file (*EmailTakenError).
// Because the Household is not on the instance, any live holder of an address is
// another Household's. The command asks before it prompts, and again inside its
// transaction.
func (l *Loadable) Check(ctx context.Context, q db.Querier) error {
	held, err := q.LoadHouseholdHeld(ctx, l.household)
	if err != nil {
		return fmt.Errorf("backup: look for the Household: %w", err)
	}
	if held {
		return ErrHouseholdHeld
	}
	for _, m := range l.members {
		taken, err := q.LiveUserHoldsEmail(ctx, m.Email)
		if err != nil {
			return fmt.Errorf("backup: look for an address: %w", err)
		}
		if taken {
			return &EmailTakenError{Email: m.Email}
		}
	}
	return nil
}

// Opener begins the write transaction: BEGIN IMMEDIATE, *txguard.Pool.
type Opener interface {
	Begin(ctx context.Context) (txguard.Tx, error)
}

// Load writes the Household in one BEGIN IMMEDIATE transaction and nothing
// outside it: the Household with the file's id and settings, its Users (the
// file's columns, no credential), a credential for each live Member from hashes
// (the hash of the password the operator gave, never the password), the six
// tables with the in-app Restore's own INSERTs, and the totals proof before the
// commit. A refusal at any step rolls the whole of it back. The caller hashes
// first, so the write lock is held for statements and not for Argon2, and an
// abandoned prompt has written nothing. now is the application's clock and the
// credentials' instant.
//
// There is no deadline here, as the in-app Restore has one: a Restore holds up
// the requests of a running server, and this command is for an instance that has
// nothing to serve, where a Household too big for a deadline would otherwise be
// one the operator could not load at all.
func (l *Loadable) Load(ctx context.Context, opener Opener, hashes map[uuid.UUID]string, now time.Time) error {
	for _, m := range l.members {
		if hashes[m.ID] == "" {
			return fmt.Errorf("backup: no password hash for a Member of the file")
		}
	}
	tx, err := opener.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	ctx = txguard.Mark(ctx)
	prepared := newPreparing(tx)
	defer prepared.close()
	q := db.New(prepared)

	// The instance is asked again under the write lock: what it held a prompt ago
	// is not what it holds now.
	if err := l.Check(ctx, q); err != nil {
		return err
	}
	h := l.load.household
	settings, err := q.LoadInsertHousehold(ctx, db.LoadInsertHouseholdParams{
		ID: l.household, HouseholdDisplayName: h.HouseholdDisplayName, ReportingCurrency: h.ReportingCurrency,
		PeriodStartDay: h.PeriodStartDay, DayStartsAt: h.DayStartsAt, ExpectedMonthlyIncome: h.ExpectedMonthlyIncome,
		AllowanceMode: h.AllowanceMode, CreatedAt: h.CreatedAt, UpdatedAt: h.UpdatedAt,
	})
	if err != nil {
		return settle(ctx, err)
	}
	for _, u := range l.users {
		if err := q.LoadInsertUser(ctx, u); err != nil {
			return settle(ctx, err)
		}
	}
	at := sqlite.NewInstant(now)
	for _, m := range l.members {
		if err := q.CreateCredential(ctx, db.CreateCredentialParams{UserID: m.ID, PasswordHash: hashes[m.ID], Now: at}); err != nil {
			return settle(ctx, err)
		}
	}
	if err := l.load.insert(ctx, q); err != nil {
		return settle(ctx, err)
	}
	if err := proveTotals(ctx, q, l.household, l.file.Totals, settings); err != nil {
		return settle(ctx, err)
	}
	// The Users are not in proveTotals' sums: counted here, in the database.
	written, err := q.BackupUsers(ctx, l.household)
	if err != nil {
		return settle(ctx, err)
	}
	if len(written) != l.file.Totals.Rows.Users {
		return ErrTotalsMismatch
	}
	if err := tx.Commit(); err != nil {
		return &CommitError{Err: err}
	}
	return nil
}
