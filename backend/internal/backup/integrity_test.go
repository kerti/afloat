package backup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// No Backup is written from a database whose check fails (#427).

// checks makes the Service's integrity check answer err, and counts its runs.
func (f *fixture) checks(err error) *int {
	n := new(int)
	f.svc.check = func(context.Context) error {
		*n++
		return err
	}
	return n
}

var errDamage = fmt.Errorf("%w: page 7 is never used", sqlite.ErrIntegrity)

func (f *fixture) pressAnswer(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), safety)
	defer cancel()
	ctx = auth.WithUser(ctx, db.User{ID: f.userID(), HouseholdID: f.hid})
	resp, err := NewHandlers(f.svc, fakeVerifier{}, noRenewal{}).TakeBackup(ctx, api.TakeBackupRequestObject{})
	return answered(t, resp, err)
}

func TestAScheduledPassWritesNoBackupOfADamagedDatabase(t *testing.T) {
	f := newFixture(t)
	f.checks(errDamage)
	logged := captureLog(t)
	ctx, cancel := context.WithTimeout(context.Background(), safety)
	defer cancel()

	NewScheduler(f.svc, nil).pass(ctx)

	if got := f.files(); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
	for _, want := range []string{"level=ERROR", "household_id=" + f.hid.String(), "database integrity check failed"} {
		if !strings.Contains(logged(), want) {
			t.Errorf("log = %q, want it to hold %q", logged(), want)
		}
	}
}

func TestAPressOnADamagedDatabaseAnswersBackupWriteFailed(t *testing.T) {
	f := newFixture(t)
	f.runScheduler()
	f.checks(errDamage)
	logged := captureLog(t)

	if got, want := f.pressAnswer(t), "api.TakeBackup500JSONResponse BACKUP_WRITE_FAILED"; got != want {
		t.Fatalf("answer = %s, want %s", got, want)
	}
	if got := f.files(); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
	for _, want := range []string{"level=ERROR", "household_id=" + f.hid.String(), "database integrity check failed"} {
		if !strings.Contains(logged(), want) {
			t.Errorf("log = %q, want it to hold %q", logged(), want)
		}
	}
}

// A check that could not run says nothing about the file, and writes nothing.
func TestACheckThatCannotRunStaysInternal(t *testing.T) {
	f := newFixture(t)
	f.runScheduler()
	f.checks(errors.New("disk I/O error"))

	if got, want := f.pressAnswer(t), "api.TakeBackup500JSONResponse INTERNAL"; got != want {
		t.Errorf("answer = %s, want %s", got, want)
	}
	if got := f.files(); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
}

// Only a Backup that will be written pays for the check.
func TestAnUnchangedHouseholdIsNotChecked(t *testing.T) {
	f := newFixture(t)
	if _, created := f.take(f.hid); !created {
		t.Fatal("the first Take wrote nothing")
	}
	runs := f.checks(errDamage)

	if _, created := f.take(f.hid); created {
		t.Error("an unchanged Household got a new Backup")
	}
	f.clock.Advance(ScheduledWindow + time.Hour)
	if _, wrote := f.scheduled(f.hid); wrote {
		t.Error("a pass over an unchanged Household wrote a Backup")
	}
	if *runs != 0 {
		t.Errorf("checks run = %d, want 0", *runs)
	}

	f.change(f.hid)
	if _, _, err := f.manualStep(context.Background(), f.hid); !errors.Is(err, sqlite.ErrIntegrity) {
		t.Errorf("once changed = %v, want ErrIntegrity", err)
	}
	if *runs != 1 {
		t.Errorf("checks run = %d, want 1", *runs)
	}
}

// The check takes the one connection, so nothing may hold it when it runs.
func TestTheCheckRunsWithNoConnectionHeld(t *testing.T) {
	f := newFixture(t)
	ran := false
	f.svc.check = func(context.Context) error {
		ran = true
		ctx, cancel := context.WithTimeout(context.Background(), safety)
		defer cancel()
		return sqlite.QuickCheck(ctx, f.tdb.DB)
	}
	if _, created := f.take(f.hid); !created || !ran {
		t.Errorf("created = %v, checked = %v; want both", created, ran)
	}
}

func TestAServiceWithNoCheckWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.svc = NewService(Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now})
	if _, _, err := f.manualStep(context.Background(), f.hid); err == nil {
		t.Error("a Service with no integrity check took a Backup")
	}
	if got := f.files(); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
}

// Damage in the Household's own rows stops the read before the check is reached:
// the same finding, and the same answer.
func TestAPressThatCannotReadADamagedDatabaseAnswersBackupWriteFailed(t *testing.T) {
	f := newFixture(t)
	testutil.DamagePage(t, f.tdb.DB, f.tdb.Path, "pockets")
	ctx, cancel := context.WithTimeout(context.Background(), safety)
	defer cancel()
	damaged, err := sqlite.Open(ctx, f.tdb.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = damaged.Close() })
	pool := txguard.Wrap(damaged)
	f.svc = f.newService(Deps{
		Querier: db.New(pool), Beginner: pool, Dir: f.dir, Now: f.clock.Now,
		Check: func(ctx context.Context) error { return sqlite.QuickCheck(ctx, pool) },
	})

	_, _, err = f.svc.manualStep(ctx, f.hid)
	if !errors.Is(err, ErrWriteFailed) || !errors.Is(err, sqlite.ErrIntegrity) {
		t.Errorf("manualStep over damaged pockets = %v, want ErrWriteFailed and ErrIntegrity", err)
	}
	if got := f.files(); len(got) != 0 {
		t.Errorf("files = %v, want none", got)
	}
}
