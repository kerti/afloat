package backup

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
)

// A Member's mail settings and marks (ADR 0009, #378; rulings L1 to L5 on #378).
// They live in a table of their own and are never in a Backup, so a write to
// them must never move the Household's change hash.

const (
	markHash = "0123456789ab"
	markAt   = "2026-12-20T01:02:03.456Z"
	markFail = "2026-12-21T04:05:06.789Z"
)

// member adds a User to the fixture's Household.
func (f *fixture) member(email string) uuid.UUID {
	f.t.Helper()
	return f.tdb.CreateUser(f.t, f.hid, email, "M")
}

func (f *fixture) mail(uid uuid.UUID) MailSettings {
	f.t.Helper()
	got, err := f.svc.MailSettings(context.Background(), f.hid, uid)
	if err != nil {
		f.t.Fatalf("MailSettings: %v", err)
	}
	return got
}

// setMail is the settings write of a caller whose password has been checked.
func (f *fixture) setMail(uid uuid.UUID, alerts bool, mode MailMode) MailSettings {
	f.t.Helper()
	got, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupAlerts: alerts, BackupsByMail: mode}, true)
	if err != nil {
		f.t.Fatalf("SetMailSettings(%v, %s): %v", alerts, mode, err)
	}
	return got
}

// putMarks writes the marks the way #380's send will, around the code under
// test: the columns exist now and the queries that move them come with the send.
func (f *fixture) putMarks(uid uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE mail_settings SET last_mailed_hash12 = ?1, last_mailed_at = ?2, last_failure_code = 'dial', last_failure_at = ?3 WHERE user_id = ?4`,
		markHash, markAt, markFail, uid)
}

type marks struct {
	hash12, mailedAt, failureCode, failureAt sql.NullString
}

func (f *fixture) marksOf(uid uuid.UUID) marks {
	f.t.Helper()
	var m marks
	err := f.tdb.DB.QueryRowContext(context.Background(),
		`SELECT last_mailed_hash12, last_mailed_at, last_failure_code, last_failure_at FROM mail_settings WHERE user_id = ?1`, uid).
		Scan(&m.hash12, &m.mailedAt, &m.failureCode, &m.failureAt)
	if err != nil {
		f.t.Fatalf("read the marks of %s: %v", uid, err)
	}
	return m
}

func (m marks) lastMailedCleared() bool { return !m.hash12.Valid && !m.mailedAt.Valid }
func (m marks) lastMailedKept() bool {
	return m.hash12.String == markHash && m.mailedAt.String == markAt
}
func (m marks) failureKept() bool {
	return m.failureCode.String == "dial" && m.failureAt.String == markFail
}

func (f *fixture) changeHash(hid uuid.UUID) string {
	f.t.Helper()
	rows, err := ReadRows(context.Background(), f.svc.tx, hid)
	if err != nil {
		f.t.Fatal(err)
	}
	sections, err := rows.Sections()
	if err != nil {
		f.t.Fatal(err)
	}
	hash, err := sections.ChangeHash()
	if err != nil {
		f.t.Fatal(err)
	}
	return hash
}

// ---- the defaults: a User with no row ----

func TestAMemberWithNoRowHasTheDefaultsAndNothingIsWrittenByReadingThem(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	want := MailSettings{BackupAlerts: true, BackupsByMail: MailOff}
	if got := f.mail(uid); got != want {
		t.Errorf("defaults = %+v, want %+v", got, want)
	}
	var n int
	if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM mail_settings`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows after a read = %d (%v), want 0: nothing is backfilled and a read writes nothing", n, err)
	}
}

func TestTheFirstWriteMakesTheRowAndALaterOneUpdatesItInPlace(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	if got := f.setMail(uid, false, MailOff); got != (MailSettings{BackupAlerts: false, BackupsByMail: MailOff}) {
		t.Errorf("after turning alerts off = %+v", got)
	}
	f.setPassphrase(testPassphrase)
	if got := f.setMail(uid, false, MailDaily); got.BackupsByMail != MailDaily || got.BackupAlerts {
		t.Errorf("after turning daily on = %+v", got)
	}
	var n int
	if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM mail_settings`).Scan(&n); err != nil || n != 1 {
		t.Errorf("rows = %d (%v), want 1: a row is updated in place", n, err)
	}
}

func TestAWriteLeavesTheMarksAlone(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(uid, true, MailDaily)
	f.putMarks(uid)
	got := f.setMail(uid, false, MailWeekly)
	if !f.marksOf(uid).lastMailedKept() || !f.marksOf(uid).failureKept() {
		t.Errorf("a settings write moved a mark: %+v", f.marksOf(uid))
	}
	if got.LastMailedAt.IsZero() || got.LastFailure == nil || got.LastFailure.Code != "dial" {
		t.Errorf("the answer lost the marks: %+v", got)
	}
}

func TestTheMarksReadBackAsTheInstantAndTheFailure(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	f.setMail(uid, true, MailOff)
	f.putMarks(uid)
	got := f.mail(uid)
	wantAt, _ := time.Parse("2006-01-02T15:04:05.000Z", markAt)
	wantFail, _ := time.Parse("2006-01-02T15:04:05.000Z", markFail)
	if !got.LastMailedAt.Equal(wantAt) || got.LastFailure == nil || !got.LastFailure.At.Equal(wantFail) || got.LastFailure.Code != "dial" {
		t.Errorf("marks = %+v", got)
	}
}

// ---- L1 to L3: when the password is needed, and the passphrase ----

func TestThePasswordIsNeededOnlyWhenBackupsByMailGoesFromOffToOn(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	f.setPassphrase(testPassphrase)
	needs := func(to MailMode) bool {
		t.Helper()
		got, err := f.svc.MailNeedsPassword(context.Background(), f.hid, uid, to)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	// From off (a User with no row is off).
	for to, want := range map[MailMode]bool{MailOff: false, MailDaily: true, MailWeekly: true} {
		if got := needs(to); got != want {
			t.Errorf("off to %s: needs the password = %v, want %v", to, got, want)
		}
	}
	f.setMail(uid, true, MailDaily)
	// L2: daily and weekly, and off, need none.
	for to, want := range map[MailMode]bool{MailOff: false, MailDaily: false, MailWeekly: false} {
		if got := needs(to); got != want {
			t.Errorf("daily to %s: needs the password = %v, want %v", to, got, want)
		}
	}
}

func TestAnUnverifiedTurnOnIsRefusedAndWritesNothingButOtherChangesNeedNoPassword(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	f.setPassphrase(testPassphrase)
	_, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupAlerts: true, BackupsByMail: MailDaily}, false)
	if !errors.Is(err, ErrMailPasswordRequired) {
		t.Fatalf("err = %v, want ErrMailPasswordRequired", err)
	}
	if got := f.mail(uid); got.BackupsByMail != MailOff {
		t.Errorf("a refused turn-on wrote %+v", got)
	}
	// The alerts switch, and off to off, need none.
	if _, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupAlerts: false, BackupsByMail: MailOff}, false); err != nil {
		t.Errorf("the alerts switch: %v", err)
	}
	f.setMail(uid, true, MailDaily)
	for _, mode := range []MailMode{MailWeekly, MailDaily, MailOff} {
		if _, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupAlerts: true, BackupsByMail: mode}, false); err != nil {
			t.Errorf("to %s from on: %v", mode, err)
		}
	}
}

func TestTurningOnWithNoBackupPassphraseIsRefusedAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	for _, mode := range []MailMode{MailDaily, MailWeekly} {
		_, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupAlerts: false, BackupsByMail: mode}, true)
		if !errors.Is(err, ErrBackupsByMailNeedsPassphrase) {
			t.Errorf("%s: err = %v, want ErrBackupsByMailNeedsPassphrase", mode, err)
		}
	}
	var n int
	if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM mail_settings`).Scan(&n); err != nil || n != 0 {
		t.Errorf("rows = %d (%v): a refused turn-on, alerts change included, wrote", n, err)
	}
	// After a clear the entry holds only N: still none.
	f.setPassphrase(testPassphrase)
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupsByMail: MailDaily}, true); !errors.Is(err, ErrBackupsByMailNeedsPassphrase) {
		t.Errorf("after a clear: err = %v, want ErrBackupsByMailNeedsPassphrase", err)
	}
	// Turning off, and the alerts switch, never need one.
	if _, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupAlerts: false, BackupsByMail: MailOff}, false); err != nil {
		t.Errorf("turning off with no passphrase: %v", err)
	}
}

func TestTurningOnWithAnUnreadableSettingsFileIsTheFilesRefusal(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	f.breakSettingsFile()
	_, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupsByMail: MailDaily}, true)
	if !errors.Is(err, ErrOffsiteNeedsAttention) || errors.Is(err, ErrBackupsByMailNeedsPassphrase) {
		t.Errorf("err = %v, want the file's refusal and not the passphrase's", err)
	}
	// Turning it off never reads the file.
	if _, err := f.svc.SetMailSettings(context.Background(), f.hid, uid, MailInput{BackupsByMail: MailOff}, false); err != nil {
		t.Errorf("turning off with an unreadable file: %v", err)
	}
}

// ---- tenancy ----

func TestAMembersSettingsAreNeverReadOrWrittenThroughAnotherHousehold(t *testing.T) {
	f := newFixture(t)
	mine := f.member("m@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(mine, false, MailDaily)
	f.putMarks(mine)

	other := f.tdb.CreateHousehold(t, "Other")
	theirs := f.tdb.CreateUser(t, other, "o@example.com", "O")

	ctx := context.Background()
	// Read: my id under their Household finds no row, and so the defaults.
	if got, err := f.svc.MailSettings(ctx, other, mine); err != nil || got != (MailSettings{BackupAlerts: true, BackupsByMail: MailOff}) {
		t.Errorf("my id under their Household = %+v, %v; want the defaults", got, err)
	}
	// Write: the pair is not one the schema allows, and my row stays as it was.
	if _, err := f.svc.SetMailSettings(ctx, other, mine, MailInput{BackupAlerts: true, BackupsByMail: MailOff}, true); err == nil {
		t.Error("a write for my id under their Household succeeded")
	}
	// The statement itself filters household_id: a row that exists is not rewritten.
	if _, err := f.tdb.Queries.UpsertMailSettings(ctx, db.UpsertMailSettingsParams{
		UserID: mine, HouseholdID: other, BackupAlerts: true, BackupsByMail: "off",
	}); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("upsert of my row under their Household: err = %v, want sql.ErrNoRows", err)
	}
	if got := f.mail(mine); got.BackupAlerts || got.BackupsByMail != MailDaily || !f.marksOf(mine).lastMailedKept() {
		t.Errorf("my settings changed: %+v", got)
	}

	// Their settings and marks are theirs: my Household's clear and count do not see them.
	if err := f.tdb.Queries.ClearMailMarksForUser(ctx, db.ClearMailMarksForUserParams{UserID: mine, HouseholdID: other}); err != nil {
		t.Fatal(err)
	}
	if !f.marksOf(mine).lastMailedKept() || !f.marksOf(mine).failureKept() {
		t.Error("a per-User clear under another Household cleared my marks")
	}
	if err := f.tdb.Queries.ClearMailedMarksForHousehold(ctx, other); err != nil {
		t.Fatal(err)
	}
	if !f.marksOf(mine).lastMailedKept() {
		t.Error("a Household-wide clear for another Household cleared my marks")
	}
	_ = theirs
	if n, err := f.tdb.Queries.CountMembersWithBackupsByMail(ctx, other); err != nil || n != 0 {
		t.Errorf("their Household counts %d (%v) Members with mail on, want 0", n, err)
	}
	if n, err := f.tdb.Queries.CountMembersWithBackupsByMail(ctx, f.hid); err != nil || n != 1 {
		t.Errorf("my Household counts %d (%v), want 1", n, err)
	}
}

// ---- M1: a write never touches users, so never the change hash ----

func TestNoWriteToMailSettingsOrMarksMovesTheChangeHashOrTheUsersRow(t *testing.T) {
	f := newFixture(t)
	uid := f.member("m@example.com")
	ctx := context.Background()
	usersRow := func() string {
		var s string
		if err := f.tdb.DB.QueryRowContext(ctx, `SELECT updated_at || '/' || email FROM users WHERE id = ?1`, uid).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	hash, row := f.changeHash(f.hid), usersRow()
	same := func(what string) {
		t.Helper()
		if got := f.changeHash(f.hid); got != hash {
			t.Errorf("%s moved the change hash: %s -> %s", what, hash, got)
		}
		if got := usersRow(); got != row {
			t.Errorf("%s moved the User's row: %s -> %s", what, row, got)
		}
	}

	f.setPassphrase(testPassphrase) // the file, not the database
	same("setting the passphrase")
	f.setMail(uid, false, MailOff)
	same("the first settings write")
	f.setMail(uid, true, MailWeekly)
	same("turning on")
	f.putMarks(uid)
	same("a mark write")
	if err := f.tdb.Queries.ClearMailMarksForUser(ctx, db.ClearMailMarksForUserParams{UserID: uid, HouseholdID: f.hid}); err != nil {
		t.Fatal(err)
	}
	same("clearing a Member's marks (L5)")
	f.putMarks(uid)
	f.setPassphrase(secondPassphrase)
	same("a passphrase change clearing every Member's marks (M16)")
	if !f.marksOf(uid).lastMailedCleared() {
		t.Error("the passphrase change did not clear the marks")
	}
	f.setMail(uid, true, MailOff)
	same("turning off")
}

// ---- L5: the per-User clear ----

func TestClearingAMembersMarksClearsAllFourAndOnlyThatMembers(t *testing.T) {
	f := newFixture(t)
	a, b := f.member("a2@example.com"), f.member("b2@example.com")
	f.setMail(a, true, MailOff)
	f.setMail(b, true, MailOff)
	f.putMarks(a)
	f.putMarks(b)
	if err := f.tdb.Queries.ClearMailMarksForUser(context.Background(), db.ClearMailMarksForUserParams{UserID: a, HouseholdID: f.hid}); err != nil {
		t.Fatal(err)
	}
	if m := f.marksOf(a); !m.lastMailedCleared() || m.failureCode.Valid || m.failureAt.Valid {
		t.Errorf("A's marks = %+v, want all four cleared", m)
	}
	if m := f.marksOf(b); !m.lastMailedKept() || !m.failureKept() {
		t.Errorf("B's marks = %+v, want untouched", m)
	}
	// A Member with no row has nothing to clear, and clearing makes no row.
	c := f.member("c2@example.com")
	if err := f.tdb.Queries.ClearMailMarksForUser(context.Background(), db.ClearMailMarksForUserParams{UserID: c, HouseholdID: f.hid}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.tdb.DB.QueryRowContext(context.Background(), `SELECT count(*) FROM mail_settings WHERE user_id = ?1`, c).Scan(&n); err != nil || n != 0 {
		t.Errorf("a clear made %d row(s) for a Member with none (%v)", n, err)
	}
}

// ---- M16: a different passphrase clears every Member's last-mailed marks ----

func TestADifferentPassphraseClearsBothLastMailedMarksOfEveryMemberAndKeepsTheFailure(t *testing.T) {
	f := newFixture(t)
	a, b := f.member("a2@example.com"), f.member("b2@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(a, true, MailDaily)
	f.setMail(b, true, MailWeekly)
	f.putMarks(a)
	f.putMarks(b)

	other := f.tdb.CreateHousehold(t, "Other")
	theirs := f.tdb.CreateUser(t, other, "o@example.com", "O")
	f.exec(`INSERT INTO mail_settings (user_id, household_id, last_mailed_hash12, last_mailed_at) VALUES (?1, ?2, ?3, ?4)`, theirs, other, markHash, markAt)

	f.setPassphrase(secondPassphrase)

	for name, uid := range map[string]uuid.UUID{"A": a, "B": b} {
		if m := f.marksOf(uid); !m.lastMailedCleared() || !m.failureKept() {
			t.Errorf("%s: marks = %+v, want both last-mailed marks cleared and the failure kept", name, m)
		}
	}
	if !f.marksOf(theirs).lastMailedKept() {
		t.Error("another Household's marks were cleared")
	}
}

func TestSettingAPassphraseAfterAClearIsAChangeAndClearsTheMarks(t *testing.T) {
	f := newFixture(t)
	a := f.member("a2@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(a, true, MailOff)
	f.putMarks(a)
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Fatal(err)
	}
	if !f.marksOf(a).lastMailedKept() {
		t.Fatal("clearing the passphrase touched the marks: only a change does")
	}
	f.setPassphrase(testPassphrase)
	if !f.marksOf(a).lastMailedCleared() {
		t.Error("a passphrase set after a clear left the marks")
	}
}

func TestTheSamePassphraseARefusedShapeAndAnUnreadableFileClearNothing(t *testing.T) {
	f := newFixture(t)
	a := f.member("a2@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(a, true, MailDaily)
	f.putMarks(a)

	f.setPassphrase(testPassphrase)
	if _, err := f.offsite().SetPassphrase(context.Background(), f.hid, "short"); err == nil {
		t.Fatal("a short passphrase was accepted")
	}
	if !f.marksOf(a).lastMailedKept() {
		t.Error("the same passphrase, or a refused one, cleared the marks")
	}
	f.breakSettingsFile()
	if _, err := f.offsite().SetPassphrase(context.Background(), f.hid, secondPassphrase); !errors.Is(err, ErrOffsiteNeedsAttention) {
		t.Fatalf("err = %v, want ErrOffsiteNeedsAttention", err)
	}
	if !f.marksOf(a).lastMailedKept() {
		t.Error("an unreadable settings file cleared the marks")
	}
}

// failingClear fails the Household-wide clear, as a database that cannot be
// written would.
type failingClear struct{ db.Querier }

func (failingClear) ClearMailedMarksForHousehold(context.Context, uuid.UUID) error {
	return errors.New("the database is down")
}

// The passphrase is in a file and the marks are in the database, so the two
// cannot be one act. The marks are cleared first: if that fails the passphrase
// is unchanged and the caller can try again (the same value later is still a
// change), and if the file write fails after it the marks are cleared against a
// passphrase that did not change, which costs one more mail under the old one
// and mails nothing wrong.
func TestIfClearingTheMarksFailsThePassphraseIsNotChanged(t *testing.T) {
	f := newFixture(t)
	f.setPassphrase(testPassphrase)
	before := f.readSettingsFile()
	svc := NewService(Deps{
		Querier: failingClear{f.tdb.Queries}, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now,
		OffsiteDir: f.offsiteDir, OffsiteDial: f.s3.Dial,
	})
	if _, err := svc.Offsite().SetPassphrase(context.Background(), f.hid, secondPassphrase); err == nil {
		t.Fatal("the change succeeded though the marks could not be cleared")
	}
	if f.readSettingsFile() != before {
		t.Error("the passphrase changed though the marks could not be cleared")
	}
	// Trying again with a working database is still a change.
	if st := f.setPassphrase(secondPassphrase); st.KeyGeneration != 2 {
		t.Errorf("the retry gave %+v, want generation 2", st)
	}
}

// ---- M17: the clear is refused while a Member has Backups by mail on ----

func TestClearingIsRefusedWhileAnyLiveMemberHasBackupsByMailOn(t *testing.T) {
	f := newFixture(t)
	a := f.member("a2@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(a, true, MailWeekly)
	before := f.readSettingsFile()

	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); !errors.Is(err, ErrPassphraseUsedByMail) {
		t.Fatalf("err = %v, want ErrPassphraseUsedByMail", err)
	}
	if f.readSettingsFile() != before {
		t.Error("a refused clear changed the file")
	}
	// A Member who turned it off no longer blocks it.
	f.setMail(a, true, MailOff)
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Errorf("clear with mail off: %v", err)
	}
}

func TestADeletedMemberOrAnotherHouseholdsMemberDoesNotBlockTheClear(t *testing.T) {
	f := newFixture(t)
	gone := f.member("gone@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(gone, true, MailDaily)
	f.exec(`UPDATE users SET deleted_at = ?1 WHERE id = ?2`, "2026-12-01T00:00:00.000Z", gone)

	other := f.tdb.CreateHousehold(t, "Other")
	theirs := f.tdb.CreateUser(t, other, "o@example.com", "O")
	f.exec(`INSERT INTO mail_settings (user_id, household_id, backups_by_mail) VALUES (?1, ?2, 'daily')`, theirs, other)

	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); err != nil {
		t.Errorf("clear: %v", err)
	}
}

// R3's order: the file, off-site storage, nothing to clear, then mail.
func TestTheMailRefusalComesAfterTheFileTheOffsiteRefusalAndNothingToClear(t *testing.T) {
	f := newFixture(t)
	a := f.member("a2@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(a, true, MailDaily)

	f.saveOffsite(f.goodSave())
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); !errors.Is(err, ErrPassphraseUsedByOffsite) {
		t.Errorf("with both: err = %v, want the off-site refusal first", err)
	}
	if err := f.offsite().Remove(f.hid); err != nil {
		t.Fatal(err)
	}
	f.breakSettingsFile()
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); !errors.Is(err, ErrOffsiteNeedsAttention) {
		t.Errorf("an unreadable file: err = %v, want the file's refusal first", err)
	}

	// Nothing to clear is a nil, whatever a stray row says.
	g := newFixture(t)
	m := g.member("m2@example.com")
	g.exec(`INSERT INTO mail_settings (user_id, household_id, backups_by_mail) VALUES (?1, ?2, 'daily')`, m, g.hid)
	if err := g.offsite().ClearPassphrase(context.Background(), g.hid, true); err != nil {
		t.Errorf("nothing to clear: err = %v, want nil", err)
	}
}

// Ruled 25 Dec 2026 on #378: with the instance sending no mail, a Member left on
// Backups by mail (who can no longer reach the setting to turn it off) does not
// block a clear of the passphrase; with mail on the same Member does.
func TestBackupsByMailBlocksTheClearOnlyWhileTheInstanceSendsMail(t *testing.T) {
	f := newFixture(t)
	a := f.member("a3@example.com")
	f.setPassphrase(testPassphrase)
	f.setMail(a, true, MailDaily)

	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, true); !errors.Is(err, ErrPassphraseUsedByMail) {
		t.Fatalf("mail on: err = %v, want ErrPassphraseUsedByMail", err)
	}
	if err := f.offsite().ClearPassphrase(context.Background(), f.hid, false); err != nil {
		t.Fatalf("mail off: err = %v, want the clear to pass", err)
	}
	st, err := f.offsite().Passphrase(f.hid)
	if err != nil || st.Set {
		t.Errorf("after a clear with mail off: state = %+v, err = %v, want not set", st, err)
	}
}
