package backup

import (
	"bytes"
	"context"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// The tests of this package encrypt at a cheap scrypt work factor
// (fixture.newService): under the race detector a real derivation costs over a
// second, and nearly none of them asks anything of its strength. These are the
// ones that hold production to its factor.

// workFactor is the log2 N in an age passphrase file's header:
// "-> scrypt <salt> <factor>".
func workFactor(t *testing.T, sealed []byte) int {
	t.Helper()
	for _, line := range strings.SplitN(string(sealed[:min(len(sealed), 512)]), "\n", 4) {
		if fields := strings.Fields(line); len(fields) == 4 && fields[0] == "->" && fields[1] == "scrypt" {
			n, err := strconv.Atoi(fields[3])
			if err != nil {
				t.Fatalf("stanza %q: %v", line, err)
			}
			return n
		}
	}
	t.Fatalf("no scrypt stanza in %q", sealed[:min(len(sealed), 80)])
	return 0
}

func sameFunc(a, b any) bool { return reflect.ValueOf(a).Pointer() == reflect.ValueOf(b).Pointer() }

func TestWithNothingSetABackupLeavesTheServerAtTheProductionWorkFactor(t *testing.T) {
	if offsite.ScryptWorkFactor != 17 {
		t.Fatalf("ScryptWorkFactor = %d, want 17", offsite.ScryptWorkFactor)
	}
	if o := NewOffsite(OffsiteDeps{Dir: t.TempDir()}); !sameFunc(o.encrypt, offsite.Encrypt) {
		t.Error("NewOffsite's encryption is not offsite.Encrypt")
	}

	f := newFixture(t)
	// NewService as serve calls it, with nothing put in after.
	f.svc = NewService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Check: f.tdb.QuickCheck, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
		OffsiteDir: f.offsiteDir, OffsiteDial: f.s3.Dial,
	})
	if !sameFunc(f.svc.offsite.encrypt, offsite.Encrypt) {
		t.Fatal("NewService's encryption is not offsite.Encrypt")
	}
	m := &fakeMailer{}
	f.svc.ConfigureMail(MailConfig{Mailer: m, MaxAttachmentBytes: bigEnough})
	e := f.makeBackups(1)[0]
	f.saveOffsite(f.goodSave())

	f.runUploader()
	uploaded, ok := f.s3.Object(ObjectKey(e.Name, 1))
	if !ok {
		t.Fatalf("nothing uploaded: %v", f.s3.Objects())
	}
	if _, err := f.svc.SendNow(context.Background(), f.hid, f.userID()); err != nil {
		t.Fatal(err)
	}
	if check, err := f.offsite().Test(context.Background(), f.hid); err != nil || !check.Passed() {
		t.Fatalf("connection test = %+v, %v", check, err)
	}
	probe, ok := f.s3.Object(offsite.ProbeKey(f.hid.String()))
	if !ok {
		t.Fatalf("no probe: %v", f.s3.Objects())
	}

	for what, sealed := range map[string][]byte{"the upload": uploaded, "the mailed file": m.all()[0].file, "the probe": probe} {
		if got := workFactor(t, sealed); got != 17 {
			t.Errorf("%s was encrypted at work factor %d, want 17", what, got)
		}
		if what != "the probe" {
			if err := offsite.Decrypt(context.Background(), io.Discard, bytes.NewReader(sealed), testPassphrase, 64<<20); err != nil {
				t.Errorf("%s does not open: %v", what, err)
			}
		}
	}
}

// And the seam does what it is for: a fixture's Service is not at that factor.
func TestAFixturesServiceEncryptsAtACheapWorkFactorThatStillOpens(t *testing.T) {
	f := newFixture(t)
	e := f.makeBackups(1)[0]
	f.saveOffsite(f.goodSave())
	f.runUploader()
	obj, ok := f.s3.Object(ObjectKey(e.Name, 1))
	if !ok {
		t.Fatal("nothing uploaded")
	}
	if got := workFactor(t, obj); got >= 17 {
		t.Errorf("work factor = %d, want a cheap one", got)
	}
	var plain bytes.Buffer
	if err := offsite.Decrypt(context.Background(), &plain, bytes.NewReader(obj), testPassphrase, 64<<20); err != nil || !bytes.Equal(plain.Bytes(), f.localBytes(e)) {
		t.Errorf("does not open to the Backup: %v", err)
	}
}
