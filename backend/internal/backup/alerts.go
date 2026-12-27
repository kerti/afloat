package backup

import (
	"context"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
)

// Alerts by mail (ADR 0009, *Alerts*, #379). Each is best effort and sent once
// per event: after what it is about has happened, on a goroutine of its own that
// holds no lock and no transaction, and a failure is logged by its code and
// fails nothing. With mail off nothing is read, sent or marked.

const (
	// alertSendBound is the most one Member's Alert may take: a short text mail.
	alertSendBound = time.Minute
	// alertReadBound is the wait for the database's one connection to read who is
	// told. It outlasts RestoreDeadline, since another Household's Restore can hold
	// the connection that long, and an Alert is not tried again (#402).
	alertReadBound = 70 * time.Second
)

// alertGroup is the Alerts in flight, which shutdown waits for.
type alertGroup struct {
	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

// goAlert runs fn detached from whatever asked, and says whether it did: once
// shutdown has begun nothing new is started.
func (s *Service) goAlert(name string, fn func(ctx context.Context)) bool {
	s.alerts.mu.Lock()
	defer s.alerts.mu.Unlock()
	if s.alerts.closed {
		slog.Warn("backup: an alert mail was not sent", "alert", name, "code", "shutting_down")
		return false
	}
	s.alerts.wg.Add(1)
	go func() {
		defer s.alerts.wg.Done()
		defer func() {
			if r := recover(); r != nil {
				// Without the value, which could hold what a mail did.
				slog.Error("backup: an alert mail panicked", "alert", name)
			}
		}()
		fn(context.Background())
	}()
	return true
}

// CloseAlerts stops further Alerts from starting and returns a channel that
// closes when those in flight have ended. `serve` waits on it at shutdown,
// after whatever can start one has stopped and before the database closes.
func (s *Service) CloseAlerts() <-chan struct{} {
	s.alerts.mu.Lock()
	s.alerts.closed = true
	s.alerts.mu.Unlock()
	done := make(chan struct{})
	go func() {
		s.alerts.wg.Wait()
		close(done)
	}()
	return done
}

// alertMailer is the Mailer Alerts go through, nil while mail is off: the no-op
// takes every send, and would mark what no one was told.
func (s *Service) alertMailer() email.Mailer {
	s.mail.mu.Lock()
	defer s.mail.mu.Unlock()
	if _, noop := s.mail.cfg.Mailer.(*email.NoopMailer); noop {
		return nil
	}
	return s.mail.cfg.Mailer
}

// deliverAlert mails one Alert to each recipient, in their own language and time
// zone, and returns how many the mail server took and why the others failed.
// first, when set, runs as soon as one is taken: what a mark waits for (M3), and
// not for the Members after it, whose sends may outlast the process.
func deliverAlert(ctx context.Context, mailer email.Mailer, to []db.ListAlertRecipientsRow, first func(), write func(locale, timeZone string) (email.Message, error)) (accepted int, failed []email.Code) {
	for _, r := range to {
		msg, err := write(r.Locale, r.TimeZone)
		if err != nil {
			failed = append(failed, email.CodeInvalidMessage)
			continue
		}
		msg.To = r.Email
		sending, cancel := context.WithTimeout(ctx, alertSendBound)
		err = mailer.Send(sending, msg)
		cancel()
		if err != nil {
			failed = append(failed, email.CodeOf(err))
			continue
		}
		accepted++
		if accepted == 1 && first != nil {
			first()
		}
	}
	return accepted, failed
}

// recipients is every live Member of the Household. A read that fails is logged
// and is not "nobody".
func (s *Service) recipients(ctx context.Context, name string, householdID uuid.UUID) ([]db.ListAlertRecipientsRow, bool) {
	read, cancel := context.WithTimeout(ctx, alertReadBound)
	defer cancel()
	rows, err := s.q.ListAlertRecipients(read, householdID)
	if err != nil {
		slog.Error("backup: alert: read the recipients", "alert", name, "household_id", householdID, sqlite.ErrAttr(err))
		return nil, false
	}
	return rows, true
}

func (s *Service) sendAlert(ctx context.Context, name string, householdID uuid.UUID, mailer email.Mailer, to []db.ListAlertRecipientsRow, first func(), write func(string, string) (email.Message, error)) (accepted int) {
	accepted, failed := deliverAlert(ctx, mailer, to, first, write)
	for _, code := range failed {
		slog.Warn("backup: an alert mail was not sent", "alert", name, "household_id", householdID, "code", string(code))
	}
	return accepted
}

// alertRestore tells every live Member of the Household, whatever their Backup
// alerts switch, that a Restore was done or undone. It returns at once.
func (s *Service) alertRestore(householdID uuid.UUID, ev restoreEvent) {
	mailer := s.alertMailer()
	if mailer == nil {
		return
	}
	name := "restore_done"
	if ev.undone {
		name = "restore_undone"
	}
	s.goAlert(name, func(ctx context.Context) {
		to, ok := s.recipients(ctx, name, householdID)
		if !ok {
			return
		}
		s.sendAlert(ctx, name, householdID, mailer, to, nil, func(locale, timeZone string) (email.Message, error) {
			return restoreMail(locale, timeZone, ev)
		})
	})
}

// AlertRestoreByOperator is the Restore Alert of `afloat restore`, sent to every
// live Member of the Household it loaded before it returns (ADR 0009). takenAt
// is the file's, at when the load committed. total is how many Members there
// were to tell and failed one code for each who was not told; err is a failure
// to read them.
func AlertRestoreByOperator(ctx context.Context, q db.Querier, mailer email.Mailer, householdID uuid.UUID, takenAt, at time.Time) (total int, failed []email.Code, err error) {
	to, err := q.ListAlertRecipients(ctx, householdID)
	if err != nil {
		return 0, nil, err
	}
	_, failed = deliverAlert(ctx, mailer, to, nil, func(locale, timeZone string) (email.Message, error) {
		return restoreMail(locale, timeZone, restoreEvent{at: at, operator: true, takenAt: takenAt, from: sourceServerFile})
	})
	return len(to), failed, nil
}

// switchedOn are the recipients whose Backup alerts switch is on: who the
// off-site Alert and its recovery go to.
func switchedOn(rows []db.ListAlertRecipientsRow) []db.ListAlertRecipientsRow {
	return slices.DeleteFunc(rows, func(r db.ListAlertRecipientsRow) bool { return r.BackupAlerts == 0 })
}

// offsiteFailing sends the off-site Alert and reports whether it went to anyone:
// only then is the streak marked, so with nobody to tell, or none accepted, a
// later run tries again (M3). first runs once one Member's was accepted.
func (s *Service) offsiteFailing(ctx context.Context, householdID uuid.UUID, since time.Time, category offsite.Category, first func()) bool {
	mailer := s.alertMailer()
	if mailer == nil {
		return false
	}
	rows, ok := s.recipients(ctx, "offsite_failing", householdID)
	if !ok {
		return false
	}
	return s.sendAlert(ctx, "offsite_failing", householdID, mailer, switchedOn(rows), first, func(locale, timeZone string) (email.Message, error) {
		return offsiteFailingMail(locale, timeZone, since, category)
	}) > 0
}

// offsiteRecovered sends the recovery mail and reports whether it is done with:
// one send accepted, or nobody has the switch on. first is offsiteFailing's.
func (s *Service) offsiteRecovered(ctx context.Context, householdID uuid.UUID, at time.Time, first func()) bool {
	mailer := s.alertMailer()
	if mailer == nil {
		return false
	}
	rows, ok := s.recipients(ctx, "offsite_recovered", householdID)
	if !ok {
		return false
	}
	to := switchedOn(rows)
	if len(to) == 0 {
		return true
	}
	return s.sendAlert(ctx, "offsite_recovered", householdID, mailer, to, first, func(locale, timeZone string) (email.Message, error) {
		return offsiteRecoveredMail(locale, timeZone, at)
	}) > 0
}
