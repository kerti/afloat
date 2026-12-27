// Package fakes3 is the fake destination behind internal/offsite's Store seam,
// for the tests of the uploader, the settings routes and the conformance suite.
// It is its own package, not part of testutil, because testutil registers a SQLite
// function that the conformance suite's own database registers too.
package fakes3

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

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
	// modified is when each object was last written, as a listing says it. It is
	// the zero time for an object that was seeded without one, and while Clock is
	// nil.
	modified map[string]time.Time
	calls    []string
	// Clock stamps the objects a Put writes (their LastModified). A test hands it
	// the injected clock so a lifecycle rule's age can be stepped; nil leaves the
	// stamp zero.
	Clock func() time.Time
	// FailPut, FailList and FailGet, when set, answer the next calls of that kind
	// with the error until cleared.
	FailPut, FailList, FailGet error
	// PageSize is how many keys one page of the HTTP listing (Handler) holds; zero
	// is S3's 1000. A test that sets it small proves the client follows the
	// continuation tokens to the end.
	PageSize int
	// IgnorePrefix makes a listing answer every key whatever the prefix asked: a
	// destination that does not do what it was asked, which a reader must not
	// trust (the hostile listing of the off-site read path).
	IgnorePrefix bool
	// ListHook runs at the start of every List, before it answers: a test holds a
	// listing until its context ends, or ends the caller's context here. An error
	// it returns is the List's.
	ListHook func(ctx context.Context) error
	// PutHook runs at the start of every Put, before it stores anything: a test
	// blocks here to hold an upload in flight, or fails the nth.
	PutHook func(ctx context.Context, key string) error
	// GetHook runs at the start of every Get, before it answers: a test ends the
	// request's context here, to see what a request that ends while it waits is
	// answered. An error it returns is the Get's.
	GetHook func(ctx context.Context, key string) error
}

// New is an empty destination.
func New() *S3 { return &S3{objects: map[string][]byte{}, modified: map[string]time.Time{}} }

// The hosts Dial answers specially. Every other host is a working destination.
const (
	HostUnreachable = "unreachable.example.test"
	HostDenied      = "denied.example.test"
	HostMissing     = "missing.example.test"
	HostRefused     = "refused.example.test"
	HostBroken      = "broken.example.test"
	// The other five categories of the ten, each a destination whose every call
	// fails as the real client would have classified that answer. The
	// classification itself, from an HTTP status and an S3 code, is
	// internal/offsite's own suite: these hosts hand the seam the error that
	// suite proves it makes.
	HostUseHTTPS      = "usehttps.example.test"
	HostWrongRegion   = "wrongregion.example.test"
	HostClockSkew     = "clockskew.example.test"
	HostNotFound      = "notfound.example.test"
	HostBadPassphrase = "badpassphrase.example.test"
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
	case HostUseHTTPS:
		return failingStore{&offsite.Error{Category: offsite.CategoryUseHTTPS}}, nil
	case HostWrongRegion:
		return failingStore{&offsite.Error{Category: offsite.CategoryWrongRegion, Status: http.StatusMovedPermanently, Code: "PermanentRedirect"}}, nil
	case HostClockSkew:
		return failingStore{&offsite.Error{Category: offsite.CategoryClockSkew, Status: http.StatusForbidden, Code: "RequestTimeTooSkewed"}}, nil
	case HostNotFound:
		return failingStore{&offsite.Error{Category: offsite.CategoryNotFound, Status: http.StatusNotFound, Code: "NoSuchKey"}}, nil
	case HostBadPassphrase:
		return failingStore{&offsite.Error{Category: offsite.CategoryBadPassphrase}}, nil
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
	delete(f.modified, key)
}

// SeedAt is Seed with the instant a listing says the object was last written.
func (f *S3) SeedAt(key string, body []byte, at time.Time) {
	f.Seed(key, body)
	f.SetModified(key, at)
}

// SetModified changes the instant a listing says an object was last written.
func (f *S3) SetModified(key string, at time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modified[key] = at
}

// Reset empties the destination and the record of calls.
func (f *S3) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects = map[string][]byte{}
	f.modified = map[string]time.Time{}
	f.calls = nil
	f.FailPut, f.FailList, f.FailGet = nil, nil, nil
	f.ListHook, f.PutHook, f.GetHook = nil, nil, nil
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
	if f.Clock != nil {
		f.modified[key] = f.Clock()
	} else {
		delete(f.modified, key)
	}
	return nil
}

// Get implements offsite.Store.
func (f *S3) Get(ctx context.Context, key string) (*offsite.Object, error) {
	f.mu.Lock()
	hook := f.GetHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, key); err != nil {
			return nil, err
		}
	}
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
func (f *S3) List(ctx context.Context, opts offsite.ListOptions) ([]offsite.ObjectInfo, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "list "+opts.Prefix)
	hook := f.ListHook
	f.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.FailList != nil {
		return nil, f.FailList
	}
	var keys []string
	for k := range f.objects {
		if f.IgnorePrefix || strings.HasPrefix(k, opts.Prefix) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if opts.MaxKeys > 0 && len(keys) > opts.MaxKeys {
		keys = keys[:opts.MaxKeys]
	}
	if opts.MaxKeys <= 0 && opts.Limit > 0 && len(keys) > opts.Limit {
		return nil, &offsite.Error{Op: "ListObjectsV2", Category: offsite.CategoryOther, Status: http.StatusOK}
	}
	out := make([]offsite.ObjectInfo, 0, len(keys))
	for _, k := range keys {
		info := offsite.ObjectInfo{Key: k, Size: int64(len(f.objects[k])), LastModified: f.modified[k]}
		if opts.Accept != nil && !opts.Accept(info) {
			continue
		}
		out = append(out, info)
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

// Handler is the same destination as an S3 server over HTTP, path-style under
// /bucket, for a test that wants the real client (internal/offsite.Client) to talk
// to it: ListObjectsV2 in pages of PageSize with continuation tokens, GetObject
// and PutObject. It checks no signature. The objects, the record of calls and the
// failures are the ones the Store seam sees, so a test seeds and reads through the
// seam and lets the client use the wire.
func (f *S3) Handler(bucket string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/"+bucket)
		if !strings.HasPrefix(r.URL.Path, "/"+bucket) || (path != "" && !strings.HasPrefix(path, "/")) {
			s3Error(w, http.StatusNotFound, "NoSuchBucket")
			return
		}
		key := strings.TrimPrefix(path, "/")
		switch {
		case r.Method == http.MethodGet && key == "":
			f.serveList(w, r)
		case r.Method == http.MethodGet:
			obj, err := f.Get(r.Context(), key)
			if err != nil {
				s3Error(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			defer func() { _ = obj.Body.Close() }()
			w.Header().Set("Content-Length", strconv.FormatInt(obj.Size, 10))
			_, _ = io.Copy(w, obj.Body)
		case r.Method == http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				s3Error(w, http.StatusBadRequest, "IncompleteBody")
				return
			}
			if err := f.Put(r.Context(), key, bytes.NewReader(body), int64(len(body)), ""); err != nil {
				s3Error(w, http.StatusForbidden, "AccessDenied")
				return
			}
			w.WriteHeader(http.StatusOK)
		default:
			s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed")
		}
	})
}

func s3Error(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, "<Error><Code>"+code+"</Code></Error>")
}

type listBody struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool     `xml:"IsTruncated"`
	NextContinuationToken string   `xml:"NextContinuationToken,omitempty"`
	Contents              []listed `xml:"Contents"`
}

type listed struct {
	Key          string `xml:"Key"`
	Size         int64  `xml:"Size"`
	LastModified string `xml:"LastModified"`
}

// serveList answers one page: the keys under the prefix after the continuation
// token (the last key of the page before, which the client treats as opaque), at
// most max-keys and PageSize of them.
func (f *S3) serveList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f.mu.Lock()
	f.calls = append(f.calls, "list "+q.Get("prefix"))
	fail, size := f.FailList, f.PageSize
	var keys []string
	for k := range f.objects {
		if (f.IgnorePrefix || strings.HasPrefix(k, q.Get("prefix"))) && k > q.Get("continuation-token") {
			keys = append(keys, k)
		}
	}
	sizes := map[string]int64{}
	for _, k := range keys {
		sizes[k] = int64(len(f.objects[k]))
	}
	f.mu.Unlock()
	if fail != nil {
		s3Error(w, http.StatusInternalServerError, "InternalError")
		return
	}
	slices.Sort(keys)
	if size <= 0 {
		size = 1000
	}
	if n, err := strconv.Atoi(q.Get("max-keys")); err == nil && n > 0 {
		size = min(size, n)
	}
	body := listBody{}
	if len(keys) > size {
		keys = keys[:size]
		body.IsTruncated = true
		body.NextContinuationToken = keys[len(keys)-1]
	}
	for _, k := range keys {
		body.Contents = append(body.Contents, listed{Key: k, Size: sizes[k], LastModified: "2026-12-19T03:04:05.000Z"})
	}
	w.Header().Set("Content-Type", "application/xml")
	_ = xml.NewEncoder(w).Encode(body)
}
