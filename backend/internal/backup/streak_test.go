package backup

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The off-site failure streak and its two Alerts (ADR 0009, *Alerts*, #379).

const (
	subjectFailing   = "Afloat: Backups aren't reaching off-site storage"
	subjectRecovered = "Afloat: Backups are reaching off-site storage again"
	// due is how old a streak must be for its Alert: 24 hours less the tolerance.
	due = 23*time.Hour + 55*time.Minute
)

var errDenied = &offsite.Error{Category: offsite.CategoryAccessDenied}

// streakFixture is a Household with off-site storage that works, one Backup
// already there, a second Member whose switch is off and a mailer.
func streakFixture(t *testing.T) (*fixture, *fakeMailer) {
	t.Helper()
	f := newFixture(t)
	f.makeBackups(1)
	f.saveOffsite(f.goodSave())
	f.runUploader()
	b := f.member("off@example.com")
	m := f.useMail(bigEnough, sendGap)
	f.setMail(b, false, MailOff)
	return f, m
}

// fail makes the destination refuse, and runs the uploader.
func (f *fixture) failingRun() {
	f.t.Helper()
	f.s3.FailList = errDenied
	f.runUploader()
	f.waitAlerts()
}

func (f *fixture) goodRun() {
	f.t.Helper()
	f.s3.FailList = nil
	f.runUploader()
	f.waitAlerts()
}

// restart is the server started again over the same volumes.
func (f *fixture) restart(m *fakeMailer) {
	f.t.Helper()
	f.svc = f.service("test-version")
	f.svc.ConfigureMail(MailConfig{Mailer: m})
}

type savedStreak struct {
	Fingerprint string `json:"fingerprint"`
	Since       string `json:"since"`
	Category    string `json:"category"`
	Alerted     bool   `json:"alerted"`
	RecoveredAt string `json:"recovered_at"`
}

func (f *fixture) streakPath() string { return filepath.Join(f.offsiteDir, streakFileName) }

// saved is the Household's entry in the streak file, nil when it has none.
func (f *fixture) saved() *savedStreak {
	f.t.Helper()
	raw, err := os.ReadFile(f.streakPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var doc struct {
		Households map[string]savedStreak `json:"households"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		f.t.Fatalf("the streak file is not one: %v: %s", err, raw)
	}
	s, ok := doc.Households[f.hid.String()]
	if !ok {
		return nil
	}
	return &s
}

func subjects(m *fakeMailer) []string {
	var out []string
	for _, s := range m.all() {
		out = append(out, s.msg.Subject+" -> "+s.msg.To)
	}
	return out
}

func wantMails(t *testing.T, m *fakeMailer, want ...string) {
	t.Helper()
	if got := subjects(m); !slices.Equal(got, want) {
		t.Errorf("mails = %q, want %q", got, want)
	}
}

const (
	failingToA   = subjectFailing + " -> a@example.com"
	recoveredToA = subjectRecovered + " -> a@example.com"
)

func TestTheAlertGoesOnceAtTwentyFourHoursLessTheTolerance(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	s := f.saved()
	if s == nil || s.Alerted || s.Category != "access_denied" || s.Since != "2026-12-19T03:01:00.123Z" || s.Fingerprint == "" {
		t.Fatalf("saved = %+v", s)
	}
	info, err := os.Stat(f.streakPath())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the streak file is %v (%v), want 0600", info.Mode().Perm(), err)
	}
	raw, _ := os.ReadFile(f.streakPath())
	for _, secret := range []string{testAccessKey, testSecretKey, testPassphrase} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("the streak file holds a secret: %s", raw)
		}
	}

	f.clock.Set(start.Add(due - time.Millisecond))
	f.failingRun()
	wantMails(t, m)

	f.clock.Set(start.Add(due))
	f.failingRun()
	wantMails(t, m, failingToA) // the Member whose switch is off gets none
	wantText(t, m.all()[0].msg, "Since 19 December 2026 at 10:01 WIB", "Reason: access was refused; check the access key and secret key.")
	if !f.saved().Alerted {
		t.Error("the alert is not marked")
	}
	for range 3 {
		f.clock.Advance(time.Hour)
		f.failingRun()
	}
	wantMails(t, m, failingToA)
}

func TestARestartNeitherHidesAStreakNorAlertsTwice(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()

	f.clock.Set(start.Add(10 * time.Hour))
	f.restart(m)
	f.failingRun()
	if got := f.live().Failure; got == nil || !got.Since.Equal(start) {
		t.Fatalf("failure after a restart = %+v, want since %v", got, start)
	}
	wantMails(t, m)

	f.clock.Set(start.Add(due))
	f.failingRun()
	wantMails(t, m, failingToA)

	f.restart(m)
	f.clock.Advance(time.Hour)
	f.failingRun()
	wantMails(t, m, failingToA)

	f.restart(m)
	f.clock.Advance(time.Hour)
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
}

func TestTheBootListingStartsAStreakAndNeverEndsOrMailsOne(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.s3.FailList = errDenied
	f.offsite().ListPass(context.Background())
	f.waitAlerts()
	if s := f.saved(); s == nil || s.Since != "2026-12-19T03:01:00.123Z" {
		t.Fatalf("saved = %+v", s)
	}
	f.clock.Set(start.Add(due))
	f.offsite().ListPass(context.Background())
	f.waitAlerts()
	wantMails(t, m) // mail waits for the instance's minute (M24)
	f.failingRun()
	wantMails(t, m, failingToA)

	f.restart(m)
	f.s3.FailList = nil
	f.offsite().ListPass(context.Background())
	f.waitAlerts()
	if s := f.saved(); s == nil || !s.Alerted || s.RecoveredAt != "" {
		t.Fatalf("a listing ended the streak: %+v", s)
	}
	wantMails(t, m, failingToA)
}

func TestAStreakThatEndsBeforeItsAlertEndsWithNoMail(t *testing.T) {
	f, m := streakFixture(t)
	f.failingRun()
	f.clock.Advance(time.Hour)
	f.goodRun()
	if s := f.saved(); s != nil {
		t.Errorf("saved = %+v, want none", s)
	}
	wantMails(t, m)
}

func TestTheRecoveryMailIsOwedUntilOneSendIsAccepted(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	down := func(context.Context, string) error { return sendErr(email.CodeDial) }
	f.failingRun()

	// SMTP down at the alert: not marked, tried at the next run.
	m.hook = down
	f.clock.Set(start.Add(due))
	f.failingRun()
	if f.saved().Alerted {
		t.Fatal("marked although no send was accepted")
	}
	wantMails(t, m)
	m.hook = nil
	f.clock.Advance(time.Hour)
	f.failingRun()
	wantMails(t, m, failingToA)

	m.hook = down
	f.clock.Advance(time.Hour)
	recoveredAt := f.clock.Now()
	f.goodRun()
	if s := f.saved(); s == nil || s.RecoveredAt != "2026-12-20T04:56:00.123Z" {
		t.Fatalf("saved = %+v, want the recovery still owed from %v", s, recoveredAt)
	}
	f.restart(m)
	m.hook = nil
	f.clock.Advance(3 * time.Hour)
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
	wantText(t, m.all()[1].msg, "again on 20 December 2026 at 11:56 WIB") // the first good run, not the retry
	if f.saved() != nil {
		t.Error("the streak was not cleared")
	}
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
}

// Members were told off-site storage was failing and never that it worked, so a
// failure while that mail is owed is the same run of failures to them: no second
// Alert, and the recovery mail when it does work.
func TestAFailureWhileTheRecoveryIsOwedIsTheSameStreak(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	m.hook = func(context.Context, string) error { return sendErr(email.CodeDial) }
	f.clock.Advance(time.Hour)
	f.goodRun()
	m.hook = nil
	f.clock.Advance(time.Hour)
	again := f.clock.Now()
	f.failingRun()
	if s := f.saved(); s == nil || !s.Alerted || s.RecoveredAt != "" || s.Since != "2026-12-20T04:56:00.123Z" {
		t.Fatalf("saved = %+v, want the mark kept, no recovery owed, and since from now", s)
	}
	f.restart(m)
	f.clock.Set(again.Add(due))
	f.failingRun()
	wantMails(t, m, failingToA)
	f.clock.Advance(time.Hour)
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
	if s := f.saved(); s != nil {
		t.Errorf("saved = %+v, want the streak done with", s)
	}
}

// A failure while the recovery mail is being sent: told that it works, Members
// are owed an Alert again; not told, they are still owed the recovery.
func TestAFailureWhileTheRecoveryIsSending(t *testing.T) {
	for name, accepted := range map[string]bool{"accepted": true, "refused": false} {
		t.Run(name, func(t *testing.T) {
			f, m := streakFixture(t)
			start := f.clock.Now()
			f.failingRun()
			f.clock.Set(start.Add(due))
			f.failingRun()
			failList := f.s3.FailList

			entered, release := make(chan struct{}), make(chan struct{})
			m.mu.Lock()
			m.hook = func(context.Context, string) error {
				close(entered)
				<-release
				if accepted {
					return nil
				}
				return sendErr(email.CodeDial)
			}
			m.mu.Unlock()
			f.s3.FailList = nil
			f.runUploader()
			await(t, "the recovery mail", entered)
			f.clock.Advance(time.Hour)
			again := f.clock.Now()
			f.s3.FailList = failList
			f.runUploader()
			close(release)
			f.waitAlerts()
			m.mu.Lock()
			m.hook = nil
			m.mu.Unlock()

			if s := f.saved(); s == nil || s.Alerted == accepted || s.RecoveredAt != "" {
				t.Fatalf("saved = %+v, want the failure kept and alerted = %v", s, !accepted)
			}
			f.clock.Set(again.Add(due))
			f.failingRun()
			if accepted {
				wantMails(t, m, failingToA, recoveredToA, failingToA)
			} else {
				wantMails(t, m, failingToA)
			}
			f.goodRun()
			if accepted {
				wantMails(t, m, failingToA, recoveredToA, failingToA, recoveredToA)
			} else {
				wantMails(t, m, failingToA, recoveredToA)
			}
		})
	}
}

// A recovery mail claimed but not yet begun is not sent once a run has failed.
func TestARecoveryNoLongerOwedIsNotSent(t *testing.T) {
	s := loadStreaks("")
	id := uuid.New()
	now := time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)
	s.failed(id, "fp", offsite.CategoryCannotConnect, now.Add(-48*time.Hour))
	e, _, _, ok := s.claimFailing(id, now)
	if !ok {
		t.Fatal("the Alert was not due")
	}
	s.failingSent(id, e, true)
	s.succeeded(id, now)
	if e, _, ok = s.claimRecovery(id); !ok || !s.owesRecovery(id, e) {
		t.Fatal("the recovery mail is not owed")
	}
	s.failed(id, "fp", offsite.CategoryCannotConnect, now.Add(time.Hour))
	if s.owesRecovery(id, e) {
		t.Error("the recovery mail is still owed after a failure")
	}
}

func TestWithNobodyToTellTheAlertWaitsAndTheRecoveryIsDone(t *testing.T) {
	f, m := streakFixture(t)
	a := f.userID()
	f.setMail(a, false, MailOff)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	if f.saved().Alerted {
		t.Fatal("marked although nobody has the switch on")
	}
	f.setMail(a, true, MailOff)
	f.clock.Advance(time.Hour)
	f.failingRun()
	wantMails(t, m, failingToA)

	f.setMail(a, false, MailOff)
	f.clock.Advance(time.Hour)
	f.goodRun()
	if s := f.saved(); s != nil {
		t.Errorf("saved = %+v, want the streak done with", s)
	}
	wantMails(t, m, failingToA)
}

func TestAChangeOfDestinationStartsANewSinceAndKeepsTheMark(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()

	in := f.goodSave()
	in.Bucket = "another-bucket"
	f.s3.FailList = nil
	f.saveOffsite(in)
	if f.live().Failure != nil {
		t.Error("the shown failure did not drop with the destination")
	}
	f.clock.Advance(time.Hour)
	changed := f.clock.Now()
	f.failingRun()
	if got := f.live().Failure; got == nil || !got.Since.Equal(changed) {
		t.Fatalf("failure = %+v, want a new since %v", got, changed)
	}
	if s := f.saved(); s == nil || !s.Alerted {
		t.Fatalf("saved = %+v, want the mark kept", s)
	}
	f.clock.Set(changed.Add(due))
	f.failingRun()
	wantMails(t, m, failingToA) // one alert for the streak
	f.clock.Advance(time.Hour)
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
}

func TestARecoveryAfterAChangeOfDestinationIsTold(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	in := f.goodSave()
	in.Bucket = "another-bucket"
	f.s3.FailList = nil
	f.saveOffsite(in)
	f.clock.Advance(time.Hour)
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
}

func TestRemoveEndsTheStreakWithNoMail(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	if s := f.saved(); s != nil {
		t.Errorf("saved = %+v after a Remove", s)
	}
	f.clock.Advance(time.Hour)
	f.s3.FailList = nil
	f.saveOffsite(f.goodSave())
	f.goodRun()
	wantMails(t, m, failingToA)
}

func TestARemoveDuringASendIsNotUndone(t *testing.T) {
	for _, mail := range []string{"the alert", "the recovery"} {
		t.Run(mail, func(t *testing.T) {
			f, m := streakFixture(t)
			start := f.clock.Now()
			f.failingRun()
			f.clock.Set(start.Add(due))
			var entered chan string
			var release chan struct{}
			if mail == "the alert" {
				entered, release = m.hang()
				f.runUploader() // returns while the mail is stuck
			} else {
				f.failingRun()
				entered, release = m.hang()
				f.s3.FailList = nil
				f.runUploader()
			}
			await(t, "the send", entered)
			within(t, "a Remove during a send", func() {
				if err := f.offsite().Remove(f.hid); err != nil {
					t.Error(err)
				}
			})
			close(release)
			f.waitAlerts()
			if s := f.saved(); s != nil {
				t.Errorf("the send put the streak back: %+v", s)
			}
		})
	}
}

func TestARunInFlightAtARemoveStartsNoStreak(t *testing.T) {
	f, _ := streakFixture(t)
	f.change(f.hid)
	f.clock.Advance(time.Minute)
	f.take(f.hid)
	release, wait := f.holdARun()
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	release()
	wait()
	if s := f.saved(); s != nil {
		t.Errorf("saved = %+v after a Remove during a run", s)
	}
}

// The alert goes on a goroutine of its own: a run does not wait for the relay,
// sends it once, and a good run meanwhile still owes the recovery mail.
func TestAStuckAlertHoldsNoRunAndItsRecoveryFollows(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	entered, release := m.hang()
	within(t, "a run with a stuck mailer", func() { f.runUploader() })
	await(t, "the send", entered)
	f.clock.Advance(time.Hour)
	within(t, "a second run", func() { f.runUploader() })
	f.clock.Advance(time.Hour)
	f.s3.FailList = nil
	within(t, "a good run", func() { f.runUploader() })
	within(t, "a settings write during a send", func() {
		in := f.goodSave()
		in.Bucket = "another-bucket"
		f.saveOffsite(in)
	})
	m.mu.Lock()
	m.hook = nil
	m.mu.Unlock()
	close(release)
	f.waitAlerts()
	f.goodRun()
	wantMails(t, m, failingToA, recoveredToA)
}

// The mark is written once one Member's mail is accepted, not when every send has
// ended: a server stopped during the others' neither alerts twice nor forgets
// that a recovery is owed.
func TestARestartDuringTheOtherMembersSendsKeepsTheMark(t *testing.T) {
	f, m := streakFixture(t)
	f.member("z@example.com")
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	entered, release := make(chan struct{}), make(chan struct{})
	m.mu.Lock()
	m.hook = func(_ context.Context, to string) error {
		if to == "z@example.com" {
			close(entered)
			<-release
			return errors.New("the process is gone")
		}
		return nil
	}
	m.mu.Unlock()
	f.runUploader()
	await(t, "the second Member's send", entered)
	if s := f.saved(); s == nil || !s.Alerted {
		t.Errorf("saved = %+v while a later send hangs, want it marked", s)
	}
	old := f.svc

	after := &fakeMailer{}
	f.restart(after)
	f.clock.Advance(time.Hour)
	f.failingRun()
	wantMails(t, after)
	f.goodRun()
	wantMails(t, after, recoveredToA, subjectRecovered+" -> z@example.com")
	close(release)
	<-old.CloseAlerts()
}

// The uploader never takes the database: who to tell is read on the alert's own
// goroutine.
func TestARunWithADueAlertDoesNotWaitForTheDatabase(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	tx, err := f.tdb.Pool.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	within(t, "a run while the one connection is taken", func() { f.runUploader() })
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	f.waitAlerts()
	wantMails(t, m, failingToA)
}

func TestWithMailOffTheStreakIsKeptAndNothingIsMarked(t *testing.T) {
	for name, cfg := range map[string]MailConfig{"off": {}, "noop": {Mailer: email.NewNoopMailer()}} {
		t.Run(name, func(t *testing.T) {
			f, m := streakFixture(t)
			f.svc.ConfigureMail(cfg)
			start := f.clock.Now()
			f.failingRun()
			f.clock.Set(start.Add(due))
			f.failingRun()
			if s := f.saved(); s == nil || s.Alerted {
				t.Fatalf("saved = %+v, want an unmarked streak", s)
			}
			f.svc.ConfigureMail(MailConfig{Mailer: m})
			f.clock.Advance(time.Hour)
			f.failingRun()
			wantMails(t, m, failingToA)
		})
	}
}

func TestADamagedStreakFileIsNoStreakAndIsReplaced(t *testing.T) {
	for name, content := range map[string]string{
		"not JSON":      `{"households": {`,
		"not ours":      `{"households": {"nobody": {"since": "yesterday"}}}`,
		"a bad instant": `{"households": {"0193a1b2-0000-7000-8000-000000000000": {"fingerprint": "x", "since": "soon"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f, m := streakFixture(t)
			if err := os.WriteFile(f.streakPath(), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			f.restart(m)
			f.failingRun()
			if s := f.saved(); s == nil || s.Alerted || s.Since != "2026-12-19T03:01:00.123Z" {
				t.Fatalf("saved = %+v, want a new streak", s)
			}
		})
	}
}

// A volume that cannot take the file still gets each mail once.
func TestAnUnwritableStreakFileStillSendsEachMailOnce(t *testing.T) {
	f, m := streakFixture(t)
	// A directory where the file goes: no rename can replace it.
	if err := os.MkdirAll(filepath.Join(f.streakPath(), "in-the-way"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.restart(m)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	for range 3 {
		f.failingRun()
		f.clock.Advance(time.Hour)
	}
	wantMails(t, m, failingToA)
	for range 3 {
		f.goodRun()
		f.clock.Advance(time.Hour)
	}
	wantMails(t, m, failingToA, recoveredToA)
}

func TestASinceInTheFutureCountsFromNow(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.clock.Set(start.Add(240 * time.Hour))
	f.failingRun()
	f.clock.Set(start)
	f.failingRun()
	if s := f.saved(); s == nil || s.Since != "2026-12-19T03:01:00.123Z" {
		t.Fatalf("saved = %+v, want since pulled back to now", s)
	}
	f.clock.Set(start.Add(due))
	f.failingRun()
	wantMails(t, m, failingToA)
}

func TestAnUnreadableSettingsFileLeavesTheStreakAlone(t *testing.T) {
	f, m := streakFixture(t)
	f.failingRun()
	before := *f.saved()
	good := f.readSettingsFile()
	f.breakSettingsFile()
	f.clock.Advance(time.Hour)
	f.failingRun()
	f.goodRun()
	if s := f.saved(); s == nil || *s != before {
		t.Fatalf("saved = %+v, want it untouched", s)
	}
	if err := os.WriteFile(f.settingsFile(), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	f.failingRun()
	if got := f.live().Failure; got == nil || got.Since.Format("2006-01-02T15:04:05.000Z") != before.Since {
		t.Errorf("failure = %+v, want since %s", got, before.Since)
	}
	wantMails(t, m)
}

func TestEachHouseholdsAlertGoesToItsOwnLiveMembers(t *testing.T) {
	f, m := streakFixture(t)
	gone := f.member("gone@example.com")
	f.exec(`UPDATE users SET deleted_at = ?1 WHERE id = ?2`, testutil.Stamp, gone)
	other := f.tdb.CreateHousehold(t, "Other")
	f.tdb.CreateUser(t, other, "other@example.com", "Other")
	mine := f.hid
	f.hid = other
	f.saveOffsite(f.goodSave())
	f.hid = mine

	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	got := subjects(m)
	slices.Sort(got)
	if want := []string{failingToA, subjectFailing + " -> other@example.com"}; !slices.Equal(got, want) {
		t.Fatalf("mails = %q, want %q", got, want)
	}
	// Ending one Household's streak leaves the other's.
	if err := f.offsite().Remove(other); err != nil {
		t.Fatal(err)
	}
	if f.saved() == nil {
		t.Error("the other Household's Remove took this one's streak")
	}
}

// A settings entry with a passphrase and no destination is what a Remove leaves.
// A streak still beside it (a crash between the two writes) ends with no mail, at
// a full run and not at the boot's listing.
func TestAStreakWithNoDestinationLeftIsDropped(t *testing.T) {
	f, m := streakFixture(t)
	start := f.clock.Now()
	f.failingRun()
	f.clock.Set(start.Add(due))
	f.failingRun()
	left, err := os.ReadFile(f.streakPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.streakPath(), left, 0o600); err != nil {
		t.Fatal(err)
	}
	f.restart(m)
	f.offsite().ListPass(context.Background())
	if f.saved() == nil {
		t.Fatal("the boot listing ended the streak")
	}
	f.goodRun()
	if s := f.saved(); s != nil {
		t.Errorf("saved = %+v, want none", s)
	}
	wantMails(t, m, failingToA)
}

func TestAHalfWrittenStreakFileIsSweptAtTheStart(t *testing.T) {
	f, m := streakFixture(t)
	left := filepath.Join(f.offsiteDir, TempPrefix+"123")
	if err := os.WriteFile(left, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.restart(m)
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the leftover is still there: %v", err)
	}
}
