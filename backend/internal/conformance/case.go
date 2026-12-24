// Package conformance holds what the HTTP conformance suite is written in: the
// case-file format and its loader, the assertions' helpers and the database the
// cases reset and read. The suite asserts that the real server answers each
// case as written, over a real socket.
//
// It is a test-only package (nothing outside tests imports it): the runner
// lives in conformance_test.go.
package conformance

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"

	yaml "go.yaml.in/yaml/v3"
)

// Case is one request and the answer the backend must give.
//
// Deliberately not generated from contract/openapi.yaml. The spec says what a
// response may look like; a case says what it IS, including the parts the spec
// cannot express - which status a specific bad body produces, what the error
// envelope's code is, what the cookie's attributes are. Generating these would
// re-derive the ambiguity the harness exists to remove.
type Case struct {
	// Name is what a failure is reported as. Required, and unique across files.
	Name string `yaml:"name"`

	// Issue optionally records the decision this case pins, so a case that
	// encodes a milestone ruling says which one.
	Issue string `yaml:"issue"`

	// Profile names the server configuration the case runs against; empty
	// means ProfileDefault. A case runs against its own profile only, so a
	// login case is never also run against a server where login is off.
	Profile string `yaml:"profile"`

	// Given runs before Request, on the same server and the same cookie jar,
	// after the database is reset to the seed. It is how a case reaches a
	// state - signed in, throttled, a session near its expiry - without
	// asserting on the way there, beyond each request step's status.
	Given []Step `yaml:"given"`

	Request Request `yaml:"request"`
	Expect  Expect  `yaml:"expect"`

	// SourceFile is set by Load, for error messages. Not part of the format.
	SourceFile string `yaml:"-"`
}

type Request struct {
	Method string `yaml:"method"`
	// Path is relative to the backend's base URL, so it excludes /api.
	Path string `yaml:"path"`
	// RawTarget is Path's alternative for a case that needs bytes on the wire
	// url.Parse would otherwise normalise out of existence - a literal
	// backslash, say, which Go's own http.Client silently percent-encodes to
	// %5C before RawTarget existed, so a case naming one never actually
	// reached the router (#64). Sent verbatim as the request line's target,
	// via URL.Opaque, after the base path: never escaped, never re-parsed.
	// Relative to the backend's base URL, so it excludes /api, same as Path,
	// and takes its leading slash the same way.
	RawTarget string            `yaml:"raw_target"`
	Headers   map[string]string `yaml:"headers"`
	// HeadersHex is Headers' alternative for a value that is not valid UTF-8 -
	// a YAML string is Unicode text, so it cannot hold arbitrary bytes, and a
	// `\xHH` escape in YAML means the Unicode code point U+00HH, not the raw
	// byte (#70: proving sessions.user_agent's invalid-UTF-8 rows needs the
	// raw byte on the wire, such as a lone 0x85). Each value is hex, decoded
	// and sent as the header's exact bytes. validate() rejects a name also
	// set in Headers (case-insensitively: HTTP header names are) and rejects
	// Host outright, which Headers gives its own connection-level meaning to
	// (do() sets req.Host, never a literal Host header) that raw bytes have
	// no equivalent for.
	HeadersHex map[string]string `yaml:"headers_hex"`
	// Body is sent verbatim. A string rather than a map, because some cases
	// exist precisely to send bytes that are not valid JSON.
	Body string `yaml:"body"`
	// Pad expands the one `{pad}` in Body, for a body too large to write
	// out: the 1 MiB cap's cases send one and a half.
	Pad *Pad `yaml:"pad"`
	// BodyFile is Body's alternative for bytes a YAML string cannot hold: a
	// gzip, a multipart upload with a binary part. Its value is a path under
	// the fixtures directory (FixturesDir), slash-separated, and the file is
	// sent verbatim. Exclusive with Body and Pad.
	BodyFile string `yaml:"body_file"`
}

type Pad struct {
	With  string `yaml:"with"`
	Count int    `yaml:"count"`
}

const padToken = "{pad}"

// SentBody is the body as it goes on the wire.
func (r Request) SentBody() string {
	if r.Pad == nil {
		return r.Body
	}
	return strings.Replace(r.Body, padToken, strings.Repeat(r.Pad.With, r.Pad.Count), 1)
}

// SentBytes is the body as it goes on the wire, a BodyFile read from
// fixturesDir included. SentBody is the same for a request with no file.
func (r Request) SentBytes(fixturesDir string) ([]byte, error) {
	if r.BodyFile == "" {
		return []byte(r.SentBody()), nil
	}
	b, err := readFixture(fixturesDir, r.BodyFile)
	if err != nil {
		return nil, fmt.Errorf("body_file %s: %w", r.BodyFile, err)
	}
	return b, nil
}

// FixturesDir is where the files a case names live: the directory beside the
// cases directory, which also holds seed.sql.
func FixturesDir(casesDir string) string {
	return filepath.Join(filepath.Dir(filepath.Clean(casesDir)), "fixtures")
}

// fixturePathOK is whether name stays inside the fixtures directory: relative,
// slash-separated, and no step upward.
func fixturePathOK(name string) bool {
	if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || filepath.IsAbs(name) {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// ReadFixture is the bytes of a file under the fixtures directory, which the name
// may not leave.
func ReadFixture(fixturesDir, name string) ([]byte, error) {
	return readFixture(fixturesDir, name)
}

func readFixture(fixturesDir, name string) ([]byte, error) {
	if !fixturePathOK(name) {
		return nil, fmt.Errorf("must stay inside the fixtures directory (a relative, slash-separated path with no .. in it)")
	}
	return os.ReadFile(filepath.Join(fixturesDir, filepath.FromSlash(name))) //nolint:gosec // checked by fixturePathOK
}

// OffsiteObject is an object the fake off-site destination already holds: for the
// state no request can reach (the uploader is not running in the suite), a Backup
// somebody uploaded, or a file somebody else put in the bucket.
type OffsiteObject struct {
	// Key is the object's key at the destination, verbatim.
	Key string `yaml:"key"`
	// BodyFile is a path under the fixtures directory, as Request.BodyFile is. Its
	// bytes are the object's, unless Passphrase is set.
	BodyFile string `yaml:"body_file"`
	// Passphrase, when set, has the runner encrypt BodyFile's bytes with it, as the
	// uploader would (age, a passphrase recipient, work factor 17), so that a
	// fixture is a plain Backup and not a ciphertext that differs on every run.
	Passphrase string `yaml:"passphrase"`
}

// Step is one thing Given does: a request whose status must match, SQL run
// against the backend's database, the off-site settings file written, or an
// object put in the fake destination. Exactly one.
type Step struct {
	Request *Request `yaml:"request"`
	// Status is required on a request step: a setup login that silently
	// failed would otherwise make every assertion after it about the wrong
	// state.
	Status int `yaml:"status"`

	// SQL moves persisted state where no request can, such as a session's
	// expiry into the past. Run as one statement batch, no results read.
	SQL string `yaml:"sql"`

	// OffsiteSettingsFile writes this text, verbatim, as the off-site settings
	// file (mode 0600), for the state no request can reach: a file the server
	// cannot read. The file is removed before every case.
	OffsiteSettingsFile string `yaml:"offsite_settings_file"`

	// OffsiteObject puts an object in the fake off-site destination, which is
	// emptied before every case. Order matters: the key generation a save chooses
	// is one past the highest the destination holds when it is saved.
	OffsiteObject *OffsiteObject `yaml:"offsite_object"`

	// Save names what a request step's JSON answer gives the steps and the
	// request after it: each key is a name, each value a dotted path into the
	// answer (as in expect.body_json_at, where an array is not indexed). A later
	// request's path and body may say {{name}}, and it is replaced by the saved
	// text. It exists for the one thing no case can know, a minted handle (the
	// Restore's staging handle). Only a string or a number can be saved.
	Save map[string]string `yaml:"save"`
}

// saveToken is how a request says a saved value goes here: {{name}}.
func saveToken(name string) string { return "{{" + name + "}}" }

// Expand is the request with each {{name}} in its path and body replaced by the
// value saved under it. A request that names nothing saved is returned as it is.
func (r Request) Expand(saved map[string]string) Request {
	for name, value := range saved {
		r.Path = strings.ReplaceAll(r.Path, saveToken(name), value)
		r.Body = strings.ReplaceAll(r.Body, saveToken(name), value)
	}
	return r
}

// Expect is the asserted answer. Anything not named here is not checked, so a
// case says everything about the answer that matters.
type Expect struct {
	Status int `yaml:"status"`

	// Headers are compared exactly, by value, case-insensitively on the name.
	Headers map[string]string `yaml:"headers"`

	// BodyJSON is compared as parsed JSON, so key order and whitespace do not
	// matter. Use BodyRaw when the bytes themselves are the assertion. A string
	// of the form "<re:REGEXP>" matches any string the whole of which REGEXP
	// matches, for the one thing no case can know: a date derived from the
	// server's clock (see MatchBody). Everything else is compared exactly, so a
	// key the case does not name is still a failure.
	BodyJSON any    `yaml:"body_json"`
	BodyRaw  string `yaml:"body_raw"`

	// BodyJSONAt and BodyAbsent assert part of a JSON answer, by dotted path
	// through objects ("trajectory.buffer_days"), for an answer too clock-bound
	// to state whole: GET /dashboard's chart has a point for each day of a
	// Period whose length Today decides. Each value in BodyJSONAt is compared as
	// in BodyJSON (so "<re:...>" works); each path in BodyAbsent must have no
	// key at all, and a key holding null is present. They may sit beside
	// BodyJSON and do not loosen it.
	BodyJSONAt map[string]any `yaml:"body_json_at"`
	BodyAbsent []string       `yaml:"body_absent"`

	// BodyFile and BodyPrefixHex assert an answer that is bytes and not text,
	// a download. BodyFile is a path under the fixtures directory whose bytes
	// the body must equal exactly; BodyPrefixHex is hex the body must begin
	// with, for an answer whose remainder a case cannot know (a gzip's header
	// carries no clock here, but the rest is not worth pinning). A failure
	// names where the answer differs and never prints it: a Backup is not
	// something to write into a log.
	BodyFile      string `yaml:"body_file"`
	BodyPrefixHex string `yaml:"body_prefix_hex"`

	// BodyEmpty asserts a zero-length body, which is distinct from "no
	// assertion" and is what every 204 in this contract requires.
	BodyEmpty bool `yaml:"body_empty"`

	// SameAs is a second request, sent to the same server, whose whole answer
	// this one must equal. It asserts a relation rather than bytes: "answers
	// exactly like an unregistered path" (#24) holds whatever that path's
	// answer happens to be.
	SameAs *Request `yaml:"same_as"`

	// Cookies asserts every Set-Cookie on the answer, by cookie name. A nil map
	// asserts nothing; an empty one (`cookies: {}`) asserts that no cookie is
	// set at all, and any cookie not named is a failure.
	Cookies map[string]CookieExpect `yaml:"cookies"`

	// Rows are queries run against the backend's database after the request,
	// each with the rows it must return: a response can be right while the
	// row behind it is not.
	Rows []RowsExpect `yaml:"rows"`
}

// CookieExpect is one Set-Cookie, attribute by attribute. Every field but
// Domain is required, so a case cannot quietly leave an attribute unpinned.
type CookieExpect struct {
	// Value is compared exactly; ValuePattern is a regular expression the
	// whole value must match, for a minted token. Exactly one of the two.
	Value        *string `yaml:"value"`
	ValuePattern string  `yaml:"value_pattern"`

	Path *string `yaml:"path"`
	// Domain empty asserts the attribute is absent: the session cookie is
	// host-only (BOOTSTRAP.md §5).
	Domain   string `yaml:"domain"`
	MaxAge   *int   `yaml:"max_age"`
	HTTPOnly *bool  `yaml:"http_only"`
	Secure   *bool  `yaml:"secure"`
	SameSite string `yaml:"same_site"`

	// Expires is a relation, because the value is an instant: `absent`,
	// `past` (at or before the response's Date), or `max-age` (Date plus
	// Max-Age, to within ExpiresTolerance).
	Expires string `yaml:"expires"`
}

const (
	ExpiresAbsent = "absent"
	ExpiresPast   = "past"
	ExpiresMaxAge = "max-age"
)

// RowsExpect is a query and the rows it must return, in order. Every column is
// text, an integer or NULL (a boolean is 0 or 1; money is read with moneystr(),
// README "SQL in a case"): a column of any other type is refused, so that the
// comparison never depends on how a driver renders it.
type RowsExpect struct {
	SQL  string           `yaml:"sql"`
	Rows []map[string]any `yaml:"rows"`
}

const (
	ProfileDefault = "default"
	// ProfileLocalDisabled is AFLOAT_AUTH_LOCAL_ENABLED=false with Google on, since a
	// backend refuses to boot with no provider at all.
	ProfileLocalDisabled = "local-disabled"
	// ProfileFoundingDisabled is AFLOAT_FOUNDING_DISABLED=true with local auth on: a
	// person can still register and reach the gate, which refuses to found.
	ProfileFoundingDisabled = "founding-disabled"
	// ProfileMailEnabled is an SMTP host set (with a port and a sender, as `serve`
	// requires): GET /me says mail_enabled. Nothing in a run connects to it.
	ProfileMailEnabled = "mail-enabled"
)

// validateBinary rejects the binary body assertions that could never be checked
// or would check nothing.
func (e Expect) validateBinary(fixturesDir, name string) error {
	if e.BodyFile == "" && e.BodyPrefixHex == "" {
		return nil
	}
	if e.BodyFile != "" && e.BodyPrefixHex != "" {
		return fmt.Errorf("%s: expect.body_file and expect.body_prefix_hex are mutually exclusive", name)
	}
	if e.BodyJSON != nil || e.BodyRaw != "" {
		return fmt.Errorf("%s: expect.body_file and expect.body_prefix_hex are mutually exclusive with body_json and body_raw", name)
	}
	if len(e.BodyJSONAt) > 0 || len(e.BodyAbsent) > 0 {
		return fmt.Errorf("%s: expect.body_json_at and expect.body_absent assert a JSON body, so they cannot be combined with body_file or body_prefix_hex", name)
	}
	if e.BodyFile != "" {
		if _, err := readFixture(fixturesDir, e.BodyFile); err != nil {
			return fmt.Errorf("%s: expect.body_file %s: %w", name, e.BodyFile, err)
		}
	}
	if e.BodyPrefixHex != "" {
		if _, err := hex.DecodeString(e.BodyPrefixHex); err != nil {
			return fmt.Errorf("%s: expect.body_prefix_hex is not valid hex: %w", name, err)
		}
	}
	return nil
}

// MatchBinary checks an answer against BodyFile or BodyPrefixHex; with neither
// it asserts nothing. The error says where the answer differs, never what it
// holds.
func (e Expect) MatchBinary(fixturesDir string, got []byte) error {
	switch {
	case e.BodyFile != "":
		want, err := readFixture(fixturesDir, e.BodyFile)
		if err != nil {
			return fmt.Errorf("body_file %s: %w", e.BodyFile, err)
		}
		if len(got) != len(want) {
			return fmt.Errorf("body is %d bytes, want %d (%s)", len(got), len(want), e.BodyFile)
		}
		for i := range want {
			if got[i] != want[i] {
				return fmt.Errorf("body first differs at byte %d (%s)", i, e.BodyFile)
			}
		}
	case e.BodyPrefixHex != "":
		want, err := hex.DecodeString(e.BodyPrefixHex)
		if err != nil {
			return fmt.Errorf("body_prefix_hex is not valid hex: %w", err)
		}
		if !bytes.HasPrefix(got, want) {
			return fmt.Errorf("body does not begin with %s", strings.ToLower(e.BodyPrefixHex))
		}
	}
	return nil
}

// Profiles is every configuration the suite builds a server for.
var Profiles = []string{ProfileDefault, ProfileLocalDisabled, ProfileFoundingDisabled, ProfileMailEnabled}

// ProfileOf is the profile a case runs against.
func (c *Case) ProfileOf() string {
	if c.Profile == "" {
		return ProfileDefault
	}
	return c.Profile
}

// Load reads every *.yaml in dir, sorted by filename then by case name, so a
// run reports in a stable order.
func Load(dir string) ([]Case, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no case files in %s", dir)
	}
	sort.Strings(paths)

	var all []Case
	seen := map[string]string{}
	for _, p := range paths {
		b, err := os.ReadFile(p) //nolint:gosec // paths come from our own glob
		if err != nil {
			return nil, err
		}
		// KnownFields: a misspelt or retired key would otherwise be dropped
		// without a word, and the assertion it meant to make with it.
		var cases []Case
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true)
		if err := dec.Decode(&cases); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		for i := range cases {
			c := &cases[i]
			c.SourceFile = filepath.Base(p)
			if err := c.validate(FixturesDir(dir)); err != nil {
				return nil, fmt.Errorf("%s: %w", p, err)
			}
			if prev, dup := seen[c.Name]; dup {
				return nil, fmt.Errorf("%s: duplicate case name %q, already in %s", p, c.Name, prev)
			}
			seen[c.Name] = c.SourceFile
		}
		all = append(all, cases...)
	}
	return all, nil
}

// validate rejects a case that would silently assert nothing. A case file is
// hand-written, and the failure it is most likely to have is an empty expect
// block that passes against any answer at all.
func (c *Case) validate(fixturesDir string) error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("a case has no name")
	}
	if err := c.Request.validate(fixturesDir, c.Name, "request"); err != nil {
		return err
	}
	if c.Expect.Status == 0 {
		return fmt.Errorf("%s: expect.status is required", c.Name)
	}
	if c.Expect.BodyJSON != nil && c.Expect.BodyRaw != "" {
		return fmt.Errorf("%s: expect.body_json and expect.body_raw are mutually exclusive", c.Name)
	}
	if err := validateBodyPlaceholders(c.Expect.BodyJSON); err != nil {
		return fmt.Errorf("%s: expect.body_json: %w", c.Name, err)
	}
	if err := validateBodyPlaceholders(c.Expect.BodyJSONAt); err != nil {
		return fmt.Errorf("%s: expect.body_json_at: %w", c.Name, err)
	}
	for path := range c.Expect.BodyJSONAt {
		if strings.TrimSpace(path) == "" || strings.HasPrefix(path, ".") || strings.HasSuffix(path, ".") || strings.Contains(path, "..") {
			return fmt.Errorf("%s: expect.body_json_at path %q is not a dotted path", c.Name, path)
		}
	}
	for _, path := range c.Expect.BodyAbsent {
		if strings.TrimSpace(path) == "" || strings.HasPrefix(path, ".") || strings.HasSuffix(path, ".") || strings.Contains(path, "..") {
			return fmt.Errorf("%s: expect.body_absent path %q is not a dotted path", c.Name, path)
		}
	}
	if (len(c.Expect.BodyJSONAt) > 0 || len(c.Expect.BodyAbsent) > 0) && (c.Expect.BodyRaw != "" || c.Expect.BodyEmpty) {
		return fmt.Errorf("%s: expect.body_json_at and expect.body_absent assert a JSON body, so they cannot be combined with body_raw or body_empty", c.Name)
	}
	if c.Expect.BodyEmpty && (c.Expect.BodyJSON != nil || c.Expect.BodyRaw != "" || c.Expect.BodyFile != "" || c.Expect.BodyPrefixHex != "") {
		return fmt.Errorf("%s: expect.body_empty cannot be combined with a body assertion", c.Name)
	}
	if err := c.Expect.validateBinary(fixturesDir, c.Name); err != nil {
		return err
	}
	if !slices.Contains(Profiles, c.ProfileOf()) {
		return fmt.Errorf("%s: unknown profile %q, want one of %v", c.Name, c.Profile, Profiles)
	}
	if s := c.Expect.SameAs; s != nil {
		if err := s.validate(fixturesDir, c.Name, "expect.same_as"); err != nil {
			return err
		}
		if reflect.DeepEqual(*s, c.Request) {
			return fmt.Errorf("%s: expect.same_as is identical to request; it would only ever compare an answer "+
				"to itself, which asserts nothing", c.Name)
		}
	}
	for i, g := range c.Given {
		at := fmt.Sprintf("given[%d]", i)
		kinds := 0
		for _, set := range []bool{g.Request != nil, strings.TrimSpace(g.SQL) != "", g.OffsiteSettingsFile != "", g.OffsiteObject != nil} {
			if set {
				kinds++
			}
		}
		if kinds > 1 {
			return fmt.Errorf("%s: %s is one of request, sql, offsite_settings_file or offsite_object, not both", c.Name, at)
		}
		switch {
		case g.Request != nil:
			if err := g.Request.validate(fixturesDir, c.Name, at+".request"); err != nil {
				return err
			}
			if g.Status == 0 {
				return fmt.Errorf("%s: %s.status is required on a request step", c.Name, at)
			}
			for name, path := range g.Save {
				if name == "" || strings.TrimSpace(path) == "" {
					return fmt.Errorf("%s: %s.save needs a name and a path for each value", c.Name, at)
				}
			}
		case strings.TrimSpace(g.SQL) != "":
			if g.Status != 0 {
				return fmt.Errorf("%s: %s.status belongs to a request step", c.Name, at)
			}
			if len(g.Save) > 0 {
				return fmt.Errorf("%s: %s.save belongs to a request step", c.Name, at)
			}
		case g.OffsiteSettingsFile != "":
			if g.Status != 0 || len(g.Save) > 0 {
				return fmt.Errorf("%s: %s.status and save belong to a request step", c.Name, at)
			}
		case g.OffsiteObject != nil:
			if g.Status != 0 || len(g.Save) > 0 {
				return fmt.Errorf("%s: %s.status and save belong to a request step", c.Name, at)
			}
			if g.OffsiteObject.Key == "" {
				return fmt.Errorf("%s: %s.offsite_object.key is required", c.Name, at)
			}
			if _, err := readFixture(fixturesDir, g.OffsiteObject.BodyFile); err != nil {
				return fmt.Errorf("%s: %s.offsite_object.body_file: %w", c.Name, at, err)
			}
		default:
			return fmt.Errorf("%s: %s has neither request nor sql (nor offsite_settings_file or offsite_object)", c.Name, at)
		}
	}
	for name, ck := range c.Expect.Cookies {
		if err := ck.validate(); err != nil {
			return fmt.Errorf("%s: expect.cookies.%s: %w", c.Name, name, err)
		}
	}
	for i, r := range c.Expect.Rows {
		if strings.TrimSpace(r.SQL) == "" {
			return fmt.Errorf("%s: expect.rows[%d].sql is required", c.Name, i)
		}
		if r.Rows == nil {
			return fmt.Errorf("%s: expect.rows[%d].rows is required; write `rows: []` to assert none", c.Name, i)
		}
	}
	return nil
}

// bodyPlaceholder is the "<re:...>" spelling of a leaf that matches a pattern
// and not a value.
var bodyPlaceholder = regexp.MustCompile(`^<re:(.*)>$`)

// MatchBody compares an answer's parsed JSON with a case's expectation: objects
// by exactly their keys, arrays by length and position, and every leaf by value,
// except that an expected string of the form "<re:REGEXP>" matches a string the
// whole of which REGEXP matches. It returns nil on a match, else why not.
func MatchBody(want, have any) error {
	switch w := want.(type) {
	case map[string]any:
		h, ok := have.(map[string]any)
		if !ok {
			return fmt.Errorf("want an object, got %v", have)
		}
		for k := range h {
			if _, named := w[k]; !named {
				return fmt.Errorf("unexpected key %q", k)
			}
		}
		for k, wv := range w {
			hv, present := h[k]
			if !present {
				return fmt.Errorf("missing key %q", k)
			}
			if err := MatchBody(wv, hv); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	case []any:
		h, ok := have.([]any)
		if !ok {
			return fmt.Errorf("want an array, got %v", have)
		}
		if len(h) != len(w) {
			return fmt.Errorf("want %d items, got %d", len(w), len(h))
		}
		for i := range w {
			if err := MatchBody(w[i], h[i]); err != nil {
				return fmt.Errorf("[%d]: %w", i, err)
			}
		}
		return nil
	case string:
		if m := bodyPlaceholder.FindStringSubmatch(w); m != nil {
			hs, ok := have.(string)
			if !ok {
				return fmt.Errorf("want a string matching %s, got %v", m[1], have)
			}
			if !regexp.MustCompile(`^(?:` + m[1] + `)$`).MatchString(hs) {
				return fmt.Errorf("%q does not match %s", hs, m[1])
			}
			return nil
		}
	}
	if !reflect.DeepEqual(want, have) {
		return fmt.Errorf("want %v, got %v", want, have)
	}
	return nil
}

// LookupPath follows a dotted path through nested objects. It reports whether
// every key on the way was there; a key holding null is there.
func LookupPath(doc any, path string) (any, bool) {
	cur := doc
	for _, key := range strings.Split(path, ".") {
		obj, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = obj[key]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// validateBodyPlaceholders refuses an expectation holding a "<re:...>" whose
// regexp does not compile, at load time rather than in the middle of a run.
func validateBodyPlaceholders(v any) error {
	switch t := v.(type) {
	case map[string]any:
		for _, e := range t {
			if err := validateBodyPlaceholders(e); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range t {
			if err := validateBodyPlaceholders(e); err != nil {
				return err
			}
		}
	case string:
		if m := bodyPlaceholder.FindStringSubmatch(t); m != nil {
			if _, err := regexp.Compile(m[1]); err != nil {
				return fmt.Errorf("%q: %w", t, err)
			}
		}
	}
	return nil
}

func (r *Request) validate(fixturesDir, caseName, at string) error {
	if r.Method == "" {
		return fmt.Errorf("%s: %s.method is required", caseName, at)
	}
	switch {
	case r.Path != "" && r.RawTarget != "":
		return fmt.Errorf("%s: %s.path and %s.raw_target are mutually exclusive", caseName, at, at)
	case strings.HasPrefix(r.RawTarget, "*") || strings.Contains(r.RawTarget, "://"):
		// The asterisk-form request-target (RFC 9110 §7.1: "*", or a ruling
		// #70 shape such as "*?x=1") and the absolute-form (a full URI, e.g.
		// "http://x*") are never nested under the API base, so the "/" prefix
		// rule does not apply to either.
	case r.RawTarget != "":
		if !strings.HasPrefix(r.RawTarget, "/") {
			return fmt.Errorf("%s: %s.raw_target must start with / (or be an asterisk-form or absolute-form "+
				"target) and exclude the /api base", caseName, at)
		}
	case !strings.HasPrefix(r.Path, "/"):
		return fmt.Errorf("%s: %s.path must start with / and exclude the /api base", caseName, at)
	}
	for name, hexValue := range r.HeadersHex {
		if strings.EqualFold(name, "Host") {
			return fmt.Errorf("%s: %s.headers_hex.%s: Host has no raw-bytes equivalent - do() sets req.Host from "+
				"%s.headers.Host, never a literal header - so put it there instead", caseName, at, name, at)
		}
		for other := range r.Headers {
			if strings.EqualFold(name, other) {
				return fmt.Errorf("%s: %s.headers_hex.%s also appears in %s.headers.%s (header names are "+
					"case-insensitive)", caseName, at, name, at, other)
			}
		}
		if _, err := hex.DecodeString(hexValue); err != nil {
			return fmt.Errorf("%s: %s.headers_hex.%s is not valid hex: %w", caseName, at, name, err)
		}
	}
	if r.BodyFile != "" {
		if r.Body != "" {
			return fmt.Errorf("%s: %s.body_file and %s.body are mutually exclusive", caseName, at, at)
		}
		if r.Pad != nil {
			return fmt.Errorf("%s: %s.body_file and %s.pad are mutually exclusive", caseName, at, at)
		}
		if _, err := readFixture(fixturesDir, r.BodyFile); err != nil {
			return fmt.Errorf("%s: %s.body_file %s: %w", caseName, at, r.BodyFile, err)
		}
	}
	if r.Pad != nil {
		if r.Pad.With == "" || r.Pad.Count <= 0 {
			return fmt.Errorf("%s: %s.pad needs a non-empty `with` and a positive `count`", caseName, at)
		}
		if strings.Count(r.Body, padToken) != 1 {
			return fmt.Errorf("%s: %s.pad needs exactly one %s in the body", caseName, at, padToken)
		}
	}
	return nil
}

func (ck *CookieExpect) validate() error {
	switch {
	case ck.Value != nil && ck.ValuePattern != "":
		return fmt.Errorf("value and value_pattern are mutually exclusive")
	case ck.Value == nil && ck.ValuePattern == "":
		return fmt.Errorf("one of value or value_pattern is required")
	}
	if ck.ValuePattern != "" {
		if _, err := regexp.Compile(ck.ValuePattern); err != nil {
			return fmt.Errorf("value_pattern: %w", err)
		}
	}
	missing := []string{}
	if ck.Path == nil {
		missing = append(missing, "path")
	}
	if ck.MaxAge == nil {
		missing = append(missing, "max_age")
	}
	if ck.HTTPOnly == nil {
		missing = append(missing, "http_only")
	}
	if ck.Secure == nil {
		missing = append(missing, "secure")
	}
	if ck.SameSite == "" {
		missing = append(missing, "same_site")
	}
	if len(missing) > 0 {
		return fmt.Errorf("every attribute is pinned, and these are missing: %s", strings.Join(missing, ", "))
	}
	if !slices.Contains([]string{ExpiresAbsent, ExpiresPast, ExpiresMaxAge}, ck.Expires) {
		return fmt.Errorf("expires must be %s, %s or %s, not %q", ExpiresAbsent, ExpiresPast, ExpiresMaxAge, ck.Expires)
	}
	return nil
}
