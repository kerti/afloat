package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// Undo last restore (docs/adr/go/0007-backups.md, "Undo last restore"; #374):
// the one-step way back to the pre-restore Backup the last Restore wrote, offered
// only while the rows are still the ones that Restore loaded, Budget Periods
// Afloat has since opened on its own aside.

// ErrUndoUnavailable is RESTORE_UNDO_UNAVAILABLE: there is no last Restore to
// undo from here, for whatever reason.
var ErrUndoUnavailable = errors.New("backup: the last Restore cannot be undone")

// UndoOffer is the offer to undo the last Restore.
type UndoOffer struct {
	// Name is the pre-restore Backup an undo restores, and TakenAt when it was
	// taken.
	Name       string
	TakenAt    time.Time
	RestoredAt time.Time
}

// restoredHash is what the offer compares: the change hash of what a Restore
// writes, so every section but Users, which it never writes (ADR 0007, N2), less
// the Budget Periods Afloat has opened on its own since restoredAt
// (withoutOpenedPeriods). A theme, a language, a new Member or the first read of
// a Period therefore ends no offer. The record's hash and the live one are both
// made here, with the one instant. The sections must be canonical.
func restoredHash(s Sections, restoredAt time.Time) (string, error) {
	s = withoutOpenedPeriods(s, sqlite.FormatInstant(restoredAt))
	s.Users = nil
	return s.ChangeHash()
}

// liveRestoredHash is restoredHash of the Household's rows now.
func (s *Service) liveRestoredHash(ctx context.Context, householdID uuid.UUID, restoredAt time.Time) (string, error) {
	rows, err := ReadRows(ctx, s.tx, householdID)
	if err != nil {
		return "", err
	}
	sections, err := rows.sections()
	if err != nil {
		return "", err
	}
	return restoredHash(sections, restoredAt)
}

// recordOfLastRestore is the Household's record. ok is false when there is none,
// a file that is not one being none, and removed. err is a failure that says
// nothing about the record.
func (s *Service) recordOfLastRestore(householdID uuid.UUID) (rec lastRestore, gen uint64, ok bool, err error) {
	rec, gen, err = s.store.readLastRestore(householdID)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return lastRestore{}, gen, false, nil
	case errors.Is(err, errBadRecord):
		s.dropRecord(householdID, gen)
		return lastRestore{}, gen, false, nil
	case err != nil:
		return lastRestore{}, gen, false, err
	}
	return rec, gen, true, nil
}

func (s *Service) dropRecord(householdID uuid.UUID, gen uint64) {
	if err := s.store.dropLastRestore(householdID, gen); err != nil {
		slog.Warn("backup: remove the record of the last Restore", sqlite.ErrAttr(err))
	}
}

// UndoOffer is the offer to undo the Household's last Restore, while it holds, as
// who sees it. A Member who is not in the pre-restore Backup is offered nothing
// and the offer stays for the others (#373, V3). An offer found to be over takes
// its record with it, for good. It reads no row when there is no record, or for a
// Member who is offered nothing. It takes no Household lock, so it does not queue behind a
// Restore's file work; with a record it reads the rows, which waits for the one
// database connection and so for a Restore's transaction. A failure to look (the database, the volume) is logged, offers nothing
// this time and removes nothing.
func (s *Service) UndoOffer(ctx context.Context, who Who) (UndoOffer, bool) {
	householdID := who.Household
	rec, gen, ok, err := s.recordOfLastRestore(householdID)
	if err != nil {
		logUnexpected("read the last restore", err)
	}
	if !ok || !slices.Contains(rec.members, who.Member.String()) {
		return UndoOffer{}, false
	}
	// The Backup is looked for after the record was read, never in an earlier
	// listing: a record is written after its Backup.
	if _, err := s.store.Find(householdID, rec.preRestore.String()); err != nil {
		if errors.Is(err, ErrNotFound) {
			s.dropRecord(householdID, gen)
		} else {
			logUnexpected("look for the last restore's backup", err)
		}
		return UndoOffer{}, false
	}
	live, err := s.liveRestoredHash(ctx, householdID, rec.restoredAt)
	if err != nil {
		logUnexpected("compare the rows with the last restore", err)
		return UndoOffer{}, false
	}
	if live != rec.loadedHash {
		s.dropRecord(householdID, gen)
		return UndoOffer{}, false
	}
	return UndoOffer{Name: rec.preRestore.String(), TakenAt: rec.preRestore.TakenAt, RestoredAt: rec.restoredAt}, true
}

// UndoRestore restores the pre-restore Backup the last Restore wrote, which name
// must be: the one the caller was shown (U7). An undo leaves an offer of its
// own, so without the name a repeated request would undo the undo. It is a
// Restore: a new pre-restore Backup, the same transaction and re-check, and a
// record of its own, so it can be undone too. The caller has asked for the
// Member's password first. It holds the Member's staged handle harmless. Whether
// the Member may is judged by the Backup itself, as any Restore's is, and not by
// the record's list.
//
// The offer is checked on the very rows the new pre-restore Backup holds, and the
// transaction holds the live rows to those, so a write at any moment after the
// check ends in a refusal with nothing changed. It returns that new pre-restore
// Backup.
func (s *Service) UndoRestore(ctx context.Context, who Who, name string) (Entry, error) {
	householdID := who.Household
	defer s.lock(householdID)()
	if err := sessionStillThere(ctx, s.q, who); err != nil {
		return Entry{}, err
	}

	rec, gen, ok, err := s.recordOfLastRestore(householdID)
	if err != nil {
		return Entry{}, err
	}
	// Another name leaves the record alone: the offer it makes may be good. The
	// name is only compared, never opened.
	if !ok || name != rec.preRestore.String() {
		return Entry{}, ErrUndoUnavailable
	}
	over := func() (Entry, error) {
		s.dropRecord(householdID, gen)
		return Entry{}, ErrUndoUnavailable
	}
	f, entry, err := s.Open(householdID, rec.preRestore.String())
	if errors.Is(err, ErrNotFound) {
		return over()
	}
	if err != nil {
		return Entry{}, err
	}
	defer func() { _ = f.Close() }()

	rows, err := ReadRows(ctx, s.tx, householdID)
	if err != nil {
		return Entry{}, err
	}
	sections, err := rows.sections()
	if err != nil {
		return Entry{}, err
	}
	live, err := restoredHash(sections, rec.restoredAt)
	if err != nil {
		return Entry{}, err
	}
	if live != rec.loadedHash {
		return over()
	}

	// A staging file of its own, outside the Members' handles.
	path, err := s.stager.create(f, UploadMaxBytes)
	if err != nil {
		return Entry{}, err
	}
	defer s.stager.remove(path)
	staged, err := os.Open(path)
	if err != nil {
		return Entry{}, fmt.Errorf("backup: open the staged file: %w", err)
	}
	defer func() { _ = staged.Close() }()
	file, load, err := s.judgeAndPrepare(staged, householdID, entry.Name.Hash12)
	if err != nil {
		return Entry{}, err
	}

	by := displayName(rows.Users, who.Member)
	pre, err := s.restoreOver(ctx, who, file, load, rows)
	if errors.Is(err, ErrRetry) {
		// The re-check refused, or the deadline passed. If what moved is part of
		// what a Restore writes, the offer is over.
		if now, lookErr := s.liveRestoredHash(ctx, householdID, rec.restoredAt); lookErr == nil && now != rec.loadedHash {
			return over()
		}
		// A commit that failed had already removed the record: nothing changed, and
		// nothing is left to try again.
		if _, _, ok, lookErr := s.recordOfLastRestore(householdID); lookErr == nil && !ok {
			return Entry{}, ErrUndoUnavailable
		}
	}
	if err != nil {
		return Entry{}, err
	}
	s.alertRestore(householdID, restoreEvent{
		undone: true, at: s.now(), by: by, takenAt: entry.Name.TakenAt, from: alertSource(entry.Name.Kind),
	})
	return pre, nil
}
