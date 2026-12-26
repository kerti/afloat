package backup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// Backups by mail and Send a Backup now (ADR 0009, *Backups by mail*; rulings P1
// to P3 on #380). The mailer is a fake in the process; the encryption is the
// real age path, and every instant is the test's clock.

const (
	bigEnough = int64(20 << 20)
	sendGap   = 10 * time.Minute
)

type sentMail struct {
	msg      email.Message
	filename string
	file     []byte
}

type fakeMailer struct {
	mu   sync.Mutex
	sent []sentMail
	// hook runs for every send, after its attachment has been read and before it
	// is counted as sent. It may block, and its error fails the send.
	hook func(ctx context.Context, to string) error

	inflight, most int
	attempts       int
}

func (m *fakeMailer) Send(ctx context.Context, msg email.Message) error {
	got := sentMail{msg: msg}
	for _, a := range msg.Attachments {
		raw, err := io.ReadAll(a.Content)
		if err != nil {
			return &email.SendError{Code: email.CodeAttachment}
		}
		got.filename, got.file = a.Filename, raw
	}
	got.msg.Attachments = nil
	m.mu.Lock()
	m.attempts++
	m.inflight++
	m.most = max(m.most, m.inflight)
	hook := m.hook
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.inflight--
		m.mu.Unlock()
	}()
	if hook != nil {
		if err := hook(ctx, msg.To); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, got)
	return nil
}

func (m *fakeMailer) all() []sentMail {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.sent)
}

func (m *fakeMailer) recipients() []string {
	var out []string
	for _, s := range m.all() {
		out = append(out, s.msg.To)
	}
	slices.Sort(out)
	return out
}

func (m *fakeMailer) tried() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.attempts
}

// cheapEncrypt writes the same age passphrase format at a work factor that
// costs next to nothing, which offsite.Decrypt opens all the same. The tests of
// the send ask who is mailed and what is marked; only the ones that say so run
// the real derivation.
func cheapEncrypt(_ context.Context, dst io.Writer, src io.Reader, passphrase string) error {
	rec, err := age.NewScryptRecipient(passphrase)
	if err != nil {
		return err
	}
	rec.SetWorkFactor(10)
	w, err := age.Encrypt(dst, rec)
	if err != nil {
		return err
	}
	if _, err := io.Copy(w, src); err != nil {
		return err
	}
	return w.Close()
}

// realEncryption puts the production path back.
func (f *fixture) realEncryption() { f.svc.mail.encrypt = offsite.Encrypt }

func (f *fixture) useMail(maxBytes int64, gap time.Duration) *fakeMailer {
	f.t.Helper()
	m := &fakeMailer{}
	f.svc.mail.encrypt = cheapEncrypt
	f.svc.ConfigureMail(MailConfig{Mailer: m, MaxAttachmentBytes: maxBytes, SendNowGap: gap})
	return m
}

// mailFixture is a Household with a passphrase, one Backup and a mailer.
func mailFixture(t *testing.T) (*fixture, *fakeMailer, Entry) {
	t.Helper()
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	e := f.makeBackups(1)[0]
	return f, f.useMail(bigEnough, sendGap), e
}

func (f *fixture) mailPass() {
	f.t.Helper()
	f.svc.MailPass(context.Background())
	f.noTempFiles()
}

func (f *fixture) noTempFiles() {
	f.t.Helper()
	for _, name := range f.files() {
		if strings.HasPrefix(name, TempPrefix) {
			f.t.Errorf("a temporary file was left: %s", name)
		}
	}
}

func (f *fixture) failureOf(uid uuid.UUID) string {
	f.t.Helper()
	got := f.mail(uid).LastFailure
	if got == nil {
		return ""
	}
	return got.Code
}

func (f *fixture) mailedHash(uid uuid.UUID) string { return f.marksOf(uid).hash12.String }

func (f *fixture) subscriber(address string, mode MailMode) uuid.UUID {
	f.t.Helper()
	uid := f.member(address)
	f.setMail(uid, true, mode)
	return uid
}

func (f *fixture) usersRow(uid uuid.UUID) string {
	f.t.Helper()
	return f.dump(`SELECT * FROM users WHERE id = ?1`, uid)
}

func sendErr(code email.Code) error { return &email.SendError{Code: code} }

// ---- the scheduled send ----

func TestAPassMailsEveryDueMemberOfTheHouseholdTheNewestBackupEncryptedOnce(t *testing.T) {
	f, m, e := mailFixture(t)
	daily := f.subscriber("daily@example.com", MailDaily)
	weekly := f.subscriber("weekly@example.com", MailWeekly)
	f.subscriber("off@example.com", MailOff)
	gone := f.subscriber("gone@example.com", MailDaily)
	f.exec(`UPDATE users SET deleted_at = ?2 WHERE id = ?1`, gone, "2026-12-01T00:00:00.000Z")

	other := f.tdb.CreateHousehold(t, "Other")
	stranger := f.tdb.CreateUser(t, other, "stranger@example.com", "S")
	f.tdb.CreatePocket(t, other, "Cash")
	if _, err := f.offsite().SetPassphrase(context.Background(), other, "another household's passphrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetMailSettings(context.Background(), other, stranger, MailInput{BackupAlerts: true, BackupsByMail: MailDaily}, true); err != nil {
		t.Fatal(err)
	}

	f.realEncryption()
	hashBefore, rowBefore := f.changeHash(f.hid), f.usersRow(daily)
	// The other Household has no Backup, so its Member is mailed nothing.
	f.mailPass()

	if got, want := m.recipients(), []string{"daily@example.com", "weekly@example.com"}; !slices.Equal(got, want) {
		t.Fatalf("mailed %v, want %v", got, want)
	}
	sent := m.all()
	if !bytes.Equal(sent[0].file, sent[1].file) {
		t.Error("the two attachments differ: the Backup was encrypted once per Member")
	}
	if want := ObjectKey(e.Name, 1); sent[0].filename != want {
		t.Errorf("filename = %q, want %q", sent[0].filename, want)
	}
	var plain bytes.Buffer
	if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(sent[0].file), testPassphrase, 64<<20); err != nil {
		t.Fatalf("the attachment does not open with the passphrase: %v", err)
	}
	if !bytes.Equal(plain.Bytes(), f.localBytes(e)) {
		t.Error("the attachment does not decrypt to the Backup's bytes")
	}
	for _, s := range sent {
		for _, part := range []string{s.msg.Subject, s.msg.Text, s.msg.HTML, s.filename} {
			if strings.Contains(part, testPassphrase) {
				t.Errorf("the passphrase is in the mail: %q", part)
			}
		}
		if s.msg.Text == "" || s.msg.HTML == "" || s.msg.Subject == "" {
			t.Errorf("a mail lacks a part: %+v", s.msg)
		}
	}
	for _, uid := range []uuid.UUID{daily, weekly} {
		got := f.mail(uid)
		if f.mailedHash(uid) != e.Name.Hash12 || !got.LastMailedAt.Equal(f.clock.Now().Truncate(time.Millisecond)) || got.LastFailure != nil {
			t.Errorf("marks = %+v %s, want %s at %s", got, f.mailedHash(uid), e.Name.Hash12, f.clock.Now())
		}
	}
	if f.changeHash(f.hid) != hashBefore || f.usersRow(daily) != rowBefore {
		t.Error("a mark write moved the change hash or the users row")
	}
}

func TestNothingIsMailedUnlessTheNewestBackupDiffersFromTheLastOne(t *testing.T) {
	f, m, _ := mailFixture(t)
	f.subscriber("m@example.com", MailDaily)
	f.mailPass()
	f.clock.Advance(30 * 24 * time.Hour)
	f.mailPass()
	if n := len(m.all()); n != 1 {
		t.Fatalf("%d mails for unchanged data, want 1", n)
	}
	// The change of the roster is a change of the Household, which the Backup just
	// taken holds.
	f.makeBackups(1)
	f.mailPass()
	if n := len(m.all()); n != 2 {
		t.Errorf("%d mails after a changed Backup, want 2", n)
	}
}

func TestTheWindowsAreRollingAndShortByTheTolerance(t *testing.T) {
	for mode, window := range map[MailMode]time.Duration{MailDaily: 24 * time.Hour, MailWeekly: 7 * 24 * time.Hour} {
		t.Run(string(mode), func(t *testing.T) {
			f, m, _ := mailFixture(t)
			f.subscriber("m@example.com", mode)
			f.mailPass()
			mailedAt := f.clock.Now()
			f.makeBackups(1)

			f.clock.Set(mailedAt.Add(window - WindowTolerance - time.Millisecond))
			f.mailPass()
			if n := len(m.all()); n != 1 {
				t.Fatalf("mailed a millisecond before the window: %d mails", n)
			}
			f.clock.Set(mailedAt.Add(window - WindowTolerance))
			f.mailPass()
			if n := len(m.all()); n != 2 {
				t.Errorf("not mailed at the window less the tolerance: %d mails", n)
			}
		})
	}
}

func TestOnlyAScheduledOrManualBackupThatIsNotDatedAheadIsMailed(t *testing.T) {
	f, m, e := mailFixture(t)
	f.subscriber("m@example.com", MailDaily)
	later := func(kind Kind, ahead time.Duration, hash12 string) {
		t.Helper()
		n := Name{HouseholdID: f.hid, TakenAt: f.clock.Now().Add(ahead).Truncate(time.Second), Kind: kind, FormatVersion: FormatVersion, Hash12: hash12}
		if err := os.WriteFile(filepath.Join(f.dir, n.String()), []byte("not the one "+hash12), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.clock.Advance(time.Hour)
	later(KindPreRestore, -time.Minute, "aaaaaaaaaaaa")
	later(KindManual, time.Hour, "bbbbbbbbbbbb")
	later(KindScheduled, 48*time.Hour, "cccccccccccc")
	f.mailPass()
	sent := m.all()
	if len(sent) != 1 || sent[0].filename != ObjectKey(e.Name, 1) {
		t.Fatalf("mailed %d, %v; want only %s", len(sent), sent, ObjectKey(e.Name, 1))
	}
}

func TestAHouseholdWithNoBackupToMailIsMailedNothingAndRecordsNothing(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	m := f.useMail(bigEnough, sendGap)
	uid := f.subscriber("m@example.com", MailDaily)
	n := Name{HouseholdID: f.hid, TakenAt: f.clock.Now().Add(-time.Hour).Truncate(time.Second), Kind: KindPreRestore, FormatVersion: FormatVersion, Hash12: "aaaaaaaaaaaa"}
	if err := os.WriteFile(filepath.Join(f.dir, n.String()), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.mailPass()
	if m.tried() != 0 || f.failureOf(uid) != "" {
		t.Errorf("tried %d, failure %q", m.tried(), f.failureOf(uid))
	}
}

// ---- failures of a scheduled send ----

func TestAFailedSendIsRecordedLeavesTheMemberDueAndStopsNoOneElse(t *testing.T) {
	f, m, e := mailFixture(t)
	bad := f.subscriber("bad@example.com", MailDaily)
	good := f.subscriber("good@example.com", MailDaily)
	m.hook = func(_ context.Context, to string) error {
		if to == "bad@example.com" {
			return sendErr(email.CodeRcpt)
		}
		return nil
	}
	f.mailPass()
	if got := m.recipients(); !slices.Equal(got, []string{"good@example.com"}) {
		t.Fatalf("mailed %v", got)
	}
	got := f.mail(bad)
	if got.LastFailure == nil || got.LastFailure.Code != "rcpt" || !got.LastFailure.At.Equal(f.clock.Now().Truncate(time.Millisecond)) || f.mailedHash(bad) != "" || !got.LastMailedAt.IsZero() {
		t.Errorf("the failed Member's marks = %+v", got)
	}
	if f.failureOf(good) != "" || f.mailedHash(good) != e.Name.Hash12 {
		t.Errorf("the other Member's marks = %+v", f.mail(good))
	}

	// The next pass, an hour later, tries the one still due, and a success clears
	// the failure.
	m.hook = nil
	f.clock.Advance(time.Hour)
	f.mailPass()
	if got := m.recipients(); !slices.Equal(got, []string{"bad@example.com", "good@example.com"}) {
		t.Errorf("mailed %v", got)
	}
	if f.failureOf(bad) != "" || f.mailedHash(bad) != e.Name.Hash12 {
		t.Errorf("after the retry = %+v", f.mail(bad))
	}
}

func TestAPassRecordsWhyABackupCouldNotBeSent(t *testing.T) {
	for name, c := range map[string]struct {
		sabotage func(f *fixture, e Entry)
		want     string
	}{
		"no passphrase": {func(f *fixture, _ Entry) {
			// L6: mail was off while the passphrase was cleared, and is on again.
			if err := f.offsite().ClearPassphrase(context.Background(), f.hid, false); err != nil {
				f.t.Fatal(err)
			}
		}, "no_passphrase"},
		"an unreadable settings file": {func(f *fixture, _ Entry) { f.breakSettingsFile() }, "settings_unreadable"},
		"a Backup that cannot be read": {func(f *fixture, e Entry) {
			if err := os.Chmod(filepath.Join(f.dir, e.FileName()), 0); err != nil {
				f.t.Fatal(err)
			}
		}, "backup_not_prepared"},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "a Backup that cannot be read" && os.Geteuid() == 0 {
				t.Skip("root reads a file of mode 0")
			}
			f, m, e := mailFixture(t)
			a := f.subscriber("a2@example.com", MailDaily)
			b := f.subscriber("b2@example.com", MailWeekly)
			c.sabotage(f, e)
			f.mailPass()
			if m.tried() != 0 {
				t.Errorf("tried to send %d times", m.tried())
			}
			for _, uid := range []uuid.UUID{a, b} {
				if got := f.failureOf(uid); got != c.want || f.mailedHash(uid) != "" {
					t.Errorf("failure = %q, mailed %q; want %q", got, f.mailedHash(uid), c.want)
				}
			}
		})
	}
}

func TestASendCutOffByShutdownRecordsNothing(t *testing.T) {
	f, m, _ := mailFixture(t)
	a := f.subscriber("a2@example.com", MailDaily)
	b := f.subscriber("b2@example.com", MailDaily)
	ctx, cancel := context.WithCancel(context.Background())
	m.hook = func(context.Context, string) error {
		cancel()
		return sendErr(email.CodeCanceled)
	}
	f.svc.MailPass(ctx)
	f.noTempFiles()
	if m.tried() != 1 {
		t.Errorf("tried %d sends after the shutdown began, want 1", m.tried())
	}
	for _, uid := range []uuid.UUID{a, b} {
		if f.failureOf(uid) != "" || f.mailedHash(uid) != "" {
			t.Errorf("marks = %+v, want none", f.mail(uid))
		}
	}
}

// The relay took the mail and the server is stopping: the marks are written all
// the same, so the Member is not mailed it twice.
func TestAMailAcceptedAsTheServerStopsIsStillMarked(t *testing.T) {
	f, m, e := mailFixture(t)
	uid := f.subscriber("a2@example.com", MailDaily)
	ctx, cancel := context.WithCancel(context.Background())
	m.hook = func(context.Context, string) error { cancel(); return nil }
	f.svc.MailPass(ctx)
	if f.mailedHash(uid) != e.Name.Hash12 {
		t.Errorf("marks = %+v", f.mail(uid))
	}
}

// ---- P1: what changes while a mail is sending ----

func (f *fixture) changeEmail(uid uuid.UUID, to string) {
	f.t.Helper()
	// As ChangeLocalEmail does: the address and the marks in one.
	f.exec(`UPDATE users SET email = ?2 WHERE id = ?1`, uid, to)
	f.exec(`UPDATE mail_settings SET last_mailed_hash12 = NULL, last_mailed_at = NULL, last_failure_code = NULL, last_failure_at = NULL WHERE user_id = ?1`, uid)
}

func TestNoMarkIsWrittenWhenThePassphraseOrTheAddressChangedWhileSending(t *testing.T) {
	changes := map[string]func(f *fixture, uid uuid.UUID){
		"a new passphrase": func(f *fixture, _ uuid.UUID) { f.setPassphrase(secondPassphrase) },
		"a cleared passphrase": func(f *fixture, _ uuid.UUID) {
			if err := f.offsite().ClearPassphrase(context.Background(), f.hid, false); err != nil {
				f.t.Fatal(err)
			}
		},
		"a settings file gone bad": func(f *fixture, _ uuid.UUID) { f.breakSettingsFile() },
		"a new address":            func(f *fixture, uid uuid.UUID) { f.changeEmail(uid, "moved@example.com") },
	}
	for name, change := range changes {
		for outcome, result := range map[string]error{"accepted": nil, "refused": sendErr(email.CodeData)} {
			t.Run(name+" "+outcome, func(t *testing.T) {
				f, m, _ := mailFixture(t)
				uid := f.subscriber("a2@example.com", MailDaily)
				m.hook = func(context.Context, string) error {
					change(f, uid)
					return result
				}
				f.mailPass()
				got := f.marksOf(uid)
				if !got.lastMailedCleared() || got.failureCode.Valid {
					t.Errorf("marks = %+v, want none written", got)
				}
			})
		}
	}
}

func TestAPassStopsWhenThePassphraseChangesBetweenTwoMembers(t *testing.T) {
	f, m, _ := mailFixture(t)
	f.subscriber("a2@example.com", MailDaily)
	f.subscriber("b2@example.com", MailDaily)
	var once sync.Once
	m.hook = func(context.Context, string) error {
		once.Do(func() { f.setPassphrase(secondPassphrase) })
		return nil
	}
	f.mailPass()
	if n := m.tried(); n != 1 {
		t.Errorf("tried %d sends, want 1: the file is under the old passphrase", n)
	}
}

// hang makes the first send wait until release is closed.
func (m *fakeMailer) hang() (entered chan string, release chan struct{}) {
	entered, release = make(chan string, 8), make(chan struct{})
	var once sync.Once
	m.hook = func(ctx context.Context, to string) error {
		first := false
		once.Do(func() { first = true })
		if !first {
			return nil
		}
		entered <- to
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return sendErr(email.CodeCanceled)
		}
	}
	return entered, release
}

func within(t *testing.T, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatalf("%s did not finish", what)
	}
}

func await[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(20 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

func TestAHangingSendHoldsNoLockThatSettingsNeed(t *testing.T) {
	f, m, _ := mailFixture(t)
	f.realEncryption() // the scrypt slot is part of what is asked
	uid := f.member("a2@example.com")
	entered, release := m.hang()
	done := make(chan error, 1)
	go func() { _, err := f.svc.SendNow(context.Background(), f.hid, uid); done <- err }()
	await(t, "the send", entered)

	within(t, "a settings write", func() { f.setMail(uid, false, MailOff) })
	within(t, "a clear of the passphrase", func() {
		if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
			t.Error(err)
		}
	})
	within(t, "a set of the passphrase", func() { f.setPassphrase(secondPassphrase) })
	within(t, "a turn-on", func() { f.setMail(uid, true, MailDaily) })
	within(t, "a Backup", func() { f.change(f.hid); f.clock.Advance(time.Minute); f.take(f.hid) })
	// The scrypt slot is free: it is held for the derivation and not across SMTP.
	within(t, "another derivation", func() {
		var out bytes.Buffer
		if err := offsite.Encrypt(context.Background(), &out, strings.NewReader("x"), testPassphrase); err != nil {
			t.Error(err)
		}
	})
	close(release)
	if err := await(t, "the send-now", done); err != nil {
		t.Errorf("SendNow = %v: a mail that went is a success whatever changed meanwhile", err)
	}
	if got := f.marksOf(uid); !got.lastMailedCleared() {
		t.Errorf("marks = %+v, want none: the passphrase changed", got)
	}
	f.noTempFiles()
}

// ---- Send a Backup now ----

func (f *fixture) sendNow(uid uuid.UUID) (SendNowResult, error) {
	f.t.Helper()
	res, err := f.svc.SendNow(context.Background(), f.hid, uid)
	f.noTempFiles()
	return res, err
}

func TestSendNowMailsTheCallerAloneWhateverTheirFrequencyAndAnUnchangedBackup(t *testing.T) {
	f, m, e := mailFixture(t)
	f.subscriber("other@example.com", MailDaily)
	uid := f.member("me@example.com") // never set anything: no row
	files := f.files()

	res, err := f.sendNow(uid)
	if err != nil || !res.Attached {
		t.Fatalf("SendNow = %+v, %v", res, err)
	}
	if got := m.recipients(); !slices.Equal(got, []string{"me@example.com"}) {
		t.Fatalf("mailed %v", got)
	}
	want := MailSettings{BackupAlerts: true, BackupsByMail: MailOff, LastMailedAt: f.clock.Now().Truncate(time.Millisecond)}
	if res.Settings.BackupAlerts != want.BackupAlerts || res.Settings.BackupsByMail != want.BackupsByMail ||
		!res.Settings.LastMailedAt.Equal(want.LastMailedAt) || res.Settings.LastFailure != nil || f.mailedHash(uid) != e.Name.Hash12 {
		t.Errorf("answer = %+v, hash %q", res.Settings, f.mailedHash(uid))
	}

	f.clock.Advance(sendGap)
	if _, err := f.sendNow(uid); err != nil {
		t.Fatalf("the same Backup again = %v", err)
	}
	if n := len(m.all()); n != 2 {
		t.Errorf("%d mails, want 2", n)
	}
	if !slices.Equal(f.files(), files) {
		t.Errorf("files = %v, were %v: Send a Backup now takes no Backup", f.files(), files)
	}
}

func TestSendNowThenTheScheduledPassDoesNotRepeatIt(t *testing.T) {
	f, m, _ := mailFixture(t)
	uid := f.subscriber("me@example.com", MailDaily)
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(48 * time.Hour)
	f.mailPass()
	if n := len(m.all()); n != 1 {
		t.Errorf("%d mails, want 1", n)
	}
}

func TestSendNowRefusesInItsOrderAndARefusalRecordsNothing(t *testing.T) {
	f := newFixture(t)
	m := f.useMail(bigEnough, sendGap)
	uid := f.member("me@example.com")
	refused := func(want error) {
		t.Helper()
		if _, err := f.sendNow(uid); !errors.Is(err, want) {
			t.Fatalf("SendNow = %v, want %v", err, want)
		}
		if got := f.mail(uid); got.LastFailure != nil {
			t.Errorf("a refusal was recorded: %+v", got.LastFailure)
		}
	}
	// No passphrase and no Backup: the passphrase is asked for first.
	refused(ErrSendNowNeedsPassphrase)
	f.setPassphrase(testPassphrase)
	refused(ErrSendNowNoBackup)
	// A settings file that cannot be read comes before both.
	f.makeBackups(1)
	saved := f.readSettingsFile()
	f.breakSettingsFile()
	refused(ErrOffsiteNeedsAttention)
	if err := os.WriteFile(f.settingsFile(), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	if m.tried() != 0 {
		t.Fatalf("a refusal sent %d mails", m.tried())
	}

	// An hour on, so that the clock stepped back below still finds the Backup.
	f.clock.Advance(time.Hour)
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	mailedAt := f.clock.Now()
	for _, c := range []struct {
		after time.Duration
		retry int
	}{{0, 600}, {time.Minute, 540}, {sendGap - time.Millisecond, 1}, {-time.Minute, 600}} {
		f.clock.Set(mailedAt.Add(c.after))
		_, err := f.sendNow(uid)
		var soon *SendNowTooSoonError
		if !errors.As(err, &soon) || soon.RetryAfter != c.retry {
			t.Errorf("after %s: %v, want too soon, retry after %d", c.after, err, c.retry)
		}
	}
	if f.failureOf(uid) != "" {
		t.Errorf("too soon was recorded as a failure")
	}
	f.clock.Set(mailedAt.Add(sendGap))
	if _, err := f.sendNow(uid); err != nil {
		t.Errorf("at the gap = %v", err)
	}
	// A scheduled mail counts too, and a gap of 0 is no limit.
	f.useMail(bigEnough, 0)
	for range 2 {
		if _, err := f.sendNow(uid); err != nil {
			t.Errorf("with no gap = %v", err)
		}
	}
}

func TestAScheduledMailStartsTheGapToo(t *testing.T) {
	f, _, _ := mailFixture(t)
	uid := f.subscriber("me@example.com", MailDaily)
	f.mailPass()
	var soon *SendNowTooSoonError
	if _, err := f.sendNow(uid); !errors.As(err, &soon) {
		t.Errorf("SendNow after a scheduled mail = %v, want too soon", err)
	}
}

func TestAFailedSendNowIsRecordedAndAnswersTheReason(t *testing.T) {
	cases := map[string]struct {
		sabotage func(f *fixture, m *fakeMailer, e Entry)
		want     string
	}{
		"the mail server": {func(_ *fixture, m *fakeMailer, _ Entry) {
			m.hook = func(context.Context, string) error { return sendErr(email.CodeAuth) }
		}, "auth"},
		"an attachment that cannot be read": {func(_ *fixture, m *fakeMailer, _ Entry) {
			m.hook = func(context.Context, string) error { return sendErr(email.CodeAttachment) }
		}, "backup_not_prepared"},
		"a Backup that cannot be read": {func(f *fixture, _ *fakeMailer, e Entry) {
			if err := os.Chmod(filepath.Join(f.dir, e.FileName()), 0); err != nil {
				f.t.Fatal(err)
			}
		}, "backup_not_prepared"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "a Backup that cannot be read" && os.Geteuid() == 0 {
				t.Skip("root reads a file of mode 0")
			}
			f, m, e := mailFixture(t)
			uid := f.member("me@example.com")
			c.sabotage(f, m, e)
			_, err := f.sendNow(uid)
			var failed *SendNowFailedError
			if !errors.As(err, &failed) || failed.Reason != c.want {
				t.Fatalf("SendNow = %v, want failed with %s", err, c.want)
			}
			if f.failureOf(uid) != c.want || f.mailedHash(uid) != "" {
				t.Errorf("marks = %+v", f.mail(uid))
			}
			// A failure starts no gap: the next press is tried.
			if _, err := f.sendNow(uid); !errors.As(err, &failed) {
				t.Errorf("the next press = %v", err)
			}
		})
	}
}

func TestSendNowGoesOnWhenTheClientHasGone(t *testing.T) {
	f, m, e := mailFixture(t)
	uid := f.member("me@example.com")
	ctx, cancel := context.WithCancel(context.Background())
	m.hook = func(sendCtx context.Context, _ string) error {
		cancel()
		if sendCtx.Err() != nil {
			t.Error("the send was cancelled with the request")
		}
		if _, ok := sendCtx.Deadline(); !ok {
			t.Error("the detached send has no bound")
		}
		return nil
	}
	if _, err := f.svc.SendNow(ctx, f.hid, uid); err != nil {
		t.Fatalf("SendNow = %v", err)
	}
	if f.mailedHash(uid) != e.Name.Hash12 {
		t.Errorf("marks = %+v", f.mail(uid))
	}
}

// ---- one send to a Member at a time ----

func TestTwoPressesAtOnceMailOnce(t *testing.T) {
	f, m, _ := mailFixture(t)
	uid := f.member("me@example.com")
	entered, release := m.hang()
	errs := make(chan error, 2)
	press := func() { _, err := f.svc.SendNow(context.Background(), f.hid, uid); errs <- err }
	go press()
	await(t, "the first send", entered)
	go press()
	select {
	case err := <-errs:
		t.Fatalf("a press answered while a send was in flight: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	first, second := await(t, "a press", errs), await(t, "the other", errs)
	if first != nil {
		first, second = second, first
	}
	var soon *SendNowTooSoonError
	if first != nil || !errors.As(second, &soon) {
		t.Errorf("answers = %v and %v, want one success and one too soon", first, second)
	}
	if m.tried() != 1 {
		t.Errorf("sent %d mails, want 1", m.tried())
	}
}

func TestWithNoGapTwoPressesStillNeverOverlap(t *testing.T) {
	f, _, _ := mailFixture(t)
	m := f.useMail(bigEnough, 0)
	uid := f.member("me@example.com")
	m.hook = func(context.Context, string) error { time.Sleep(50 * time.Millisecond); return nil }
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if _, err := f.svc.SendNow(context.Background(), f.hid, uid); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if m.tried() != 3 || m.most != 1 {
		t.Errorf("tried %d, at once %d; want 3 one at a time", m.tried(), m.most)
	}
}

func TestAScheduledSendAndAPressForTheSameMemberNeverBothMail(t *testing.T) {
	for name, pressFirst := range map[string]bool{"the press first": true, "the pass first": false} {
		t.Run(name, func(t *testing.T) {
			f, m, _ := mailFixture(t)
			uid := f.subscriber("me@example.com", MailDaily)
			entered, release := m.hang()
			pressed := make(chan error, 1)
			passed := make(chan struct{})
			press := func() { _, err := f.svc.SendNow(context.Background(), f.hid, uid); pressed <- err }
			pass := func() { f.svc.MailPass(context.Background()); close(passed) }
			first, second := press, pass
			if !pressFirst {
				first, second = pass, press
			}
			go first()
			await(t, "the first send", entered)
			go second()
			time.Sleep(200 * time.Millisecond)
			close(release)
			err := await(t, "the press", pressed)
			await(t, "the pass", passed)
			var soon *SendNowTooSoonError
			switch {
			case pressFirst && err != nil:
				t.Errorf("the press = %v", err)
			case !pressFirst && !errors.As(err, &soon):
				t.Errorf("the press behind a scheduled send = %v, want too soon", err)
			}
			if m.tried() != 1 {
				t.Errorf("sent %d mails, want 1", m.tried())
			}
			f.noTempFiles()
		})
	}
}

// A send may take 5 minutes (P5). A press behind one does not wait that out:
// it is refused, nothing having been sent for it and nothing recorded.
func TestAPressBehindALongSendIsRefusedAndRecordsNothing(t *testing.T) {
	for name, pressFirst := range map[string]bool{"behind a press": true, "behind a scheduled send": false} {
		t.Run(name, func(t *testing.T) {
			f, _, e := mailFixture(t)
			m := f.useMail(bigEnough, 0) // so that only the send in flight refuses
			f.svc.mail.pressWait = 200 * time.Millisecond
			uid := f.subscriber("me@example.com", MailDaily)
			entered, release := m.hang()
			done := make(chan struct{})
			go func() {
				defer close(done)
				if pressFirst {
					if _, err := f.svc.SendNow(context.Background(), f.hid, uid); err != nil {
						t.Error(err)
					}
					return
				}
				f.svc.MailPass(context.Background())
			}()
			await(t, "the first send", entered)

			// Not too soon, which is the gap's alone, and here there is none (P6).
			if _, err := f.svc.SendNow(context.Background(), f.hid, uid); !errors.Is(err, ErrSendNowInProgress) {
				t.Errorf("the press behind it = %v, want in progress", err)
			}
			// The route says so with a code of its own, and no args.
			h := NewHandlers(f.svc, passwordOK{}, WithMailEnabled(true))
			res, err := h.SendMyBackupNow(auth.WithUser(context.Background(), db.User{ID: uid, HouseholdID: f.hid}),
				api.SendMyBackupNowRequestObject{Body: &api.CurrentPasswordRequest{CurrentPassword: "x"}})
			if got, ok := res.(api.SendMyBackupNow409JSONResponse); err != nil || !ok || got.Code != api.SENDNOWINPROGRESS || got.Args != nil {
				t.Errorf("the route = %#v, %v; want 409 SEND_NOW_IN_PROGRESS", res, err)
			}
			if f.failureOf(uid) != "" || f.mailedHash(uid) != "" {
				t.Errorf("marks = %+v, want none: nothing was sent for that press", f.mail(uid))
			}
			close(release)
			await(t, "the first send to end", done)
			if m.tried() != 1 || f.mailedHash(uid) != e.Name.Hash12 {
				t.Errorf("tried %d, marks %+v", m.tried(), f.mail(uid))
			}
			f.noTempFiles()
		})
	}
}

// Whatever a press waited for, its send has the whole of the mailer's time, and
// the press ends inside the route's bound with room to mark and answer.
func TestAPressLeavesItsSendTheWholeOfTheMailersTime(t *testing.T) {
	if sendNowBound < email.SendTimeout+sendNowPrepare || sendNowBound+2*markBound >= TransferHandlerBound {
		t.Errorf("sendNowBound = %s with a send of %s and a route of %s", sendNowBound, email.SendTimeout, TransferHandlerBound)
	}
	f, m, _ := mailFixture(t)
	uid := f.member("me@example.com")
	m.hook = func(ctx context.Context, _ string) error {
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) < email.SendTimeout-5*time.Second {
			t.Errorf("the send has %s, want %s", time.Until(dl), email.SendTimeout)
		}
		return nil
	}
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
}

// passwordOK takes every password.
type passwordOK struct{}

func (passwordOK) VerifyCurrentPassword(context.Context, string, uuid.UUID, string) auth.CurrentPasswordResult {
	return auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordVerified}
}

// ---- too large ----

func TestAFileOverTheLimitIsNotAttachedAndTheMailSaysSoOnce(t *testing.T) {
	f, _, e := mailFixture(t)
	uid := f.subscriber("me@example.com", MailDaily)
	f.setMail(uid, false, MailDaily) // the alerts switch does not cover this
	m := f.useMail(100, sendGap)
	f.mailPass()
	sent := m.all()
	if len(sent) != 1 || sent[0].file != nil || sent[0].filename != "" {
		t.Fatalf("sent %+v, want one mail with nothing attached", sent)
	}
	if !strings.Contains(sent[0].msg.Text, "too large to attach") || !strings.Contains(sent[0].msg.Text, "MB") {
		t.Errorf("text = %q", sent[0].msg.Text)
	}
	if f.mailedHash(uid) != e.Name.Hash12 || f.failureOf(uid) != "" {
		t.Errorf("marks = %+v", f.mail(uid))
	}
	f.clock.Advance(48 * time.Hour)
	f.mailPass()
	if len(m.all()) != 1 {
		t.Error("the same too-large Backup was mailed about again")
	}
	res, err := f.sendNow(uid)
	if err != nil || res.Attached {
		t.Errorf("SendNow = %+v, %v; want success, not attached", res, err)
	}
}

// The limit is measured on the encrypted file, and only a file over it is left out.
func TestTheLimitIsOnTheEncryptedFile(t *testing.T) {
	f, _, _ := mailFixture(t)
	uid := f.member("me@example.com")
	m := f.useMail(bigEnough, 0)
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	// Every encryption of the same bytes is the same length.
	size := int64(len(m.all()[0].file))
	for limit, attached := range map[int64]bool{size: true, size - 1: false} {
		f.useMail(limit, 0)
		res, err := f.sendNow(uid)
		if err != nil || res.Attached != attached {
			t.Errorf("limit %d for a file of %d: %+v, %v", limit, size, res.Attached, err)
		}
	}
}

// ---- logs ----

func TestNoAddressPassphraseOrRelayTextReachesTheLog(t *testing.T) {
	var logged bytes.Buffer
	var mu sync.Mutex
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logged.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })

	f, m, _ := mailFixture(t)
	uid := f.subscriber("secret.address@example.com", MailDaily)
	m.hook = func(context.Context, string) error {
		return errors.New("550 relay-says secret.address@example.com smtp.relay.internal " + testPassphrase)
	}
	f.mailPass()
	_, _ = f.sendNow(uid)
	if f.failureOf(uid) != "unknown" {
		t.Errorf("failure = %q", f.failureOf(uid))
	}
	mu.Lock()
	defer mu.Unlock()
	for _, secret := range []string{"secret.address", "relay-says", "smtp.relay.internal", testPassphrase} {
		if strings.Contains(logged.String(), secret) {
			t.Errorf("%q is in the log: %s", secret, logged.String())
		}
	}
	if !strings.Contains(logged.String(), "code=unknown") {
		t.Errorf("the failure is not logged by its code: %s", logged.String())
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// ---- where it runs ----

func TestTheSchedulersPassWakesTheMailerAndAHangingSendNeverHoldsIt(t *testing.T) {
	f, m, _ := mailFixture(t)
	f.subscriber("me@example.com", MailDaily)
	entered, release := m.hang()

	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { defer close(stopped); f.svc.RunMail(ctx) }()

	// Nothing wakes it at start: the boot pass mails nothing.
	select {
	case to := <-entered:
		t.Fatalf("mailed %s with no pass", to)
	case <-time.After(200 * time.Millisecond):
	}
	sched := NewScheduler(f.svc, nil)
	within(t, "the first pass", func() { sched.Pass(context.Background()) })
	await(t, "the mail", entered)
	// SMTP hangs; the scheduler goes on writing Backups.
	f.change(f.hid)
	f.clock.Advance(25 * time.Hour)
	before := len(f.backups(f.hid))
	within(t, "a pass while a send hangs", func() { sched.Pass(context.Background()) })
	if len(f.backups(f.hid)) != before+1 {
		t.Error("the pass wrote no Backup")
	}

	// Shutdown cuts the send off and the goroutine ends.
	cancel()
	await(t, "the mailer to stop", stopped)
	close(release)
	f.noTempFiles()
}

func TestWithMailNotConfiguredAPassDoesNothing(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	f.makeBackups(1)
	uid := f.subscriber("me@example.com", MailDaily)
	f.svc.MailPass(context.Background())
	if f.failureOf(uid) != "" || f.mailedHash(uid) != "" {
		t.Errorf("marks = %+v", f.mail(uid))
	}
}

// ---- P8: the gap also counts the last mail the server accepted ----

func (f *fixture) wantTooSoon(uid uuid.UUID, retry int) {
	f.t.Helper()
	_, err := f.sendNow(uid)
	var soon *SendNowTooSoonError
	if !errors.As(err, &soon) || soon.RetryAfter != retry {
		f.t.Errorf("SendNow = %v, want too soon, retry after %d", err, retry)
	}
}

// A change of address or passphrase clears the marks (L5, M16), and must not
// clear the gap with them.
func TestTheGapSurvivesAChangeOfAddressOrPassphrase(t *testing.T) {
	for name, change := range map[string]func(f *fixture, uid uuid.UUID){
		"a new address":    func(f *fixture, uid uuid.UUID) { f.changeEmail(uid, "moved@example.com") },
		"a new passphrase": func(f *fixture, _ uuid.UUID) { f.setPassphrase(secondPassphrase) },
	} {
		for how, mail := range map[string]func(f *fixture, uid uuid.UUID){
			"after a press": func(f *fixture, uid uuid.UUID) {
				if _, err := f.sendNow(uid); err != nil {
					f.t.Fatal(err)
				}
			},
			"after a scheduled mail": func(f *fixture, _ uuid.UUID) { f.mailPass() },
		} {
			t.Run(name+" "+how, func(t *testing.T) {
				f, m, _ := mailFixture(t)
				uid := f.subscriber("me@example.com", MailDaily)
				mail(f, uid)
				change(f, uid)
				if got := f.marksOf(uid); !got.lastMailedCleared() {
					t.Fatalf("marks = %+v, want cleared as before", got)
				}
				f.clock.Advance(time.Minute)
				f.wantTooSoon(uid, 540)
				if m.tried() != 1 {
					t.Errorf("sent %d mails", m.tried())
				}
				f.clock.Advance(sendGap - time.Minute)
				if _, err := f.sendNow(uid); err != nil {
					t.Errorf("at the gap = %v", err)
				}
			})
		}
	}
}

// The server took it, so it counts, whether or not the marks could be written.
func TestTheGapCountsAMailWhoseMarksWereNotWritten(t *testing.T) {
	f, m, _ := mailFixture(t)
	uid := f.member("me@example.com")
	m.hook = func(context.Context, string) error { f.changeEmail(uid, "moved@example.com"); return nil }
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	m.hook = nil
	if got := f.mail(uid); !got.LastMailedAt.IsZero() {
		t.Fatalf("marks = %+v", got)
	}
	f.wantTooSoon(uid, 600)
}

func TestAScheduledSendDoesNotConsultTheGap(t *testing.T) {
	f, m, _ := mailFixture(t)
	uid := f.subscriber("me@example.com", MailDaily)
	f.mailPass()
	f.changeEmail(uid, "moved@example.com")
	f.mailPass()
	if m.tried() != 2 {
		t.Errorf("sent %d mails, want the new address sent the Backup at once", m.tried())
	}
}

func TestAFailedSendStartsNoGapAndAGapOfZeroIsNone(t *testing.T) {
	f, m, _ := mailFixture(t)
	uid := f.member("me@example.com")
	m.hook = func(context.Context, string) error { return sendErr(email.CodeDial) }
	var failed *SendNowFailedError
	for range 2 {
		if _, err := f.sendNow(uid); !errors.As(err, &failed) {
			t.Fatalf("SendNow = %v, want failed, tried at once", err)
		}
	}
	m.hook = nil
	f.useMail(bigEnough, 0)
	for range 2 {
		if _, err := f.sendNow(uid); err != nil {
			t.Errorf("with no gap = %v", err)
		}
		f.changeEmail(uid, "moved@example.com")
	}
}

// An instant further ahead of the clock than the gap is a stepped clock, and the
// one kept in memory is judged as the mark is.
func TestASteppedClockDoesNotLeaveTheRememberedMailRefusingForEver(t *testing.T) {
	f, _, _ := mailFixture(t)
	f.clock.Advance(time.Hour)
	uid := f.member("me@example.com")
	if _, err := f.sendNow(uid); err != nil {
		t.Fatal(err)
	}
	mailedAt := f.clock.Now()
	f.changeEmail(uid, "moved@example.com")
	f.clock.Set(mailedAt.Add(-time.Minute))
	f.wantTooSoon(uid, 600)
	f.clock.Set(mailedAt.Add(-sendGap))
	if _, err := f.sendNow(uid); err != nil {
		t.Errorf("an instant a whole gap ahead = %v, want it to refuse nothing", err)
	}
}

// ---- what changes while the Backup is being encrypted ----

// duringPreparation runs change once, inside the encryption.
func (f *fixture) duringPreparation(change func()) {
	var once sync.Once
	f.svc.mail.encrypt = func(ctx context.Context, dst io.Writer, src io.Reader, passphrase string) error {
		once.Do(change)
		return cheapEncrypt(ctx, dst, src, passphrase)
	}
}

func (f *fixture) deleteMember(uid uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE users SET deleted_at = ?2 WHERE id = ?1`, uid, "2026-12-01T00:00:00.000Z")
}

func TestAPassReadsAgainWhoItMailsOnceTheFileIsReady(t *testing.T) {
	for name, c := range map[string]struct {
		change func(f *fixture, uid uuid.UUID)
		want   []string
	}{
		"a deleted Member gets nothing": {func(f *fixture, uid uuid.UUID) { f.deleteMember(uid) }, nil},
		"a new address is the one mailed": {
			func(f *fixture, uid uuid.UUID) { f.changeEmail(uid, "moved@example.com") },
			[]string{"moved@example.com"},
		},
		"a Member no longer due gets nothing":      {func(f *fixture, uid uuid.UUID) { f.setMail(uid, true, MailOff) }, nil},
		"the file under the old passphrase is not": {func(f *fixture, _ uuid.UUID) { f.setPassphrase(secondPassphrase) }, nil},
		"nor under a passphrase since cleared": {func(f *fixture, _ uuid.UUID) {
			if err := f.offsite().ClearPassphrase(context.Background(), f.hid, false); err != nil {
				f.t.Fatal(err)
			}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, m, e := mailFixture(t)
			uid := f.subscriber("me@example.com", MailDaily)
			f.duringPreparation(func() { c.change(f, uid) })
			f.mailPass()
			if got := m.recipients(); !slices.Equal(got, c.want) {
				t.Errorf("mailed %v, want %v", got, c.want)
			}
			if f.failureOf(uid) != "" {
				t.Errorf("failure = %q, want none", f.failureOf(uid))
			}
			if c.want != nil && f.mailedHash(uid) != e.Name.Hash12 {
				t.Errorf("marks = %+v, want written for the address mailed", f.mail(uid))
			}
		})
	}
}

func TestAPressReadsAgainWhoItMailsOnceTheFileIsReady(t *testing.T) {
	t.Run("a new address is the one mailed", func(t *testing.T) {
		f, m, e := mailFixture(t)
		uid := f.member("me@example.com")
		f.duringPreparation(func() { f.changeEmail(uid, "moved@example.com") })
		if _, err := f.sendNow(uid); err != nil {
			t.Fatal(err)
		}
		if got := m.recipients(); !slices.Equal(got, []string{"moved@example.com"}) || f.mailedHash(uid) != e.Name.Hash12 {
			t.Errorf("mailed %v, marks %+v", got, f.mail(uid))
		}
	})
	t.Run("a deleted Member gets nothing", func(t *testing.T) {
		f, m, _ := mailFixture(t)
		uid := f.member("me@example.com")
		f.duringPreparation(func() { f.deleteMember(uid) })
		if _, err := f.sendNow(uid); err == nil {
			t.Error("want an error")
		}
		if m.tried() != 0 {
			t.Errorf("sent %d mails", m.tried())
		}
	})
	for name, c := range map[string]struct {
		change func(f *fixture)
		is     func(err error) bool
	}{
		"a new passphrase fails the press": {
			func(f *fixture) { f.setPassphrase(secondPassphrase) },
			func(err error) bool {
				var failed *SendNowFailedError
				return errors.As(err, &failed) && failed.Reason == MailBackupNotPrepared
			},
		},
		"a cleared passphrase is the refusal": {
			func(f *fixture) {
				if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
					f.t.Fatal(err)
				}
			},
			func(err error) bool { return errors.Is(err, ErrSendNowNeedsPassphrase) },
		},
		"a settings file gone bad is the refusal": {
			func(f *fixture) { f.breakSettingsFile() },
			func(err error) bool { return errors.Is(err, ErrOffsiteNeedsAttention) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, m, _ := mailFixture(t)
			uid := f.member("me@example.com")
			f.duringPreparation(func() { c.change(f) })
			if _, err := f.sendNow(uid); !c.is(err) {
				t.Errorf("SendNow = %v", err)
			}
			if m.tried() != 0 || f.failureOf(uid) != "" {
				t.Errorf("sent %d mails, failure %q; want neither", m.tried(), f.failureOf(uid))
			}
		})
	}
}

// ---- the cause of a preparation failure is logged ----

func captureLog(t *testing.T) func() string {
	t.Helper()
	var logged bytes.Buffer
	var mu sync.Mutex
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logged.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return logged.String()
	}
}

func TestWhyABackupCouldNotBePreparedIsLogged(t *testing.T) {
	for name, send := range map[string]func(f *fixture, uid uuid.UUID){
		"a scheduled send": func(f *fixture, _ uuid.UUID) { f.mailPass() },
		"a press":          func(f *fixture, uid uuid.UUID) { _, _ = f.sendNow(uid) },
	} {
		t.Run(name, func(t *testing.T) {
			f, _, _ := mailFixture(t)
			uid := f.subscriber("secret.address@example.com", MailDaily)
			logged := captureLog(t)
			f.svc.mail.encrypt = func(context.Context, io.Writer, io.Reader, string) error {
				return errors.New("no space left on device")
			}
			send(f, uid)
			if !strings.Contains(logged(), "no space left on device") {
				t.Errorf("the cause is not in the log: %s", logged())
			}
			for _, secret := range []string{testPassphrase, "secret.address"} {
				if strings.Contains(logged(), secret) {
					t.Errorf("%q is in the log", secret)
				}
			}
		})
	}
}

// ---- a clock that was stepped, and the scheduled windows ----

func TestAMarkFarAheadOfTheClockDoesNotStopScheduledMail(t *testing.T) {
	for mode, window := range map[MailMode]time.Duration{MailDaily: 24 * time.Hour, MailWeekly: 7 * 24 * time.Hour} {
		t.Run(string(mode), func(t *testing.T) {
			f, m, _ := mailFixture(t)
			uid := f.subscriber("me@example.com", mode)
			f.mailPass()
			mailedAt := f.clock.Now()
			f.makeBackups(1)
			markAhead := func(d time.Duration) {
				f.exec(`UPDATE mail_settings SET last_mailed_at = ?2 WHERE user_id = ?1`, uid,
					sqlite.FormatInstant(f.clock.Now().Add(d)))
			}
			markAhead(window - time.Hour)
			f.mailPass()
			if m.tried() != 1 {
				t.Fatalf("mailed with the mark less than a window ahead (mailed at %s)", mailedAt)
			}
			markAhead(window)
			f.mailPass()
			if m.tried() != 2 {
				t.Errorf("sent %d mails: a mark a whole window ahead still blocks", m.tried())
			}
			// And an unchanged Backup is still not sent again.
			markAhead(30 * 24 * time.Hour)
			f.mailPass()
			if m.tried() != 2 {
				t.Errorf("sent %d mails for an unchanged Backup", m.tried())
			}
		})
	}
}

// ---- two Households in one pass ----

type secondHousehold struct {
	id, uid uuid.UUID
	entry   Entry
}

const otherPassphrase = "another household's passphrase"

// withSecondHousehold adds a Household, after the fixture's in the pass's order,
// with a Backup, a passphrase of its own and a Member due.
func (f *fixture) withSecondHousehold() secondHousehold {
	f.t.Helper()
	other := secondHousehold{id: f.tdb.CreateHousehold(f.t, "Other")}
	other.uid = f.tdb.CreateUser(f.t, other.id, "other@example.com", "O")
	f.tdb.CreatePocket(f.t, other.id, "Cash")
	if _, err := f.offsite().SetPassphrase(context.Background(), other.id, otherPassphrase); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.svc.SetMailSettings(context.Background(), other.id, other.uid, MailInput{BackupsByMail: MailDaily}, true); err != nil {
		f.t.Fatal(err)
	}
	other.entry, _ = f.take(other.id)
	if bytes.Compare(f.hid[:], other.id[:]) >= 0 {
		f.t.Fatal("the fixture's Household is not the first in the pass")
	}
	return other
}

func TestTwoHouseholdsAreEachMailedTheirOwnFileUnderTheirOwnPassphrase(t *testing.T) {
	f, m, e := mailFixture(t)
	f.subscriber("me@example.com", MailDaily)
	other := f.withSecondHousehold()
	f.mailPass()
	sent := m.all()
	if len(sent) != 2 {
		t.Fatalf("sent %d mails, want 2", len(sent))
	}
	for _, c := range []struct {
		to, passphrase, wrong string
		entry                 Entry
	}{
		{"me@example.com", testPassphrase, otherPassphrase, e},
		{"other@example.com", otherPassphrase, testPassphrase, other.entry},
	} {
		i := slices.IndexFunc(sent, func(s sentMail) bool { return s.msg.To == c.to })
		if i < 0 {
			t.Fatalf("%s was not mailed", c.to)
		}
		if sent[i].filename != ObjectKey(c.entry.Name, 1) {
			t.Errorf("%s: filename = %s", c.to, sent[i].filename)
		}
		var plain bytes.Buffer
		if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(sent[i].file), c.passphrase, 64<<20); err != nil || !bytes.Equal(plain.Bytes(), f.localBytes(c.entry)) {
			t.Errorf("%s: the file is not their Household's Backup under its passphrase: %v", c.to, err)
		}
		if err := offsite.Decrypt(context.Background(), io.Discard, bytes.NewReader(sent[i].file), c.wrong, 64<<20); err == nil {
			t.Errorf("%s: the other Household's passphrase opens the file", c.to)
		}
	}
}

func TestOneHouseholdsFailureOrPanicDoesNotStopTheNext(t *testing.T) {
	for name, hook := range map[string]func() error{
		"a failure": func() error { return sendErr(email.CodeRcpt) },
		"a panic":   func() error { panic("boom") },
	} {
		t.Run(name, func(t *testing.T) {
			f, m, _ := mailFixture(t)
			f.subscriber("me@example.com", MailDaily)
			other := f.withSecondHousehold()
			m.hook = func(_ context.Context, to string) error {
				if to == "me@example.com" {
					return hook()
				}
				return nil
			}
			f.mailPass()
			if got := m.recipients(); !slices.Equal(got, []string{"other@example.com"}) {
				t.Errorf("mailed %v", got)
			}
			var hash sql.NullString
			if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT last_mailed_hash12 FROM mail_settings WHERE user_id = ?1`, other.uid).Scan(&hash); err != nil || hash.String != other.entry.Name.Hash12 {
				t.Errorf("the second Household's mark = %q (%v)", hash.String, err)
			}
		})
	}
}
