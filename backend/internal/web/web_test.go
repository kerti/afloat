package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func build() fstest.MapFS {
	return fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html><title>Afloat</title>")},
		"sw.js":                {Data: []byte("self.addEventListener('install',()=>{})")},
		"manifest.webmanifest": {Data: []byte(`{"name":"Afloat"}`)},
		"icon.svg":             {Data: []byte("<svg/>")},
		"assets/index-abc.js":  {Data: []byte("console.log(1)")},
	}
}

func get(t *testing.T, h http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func TestNewHandlerWithoutABuildIsNil(t *testing.T) {
	if NewHandler(fstest.MapFS{".gitkeep": {}}) != nil {
		t.Fatal("a build with no index.html must give a nil handler, so the server serves the API alone")
	}
}

func TestSPAServing(t *testing.T) {
	h := NewHandler(build())
	for _, tc := range []struct {
		name, method, target string
		status               int
		body, cacheControl   string
		contentType          string
	}{
		{"root is the shell", "GET", "/", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"a client route is the shell", "GET", "/login", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"a nested client route is the shell", "GET", "/budgets/2026-11", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"index.html by name", "GET", "/index.html", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"the service worker is itself, revalidated", "GET", "/sw.js", 200, "self.addEventListener('install',()=>{})", "no-cache", "text/javascript; charset=utf-8"},
		{"the manifest is revalidated", "GET", "/manifest.webmanifest", 200, `{"name":"Afloat"}`, "no-cache", "application/manifest+json"},
		{"a hashed asset is cached for a year", "GET", "/assets/index-abc.js", 200, "console.log(1)", "public, max-age=31536000, immutable", "text/javascript; charset=utf-8"},
		{"a missing asset is a 404, never the shell", "GET", "/assets/index-old.js", 404, "", "", ""},
		{"a missing file with an extension is a 404", "GET", "/favicon.ico", 404, "", "", ""},
		{"/api is never the shell", "GET", "/api", 404, "", "", ""},
		{"a path under /api is never the shell", "GET", "/api/no-such-route", 404, "", "", ""},
		{"a dot segment cannot climb out", "GET", "/../index.html", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"a directory is the shell, never a listing", "GET", "/assets", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"a directory with a slash is the shell too", "GET", "/assets/", 200, "<!doctype html><title>Afloat</title>", "no-cache", "text/html; charset=utf-8"},
		{"HEAD answers like GET with no body", "HEAD", "/login", 200, "", "no-cache", "text/html; charset=utf-8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(t, h, tc.method, tc.target)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.status, rec.Body.String())
			}
			if tc.status != 200 {
				return
			}
			if got := rec.Body.String(); got != tc.body {
				t.Errorf("body = %q, want %q", got, tc.body)
			}
			if got := rec.Header().Get("Cache-Control"); got != tc.cacheControl {
				t.Errorf("Cache-Control = %q, want %q", got, tc.cacheControl)
			}
			if tc.contentType != "" {
				if got := rec.Header().Get("Content-Type"); got != tc.contentType {
					t.Errorf("Content-Type = %q, want %q", got, tc.contentType)
				}
			}
		})
	}
}

const wantCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self'; font-src 'self'; connect-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

func TestContentSecurityPolicyIsPinned(t *testing.T) {
	if ContentSecurityPolicy != wantCSP {
		t.Fatalf("ContentSecurityPolicy changed:\n got %q\nwant %q", ContentSecurityPolicy, wantCSP)
	}
}

func TestEveryStaticAnswerCarriesTheCSP(t *testing.T) {
	h := NewHandler(build())
	for _, tc := range []struct{ method, target string }{
		{"GET", "/"}, {"GET", "/login"}, {"GET", "/assets/index-abc.js"}, {"GET", "/sw.js"},
		{"GET", "/manifest.webmanifest"}, {"GET", "/assets/index-old.js"}, {"GET", "/favicon.ico"},
		{"GET", "/api/no-such-route"}, {"HEAD", "/login"}, {"HEAD", "/assets/index-old.js"},
	} {
		rec := get(t, h, tc.method, tc.target)
		if got := rec.Header().Get("Content-Security-Policy"); got != wantCSP {
			t.Errorf("%s %s (%d): CSP = %q", tc.method, tc.target, rec.Code, got)
		}
	}
}

func TestConditionalGetUsesAContentETag(t *testing.T) {
	h := NewHandler(build())
	for _, target := range []string{"/", "/sw.js", "/manifest.webmanifest", "/assets/index-abc.js"} {
		t.Run(target, func(t *testing.T) {
			first := get(t, h, "GET", target)
			etag := first.Header().Get("ETag")
			if first.Code != 200 || len(etag) < 3 || etag[0] != '"' {
				t.Fatalf("status %d, ETag %q: want 200 and a strong quoted ETag", first.Code, etag)
			}
			cc := first.Header().Get("Cache-Control")

			rec := httptest.NewRecorder()
			req := httptest.NewRequest("GET", target, nil)
			req.Header.Set("If-None-Match", etag)
			h.ServeHTTP(rec, req)
			if rec.Code != 304 || rec.Body.Len() != 0 {
				t.Fatalf("matching ETag: status %d, body %q; want 304 and none", rec.Code, rec.Body.String())
			}
			if rec.Header().Get("ETag") != etag || rec.Header().Get("Cache-Control") != cc {
				t.Fatalf("304 headers: ETag %q, Cache-Control %q", rec.Header().Get("ETag"), rec.Header().Get("Cache-Control"))
			}
			if rec.Header().Get("Content-Security-Policy") != ContentSecurityPolicy {
				t.Fatal("a 304 must carry the CSP too")
			}

			rec = httptest.NewRecorder()
			req = httptest.NewRequest("GET", target, nil)
			req.Header.Set("If-None-Match", `"some-other-etag"`)
			h.ServeHTTP(rec, req)
			if rec.Code != 200 || rec.Body.Len() == 0 {
				t.Fatalf("a different ETag: status %d; want 200 with the body", rec.Code)
			}
		})
	}
}

func TestETagFollowsContent(t *testing.T) {
	a := NewHandler(build())
	changed := build()
	changed["index.html"] = &fstest.MapFile{Data: []byte("<!doctype html><title>Other</title>")}
	b := NewHandler(changed)
	if get(t, a, "GET", "/").Header().Get("ETag") == get(t, b, "GET", "/").Header().Get("ETag") {
		t.Fatal("different content must not share an ETag")
	}
}
