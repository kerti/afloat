package backup

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// The off-site failure streak (ADR 0009, *Alerts*; M2 to M4): when a
// Household's runs of failures began, and whether its Alert went out. It is kept
// in a file of its own beside the off-site settings, never in the database, so a
// restart neither hides a streak nor alerts twice.
//
// Memory is the authority and the file its copy, read once: so a volume that
// cannot take the file still gets each mail once, and a streak that Remove
// ended is nowhere to be put back from. The file holds no secret.

const (
	streakFileName = "streak.json"
	// streakMaxBytes is far more than an entry per Household takes.
	streakMaxBytes = 1 << 20
	// offsiteAlertAfter is how old a streak is when its Alert is due: a day less
	// the scheduler's tolerance (M24).
	offsiteAlertAfter = 24*time.Hour - WindowTolerance
)

// streak is one Household's. Its pointer is its identity: a send in flight that
// finds another in its place, or none, changes nothing.
type streak struct {
	// fingerprint is the destination since is counted for.
	fingerprint string
	since       time.Time
	category    offsite.Category
	// alerted is that the Alert was accepted by at least one Member. It outlives
	// a change of destination, key or passphrase (M2).
	alerted bool
	// recoveredAt is set once the streak has ended and its recovery mail is still
	// owed, or waits to learn whether its Alert went out.
	recoveredAt time.Time
	// sending is a mail of this streak in flight. Memory only.
	sending bool
}

type streakFile struct {
	Households map[string]streakRecord `json:"households"`
}

type streakRecord struct {
	Fingerprint string `json:"fingerprint"`
	Since       string `json:"since"`
	Category    string `json:"category"`
	Alerted     bool   `json:"alerted"`
	RecoveredAt string `json:"recovered_at,omitempty"`
}

// streaks is every Household's streak and the file that holds them.
type streaks struct {
	// dir is the off-site settings directory; empty keeps streaks in memory only.
	dir string
	// write serialises the file's writes, each of memory as it then is.
	write sync.Mutex

	mu    sync.Mutex
	m     map[uuid.UUID]*streak
	dirty bool
}

// loadStreaks reads the file in dir. An unreadable or damaged one is no streak:
// it is logged by code, fails nothing, and the next write replaces it.
func loadStreaks(dir string) *streaks {
	s := &streaks{dir: dir, m: map[uuid.UUID]*streak{}}
	if dir == "" {
		return s
	}
	sweepStreakTemps(dir)
	m, err := readStreaks(filepath.Join(dir, streakFileName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		slog.Warn("backup: the off-site streak file is not usable, so no streak is remembered", "code", "streak_unreadable", sqlite.ErrAttr(err))
	default:
		s.m = m
	}
	return s
}

// sweepStreakTemps removes what a crash during a write left. The settings' own
// temporary files are offsite.SweepTemps'.
func sweepStreakTemps(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), TempPrefix) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

var errBadStreakFile = errors.New("backup: the off-site streak file is not one")

func readStreaks(path string) (map[uuid.UUID]*streak, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("backup: open the off-site streak file: %w", err)
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, streakMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("backup: read the off-site streak file: %w", err)
	}
	var doc streakFile
	if len(raw) > streakMaxBytes || json.Unmarshal(raw, &doc) != nil {
		return nil, errBadStreakFile
	}
	out := make(map[uuid.UUID]*streak, len(doc.Households))
	for key, r := range doc.Households {
		id, err1 := uuid.Parse(key)
		since, err2 := sqlite.ParseInstant(r.Since)
		var recovered time.Time
		var err3 error
		if r.RecoveredAt != "" {
			recovered, err3 = sqlite.ParseInstant(r.RecoveredAt)
		}
		if err1 != nil || err2 != nil || err3 != nil || r.Fingerprint == "" {
			return nil, errBadStreakFile
		}
		out[id] = &streak{
			fingerprint: r.Fingerprint, since: since, category: offsite.Category(r.Category),
			alerted: r.Alerted, recoveredAt: recovered,
		}
	}
	return out, nil
}

// save writes the file if anything changed since the last write that worked.
func (s *streaks) save() {
	s.write.Lock()
	defer s.write.Unlock()
	s.mu.Lock()
	if !s.dirty || s.dir == "" {
		s.mu.Unlock()
		return
	}
	doc := streakFile{Households: make(map[string]streakRecord, len(s.m))}
	for id, e := range s.m {
		r := streakRecord{
			Fingerprint: e.fingerprint, Since: sqlite.FormatInstant(e.since),
			Category: string(e.category), Alerted: e.alerted,
		}
		if !e.recoveredAt.IsZero() {
			r.RecoveredAt = sqlite.FormatInstant(e.recoveredAt)
		}
		doc.Households[id.String()] = r
	}
	s.dirty = false
	s.mu.Unlock()

	err := writeStreaks(s.dir, doc)
	if err != nil {
		s.mu.Lock()
		s.dirty = true // tried again at the next run
		s.mu.Unlock()
		slog.Warn("backup: the off-site streak file was not written", "code", "streak_unwritable", sqlite.ErrAttr(err))
	}
}

// writeStreaks replaces the file as the settings file is written: 0600,
// fsynced, renamed, the directory fsynced.
func writeStreaks(dir string, doc streakFile) error {
	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("backup: encode the off-site streaks: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("backup: create the off-site directory: %w", err)
	}
	return ReplaceFileAtomic(dir, streakFileName, func(w io.Writer) error {
		_, err := w.Write(raw)
		return err
	})
}

// failed records a run that failed and returns when the streak began. A change
// of destination counts from now and keeps the mark. So does a failure while the
// recovery mail is still owed: that mail is no longer true, and the Members, who
// were never told it worked, get it once it does.
func (s *streaks) failed(householdID uuid.UUID, fingerprint string, category offsite.Category, now time.Time) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.m[householdID]
	switch {
	case e == nil:
		e = &streak{fingerprint: fingerprint, since: now}
		s.m[householdID] = e
		s.dirty = true
	case !e.recoveredAt.IsZero():
		e.fingerprint, e.since, e.recoveredAt = fingerprint, now, time.Time{}
		s.dirty = true
	case e.fingerprint != fingerprint:
		e.fingerprint, e.since = fingerprint, now
		s.dirty = true
	case e.since.After(now):
		// Written while the clock was ahead: left alone, the Alert would wait
		// until the real time caught up.
		e.since = now
		s.dirty = true
	}
	if e.category != category {
		e.category = category
		s.dirty = true
	}
	return e.since
}

// succeeded ends the streak after a run with nothing failing. One that was
// never announced goes; one that was, or may be by a send still in flight, is
// kept until its recovery mail is done with.
func (s *streaks) succeeded(householdID uuid.UUID, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.m[householdID]
	switch {
	case e == nil:
	case !e.alerted && !e.sending:
		delete(s.m, householdID)
		s.dirty = true
	case e.recoveredAt.IsZero():
		e.recoveredAt = now
		s.dirty = true
	}
}

// drop ends the streak with no mail: a Remove.
func (s *streaks) drop(householdID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[householdID]; ok {
		delete(s.m, householdID)
		s.dirty = true
	}
}

// claimFailing takes the Alert of a streak that is due and not yet out, so that
// no other run sends it too.
func (s *streaks) claimFailing(householdID uuid.UUID, now time.Time) (e *streak, since time.Time, category offsite.Category, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.m[householdID]
	if e == nil || e.alerted || e.sending || !e.recoveredAt.IsZero() || now.Sub(e.since) < offsiteAlertAfter {
		return nil, time.Time{}, "", false
	}
	e.sending = true
	return e, e.since, e.category, true
}

// claimRecovery takes the recovery mail a streak owes.
func (s *streaks) claimRecovery(householdID uuid.UUID) (e *streak, at time.Time, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e = s.m[householdID]
	if e == nil || !e.alerted || e.sending || e.recoveredAt.IsZero() {
		return nil, time.Time{}, false
	}
	e.sending = true
	return e, e.recoveredAt, true
}

// current says whether e is still the Household's streak.
func (s *streaks) current(householdID uuid.UUID, e *streak) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[householdID] == e
}

// owesRecovery says whether e is still the Household's streak and still ended: a
// run that failed since the claim makes its recovery mail untrue.
func (s *streaks) owesRecovery(householdID uuid.UUID, e *streak) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[householdID] == e && !e.recoveredAt.IsZero()
}

// markAlerted is that one Member's Alert was accepted, while the others' are
// still being sent.
func (s *streaks) markAlerted(householdID uuid.UUID, e *streak) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[householdID] == e {
		e.alerted = true
		s.dirty = true
	}
}

// failingSent records how the Alert went. One that no one took, for a streak
// that has ended meanwhile, leaves nothing to say.
func (s *streaks) failingSent(householdID uuid.UUID, e *streak, accepted bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.sending = false
	switch {
	case s.m[householdID] != e:
	case accepted:
		e.alerted = true
		s.dirty = true
	case !e.recoveredAt.IsZero():
		delete(s.m, householdID)
		s.dirty = true
	}
}

// recoverySent records how the recovery mail went: done with, the streak goes. A
// run that failed while it was sending has begun a new one, not yet announced.
func (s *streaks) recoverySent(householdID uuid.UUID, e *streak, done bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e.sending = false
	if !done || s.m[householdID] != e {
		return
	}
	delete(s.m, householdID)
	if e.recoveredAt.IsZero() {
		s.m[householdID] = &streak{fingerprint: e.fingerprint, since: e.since, category: e.category}
	}
	s.dirty = true
}
