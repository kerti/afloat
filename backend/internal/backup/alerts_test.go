package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// Alerts by mail (ADR 0009, *Alerts*, #379): the Restore alerts here, the
// off-site ones in streak_test.go. The mailer is the fake of mailsend_test.go.

const (
	subjectDone   = "Afloat: Your Household was restored from a Backup"
	subjectUndone = "Afloat: The last Restore was undone"
)

// waitAlerts waits for every alert in flight.
func (f *fixture) waitAlerts() {
	f.t.Helper()
	within(f.t, "waiting for the alerts in flight", f.svc.alerts.wg.Wait)
}

// household is a second Member (b, whose alerts are off), a deleted one, another
// Household with its own Member, and a mailer.
func (f *fixture) alertHousehold() (b uuid.UUID, m *fakeMailer) {
	f.t.Helper()
	b = f.member("b@example.com")
	gone := f.member("gone@example.com")
	f.exec(`UPDATE users SET deleted_at = ?1 WHERE id = ?2`, testutil.Stamp, gone)
	other := f.tdb.CreateHousehold(f.t, "Other")
	f.tdb.CreateUser(f.t, other, "other@example.com", "Other")
	m = f.useMail(bigEnough, sendGap)
	f.setMail(b, false, MailOff)
	return b, m
}

func (f *fixture) restoreStored(e Entry) {
	f.t.Helper()
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	if _, err := f.restoreFrom(e); err != nil {
		f.t.Fatalf("Restore: %v", err)
	}
	f.waitAlerts()
}

func mailTo(t *testing.T, m *fakeMailer, address string) email.Message {
	t.Helper()
	var found []email.Message
	for _, s := range m.all() {
		if s.msg.To == address {
			found = append(found, s.msg)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d mails to %s, want 1", len(found), address)
	}
	return found[0]
}

func wantText(t *testing.T, msg email.Message, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(msg.Text, w) {
			t.Errorf("the text lacks %q:\n%s", w, msg.Text)
		}
	}
}

func TestARestoreAlertsEveryLiveMemberOfTheHouseholdWhateverTheirSwitch(t *testing.T) {
	f := newFixture(t)
	stored := f.takeStored()
	_, m := f.alertHousehold()
	f.restoreStored(stored)

	if got, want := m.recipients(), []string{"a@example.com", "b@example.com"}; !slices.Equal(got, want) {
		t.Fatalf("told %v, want %v: every live Member, the restorer and the one whose switch is off, and nobody else", got, want)
	}
	for _, to := range []string{"a@example.com", "b@example.com"} {
		msg := mailTo(t, m, to)
		if msg.Subject != subjectDone {
			t.Errorf("subject = %q", msg.Subject)
		}
		wantText(t, msg,
			"Your Household's data in Afloat was replaced with a Backup.",
			"When: 19 December 2026 at 10:01 WIB",
			"By: A",
			"Backup: 19 December 2026 at 10:00 WIB, manual",
			"\"Undo last Restore\" on the Backups page brings back what was there before.",
			"Every Member gets this mail after a Restore, whatever their settings.")
		if len(msg.Attachments) != 0 {
			t.Error("an Alert carries an attachment")
		}
		if strings.Contains(msg.Text+msg.HTML, "http") {
			t.Error("an Alert carries a link")
		}
	}
}

func TestEachMemberReadsTheAlertInTheirOwnLanguageAndZone(t *testing.T) {
	f := newFixture(t)
	stored := f.takeStored()
	b := f.member("b@example.com")
	f.exec(`UPDATE users SET locale = 'id-ID', time_zone = 'Asia/Makassar' WHERE id = ?1`, b)
	m := f.useMail(bigEnough, sendGap)
	f.restoreStored(stored)

	msg := mailTo(t, m, "b@example.com")
	if msg.Subject != "Afloat: Rumah tangga Anda dipulihkan dari cadangan" {
		t.Errorf("subject = %q", msg.Subject)
	}
	wantText(t, msg,
		"Data rumah tangga Anda di Afloat diganti dengan isi sebuah cadangan.",
		"Waktu: 19 Desember 2026 pukul 11.01 WITA",
		"Oleh: A",
		"Cadangan: 19 Desember 2026 pukul 11.00 WITA, manual",
		"Setiap anggota menerima email ini setelah pemulihan, apa pun pengaturannya.")
	if !strings.Contains(msg.HTML, `lang="id-ID"`) {
		t.Error("the HTML is not tagged id-ID")
	}
	wantText(t, mailTo(t, m, "a@example.com"), "When: 19 December 2026 at 10:01 WIB")
}

func TestAnUndoAlertsEveryMemberAndNamesTheBackupFromBeforeTheRestore(t *testing.T) {
	f := newFixture(t)
	stored := f.takeStored()
	_, m := f.alertHousehold()
	f.restoreStored(stored)
	m.forget()
	f.clock.Advance(time.Minute)
	if _, err := f.undo(); err != nil {
		t.Fatalf("UndoRestore: %v", err)
	}
	f.waitAlerts()

	if got, want := m.recipients(), []string{"a@example.com", "b@example.com"}; !slices.Equal(got, want) {
		t.Fatalf("told %v, want %v", got, want)
	}
	msg := mailTo(t, m, "b@example.com")
	if msg.Subject != subjectUndone {
		t.Errorf("subject = %q", msg.Subject)
	}
	wantText(t, msg,
		"Your Household's data in Afloat is back to how it was just before the last Restore.",
		"When: 19 December 2026 at 10:02 WIB",
		"By: A",
		"Backup: 19 December 2026 at 10:01 WIB, from before a Restore",
		"\"Undo last Restore\" on the Backups page takes this back.")
}

// The kind and the date are the stored name's, whether the Backup came from this
// server or from off-site storage, and an upload's are the file's own.
func TestTheAlertNamesWhereTheBackupCameFrom(t *testing.T) {
	ctx := context.Background()
	restore := func(t *testing.T, f *fixture, in Inspected, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("inspect: %v", err)
		}
		if _, err := f.svc.Restore(ctx, f.who(), in.Handle); err != nil {
			t.Fatalf("Restore: %v", err)
		}
		f.waitAlerts()
	}
	t.Run("scheduled", func(t *testing.T) {
		f := newFixture(t)
		e, _ := f.scheduled(f.hid)
		m := f.useMail(bigEnough, sendGap)
		f.clock.Advance(time.Hour)
		in, err := f.svc.InspectStored(ctx, f.who(), e.FileName())
		restore(t, f, in, err)
		wantText(t, mailTo(t, m, "a@example.com"), "Backup: 19 December 2026 at 10:00 WIB, scheduled")
	})
	t.Run("uploaded", func(t *testing.T) {
		f := newFixture(t)
		e := f.takeStored()
		raw := f.localBytes(e)
		m := f.useMail(bigEnough, sendGap)
		f.clock.Advance(48 * time.Hour)
		in, err := f.svc.InspectUpload(ctx, f.who(), bytes.NewReader(raw))
		restore(t, f, in, err)
		wantText(t, mailTo(t, m, "a@example.com"), "Backup: 19 December 2026 at 10:00 WIB, an uploaded file")
	})
	t.Run("off-site", func(t *testing.T) {
		f := newFixture(t)
		e := f.takeStored()
		f.saveOffsite(f.goodSave())
		f.runUploader()
		m := f.useMail(bigEnough, sendGap)
		f.clock.Advance(48 * time.Hour)
		in, err := f.svc.InspectOffsite(ctx, f.who(), e.FileName(), nil)
		restore(t, f, in, err)
		wantText(t, mailTo(t, m, "a@example.com"), "Backup: 19 December 2026 at 10:00 WIB, manual")
	})
	t.Run("id-ID words", func(t *testing.T) {
		for kind, want := range map[alertSource]string{
			alertSource(KindScheduled): "terjadwal", alertSource(KindManual): "manual",
			alertSource(KindPreRestore): "dari sebelum pemulihan", sourceUpload: "berkas yang diunggah",
			sourceServerFile: "berkas di server",
		} {
			msg, err := restoreMail("id-ID", "UTC", restoreEvent{at: testNow, by: "A", takenAt: testNow, from: kind})
			if err != nil {
				t.Fatal(err)
			}
			wantText(t, msg, "Cadangan: 19 Desember 2026 pukul 03.00 UTC, "+want)
		}
	})
}

func TestAHostileDisplayNameReachesNoSubjectAndBreaksNoLine(t *testing.T) {
	const hostile = "Eve\r\nBcc: x@example.com\n\u202e\u2066<a href=\"https://evil.example\">click</a>\u200f\u061c\t\x1b"
	const plain = "EveBcc: x@example.com<a href=\"https://evil.example\">click</a>"
	f := newFixture(t)
	f.exec(`UPDATE users SET user_display_name = ?1 WHERE id = ?2`, hostile, f.userID())
	stored := f.takeStored()
	m := f.useMail(bigEnough, sendGap)
	f.restoreStored(stored)

	msg := mailTo(t, m, "a@example.com")
	if msg.Subject != subjectDone {
		t.Errorf("subject = %q: nothing a Member typed goes into a header", msg.Subject)
	}
	wantText(t, msg, "\n\nBy: "+plain+"\n\n")
	for _, r := range msg.Text + msg.HTML {
		if (r < 0x20 && r != '\n') || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200f || r == 0x061c {
			t.Errorf("the body holds %U", r)
		}
	}
	if strings.Contains(msg.HTML, "<a href") || !strings.Contains(msg.HTML, "&lt;a href") {
		t.Errorf("the name is not escaped:\n%s", msg.HTML)
	}
}

func TestARefusedRestoreAlertsNobody(t *testing.T) {
	ctx := context.Background()
	for name, run := range map[string]func(t *testing.T, f *fixture, e Entry) error{
		"a handle that is gone": func(_ *testing.T, f *fixture, _ Entry) error {
			_, err := f.svc.Restore(ctx, f.who(), "no-such-handle")
			return err
		},
		"a write in the gap": func(_ *testing.T, f *fixture, e Entry) error {
			f.svc.afterPreRestore = func() { f.change(f.hid) }
			_, err := f.restoreFrom(e)
			return err
		},
		"a commit that fails": func(t *testing.T, f *fixture, e Entry) error {
			in, err := f.svc.InspectStored(ctx, f.who(), e.FileName())
			if err != nil {
				t.Fatal(err)
			}
			f.svc.tx = expiringBeginner{f.svc.tx}
			reqCtx, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel()
			_, err = f.svc.Restore(reqCtx, f.who(), in.Handle)
			return err
		},
		"an undo that is not offered": func(_ *testing.T, f *fixture, e Entry) error {
			_, err := f.svc.UndoRestore(ctx, f.who(), e.FileName())
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			stored := f.takeStored()
			m := f.useMail(bigEnough, sendGap)
			f.change(f.hid)
			f.clock.Advance(time.Minute)
			if err := run(t, f, stored); err == nil {
				t.Fatal("it was not refused")
			}
			f.waitAlerts()
			if n := m.tried(); n != 0 {
				t.Errorf("%d mails were tried for a Restore that changed nothing", n)
			}
		})
	}
}

func TestARestoreDoesNotWaitForAStuckMailer(t *testing.T) {
	f := newFixture(t)
	stored := f.takeStored()
	m := f.useMail(bigEnough, sendGap)
	entered, release := m.hang()
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	ctx, cancel := context.WithCancel(context.Background())
	within(t, "a Restore with a stuck mailer", func() {
		in, err := f.svc.InspectStored(ctx, f.who(), stored.FileName())
		if err != nil {
			t.Error(err)
			return
		}
		if _, err := f.svc.Restore(ctx, f.who(), in.Handle); err != nil {
			t.Error(err)
		}
	})
	cancel() // the request is over: the alert is not its
	await(t, "the alert to be tried", entered)

	// Shutdown waits for it, and starts no other.
	done := f.svc.CloseAlerts()
	select {
	case <-done:
		t.Fatal("shutdown did not wait for the alert in flight")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	await(t, "the alerts to drain", done)
	if n := len(m.all()); n != 1 {
		t.Errorf("%d mails went, want the 1 that was in flight", n)
	}
	f.svc.alertRestore(f.hid, restoreEvent{at: testNow, takenAt: testNow, from: sourceUpload})
	f.waitAlerts()
	if n := len(m.all()); n != 1 {
		t.Errorf("an alert was started after shutdown had begun (%d mails)", n)
	}
}

func TestWithMailOffOrTheNoopMailerARestoreAlertsNobody(t *testing.T) {
	for name, cfg := range map[string]MailConfig{
		"off":  {},
		"noop": {Mailer: email.NewNoopMailer()},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			stored := f.takeStored()
			f.svc.ConfigureMail(cfg)
			f.restoreStored(stored)
			if f.svc.alertMailer() != nil {
				t.Error("an Alert has a mailer while mail is off")
			}
		})
	}
}

func TestAFailedAlertIsLoggedByItsCodeAndNothingElse(t *testing.T) {
	var logs bytes.Buffer
	var mu sync.Mutex
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newFixture(t)
	f.exec(`UPDATE users SET user_display_name = 'Zanzibar' WHERE id = ?1`, f.userID())
	stored := f.takeStored()
	f.member("b@example.com")
	m := f.useMail(bigEnough, sendGap)
	m.hook = func(_ context.Context, to string) error {
		if to == "a@example.com" {
			return errors.Join(sendErr(email.CodeRcpt), errors.New("550 a@example.com is unknown here"))
		}
		return nil
	}
	f.restoreStored(stored)

	if got := m.recipients(); !slices.Equal(got, []string{"b@example.com"}) {
		t.Errorf("told %v: one failed send must not stop the rest", got)
	}
	out := logs.String()
	if !strings.Contains(out, "code=rcpt") {
		t.Errorf("the failure is not logged by its code:\n%s", out)
	}
	for _, secret := range []string{"example.com", "Zanzibar", "is unknown here"} {
		if strings.Contains(out, secret) {
			t.Errorf("the log holds %q:\n%s", secret, out)
		}
	}
}

// The ten categories' words are the screen's own, copied: this holds the copy to
// its source.
func TestTheOffsiteMailsSayEveryCategoryAsTheScreenDoes(t *testing.T) {
	all := []offsite.Category{
		offsite.CategoryCannotConnect, offsite.CategoryAddressRefused, offsite.CategoryUseHTTPS,
		offsite.CategoryAccessDenied, offsite.CategoryBucketMissing, offsite.CategoryWrongRegion,
		offsite.CategoryClockSkew, offsite.CategoryNotFound, offsite.CategoryBadPassphrase, offsite.CategoryOther,
	}
	for locale, line := range map[string]string{"en-GB": "Reason: %s.", "id-ID": "Penyebab: %s."} {
		raw, err := os.ReadFile("../../../frontend/src/locales/" + locale + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var screen struct {
			Offsite struct {
				Category map[string]string `json:"category"`
			} `json:"offsite"`
		}
		if err := json.Unmarshal(raw, &screen); err != nil {
			t.Fatal(err)
		}
		if len(screen.Offsite.Category) != len(all) {
			t.Fatalf("%s: the screen has %d categories, want %d", locale, len(screen.Offsite.Category), len(all))
		}
		for _, category := range all {
			msg, err := offsiteFailingMail(locale, "UTC", testNow, category)
			if err != nil {
				t.Fatal(err)
			}
			words := screen.Offsite.Category[string(category)]
			if words == "" {
				t.Fatalf("%s: the screen has no words for %s", locale, category)
			}
			wantText(t, msg, strings.Replace(line, "%s", words, 1))
		}
	}
}

func TestTheOffsiteMailsTextInBothLanguages(t *testing.T) {
	failing, err := offsiteFailingMail("en-GB", "UTC", testNow, offsite.CategoryAccessDenied)
	if err != nil {
		t.Fatal(err)
	}
	if failing.Subject != "Afloat: Backups aren't reaching off-site storage" {
		t.Errorf("subject = %q", failing.Subject)
	}
	wantText(t, failing,
		"Since 19 December 2026 at 03:00 UTC, Afloat hasn't been able to send your Household's Backups to off-site storage.",
		"Backups on the server itself aren't affected. You can check the off-site settings on the Backups page.",
		"Afloat sends this once, and mails you again when it works.",
		"You get this because Backup alerts are on for you. You can change that in Settings, under Mail.")

	back, err := offsiteRecoveredMail("en-GB", "Asia/Jakarta", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if back.Subject != "Afloat: Backups are reaching off-site storage again" {
		t.Errorf("subject = %q", back.Subject)
	}
	wantText(t, back,
		"Your Household's Backups reached off-site storage again on 19 December 2026 at 10:00 WIB. There is nothing you need to do.",
		"You get this because Backup alerts are on for you.")

	failing, err = offsiteFailingMail("id-ID", "Asia/Jakarta", testNow, offsite.CategoryAccessDenied)
	if err != nil {
		t.Fatal(err)
	}
	if failing.Subject != "Afloat: Cadangan tidak sampai ke penyimpanan di luar server" {
		t.Errorf("subject = %q", failing.Subject)
	}
	wantText(t, failing,
		"Sejak 19 Desember 2026 pukul 10.00 WIB, Afloat tidak bisa mengirim cadangan rumah tangga Anda ke penyimpanan di luar server.",
		"Cadangan di server ini tidak terpengaruh. Anda bisa memeriksa pengaturan penyimpanan di luar server di halaman Cadangan.",
		"Afloat mengirim email ini satu kali, dan mengabari Anda lagi saat sudah berhasil.",
		"Anda menerima email ini karena peringatan cadangan menyala untuk Anda. Anda bisa mengubahnya di Pengaturan, bagian Email.")

	// "other" may be this server's own trouble, so nothing is promised of it.
	for locale, promise := range map[string]string{"en-GB": "aren't affected", "id-ID": "tidak terpengaruh"} {
		other, err := offsiteFailingMail(locale, "UTC", testNow, offsite.CategoryOther)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(other.Text, promise) {
			t.Errorf("%s: the mail promises the server's Backups are fine:\n%s", locale, other.Text)
		}
	}

	back, err = offsiteRecoveredMail("id-ID", "Asia/Jakarta", testNow)
	if err != nil {
		t.Fatal(err)
	}
	if back.Subject != "Afloat: Cadangan sampai lagi ke penyimpanan di luar server" {
		t.Errorf("subject = %q", back.Subject)
	}
	wantText(t, back, "Cadangan rumah tangga Anda sampai lagi ke penyimpanan di luar server pada 19 Desember 2026 pukul 10.00 WIB. Tidak ada yang perlu Anda lakukan.")

	// A locale the catalogs lack is en-GB.
	fallback, err := offsiteRecoveredMail("fr-FR", "Not/AZone", testNow)
	if err != nil {
		t.Fatal(err)
	}
	wantText(t, fallback, "again on 19 December 2026 at 03:00 UTC.")
}

// An Alert waits out another Household's Restore, which can hold the one
// connection for all of RestoreDeadline: it is not tried again (#402).
func TestTheAlertsReadOutlastsARestore(t *testing.T) {
	if alertReadBound <= RestoreDeadline {
		t.Errorf("alertReadBound = %v, want more than RestoreDeadline, %v", alertReadBound, RestoreDeadline)
	}
}
