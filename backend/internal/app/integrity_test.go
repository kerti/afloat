package app

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The Backup service `serve` builds checks the database it reads (#427): damage
// in a table no Backup reads stops a press all the same.
func TestTheServersBackupServiceWritesNothingFromADamagedDatabase(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	d := testutil.NewTestDB(t)
	hid := d.CreateHousehold(t, "Home")

	take := func(t *testing.T) (files int, err error) {
		t.Helper()
		sqlDB, err := sqlite.Open(ctx, d.Path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = sqlDB.Close() }()
		cfg := bootConfig(t, d.Path)
		svc := NewBackups(cfg, sqlDB, func() time.Time { return bootClock })
		err = takeOne(ctx, svc, hid)
		des, derr := os.ReadDir(cfg.BackupDir)
		if derr != nil {
			t.Fatal(derr)
		}
		return len(des), err
	}

	if n, err := take(t); err != nil || n != 1 {
		t.Fatalf("on a sound database: %d files, %v; want one Backup", n, err)
	}
	testutil.DamagePage(t, d.DB, d.Path, "sessions")
	n, err := take(t)
	if !errors.Is(err, sqlite.ErrIntegrity) || !errors.Is(err, backup.ErrWriteFailed) || n != 0 {
		t.Errorf("on a damaged database: %d files, %v; want none and ErrIntegrity", n, err)
	}
}

// takeOne is Take a Backup now, with a scheduler to serve it.
func takeOne(ctx context.Context, svc *backup.Service, hid uuid.UUID) error {
	schedCtx, stop := context.WithCancel(ctx)
	done := backup.NewScheduler(svc, nil).Start(schedCtx, schedCtx.Done())
	defer func() {
		stop()
		<-done
	}()
	_, _, err := svc.Take(ctx, hid)
	return err
}
