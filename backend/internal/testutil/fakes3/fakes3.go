// Package fakes3 is the fake destination behind internal/offsite's Store seam,
// for the tests of the uploader, the settings routes and the conformance suite.
// It is its own package, not part of testutil, because testutil registers a SQLite
// function that the conformance suite's own database registers too.
package fakes3

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/kerti/afloat/backend/internal/offsite"
)

// S3 is the fake behind the off-site Store seam (put, get, list), shared by
// the tests of the uploader, the settings routes and the conformance suite, so
// that none of them ever connects anywhere. It is in-memory
// (the real client's paging, redirects and lost responses are internal/offsite's
// own tests), and a destination's name picks how it answers: the endpoint's host decides
// (see Dial), so a case can say "an unreachable destination" by writing one.
//
// There is no Delete here because the Store seam has none: the app never deletes
// anything off-site.
type S3 struct {
	mu      sync.Mutex
	objects map[string][]byte
	calls   []string
	// FailPut, FailList and FailGet, when set, answer the next calls of that kind
	// with the error until cleared.
	FailPut, FailList, FailGet error
	// PutHook runs at the start of every Put, before it stores anything: a test
	// blocks here to hold an upload in flight, or fails the nth.
	PutHook func(ctx context.Context, key string) error
}

// New is an empty destination.
func New() *S3 { return &S3{objects: map[string][]byte{}} }

// The hosts Dial answers specially. Every other host is a working destination.
const (
	HostUnreachable = "unreachable.example.test"
	HostDenied      = "denied.example.test"
	HostMissing     = "missing.example.test"
	HostRefused     = "refused.example.test"
	HostBroken      = "broken.example.test"
	// HostReadOnly lists and reads but is refused every write: a destination a
	// Household can save (the save only lists) whose connection test then says so.
	HostReadOnly = "readonly.example.test"
)

// Dial is a backup.Dialer: the destination the config names, whose behaviour the
// endpoint's host chooses. The configuration's secrets are never looked at or kept.
func (f *S3) Dial(cfg offsite.Config) (offsite.Store, error) {
	u, err := url.Parse(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	switch u.Hostname() {
	case HostUnreachable:
		return failingStore{&offsite.Error{Category: offsite.CategoryCannotConnect, Err: errors.New("no route to host")}}, nil
	case HostDenied:
		return failingStore{&offsite.Error{Category: offsite.CategoryAccessDenied, Status: http.StatusForbidden, Code: "AccessDenied"}}, nil
	case HostMissing:
		return failingStore{&offsite.Error{Category: offsite.CategoryBucketMissing, Status: http.StatusNotFound, Code: "NoSuchBucket"}}, nil
	case HostRefused:
		return failingStore{&offsite.Error{Category: offsite.CategoryAddressRefused}}, nil
	case HostReadOnly:
		return readOnlyStore{f}, nil
	case HostBroken:
		return failingStore{&offsite.Error{Category: offsite.CategoryOther, Status: http.StatusInternalServerError}}, nil
	}
	return f, nil
}

// Calls is what the fake was asked, in order: "put <key>", "get <key>", "list <prefix>".
func (f *S3) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Objects is the keys held, sorted.
func (f *S3) Objects() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for k := range f.objects {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// Object is the bytes held under key.
func (f *S3) Object(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	return slices.Clone(b), ok
}

// Seed holds an object as if another run had uploaded it.
func (f *S3) Seed(key string, body []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = slices.Clone(body)
}

// Reset empties the destination and the record of calls.
func (f *S3) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects = map[string][]byte{}
	f.calls = nil
	f.FailPut, f.FailList, f.FailGet, f.PutHook = nil, nil, nil, nil
}

// Put implements offsite.Store.
func (f *S3) Put(ctx context.Context, key string, body io.ReaderAt, size int64, _ string) error {
	f.mu.Lock()
	f.calls = append(f.calls, "put "+key)
	hook, fail := f.PutHook, f.FailPut
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, key); err != nil {
			return err
		}
	}
	if fail != nil {
		return fail
	}
	buf := make([]byte, size)
	if _, err := body.ReadAt(buf, 0); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = buf
	return nil
}

// Get implements offsite.Store.
func (f *S3) Get(_ context.Context, key string) (*offsite.Object, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "get "+key)
	if f.FailGet != nil {
		return nil, f.FailGet
	}
	b, ok := f.objects[key]
	if !ok {
		return nil, &offsite.Error{Op: "GetObject", Category: offsite.CategoryNotFound, Status: http.StatusNotFound, Code: "NoSuchKey"}
	}
	return &offsite.Object{Body: io.NopCloser(bytes.NewReader(b)), Size: int64(len(b))}, nil
}

// List implements offsite.Store.
func (f *S3) List(_ context.Context, opts offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "list "+opts.Prefix)
	if f.FailList != nil {
		return nil, f.FailList
	}
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, opts.Prefix) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if opts.MaxKeys > 0 && len(keys) > opts.MaxKeys {
		keys = keys[:opts.MaxKeys]
	}
	out := make([]offsite.ObjectInfo, 0, len(keys))
	for _, k := range keys {
		out = append(out, offsite.ObjectInfo{Key: k, Size: int64(len(f.objects[k]))})
	}
	return out, nil
}

// failingStore answers every call with one error, as a destination that is
// unreachable, refuses the keys or does not exist would.
type failingStore struct{ err error }

func (s failingStore) Put(context.Context, string, io.ReaderAt, int64, string) error { return s.err }
func (s failingStore) Get(context.Context, string) (*offsite.Object, error)          { return nil, s.err }
func (s failingStore) List(context.Context, offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	return nil, s.err
}

// readOnlyStore is a destination whose keys may list and get and not put.
type readOnlyStore struct{ *S3 }

func (s readOnlyStore) Put(context.Context, string, io.ReaderAt, int64, string) error {
	return &offsite.Error{Op: "PutObject", Category: offsite.CategoryAccessDenied, Status: http.StatusForbidden, Code: "AccessDenied"}
}
