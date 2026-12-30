package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/testutil/cheapscrypt"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// The read side of off-site storage (#328; ADR 0007, Off-site storage, D9 and
// O7): the listing, the pick, and the decryption into a staging file that nothing
// reaches the decoder from until it has ended cleanly. The destination is a fake
// behind the Store seam, or the real client over loopback http against the fake's
// own S3 handler where the wire matters (paging, the GET).

const (
	// An older generation's passphrase, which the Member types and no file ever
	// holds: it must be found in no log, error or answer.
	olderPassphrase = "the passphrase of an older generation"
	// The passphrase a test uses for an object it expects to fail to open.
	strayPassphrase = "a passphrase that opens nothing here"
)

// sealed is plain encrypted under pass, in the uploader's format.
func sealed(t *testing.T, plain []byte, pass string) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := cheapscrypt.Encrypt(context.Background(), &out, bytes.NewReader(plain), pass); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// seed puts the Backup e at the destination under key generation gen, locked with
// pass.
func (f *fixture) seed(e Entry, gen int, pass string) string {
	f.t.Helper()
	key := ObjectKey(e.Name, gen)
	f.s3.Seed(key, sealed(f.t, f.localBytes(e), pass))
	return key
}

// spy counts the files that reach the decoder. A stream that did not end cleanly
// must reach it never.
func (f *fixture) spy() *atomic.Int32 {
	f.t.Helper()
	var n atomic.Int32
	f.svc.decode = func(r io.Reader) (*File, error) {
		n.Add(1)
		return Decode(r)
	}
	return &n
}

// a Household with Backups, off-site saved at generation 1 (an empty bucket).
func (f *fixture) offsiteWithBackups(n int) []Entry {
	f.t.Helper()
	made := f.makeBackups(n)
	f.saveOffsite(f.goodSave())
	return made
}

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "offsite", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// ---- the listing ----

func TestTheListIsOneRowForEachBackupAtTheHighestGenerationPresent(t *testing.T) {
	f := newFixture(t)
	made := f.offsiteWithBackups(2) // generation 1 is the saved one
	older, newer := made[0], made[1]
	f.seed(older, 1, testPassphrase)
	f.seed(older, 2, testPassphrase)
	f.seed(newer, 1, testPassphrase)

	got, err := f.offsite().ListBackups(context.Background(), f.hid)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d rows, want one for each Backup: %+v", len(got), got)
	}
	if got[0].Name != newer.Name || got[0].Generation != 1 || !got[0].CurrentPassphrase {
		t.Errorf("row 0 = %+v, want the newer Backup at generation 1, the saved passphrase's", got[0])
	}
	if got[1].Name != older.Name || got[1].Generation != 2 || got[1].CurrentPassphrase {
		t.Errorf("row 1 = %+v, want the older Backup at its highest generation, 2, which is not the saved one", got[1])
	}
	if want := int64(len(sealed(t, f.localBytes(newer), "x"))); got[0].Size < want-64 || got[0].Size > want+64 {
		t.Errorf("size = %d, want about %d (the object's, as the destination listed it)", got[0].Size, want)
	}
}

// scriptedStore is a destination that says what a test scripts, whatever it is
// asked: a hostile listing that ignores the prefix, a GET that counts what it
// hands out.
type scriptedStore struct {
	listed  []offsite.ObjectInfo
	objects map[string][]byte
	// sizeOf is what Get claims an object's size is; absent is the true size.
	sizeOf map[string]int64
	gets   []string
	// served counts the bytes read from every body handed out.
	served atomic.Int64
}

func (s *scriptedStore) Put(context.Context, string, io.ReaderAt, int64, string) error {
	return errors.New("scripted store: no put")
}

func (s *scriptedStore) List(context.Context, offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	return s.listed, nil
}

func (s *scriptedStore) Get(_ context.Context, key string) (*offsite.Object, error) {
	s.gets = append(s.gets, key)
	body, ok := s.objects[key]
	if !ok {
		return nil, &offsite.Error{Op: "GetObject", Category: offsite.CategoryNotFound, Status: 404, Code: "NoSuchKey"}
	}
	size := int64(len(body))
	if lie, ok := s.sizeOf[key]; ok {
		size = lie
	}
	return &offsite.Object{Body: io.NopCloser(&countingReader{r: bytes.NewReader(body), n: &s.served}), Size: size}, nil
}

type countingReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// serviceOver is a service whose destination is s, whatever the settings say.
func (f *fixture) serviceOver(s offsite.Store) {
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
		OffsiteDir: f.offsiteDir, OffsiteDial: func(offsite.Config) (offsite.Store, error) { return s, nil },
	})
}

func TestAHostileListingIsIgnoredAndOnlyThisHouseholdsOwnObjectsAreRows(t *testing.T) {
	f := newFixture(t)
	made := f.offsiteWithBackups(1)
	own := made[0]
	good := ObjectKey(own.Name, 1)

	other := own.Name
	other.HouseholdID = uuid.MustParse("0192f0a0-0000-7000-8000-0000000000aa")
	preRestore := own.Name
	preRestore.Kind = KindPreRestore

	store := &scriptedStore{}
	for _, c := range []struct {
		key  string
		size int64
	}{
		{good, 100},
		{good, 100}, // listed twice
		{ObjectKey(other, 1), 100},
		{"../" + good, 100},
		{good + "/../x", 100},
		{"x/" + good, 100},
		{strings.Replace(good, ".k1.", ".k01.", 1), 100},
		{strings.Replace(good, ".k1.", ".k0.", 1), 100},
		{strings.ToUpper(good), 100},
		{ObjectKey(preRestore, 1), 100},
		{offsite.ProbeKey(f.hid.String()), 100},
		{ObjectPrefix(f.hid), 100},
		{"", 100},
		{ObjectKey(own.Name, 2), -1}, // a size no object has
	} {
		store.listed = append(store.listed, offsite.ObjectInfo{Key: c.key, Size: c.size})
	}
	f.serviceOver(store)

	got, err := f.offsite().ListBackups(context.Background(), f.hid)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != own.Name || got[0].Generation != 1 {
		t.Fatalf("rows = %+v, want exactly this Household's one Backup at generation 1", got)
	}
	if len(store.gets) != 0 {
		t.Errorf("a listing fetched %v", store.gets)
	}
}

func TestAPickIgnoresAHostileListingAndNeverFetchesAnotherHouseholdsObject(t *testing.T) {
	f := newFixture(t)
	own := f.offsiteWithBackups(1)[0]
	other := own.Name
	other.HouseholdID = uuid.MustParse("0192f0a0-0000-7000-8000-0000000000aa")

	store := &scriptedStore{objects: map[string][]byte{}}
	hostile := []string{ObjectKey(other, 9), "../" + ObjectKey(own.Name, 9), ObjectKey(own.Name, 9) + "/..", ObjectKey(own.Name, 0)}
	for _, k := range hostile {
		store.listed = append(store.listed, offsite.ObjectInfo{Key: k, Size: 10})
		store.objects[k] = []byte("not yours")
	}
	f.serviceOver(store)

	_, err := f.svc.InspectOffsite(context.Background(), f.who(), own.FileName(), nil)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("a listing with no object of this Backup's = %v, want ErrNotFound", err)
	}
	if len(store.gets) != 0 {
		t.Errorf("fetched %v out of a hostile listing", store.gets)
	}

	// A name that is another Household's, or is not a name, or is a pre-restore one
	// is the same single answer, before the destination is asked anything.
	for _, name := range []string{other.String(), "../" + own.FileName(), "nonsense"} {
		if _, err := f.svc.InspectOffsite(context.Background(), f.who(), name, nil); !errors.Is(err, ErrNotFound) {
			t.Errorf("InspectOffsite(%q) = %v, want ErrNotFound", name, err)
		}
	}
}

// The real client against the fake's own S3 handler: the listing is paged, the
// continuation tokens are followed to the end, and the object is fetched with a
// GET, then decrypted, previewed and restorable. The paging is the fake's, with a
// page of two keys.
func TestAPagedListingIsFollowedToTheEndAndAPickedObjectIsFetchedOverTheWire(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(3)
	f.s3.PageSize = 2
	srv := httptest.NewServer(f.s3.Handler("afloat-backups"))
	t.Cleanup(srv.Close)
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
		OffsiteDir: f.offsiteDir, OffsiteDial: DialS3, // the real client, over loopback http, which is allowed
	})
	in := f.goodSave()
	in.Endpoint = srv.URL
	f.saveOffsite(in)

	// Seven objects of this Household over four pages, and a neighbour's.
	var names []Name
	for i, e := range made {
		f.seed(e, 1, testPassphrase)
		names = append(names, e.Name)
		older := e.Name
		older.TakenAt = older.TakenAt.Add(-time.Duration(i+1) * time.Hour)
		names = append(names, older)
		f.s3.Seed(ObjectKey(older, 1), sealed(t, f.localBytes(e), testPassphrase))
	}
	extra := made[0].Name
	extra.TakenAt = extra.TakenAt.Add(-30 * time.Hour)
	names = append(names, extra)
	f.s3.Seed(ObjectKey(extra, 1), sealed(t, f.localBytes(made[0]), testPassphrase))
	neighbour := made[0].Name
	neighbour.HouseholdID = uuid.MustParse("0192f0a0-0000-7000-8000-0000000000bb")
	f.s3.Seed(ObjectKey(neighbour, 1), []byte("theirs"))

	before := f.lists()
	got, err := f.offsite().ListBackups(context.Background(), f.hid)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(names) {
		t.Fatalf("%d rows, want all %d of this Household's, across pages", len(got), len(names))
	}
	if pages := f.lists() - before; pages < 4 {
		t.Errorf("%d requests for a listing of %d objects at 2 a page, want at least 4", pages, len(names)+1)
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Name.TakenAt.Before(got[i].Name.TakenAt) {
			t.Errorf("rows %d and %d are not newest first", i-1, i)
		}
	}

	spy := f.spy()
	f.exec(`UPDATE pockets SET active = 0 WHERE household_id = ?1`, f.hid)
	preview, err := f.svc.InspectOffsite(context.Background(), f.who(), made[2].FileName(), nil)
	if err != nil {
		t.Fatalf("InspectOffsite over the wire: %v", err)
	}
	if spy.Load() != 1 || preview.Handle == "" {
		t.Errorf("decoder reached %d times, handle %q", spy.Load(), preview.Handle)
	}
}

// keptSpy is the real client with what each listing handed back counted: the keys
// the caller holds after the listing, which is what a hostile destination must
// not be able to make large.
type keptSpy struct {
	offsite.Store
	kept *atomic.Int64
}

func (k keptSpy) List(ctx context.Context, opts offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	out, err := k.Store.List(ctx, opts)
	k.kept.Add(int64(len(out)))
	return out, err
}

// hostileOverTheWire is a service whose destination is the fake's S3 handler, reached by
// the real client through keptSpy, with the destination ignoring every prefix.
func (f *fixture) hostileOverTheWire(t *testing.T) *atomic.Int64 {
	t.Helper()
	f.s3.PageSize = 100
	f.s3.IgnorePrefix = true
	srv := httptest.NewServer(f.s3.Handler("afloat-backups"))
	t.Cleanup(srv.Close)
	var kept atomic.Int64
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test",
		OffsiteDir: f.offsiteDir,
		OffsiteDial: func(cfg offsite.Config) (offsite.Store, error) {
			st, err := DialS3(cfg)
			return keptSpy{Store: st, kept: &kept}, err
		},
	})
	in := f.goodSave()
	in.Endpoint = srv.URL
	f.saveOffsite(in)
	return &kept
}

// Review R-a: a destination that ignores the prefix and lists thousands of keys
// is read page by page and none of what is not this Household's Backups is held:
// what the listing hands back is bounded by what is ours, not by what was sent.
func TestAHostileListingOfThousandsOfKeysIsNotHeldInMemory(t *testing.T) {
	f := newFixture(t)
	made := f.makeBackups(3)
	kept := f.hostileOverTheWire(t)
	for _, e := range made {
		f.seed(e, 1, testPassphrase)
	}
	junk := 0
	neighbour := made[0].Name
	neighbour.HouseholdID = uuid.MustParse("0192f0a0-0000-7000-8000-0000000000bb")
	for i := range 3000 {
		n := neighbour
		n.TakenAt = n.TakenAt.Add(-time.Duration(i+1) * time.Minute)
		f.s3.Seed(ObjectKey(n, 1), []byte("x"))
		f.s3.Seed(fmt.Sprintf("unrelated/%05d.bin", i), []byte("x"))
		junk += 2
	}
	// The save's own destination check already listed once.
	before := f.lists()

	got, err := f.offsite().ListBackups(context.Background(), f.hid)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("%d rows, want this Household's 3", len(got))
	}
	if pages := f.lists() - before; pages < junk/100 {
		t.Errorf("%d pages, want at least %d: the listing was not read to the end", pages, junk/100)
	}
	if kept.Load() != 3 {
		t.Errorf("the client handed back %d keys of %d sent, want only the 3 that are ours", kept.Load(), junk+3)
	}
}

// A pick asks for one Backup's own prefix, which holds a key for each generation,
// so it reads at most fetchKeyLimit keys: a destination that sends more is not
// answering, and the pick is an unreachable destination, with nothing fetched.
func TestAPickOfAHostileListingThatIgnoresThePrefixIsBoundedAndHoldsNothing(t *testing.T) {
	f := newFixture(t)
	e := f.makeBackups(1)[0]
	kept := f.hostileOverTheWire(t)
	f.seed(e, 1, testPassphrase)
	other := e.Name
	other.HouseholdID = uuid.MustParse("0192f0a0-0000-7000-8000-0000000000bb")
	for i := range 300 {
		n := other
		n.TakenAt = n.TakenAt.Add(-time.Duration(i+1) * time.Minute)
		f.s3.Seed(ObjectKey(n, 1), []byte("x"))
	}

	// Under the limit the object is found among the junk, and only it is held.
	if _, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil); err != nil {
		t.Fatalf("a pick among %d keys that ignore the prefix = %v, want a preview", 300, err)
	}
	if kept.Load() != 1 {
		t.Errorf("the pick's listing handed back %d keys, want only the one it asked for", kept.Load())
	}

	// Past the limit it stops reading.
	for i := range fetchKeyLimit {
		f.s3.Seed(fmt.Sprintf("unrelated/%05d.bin", i), []byte("x"))
	}
	before := f.lists()
	_, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	var un *UnreachableError
	if !errors.As(err, &un) || un.Reason != offsite.CategoryOther {
		t.Fatalf("a pick among %d keys = %v, want unreachable (failed)", 301+fetchKeyLimit, err)
	}
	if pages := f.lists() - before; pages > fetchKeyLimit/100+2 {
		t.Errorf("%d pages read, want it to stop at the limit (%d keys, 100 a page)", pages, fetchKeyLimit)
	}
	for _, c := range f.s3.Calls() {
		if strings.HasPrefix(c, "get ") && c != "get "+ObjectKey(e.Name, 1) {
			t.Errorf("fetched %q out of a hostile listing", c)
		}
	}
}

// ---- the pick: what reaches the decoder ----

func TestAnObjectIsDecryptedPreviewedAndRestoredLikeAStoredBackup(t *testing.T) {
	f := newFixture(t)
	f.rich()
	f.saveOffsite(f.goodSave())
	f.clock.Advance(time.Minute)
	e := f.takeStored()
	f.seed(e, 1, testPassphrase)
	want := f.hash(f.hid)

	stored, err := f.svc.InspectStored(context.Background(), f.who(), e.FileName())
	if err != nil {
		t.Fatal(err)
	}
	f.exec(`DELETE FROM expenses WHERE household_id = ?1`, f.hid)
	f.change(f.hid)

	spy := f.spy()
	in, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	if err != nil {
		t.Fatalf("InspectOffsite: %v", err)
	}
	if spy.Load() != 1 {
		t.Errorf("the decoder was reached %d times, want once, after the stream ended", spy.Load())
	}
	if in.Preview.Expenses.ComeBack == 0 || in.Preview.Pockets.Leave == 0 {
		t.Errorf("preview = %+v, want rows that come back and a Pocket that leaves", in.Preview)
	}
	if in.TakenAt != stored.TakenAt {
		t.Errorf("taken_at = %v, the stored one's is %v", in.TakenAt, stored.TakenAt)
	}
	if got := f.stagingFiles(); len(got) != 1 {
		t.Fatalf("staging files = %v, want the one handle's", got)
	} else if info, err := os.Stat(filepath.Join(f.dir, got[0])); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("staging file mode = %v, %v, want 0600", info, err)
	}
	if _, err := f.svc.Restore(context.Background(), f.who(), in.Handle); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got := f.hash(f.hid); got != want {
		t.Errorf("rows after a Restore from the destination hash %s, want the Backup's %s", got, want)
	}
}

// A valid object of this Household, under the right passphrase, copied to the
// destination under another Backup's name: the name's hash is not its rows', and
// it is refused as a stored Backup of that name is (ruled 23 Dec 2026, T1). The
// same bytes under their own name are fine, and an upload has no name to keep.
func TestAValidObjectUnderAnotherBackupsNameIsRefusedAsAStoredOneIs(t *testing.T) {
	f := newFixture(t)
	made := f.offsiteWithBackups(2)
	older, newer := made[0], made[1]
	if older.Name.Hash12 == newer.Name.Hash12 {
		t.Fatal("the two Backups have the same hash: the test needs different rows")
	}
	// The older Backup's bytes under the newer one's name, and under its own.
	f.s3.Seed(ObjectKey(newer.Name, 1), sealed(t, f.localBytes(older), testPassphrase))
	f.seed(older, 1, testPassphrase)

	spy := f.spy()
	_, err := f.svc.InspectOffsite(context.Background(), f.who(), newer.FileName(), nil)
	if !errors.Is(err, ErrUnreadable) {
		t.Fatalf("a valid object under another Backup's name = %v, want ErrUnreadable, the stored Backup's refusal", err)
	}
	if spy.Load() != 1 {
		t.Errorf("the decoder was reached %d times, want once: the hash is judged on the decoded rows", spy.Load())
	}
	if got := f.stagingFiles(); len(got) != 0 {
		t.Errorf("a refused pick left %v", got)
	}

	if _, err := f.svc.InspectOffsite(context.Background(), f.who(), older.FileName(), nil); err != nil {
		t.Errorf("the same bytes under their own name = %v, want a preview", err)
	}
	// An upload is not held to a name: it has none.
	if _, err := f.svc.InspectUpload(context.Background(), f.who(), bytes.NewReader(f.localBytes(older))); err != nil {
		t.Errorf("an upload of the same bytes = %v, want a preview", err)
	}
}

func TestATruncatedStreamAndAFlippedByteAreDamagedAndNothingReachesTheDecoder(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	whole := sealed(t, f.localBytes(e), testPassphrase)
	flipped := bytes.Clone(whole)
	flipped[len(flipped)-30] ^= 0x01
	cases := map[string][]byte{
		"truncated in the payload": whole[:len(whole)-40],
		"truncated in the header":  whole[:60],
		"a flipped byte":           flipped,
		"not an age file":          []byte("a text file somebody put here"),
		"empty":                    {},
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			f.s3.Seed(ObjectKey(e.Name, 1), body)
			spy := f.spy()
			before := f.files()

			_, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
			if !errors.Is(err, ErrDamaged) || !errors.Is(err, ErrUnreadable) {
				t.Fatalf("err = %v, want ErrDamaged, an ErrUnreadable", err)
			}
			if errors.Is(err, ErrWrongPassphrase) || errors.Is(err, ErrPassphraseRequired) {
				t.Errorf("damage was reported as a passphrase refusal: %v", err)
			}
			if spy.Load() != 0 {
				t.Errorf("the decoder was reached %d times by a stream that did not end cleanly", spy.Load())
			}
			if after := f.files(); strings.Join(after, "\n") != strings.Join(before, "\n") {
				t.Errorf("files before %v, after %v: a refused stream left something behind", before, after)
			}
		})
	}
}

func TestAWrongPassphraseIsNotDamageAndAnOlderGenerationAsksForItsOwn(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	// The object is of generation 1, locked with the passphrase of its day.
	f.seed(e, 1, olderPassphrase)
	// The Member has since changed the passphrase: generation 2 is the saved one.
	next := testPassphrase + " second"
	if got := f.setPassphrase(next); got.KeyGeneration != 2 {
		t.Fatalf("generation = %d, want 2", got.KeyGeneration)
	}
	spy := f.spy()

	_, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	if !errors.Is(err, ErrPassphraseRequired) || errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("the stored passphrase on an older generation's object = %v, want ErrPassphraseRequired", err)
	}
	if errors.Is(err, ErrUnreadable) || errors.Is(err, ErrDamaged) {
		t.Errorf("a passphrase refusal was reported as damage: %v", err)
	}
	// The route refuses an empty typed passphrase before this; asked anyway,
	// nothing was typed.
	empty := ""
	if _, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), &empty); !errors.Is(err, ErrPassphraseRequired) {
		t.Errorf("an empty passphrase = %v, want ErrPassphraseRequired", err)
	}
	wrong := strayPassphrase
	if _, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), &wrong); !errors.Is(err, ErrWrongPassphrase) {
		t.Errorf("a passphrase that does not open it = %v, want ErrWrongPassphrase", err)
	}
	if spy.Load() != 0 {
		t.Errorf("the decoder was reached %d times without a passphrase that opens the file", spy.Load())
	}

	given := olderPassphrase
	if _, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), &given); err != nil {
		t.Fatalf("the older generation's own passphrase = %v, want a preview", err)
	}
	if spy.Load() != 1 {
		t.Errorf("decoder reached %d times, want once", spy.Load())
	}
	// Used once and never stored: the settings file holds the new one and not the old.
	if file := f.readSettingsFile(); strings.Contains(file, olderPassphrase) {
		t.Errorf("a passphrase the Member typed for one pick is in the settings file")
	}
	// And the next pick, without it, asks again.
	if _, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil); !errors.Is(err, ErrPassphraseRequired) {
		t.Errorf("the pick after = %v, want it to ask for the passphrase again", err)
	}
}

func TestAnObjectThatAsksForMoreThanWorkFactor17IsRefusedAndSaysToUseAgeD(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	f.s3.Seed(ObjectKey(e.Name, 1), readTestdata(t, "cli-default-wf18.age"))
	spy := f.spy()

	_, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	if !errors.Is(err, ErrWorkFactor) {
		t.Fatalf("a work factor 18 object = %v, want ErrWorkFactor", err)
	}
	if !strings.Contains(err.Error(), "age -d") {
		t.Errorf("the refusal %q does not point at `age -d`", err)
	}
	if spy.Load() != 0 {
		t.Errorf("the decoder was reached")
	}
	// The same file as an upload.
	if _, err := f.svc.InspectUploadWith(context.Background(), f.who(), bytes.NewReader(readTestdata(t, "cli-default-wf18.age")), "golden vector passphrase"); !errors.Is(err, ErrWorkFactor) {
		t.Errorf("a work factor 18 upload = %v, want ErrWorkFactor", err)
	}
}

func TestAnObjectListedOverTheCapIsNeverFetched(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	f.seed(e, 1, testPassphrase)
	lowered(t, &UploadMaxBytes, 512)

	_, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	var tooLarge *TooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != LimitUploadBytes || tooLarge.Max != 512 {
		t.Fatalf("err = %v, want BACKUP_TOO_LARGE upload_bytes 512", err)
	}
	for _, c := range f.s3.Calls() {
		if strings.HasPrefix(c, "get ") {
			t.Errorf("an object over the cap was fetched: %s", c)
		}
	}
}

// A destination that lists a small size and serves a large body, as a hostile one
// can: the read stops at the cap, one byte over, and the stream is refused.
func TestACiphertextOverTheCapStopsBeingReadAtTheCap(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	const capBytes = 4096
	lowered(t, &UploadMaxBytes, capBytes)

	big := make([]byte, 256<<10)
	if _, err := rand.Read(big); err != nil {
		t.Fatal(err)
	}
	key := ObjectKey(e.Name, 1)
	body := sealed(t, big, testPassphrase)
	store := &scriptedStore{
		listed:  []offsite.ObjectInfo{{Key: key, Size: 100}},
		objects: map[string][]byte{key: body},
		sizeOf:  map[string]int64{key: -1}, // no Content-Length either
	}
	f.serviceOver(store)
	spy := f.spy()
	before := f.files()

	_, err := f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	var tooLarge *TooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Max != capBytes {
		t.Fatalf("err = %v, want BACKUP_TOO_LARGE at the cap", err)
	}
	if got := store.served.Load(); got > capBytes+1 {
		t.Errorf("%d bytes were read of an object %d long, want the read stopped at the cap (%d) and one byte", got, len(body), capBytes)
	}
	if spy.Load() != 0 {
		t.Errorf("the decoder was reached")
	}
	if after := f.files(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("files before %v, after %v", before, after)
	}
}

// A decompression bomb: a gzip that is a few dozen KiB and expands past 64 MiB,
// inside an age file that is cleanly small. The stream ends cleanly, so the
// decoder does read it, and its own count of the bytes it actually reads refuses
// it. Nothing is left behind.
func TestADecompressionBombThroughAgeAndGzipIsRefusedByTheExpandedCap(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	var bomb bytes.Buffer
	zw, err := gzip.NewWriterLevel(&bomb, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for range 65 {
		if _, err := zw.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if bomb.Len() > 1<<20 {
		t.Fatalf("the bomb is %d bytes, not small", bomb.Len())
	}
	f.s3.Seed(ObjectKey(e.Name, 1), sealed(t, bomb.Bytes(), testPassphrase))
	spy := f.spy()
	before := f.files()

	_, err = f.svc.InspectOffsite(context.Background(), f.who(), e.FileName(), nil)
	var tooLarge *TooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != LimitExpandedBytes {
		t.Fatalf("err = %v, want BACKUP_TOO_LARGE expanded_bytes", err)
	}
	if spy.Load() != 1 {
		t.Errorf("decoder reached %d times, want once: the stream ended cleanly and the decoder's own cap refused it", spy.Load())
	}
	if after := f.files(); strings.Join(after, "\n") != strings.Join(before, "\n") {
		t.Errorf("files before %v, after %v", before, after)
	}
}

// ---- the same code, for an uploaded .age file ----

func TestAnUploadedAgeFileIsToldByItsFirstBytesAndOpenedWithItsPassphrase(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	plain := f.localBytes(e)
	encrypted := sealed(t, plain, olderPassphrase)
	spy := f.spy()

	if _, err := f.svc.InspectUploadWith(context.Background(), f.who(), bytes.NewReader(encrypted), olderPassphrase); err != nil {
		t.Fatalf("an .age upload with its passphrase = %v", err)
	}
	if spy.Load() != 1 {
		t.Errorf("decoder reached %d times, want once", spy.Load())
	}
	if _, err := f.svc.InspectUploadWith(context.Background(), f.who(), bytes.NewReader(plain), olderPassphrase); err != nil {
		t.Errorf("a plain upload with a passphrase = %v, want it ignored", err)
	}
	for name, tc := range map[string]struct {
		pass string
		want error
	}{
		"no":    {"", ErrPassphraseRequired},
		"wrong": {strayPassphrase, ErrWrongPassphrase},
	} {
		if _, err := f.svc.InspectUploadWith(context.Background(), f.who(), bytes.NewReader(encrypted), tc.pass); !errors.Is(err, tc.want) {
			t.Errorf("%s passphrase = %v, want %v", name, err, tc.want)
		}
	}
	if _, err := f.svc.InspectUploadWith(context.Background(), f.who(), bytes.NewReader(encrypted[:len(encrypted)-40]), olderPassphrase); !errors.Is(err, ErrDamaged) {
		t.Errorf("a truncated .age upload = %v, want ErrDamaged", err)
	}
	// A file that merely starts like age's own line and is not one is damage too.
	if _, err := f.svc.InspectUploadWith(context.Background(), f.who(), strings.NewReader(ageMagic+"x"), olderPassphrase); !errors.Is(err, ErrDamaged) {
		t.Errorf("a false .age header = %v, want ErrDamaged", err)
	}
	if spy.Load() != 2 {
		t.Errorf("decoder reached %d times in all, want twice (the two files that were whole)", spy.Load())
	}
}

func TestADecryptedFileIsMadeWithTheGoldenVectorAndOnlyInTheGivenDirectory(t *testing.T) {
	dir := t.TempDir()
	golden := readTestdata(t, "golden.txt")
	path, err := DecryptToFile(context.Background(), dir, "decrypted-*", bytes.NewReader(readTestdata(t, "golden-wf17.age")), "golden vector passphrase")
	if err != nil {
		t.Fatalf("the golden vector made by the real age tool: %v", err)
	}
	if filepath.Dir(path) != dir {
		t.Errorf("the file is %s, want it in %s", path, dir)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v, want 0600", info, err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, golden) {
		t.Errorf("decrypted to %q, %v, want golden.txt's bytes", got, err)
	}

	// Every refusal leaves the directory as it was.
	for name, tc := range map[string]struct {
		src  io.Reader
		pass string
		want error
	}{
		"wrong passphrase": {bytes.NewReader(readTestdata(t, "golden-wf17.age")), strayPassphrase, ErrWrongPassphrase},
		"no passphrase":    {bytes.NewReader(readTestdata(t, "golden-wf17.age")), "", ErrPassphraseRequired},
		"work factor 18":   {bytes.NewReader(readTestdata(t, "cli-default-wf18.age")), "golden vector passphrase", ErrWorkFactor},
	} {
		if _, err := DecryptToFile(context.Background(), dir, "decrypted-*", tc.src, tc.pass); !errors.Is(err, tc.want) {
			t.Errorf("%s = %v, want %v", name, err, tc.want)
		}
	}
	if des, _ := os.ReadDir(dir); len(des) != 1 {
		t.Errorf("%d files in the directory, want only the one that decrypted", len(des))
	}

	// The source failing is the source's, not the file's.
	boom := errors.New("the stream broke")
	if _, err := DecryptToFile(context.Background(), dir, "decrypted-*", io.MultiReader(bytes.NewReader(readTestdata(t, "golden-wf17.age")[:80]), errReader{boom}), "golden vector passphrase"); !errors.Is(err, boom) {
		t.Errorf("a broken source = %v, want its own error", err)
	} else {
		var src *SourceError
		if !errors.As(err, &src) {
			t.Errorf("a broken source = %T, want a *SourceError", err)
		}
	}
	// A cancelled context stops it, and is not damage.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DecryptToFile(ctx, dir, "decrypted-*", bytes.NewReader(readTestdata(t, "golden-wf17.age")), "golden vector passphrase"); !errors.Is(err, context.Canceled) || errors.Is(err, ErrDamaged) {
		t.Errorf("a cancelled context = %v, want context.Canceled", err)
	}
	if des, _ := os.ReadDir(dir); len(des) != 1 {
		t.Errorf("%d files in the directory after the refusals, want 1", len(des))
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// ---- off-site is off ----

func TestListingAndPickingAnswerOffForNoSettingsAndForAnUnreadableFileAlike(t *testing.T) {
	f := newFixture(t)
	e := f.makeBackups(1)[0]
	ctx := context.Background()
	for name, setup := range map[string]func(){
		"no settings": func() {},
		"an unreadable settings file": func() {
			if err := os.MkdirAll(f.offsiteDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f.settingsFile(), []byte("{not json"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			setup()
			if _, err := f.offsite().ListBackups(ctx, f.hid); !IsOff(err) {
				t.Errorf("ListBackups = %v, want off", err)
			}
			if _, err := f.svc.InspectOffsite(ctx, f.who(), e.FileName(), nil); !IsOff(err) {
				t.Errorf("InspectOffsite = %v, want off", err)
			}
			if _, err := f.offsite().Test(ctx, f.hid); !IsOff(err) {
				t.Errorf("Test = %v, want off, as the connection test answers it", err)
			}
		})
	}
	if got := len(f.s3.Calls()); got != 0 {
		t.Errorf("the destination was asked %v with no usable settings", f.s3.Calls())
	}
}

func TestAnUnreachableDestinationAndAMissingObjectAreTheirOwnAnswers(t *testing.T) {
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	ctx := context.Background()

	if _, err := f.svc.InspectOffsite(ctx, f.who(), e.FileName(), nil); !errors.Is(err, ErrNotFound) {
		t.Errorf("an object the destination does not hold = %v, want ErrNotFound", err)
	}

	in := f.goodSave()
	in.Endpoint = "https://" + "readonly.example.test"
	f.saveOffsite(in)
	f.seed(e, 2, testPassphrase)
	if _, err := f.svc.InspectOffsite(ctx, f.who(), e.FileName(), nil); err != nil {
		t.Errorf("a read-only destination still reads: %v", err)
	}

	for host, reason := range map[string]offsite.Category{
		fakes3.HostUnreachable: offsite.CategoryCannotConnect, fakes3.HostDenied: offsite.CategoryAccessDenied,
		fakes3.HostMissing: offsite.CategoryBucketMissing, fakes3.HostRefused: offsite.CategoryAddressRefused,
		fakes3.HostBroken: offsite.CategoryOther, fakes3.HostUseHTTPS: offsite.CategoryUseHTTPS,
		fakes3.HostWrongRegion: offsite.CategoryWrongRegion, fakes3.HostClockSkew: offsite.CategoryClockSkew,
		fakes3.HostNotFound: offsite.CategoryNotFound, fakes3.HostBadPassphrase: offsite.CategoryBadPassphrase,
	} {
		set := offsite.Settings{
			Endpoint: "https://" + host, Bucket: "afloat-backups", Region: "auto", PathStyle: true,
			AccessKey: testAccessKey, SecretKey: testSecretKey, Passphrase: testPassphrase, KeyGeneration: 1,
		}
		if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), set); err != nil {
			t.Fatal(err)
		}
		var un *UnreachableError
		if _, err := f.offsite().ListBackups(ctx, f.hid); !errors.As(err, &un) || un.Reason != reason {
			t.Errorf("%s: ListBackups = %v, want unreachable (%s)", host, err, reason)
		}
		if _, err := f.svc.InspectOffsite(ctx, f.who(), e.FileName(), nil); !errors.As(err, &un) || un.Reason != reason {
			t.Errorf("%s: InspectOffsite = %v, want unreachable (%s)", host, err, reason)
		}
	}
}

// ---- the passphrase is nowhere ----

func TestNoPassphraseReachesALogOrAnError(t *testing.T) {
	logs := captureLogs(t)
	f := newFixture(t)
	e := f.offsiteWithBackups(1)[0]
	f.seed(e, 1, olderPassphrase)
	next := testPassphrase + " second"
	f.setPassphrase(next)

	var seen []string
	note := func(err error) {
		if err != nil {
			seen = append(seen, err.Error())
		}
	}
	ctx := context.Background()
	older, stray := olderPassphrase, strayPassphrase
	_, err := f.svc.InspectOffsite(ctx, f.who(), e.FileName(), nil)
	note(err)
	_, err = f.svc.InspectOffsite(ctx, f.who(), e.FileName(), &stray)
	note(err)
	_, err = f.svc.InspectOffsite(ctx, f.who(), e.FileName(), &older)
	note(err)

	whole := sealed(t, f.localBytes(e), older)
	f.s3.Seed(ObjectKey(e.Name, 5), whole[:len(whole)-40])
	_, err = f.svc.InspectOffsite(ctx, f.who(), e.FileName(), &older)
	note(err)
	_, err = f.svc.InspectUploadWith(ctx, f.who(), bytes.NewReader(whole), stray)
	note(err)
	_, err = f.svc.InspectUploadWith(ctx, f.who(), bytes.NewReader(whole[:len(whole)-40]), older)
	note(err)
	_, err = f.svc.InspectUploadWith(ctx, f.who(), bytes.NewReader(readTestdata(t, "cli-default-wf18.age")), older)
	note(err)
	_, err = DecryptToFile(ctx, f.dir, "x-*", bytes.NewReader(whole), "")
	note(err)

	// A provider that echoes what it was sent, on the real client.
	srv := echoingProvider(t, 403)
	f.svc = f.newService(Deps{
		Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Dir: f.dir, Now: f.clock.Now, AppVersion: "test", OffsiteDir: f.offsiteDir,
	})
	set := offsite.Settings{
		Endpoint: srv.URL, Bucket: "afloat-backups", Region: "auto", PathStyle: true,
		AccessKey: testAccessKey, SecretKey: testSecretKey, Passphrase: testPassphrase, KeyGeneration: 1,
	}
	if err := offsite.NewSettingsFile(f.offsiteDir).Set(f.hid.String(), set); err != nil {
		t.Fatal(err)
	}
	_, err = f.offsite().ListBackups(ctx, f.hid)
	note(err)
	_, err = f.svc.InspectOffsite(ctx, f.who(), e.FileName(), &older)
	note(err)

	text := logs.String() + strings.Join(seen, "\n")
	for _, secret := range []string{olderPassphrase, strayPassphrase, testPassphrase, next, testAccessKey, testSecretKey} {
		if strings.Contains(text, secret) {
			t.Errorf("%q reached a log or an error: %s", secret, text)
		}
	}
	if len(seen) < 8 {
		t.Errorf("only %d of the refusals were exercised", len(seen))
	}
	if got := fmt.Sprint(seen); !strings.Contains(got, "age -d") {
		t.Errorf("no refusal pointed at `age -d`: %s", got)
	}
}
