package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
)

// A Backup is proven before it is relied on (ADR 0010, #423): before it is the
// reason to write nothing, before it is reused and before it is sent. One that
// fails is moved aside and never removed.

// errDamaged is a Backup that failed its proof and is out of every listing.
var errDamaged = errors.New("backup: the Backup is damaged")

const damagedSuffix = ".damaged"

// provenBackup is what a proof read: the file's own bytes, which are what may be
// sent, and the whole change hash of its rows.
type provenBackup struct {
	raw  []byte
	hash string
}

// stamp is what tells the hourly check that a file is the one it last read.
type stamp struct {
	size  int64
	mtime time.Time
}

func stampOf(i fs.FileInfo) stamp { return stamp{size: i.Size(), mtime: i.ModTime()} }

func (s stamp) equal(o stamp) bool { return s.size == o.size && s.mtime.Equal(o.mtime) }

// proofs is what this process remembers of its proofs, by file name. It holds
// nothing of a file that List no longer finds, so retention bounds it. mu is a
// leaf.
type proofs struct {
	mu    sync.Mutex
	sound map[string]stamp
	// condemned are damaged files that could not be moved aside.
	condemned map[string]stamp
	// owed are the Households whose next scheduled pass writes a Backup whatever
	// the window and the newest one say.
	owed map[uuid.UUID]bool
}

func (p *proofs) remember(file string, at stamp) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sound == nil {
		p.sound = map[string]stamp{}
	}
	p.sound[file] = at
}

func (p *proofs) isSound(file string, at stamp) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	known, ok := p.sound[file]
	return ok && known.equal(at)
}

func (p *proofs) forget(file string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.sound, file)
}

func (p *proofs) condemn(file string, at stamp) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.condemned == nil {
		p.condemned = map[string]stamp{}
	}
	p.condemned[file] = at
}

func (p *proofs) isCondemned(file string, at stamp) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	known, ok := p.condemned[file]
	return ok && known.equal(at)
}

// owe records that a damaged Backup of the Household left a place to fill. A
// pre-restore one never stood for the current state, so it leaves none.
func (p *proofs) owe(n Name) {
	if n.Kind == KindPreRestore {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.owed == nil {
		p.owed = map[uuid.UUID]bool{}
	}
	p.owed[n.HouseholdID] = true
}

func (p *proofs) owes(householdID uuid.UUID) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.owed[householdID]
}

func (p *proofs) paid(householdID uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.owed, householdID)
}

// keep drops what is remembered of the Household's files that are not in present.
func (p *proofs) keep(householdID uuid.UUID, present map[string]bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, m := range []map[string]stamp{p.sound, p.condemned} {
		for file := range m {
			if n, ok := ParseName(file); ok && n.HouseholdID == householdID && !present[file] {
				delete(m, file)
			}
		}
	}
}

// stands proves a Backup that is about to be the reason to write nothing. This
// check alone takes the memory's word for a file whose size and time have not
// moved: it runs every hour.
func (s *Store) stands(ctx context.Context, e Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := os.Lstat(filepath.Join(s.dir, e.FileName()))
	if err == nil && info.Mode().IsRegular() && s.proofs.isSound(e.FileName(), stampOf(info)) {
		return nil
	}
	_, err = s.prove(ctx, e)
	return err
}

// prove reads a listed Backup whole and proves it. ErrNotFound is a file that is
// no longer there; errDamaged is one that failed, moved aside by the time it is
// returned. A context that ended, and a failure that is the process's own and
// says nothing about the file, are returned as they are and move nothing.
func (s *Store) prove(ctx context.Context, e Entry) (provenBackup, error) {
	if err := ctx.Err(); err != nil {
		return provenBackup{}, err
	}
	path := filepath.Join(s.dir, e.FileName())
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return provenBackup{}, ErrNotFound
	case err != nil:
		return provenBackup{}, fmt.Errorf("backup: stat a Backup: %w", err)
	case !info.Mode().IsRegular():
		return provenBackup{}, ErrNotFound
	}
	p, err := s.readAndProve(path, e.Name)
	if ended := ctx.Err(); ended != nil {
		return provenBackup{}, ended
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return provenBackup{}, ErrNotFound
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE), errors.Is(err, syscall.ENOMEM):
		return provenBackup{}, fmt.Errorf("backup: read a Backup: %w", err)
	case err != nil:
		if !s.moveAside(e.Name, info) {
			return provenBackup{}, ErrNotFound
		}
		return provenBackup{}, errDamaged
	}
	s.proofs.remember(e.FileName(), stampOf(info))
	return p, nil
}

func (s *Store) readAndProve(path string, n Name) (provenBackup, error) {
	open := s.openToProve
	if open == nil {
		open = os.Open
	}
	f, err := open(path)
	if err != nil {
		return provenBackup{}, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, UploadMaxBytes+1))
	if err != nil {
		return provenBackup{}, err
	}
	if int64(len(raw)) > UploadMaxBytes {
		return provenBackup{}, errDamaged
	}
	hash, err := provenHash(raw, n)
	if err != nil {
		return provenBackup{}, err
	}
	return provenBackup{raw: raw, hash: hash}, nil
}

// provenHash is the whole change hash of the Backup raw holds, when its content
// is what n says: gzip read to its end, so that its checksum and length are
// checked, the Household the name carries, and the rows the name's hash was made
// of.
func provenHash(raw []byte, n Name) (string, error) {
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return "", errDamaged
	}
	plain, err := io.ReadAll(io.LimitReader(zr, ExpandedMaxBytes+1))
	if err != nil || int64(len(plain)) > ExpandedMaxBytes {
		return "", errDamaged
	}
	if file, err := decodeJSON(plain); err == nil {
		if err := file.Verify(n.HouseholdID.String()); err != nil {
			return "", err
		}
		hash, err := file.ChangeHash()
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(hash, n.Hash12) {
			return hash, nil
		}
	}
	return asWrittenHash(plain, n)
}

// asWrittenHash proves a Backup this binary cannot take apart as its writer did:
// below v1.0 the format is edited in place, so an earlier or later release's file
// is not damaged for its shape. The hash input is the file's own bytes from the
// household key to the end, as one object (backup-format.md, "The change hash"),
// which needs no knowledge of the rows' shape. Its totals cannot be checked.
func asWrittenHash(plain []byte, n Name) (string, error) {
	var head struct {
		FormatVersion int    `json:"format_version"`
		HouseholdID   string `json:"household_id"`
	}
	if json.Unmarshal(plain, &head) != nil || head.FormatVersion != n.FormatVersion || head.HouseholdID != n.HouseholdID.String() {
		return "", errDamaged
	}
	const first = "household"
	dec := json.NewDecoder(bytes.NewReader(plain))
	if open, err := dec.Token(); err != nil || open != json.Delim('{') {
		return "", errDamaged
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", errDamaged
		}
		if key == first {
			h := sha256.New()
			h.Write([]byte("{"))
			h.Write(plain[int(dec.InputOffset())-len(`"`+first+`"`):])
			hash := hex.EncodeToString(h.Sum(nil))
			if !strings.HasPrefix(hash, n.Hash12) {
				return "", errDamaged
			}
			return hash, nil
		}
		var skipped json.RawMessage
		if dec.Decode(&skipped) != nil {
			return "", errDamaged
		}
	}
	return "", errDamaged
}

// moveAside takes a Backup that failed its proof out of every listing: renamed
// beside itself, or, when that fails, left out for as long as this process runs.
// It is never removed. read is the file as it was before it was read; false says
// the name no longer holds that file, so nothing was done.
func (s *Store) moveAside(n Name, read fs.FileInfo) bool {
	file := n.String()
	s.proofs.forget(file)
	path := filepath.Join(s.dir, file)
	log := slog.With("household_id", n.HouseholdID, "name", file)

	publishMu.Lock()
	defer publishMu.Unlock()
	now, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && (!os.SameFile(read, now) || !stampOf(read).equal(stampOf(now)))) {
		return false
	}
	s.proofs.owe(n)
	to, err := freeAsideName(path)
	if err == nil {
		if os.Chmod(path, 0o600) != nil {
			log.Warn("backup: a damaged Backup's mode could not be set")
		}
		rename := s.renameAside
		if rename == nil {
			rename = os.Rename
		}
		err = rename(path, to)
	}
	if err != nil {
		s.proofs.condemn(file, stampOf(read))
		log.Warn("backup: a damaged Backup could not be moved aside, so it is left out")
		return true
	}
	if syncDir(s.dir) != nil {
		log.Warn("backup: a damaged Backup was moved aside but the directory could not be synced")
	}
	log.Warn("backup: a Backup is damaged and was moved aside", "moved_to", filepath.Base(to))
	return true
}

// freeAsideName is the first of <path>.damaged, <path>.damaged.2 and so on that
// nothing holds: an earlier damaged file is never written over.
func freeAsideName(path string) (string, error) {
	to := path + damagedSuffix
	for i := 2; ; i++ {
		_, err := os.Lstat(to)
		if errors.Is(err, fs.ErrNotExist) {
			return to, nil
		}
		if err != nil {
			return "", err
		}
		to = path + damagedSuffix + "." + strconv.Itoa(i)
	}
}
