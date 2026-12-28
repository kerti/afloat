package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
)

// A file the volume did not take has a code of its own on every route that writes
// one, and changes nothing (#418, ruled 28 Dec 2026).

// runScheduler starts the scheduler, which Take a Backup now is served by, for
// the length of the test.
func (f *fixture) runScheduler() {
	f.t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	done := NewScheduler(f.svc, nil).Start(ctx, ctx.Done())
	f.t.Cleanup(func() {
		stop()
		<-done
	})
}

// readOnly takes the backup directory's write permission away until the returned
// function gives it back.
func (f *fixture) readOnly() (restore func()) {
	f.t.Helper()
	if os.Geteuid() == 0 {
		f.t.Skip("root writes to any directory")
	}
	if err := os.Chmod(f.dir, 0o500); err != nil {
		f.t.Fatal(err)
	}
	restore = func() { _ = os.Chmod(f.dir, 0o700) }
	f.t.Cleanup(restore)
	return restore
}

// answered is a handler's answer as its Go type, which names the status, and the
// code in its body.
func answered(t *testing.T, resp any, err error) string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%T %s", resp, body.Code)
}

func upload(t *testing.T, file []byte, passphrase string) *multipart.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	if passphrase != "" {
		if err := w.WriteField("passphrase", passphrase); err != nil {
			t.Fatal(err)
		}
	}
	part, err := w.CreateFormFile("file", "backup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(file); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return multipart.NewReader(&buf, w.Boundary())
}

func TestAFileTheVolumeDoesNotTakeHasItsOwnCode(t *testing.T) {
	verified := fakeVerifier{auth.CurrentPasswordResult{Outcome: auth.CurrentPasswordVerified}}
	type call func(ctx context.Context, h *Handlers) (any, error)
	for name, prepare := range map[string]func(f *fixture) call{
		"TakeBackup": func(f *fixture) call {
			f.rich()
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.TakeBackup(ctx, api.TakeBackupRequestObject{})
			}
		},
		"RestoreBackup": func(f *fixture) call {
			f.rich()
			backup := f.takeStored()
			f.change(f.hid)
			in, err := f.svc.InspectStored(context.Background(), f.who(), backup.FileName())
			if err != nil {
				f.t.Fatal(err)
			}
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.RestoreBackup(ctx, api.RestoreBackupRequestObject{
					Body: &api.RestoreBackupJSONRequestBody{Handle: in.Handle, CurrentPassword: "whatever"},
				})
			}
		},
		"UndoRestore": func(f *fixture) call {
			f.restored()
			undo := f.named()
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.UndoRestore(ctx, api.UndoRestoreRequestObject{
					Body: &api.UndoRestoreJSONRequestBody{Name: undo, CurrentPassword: "whatever"},
				})
			}
		},
		"InspectStoredBackup": func(f *fixture) call {
			f.rich()
			backup := f.takeStored()
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.InspectStoredBackup(ctx, api.InspectStoredBackupRequestObject{
					Body: &api.InspectStoredBackupJSONRequestBody{Name: backup.FileName()},
				})
			}
		},
		"InspectUploadedBackup": func(f *fixture) call {
			f.rich()
			file := f.localBytes(f.takeStored())
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.InspectUploadedBackup(ctx, api.InspectUploadedBackupRequestObject{Body: upload(f.t, file, "")})
			}
		},
		"InspectUploadedBackup, encrypted": func(f *fixture) call {
			f.rich()
			file := sealed(f.t, f.localBytes(f.takeStored()), testPassphrase)
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.InspectUploadedBackup(ctx, api.InspectUploadedBackupRequestObject{Body: upload(f.t, file, testPassphrase)})
			}
		},
		"InspectOffsiteBackup": func(f *fixture) call {
			e := f.offsiteWithBackups(1)[0]
			f.seed(e, 1, testPassphrase)
			return func(ctx context.Context, h *Handlers) (any, error) {
				return h.InspectOffsiteBackup(ctx, api.InspectOffsiteBackupRequestObject{
					Body: &api.InspectOffsiteBackupJSONRequestBody{Name: e.FileName()},
				})
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.runScheduler()
			do := prepare(f)
			f.clock.Advance(time.Minute)
			ctx := auth.WithUser(context.Background(), db.User{ID: f.userID(), HouseholdID: f.hid})
			h := NewHandlers(f.svc, verified, noRenewal{})
			rows, files := f.everything(), f.files()

			writable := f.readOnly()
			resp, err := do(ctx, h)
			op, _, _ := strings.Cut(name, ",")
			if got, want := answered(t, resp, err), "api."+op+"500JSONResponse BACKUP_WRITE_FAILED"; got != want {
				t.Fatalf("answer = %s, want %s", got, want)
			}
			if f.everything() != rows {
				t.Error("the database changed")
			}
			if got := f.files(); strings.Join(got, "\n") != strings.Join(files, "\n") {
				t.Errorf("files = %v, want %v", got, files)
			}

			// And with the volume back, the same request goes through.
			writable()
			resp, err = do(ctx, h)
			if got := answered(t, resp, err); strings.Contains(got, "500") || !strings.Contains(got, "JSONResponse ") {
				t.Errorf("answer with the directory writable = %s, want a success", got)
			}
		})
	}
}

// A database read that fails is no write that failed.
func TestAFailedReadOfTheRowsStaysInternal(t *testing.T) {
	f := newFixture(t)
	f.rich()
	ctx := auth.WithUser(context.Background(), db.User{ID: f.userID(), HouseholdID: f.hid})
	f.svc.tx = failingBeginner{Beginner: f.svc.tx}
	f.runScheduler()
	resp, err := NewHandlers(f.svc, fakeVerifier{}, noRenewal{}).TakeBackup(ctx, api.TakeBackupRequestObject{})
	if got, want := answered(t, resp, err), "api.TakeBackup500JSONResponse INTERNAL"; got != want {
		t.Errorf("answer = %s, want %s", got, want)
	}
}

type fullVolume struct{ after int }

var errFull = errors.New("no space left on device")

func (v *fullVolume) Write(p []byte) (int, error) {
	if len(p) > v.after {
		return 0, errFull
	}
	v.after -= len(p)
	return len(p), nil
}

// A volume that fills while a file is being staged is the volume's failure, and a
// stream that breaks is not.
func TestStagingTellsAFullVolumeFromABrokenStream(t *testing.T) {
	file := bytes.Repeat([]byte("afloat"), 40_000)
	_, err := copyTo(&fullVolume{after: 1 << 10}, bytes.NewReader(file), UploadMaxBytes)
	if !errors.Is(err, ErrWriteFailed) || !errors.Is(err, errFull) {
		t.Errorf("a full volume = %v, want ErrWriteFailed", err)
	}
	_, err = copyTo(io.Discard, io.MultiReader(bytes.NewReader(file), &failingReader{}), UploadMaxBytes)
	var source *SourceError
	if errors.Is(err, ErrWriteFailed) || !errors.As(err, &source) {
		t.Errorf("a broken stream = %v, want a SourceError", err)
	}
}

// The same, while an encrypted file is being opened.
func TestDecryptingTellsAFullVolumeFromABrokenStream(t *testing.T) {
	encrypted := sealed(t, bytes.Repeat([]byte("afloat"), 40_000), testPassphrase)
	err := decryptTo(context.Background(), &fullVolume{after: 1 << 10}, bytes.NewReader(encrypted), testPassphrase)
	if !errors.Is(err, ErrWriteFailed) || !errors.Is(err, errFull) {
		t.Errorf("a full volume = %v, want ErrWriteFailed", err)
	}
	broken := io.MultiReader(bytes.NewReader(encrypted[:len(encrypted)/2]), &failingReader{})
	err = decryptTo(context.Background(), io.Discard, broken, testPassphrase)
	var source *SourceError
	if errors.Is(err, ErrWriteFailed) || !errors.As(err, &source) {
		t.Errorf("a broken stream = %v, want a SourceError", err)
	}
}

type failingReader struct{}

func (*failingReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
