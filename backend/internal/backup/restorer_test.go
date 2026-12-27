package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// The restoring Member must be in the Backup (#373; ADR 0007, "The order of
// refusals" and "Undo last restore").

func (f *fixture) as(member uuid.UUID) Who { return Who{Member: member, Household: f.hid} }

// join adds a Member to the Household, after whatever Backups it already holds.
func (f *fixture) join(email string) uuid.UUID {
	f.t.Helper()
	return f.tdb.CreateUser(f.t, f.hid, email, "Late")
}

func (f *fixture) softDelete(member uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE users SET deleted_at = '2026-12-10T00:00:00.000Z' WHERE id = ?1`, member)
}

func (f *fixture) revive(member uuid.UUID) {
	f.t.Helper()
	f.exec(`UPDATE users SET deleted_at = NULL WHERE id = ?1`, member)
}

func (f *fixture) recordBytes() string {
	f.t.Helper()
	raw, err := os.ReadFile(f.recordPath(f.hid))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}

// overwriteStaged puts raw where the one staged file is, so that a confirm meets
// a file its inspect did not: the only way to one that lacks the Member.
func (f *fixture) overwriteStaged(raw []byte) {
	f.t.Helper()
	staged := f.stagingFiles()
	if len(staged) != 1 {
		f.t.Fatalf("staging files = %v, want one", staged)
	}
	if err := os.WriteFile(filepath.Join(f.dir, staged[0]), raw, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) bytesOf(e Entry) []byte {
	f.t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.dir, e.FileName()))
	if err != nil {
		f.t.Fatal(err)
	}
	return raw
}

func TestOnlyALiveUserOfTheFileMayRestoreIt(t *testing.T) {
	member, other := testutil.NewUUID(t), testutil.NewUUID(t)
	deleted := testutil.Stamp
	for name, tc := range map[string]struct {
		users []User
		want  error
	}{
		"live in it":         {[]User{{ID: other.String()}, {ID: member.String()}}, nil},
		"not in it":          {[]User{{ID: other.String()}}, ErrRestorerNotMember},
		"no Users at all":    {nil, ErrRestorerNotMember},
		"soft-deleted there": {[]User{{ID: member.String(), DeletedAt: &deleted}}, ErrRestorerNotMember},
	} {
		if err := restorerIsMember(tc.users, member); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

func TestAnInspectRefusesABackupWithoutTheRestorer(t *testing.T) {
	for name, setup := range map[string]func(f *fixture, r rich) (Entry, Who){
		"one who joined after it": func(f *fixture, _ rich) (Entry, Who) {
			e := f.takeStored()
			return e, f.as(f.join("late@example.com"))
		},
		"one soft-deleted in it": func(f *fixture, r rich) (Entry, Who) {
			f.softDelete(r.userB)
			e := f.takeStored()
			f.revive(r.userB)
			return e, f.as(r.userB)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			e, who := setup(f, f.rich())
			before := f.everything()

			if _, err := f.svc.InspectStored(context.Background(), who, e.FileName()); !errors.Is(err, ErrRestorerNotMember) {
				t.Errorf("stored inspect = %v, want ErrRestorerNotMember", err)
			}
			if _, err := f.svc.InspectUpload(context.Background(), who, bytes.NewReader(f.bytesOf(e))); !errors.Is(err, ErrRestorerNotMember) {
				t.Errorf("upload inspect = %v, want ErrRestorerNotMember", err)
			}
			if got := f.stagingFiles(); len(got) != 0 {
				t.Errorf("a refused file stayed staged: %v", got)
			}
			if f.everything() != before {
				t.Error("a refused inspect changed rows")
			}
			// A Member who was in it may.
			if _, err := f.svc.InspectStored(context.Background(), f.who(), e.FileName()); err != nil {
				t.Errorf("inspect by a Member in it: %v", err)
			}
		})
	}
}

func TestAnOffsiteInspectRefusesABackupWithoutTheRestorer(t *testing.T) {
	f := newFixture(t)
	f.rich()
	f.saveOffsite(f.goodSave())
	f.clock.Advance(time.Minute)
	e := f.takeStored()
	f.seed(e, 1, testPassphrase)
	late := f.as(f.join("late@example.com"))

	if _, err := f.svc.InspectOffsite(context.Background(), late, e.FileName(), nil); !errors.Is(err, ErrRestorerNotMember) {
		t.Errorf("off-site inspect = %v, want ErrRestorerNotMember", err)
	}
}

// Nobody can restore that file in the app, so it is not the restorer it names.
func TestAnUnknownMemberIsRefusedBeforeAMissingRestorer(t *testing.T) {
	f := newFixture(t)
	f.rich()
	file := f.fileOfHousehold()
	file.Users = append(file.Users, User{
		ID: testutil.NewUUID(t).String(), Email: "ghost@example.com", UserDisplayName: "Ghost", Locale: "en-GB",
		TimeZone: "Asia/Jakarta", Appearance: "system", CreatedAt: testutil.Stamp, UpdatedAt: testutil.Stamp,
	})
	refresh(file)
	late := f.as(f.join("late@example.com"))

	if _, err := f.svc.InspectUpload(context.Background(), late, bytes.NewReader(encodeGz(t, file))); !errors.Is(err, ErrUnknownMember) {
		t.Errorf("inspect = %v, want ErrUnknownMember", err)
	}
}

func TestAConfirmRefusesAStagedFileWithoutTheRestorerAndWritesNothing(t *testing.T) {
	f := newFixture(t)
	f.rich()
	without := f.takeStored()
	f.change(f.hid)
	f.clock.Advance(time.Second)
	// An earlier Restore, whose record the refusal must leave.
	if _, err := f.restoreFrom(without); err != nil {
		t.Fatal(err)
	}
	late := f.as(f.join("late@example.com"))
	f.change(f.hid)
	f.clock.Advance(time.Second)
	holds := f.takeStored()
	in, err := f.svc.InspectStored(context.Background(), late, holds.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.overwriteStaged(f.bytesOf(without))
	before, record, pre := f.everything(), f.recordBytes(), len(f.preRestores())

	if _, err := f.svc.Restore(context.Background(), late, in.Handle); !errors.Is(err, ErrRestorerNotMember) {
		t.Fatalf("Restore = %v, want ErrRestorerNotMember", err)
	}
	if f.everything() != before {
		t.Error("a refused Restore changed rows")
	}
	if got := len(f.preRestores()); got != pre {
		t.Errorf("%d pre-restore Backups, want the %d from before", got, pre)
	}
	if f.recordBytes() != record {
		t.Error("a refused Restore touched the record of the last one")
	}
}

// The transaction holds the file to the restorer by itself, whatever was checked
// before it.
func TestTheRestoreTransactionRefusesAFileWithoutTheRestorer(t *testing.T) {
	f := newFixture(t)
	f.rich()
	file := f.fileOfHousehold()
	load, err := prepare(file, f.hid)
	if err != nil {
		t.Fatal(err)
	}
	late := f.as(f.join("late@example.com"))
	f.change(f.hid)
	before := f.everything()

	if _, err := f.svc.replace(context.Background(), late, file, load, f.hash(f.hid)); !errors.Is(err, ErrRestorerNotMember) {
		t.Fatalf("replace = %v, want ErrRestorerNotMember", err)
	}
	if f.everything() != before {
		t.Error("a refused transaction changed rows")
	}
}

// The same order holds past the inspect: before the pre-restore Backup is
// written, and inside the transaction.
func TestTheConfirmAsksForAnUnknownMemberFirstToo(t *testing.T) {
	f := newFixture(t)
	f.rich()
	file := f.fileOfHousehold()
	file.Users = append(file.Users, User{ID: testutil.NewUUID(t).String()})
	load, err := prepare(file, f.hid)
	if err != nil {
		t.Fatal(err)
	}
	late := f.as(f.join("late@example.com"))
	rows, err := ReadRows(context.Background(), f.svc.tx, f.hid)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := f.svc.restoreOver(context.Background(), late, file, load, rows); !errors.Is(err, ErrUnknownMember) {
		t.Errorf("restoreOver = %v, want ErrUnknownMember", err)
	}
	if _, err := f.svc.replace(context.Background(), late, file, load, f.hash(f.hid)); !errors.Is(err, ErrUnknownMember) {
		t.Errorf("replace = %v, want ErrUnknownMember", err)
	}
}

// ---- the undo (V3) -----------------------------------------------------------

func TestAMemberNotInThePreRestoreBackupIsNotOfferedTheUndoAndIsRefused(t *testing.T) {
	for name, setup := range map[string]func(f *fixture, r rich, restore func()) uuid.UUID{
		"one who joined after the Restore": func(f *fixture, _ rich, restore func()) uuid.UUID {
			restore()
			return f.join("late@example.com")
		},
		"one soft-deleted when it ran": func(f *fixture, r rich, restore func()) uuid.UUID {
			f.softDelete(r.userB)
			restore()
			f.revive(r.userB)
			return r.userB
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			r := f.rich()
			backup := f.takeStored()
			f.exec(`UPDATE expenses SET description = 'edited since' WHERE id = ?1`, r.live)
			member := f.as(setup(f, r, func() {
				f.clock.Advance(time.Second)
				if _, err := f.restoreFrom(backup); err != nil {
					t.Fatal(err)
				}
			}))
			before, files, record := f.everything(), f.files(), f.recordBytes()
			shown := f.named()

			reads, beginner := 0, f.svc.tx
			f.hookReads(func() error { reads++; return nil })
			if o, ok := f.svc.UndoOffer(context.Background(), member); ok {
				t.Errorf("offered %s", o.Name)
			}
			if reads != 0 {
				t.Errorf("%d reads of the rows for a Member who is offered nothing", reads)
			}
			f.svc.tx = beginner

			if _, err := f.svc.UndoRestore(context.Background(), member, shown); !errors.Is(err, ErrRestorerNotMember) {
				t.Errorf("undo = %v, want ErrRestorerNotMember", err)
			}
			if f.everything() != before {
				t.Error("a refused undo changed rows")
			}
			if got := f.files(); !slices.Equal(got, files) {
				t.Errorf("a refused undo wrote or removed a file: %v, was %v", got, files)
			}
			if !f.hasRecord() || f.recordBytes() != record {
				t.Fatal("the offer did not stay for the others")
			}

			// The Members who were there still have it.
			f.mustOffer("to a Member who was in the Backup")
			if _, err := f.undo(); err != nil {
				t.Fatalf("undo by a Member who was in the Backup: %v", err)
			}
			var description string
			if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT description FROM expenses WHERE id = ?1`, r.live).Scan(&description); err != nil {
				t.Fatal(err)
			}
			if description != "edited since" {
				t.Errorf("description = %q after the undo", description)
			}
		})
	}
}

// The record's list only says whom to offer it to: the file decides.
func TestAnUndoIsJudgedByTheBackupAndNotByTheRecordsList(t *testing.T) {
	f := newFixture(t)
	f.restored()
	late := f.join("late@example.com")
	f.editRecord(func(m map[string]any) {
		ids, _ := m["member_ids"].([]any)
		m["member_ids"] = append(ids, late.String())
	})
	before, files, record := f.everything(), f.files(), f.recordBytes()

	if _, ok := f.svc.UndoOffer(context.Background(), f.as(late)); !ok {
		t.Fatal("no offer to a listed Member: the test proves nothing")
	}
	if _, err := f.svc.UndoRestore(context.Background(), f.as(late), f.named()); !errors.Is(err, ErrRestorerNotMember) {
		t.Errorf("undo = %v, want ErrRestorerNotMember", err)
	}
	if f.everything() != before || !slices.Equal(f.files(), files) || f.recordBytes() != record {
		t.Error("a refused undo changed something")
	}
}

// ---- the record --------------------------------------------------------------

func TestTheRecordListsTheLiveMembersOfThePreRestoreBackup(t *testing.T) {
	f := newFixture(t)
	r := f.rich()
	gone := f.join("gone@example.com")
	f.softDelete(gone)
	backup := f.takeStored()
	f.change(f.hid)
	if _, err := f.restoreFrom(backup); err != nil {
		t.Fatal(err)
	}

	rec, _, err := f.svc.store.readLastRestore(f.hid)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{r.userA.String(), r.userB.String()}
	slices.Sort(want)
	got := slices.Sorted(slices.Values(rec.members))
	if !slices.Equal(got, want) {
		t.Errorf("members = %v, want %v", got, want)
	}
}

func TestTheRecordOfALargeHouseholdIsStillRead(t *testing.T) {
	f := newFixture(t)
	f.restored()
	rec, _, err := f.svc.store.readLastRestore(f.hid)
	if err != nil {
		t.Fatal(err)
	}
	rec.members = nil
	for i := range 1000 {
		rec.members = append(rec.members, fmt.Sprintf("0192f0a0-0000-7000-8000-%012x", i))
	}
	if err := f.svc.store.writeLastRestore(f.hid, rec); err != nil {
		t.Fatal(err)
	}
	got, _, err := f.svc.store.readLastRestore(f.hid)
	if err != nil {
		t.Fatalf("a record of 1000 Members: %v", err)
	}
	if !slices.Equal(got.members, rec.members) {
		t.Errorf("%d members read back, want %d", len(got.members), len(rec.members))
	}
}

// ---- the handlers ------------------------------------------------------------

func TestAMemberNotInTheBackupIsAnsweredWithItsOwnCode(t *testing.T) {
	f := newFixture(t)
	f.restored()
	late := f.join("late@example.com")
	ctx := auth.WithUser(context.Background(), db.User{ID: late, HouseholdID: f.hid})
	h := NewHandlers(f.svc, fakeVerifier{auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordVerified}}, noRenewal{})

	list, err := h.ListBackups(ctx, api.ListBackupsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	if out, ok := list.(api.ListBackups200JSONResponse); !ok || out.Undo != nil {
		t.Errorf("list = %T with undo %+v, want no undo", list, out.Undo)
	}

	undo, err := h.UndoRestore(ctx, api.UndoRestoreRequestObject{
		Body: &api.UndoRestoreJSONRequestBody{Name: f.named(), CurrentPassword: "whatever"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := undo.(api.UndoRestore422JSONResponse); !ok || r.Code != api.BACKUPRESTORERNOTMEMBER || r.Args != nil {
		t.Errorf("undo = %T %+v, want 422 BACKUP_RESTORER_NOT_MEMBER", undo, undo)
	}

	inspect, err := h.InspectStoredBackup(ctx, api.InspectStoredBackupRequestObject{
		Body: &api.InspectStoredBackupJSONRequestBody{Name: f.named()},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := inspect.(api.InspectStoredBackup422JSONResponse); !ok || r.Code != api.BACKUPRESTORERNOTMEMBER || r.Args != nil {
		t.Errorf("inspect = %T %+v, want 422 BACKUP_RESTORER_NOT_MEMBER", inspect, inspect)
	}
}
