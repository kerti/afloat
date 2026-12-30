package backup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// ErrHandleGone is BACKUP_HANDLE_GONE: a staging handle that is unknown, expired,
// replaced by a later inspect, or another Member's or Household's. One answer for
// every one of them, so a handle cannot be used to tell which of them it was.
var ErrHandleGone = errors.New("backup: the staging handle is gone")

// stagePrefix names a staging file. It starts with TempPrefix, so no listing
// matches it and the boot sweep removes whatever a crash left (ADR 0007, "the
// staging handle ... reaped at boot"); and it is in AFLOAT_BACKUP_DIR and never
// /tmp, a tmpfs a 32 MiB file should not sit in.
const stagePrefix = TempPrefix + "stage-"

// staging is a file an inspect validated, waiting for its Restore: one per
// Member, bound to the Member and the Household that inspected it.
type staging struct {
	handle    string
	path      string
	household uuid.UUID
	expiresAt time.Time
	// from is where the file came from, for the Restore Alert.
	from stagedFrom
}

// stagedFrom is the Backup a staged file is: when it was taken and where from.
type stagedFrom struct {
	takenAt time.Time
	source  alertSource
}

// errStagingClosed is an inspect that shutdown did not wait for.
var errStagingClosed = errors.New("backup: the server is stopping, nothing is staged")

// Stager holds the staged Backups. The staging files are on the volume and the
// index of them is in memory. A file is deleted by its own timer when its time is
// up, whoever asks or not, and by close at shutdown; what a crash leaves, the
// boot sweep takes.
type Stager struct {
	dir   string
	now   func() time.Time
	after func(time.Duration, func()) (stop func())

	mu sync.Mutex
	// staged keeps a Member's entry when its file expires, until a later inspect
	// or a Restore takes it: a Restore accepted in time tells by it that its
	// stage was neither replaced nor used (current).
	staged map[uuid.UUID]*staging
	// timers is by path, the one timer a staging file has, so that no stage's
	// timer can reach another's file.
	timers map[string]func()
	closed bool
}

func newStager(dir string, now func() time.Time, after func(time.Duration, func()) func()) *Stager {
	if after == nil {
		after = afterFunc
	}
	return &Stager{
		dir: dir, now: now, after: after,
		staged: map[uuid.UUID]*staging{}, timers: map[string]func(){},
	}
}

func afterFunc(d time.Duration, f func()) func() {
	t := time.AfterFunc(d, f)
	return func() { t.Stop() }
}

// create writes src to a new staging file and returns its path. At most limit
// bytes are taken: one more is the upload cap (BACKUP_TOO_LARGE), and the file
// is gone. The file is 0600, as a Backup is.
func (s *Stager) create(src io.Reader, limit int64) (path string, err error) {
	f, err := os.CreateTemp(s.dir, stagePrefix+"*")
	if err != nil {
		return "", fmt.Errorf("%w: create a staging file: %w", ErrWriteFailed, err)
	}
	staged := f.Name()
	defer func() {
		// Not path: a return statement has already set it to "" by now.
		if err != nil {
			_ = os.Remove(staged)
		}
	}()
	n, err := copyTo(f, src, limit)
	if err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("%w: close the staging file: %w", ErrWriteFailed, err)
	}
	if n > limit {
		return "", &TooLargeError{Limit: LimitUploadBytes, Max: limit}
	}
	return staged, nil
}

// copyTo copies src to dst, one byte past limit at most, and says whose a failure
// is.
func copyTo(dst io.Writer, src io.Reader, limit int64) (int64, error) {
	in := &sourceReader{r: io.LimitReader(src, limit+1)}
	n, err := io.Copy(dst, in)
	switch {
	case err == nil:
		return n, nil
	case in.err != nil:
		// The body failed, not the volume: a client that went away, a body
		// that was cut or over the request's cap. The caller says which.
		return n, &SourceError{Err: in.err}
	}
	return n, fmt.Errorf("%w: write the staging file: %w", ErrWriteFailed, err)
}

// createDecrypted is create for an age file: src is decrypted into a new staging
// file, which exists only when the stream ended cleanly (DecryptToFile).
func (s *Stager) createDecrypted(ctx context.Context, src io.Reader, passphrase string) (string, error) {
	return DecryptToFile(ctx, s.dir, stagePrefix+"*", src, passphrase)
}

// SourceError is a failure of the bytes being staged as opposed to the volume
// they are staged on: the request body ended early, was cut by the request's
// cap, or took too long. It is the client's, and never a 500.
type SourceError struct{ Err error }

func (e *SourceError) Error() string { return "backup: reading the upload: " + e.Err.Error() }
func (e *SourceError) Unwrap() error { return e.Err }

// sourceReader remembers the error its source returned, so that io.Copy's can be
// told from a write failure.
type sourceReader struct {
	r   io.Reader
	err error
}

func (s *sourceReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && err != io.EOF {
		s.err = err
	}
	return n, err
}

// remove deletes a staging file that did not become a handle.
func (s *Stager) remove(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(path)
}

// removeLocked deletes a staging file and ends its timer. A delete that fails is
// tried again after removeRetry, until it succeeds or the server stops.
func (s *Stager) removeLocked(path string) {
	if stop, ok := s.timers[path]; ok {
		stop()
		delete(s.timers, path)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("backup: remove a staging file", sqlite.ErrAttr(err))
		s.armLocked(path, removeRetry)
	}
}

// armLocked deletes path after d, unless something deletes it first.
func (s *Stager) armLocked(path string, d time.Duration) {
	if s.closed {
		return
	}
	s.timers[path] = s.after(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.closed {
			s.removeLocked(path)
		}
	})
}

// close ends every timer and deletes what is staged: the index dies with the
// process, so no file is of any use after it. A Restore still running has its
// file open and loses nothing.
func (s *Stager) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, st := range s.staged {
		s.removeLocked(st.path)
	}
	// What is left is a file whose delete had failed: one more try.
	for path := range s.timers {
		s.removeLocked(path)
	}
}

// register makes the staged file at path the Member's one, in place of the
// last, and gives the handle for it. The handle is 32 random bytes: a secret in
// effect, because it names the file a Restore will load.
func (s *Stager) register(member, household uuid.UUID, path string, from stagedFrom) (handle string, expiresAt time.Time, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, fmt.Errorf("backup: mint a handle: %w", err)
	}
	handle = base64.RawURLEncoding.EncodeToString(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", time.Time{}, errStagingClosed
	}
	now := s.now()
	// Round(0) drops the monotonic reading, which stands still while a machine
	// sleeps: the handle stops at the instant the answer says.
	expiresAt = now.Add(StagingExpiry).Round(0)
	s.reapLocked(now)
	if old, ok := s.staged[member]; ok {
		s.removeLocked(old.path)
	}
	s.staged[member] = &staging{handle: handle, path: path, household: household, expiresAt: expiresAt, from: from}
	s.armLocked(path, StagingExpiry)
	return handle, expiresAt, nil
}

// reapLocked deletes every staged file past its expiry, whoever's: the timers do
// it on time, and this catches one that is late.
func (s *Stager) reapLocked(now time.Time) {
	for _, st := range s.staged {
		if !now.Before(st.expiresAt) {
			s.removeLocked(st.path)
		}
	}
}

// claim finds the Member's staged file if the handle is theirs and live, and
// opens it for a Restore under the index's lock: whatever deletes the file
// afterwards takes nothing from the reader, so a Restore gets all of it or the
// Member gets ErrHandleGone. f is nil when there is no file to open, which the
// caller answers in its own turn. It does not consume the stage: a Restore that
// is refused or told to retry leaves the file for the next try, and only a
// Restore that committed drops it.
func (s *Stager) claim(member, household uuid.UUID, handle string) (st *staging, f *os.File, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.reapLocked(now)
	st, ok := s.staged[member]
	if !ok || !now.Before(st.expiresAt) || st.household != household ||
		subtle.ConstantTimeCompare([]byte(st.handle), []byte(handle)) != 1 {
		return nil, nil, ErrHandleGone
	}
	f, err = os.Open(st.path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("backup: open the staged file: %w", err)
	}
	return st, f, nil
}

// current reports whether the stage has been neither replaced by a later inspect
// nor used by a Restore since it was claimed. Its expiry does not count: the
// claim was in time.
func (s *Stager) current(member uuid.UUID, st *staging) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.staged[member] == st
}

// drop removes the Member's staged file, if it is still the one given.
func (s *Stager) drop(member uuid.UUID, st *staging) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.staged[member] == st {
		s.removeLocked(st.path)
		delete(s.staged, member)
	}
}
