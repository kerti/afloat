package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// reads counts what the Store opens to prove, and before runs on each.
func (f *fixture) reads(before func(path string)) *int {
	f.t.Helper()
	n := new(int)
	f.svc.Store().openToProve = func(path string) (*os.File, error) {
		*n++
		file, err := os.Open(path)
		if err == nil && before != nil {
			before(path)
		}
		return file, err
	}
	return n
}

func (f *fixture) failingOpen(errno syscall.Errno) {
	f.svc.Store().openToProve = func(path string) (*os.File, error) {
		return nil, &fs.PathError{Op: "open", Path: path, Err: errno}
	}
}

func (f *fixture) present(name string) bool {
	f.t.Helper()
	_, err := os.Lstat(filepath.Join(f.dir, name))
	return err == nil
}

func (f *fixture) movedAside() []string {
	f.t.Helper()
	var out []string
	for _, n := range f.files() {
		if strings.Contains(n, damagedSuffix) {
			out = append(out, n)
		}
	}
	return out
}

func TestAnUnchangedBackupIsReadOnceUntilItsTimeChanges(t *testing.T) {
	f := newFixture(t)
	e, _ := f.scheduled(f.hid)
	reads := f.reads(nil)
	hourly := func(n int) {
		for range n {
			f.clock.Advance(time.Hour)
			NewScheduler(f.svc, nil).pass(context.Background())
		}
	}
	// Inside the window, then past it: the window's check and the nothing-new one.
	hourly(30)
	if *reads != 1 {
		t.Errorf("read %d times in 30 hourly passes, want once", *reads)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(filepath.Join(f.dir, e.FileName()), later, later); err != nil {
		t.Fatal(err)
	}
	hourly(3)
	if *reads != 2 {
		t.Errorf("read %d times after its time changed, want twice", *reads)
	}
}

func TestEverySendReadsTheWholeFile(t *testing.T) {
	f, _, _ := mailFixture(t)
	uid := f.member("me@example.com")
	f.clock.Advance(time.Minute)
	e, _ := f.take(f.hid)
	f.saveOffsite(f.goodSave())
	reads := f.reads(nil)
	f.take(f.hid)
	if *reads != 1 {
		t.Fatalf("reads = %d, want the nothing-new check's one", *reads)
	}
	f.runUploader() // the older Backup and this one
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	if *reads != 4 {
		t.Errorf("reads = %d: an upload and a mail each read %s again", *reads, e.FileName())
	}
}

// A failed proof by a send drops what the hourly check remembered: damage that
// kept the size and the time is replaced, and is not vouched for from memory
// when the file could not be moved.
func TestAFailedProofIsForgottenForEveryCaller(t *testing.T) {
	for name, rename := range map[string]func(string, string) error{
		"moved aside":     nil,
		"cannot be moved": func(string, string) error { return syscall.EPERM },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			e, _ := f.take(f.hid)
			f.take(f.hid) // proven and remembered
			f.svc.Store().renameAside = rename
			path := filepath.Join(f.dir, e.FileName())
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			b := f.localBytes(e)
			b[len(b)/2] ^= 0x40
			if err := os.WriteFile(path, b, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if _, created := f.take(f.hid); created {
				t.Fatal("setup: the damage moved the size or the time")
			}
			if _, err := f.svc.Store().prove(context.Background(), e); !errors.Is(err, errDamaged) {
				t.Fatalf("prove = %v, want errDamaged", err)
			}
			// The hourly check of a pass that listed the file before this.
			if err := f.svc.Store().stands(context.Background(), e); err == nil {
				t.Error("the damaged file still stands")
			}
			f.clock.Advance(time.Minute)
			if _, created := f.take(f.hid); !created {
				t.Error("no fresh Backup after the send found the damage")
			}
		})
	}
}

func TestMemoryHoldsOnlyFilesThatAreStillThere(t *testing.T) {
	f := newFixture(t)
	for range 3 * KindManual.Quota() {
		f.makeBackups(1)
		f.take(f.hid)
	}
	f.backups(f.hid)
	if got := len(f.svc.Store().proofs.sound); got > KindManual.Quota() {
		t.Errorf("%d files remembered, %d are kept", got, KindManual.Quota())
	}
}

func TestACancelledContextMovesNothing(t *testing.T) {
	f := newFixture(t)
	e, _ := f.take(f.hid)
	f.flip(e)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for what, err := range map[string]error{
		"prove":  second(f.svc.Store().prove(ctx, e)),
		"stands": f.svc.Store().stands(ctx, e),
	} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s = %v", what, err)
		}
	}

	// And one that ends while the file is being read.
	ctx, cancel = context.WithCancel(context.Background())
	f.reads(func(string) { cancel() })
	if _, err := f.svc.Store().prove(ctx, e); !errors.Is(err, context.Canceled) {
		t.Errorf("prove = %v", err)
	}
	if !f.present(e.FileName()) || len(f.movedAside()) != 0 {
		t.Errorf("files = %v", f.files())
	}
}

func second[T any](_ T, err error) error { return err }

func TestAVanishedOrReplacedFileIsNotDamage(t *testing.T) {
	for name, during := range map[string]func(f *fixture, path string){
		"gone before the read": nil,
		"removed while read": func(f *fixture, path string) {
			if err := os.Remove(path); err != nil {
				f.t.Fatal(err)
			}
		},
		"replaced while read": func(f *fixture, path string) {
			if err := ReplaceFileAtomic(f.dir, filepath.Base(path), func(w io.Writer) error {
				_, err := w.Write([]byte("another file"))
				return err
			}); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			e, _ := f.take(f.hid)
			f.flip(e)
			if during == nil {
				if err := os.Remove(filepath.Join(f.dir, e.FileName())); err != nil {
					t.Fatal(err)
				}
			} else {
				f.reads(func(path string) { during(f, path) })
			}
			if _, err := f.svc.Store().prove(context.Background(), e); !errors.Is(err, ErrNotFound) {
				t.Errorf("prove = %v, want ErrNotFound", err)
			}
			if got := f.movedAside(); len(got) != 0 {
				t.Errorf("moved %v", got)
			}
		})
	}
}

func TestAFailureThatIsTheProcesssOwnIsNotDamage(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EMFILE, syscall.ENFILE, syscall.ENOMEM} {
		t.Run(errno.Error(), func(t *testing.T) {
			f, m, _ := mailFixture(t)
			uid := f.member("me@example.com")
			f.clock.Advance(time.Minute)
			e, _ := f.take(f.hid)
			f.failingOpen(errno)

			if _, _, err := f.manualStep(context.Background(), f.hid); !errors.Is(err, errno) {
				t.Errorf("a press = %v", err)
			}
			// A Backup that cannot be prepared and is not damaged stays a failed
			// mail.
			var failed *SendNowFailedError
			if _, err := f.sendNow(uid); !errors.As(err, &failed) || failed.Reason != MailBackupNotPrepared {
				t.Errorf("SendNow = %v", err)
			}
			if f.failureOf(uid) != MailBackupNotPrepared || m.tried() != 0 {
				t.Errorf("failure %q, %d sends", f.failureOf(uid), m.tried())
			}
			if !f.present(e.FileName()) || len(f.movedAside()) != 0 {
				t.Errorf("files = %v", f.files())
			}
		})
	}
}

func TestAFileThatCannotBeReadIsDamaged(t *testing.T) {
	for _, errno := range []syscall.Errno{syscall.EIO, syscall.EACCES} {
		t.Run(errno.Error(), func(t *testing.T) {
			f := newFixture(t)
			e, _ := f.take(f.hid)
			f.failingOpen(errno)
			if _, err := f.svc.Store().prove(context.Background(), e); !errors.Is(err, errDamaged) {
				t.Errorf("prove = %v", err)
			}
			if f.present(e.FileName()) || !f.present(e.FileName()+damagedSuffix) {
				t.Errorf("files = %v", f.files())
			}
		})
	}
}

func TestADamagedFileThatCannotBeMovedIsNotListedCountedOrSent(t *testing.T) {
	f := newFixture(t)
	old := f.makeBackups(1)[0]
	f.saveOffsite(f.goodSave())
	damaged := f.flip(old)
	f.svc.Store().renameAside = func(string, string) error { return syscall.EPERM }
	logs := captureLogs(t)
	f.clock.Advance(time.Minute)

	fresh, created := f.take(f.hid)
	if !created {
		t.Fatal("no fresh Backup")
	}
	f.makeBackups(KindManual.Quota())
	f.runUploader()

	if got := f.backups(f.hid); holds(got, old.FileName()) || holds(got, fresh.FileName()) || len(got) != KindManual.Quota() {
		t.Errorf("the list = %v", got)
	}
	if got, err := os.ReadFile(filepath.Join(f.dir, old.FileName())); err != nil || !bytes.Equal(got, damaged) {
		t.Errorf("the damaged file was removed or changed: %v", err)
	}
	if _, ok := f.s3.Object(ObjectKey(old.Name, 1)); ok {
		t.Error("it was uploaded")
	}
	if _, _, err := f.svc.Open(f.hid, old.FileName()); !errors.Is(err, ErrNotFound) {
		t.Errorf("Open = %v", err)
	}
	if !strings.Contains(logs.String(), "could not be moved aside") {
		t.Error("not logged")
	}
}

func TestADamagedPreRestoreBackupOwesNoScheduledBackup(t *testing.T) {
	f := newFixture(t)
	f.rich()
	f.scheduled(f.hid)
	backup := f.takeStored()
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}
	pre := f.preRestores()[0]
	f.flip(pre)
	if _, err := f.svc.Store().prove(context.Background(), pre); !errors.Is(err, errDamaged) {
		t.Fatalf("prove = %v", err)
	}
	f.clock.Advance(time.Hour)
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Error("a scheduled Backup was written inside the window")
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// asWritten is e rewritten as another release might have written it, under the
// name that release would have given it: edit changes the bytes, and the name's
// hash is of the sections as the file then holds them.
func (f *fixture) asWritten(e Entry, edit func(string) string) Entry {
	f.t.Helper()
	file, err := Decode(bytes.NewReader(f.localBytes(e)))
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := file.Encode()
	if err != nil {
		f.t.Fatal(err)
	}
	edited := edit(string(raw))
	if edited == string(raw) {
		f.t.Fatal("setup: nothing was edited")
	}
	at := strings.Index(edited, `"household":`)
	name := e.Name
	name.Hash12 = sha256Hex([]byte("{" + edited[at:]))[:12]
	out := Entry{Name: name}
	if err := os.Remove(filepath.Join(f.dir, e.FileName())); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, out.FileName()), f.gz([]byte(edited)), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func TestABackupOfAnotherShapeIsNotDamaged(t *testing.T) {
	for name, edit := range map[string]func(string) string{
		"a column it did not have": func(s string) string {
			return strings.Replace(s, `"appearance":"system",`, "", 1)
		},
		"a column since dropped": func(s string) string {
			return strings.Replace(s, `"pocket_display_name":`, `"colour":"red","pocket_display_name":`, 1)
		},
		"a section since dropped": func(s string) string {
			return strings.Replace(s, `"expenses":`, `"tags":[],"expenses":`, 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			made, _ := f.take(f.hid)
			old := f.asWritten(made, edit)
			if _, err := Decode(bytes.NewReader(f.localBytes(old))); !errors.Is(err, ErrUnreadable) {
				t.Fatalf("setup: this binary reads the file as its own shape (%v)", err)
			}
			f.saveOffsite(f.goodSave())
			f.runUploader()
			if _, ok := f.s3.Object(ObjectKey(old.Name, 1)); !ok || len(f.movedAside()) != 0 {
				t.Errorf("an older Backup was taken for a damaged one: %v", f.files())
			}

			// The same file damaged is still damaged.
			f.damage(old, f.gz([]byte(strings.Replace(f.expanded(old), `"Cash"`, `"Coin"`, 1))))
			if _, err := f.svc.Store().prove(context.Background(), old); !errors.Is(err, errDamaged) {
				t.Errorf("prove = %v", err)
			}
		})
	}
}

// The spec's order is the writer's; a file out of it is valid and its hash is
// the writer's (backup-format.md).
func TestABackupOutOfCanonicalOrderIsNotDamaged(t *testing.T) {
	f := newFixture(t)
	f.change(f.hid)
	e, _ := f.take(f.hid)
	f.damage(e, f.rewritten(e, func(file *File) {
		file.Pockets[0], file.Pockets[1] = file.Pockets[1], file.Pockets[0]
	}))
	if _, err := f.svc.Store().prove(context.Background(), e); err != nil {
		t.Errorf("prove = %v", err)
	}
}

// The two ways a proof makes the hash agree on the golden file's bytes.
func TestTheHashOfTheBytesAsWrittenIsTheChangeHash(t *testing.T) {
	g, raw := loadGolden(t)
	file, err := decodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	want, err := file.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	name, ok := ParseName(g.FileName)
	if !ok {
		t.Fatalf("the golden's file name %q", g.FileName)
	}
	got, err := asWrittenHash(raw, name)
	if err != nil || got != want {
		t.Errorf("asWrittenHash = %q, %v; want %q", got, err, want)
	}
}

func (f *fixture) expanded(e Entry) string {
	f.t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(f.localBytes(e)))
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := io.ReadAll(zr)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}
