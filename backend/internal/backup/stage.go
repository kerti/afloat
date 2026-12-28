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

// Stager holds the staged Backups. The staging files are on the volume and the
// index of them is in memory: a restart loses the index and the boot sweep loses
// the files, which is what "expires" means for a handle that outlived its server.
type Stager struct {
	dir string
	now func() time.Time

	mu     sync.Mutex
	staged map[uuid.UUID]*staging
}

func newStager(dir string, now func() time.Time) *Stager {
	return &Stager{dir: dir, now: now, staged: map[uuid.UUID]*staging{}}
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
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("backup: remove a staging file", sqlite.ErrAttr(err))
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
	now := s.now()
	expiresAt = now.Add(StagingExpiry)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.reapLocked(now)
	if old, ok := s.staged[member]; ok {
		s.remove(old.path)
	}
	s.staged[member] = &staging{handle: handle, path: path, household: household, expiresAt: expiresAt, from: from}
	return handle, expiresAt, nil
}

// reapLocked removes every staged file past its expiry, whoever's.
func (s *Stager) reapLocked(now time.Time) {
	for member, st := range s.staged {
		if !now.Before(st.expiresAt) {
			s.remove(st.path)
			delete(s.staged, member)
		}
	}
}

// lookup finds the Member's staged file if the handle is theirs and live. An
// expired one is removed on the way. It does not consume it: a Restore that is
// refused or told to retry leaves the file for the next try, and only a Restore
// that committed drops it.
func (s *Stager) lookup(member, household uuid.UUID, handle string) (*staging, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.reapLocked(now)
	st, ok := s.staged[member]
	if !ok || st.household != household || subtle.ConstantTimeCompare([]byte(st.handle), []byte(handle)) != 1 {
		return nil, ErrHandleGone
	}
	return st, nil
}

// drop removes the Member's staged file, if it is still the one given.
func (s *Stager) drop(member uuid.UUID, st *staging) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.staged[member]; ok && cur == st {
		s.remove(st.path)
		delete(s.staged, member)
	}
}
