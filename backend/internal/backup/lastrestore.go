package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The record of a Household's last Restore (ADR 0007, "Undo last restore";
// #374): one small file per Household in the backup directory, outside the
// database and outside every Backup. Its name is no Backup's and carries no
// TempPrefix, so no listing, retention pass, upload, mail or boot sweep takes it
// for one. It is what the offer to undo is made from, and nothing else.

// lastRestore is the record.
type lastRestore struct {
	// preRestore is the pre-restore Backup the Restore wrote.
	preRestore Name
	// loadedHash is restoredHash of the rows the Restore loaded.
	loadedHash string
	// restoredAt is when, by the application's clock.
	restoredAt time.Time
	// members are the ids of the Users in preRestore who are not soft-deleted:
	// who is offered the undo (#373, V3).
	members []string
}

// lastRestoreJSON is the record as the file holds it.
type lastRestoreJSON struct {
	PreRestoreBackup string `json:"pre_restore_backup"`
	LoadedHash       string `json:"loaded_hash"`
	RestoredAt       string `json:"restored_at"`
	// MemberIDs is kept here so that GET /backups never opens the Backup.
	MemberIDs []string `json:"member_ids"`
}

// lastRestoreMaxBytes is far more than a record holds: a larger file is not one.
// A Member's id takes 39 bytes of it, so it has room for over 13,000 Members; a
// Household with more would be offered no undo.
const lastRestoreMaxBytes = 512 << 10

// errBadRecord is a record file that was read and is not one the app wrote for
// this Household.
var errBadRecord = errors.New("backup: the record of the last Restore is not one")

func lastRestoreName(householdID uuid.UUID) string {
	return "afloat-last-restore-" + householdID.String() + ".json"
}

// readLastRestore reads the Household's record. No record is fs.ErrNotExist and a
// file that is not one is errBadRecord; any other error says nothing about what
// the file holds. gen is the record's generation at this read, for
// dropLastRestore.
func (s *Store) readLastRestore(householdID uuid.UUID) (rec lastRestore, gen uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gen = s.gen[householdID]
	f, err := os.Open(filepath.Join(s.dir, lastRestoreName(householdID)))
	if err != nil {
		return lastRestore{}, gen, fmt.Errorf("backup: open the record of the last Restore: %w", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, lastRestoreMaxBytes+1))
	if err != nil {
		return lastRestore{}, gen, fmt.Errorf("backup: read the record of the last Restore: %w", err)
	}
	rec, ok := parseLastRestore(raw, householdID)
	if !ok {
		return lastRestore{}, gen, errBadRecord
	}
	return rec, gen, nil
}

// parseLastRestore holds a record to what the app writes: a pre-restore Backup of
// this Household, a whole hash, an instant in the stored form and at least one
// Member's id, each canonical.
func parseLastRestore(raw []byte, householdID uuid.UUID) (lastRestore, bool) {
	var j lastRestoreJSON
	if len(raw) > lastRestoreMaxBytes || json.Unmarshal(raw, &j) != nil {
		return lastRestore{}, false
	}
	name, ok := ParseName(j.PreRestoreBackup)
	if !ok || name.HouseholdID != householdID || name.Kind != KindPreRestore {
		return lastRestore{}, false
	}
	if len(j.LoadedHash) != 64 || !instantOK(j.RestoredAt) {
		return lastRestore{}, false
	}
	at, err := sqlite.ParseInstant(j.RestoredAt)
	if err != nil {
		return lastRestore{}, false
	}
	if len(j.MemberIDs) == 0 {
		return lastRestore{}, false
	}
	for _, s := range j.MemberIDs {
		if id, err := uuid.Parse(s); err != nil || id.String() != s {
			return lastRestore{}, false
		}
	}
	return lastRestore{preRestore: name, loadedHash: j.LoadedHash, restoredAt: at, members: j.MemberIDs}, true
}

// writeLastRestore replaces the Household's record, atomically and 0600.
func (s *Store) writeLastRestore(householdID uuid.UUID, rec lastRestore) error {
	raw, err := json.Marshal(lastRestoreJSON{
		PreRestoreBackup: rec.preRestore.String(),
		LoadedHash:       rec.loadedHash,
		RestoredAt:       sqlite.FormatInstant(rec.restoredAt),
		MemberIDs:        rec.members,
	})
	if err != nil {
		return fmt.Errorf("backup: encode the record of the last Restore: %w", err)
	}
	write := s.writeRecordFile
	if write == nil {
		write = ReplaceFileAtomic
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gen[householdID]++
	return write(s.dir, lastRestoreName(householdID), func(w io.Writer) error {
		_, err := w.Write(raw)
		return err
	})
}

// clearLastRestore removes the Household's record, whatever it says.
func (s *Store) clearLastRestore(householdID uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.removeLastRestoreLocked(householdID)
}

// dropLastRestore removes the record a read judged and found over, and only that
// one: a record written or removed since gen was read is left alone. So a read
// takes no Household lock and still cannot remove what a Restore wrote while it
// was looking at the rows. The generation is in memory,
// which one process per database file makes enough (ADR 0006).
func (s *Store) dropLastRestore(householdID uuid.UUID, gen uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gen[householdID] != gen {
		return nil
	}
	return s.removeLastRestoreLocked(householdID)
}

func (s *Store) removeLastRestoreLocked(householdID uuid.UUID) error {
	s.gen[householdID]++
	err := os.Remove(filepath.Join(s.dir, lastRestoreName(householdID)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("backup: remove the record of the last Restore: %w", err)
	}
	return syncDir(s.dir)
}
