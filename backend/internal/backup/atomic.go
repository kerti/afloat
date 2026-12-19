package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

// publishMu makes the check that a name is free and the rename that takes it one
// step among this process's goroutines. A second process on the directory is
// outside the design: one process per database file (ADR 0006).
var publishMu sync.Mutex

// WriteFileAtomic is how every file the app puts in AFLOAT_BACKUP_DIR is made:
// it writes to a temporary file beside the target (the TempPrefix, which no
// listing matches), fsyncs it, renames it to name, and fsyncs the directory, so
// a crash leaves either no file or a whole one and never a half. It never
// overwrites: a name already taken is ErrExists and nothing changes. fill writes
// the file's bytes to the writer it is handed; if it fails, nothing is left
// behind. The marker (ReplaceFileAtomic) and the database copy before an upgrade
// (PublishFile) are made the same way.
//
// The file is created 0600: a Backup holds every Expense and every Member's
// email.
func WriteFileAtomic(dir, name string, fill func(w io.Writer) error) error {
	return writeAtomic(dir, name, false, fill)
}

// ReplaceFileAtomic is WriteFileAtomic for a file that is rewritten in place of
// the last one, as the boot marker is: the rename replaces name, so a reader
// sees the old file or the new and never neither.
func ReplaceFileAtomic(dir, name string, fill func(w io.Writer) error) error {
	return writeAtomic(dir, name, true, fill)
}

func writeAtomic(dir, name string, overwrite bool, fill func(w io.Writer) error) (err error) {
	tmp, err := os.CreateTemp(dir, TempPrefix+"*")
	if err != nil {
		return fmt.Errorf("backup: create a temporary file: %w", err)
	}
	tmpName := tmp.Name()
	closed := false
	defer func() {
		if !closed {
			_ = tmp.Close()
		}
		if err != nil {
			_ = os.Remove(tmpName)
		}
	}()

	if err = fill(tmp); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return fmt.Errorf("backup: sync the file: %w", err)
	}
	closed = true
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("backup: close the file: %w", err)
	}
	return publish(dir, tmpName, name, overwrite, false)
}

// PublishFile gives a finished temporary file, one in dir that something other
// than WriteFileAtomic wrote (VACUUM INTO writes a path itself), its final name:
// it fsyncs the file, renames it to name without ever overwriting, and fsyncs
// the directory. A name already taken is ErrExists. On any failure the temporary
// file is removed.
func PublishFile(dir, tmpPath, name string) (err error) {
	defer func() {
		if err != nil {
			_ = os.Remove(tmpPath)
		}
	}()
	f, err := os.OpenFile(tmpPath, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("backup: open the file to sync it: %w", err)
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("backup: sync the file: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("backup: close the file: %w", err)
	}
	// The database copy is the operator's way back from the migration that runs
	// next, so a rename that may not survive a crash is a copy not made.
	return publish(dir, tmpPath, name, false, true)
}

// publish renames a synced temporary file to its final name and fsyncs the
// directory. A temporary file that cannot be published is the caller's to
// remove. With strictSync a directory sync that fails is an error, the file
// left in place under its name.
func publish(dir, tmpName, name string, overwrite, strictSync bool) error {
	final := filepath.Join(dir, name)
	publishMu.Lock()
	if !overwrite {
		if _, statErr := os.Lstat(final); statErr == nil {
			publishMu.Unlock()
			return ErrExists
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			publishMu.Unlock()
			return fmt.Errorf("backup: look for %s: %w", name, statErr)
		}
	}
	err := os.Rename(tmpName, final)
	publishMu.Unlock()
	if err != nil {
		return fmt.Errorf("backup: rename into place: %w", err)
	}
	if err = syncDir(dir); err != nil {
		if strictSync {
			return fmt.Errorf("backup: %s is in place, but the directory could not be synced: %w", name, err)
		}
		// The file is in place, so the write happened: answering a failure would
		// skip retention and tell the person no Backup was taken when one was. A
		// sync that failed says only that the rename may not survive a crash.
		slog.Warn("backup: sync the backup directory after a write", sqlite.ErrAttr(err))
	}
	return nil
}

// syncDir fsyncs a directory, so a rename in it is durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("backup: open the directory to sync it: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("backup: sync the directory: %w", err)
	}
	return nil
}
