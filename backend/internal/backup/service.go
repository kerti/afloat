package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

var errNoCheck = errors.New("backup: no integrity check is set, so no Backup is written")

// ScheduledWindow is how old the newest scheduled Backup must be, less
// WindowTolerance, before another is written (ADR 0007, D5; ADR 0009, M24). It
// runs on scheduled Backups only: a manual one does not reset it, so the seven
// scheduled ones keep standing for seven days.
const ScheduledWindow = 24 * time.Hour

// Deps is what a Service is built from. Now is the application's clock, passed
// in and never read from the system (ADR 0006 R2): every instant in a Backup,
// its name and the 24 h window come from it, so a test steps it.
type Deps struct {
	Querier  db.Querier
	Beginner Beginner
	// Dir is AFLOAT_BACKUP_DIR, which must exist and be writable (CheckWritableDir).
	Dir string
	Now func() time.Time
	// After arms the timer that deletes a staged file when its time is up, and
	// returns what stops it; nil is time.AfterFunc. A test hands the timers of its
	// own clock.
	After func(d time.Duration, f func()) (stop func())
	// Check is sqlite.QuickCheck over the database Querier and Beginner reach,
	// run before a scheduled or manual Backup is written (#427). With none, no
	// such Backup is written.
	Check func(context.Context) error
	// AppVersion is what the binary says it is. Informational: it is in the file
	// and in no hash.
	AppVersion string
	// OffsiteDir is the off-site settings directory, beside the database
	// (offsite.DirFor), and never AFLOAT_BACKUP_DIR: the folder most likely to be
	// copied off the host would put the keys and passphrase beside the Backups they
	// protect. Empty means no settings file can be used, which every Household's
	// status then says.
	OffsiteDir string
	// OffsiteDial builds the client for a destination; nil is the real one.
	OffsiteDial Dialer
}

// Service is Backups for the Household: what one Take now and one scheduler
// pass both do, so that the two cannot disagree about what is new.
//
// Lock order: a Household's lock, and inside it publishMu (a write), Store.mu
// (retention) or, for a press, Offsite.cfg and then Offsite.mu. presses.mu is
// taken alone, and a request waiting for a visit holds none of them.
type Service struct {
	q       db.Querier
	tx      Beginner
	store   *Store
	now     func() time.Time
	check   func(context.Context) error
	version string

	mu    sync.Mutex
	locks map[uuid.UUID]*sync.Mutex

	stager  *Stager
	offsite *Offsite
	mail    mailing
	alerts  alertGroup
	presses *presses
	// afterAsk is a test's seam: it runs once a press is queued.
	afterAsk func()

	// The seams of the Restore's hammers (ADR 0007, "Tests"), set by a test in
	// this package and nothing in production: a hook that runs in the gap between
	// the pre-restore Backup and the transaction, one after the commit, and a
	// switch that turns the hash re-check off for the red proof that shows what it
	// is for.
	afterPreRestore func()
	// afterClaim runs once a Restore has its staged file, before it waits for
	// the Household's lock.
	afterClaim  func()
	skipRecheck bool
	afterCommit func()
	// decode is the decoder a staged file is read with; nil is Decode. A test
	// puts a spy here to show that nothing reaches it from a stream that did not
	// end cleanly.
	decode func(io.Reader) (*File, error)
}

func NewService(d Deps) *Service {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	check := d.Check
	if check == nil {
		check = func(context.Context) error { return errNoCheck }
	}
	store := NewStore(d.Dir)
	s := &Service{
		q: d.Querier, tx: d.Beginner, store: store, now: now, check: check, version: d.AppVersion,
		locks:   map[uuid.UUID]*sync.Mutex{},
		stager:  newStager(d.Dir, now, d.After),
		offsite: NewOffsite(OffsiteDeps{Dir: d.OffsiteDir, Store: store, Querier: d.Querier, Now: now, Dial: d.OffsiteDial}),
		mail:    newMailing(),
		presses: newPresses(),
	}
	s.offsite.alerts = s
	return s
}

// CloseStaging ends the expiry timers and deletes what is staged, for shutdown.
// Nothing is staged after it.
func (s *Service) CloseStaging() { s.stager.close() }

// Offsite is the Household's off-site layer: the settings, the status the list
// reads, and the uploader `serve` runs beside the scheduler.
func (s *Service) Offsite() *Offsite { return s.offsite }

// Store is the directory the Service writes.
func (s *Service) Store() *Store { return s.store }

// lock serialises the work on one Household's Backups: the check that nothing
// is new, the write and the retention are one step. A Restore holds it for its
// whole run, and the scheduler's goroutine for each visit, which it makes only when
// the lock is free (tryLock): one Household's Restore must not hold up another's
// Take a Backup now. Letting go of it wakes the scheduler, which may have passed a
// waiting press over.
func (s *Service) lock(householdID uuid.UUID) func() {
	l := s.householdLock(householdID)
	l.Lock()
	return s.unlocker(l)
}

// tryLock is lock when nobody holds it.
func (s *Service) tryLock(householdID uuid.UUID) (unlock func(), ok bool) {
	l := s.householdLock(householdID)
	if !l.TryLock() {
		return nil, false
	}
	return s.unlocker(l), true
}

func (s *Service) unlocker(l *sync.Mutex) func() {
	return func() {
		l.Unlock()
		s.presses.nudge()
	}
}

func (s *Service) householdLock(householdID uuid.UUID) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, ok := s.locks[householdID]
	if !ok {
		l = new(sync.Mutex)
		s.locks[householdID] = l
	}
	return l
}

// manualStep is the scheduler's visit for a press: a manual Backup unless there
// is nothing new, and the press recorded for the off-site uploader. The caller
// holds the Household's lock.
func (s *Service) manualStep(ctx context.Context, householdID uuid.UUID) (entry Entry, created bool, err error) {
	entry, created, err = s.backUp(ctx, householdID, KindManual, false)
	if err == nil {
		// A new Backup is uploaded like a scheduled one, and an unchanged Household
		// uploads its newest if the destination lacks it (ADR 0007, D5). Neither
		// waits: the press is recorded and the uploader asked before any press is
		// answered, so the status the page reads next already says pending.
		s.offsite.Press(householdID, created, entry)
	}
	return entry, created, err
}

// scheduledStep is one Household's step of a scheduler pass: a scheduled Backup
// if the newest scheduled one is at least a day less the tolerance old, or there
// is none, and the Household has changed since the newest Backup that is not
// pre-restore. The caller holds the Household's lock.
func (s *Service) scheduledStep(ctx context.Context, householdID uuid.UUID) (entry Entry, wrote bool, err error) {
	return s.backUp(ctx, householdID, KindScheduled, true)
}

// backUp is the one step both callers make, under the Household's lock.
//
// The window is looked at first when it applies, because it costs no read of the
// Household: the outcome is the same as asking whether anything changed first,
// since a Backup is written only when both answers say so.
//
// A Backup is proven before it is the reason to write nothing. One found damaged,
// here or, for a scheduled pass, by an upload or a mail since the last Backup, is
// replaced by this run whatever the window and the other Backups say.
func (s *Service) backUp(ctx context.Context, householdID uuid.UUID, kind Kind, windowed bool) (Entry, bool, error) {
	now := s.now()
	entries, err := s.store.List(householdID)
	if err != nil {
		return Entry{}, false, err
	}
	damaged := windowed && s.store.proofs.owes(householdID)
	// stands is whether e is reason enough to write nothing.
	stands := func(e Entry) (bool, error) {
		switch err := s.store.stands(ctx, e); {
		case errors.Is(err, errDamaged):
			damaged = true
			return false, nil
		case errors.Is(err, ErrNotFound):
			return false, nil
		case err != nil:
			return false, err
		}
		return true, nil
	}
	if windowed && !damaged {
		if last, ok := holdsWindow(entries, now); ok {
			if held, err := stands(last); err != nil {
				return Entry{}, false, err
			} else if held {
				return last, false, nil
			}
		}
	}

	rows, err := ReadRows(ctx, s.tx, householdID)
	if err != nil {
		// Damage the read itself runs into is the check's finding, met earlier.
		if sqlite.IsDamage(err) {
			err = fmt.Errorf("%w: %w: %w", ErrWriteFailed, sqlite.ErrIntegrity, err)
		}
		return Entry{}, false, err
	}
	// From here on no connection is held: serialising, hashing, compressing and
	// writing are file work (ADR 0007, G4).
	sections, err := rows.Sections()
	if err != nil {
		return Entry{}, false, err
	}
	hash, err := sections.ChangeHash()
	if err != nil {
		return Entry{}, false, err
	}
	hash12 := hash[:12]
	if newest, ok := Newest(entries, now); ok && !damaged && newest.Name.Hash12 == hash12 {
		if held, err := stands(newest); err != nil {
			return Entry{}, false, err
		} else if held {
			return newest, false, nil
		}
	}
	// Only a Backup that will be written pays for the check. It takes the one
	// connection, which the read above has let go of. A damaged database is
	// refused: its Backup would take a retention slot from a sound one.
	if err := s.check(ctx); err != nil {
		if errors.Is(err, sqlite.ErrIntegrity) {
			err = fmt.Errorf("%w: %w", ErrWriteFailed, err)
		}
		return Entry{}, false, fmt.Errorf("backup: not writing a %s Backup: %w", kind, err)
	}

	return s.publish(householdID, kind, now, sections, hash12)
}

// publish writes sections as a Backup of the given kind, named by the injected
// clock and the hash's first 12 digits, and applies retention. written says
// whether a file was made: the same name is the same second, kind and rows, so
// it is already there and nothing is written over it.
func (s *Service) publish(householdID uuid.UUID, kind Kind, now time.Time, sections Sections, hash12 string) (entry Entry, written bool, err error) {
	file, err := NewFile(householdID, now, s.version, sections)
	if err != nil {
		return Entry{}, false, err
	}
	raw, err := file.Encode()
	if err != nil {
		return Entry{}, false, err
	}
	zipped, err := Gzip(raw)
	if err != nil {
		return Entry{}, false, err
	}
	name := Name{
		HouseholdID: householdID, TakenAt: now.UTC().Truncate(time.Second), Kind: kind,
		FormatVersion: FormatVersion, Hash12: hash12,
	}
	err = WriteFileAtomic(s.store.Dir(), name.String(), func(w io.Writer) error {
		_, err := w.Write(zipped)
		return err
	})
	switch {
	case errors.Is(err, ErrExists):
		// The same name is the same second, kind and rows: already there.
		return Entry{Name: name, Size: int64(len(zipped))}, false, nil
	case err != nil:
		return Entry{}, false, fmt.Errorf("%w: %w", ErrWriteFailed, err)
	}
	entry = Entry{Name: name, Size: int64(len(zipped))}
	if kind != KindPreRestore {
		s.store.proofs.paid(householdID)
	}
	// Applied after the new file is in place, to names the app wrote. A failure
	// leaves old files behind, which is the safe direction: the Backup is made,
	// and the failure is a line in the log and not a failed request.
	if err := s.store.Retain(householdID, entry.FileName(), now); err != nil {
		slog.Warn("backup: retention", sqlite.ErrAttr(err))
	}
	return entry, true, nil
}

// Status is what the list's status line reads: the instant of the newest Backup
// that is not pre-restore (N1) nor dated after now, taken from the names alone.
func Status(entries []Entry, now time.Time) (lastBackupAt time.Time, ok bool) {
	newest, ok := Newest(entries, now)
	if !ok {
		return time.Time{}, false
	}
	return newest.Name.TakenAt, true
}

// List is a Household's Backups from the files, newest first. It reads no row
// and opens no file.
func (s *Service) List(householdID uuid.UUID) ([]Entry, error) {
	return s.store.List(householdID)
}

// Open selects one of the Household's own listed Backups by exact match and
// opens it. An unknown name, another Household's and a traversal are ErrNotFound.
func (s *Service) Open(householdID uuid.UUID, requested string) (*os.File, Entry, error) {
	entry, err := s.store.Find(householdID, requested)
	if err != nil {
		return nil, Entry{}, err
	}
	f, err := s.store.Open(entry)
	if err != nil {
		return nil, Entry{}, err
	}
	return f, entry, nil
}

// HouseholdIDs is every Household the scheduler visits. It is the one query
// without a household_id (ADR 0007, "Exceptions to the rules").
func (s *Service) HouseholdIDs(ctx context.Context) ([]uuid.UUID, error) {
	ids, err := s.q.ListHouseholdIDs(ctx)
	if err != nil {
		return nil, fmt.Errorf("backup: list households: %w", err)
	}
	return ids, nil
}
