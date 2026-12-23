// Adapted from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/probe_test.go).
// Afloat: the probe key is per Household and the check answers each of the three
// calls on its own (see probe.go); memStore, the fake behind the Store seam, is
// Uruni's. Uruni is not changed by this copy; a fix there is ported by hand
// (ADR 0007, Q9).

package offsite

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

// memStore is an in-memory Store: what the connection test is run against, and the
// shape of the fake the HTTP tests use.
type memStore struct {
	mu      sync.Mutex
	objects map[string][]byte
	putErr  error
	listErr error
	getErr  error
	// afterPut, when set, replaces what a later Get returns.
	afterPut func(key string, body []byte) []byte
	calls    []string
}

func newMemStore() *memStore { return &memStore{objects: map[string][]byte{}} }

func (m *memStore) Put(_ context.Context, key string, body io.ReaderAt, size int64, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "put "+key)
	if m.putErr != nil {
		return m.putErr
	}
	buf := make([]byte, size)
	if _, err := body.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if m.afterPut != nil {
		buf = m.afterPut(key, buf)
	}
	m.objects[key] = buf
	return nil
}

func (m *memStore) Get(_ context.Context, key string) (*Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "get "+key)
	if m.getErr != nil {
		return nil, m.getErr
	}
	b, ok := m.objects[key]
	if !ok {
		return nil, &Error{Op: opGet, Category: CategoryNotFound, Status: 404, Code: "NoSuchKey"}
	}
	return &Object{Body: io.NopCloser(bytes.NewReader(b)), Size: int64(len(b))}, nil
}

func (m *memStore) List(_ context.Context, opts ListOptions) ([]ObjectInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, "list")
	if m.listErr != nil {
		return nil, m.listErr
	}
	var out []ObjectInfo
	for k, v := range m.objects {
		if strings.HasPrefix(k, opts.Prefix) {
			out = append(out, ObjectInfo{Key: k, Size: int64(len(v))})
		}
	}
	if opts.MaxKeys > 0 && len(out) > opts.MaxKeys {
		out = out[:opts.MaxKeys]
	}
	return out, nil
}

const testProbeKey = "afloat-0192f0a0-0000-7000-8000-000000000001-connection-test.age"

func TestProbeKeyIsPerHouseholdAndNeverReadsAsABackupObject(t *testing.T) {
	a := ProbeKey("0192f0a0-0000-7000-8000-000000000001")
	b := ProbeKey("0192f0a0-0000-7000-8000-000000000002")
	if a == b {
		t.Fatalf("two Households share the probe %q", a)
	}
	if a != testProbeKey {
		t.Errorf("probe key = %q, want %q", a, testProbeKey)
	}
	if strings.Contains(a, ".json.gz") || strings.Contains(a, ".k1.") {
		t.Errorf("probe key %q reads as a Backup object", a)
	}
}

func TestCheckConnectionWritesListsReadsAndDecryptsTheProbe(t *testing.T) {
	m := newMemStore()
	c := CheckConnection(context.Background(), m, testProbeKey, goodPassphrase)
	if !c.Passed() {
		t.Fatalf("check = %+v", c)
	}
	if got := strings.Join(m.calls, ","); got != "put "+testProbeKey+",list,get "+testProbeKey {
		t.Errorf("calls = %s, want put, list, get of %s", got, testProbeKey)
	}
	// What sits in the bucket is age, openable with the passphrase, and it is the
	// same object every time: the second run overwrites.
	var plain bytes.Buffer
	if err := Decrypt(context.Background(), &plain, bytes.NewReader(m.objects[testProbeKey]), goodPassphrase, probeMaxPlain); err != nil {
		t.Fatalf("the probe does not open with the passphrase: %v", err)
	}
	if c := CheckConnection(context.Background(), m, testProbeKey, goodPassphrase); !c.Passed() {
		t.Fatalf("second check = %+v", c)
	}
	if len(m.objects) != 1 {
		t.Errorf("bucket holds %d objects after two runs, want the one probe", len(m.objects))
	}
}

func TestCheckConnectionAnswersACategoryForEachFailingStep(t *testing.T) {
	denied := &Error{Op: opPut, Category: CategoryAccessDenied, Status: 403, Code: "AccessDenied"}
	cases := []struct {
		name           string
		setup          func(*memStore)
		put, list, get Category // "" means it passed
	}{
		{"put refused", func(m *memStore) { m.putErr = denied }, CategoryAccessDenied, "", CategoryOther},
		{"list refused", func(m *memStore) {
			m.listErr = &Error{Op: opList, Category: CategoryAccessDenied, Status: 403}
		}, "", CategoryAccessDenied, ""},
		{"get refused", func(m *memStore) {
			m.getErr = &Error{Op: opGet, Category: CategoryNotFound, Status: 404}
		}, "", "", CategoryNotFound},
		{"bucket missing", func(m *memStore) {
			m.putErr = &Error{Op: opPut, Category: CategoryBucketMissing, Status: 404}
			m.listErr = &Error{Op: opList, Category: CategoryBucketMissing, Status: 404}
		}, CategoryBucketMissing, CategoryBucketMissing, CategoryOther},
		{"the object read back opens under another passphrase", func(m *memStore) {
			m.afterPut = func(_ string, _ []byte) []byte {
				var other bytes.Buffer
				_ = Encrypt(context.Background(), &other, strings.NewReader("x"), "some other passphrase")
				return other.Bytes()
			}
		}, "", "", CategoryBadPassphrase},
		{"the object read back is not age at all", func(m *memStore) {
			m.afterPut = func(string, []byte) []byte { return []byte("<html>captive portal</html>") }
		}, "", "", CategoryOther},
		{"the object read back is another valid file", func(m *memStore) {
			m.afterPut = func(string, []byte) []byte {
				var other bytes.Buffer
				_ = Encrypt(context.Background(), &other, strings.NewReader("an older probe"), goodPassphrase)
				return other.Bytes()
			}
		}, "", "", CategoryOther},
	}
	category := func(err error) Category {
		if err == nil {
			return ""
		}
		return CategoryOf(err)
	}
	for _, c := range cases {
		m := newMemStore()
		c.setup(m)
		got := CheckConnection(context.Background(), m, testProbeKey, goodPassphrase)
		if category(got.Put) != c.put || category(got.List) != c.list || category(got.Get) != c.get {
			t.Errorf("%s: put/list/get = %q/%q/%q, want %q/%q/%q (%+v)", c.name,
				category(got.Put), category(got.List), category(got.Get), c.put, c.list, c.get, got)
		}
		if got.Passed() {
			t.Errorf("%s: passed", c.name)
		}
	}
}

// The three permissions are judged on their own: a failed write does not stop the
// listing, and the read-back is not tried when there is nothing to read back.
func TestCheckConnectionListsEvenWhenThePutFailedAndDoesNotReadBack(t *testing.T) {
	m := newMemStore()
	m.putErr = &Error{Op: opPut, Category: CategoryCannotConnect}
	got := CheckConnection(context.Background(), m, testProbeKey, goodPassphrase)
	if want := "put " + testProbeKey + ",list"; strings.Join(m.calls, ",") != want {
		t.Errorf("calls after a failed put = %s, want %s", strings.Join(m.calls, ","), want)
	}
	if !errors.Is(got.Get, ErrNotTried) {
		t.Errorf("get = %v, want ErrNotTried", got.Get)
	}
}

func TestCheckConnectionHonoursACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := newMemStore()
	got := CheckConnection(ctx, m, testProbeKey, goodPassphrase)
	if !errors.Is(got.Put, context.Canceled) || !errors.Is(got.List, context.Canceled) || !errors.Is(got.Get, context.Canceled) {
		t.Errorf("check = %+v, want context.Canceled for each", got)
	}
	if len(m.calls) != 0 {
		t.Errorf("a cancelled test still made calls: %v", m.calls)
	}
}

func TestCategoryOf(t *testing.T) {
	cases := []struct {
		err  error
		want Category
	}{
		{&Error{Category: CategoryWrongRegion}, CategoryWrongRegion},
		{&Error{Category: Category("made up")}, CategoryOther},
		{ErrWrongPassphrase, CategoryBadPassphrase},
		{ErrDamaged, CategoryOther},
		{errors.New("anything"), CategoryOther},
	}
	for _, c := range cases {
		if got := CategoryOf(c.err); got != c.want {
			t.Errorf("CategoryOf(%v) = %s, want %s", c.err, got, c.want)
		}
	}
}
