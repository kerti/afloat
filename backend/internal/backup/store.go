package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// Store is AFLOAT_BACKUP_DIR: the Backups on the volume, listed from their names
// alone. It never opens a file to list one (ADR 0007, Q7; what opens one is a
// proof, prove.go), and a request's name
// never reaches a path: the only paths it joins are names it read out of the
// directory itself.
type Store struct {
	dir string

	// mu guards the records of the last Restore (lastrestore.go); gen counts the
	// writes and removals of each Household's.
	mu  sync.Mutex
	gen map[uuid.UUID]uint64
	// writeRecordFile writes a record; nil is ReplaceFileAtomic. A test makes it
	// fail.
	writeRecordFile func(dir, name string, fill func(w io.Writer) error) error

	proofs proofs
	// openToProve opens a Backup to be proven and renameAside moves a damaged one;
	// nil is os.Open and os.Rename. A test counts or fails them.
	openToProve func(path string) (*os.File, error)
	renameAside func(from, to string) error
}

// NewStore is the store over dir, which must exist.
func NewStore(dir string) *Store { return &Store{dir: dir, gen: map[uuid.UUID]uint64{}} }

// Dir is the directory.
func (s *Store) Dir() string { return s.dir }

// Entry is one Backup on the volume, as the list shows it.
type Entry struct {
	Name Name
	Size int64
}

// FileName is the entry's file name in the directory.
func (e Entry) FileName() string { return e.Name.String() }

// List is a Household's Backups, newest first (taken_at, then name). It reads
// the directory's names and each match's size and opens nothing. A name that is
// not the app's (a file someone dropped in, another Household's Backup, a
// look-alike, a temporary file, a directory) is not a Backup of this Household
// and is left alone.
func (s *Store) List(householdID uuid.UUID) ([]Entry, error) {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("backup: list %s: %w", s.dir, err)
	}
	entries := make([]Entry, 0, len(des))
	present := map[string]bool{}
	for _, de := range des {
		name, ok := ParseName(de.Name())
		if !ok || name.HouseholdID != householdID {
			continue
		}
		info, err := de.Info()
		if err != nil {
			// Taken away between the listing and the stat: not there.
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("backup: stat a Backup: %w", err)
		}
		// A symlink, a directory or a socket under a Backup's name is not one.
		if !info.Mode().IsRegular() {
			continue
		}
		present[de.Name()] = true
		// Damaged and not movable: not a Backup, so not counted or sent either.
		if s.proofs.isCondemned(de.Name(), stampOf(info)) {
			continue
		}
		entries = append(entries, Entry{Name: name, Size: info.Size()})
	}
	s.proofs.keep(householdID, present)
	slices.SortFunc(entries, func(a, b Entry) int {
		if c := b.Name.TakenAt.Compare(a.Name.TakenAt); c != 0 {
			return c
		}
		return strings.Compare(b.FileName(), a.FileName())
	})
	return entries, nil
}

// Find selects among a Household's own listed Backups by exact match. The
// requested text is only ever compared, never joined into a path, so a
// traversal, an unknown name and another Household's name are all ErrNotFound,
// one answer.
func (s *Store) Find(householdID uuid.UUID, requested string) (Entry, error) {
	entries, err := s.List(householdID)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range entries {
		if e.FileName() == requested {
			return e, nil
		}
	}
	return Entry{}, ErrNotFound
}

// Open opens a listed entry to be read. The path is the entry's own name,
// which came out of the directory.
func (s *Store) Open(e Entry) (*os.File, error) {
	f, err := os.Open(filepath.Join(s.dir, e.FileName()))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			// Retention took it between the list and the open.
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("backup: open a Backup: %w", err)
	}
	return f, nil
}

// Newest is the newest Backup that is not pre-restore (ADR 0007, N1), the one
// "changed", Take now's "nothing is new" and the status line compare with. A
// pre-restore file never leaves the server, so one aborted Restore would
// otherwise leave the Household's current state covered by it alone. Nor is it one
// dated after now: a clock that ran ahead stamped it, and it would stand for the
// latest until time caught up with it (#409, ruled 27 Dec 2026).
func Newest(entries []Entry, now time.Time) (Entry, bool) {
	for _, e := range entries {
		if e.Name.Kind != KindPreRestore && !e.Name.TakenAt.After(now) {
			return e, true
		}
	}
	return Entry{}, false
}

// holdsWindow is the newest scheduled Backup taken inside the window that ends
// now, less its tolerance. One dated after now does not hold it: a clock that ran
// ahead stamped it, and letting it block would stop scheduled Backups until time
// caught up with it (#396).
func holdsWindow(entries []Entry, now time.Time) (Entry, bool) {
	for _, e := range entries {
		age := now.Sub(e.Name.TakenAt)
		if e.Name.Kind == KindScheduled && age >= 0 && age < ScheduledWindow-WindowTolerance {
			return e, true
		}
	}
	return Entry{}, false
}

// Retain keeps a Household's newest 7 scheduled, 3 manual and 3 pre-restore
// Backups, each kind in a quota of its own, and removes the rest. Those dated
// after now are counted apart, in a quota of the same size (#411, ruled 27 Dec
// 2026): a clock that ran ahead stamped them, and counted together they would sort
// first and push out the real ones. The one pre-restore Backup the last Restore's
// record names is spared while the record is there, so there can be a fourth
// (#374); if a record is there and cannot be read, no pre-restore Backup is
// removed in this pass. keep is the Backup just written and is never removed,
// wherever it sorts: a backstop, since #411 counts apart what used to sort before
// it after a clock stepped back (#394). It touches only names the app wrote for this
// Household (List's), so a file someone put in the directory is never deleted by
// it. It carries on past a file it could not remove, and reports the first
// failure.
func (s *Store) Retain(householdID uuid.UUID, keep string, now time.Time) error {
	entries, err := s.List(householdID)
	if err != nil {
		return err
	}
	rec, _, recErr := s.readLastRestore(householdID)
	unknown := recErr != nil && !errors.Is(recErr, fs.ErrNotExist) && !errors.Is(recErr, errBadRecord)
	type side struct {
		kind   Kind
		future bool
	}
	kept := map[side]int{}
	var first error
	if unknown {
		first = recErr
	}
	for _, e := range entries {
		of := side{e.Name.Kind, e.Name.TakenAt.After(now)}
		kept[of]++
		if kept[of] <= e.Name.Kind.Quota() || e.FileName() == keep {
			continue
		}
		if e.Name.Kind == KindPreRestore && (unknown || recErr == nil && e.FileName() == rec.preRestore.String()) {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, e.FileName())); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = fmt.Errorf("backup: remove an old Backup: %w", err)
		}
	}
	return first
}

// SweepTemp removes the temporary files a crash left (the TempPrefix). `serve`
// runs it at boot, before the database copy, the scheduler and the listener:
// nothing else holds one then.
func (s *Store) SweepTemp() {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		slog.Warn("backup: sweep temporary files", sqlite.ErrAttr(err))
		return
	}
	for _, de := range des {
		if !strings.HasPrefix(de.Name(), TempPrefix) || !de.Type().IsRegular() {
			continue
		}
		if err := os.Remove(filepath.Join(s.dir, de.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("backup: remove a temporary file", sqlite.ErrAttr(err))
		}
	}
}

// CheckWritableDir refuses, naming it, a backup directory that is missing or
// that this process cannot write, so the app does not boot into a state where
// every Backup would fail at its first write. It is `serve`'s, beside the
// database directory's check, and not config.Load's, so `healthcheck` and
// `reset-password` never ask for a volume they do not use.
func CheckWritableDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("the backup directory %s cannot be used: %w", dir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("the backup directory %s is not a directory", dir)
	}
	f, err := os.CreateTemp(dir, ".afloat-write-check-*")
	if err != nil {
		return fmt.Errorf("the backup directory %s is not writable by this process: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	if err := os.Remove(name); err != nil {
		return fmt.Errorf("the backup directory %s is not writable by this process: %w", dir, err)
	}
	return nil
}
