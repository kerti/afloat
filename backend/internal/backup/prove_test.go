package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/cheapscrypt"
)

// A Backup is proven before it is relied on (ADR 0010, #423).

// gz is raw compressed as a Backup is.
func (f *fixture) gz(raw []byte) []byte {
	f.t.Helper()
	out, err := Gzip(raw)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// rewritten is e's content with edit applied, encoded and compressed again: a
// sound gzip of a sound Backup that is no longer the one its name says.
func (f *fixture) rewritten(e Entry, edit func(*File)) []byte {
	f.t.Helper()
	file, err := Decode(bytes.NewReader(f.localBytes(e)))
	if err != nil {
		f.t.Fatal(err)
	}
	edit(file)
	if file.Totals, err = file.NewTotals(); err != nil {
		f.t.Fatal(err)
	}
	raw, err := file.Encode()
	if err != nil {
		f.t.Fatal(err)
	}
	return f.gz(raw)
}

var damages = []struct {
	name  string
	bytes func(f *fixture, e Entry) []byte
}{
	{"a flipped byte", func(f *fixture, e Entry) []byte {
		b := f.localBytes(e)
		b[len(b)/2] ^= 0x40
		return b
	}},
	{"truncated", func(f *fixture, e Entry) []byte {
		b := f.localBytes(e)
		return b[:len(b)/2]
	}},
	{"cut short of gzip's length only", func(f *fixture, e Entry) []byte {
		b := f.localBytes(e)
		return b[:len(b)-4]
	}},
	{"a sound gzip of other rows", func(f *fixture, e Entry) []byte {
		return f.rewritten(e, func(file *File) { file.Pockets[0].PocketDisplayName = "Something else" })
	}},
	{"another Household's", func(f *fixture, e Entry) []byte {
		return f.rewritten(e, func(file *File) { file.HouseholdID = uuid.NewString() })
	}},
	{"totals that are not the rows'", func(f *fixture, e Entry) []byte {
		file, err := Decode(bytes.NewReader(f.localBytes(e)))
		if err != nil {
			f.t.Fatal(err)
		}
		file.Totals.Rows.Pockets++
		raw, err := file.Encode()
		if err != nil {
			f.t.Fatal(err)
		}
		return f.gz(raw)
	}},
	{"empty", func(*fixture, Entry) []byte { return nil }},
}

// damage puts b where e's bytes were, readable by all so that a test can see the
// app take that away.
func (f *fixture) damage(e Entry, b []byte) {
	f.t.Helper()
	path := filepath.Join(f.dir, e.FileName())
	if err := os.WriteFile(path, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) flip(e Entry) []byte {
	f.t.Helper()
	b := damages[0].bytes(f, e)
	f.damage(e, b)
	return b
}

// assertMovedAside is the whole of what becomes of a damaged Backup: its bytes
// under <name>.damaged, 0600, and nothing under its own name.
func (f *fixture) assertMovedAside(e Entry, damaged []byte) {
	f.t.Helper()
	aside := filepath.Join(f.dir, e.FileName()+".damaged")
	info, err := os.Stat(aside)
	if err != nil {
		f.t.Errorf("the damaged Backup was not moved aside: %v (files %v)", err, f.files())
		return
	}
	if info.Mode().Perm() != 0o600 {
		f.t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	if got, _ := os.ReadFile(aside); !bytes.Equal(got, damaged) {
		f.t.Error("the bytes moved aside are not the damaged file's")
	}
}

func holds(entries []Entry, name string) bool {
	return slices.ContainsFunc(entries, func(e Entry) bool { return e.FileName() == name })
}

func TestAPressOverADamagedNewestBackupWritesAFreshOne(t *testing.T) {
	for _, d := range damages {
		t.Run(d.name, func(t *testing.T) {
			f := newFixture(t)
			other := f.tdb.CreateHousehold(t, "Other")
			f.tdb.CreatePocket(t, other, "Cash")
			untouched, _ := f.take(other)
			before := f.localBytes(untouched)

			old, _ := f.take(f.hid)
			damaged := d.bytes(f, old)
			f.damage(old, damaged)
			f.clock.Advance(time.Minute)

			fresh, created := f.take(f.hid)
			if !created || fresh.FileName() == old.FileName() {
				t.Fatalf("a press over a damaged Backup wrote nothing (%s)", fresh.FileName())
			}
			f.assertMovedAside(old, damaged)
			if got := f.backups(f.hid); holds(got, old.FileName()) || len(got) != 1 {
				t.Errorf("the list = %v", got)
			}
			if !bytes.Equal(f.localBytes(untouched), before) || len(f.backups(other)) != 1 {
				t.Error("another Household's Backup was touched")
			}
			if again, created := f.take(f.hid); created || again.FileName() != fresh.FileName() {
				t.Error("the fresh Backup does not stand for the rows")
			}
		})
	}
}

func TestAScheduledPassOverADamagedBackupWritesAFreshOne(t *testing.T) {
	for name, age := range map[string]time.Duration{"inside the window": time.Hour, "past the window": 25 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			old, _ := f.scheduled(f.hid)
			damaged := f.flip(old)
			f.clock.Advance(age)

			NewScheduler(f.svc, nil).pass(context.Background())

			entries := f.backups(f.hid)
			if len(entries) != 1 || entries[0].FileName() == old.FileName() {
				t.Fatalf("after the pass: %v, want one fresh Backup", f.files())
			}
			f.assertMovedAside(old, damaged)
		})
	}
}

func TestADamagedBackupIsNotUploadedAndTheNextPassWritesTheFreshOne(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(2)
	newest := made[1]
	f.saveOffsite(f.goodSave())
	damaged := f.flip(newest)

	f.runUploader()

	if got, want := f.puts(), []string{ObjectKey(made[0].Name, 1)}; !slices.Equal(got, want) {
		t.Errorf("put %v, want the sound one alone %v", got, want)
	}
	f.assertMovedAside(newest, damaged)
	if st := f.offsite().Live(f.hid); st.Failure != nil {
		t.Errorf("a damaged file counted against the destination: %+v", st.Failure)
	}

	f.clock.Advance(time.Hour)
	NewScheduler(f.svc, nil).pass(context.Background())
	entries := f.backups(f.hid)
	if len(entries) != 2 || entries[0].Name.Kind != KindScheduled {
		t.Fatalf("after the next pass: %v", f.files())
	}
	f.offsite().Pass(context.Background())
	if _, ok := f.s3.Object(ObjectKey(entries[0].Name, 1)); !ok {
		t.Error("the fresh Backup did not go up")
	}
}

// A run that skipped its only upload as damaged has not shown that the storage
// takes uploads again, so Members who were told it was failing are not told that
// it works until a Backup really goes up.
func TestASkippedDamagedBackupDoesNotEndAFailureStreak(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	wantMails(t, m, failingToA)
	waiting := f.makeBackups(1)[0]
	f.flip(waiting)

	f.goodRun()
	wantMails(t, m, failingToA)
	if s := f.saved(); s == nil || s.RecoveredAt != "" {
		t.Errorf("saved = %+v, want the streak as it was", s)
	}

	f.clock.Advance(time.Hour)
	NewScheduler(f.svc, nil).pass(context.Background())
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
}

// The pass owes the fresh Backup even where the window would otherwise write
// nothing: the damaged one was a manual Backup taken after the scheduled one.
func TestTheNextPassWritesTheFreshOneInsideTheWindow(t *testing.T) {
	f := newFixture(t)
	f.scheduled(f.hid)
	manual := f.makeBackups(1)[0]
	f.saveOffsite(f.goodSave())
	f.flip(manual)
	f.runUploader()

	f.clock.Advance(time.Hour)
	NewScheduler(f.svc, nil).pass(context.Background())

	entries := f.backups(f.hid)
	if len(entries) != 2 || entries[0].Name.Kind != KindScheduled || !entries[0].Name.TakenAt.Equal(f.clock.Now().Truncate(time.Second)) {
		t.Fatalf("after the next pass: %v, want a fresh scheduled Backup", f.files())
	}
	f.clock.Advance(time.Hour)
	NewScheduler(f.svc, nil).pass(context.Background())
	if got := f.backups(f.hid); len(got) != 2 {
		t.Errorf("a second Backup was written for one damaged file: %v", f.files())
	}
}

func TestADamagedBackupIsNotRefreshedOverTheBucketCopy(t *testing.T) {
	f := newFixture(t)
	e := f.makeBackups(1)[0]
	f.saveOffsite(f.goodSave())
	f.runUploader()
	key := ObjectKey(e.Name, 1)
	good, ok := f.s3.Object(key)
	if !ok {
		t.Fatal("nothing went up")
	}
	f.s3.SetModified(key, f.clock.Now().Add(-RefreshAfter-time.Hour))
	damaged := f.flip(e)

	f.runUploader()

	if got := f.puts(); len(got) != 1 {
		t.Errorf("puts = %v, want only the first upload", got)
	}
	if now, _ := f.s3.Object(key); !bytes.Equal(now, good) {
		t.Error("the bucket's copy was written over")
	}
	f.assertMovedAside(e, damaged)
}

func TestADamagedBackupIsNotMailedAndNothingIsRecorded(t *testing.T) {
	f, m, e := mailFixture(t)
	first := f.subscriber("first@example.com", MailDaily)
	second := f.subscriber("second@example.com", MailDaily)
	damaged := f.flip(e)

	f.mailPass()

	if m.tried() != 0 {
		t.Errorf("%d mails were sent", m.tried())
	}
	for _, uid := range []uuid.UUID{first, second} {
		if got := f.failureOf(uid); got != "" || f.mailedHash(uid) != "" {
			t.Errorf("marks: failure %q, hash %q", got, f.mailedHash(uid))
		}
	}
	f.assertMovedAside(e, damaged)

	f.clock.Advance(time.Hour)
	NewScheduler(f.svc, nil).pass(context.Background())
	f.mailPass()
	if got := len(m.all()); got != 2 {
		t.Errorf("%d mails after the next pass, want the fresh Backup to both", got)
	}
}

func TestSendNowOfADamagedBackupFailsWithoutRecordingIt(t *testing.T) {
	f, m, e := mailFixture(t)
	uid := f.member("me@example.com")
	damaged := f.flip(e)

	_, err := f.sendNow(uid)

	var failed *SendNowFailedError
	if !errors.As(err, &failed) || failed.Reason != MailBackupNotPrepared {
		t.Errorf("SendNow = %v, want backup_not_prepared", err)
	}
	if m.tried() != 0 {
		t.Error("a damaged Backup was mailed")
	}
	if got := f.failureOf(uid); got != "" {
		t.Errorf("recorded failure %q", got)
	}
	f.assertMovedAside(e, damaged)
}

// The file is written over while it is being encrypted: what leaves the server is
// still what was proven.
func TestWhatIsSentIsTheBytesThatWereProven(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	e := f.makeBackups(1)[0]
	m := f.useMail(bigEnough, sendGap)
	uid := f.member("me@example.com")
	proven := f.localBytes(e)
	f.saveOffsite(f.goodSave())
	f.offsite().encrypt = func(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error {
		if err := os.WriteFile(filepath.Join(f.dir, e.FileName()), []byte("written over"), 0o600); err != nil {
			return err
		}
		return cheapscrypt.Encrypt(ctx, dst, src, passphrase)
	}
	opens := func(what string, sealed []byte) {
		t.Helper()
		var plain bytes.Buffer
		if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(sealed), testPassphrase, 64<<20); err != nil || !bytes.Equal(plain.Bytes(), proven) {
			t.Errorf("%s is not the proven bytes (%v)", what, err)
		}
	}

	f.runUploader()
	up, _ := f.s3.Object(ObjectKey(e.Name, 1))
	opens("the upload", up)

	f.damage(e, proven)
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	opens("the attachment", m.all()[0].file)
}

func TestADamagedBackupIsLoggedWithItsNameAndHouseholdAndNothingElse(t *testing.T) {
	f := newFixture(t)
	old, _ := f.take(f.hid)
	f.flip(old)
	logs := captureLogs(t)

	f.take(f.hid)

	got := logs.String()
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, old.FileName()) || !strings.Contains(got, "household_id="+f.hid.String()) {
		t.Errorf("log = %q", got)
	}
	for _, secret := range []string{"a@example.com", "Cash", "Home", f.dir} {
		if strings.Contains(got, secret) {
			t.Errorf("the log holds %q: %s", secret, got)
		}
	}
}

func TestADamagedFileStaysOutAfterARestartAndIsNeverRemoved(t *testing.T) {
	f := newFixture(t)
	old, _ := f.take(f.hid)
	damaged := f.flip(old)
	f.clock.Advance(time.Minute)
	f.take(f.hid)

	f.svc = f.service("test-version")
	f.makeBackups(KindManual.Quota() + 2)

	if got := f.backups(f.hid); len(got) != KindManual.Quota() || holds(got, old.FileName()) {
		t.Errorf("the list = %v", got)
	}
	f.assertMovedAside(old, damaged)
}

// The same name damaged twice: the same second, kind and rows.
func TestASecondDamagedFileOfOneNameKeepsBoth(t *testing.T) {
	f := newFixture(t)
	e, _ := f.take(f.hid)
	first := f.flip(e)
	again, created := f.take(f.hid)
	if !created || again.FileName() != e.FileName() {
		t.Fatalf("the fresh one = %s (created %v), want the same name", again.FileName(), created)
	}
	second := damages[1].bytes(f, again)
	f.damage(again, second)
	f.take(f.hid)

	f.assertMovedAside(e, first)
	if got, _ := os.ReadFile(filepath.Join(f.dir, e.FileName()+".damaged.2")); !bytes.Equal(got, second) {
		t.Errorf("the second damaged file was not kept beside the first: %v", f.files())
	}
}

func TestAReusedPreRestoreBackupThatIsDamagedIsReplaced(t *testing.T) {
	f := newFixture(t)
	f.rich()
	backup := f.takeStored()
	f.change(f.hid)
	in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.svc.afterPreRestore = func() { f.change(f.hid) }
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}
	// Refused once more with nothing changed since, so that the next try finds a
	// pre-restore Backup of exactly these rows.
	f.svc.afterPreRestore = func() { f.change(f.hid) }
	f.clock.Advance(time.Minute)
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); !errors.Is(err, ErrRetry) {
		t.Fatalf("Restore = %v, want ErrRetry", err)
	}
	held := f.preRestores()[0]
	damaged := f.flip(held)
	// The rows as they were when held was written.
	f.svc.afterPreRestore = nil
	f.exec(`DELETE FROM pockets WHERE id = (SELECT id FROM pockets ORDER BY rowid DESC LIMIT 1)`)
	f.clock.Advance(time.Minute)

	pre, err := f.svc.Restore(context.Background(), f.who(), in.Handle)
	if err != nil {
		t.Fatal(err)
	}
	if pre.FileName() == held.FileName() || pre.Name.Hash12 != held.Name.Hash12 {
		t.Errorf("pre-restore = %s, want a fresh one of the rows %s held", pre.FileName(), held.FileName())
	}
	f.assertMovedAside(held, damaged)
}
