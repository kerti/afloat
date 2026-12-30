package conformance_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/app"
	"github.com/kerti/afloat/backend/internal/backup"
	"github.com/kerti/afloat/backend/internal/config"
	"github.com/kerti/afloat/backend/internal/conformance"
	"github.com/kerti/afloat/backend/internal/email"
	"github.com/kerti/afloat/backend/internal/offsite"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil/cheapscrypt"
	"github.com/kerti/afloat/backend/internal/testutil/fakes3"
)

// seedHousehold is the Household the seed holds, the one the off-site state a
// case leaves behind is kept for.
var seedHousehold = uuid.MustParse("0192f0a0-0000-7000-8000-000000000001")

// server is one running backend under test: the harness knows a base URL and
// the database it writes to, and speaks to the first only over HTTP.
type server struct {
	profile string
	baseURL string
	db      *conformance.DB
	// backupDir is AFLOAT_BACKUP_DIR: the test's own, emptied with the database
	// before every case, so no case sees another's Backups.
	backupDir string
	// offsiteDir is the off-site settings directory, beside the database, removed
	// before every case; s3 is the fake destination behind the uploader's Store
	// seam, emptied with it. No case connects anywhere: an unreachable destination
	// is a host name the fake answers as one (fakes3.HostUnreachable).
	offsiteDir string
	s3         *fakes3.S3
	// drain lets the uploader see that the off-site settings are gone: its memory
	// (a pending press, a remembered failure) belongs to a case and outlives the
	// settings file the harness removes, as it would on an instance whose file an
	// operator emptied. The harness does not run the uploader, so it asks it for
	// the one pass the next tick would make.
	drain func(context.Context)
	// fixtures is where body_file names are read from; empty is the committed
	// fixtures directory. Only the harness's own test sets it.
	fixtures string
}

func (b server) fixturesDir() string {
	if b.fixtures != "" {
		return b.fixtures
	}
	return conformance.FixturesDir(casesDir)
}

// perResponseHeaders carry a value minted per response, so two answers from
// the same server differ on them by construction. same_as skips them.
var perResponseHeaders = []string{"Date", "X-Request-Id"}

const (
	// Relative to this package. The cases and the seed are contract artefacts
	// and stay where they were, under contract/conformance.
	casesDir = "../../../contract/conformance/cases"
	seedFile = "../../../contract/conformance/fixtures/seed.sql"

	// Longer than the backend's own handler timeout, so a slow answer is the
	// backend's and not the harness giving up first.
	requestTimeout = 45 * time.Second
)

// commonEnv is what every profile's server reads (BOOTSTRAP.md section 12),
// spelled out and handed to config.LoadFrom, so a run means the same thing on
// every machine and the real defaults and validation apply. AFLOAT_LOG_FORMAT and
// AFLOAT_LOG_LEVEL are validated but do nothing here: the logger is cmd/afloat's, and
// logging never changes what the server answers.
var commonEnv = map[string]string{
	"AFLOAT_LOG_FORMAT":           "text",
	"AFLOAT_LOG_LEVEL":            "error",
	"AFLOAT_HTTP_READ_TIMEOUT":    "30s",
	"AFLOAT_HTTP_WRITE_TIMEOUT":   "60s",
	"AFLOAT_HTTP_IDLE_TIMEOUT":    "120s",
	"AFLOAT_SHUTDOWN_TIMEOUT":     "10s",
	"AFLOAT_SESSION_TTL":          "720h",
	"AFLOAT_SESSION_MAX_LIFETIME": "2160h",
	// What cases/login.yaml's windows assume: 1s, then 2s.
	"AFLOAT_LOGIN_FIRST_BACKOFF": "1s",
	"AFLOAT_LOGIN_MAX_BACKOFF":   "5m",
	// Off because the harness speaks plain HTTP. A Secure cookie is never sent
	// back over http://, so leaving it on would make every session case fail
	// for a reason that is not a divergence.
	"AFLOAT_COOKIE_SECURE": "false",
	// The documented default, and what cases/health.yaml asserts.
	"AFLOAT_VERSION": "dev",
}

// backupClock is the instant the Backup service runs on, in every profile: a
// Backup's name carries the second it was taken, so a case that downloads one
// must be able to say the name. The rest of the server runs on the real clock.
var backupClock = time.Date(2026, 12, 19, 3, 4, 5, 678*int(time.Millisecond), time.UTC)

// profileEnv is what differs per profile. Only the default one migrates the
// database. Google is on in local-disabled because a backend refuses to boot
// with no identity provider at all; founding-disabled keeps local auth on so a
// person can register and reach the gate, which is what refuses to found.
var profileEnv = map[string]map[string]string{
	conformance.ProfileDefault: {
		"AFLOAT_AUTO_MIGRATE": "true", "AFLOAT_AUTH_LOCAL_ENABLED": "true", "AFLOAT_AUTH_GOOGLE_ENABLED": "false", "AFLOAT_FOUNDING_DISABLED": "false",
	},
	conformance.ProfileLocalDisabled: {
		"AFLOAT_AUTO_MIGRATE": "false", "AFLOAT_AUTH_LOCAL_ENABLED": "false", "AFLOAT_AUTH_GOOGLE_ENABLED": "true", "AFLOAT_FOUNDING_DISABLED": "false",
	},
	conformance.ProfileFoundingDisabled: {
		"AFLOAT_AUTO_MIGRATE": "false", "AFLOAT_AUTH_LOCAL_ENABLED": "true", "AFLOAT_AUTH_GOOGLE_ENABLED": "false", "AFLOAT_FOUNDING_DISABLED": "true",
	},
	// The host is the reserved .test name, and nothing connects to it: this
	// profile's mailer is fakeMailer.
	conformance.ProfileMailEnabled: {
		"AFLOAT_AUTO_MIGRATE": "false", "AFLOAT_AUTH_LOCAL_ENABLED": "true", "AFLOAT_AUTH_GOOGLE_ENABLED": "false", "AFLOAT_FOUNDING_DISABLED": "false",
		"AFLOAT_SMTP_HOST": "smtp.example.test", "AFLOAT_SMTP_PORT": "587", "AFLOAT_EMAIL_FROM_ADDRESS": "afloat@example.test",
	},
}

// startServers builds one server per profile over one database: a temporary
// SQLite file opened once, with the one connection every server and the
// harness's own statements share, as in production. Each server is the real
// assembly (app.NewHandler, app.NewHTTPServer) on a socket the OS picks.
func startServers(ctx context.Context, t *testing.T) (map[string]server, *conformance.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "afloat.db")
	sqlDB, err := sqlite.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("opening the database: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	harnessDB := conformance.NewDB(sqlDB)
	backupDir := t.TempDir()
	s3 := fakes3.New()
	servers := map[string]server{}
	// The default profile first: it is the one that migrates.
	for _, profile := range []string{conformance.ProfileDefault, conformance.ProfileLocalDisabled, conformance.ProfileFoundingDisabled, conformance.ProfileMailEnabled} {
		environ := maps.Clone(commonEnv)
		maps.Copy(environ, profileEnv[profile])
		environ["AFLOAT_DATABASE_PATH"] = dbPath
		environ["AFLOAT_BACKUP_DIR"] = backupDir
		cfg, err := config.LoadFrom(environ)
		if err != nil {
			t.Fatalf("%s: config: %v", profile, err)
		}
		if err := app.PrepareSchema(ctx, cfg, sqlDB, func() time.Time { return backupClock }); err != nil {
			t.Fatalf("%s: preparing the schema: %v", profile, err)
		}
		srv := httptest.NewUnstartedServer(nil)
		// The real http.Server settings (header cap, timeouts, OPTIONS *),
		// with the listener httptest owns.
		backups := app.NewBackupsWith(cfg, sqlDB, func() time.Time { return backupClock }, s3.Dial)
		mail, err := cfg.ParseMail()
		if err != nil {
			t.Fatalf("%s: mail config: %v", profile, err)
		}
		// Again before every case: the database is emptied under a running
		// server, and what it remembers of mail sent (P8) is forgotten as a
		// restart would forget it.
		configureMail := func() {
			if mail.Enabled {
				backups.ConfigureMail(app.MailConfig(mail, fakeMailer{}))
			}
		}
		configureMail()
		// POST /backups is served by the scheduler's goroutine. No tick: a case
		// never waits for a pass. Cleanups run last in first out, so the server
		// below is closed, and its requests over, before this one is stopped.
		schedCtx, stopSched := context.WithCancel(context.Background())
		schedDone := backup.NewScheduler(backups, nil).Start(schedCtx, schedCtx.Done())
		t.Cleanup(func() {
			stopSched()
			<-schedDone
		})
		drain := func(ctx context.Context) {
			backups.Offsite().Kick(seedHousehold)
			backups.Offsite().Pass(ctx)
			backups.Offsite().ForgetAttention()
			configureMail()
		}
		hs := app.NewHTTPServer(cfg, app.NewHandlerWith(cfg, sqlDB, backups))
		srv.Config = hs
		srv.Start()
		t.Cleanup(srv.Close)
		servers[profile] = server{
			profile: profile, baseURL: srv.URL + "/api", db: harnessDB, backupDir: backupDir,
			offsiteDir: offsite.DirFor(dbPath), s3: s3, drain: drain,
		}
	}
	return servers, harnessDB
}

// fakeMailer stands in for the relay: it takes every mail, reading what is
// attached, and refuses one addressed to anything holding "refused", as a relay
// that will not take a recipient does.
type fakeMailer struct{}

func (fakeMailer) Send(_ context.Context, msg email.Message) error {
	for _, a := range msg.Attachments {
		if _, err := io.Copy(io.Discard, a.Content); err != nil {
			return &email.SendError{Code: email.CodeAttachment}
		}
	}
	if strings.Contains(msg.To, "refused") {
		return &email.SendError{Code: email.CodeRcpt}
	}
	return nil
}

// response is everything observable about one answer.
type response struct {
	status  int
	headers http.Header
	body    []byte
}

// TestConformance is the whole harness. One test function, a subtest per
// case, so a failure names the case.
func TestConformance(t *testing.T) {
	// No -short escape: the suite needs no outside server, and make check-go
	// runs it. A skip here would be a green run that never happened.
	cases, err := conformance.Load(casesDir)
	if err != nil {
		t.Fatalf("loading cases: %v", err)
	}

	ctx := context.Background()
	servers, _ := startServers(ctx, t)
	profiles := map[string]bool{}
	for _, c := range cases {
		if _, ok := servers[c.ProfileOf()]; !ok {
			t.Fatalf("case %q names profile %q, which has no server", c.Name, c.ProfileOf())
		}
		profiles[c.ProfileOf()] = true
	}
	t.Logf("%d case(s) from %s, across %d profile(s)", len(cases), casesDir, len(profiles))

	ran := 0
	t.Cleanup(func() {
		if !t.Failed() && ran != len(cases) {
			t.Errorf("ran %d of %d cases", ran, len(cases))
		}
	})
	for _, c := range cases {
		s := servers[c.ProfileOf()]
		t.Run(c.Name, func(t *testing.T) {
			ran++
			r, err := runCase(ctx, s, c)
			if err != nil {
				t.Fatal(err)
			}
			assertExpected(t, c, r.resp)
			if r.ref != nil {
				assertSameAs(t, c, r.resp, *r.ref)
			}
			assertRows(t, c, r.rows)
		})
	}
}

// run is everything the server did for one case.
type run struct {
	resp response
	ref  *response // the same_as answer, when the case has one
	rows [][]map[string]any
}

// runCase drives the server through one case from a freshly seeded database:
// the given steps, the request and the rows, and only then the same_as
// request, whose own writes are nobody's business. An error here is a setup
// failure - a given step that did not land - and names the step.
func runCase(ctx context.Context, b server, c conformance.Case) (run, error) {
	if err := b.db.Reset(ctx, seedFile); err != nil {
		return run{}, fmt.Errorf("resetting the database: %w", err)
	}
	if err := emptyDir(b.backupDir); err != nil {
		return run{}, fmt.Errorf("emptying the Backup directory: %w", err)
	}
	if b.offsiteDir != "" {
		if err := os.RemoveAll(b.offsiteDir); err != nil {
			return run{}, fmt.Errorf("removing the off-site settings: %w", err)
		}
		b.s3.Reset()
		if b.drain != nil {
			b.drain(ctx)
		}
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return run{}, err
	}
	// Redirects are an observable answer, not something to resolve on the
	// client's behalf: a 302 where the case expects a 200 is a finding.
	client := &http.Client{
		Jar:           jar,
		Timeout:       requestTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	saved := map[string]string{}
	for i, g := range c.Given {
		if g.SQL != "" {
			if err := b.db.Exec(ctx, g.SQL); err != nil {
				return run{}, fmt.Errorf("given[%d] sql: %w", i, err)
			}
			continue
		}
		if g.OffsiteSettingsFile != "" {
			if err := os.MkdirAll(b.offsiteDir, 0o700); err != nil {
				return run{}, fmt.Errorf("given[%d] offsite_settings_file: %w", i, err)
			}
			if err := os.WriteFile(filepath.Join(b.offsiteDir, offsite.SettingsFileName), []byte(g.OffsiteSettingsFile), 0o600); err != nil {
				return run{}, fmt.Errorf("given[%d] offsite_settings_file: %w", i, err)
			}
			continue
		}
		if g.OffsiteObject != nil {
			body, err := conformance.ReadFixture(b.fixturesDir(), g.OffsiteObject.BodyFile)
			if err != nil {
				return run{}, fmt.Errorf("given[%d] offsite_object: %w", i, err)
			}
			if g.OffsiteObject.Passphrase != "" {
				var sealed bytes.Buffer
				if err := cheapscrypt.Encrypt(ctx, &sealed, bytes.NewReader(body), g.OffsiteObject.Passphrase); err != nil {
					return run{}, fmt.Errorf("given[%d] offsite_object: %w", i, err)
				}
				body = sealed.Bytes()
			}
			b.s3.Seed(g.OffsiteObject.Key, body)
			continue
		}
		resp, err := do(client, b, g.Request.Expand(saved))
		if err != nil {
			return run{}, fmt.Errorf("given[%d] %s %s: %w", i, g.Request.Method, g.Request.Path, err)
		}
		if resp.status != g.Status {
			return run{}, fmt.Errorf("given[%d] %s %s: status %d, want %d; body %s",
				i, g.Request.Method, g.Request.Path, resp.status, g.Status, truncate(resp.body))
		}
		if len(g.Save) > 0 {
			var answer any
			if err := json.Unmarshal(resp.body, &answer); err != nil {
				return run{}, fmt.Errorf("given[%d] save: the answer is not JSON: %w", i, err)
			}
			for name, path := range g.Save {
				at, ok := conformance.LookupPath(answer, path)
				if !ok {
					return run{}, fmt.Errorf("given[%d] save %s: no %s in the answer", i, name, path)
				}
				switch v := at.(type) {
				case string:
					saved[name] = v
				case float64:
					saved[name] = strconv.FormatFloat(v, 'f', -1, 64)
				default:
					return run{}, fmt.Errorf("given[%d] save %s: %s is not a string or a number", i, name, path)
				}
			}
		}
	}

	var r run
	if r.resp, err = do(client, b, c.Request.Expand(saved)); err != nil {
		return run{}, err
	}
	for i, q := range c.Expect.Rows {
		got, err := b.db.Query(ctx, q.SQL)
		if err != nil {
			return run{}, fmt.Errorf("expect.rows[%d]: %w", i, err)
		}
		r.rows = append(r.rows, got)
	}
	if sameAs := c.Expect.SameAs; sameAs != nil {
		ref, err := do(client, b, *sameAs)
		if err != nil {
			return run{}, fmt.Errorf("same_as: %w", err)
		}
		r.ref = &ref
	}
	return r, nil
}

func do(client *http.Client, b server, r conformance.Request) (response, error) {
	var body io.Reader
	sent, err := r.SentBytes(b.fixturesDir())
	if err != nil {
		return response{}, err
	}
	if len(sent) > 0 {
		body = bytes.NewReader(sent)
	}
	var req *http.Request
	switch {
	case strings.HasPrefix(r.RawTarget, "*") || strings.Contains(r.RawTarget, "://"):
		// The asterisk-form (RFC 9110 §7.1's "*", or a ruling #70 shape such
		// as "*?x=1") and the absolute-form (a full URI, e.g. "http://x*"):
		// neither is under the API base, so RawTarget is sent exactly as
		// given, with no base path prefixed.
		if req, err = http.NewRequest(r.Method, b.baseURL, body); err != nil {
			return response{}, err
		}
		req.URL.Opaque = r.RawTarget
	case r.RawTarget != "":
		// URL.Opaque is sent as the request line's target verbatim, with no
		// escaping and no re-parse: what RawTarget exists for (#64) - a byte
		// url.Parse would otherwise normalise, such as %5C's un-encoded form,
		// which a Path-based request can never express because
		// http.NewRequest necessarily builds and re-serialises a full URL.
		base, perr := url.Parse(b.baseURL)
		if perr != nil {
			return response{}, perr
		}
		if req, err = http.NewRequest(r.Method, b.baseURL, body); err != nil {
			return response{}, err
		}
		req.URL.Opaque = base.Path + r.RawTarget
	default:
		if req, err = http.NewRequest(r.Method, b.baseURL+r.Path, body); err != nil {
			return response{}, err
		}
	}
	for k, v := range r.Headers {
		// Host is the request's, not a header's, in net/http. Setting it
		// lets a case that compares Origin with Host mean the same thing on
		// whichever port the server listens on.
		if strings.EqualFold(k, "Host") {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	for k, hexValue := range r.HeadersHex {
		// Sent as the exact decoded bytes, bypassing Header.Set's string
		// handling: a YAML string is Unicode text and cannot hold an invalid
		// UTF-8 byte directly (#70), so cases that need one spell it as hex
		// instead. This client's own check still applies even writing the map
		// directly - verified: it refuses NUL, 0x01, 0x1B, 0x7F and a bare CR
		// or LF, and allows everything else, HTAB (0x09) and any C1/UTF-8 byte
		// (0x80-0xFF) included - so a case naming one of the refused bytes can
		// only be exercised with a raw socket, not through this harness.
		decoded, herr := hex.DecodeString(hexValue)
		if herr != nil {
			return response{}, fmt.Errorf("headers_hex[%s]: %w", k, herr)
		}
		req.Header[http.CanonicalHeaderKey(k)] = []string{string(decoded)}
	}

	resp, err := client.Do(req)
	if err != nil {
		return response{}, err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return response{}, err
	}
	return response{status: resp.StatusCode, headers: resp.Header, body: raw}, nil
}

func assertExpected(t *testing.T, c conformance.Case, got response) {
	t.Helper()

	if want := c.Expect.Status; got.status != want {
		t.Errorf("status: want %d, got %d\nbody: %s", want, got.status, truncate(got.body))
	}

	for name, want := range c.Expect.Headers {
		if have := got.headers.Get(name); have != want {
			t.Errorf("header %s: want %q, got %q", name, want, have)
		}
	}

	if c.Expect.Cookies != nil {
		assertCookies(t, c, got)
	}

	switch {
	case c.Expect.BodyEmpty:
		if len(got.body) != 0 {
			t.Errorf("body: want empty, got %s", truncate(got.body))
		}
	case c.Expect.BodyFile != "" || c.Expect.BodyPrefixHex != "":
		if err := c.Expect.MatchBinary(conformance.FixturesDir(casesDir), got.body); err != nil {
			t.Errorf("body: %v", err)
		}
	case c.Expect.BodyRaw != "":
		if string(got.body) != c.Expect.BodyRaw {
			t.Errorf("body: want %q, got %q", c.Expect.BodyRaw, string(got.body))
		}
	case c.Expect.BodyJSON != nil:
		var have any
		if err := json.Unmarshal(got.body, &have); err != nil {
			t.Errorf("body: not JSON (%v): %s", err, truncate(got.body))
			return
		}
		// Round-trip the expectation through JSON so YAML's int/float and
		// map[string]any typing match the decoder's, rather than failing on a
		// difference that is only in Go's type system.
		want := normalise(t, c.Expect.BodyJSON)
		if err := conformance.MatchBody(want, have); err != nil {
			t.Errorf("body: %v\nwant %v\n got %v", err, want, have)
		}
	}
	assertBodyPaths(t, c, got)
}

// assertBodyPaths holds the parts of a JSON answer a case names by path: each
// body_json_at value present and matching, each body_absent path without a key.
func assertBodyPaths(t *testing.T, c conformance.Case, got response) {
	t.Helper()
	if len(c.Expect.BodyJSONAt) == 0 && len(c.Expect.BodyAbsent) == 0 {
		return
	}
	var have any
	if err := json.Unmarshal(got.body, &have); err != nil {
		t.Errorf("body: not JSON (%v): %s", err, truncate(got.body))
		return
	}
	for path, wantRaw := range c.Expect.BodyJSONAt {
		at, ok := conformance.LookupPath(have, path)
		if !ok {
			t.Errorf("body.%s: missing, want %v", path, wantRaw)
			continue
		}
		if err := conformance.MatchBody(normalise(t, wantRaw), at); err != nil {
			t.Errorf("body.%s: %v", path, err)
		}
	}
	for _, path := range c.Expect.BodyAbsent {
		if at, ok := conformance.LookupPath(have, path); ok {
			t.Errorf("body.%s: present (%v), want it absent", path, at)
		}
	}
}

// assertCookies holds every Set-Cookie to the case: each named cookie set
// exactly once and matching attribute by attribute, and nothing else set.
func assertCookies(t *testing.T, c conformance.Case, got response) {
	t.Helper()
	cookies, err := conformance.ParseSetCookies(got.headers)
	if err != nil {
		t.Error(err)
		return
	}
	date, _ := http.ParseTime(got.headers.Get("Date"))
	seen := map[string]int{}
	for _, ck := range cookies {
		seen[ck.Name]++
		want, ok := c.Expect.Cookies[ck.Name]
		if !ok {
			t.Errorf("cookie %s is set and the case does not expect it: %s", ck.Name, ck.Raw)
			continue
		}
		for _, bad := range conformance.CheckCookie(ck, want, date) {
			t.Errorf("cookie %s: %s\n  Set-Cookie: %s", ck.Name, bad, ck.Raw)
		}
	}
	for name := range c.Expect.Cookies {
		if n := seen[name]; n != 1 {
			t.Errorf("cookie %s: set %d time(s), want exactly once", name, n)
		}
	}
}

// assertRows holds each expect.rows query's result to the rows the case
// lists, in order.
func assertRows(t *testing.T, c conformance.Case, got [][]map[string]any) {
	t.Helper()
	for i, q := range c.Expect.Rows {
		want := normalise(t, q.Rows)
		have := normalise(t, got[i])
		if !reflect.DeepEqual(have, want) {
			t.Errorf("rows[%d] %s\n  want: %v\n  got:  %v", i, strings.TrimSpace(q.SQL), want, have)
		}
	}
}

// assertSameAs holds the answer to the server's own answer for the same_as
// request: status, every header but the per-response ones, and the body bytes.
func assertSameAs(t *testing.T, c conformance.Case, got, ref response) {
	t.Helper()
	s := c.Expect.SameAs

	if got.status != ref.status {
		t.Errorf("same_as %s %s: status %d, but that request answers %d", s.Method, s.Path, got.status, ref.status)
	}
	names := map[string]struct{}{}
	for n := range got.headers {
		names[n] = struct{}{}
	}
	for n := range ref.headers {
		names[n] = struct{}{}
	}
	for n := range names {
		if slices.ContainsFunc(perResponseHeaders, func(h string) bool { return strings.EqualFold(h, n) }) {
			continue
		}
		if g, r := got.headers.Values(n), ref.headers.Values(n); !reflect.DeepEqual(g, r) {
			t.Errorf("same_as %s %s: header %s is %q, but that request answers %q",
				s.Method, s.Path, n, strings.Join(g, ", "), strings.Join(r, ", "))
		}
	}
	if string(got.body) != string(ref.body) {
		t.Errorf("same_as %s %s: body %s, but that request answers %s",
			s.Method, s.Path, truncate(got.body), truncate(ref.body))
	}
}

func normalise(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("expectation is not JSON-encodable: %v", err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("expectation did not round-trip: %v", err)
	}
	return out
}

func truncate(b []byte) string {
	const limit = 512
	if len(b) == 0 {
		return "(empty)"
	}
	if len(b) <= limit {
		return string(b)
	}
	return string(b[:limit]) + fmt.Sprintf("... (%d bytes)", len(b))
}

// emptyDir removes everything in dir and leaves dir. A server that was never
// given one (the harness's own tests) has none to empty.
func emptyDir(dir string) error {
	if dir == "" {
		return nil
	}
	des, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, de := range des {
		if err := os.RemoveAll(filepath.Join(dir, de.Name())); err != nil {
			return err
		}
	}
	return nil
}
