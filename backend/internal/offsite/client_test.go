// Copied from kerti/uruni@c3962e78e2758cbdc2c157f04f48b5d035ad98fb (internal/offsite/client_test.go).
// Unchanged except where "Afloat:" comments or the package's provenance note say otherwise.
// Uruni is not changed by this copy; a fix there is ported by hand (ADR 0007, Q9).

package offsite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testAccess = "AKIATESTACCESSKEY"
	testSecret = "testSecretKeyDoNotLeak/0123456789" // gitleaks:allow - a fake test key
	testBucket = "uruni-backups"
)

// secretMessage stands in for the provider's free-text Message. It must never
// reach an error string.
const secretMessage = "PROVIDER-MESSAGE-the-key-you-sent-is-bad-request-id-9f3"

func newTestClient(t *testing.T, h http.Handler, mod func(*Config)) (*Client, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h) // loopback over http: allowed by the policy
	t.Cleanup(srv.Close)
	cfg := Config{
		Endpoint:      srv.URL,
		Bucket:        testBucket,
		Region:        "eu-west-1",
		PathStyle:     true,
		AccessKey:     testAccess,
		SecretKey:     testSecret,
		HeaderTimeout: 2 * time.Second,
		StallTimeout:  2 * time.Second,
		Now:           exampleTime,
	}
	if mod != nil {
		mod(&cfg)
	}
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c, srv
}

func sumHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// verifyWire re-derives the signature from what the server actually received and
// compares it with the Authorization header, so a path or query encoded
// differently on the wire than in the canonical request fails here.
func verifyWire(t *testing.T, r *http.Request, region string) {
	t.Helper()
	auth := r.Header.Get("Authorization")
	const signedPrefix = "SignedHeaders="
	i := strings.Index(auth, signedPrefix)
	if i < 0 {
		t.Errorf("no SignedHeaders in %q", auth)
		return
	}
	signed := auth[i+len(signedPrefix):]
	signed = signed[:strings.Index(signed, ",")]
	if signed != "host;x-amz-content-sha256;x-amz-date" {
		t.Errorf("signed headers = %q, want exactly host, x-amz-content-sha256, x-amz-date", signed)
	}
	u := &url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path, RawQuery: r.URL.RawQuery}
	req, _ := http.NewRequest(r.Method, u.String(), nil)
	signRequest(req, credentials{testAccess, testSecret}, region, r.Header.Get("X-Amz-Content-Sha256"), exampleTime())
	if got := req.Header.Get("Authorization"); got != auth {
		t.Errorf("signature does not verify against the received request:\n got %s\nwant %s", auth, got)
	}
}

func TestNewValidation(t *testing.T) {
	base := Config{Endpoint: "https://s3.example.com", Bucket: "my-bucket", Region: "auto", AccessKey: "a", SecretKey: "s"}
	tests := []struct {
		name string
		mod  func(*Config)
		ok   bool
	}{
		{"valid virtual-hosted", func(*Config) {}, true},
		{"valid path-style ip", func(c *Config) { c.Endpoint = "http://10.0.0.5:9000"; c.PathStyle = true }, true},
		{"ip endpoint needs path-style", func(c *Config) { c.Endpoint = "http://10.0.0.5:9000" }, false},
		{"ftp scheme", func(c *Config) { c.Endpoint = "ftp://s3.example.com" }, false},
		{"no scheme", func(c *Config) { c.Endpoint = "s3.example.com" }, false},
		{"endpoint with path", func(c *Config) { c.Endpoint = "https://s3.example.com/x" }, false},
		{"endpoint with userinfo", func(c *Config) { c.Endpoint = "https://u:p@s3.example.com" }, false},
		{"bucket too short", func(c *Config) { c.Bucket = "ab" }, false},
		{"bucket upper case", func(c *Config) { c.Bucket = "My-Bucket" }, false},
		{"bucket with slash", func(c *Config) { c.Bucket = "a/b-bucket" }, false},
		{"bucket with double dot", func(c *Config) { c.Bucket = "my..bucket" }, false},
		{"no region", func(c *Config) { c.Region = "" }, false},
		{"no access key", func(c *Config) { c.AccessKey = "" }, false},
		{"no secret key", func(c *Config) { c.SecretKey = "" }, false},
		{"access key with a trailing newline", func(c *Config) { c.AccessKey = "AKIA123\n" }, false},
		{"access key with a leading space", func(c *Config) { c.AccessKey = " AKIA123" }, false},
		{"secret key with an inner space", func(c *Config) { c.SecretKey = "abc def" }, false},
		{"secret key with a tab", func(c *Config) { c.SecretKey = "abc\tdef" }, false},
		{"secret key with a control character", func(c *Config) { c.SecretKey = "abc\x00def" }, false},
		{"secret key with a no-break space", func(c *Config) { c.SecretKey = "abc\u00a0def" }, false},
		{"secret key with slash and plus is fine", func(c *Config) { c.SecretKey = "wJalr/XUtn+FEMI==" }, true}, // gitleaks:allow - a fake key shape
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mod(&cfg)
			_, err := New(cfg)
			if (err == nil) != tc.ok {
				t.Fatalf("New err = %v, want ok=%v", err, tc.ok)
			}
		})
	}
}

func TestObjectURLAddressing(t *testing.T) {
	tests := []struct {
		name      string
		endpoint  string
		pathStyle bool
		key       string
		query     url.Values
		want      string
	}{
		{"virtual-hosted", "https://s3.example.com", false, "a/b.zip.age", nil, "https://uruni-backups.s3.example.com/a/b.zip.age"},
		{"virtual-hosted keeps the port", "http://minio.lan:9000", false, "k", nil, "http://uruni-backups.minio.lan:9000/k"},
		{"path-style", "https://s3.example.com", true, "a/b.zip.age", nil, "https://s3.example.com/uruni-backups/a/b.zip.age"},
		{"virtual-hosted bucket listing", "https://s3.example.com", false, "", url.Values{"list-type": {"2"}}, "https://uruni-backups.s3.example.com/?list-type=2"},
		{"path-style bucket listing", "https://s3.example.com", true, "", url.Values{"list-type": {"2"}}, "https://s3.example.com/uruni-backups?list-type=2"},
		{"key is encoded once", "https://s3.example.com", true, "x y/z$+%.age", nil, "https://s3.example.com/uruni-backups/x%20y/z%24%2B%25.age"},
		{"query is encoded once", "https://s3.example.com", true, "", url.Values{"prefix": {"a b+c"}}, "https://s3.example.com/uruni-backups?prefix=a%20b%2Bc"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, err := New(Config{Endpoint: tc.endpoint, Bucket: testBucket, Region: "r", PathStyle: tc.pathStyle, AccessKey: "a", SecretKey: "s"})
			if err != nil {
				t.Fatal(err)
			}
			if got := c.objectURL(tc.key, tc.query).String(); got != tc.want {
				t.Errorf("url = %s, want %s", got, tc.want)
			}
		})
	}
}

func writeTemp(t *testing.T, content []byte) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "dump.age"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(content); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestPutSendsLengthHashAndASignedRequest(t *testing.T) {
	body := bytes.Repeat([]byte("age-encryption.org/v1 "), 5000) // ~110 KB, several reads
	hash := sumHex(body)
	var got struct {
		method, path, hash, auth string
		length                   int64
		body                     []byte
	}
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyWire(t, r, "eu-west-1")
		got.method, got.path = r.Method, r.URL.EscapedPath()
		got.hash, got.auth = r.Header.Get("X-Amz-Content-Sha256"), r.Header.Get("Authorization")
		got.length = r.ContentLength
		got.body, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}), nil)

	key := "uruni-20261002-003000-utc8-daily-fv2-abc123def456.k1.zip.age"
	if err := c.Put(context.Background(), key, writeTemp(t, body), int64(len(body)), hash); err != nil {
		t.Fatal(err)
	}
	if got.method != http.MethodPut || got.path != "/"+testBucket+"/"+key {
		t.Errorf("request = %s %s", got.method, got.path)
	}
	if got.length != int64(len(body)) {
		t.Errorf("Content-Length = %d, want %d", got.length, len(body))
	}
	if got.hash != hash {
		t.Errorf("x-amz-content-sha256 = %s, want the real hash %s", got.hash, hash)
	}
	if !bytes.Equal(got.body, body) {
		t.Error("server did not receive the exact body")
	}
	if !strings.HasPrefix(got.auth, "AWS4-HMAC-SHA256 Credential="+testAccess+"/20130524/eu-west-1/s3/aws4_request") {
		t.Errorf("Authorization = %q", got.auth)
	}
}

func TestPutEmptyBodyAndBadArguments(t *testing.T) {
	var length atomic.Int64
	length.Store(-1)
	c, _ := newTestClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		length.Store(r.ContentLength)
	}), nil)
	empty := writeTemp(t, nil)
	if err := c.Put(context.Background(), "k", empty, 0, sumHex(nil)); err != nil {
		t.Fatal(err)
	}
	if length.Load() != 0 {
		t.Errorf("Content-Length = %d, want 0", length.Load())
	}
	for name, call := range map[string]func() error{
		"empty key":    func() error { return c.Put(context.Background(), "", empty, 0, sumHex(nil)) },
		"bad hash":     func() error { return c.Put(context.Background(), "k", empty, 0, "XYZ") },
		"upper hash":   func() error { return c.Put(context.Background(), "k", empty, 0, strings.ToUpper(sumHex(nil))) },
		"negative len": func() error { return c.Put(context.Background(), "k", empty, -1, sumHex(nil)) },
	} {
		if call() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestGetStreamsTheBody(t *testing.T) {
	body := bytes.Repeat([]byte{0xAB, 0xCD, 0xEF}, 100000)
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyWire(t, r, "eu-west-1")
		if r.URL.EscapedPath() != "/"+testBucket+"/dump%20one.age" {
			t.Errorf("path = %s", r.URL.EscapedPath())
		}
		if r.Header.Get("X-Amz-Content-Sha256") != sumHex(nil) {
			t.Errorf("GET must sign the hash of the empty body")
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
	}), nil)

	obj, err := c.Get(context.Background(), "dump one.age")
	if err != nil {
		t.Fatal(err)
	}
	if obj.Size != int64(len(body)) {
		t.Errorf("Size = %d, want %d", obj.Size, len(body))
	}
	// Read in small pieces to prove it is a stream, not a buffered copy.
	var got bytes.Buffer
	buf := make([]byte, 1000)
	for {
		n, err := obj.Body.Read(buf)
		got.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := obj.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), body) {
		t.Error("body differs")
	}
}

func TestGetNotFoundIsATypedError(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, `<Error><Code>NoSuchKey</Code><Message>%s</Message></Error>`, secretMessage)
	}), nil)
	_, err := c.Get(context.Background(), "gone")
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryNotFound || e.Status != 404 || e.Code != "NoSuchKey" {
		t.Fatalf("err = %#v", err)
	}
}

func listXML(truncated bool, next string, keys ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>x</Name>`)
	fmt.Fprintf(&b, "<IsTruncated>%v</IsTruncated>", truncated)
	if next != "" {
		fmt.Fprintf(&b, "<NextContinuationToken>%s</NextContinuationToken>", next)
	}
	for i, k := range keys {
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><LastModified>2026-10-0%dT00:30:00.000Z</LastModified><Size>%d</Size></Contents>", k, i+1, 100*(i+1))
	}
	b.WriteString("</ListBucketResult>")
	return b.String()
}

func TestListFollowsContinuationTokens(t *testing.T) {
	var queries []url.Values
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyWire(t, r, "eu-west-1")
		q := r.URL.Query()
		queries = append(queries, q)
		switch q.Get("continuation-token") {
		case "":
			_, _ = io.WriteString(w, listXML(true, "tok/1+=", "a.age", "b.age"))
		case "tok/1+=":
			_, _ = io.WriteString(w, listXML(true, "tok2", "c.age"))
		case "tok2":
			_, _ = io.WriteString(w, listXML(false, "", "d.age"))
		default:
			t.Errorf("unexpected token %q", q.Get("continuation-token"))
		}
	}), nil)

	got, err := c.List(context.Background(), ListOptions{Prefix: "uruni-2026 "})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, o := range got {
		keys = append(keys, o.Key)
	}
	if want := "a.age b.age c.age d.age"; strings.Join(keys, " ") != want {
		t.Errorf("keys = %v, want %s", keys, want)
	}
	if got[1].Size != 200 || !got[1].LastModified.Equal(time.Date(2026, 10, 2, 0, 30, 0, 0, time.UTC)) {
		t.Errorf("second object = %+v", got[1])
	}
	if len(queries) != 3 {
		t.Fatalf("requests = %d, want 3 pages", len(queries))
	}
	for _, q := range queries {
		if q.Get("list-type") != "2" || q.Get("prefix") != "uruni-2026 " || q.Get("max-keys") != "" {
			t.Errorf("query = %v", q)
		}
	}
}

func TestListOneKeyPageDoesNotWalkTheBucket(t *testing.T) {
	var hits atomic.Int32
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Query().Get("max-keys") != "1" {
			t.Errorf("max-keys = %q", r.URL.Query().Get("max-keys"))
		}
		_, _ = io.WriteString(w, listXML(true, "more", "a.age", "b.age")) // a server that overshoots
	}), nil)
	got, err := c.List(context.Background(), ListOptions{MaxKeys: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Key != "a.age" || hits.Load() != 1 {
		t.Errorf("got %v after %d request(s), want one key from one request", got, hits.Load())
	}
}

func TestListEmptyBucket(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, listXML(false, ""))
	}), nil)
	got, err := c.List(context.Background(), ListOptions{})
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestListRefusesBrokenPaging(t *testing.T) {
	tests := map[string]http.HandlerFunc{
		"truncated without a token": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, listXML(true, "", "a.age"))
		},
		"the same token forever": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, listXML(true, "same", "a.age"))
		},
		"not xml": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "<html>captive portal</html")
		},
		"bad timestamp": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, strings.Replace(listXML(false, "", "a.age"), "2026-10-01T00:30:00.000Z", "yesterday", 1))
		},
	}
	for name, h := range tests {
		t.Run(name, func(t *testing.T) {
			c, _ := newTestClient(t, h, nil)
			_, err := c.List(context.Background(), ListOptions{})
			var e *Error
			if !errors.As(err, &e) || e.Category != CategoryOther {
				t.Fatalf("err = %v, want category other", err)
			}
		})
	}
}

func TestStalledResponseBodyIsCancelled(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000000")
		_, _ = w.Write([]byte("first bytes"))
		w.(http.Flusher).Flush()
		select { // then nothing moves
		case <-release:
		case <-r.Context().Done():
		}
	}), func(c *Config) { c.StallTimeout = 150 * time.Millisecond })

	obj, err := c.Get(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = obj.Body.Close() }()
	start := time.Now()
	_, err = io.ReadAll(obj.Body)
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryCannotConnect || !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v, want a cannot-connect stall", err)
	}
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Errorf("took %v to notice a 150ms stall", d)
	}
}

func TestSlowButMovingBodyIsNotCancelled(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		for i := 0; i < 6; i++ { // 6 x 60ms, each gap well inside the 200ms window, total beyond it
			_, _ = w.Write([]byte("chunk"))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
	}), func(c *Config) { c.StallTimeout = 200 * time.Millisecond })
	obj, err := c.Get(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = obj.Body.Close() }()
	got, err := io.ReadAll(obj.Body)
	if err != nil || string(got) != strings.Repeat("chunk", 6) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestServerThatNeverAnswersTimesOut(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c, _ := newTestClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { waitFor(release, r) }),
		func(c *Config) { c.HeaderTimeout = 150 * time.Millisecond; c.StallTimeout = 10 * time.Second })
	start := time.Now()
	err := c.Put(context.Background(), "k", writeTemp(t, []byte("x")), 1, sumHex([]byte("x")))
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryCannotConnect {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Error("header timeout did not fire promptly")
	}
}

func TestCallerCancellationIsTheContextError(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	c, _ := newTestClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { waitFor(release, r) }), nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := c.List(ctx, ListOptions{MaxKeys: 1})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the caller's deadline", err)
	}
}

func TestRedirectsAreRefused(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { otherHits.Add(1) }))
	t.Cleanup(other.Close)

	var sameHostHits atomic.Int32
	tests := []struct {
		name     string
		location func(self string) string
	}{
		{"foreign host", func(string) string { return other.URL + "/stolen" }},
		{"same host", func(self string) string { return self + "/elsewhere" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var self string
			c, srv := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/elsewhere") {
					sameHostHits.Add(1)
				}
				w.Header().Set("Location", tc.location(self))
				w.WriteHeader(http.StatusTemporaryRedirect)
			}), nil)
			self = srv.URL
			for name, call := range map[string]func() error{
				"get":  func() error { _, err := c.Get(context.Background(), "k"); return err },
				"list": func() error { _, err := c.List(context.Background(), ListOptions{}); return err },
				"put": func() error {
					return c.Put(context.Background(), "k", writeTemp(t, []byte("x")), 1, sumHex([]byte("x")))
				},
			} {
				err := call()
				var e *Error
				if !errors.As(err, &e) || e.Status != http.StatusTemporaryRedirect || e.Category != CategoryOther {
					t.Errorf("%s: err = %v, want category other with status 307", name, err)
				}
			}
		})
	}
	if otherHits.Load() != 0 {
		t.Errorf("the foreign host was contacted %d time(s)", otherHits.Load())
	}
	if sameHostHits.Load() != 0 {
		t.Errorf("a same-host redirect was followed %d time(s)", sameHostHits.Load())
	}
}

func TestErrorCategorisation(t *testing.T) {
	tests := []struct {
		name     string
		status   int
		header   map[string]string
		body     string
		op       string // "get" or "list"
		wantCat  Category
		wantCode string
	}{
		{"access denied", 403, nil, errXML("AccessDenied"), "get", CategoryAccessDenied, "AccessDenied"},
		{"invalid access key", 403, nil, errXML("InvalidAccessKeyId"), "get", CategoryAccessDenied, "InvalidAccessKeyId"},
		{"signature mismatch", 403, nil, errXML("SignatureDoesNotMatch"), "get", CategoryAccessDenied, "SignatureDoesNotMatch"},
		{"403 without a body", 403, nil, "", "get", CategoryAccessDenied, ""},
		{"401 without a body", 401, nil, "", "list", CategoryAccessDenied, ""},
		{"no such bucket", 404, nil, errXML("NoSuchBucket"), "list", CategoryBucketMissing, "NoSuchBucket"},
		{"404 on list without a body", 404, nil, "", "list", CategoryBucketMissing, ""},
		{"no such key", 404, nil, errXML("NoSuchKey"), "get", CategoryNotFound, "NoSuchKey"},
		{"404 on get without a body", 404, nil, "", "get", CategoryNotFound, ""},
		{"404 on put without a body", 404, nil, "", "put", CategoryBucketMissing, ""},
		{"404 on put with NoSuchBucket", 404, nil, errXML("NoSuchBucket"), "put", CategoryBucketMissing, "NoSuchBucket"},
		{"header malformed with a region hint", 400, nil,
			`<Error><Code>AuthorizationHeaderMalformed</Code><Message>` + secretMessage + `</Message><Region>eu-central-1</Region></Error>`,
			"get", CategoryWrongRegion, "AuthorizationHeaderMalformed"},
		{"header malformed without a region", 400, nil, errXML("AuthorizationHeaderMalformed"), "get", CategoryOther, "AuthorizationHeaderMalformed"},
		{"permanent redirect", 301, map[string]string{"X-Amz-Bucket-Region": "eu-central-1"}, errXML("PermanentRedirect"), "list", CategoryWrongRegion, "PermanentRedirect"},
		{"301 with only the region header", 301, map[string]string{"X-Amz-Bucket-Region": "eu-central-1"}, "", "list", CategoryWrongRegion, ""},
		{"301 with nothing", 301, nil, "", "list", CategoryOther, ""},
		{"clock skew", 403, nil, errXML("RequestTimeTooSkewed"), "get", CategoryClockSkew, "RequestTimeTooSkewed"},
		{"server error", 500, nil, errXML("InternalError"), "get", CategoryOther, "InternalError"},
		{"slow down", 503, nil, errXML("SlowDown"), "list", CategoryOther, "SlowDown"},
		{"html error page", 502, nil, "<html><body>" + secretMessage + "</body></html>", "get", CategoryOther, ""},
		{"code that is not a token is dropped", 400, nil, "<Error><Code>" + secretMessage + " with spaces</Code></Error>", "get", CategoryOther, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				for k, v := range tc.header {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}), nil)
			var err error
			switch tc.op {
			case "get":
				_, err = c.Get(context.Background(), "k")
			case "put":
				err = c.Put(context.Background(), "k", writeTemp(t, []byte("x")), 1, sumHex([]byte("x")))
			default:
				_, err = c.List(context.Background(), ListOptions{})
			}
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("err = %v, want *Error", err)
			}
			if e.Category != tc.wantCat || e.Code != tc.wantCode || e.Status != tc.status {
				t.Errorf("got category=%s code=%q status=%d, want %s %q %d", e.Category, e.Code, e.Status, tc.wantCat, tc.wantCode, tc.status)
			}
			assertNoLeak(t, err)
		})
	}
}

// waitFor parks a handler until the test is over or the client hangs up.
func waitFor(release <-chan struct{}, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body) // the server only notices a hang-up once the body is read
	select {
	case <-release:
	case <-r.Context().Done():
	}
}

func errXML(code string) string {
	return `<?xml version="1.0"?><Error><Code>` + code + `</Code><Message>` + secretMessage +
		`</Message><RequestId>REQ-ID-1234</RequestId><HostId>HOST-ID-5678</HostId></Error>`
}

// assertNoLeak checks the one rule that matters about error text: nothing the
// provider wrote, no credential and no signature material.
func assertNoLeak(t *testing.T, err error) {
	t.Helper()
	s := err.Error()
	for _, bad := range []string{secretMessage, "PROVIDER-MESSAGE", "REQ-ID", "HOST-ID", testAccess, testSecret, "AWS4-HMAC", "Signature=", "Credential=", "X-Amz"} {
		if strings.Contains(s, bad) {
			t.Errorf("error text %q contains %q", s, bad)
		}
	}
}

func TestPutErrorsAreCategorisedAndClean(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, errXML("AccessDenied"))
	}), nil)
	err := c.Put(context.Background(), "k", writeTemp(t, []byte("x")), 1, sumHex([]byte("x")))
	var e *Error
	if !errors.As(err, &e) || e.Op != opPut || e.Category != CategoryAccessDenied {
		t.Fatalf("err = %v", err)
	}
	assertNoLeak(t, err)
	if want := "offsite: PutObject: access denied (status 403, code AccessDenied)"; err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
}

func TestConnectionRefusedIsCannotConnectAndLeaksNothing(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	endpoint := srv.URL
	srv.Close() // nothing listens there any more
	c, err := New(Config{Endpoint: endpoint, Bucket: testBucket, Region: "r", PathStyle: true, AccessKey: testAccess, SecretKey: testSecret})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.List(context.Background(), ListOptions{MaxKeys: 1})
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryCannotConnect || e.Status != 0 {
		t.Fatalf("err = %v", err)
	}
	assertNoLeak(t, err)
}

func TestErrorTextForAddressRules(t *testing.T) {
	err := (&Error{Op: opPut, Category: CategoryUseHTTPS}).Error()
	if !strings.Contains(err, "use https") {
		t.Errorf("use-https text = %q", err)
	}
	var zero Error
	if zero.Error() == "" {
		t.Error("zero Error has no text")
	}
}

func TestNoDeleteOnTheStoreInterface(t *testing.T) {
	// Compile-time shape plus a runtime check that the client sends only the
	// three methods this package exists for.
	var methods []string
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		_, _ = io.WriteString(w, listXML(false, ""))
	}), nil)
	ctx := context.Background()
	_ = c.Put(ctx, "k", writeTemp(t, nil), 0, sumHex(nil))
	if o, err := c.Get(ctx, "k"); err == nil {
		_ = o.Body.Close()
	}
	_, _ = c.List(ctx, ListOptions{})
	for _, m := range methods {
		if m != http.MethodPut && m != http.MethodGet {
			t.Errorf("unexpected method %s", m)
		}
	}
}

func TestGetBodyHeldOpenBetweenReadsIsNotCancelled(t *testing.T) {
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "the whole object")
	}), func(c *Config) { c.StallTimeout = 100 * time.Millisecond })
	obj, err := c.Get(context.Background(), "k")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = obj.Body.Close() }()
	// A caller may sit on the open body (queued on the scrypt slot, say): only time
	// blocked inside a Read counts toward the no-progress window.
	time.Sleep(250 * time.Millisecond)
	got, err := io.ReadAll(obj.Body)
	if err != nil || string(got) != "the whole object" {
		t.Fatalf("got %q, %v", got, err)
	}
	time.Sleep(250 * time.Millisecond)
	if _, err := obj.Body.Read(make([]byte, 1)); err != io.EOF {
		t.Errorf("read after EOF = %v, want io.EOF", err)
	}
}

func TestStalledUploadIsCancelled(t *testing.T) {
	release := make(chan struct{})
	c, _ := newTestClient(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.CopyN(io.Discard, r.Body, 1024) // then stop reading
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}), func(c *Config) { c.StallTimeout = 300 * time.Millisecond; c.HeaderTimeout = 10 * time.Second })
	t.Cleanup(func() { close(release) }) // registered after the server's, so it runs first

	// Far more than the loopback socket buffers can swallow, so the sender blocks.
	const size = 64 << 20
	payload := make([]byte, size)
	f := writeTemp(t, payload)
	start := time.Now()
	err := c.Put(context.Background(), "big", f, size, sumHex(payload))
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryCannotConnect || !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v, want a cannot-connect stall", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v to notice a 300ms stall", d)
	}
}

// A real retry needs a kept-alive connection to die in the instant between two
// requests, which net/http does not do for PUT outside a race window, so the
// retry path is checked at its seam: GetBody must hand back a fresh reader from
// offset 0 every time it is asked.
func TestPutGetBodyReplaysFromTheStart(t *testing.T) {
	body := bytes.Repeat([]byte("0123456789"), 1000)
	c, _ := newTestClient(t, http.NotFoundHandler(), nil)
	k := c.begin(context.Background(), opPut)
	defer k.end()
	req, err := c.newPutRequest(k, "k", writeTemp(t, body), int64(len(body)), sumHex(body))
	if err != nil {
		t.Fatal(err)
	}
	if req.GetBody == nil || req.ContentLength != int64(len(body)) {
		t.Fatalf("GetBody=%v ContentLength=%d", req.GetBody != nil, req.ContentLength)
	}
	first, _ := io.ReadAll(req.Body)
	for i := 0; i < 2; i++ {
		rc, err := req.GetBody()
		if err != nil {
			t.Fatal(err)
		}
		again, _ := io.ReadAll(rc)
		if !bytes.Equal(again, body) || !bytes.Equal(first, body) {
			t.Fatalf("replay %d differs (%d bytes, want %d)", i, len(again), len(body))
		}
	}
	// An empty body needs no replay and must not claim to have one.
	empty, _ := c.newPutRequest(k, "k", writeTemp(t, nil), 0, sumHex(nil))
	if empty.ContentLength != 0 || (empty.Body != nil && empty.Body != http.NoBody) {
		t.Errorf("empty put: ContentLength=%d Body=%v", empty.ContentLength, empty.Body)
	}
}

func TestKeysRoundTripEncodedOnce(t *testing.T) {
	tests := []struct {
		name, key, wantURI string
	}{
		{"space", "a b", "/uruni-backups/a%20b"},
		{"plus", "a+b", "/uruni-backups/a%2Bb"},
		{"dollar", "a$b", "/uruni-backups/a%24b"},
		{"tilde stays", "a~b", "/uruni-backups/a~b"},
		{"percent", "100%.age", "/uruni-backups/100%25.age"},
		{"unicode", "caf\u00e9", "/uruni-backups/caf%C3%A9"},
		{"slash separates segments", "dir/sub/x.age", "/uruni-backups/dir/sub/x.age"},
		{"all together", "a b+c$~\u00e9/x", "/uruni-backups/a%20b%2Bc%24~%C3%A9/x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var uris, paths []string
			c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				uris = append(uris, r.RequestURI)
				paths = append(paths, r.URL.Path)
				verifyWire(t, r, "eu-west-1")
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = io.WriteString(w, "x")
			}), nil)
			if err := c.Put(context.Background(), tc.key, writeTemp(t, []byte("x")), 1, sumHex([]byte("x"))); err != nil {
				t.Fatal(err)
			}
			obj, err := c.Get(context.Background(), tc.key)
			if err != nil {
				t.Fatal(err)
			}
			_ = obj.Body.Close()
			if len(uris) != 2 {
				t.Fatalf("requests = %d", len(uris))
			}
			for i, op := range []string{"put", "get"} {
				if uris[i] != tc.wantURI {
					t.Errorf("%s: request target = %s, want %s", op, uris[i], tc.wantURI)
				}
				if paths[i] != "/"+testBucket+"/"+tc.key {
					t.Errorf("%s: decoded path = %q", op, paths[i])
				}
			}
		})
	}
}

// Golden Authorization headers computed independently of the Go signer by
// a throwaway script (not kept in either repository): a SigV4
// implementation written from the AWS spec on Python's stdlib hmac/hashlib, with
// its own percent-encoding (urllib.parse.quote). botocore was not available. The
// inputs are the fixed ones below (clock 2013-05-24T00:00:00Z, region eu-west-1,
// the test key pair); the script prints these exact strings.
func TestGoldenAuthorizationHeaders(t *testing.T) {
	const key = "a b+c$~\u00e9/x"
	const cred = "AWS4-HMAC-SHA256 Credential=AKIATESTACCESSKEY/20130524/eu-west-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature=" //nolint:gosec // an Authorization header prefix naming a fake test key
	body := []byte("Welcome to Amazon S3.")

	pathStyle, err := New(Config{Endpoint: "http://127.0.0.1:9000", Bucket: testBucket, Region: "eu-west-1", PathStyle: true, AccessKey: testAccess, SecretKey: testSecret, Now: exampleTime})
	if err != nil {
		t.Fatal(err)
	}
	vhost, err := New(Config{Endpoint: "https://s3.example.com", Bucket: testBucket, Region: "eu-west-1", AccessKey: testAccess, SecretKey: testSecret, Now: exampleTime})
	if err != nil {
		t.Fatal(err)
	}
	k := pathStyle.begin(context.Background(), opGet)
	defer k.end()

	build := map[string]func() *http.Request{
		"get": func() *http.Request {
			r, _ := pathStyle.newRequest(k, http.MethodGet, pathStyle.objectURL(key, nil), pathStyle.emptySum, nil, 0)
			return r
		},
		"list": func() *http.Request {
			q := url.Values{"list-type": {"2"}, "prefix": {"uruni 2026/"}, "continuation-token": {"tok/1+="}}
			r, _ := pathStyle.newRequest(k, http.MethodGet, pathStyle.objectURL("", q), pathStyle.emptySum, nil, 0)
			return r
		},
		"put": func() *http.Request {
			r, _ := pathStyle.newPutRequest(k, key, writeTemp(t, body), int64(len(body)), sumHex(body))
			return r
		},
		"virtual-hosted get": func() *http.Request {
			r, _ := vhost.newRequest(k, http.MethodGet, vhost.objectURL(key, nil), vhost.emptySum, nil, 0)
			return r
		},
	}
	want := map[string]string{
		"get":                cred + "a673bdb06a2ce65d814741994d486643f3813ce9ce6e048f02488ec388d5e325",
		"list":               cred + "77794ffe1e2ed0b1256cdc54c3aa924c7f32d220f253ab8ae3cfbf72034b32e9",
		"put":                cred + "b6a5f0d0dc996cb3dadf6b2526347d7a73faa40e5c0f2c463975fdaa51f3018e",
		"virtual-hosted get": cred + "9f3d5706c107e3cc229466fe7d5e81c7718a2fa8159db78a996b6cb12c512ea2",
	}
	for name, mk := range build {
		if got := mk().Header.Get("Authorization"); got != want[name] {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want[name])
		}
	}
}

func TestEndpointHostIsNormalisedBeforeSigning(t *testing.T) {
	sign := func(endpoint string, pathStyle bool) (host, auth string) {
		c, err := New(Config{Endpoint: endpoint, Bucket: testBucket, Region: "eu-west-1", PathStyle: pathStyle, AccessKey: testAccess, SecretKey: testSecret, Now: exampleTime})
		if err != nil {
			t.Fatal(err)
		}
		k := c.begin(context.Background(), opGet)
		defer k.end()
		req, err := c.newRequest(k, http.MethodGet, c.objectURL("k", nil), c.emptySum, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		return req.Host, req.Header.Get("Authorization")
	}
	tests := []struct {
		endpoint, same, wantHost string
		pathStyle                bool
	}{
		{"HTTPS://S3.Example.COM:443", "https://s3.example.com", "s3.example.com", true},
		{"https://S3.Example.com", "https://s3.example.com", "s3.example.com", true},
		{"http://MinIO.LAN:80", "http://minio.lan", "minio.lan", true},
		{"https://s3.example.com:443", "https://s3.example.com", "uruni-backups.s3.example.com", false},
		{"http://minio.lan:9000", "http://MINIO.lan:9000", "minio.lan:9000", true},
		{"https://s3.example.com:80", "https://s3.example.com:80", "s3.example.com:80", true}, // 80 is not https's default
		{"http://minio.lan:443", "http://minio.lan:443", "minio.lan:443", true},               // 443 is not http's default
		{"http://[::1]:80", "http://[::1]", "[::1]", true},
	}
	for _, tc := range tests {
		host, auth := sign(tc.endpoint, tc.pathStyle)
		_, sameAuth := sign(tc.same, tc.pathStyle)
		if host != tc.wantHost {
			t.Errorf("%s: Host = %q, want %q", tc.endpoint, host, tc.wantHost)
		}
		if auth != sameAuth {
			t.Errorf("%s signs differently from %s", tc.endpoint, tc.same)
		}
	}
}

func TestKeyValidation(t *testing.T) {
	var hits atomic.Int32
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, "x")
	}), nil)
	bad := []string{"", "/", "/a", "a/", "a//b", ".", "..", "./a", "../a", "a/./b", "a/../b", "a/..", "a/."}
	good := []string{"a", "a.b", "..a", "a..", ".hidden", "a/b/c", "uruni-1.k1.zip.age", "a b/c"}
	for _, key := range bad {
		err := c.Put(context.Background(), key, writeTemp(t, []byte("x")), 1, sumHex([]byte("x")))
		var e *Error
		if !errors.As(err, &e) || !errors.Is(err, ErrInvalidKey) || e.Category != CategoryOther || e.Op != opPut {
			t.Errorf("Put(%q) = %v, want an invalid-key error", key, err)
		}
		_, err = c.Get(context.Background(), key)
		if !errors.As(err, &e) || !errors.Is(err, ErrInvalidKey) || e.Op != opGet {
			t.Errorf("Get(%q) = %v, want an invalid-key error", key, err)
		}
	}
	if hits.Load() != 0 {
		t.Errorf("%d request(s) reached the server for invalid keys", hits.Load())
	}
	for _, key := range good {
		if err := c.Put(context.Background(), key, writeTemp(t, []byte("x")), 1, sumHex([]byte("x"))); err != nil {
			t.Errorf("Put(%q) = %v", key, err)
		}
		obj, err := c.Get(context.Background(), key)
		if err != nil {
			t.Errorf("Get(%q) = %v", key, err)
			continue
		}
		_ = obj.Body.Close()
	}
}

func TestListRefusesATokenCycle(t *testing.T) {
	var pages atomic.Int32
	c, _ := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		switch r.URL.Query().Get("continuation-token") {
		case "":
			_, _ = io.WriteString(w, listXML(true, "A", "1.age"))
		case "A":
			_, _ = io.WriteString(w, listXML(true, "B", "2.age"))
		case "B":
			_, _ = io.WriteString(w, listXML(true, "A", "3.age")) // back to A, not consecutive
		default:
			t.Errorf("walked past the cycle: token %q", r.URL.Query().Get("continuation-token"))
			_, _ = io.WriteString(w, listXML(false, ""))
		}
	}), nil)
	_, err := c.List(context.Background(), ListOptions{})
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryOther {
		t.Fatalf("err = %v, want category other", err)
	}
	if pages.Load() != 3 {
		t.Errorf("pages = %d, want 3", pages.Load())
	}
}

func TestListCapsTheTotalKeys(t *testing.T) {
	serve := func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("continuation-token") {
		case "":
			_, _ = io.WriteString(w, listXML(true, "p2", "1.age", "2.age"))
		default:
			_, _ = io.WriteString(w, listXML(false, "", "3.age", "4.age"))
		}
	}
	c, _ := newTestClient(t, http.HandlerFunc(serve), nil)

	c.maxKeys = 4 // exactly the cap is fine
	got, err := c.List(context.Background(), ListOptions{})
	if err != nil || len(got) != 4 {
		t.Fatalf("at the cap: %d keys, %v", len(got), err)
	}
	c.maxKeys = 3 // one past it is an error, not a silent truncation
	got, err = c.List(context.Background(), ListOptions{})
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryOther || got != nil {
		t.Fatalf("past the cap: %v, %v", got, err)
	}
	if maxListKeys != 1000000 {
		t.Errorf("default cap = %d, want 1000000", maxListKeys)
	}
}
