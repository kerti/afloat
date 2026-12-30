package backup

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Backups by mail and Send a Backup now (ADR 0009, *Backups by mail*; rulings P1
// to P3 on #380): the newest scheduled or manual Backup, encrypted under the
// Household's Backup passphrase, mailed to one Member at a time.
//
// Three things hold it together. The encrypted file is on the volume while it is
// sent, never in memory, and removed when the send ends. Only one send to a
// Member is in flight at a time, so a scheduled send and a press, or two
// presses, cannot both pass their checks. And the Household's passphrase lock is
// held only to write the marks, never across SMTP: they are written if the
// passphrase and the Member's address are still what they were when the send
// began, so the worst a change in between costs is one more mail.

// MailConfig is how the instance sends mail. The zero value sends nothing.
type MailConfig struct {
	Mailer email.Mailer
	// MaxAttachmentBytes is the most an encrypted file may be and still be
	// attached.
	MaxAttachmentBytes int64
	// SendNowGap is the least time since a Member's last mail, a scheduled one
	// included, before Send a Backup now mails them again; 0 is no limit.
	SendNowGap time.Duration
}

// The send's own reasons for a failed mail, beside the mailer's (email.Code). A
// Member reads them as their last failure.
const (
	// MailNoPassphrase is Backups by mail on with no Backup passphrase (L6).
	MailNoPassphrase = "no_passphrase"
	// MailSettingsUnreadable is the settings file that holds the passphrase being
	// unreadable.
	MailSettingsUnreadable = "settings_unreadable"
	// MailBackupNotPrepared is a Backup's file that could not be read or
	// encrypted.
	MailBackupNotPrepared = "backup_not_prepared"
)

// The refusals of Send a Backup now that are one value each, in the order they
// are asked (P2, P6), after the password: the wait for a send in flight comes
// first, then an unreadable settings file (ErrOffsiteNeedsAttention), then the
// Household's state.
var (
	// ErrSendNowInProgress is a press that gave up waiting behind a send to the
	// same Member (P6).
	ErrSendNowInProgress      = errors.New("backup: a Backup is still being mailed to this Member")
	ErrSendNowNeedsPassphrase = errors.New("backup: Send a Backup now needs a Backup passphrase")
	ErrSendNowNoBackup        = errors.New("backup: there is no Backup to send")
)

// SendNowTooSoonError is a press inside the gap since the Member's last mail.
type SendNowTooSoonError struct{ RetryAfter int }

func (e *SendNowTooSoonError) Error() string { return "backup: a Backup was mailed too recently" }

// SendNowFailedError is a press whose Backup could not be prepared or whose mail
// was not taken. Reason is a word of MailSettings' last failure.
type SendNowFailedError struct{ Reason string }

func (e *SendNowFailedError) Error() string { return "backup: Send a Backup now failed: " + e.Reason }

// SendNowResult is the Member's settings after a press that mailed them, and
// whether the file went with the mail.
type SendNowResult struct {
	Settings MailSettings
	Attached bool
}

// One press is bounded stage by stage, so that whatever it waits for, its send
// has the whole of the mailer's time (P5: 30 s without progress, 5 min in all),
// and the whole stays inside the route's TransferHandlerBound, which also has to
// hold the password check, the marks and the answer.
const (
	// sendNowWait is how long a press waits for a send to the same Member that is
	// already in flight. That may be far longer than this, and the press is then
	// ErrSendNowInProgress: nothing has been sent for it, so nothing is recorded.
	sendNowWait = 15 * time.Second
	// sendNowPrepare is the wait for the one scrypt slot and the encryption.
	sendNowPrepare = 15 * time.Second
	// sendNowBound is the most a press takes, from that wait to the relay's
	// answer.
	sendNowBound = sendNowWait + sendNowPrepare + email.SendTimeout
	// markBound is how long writing a send's marks may take, once the lock is
	// held.
	markBound = 10 * time.Second
)

// mailing is the Service's mail state.
type mailing struct {
	cfg  MailConfig
	wake chan struct{}
	// pressWait is sendNowWait; a test shortens it.
	pressWait time.Duration

	mu     sync.Mutex
	guards map[uuid.UUID]chan struct{}
	// accepted is when the mail server last took a mail to each User, on the
	// application's clock: the gap's second witness (P8). A change of address or
	// passphrase clears the marks, and must not clear the gap with them. In
	// memory only, so a restart forgets it, and only Send a Backup now reads it.
	accepted map[uuid.UUID]time.Time
}

func newMailing() mailing {
	return mailing{
		wake: make(chan struct{}, 1), guards: map[uuid.UUID]chan struct{}{},
		accepted:  map[uuid.UUID]time.Time{},
		pressWait: sendNowWait,
	}
}

// ConfigureMail says how mail is sent, and starts the memory of what has been
// sent (P8) afresh, as a restart does. It is called before RunMail and before
// the Service serves a request, or, by the conformance harness, between two.
func (s *Service) ConfigureMail(cfg MailConfig) {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	s.mail.cfg = cfg
	s.mail.accepted = map[uuid.UUID]time.Time{}
}

// guard waits until no send to the Member is in flight and takes their place
// until release is called.
func (s *Service) guard(ctx context.Context, userID uuid.UUID) (release func(), err error) {
	s.mail.mu.Lock()
	g, ok := s.mail.guards[userID]
	if !ok {
		g = make(chan struct{}, 1)
		s.mail.guards[userID] = g
	}
	s.mail.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g <- struct{}{}:
		return func() { <-g }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// KickMail asks the mailer to look at who is due. It never waits: the
// scheduler calls it after each pass, and SMTP never holds the scheduler.
func (s *Service) KickMail() {
	select {
	case s.mail.wake <- struct{}{}:
	default: // one is already waiting
	}
}

// RunMail sends the mails that are due each time it is woken, until ctx is done,
// and returns once the send in flight has ended, which a cancelled ctx makes
// prompt. Nothing wakes it at boot: the boot pass mails nothing (M24).
func (s *Service) RunMail(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.mail.wake:
			s.MailPass(ctx)
		}
	}
}

// MailPass mails every Member of every Household who is due. One Household's
// failure, a panic included, does not stop the rest.
func (s *Service) MailPass(ctx context.Context) {
	if s.mail.cfg.Mailer == nil || ctx.Err() != nil {
		return
	}
	ids, err := s.HouseholdIDs(ctx)
	if err != nil {
		slog.Error("backup: mail: list households", sqlite.ErrAttr(err))
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		s.mailHousehold(ctx, id)
	}
}

// mailJob is one Household's turn in a pass: the Backup to mail and, once
// someone is due it, the one encrypted file every Member due is sent.
type mailJob struct {
	householdID uuid.UUID
	target      Entry
	tried       bool
	file        *preparedMail
	err         error
}

func (s *Service) mailHousehold(ctx context.Context, householdID uuid.UUID) {
	job := &mailJob{householdID: householdID}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("backup: mail panicked", "household_id", householdID, "panic", r)
		}
		job.file.remove()
	}()
	rows, err := s.q.ListBackupMailRecipients(ctx, householdID)
	if err != nil {
		slog.Error("backup: mail: list recipients", "household_id", householdID, sqlite.ErrAttr(err))
		return
	}
	if len(rows) == 0 {
		return
	}
	entries, err := s.store.List(householdID)
	if err != nil {
		slog.Error("backup: mail: list Backups", "household_id", householdID, sqlite.ErrAttr(err))
		return
	}
	now := s.now()
	target, ok := newestPresent(entries, now)
	if !ok {
		return
	}
	job.target = target
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		if mailDue(row, target.Name.Hash12, now) && !s.mailMember(ctx, job, row.UserID) {
			return
		}
	}
}

// newestPresent is the newest Backup that is not pre-restore and not dated after
// the application's clock: the one the off-site refresh puts again (#371) and
// the one mailed.
func newestPresent(entries []Entry, now time.Time) (Entry, bool) {
	i := slices.IndexFunc(entries, func(e Entry) bool {
		return e.Name.Kind != KindPreRestore && !e.Name.TakenAt.After(now)
	})
	if i < 0 {
		return Entry{}, false
	}
	return entries[i], true
}

// mailDue says whether a Member is due the Backup whose hash12 this is: their
// frequency is on, it is not the one last mailed to them, and the rolling window
// since that mail, less the tolerance, has passed (M8, M24). A Member never
// mailed is due at once. A mark a whole window or more ahead of the clock is a
// clock that was stepped, and blocks nothing, as in checkGap.
func mailDue(row db.MailSetting, hash12 string, now time.Time) bool {
	var window time.Duration
	switch MailMode(row.BackupsByMail) {
	case MailDaily:
		window = 24 * time.Hour
	case MailWeekly:
		window = 7 * 24 * time.Hour
	default:
		return false
	}
	if row.LastMailedHash12 != nil && *row.LastMailedHash12 == hash12 {
		return false
	}
	if !row.LastMailedAt.Valid {
		return true
	}
	since := now.Sub(row.LastMailedAt.Time)
	return since >= window-WindowTolerance || since <= -window
}

// sendBasis is what was true when a send began, which must still be true for its
// marks to be written (P1).
type sendBasis struct {
	address string
	// passphrase is the Household's then, empty when it had none; nil when the
	// settings file could not be read, and then there is nothing to compare.
	passphrase *string
}

// mailMember mails one Member who was due, under their guard, asking everything
// again there: a press may have mailed them meanwhile. It returns false when the
// Household's turn is over.
func (s *Service) mailMember(ctx context.Context, job *mailJob, userID uuid.UUID) bool {
	release, err := s.guard(ctx, userID)
	if err != nil {
		return false
	}
	defer release()

	hid := job.householdID
	to, due := s.dueRecipient(ctx, job, userID)
	if !due {
		return true
	}
	basis := sendBasis{address: to.Email}

	st, err := s.offsite.Settings(hid)
	if err != nil {
		s.markFailed(hid, userID, basis, MailSettingsUnreadable)
		return true
	}
	basis.passphrase = &st.Passphrase
	if st.Passphrase == "" {
		s.markFailed(hid, userID, basis, MailNoPassphrase)
		return true
	}

	if !job.tried {
		job.tried = true
		job.file, job.err = s.prepareMail(ctx, job.target, st)
		if job.err != nil && !errors.Is(job.err, errDamaged) && ctx.Err() == nil {
			logPrepareFailure(hid, job.err)
		}
	}
	// A damaged Backup is nobody's failed mail: the Household's turn is over, and
	// the next pass mails the fresh one.
	if errors.Is(job.err, errDamaged) {
		return false
	}
	if job.err != nil {
		if ctx.Err() != nil {
			logCutOff(hid, userID, MailBackupNotPrepared)
			return false
		}
		s.markFailed(hid, userID, basis, MailBackupNotPrepared)
		return true
	}
	// Encrypting takes a while, so what the send depends on is asked again just
	// before it.
	to, due = s.dueRecipient(ctx, job, userID)
	if !due {
		return true
	}
	basis.address = to.Email
	st, err = s.offsite.Settings(hid)
	if err != nil {
		basis.passphrase = nil
		s.markFailed(hid, userID, basis, MailSettingsUnreadable)
		return true
	}
	if job.file.passphrase != st.Passphrase {
		// Changed since the file was made. It is under the old one, so no one
		// else is sent it, and the next pass starts over.
		return false
	}
	basis.passphrase = &job.file.passphrase

	_, err = s.deliver(ctx, userID, to, job.file, false)
	if err != nil {
		if ctx.Err() != nil {
			logCutOff(hid, userID, failureCode(err))
			return false
		}
		s.markFailed(hid, userID, basis, failureCode(err))
		return true
	}
	s.markSent(hid, userID, basis, job.target.Name.Hash12)
	return true
}

// dueRecipient is where the mail of a Member who is still due the job's Backup
// goes now. ok is false when there is nothing to send them: they are no longer
// due, or no longer a Member, or a read failed, which is logged.
func (s *Service) dueRecipient(ctx context.Context, job *mailJob, userID uuid.UUID) (db.GetMailAddresseeRow, bool) {
	none := db.GetMailAddresseeRow{}
	hid := job.householdID
	row, err := s.q.GetMailSettings(ctx, db.GetMailSettingsParams{UserID: userID, HouseholdID: hid})
	if err != nil {
		slog.Error("backup: mail: read a setting", "household_id", hid, sqlite.ErrAttr(err))
		return none, false
	}
	if !mailDue(row, job.target.Name.Hash12, s.now()) {
		return none, false
	}
	to, err := s.q.GetMailAddressee(ctx, db.GetMailAddresseeParams{UserID: userID, HouseholdID: hid})
	if errors.Is(err, sql.ErrNoRows) {
		return none, false // deleted meanwhile: never mailed
	}
	if err != nil {
		slog.Error("backup: mail: read a recipient", "household_id", hid, sqlite.ErrAttr(err))
		return none, false
	}
	return to, true
}

// SendNow mails the Household's newest Backup to one Member, changed or not (ADR
// 0009, *Send a Backup now*). The current password has been checked by the
// caller. It never takes a Backup.
//
// Refused in this order, and a refusal records nothing: ErrSendNowInProgress, an
// unreadable settings file (ErrOffsiteNeedsAttention),
// ErrSendNowNeedsPassphrase, ErrSendNowNoBackup, then *SendNowTooSoonError. A Backup that cannot be
// prepared, or a mail that is not taken, is the Member's last failure and a
// *SendNowFailedError.
//
// A press while a send to the Member is in flight waits for it, up to
// sendNowWait.
//
// The work goes on when the request is cancelled, under a bound of its own: a
// Member whose password checked out gets their mail, and a mail the relay took
// is marked even if they have gone, so it is not sent them again.
func (s *Service) SendNow(ctx context.Context, householdID, userID uuid.UUID) (SendNowResult, error) {
	if s.mail.cfg.Mailer == nil {
		return SendNowResult{}, errors.New("backup: mail is not configured")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sendNowBound)
	defer cancel()
	wait, waited := context.WithTimeout(ctx, s.mail.pressWait)
	defer waited()
	release, err := s.guard(wait, userID)
	if errors.Is(err, context.DeadlineExceeded) {
		// The send in flight outlasted the wait.
		return SendNowResult{}, ErrSendNowInProgress
	}
	if err != nil {
		return SendNowResult{}, fmt.Errorf("backup: wait for the send in flight: %w", err)
	}
	defer release()

	st, err := s.offsite.Settings(householdID)
	if err != nil {
		return SendNowResult{}, err
	}
	if st.Passphrase == "" {
		return SendNowResult{}, ErrSendNowNeedsPassphrase
	}
	to, err := s.q.GetMailAddressee(ctx, db.GetMailAddresseeParams{UserID: userID, HouseholdID: householdID})
	if err != nil {
		return SendNowResult{}, fmt.Errorf("backup: read the recipient: %w", err)
	}
	passphrase := st.Passphrase
	basis := sendBasis{address: to.Email, passphrase: &passphrase}
	failed := func(reason string) (SendNowResult, error) {
		s.markFailed(householdID, userID, basis, reason)
		return SendNowResult{}, &SendNowFailedError{Reason: reason}
	}

	entries, err := s.store.List(householdID)
	if err != nil {
		slog.Error("backup: mail: list Backups", "household_id", householdID, sqlite.ErrAttr(err))
		return failed(MailBackupNotPrepared)
	}
	target, ok := newestPresent(entries, s.now())
	if !ok {
		return SendNowResult{}, ErrSendNowNoBackup
	}
	if err := s.checkGap(ctx, householdID, userID); err != nil {
		return SendNowResult{}, err
	}

	preparing, prepared := context.WithTimeout(ctx, sendNowPrepare)
	defer prepared()
	file, err := s.prepareMail(preparing, target, st)
	if errors.Is(err, errDamaged) {
		return SendNowResult{}, &SendNowFailedError{Reason: MailBackupNotPrepared}
	}
	if err != nil {
		logPrepareFailure(householdID, err)
		return failed(MailBackupNotPrepared)
	}
	defer file.remove()

	// Encrypting takes a while, so what the send depends on is asked again just
	// before it.
	to, err = s.q.GetMailAddressee(ctx, db.GetMailAddresseeParams{UserID: userID, HouseholdID: householdID})
	if err != nil {
		return SendNowResult{}, fmt.Errorf("backup: read the recipient again: %w", err)
	}
	basis.address = to.Email
	st, err = s.offsite.Settings(householdID)
	if err != nil {
		return SendNowResult{}, err
	}
	if st.Passphrase == "" {
		return SendNowResult{}, ErrSendNowNeedsPassphrase
	}
	if st.Passphrase != file.passphrase {
		// The file is under a passphrase that is no longer the Household's, so it
		// is not sent, and the next press makes one under the new. basis still
		// names the old, so nothing is recorded (P1).
		return failed(MailBackupNotPrepared)
	}

	sending, sent := context.WithTimeout(ctx, email.SendTimeout)
	defer sent()
	attached, err := s.deliver(sending, userID, to, file, true)
	if err != nil {
		return failed(failureCode(err))
	}
	s.markSent(householdID, userID, basis, target.Name.Hash12)

	read, done := context.WithTimeout(context.WithoutCancel(ctx), markBound)
	defer done()
	settings, err := readMail(read, s.q, householdID, userID)
	if err != nil {
		return SendNowResult{}, err
	}
	return SendNowResult{Settings: settings, Attached: attached}, nil
}

// checkGap is M21: a press inside the gap since the Member's last mail, a
// scheduled one included, is refused. The last mail is the later of the mark and
// the one remembered here (P8). An instant further ahead of the clock than the
// gap is a clock that was stepped, and refuses nothing.
func (s *Service) checkGap(ctx context.Context, householdID, userID uuid.UUID) error {
	gap := s.mail.cfg.SendNowGap
	if gap <= 0 {
		return nil
	}
	cur, err := readMail(ctx, s.q, householdID, userID)
	if err != nil {
		return err
	}
	now := s.now()
	var last time.Time
	for _, at := range []time.Time{cur.LastMailedAt, s.lastAccepted(userID)} {
		if !at.IsZero() && now.Sub(at) > -gap && at.After(last) {
			last = at
		}
	}
	if last.IsZero() || now.Sub(last) >= gap {
		return nil
	}
	wait := min(gap-now.Sub(last), gap)
	return &SendNowTooSoonError{RetryAfter: int((wait + time.Second - 1) / time.Second)}
}

// noteAccepted remembers that the mail server took a mail to the User just now.
func (s *Service) noteAccepted(userID uuid.UUID) {
	at := s.now()
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	s.mail.accepted[userID] = at
}

// lastAccepted is the zero time for a User this process has mailed nothing.
func (s *Service) lastAccepted(userID uuid.UUID) time.Time {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	return s.mail.accepted[userID]
}

// preparedMail is a Backup encrypted and ready to be mailed: a 0600 temporary
// file in the Backup directory, under the prefix the boot sweep clears.
type preparedMail struct {
	path       string
	size       int64
	name       string
	takenAt    time.Time
	passphrase string
}

// remove takes the file away. A nil preparedMail has none.
func (p *preparedMail) remove() {
	if p == nil {
		return
	}
	if err := os.Remove(p.path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("backup: remove a temporary file", sqlite.ErrAttr(err))
	}
}

// prepareMail proves a Backup and encrypts the very bytes it proved under the
// Household's passphrase, by the path and the one scrypt slot an upload uses;
// the slot is free again before anything is sent. A plain Backup is never mailed.
func (s *Service) prepareMail(ctx context.Context, e Entry, st offsite.Settings) (*preparedMail, error) {
	src, err := s.store.prove(ctx, e)
	if err != nil {
		return nil, err
	}

	tmp, err := os.CreateTemp(s.store.Dir(), TempPrefix+"mail-*") // created 0600
	if err != nil {
		return nil, fmt.Errorf("backup: create a mail temporary file: %w", err)
	}
	p := &preparedMail{
		path: tmp.Name(), name: ObjectKey(e.Name, st.KeyGeneration),
		takenAt: e.Name.TakenAt, passphrase: st.Passphrase,
	}
	counted := &countingWriter{w: tmp}
	err = s.offsite.encrypt(ctx, counted, bytes.NewReader(src.raw), st.Passphrase)
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		p.remove()
		return nil, err
	}
	p.size = counted.n
	return p, nil
}

// deliver mails one prepared Backup to one Member, in their language, with the
// file when it is within the limit and saying so when it is not. No
// transaction, lock or connection is held while it sends.
func (s *Service) deliver(ctx context.Context, userID uuid.UUID, to db.GetMailAddresseeRow, p *preparedMail, asked bool) (attached bool, err error) {
	attached = p.size <= s.mail.cfg.MaxAttachmentBytes
	msg, err := backupMail(to.Locale, to.TimeZone, p.takenAt, attached, p.size, asked)
	if err != nil {
		return false, &email.SendError{Code: email.CodeInvalidMessage}
	}
	msg.To = to.Email
	if attached {
		f, err := os.Open(p.path)
		if err != nil {
			return false, &email.SendError{Code: email.CodeAttachment}
		}
		defer func() { _ = f.Close() }()
		msg.Attachments = []email.Attachment{{Filename: p.name, Content: f}}
	}
	if err := s.mail.cfg.Mailer.Send(ctx, msg); err != nil {
		return attached, err
	}
	s.noteAccepted(userID)
	return attached, nil
}

// failureCode is a failed send's word for the Member's last failure.
func failureCode(err error) string {
	code := email.CodeOf(err)
	if code == email.CodeAttachment {
		return MailBackupNotPrepared
	}
	return string(code)
}

// logPrepareFailure says why a Backup could not be prepared: the failure's code
// alone does not. Its causes are the volume's and the encryption's, whose errors
// name a path or a step and never the passphrase or an address.
func logPrepareFailure(householdID uuid.UUID, err error) {
	slog.Error("backup: mail: prepare a Backup", "household_id", householdID, sqlite.ErrAttr(err))
}

func logCutOff(householdID, userID uuid.UUID, code string) {
	slog.Info("backup: a mail was cut off by shutdown", "household_id", householdID, "user_id", userID, "code", code)
}

// markSent moves both last-mailed marks and clears the failure.
func (s *Service) markSent(householdID, userID uuid.UUID, basis sendBasis, hash12 string) {
	err := s.writeMark(householdID, userID, basis, func(ctx context.Context, q db.Querier) error {
		return q.RecordMailSent(ctx, db.RecordMailSentParams{
			UserID: userID, HouseholdID: householdID, Hash12: &hash12, MailedAt: sqlite.NewInstant(s.now()),
		})
	})
	if err != nil {
		slog.Error("backup: mail: record a send", "household_id", householdID, "user_id", userID, sqlite.ErrAttr(err))
	}
}

// markFailed logs a failed send by its code and records it as the Member's last
// failure. The last-mailed marks stay, so a Member stays due.
func (s *Service) markFailed(householdID, userID uuid.UUID, basis sendBasis, code string) {
	slog.Warn("backup: a mail was not sent", "household_id", householdID, "user_id", userID, "code", code)
	err := s.writeMark(householdID, userID, basis, func(ctx context.Context, q db.Querier) error {
		return q.RecordMailFailure(ctx, db.RecordMailFailureParams{
			UserID: userID, HouseholdID: householdID, Code: &code, FailedAt: sqlite.NewInstant(s.now()),
		})
	})
	if err != nil {
		slog.Error("backup: mail: record a failure", "household_id", householdID, "user_id", userID, sqlite.ErrAttr(err))
	}
}

// writeMark runs write if the Household's passphrase and the Member's address
// are still what they were when the send began (P1), and writes nothing if not.
// The check and the write are under the passphrase lock, which every change of
// the passphrase holds, and in one write transaction, which a change of address
// cannot land inside. The context is its own and bounded: the request may have
// gone and the server may be stopping, and a mail that went must still be
// marked. Never touches users.
func (s *Service) writeMark(householdID, userID uuid.UUID, basis sendBasis, write func(context.Context, db.Querier) error) error {
	defer s.offsite.lock(householdID)()
	if basis.passphrase != nil {
		st, err := s.offsite.Settings(householdID)
		if err != nil || st.Passphrase != *basis.passphrase {
			return nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), markBound)
	defer cancel()
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("backup: begin a mark write: %w", err)
	}
	// A no-op after Commit; every other return rolls the write back.
	defer func() { _ = tx.Rollback() }()
	ctx = txguard.Mark(ctx)
	q := db.New(tx)
	to, err := q.GetMailAddressee(ctx, db.GetMailAddresseeParams{UserID: userID, HouseholdID: householdID})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && to.Email != basis.address) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("backup: read the recipient: %w", err)
	}
	if err := write(ctx, q); err != nil {
		return err
	}
	return tx.Commit()
}
