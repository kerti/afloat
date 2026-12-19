package httpserver

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// POST /invitations/lookup and POST /auth/local/join (#203) through the router,
// the cross-site guard, the spec validator and the generated binding, over a
// real database. What the handlers decide for themselves is in
// auth/join_integration_test.go; here is what only the router and the contract
// decide: the body's shape, the disabled-local gate and the guard.

const (
	joinToken    = "joinjoinjoinjoinjoinjoinjoinjoinjoinjoinjoi"
	joinPassword = "kucing oranye di atap"
	secFetchSite = "Sec-Fetch-Site"
)

// seedInvitation inserts a live Invitation from the fixture's User, for the
// address, hashed as the server hashes it.
func (f invitationFixture) seedInvitation(t *testing.T, email, token string) {
	t.Helper()
	if _, err := f.tdb.Pool.Exec(context.Background(),
		`INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, expires_at, created_at) VALUES (?1, ?2, ?3, ?4, ?5, '2999-01-01T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
		testutil.NewUUID(t), f.householdID, email, auth.HashToken(token), f.userID); err != nil {
		t.Fatalf("insert invitation: %v", err)
	}
}

// anonymous is a request with no session and the headers a browser on the same
// origin sends, or whatever the test overrides.
func (f invitationFixture) anonymous(method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(secFetchSite, "same-origin")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func (f invitationFixture) counts(t *testing.T) string {
	t.Helper()
	var s string
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM users) || '/' || (SELECT count(*) FROM credentials) || '/' ||
		(SELECT count(*) FROM login_attempts) || '/' ||
		(SELECT count(*) FROM invitations WHERE accepted_at IS NULL)`).Scan(&s); err != nil {
		t.Fatalf("count: %v", err)
	}
	return s // users/credentials/login_attempts/pending invitations
}

func joinBody(extra string) string {
	return `{"token":"` + joinToken + `","user_display_name":"Dewi Putri","password":"` + joinPassword + `"` + extra + `}`
}

// The lookup is public: no session, no gate, no cache, and its dead answers are
// the same bytes however the token died.
func TestLookupThroughTheRouterIsPublicUncachedAndOneAnswerWhenDead(t *testing.T) {
	f := newInvitationFixture(t, true)
	f.seedInvitation(t, "newbie@example.com", joinToken)

	live := f.anonymous(http.MethodPost, "/invitations/lookup", `{"token":"`+joinToken+`"}`, nil)
	if live.Code != http.StatusOK {
		t.Fatalf("lookup = %d (%s), want 200 with no session", live.Code, live.Body.String())
	}
	if cc := live.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control = %q, want no-store", cc)
	}
	for _, want := range []string{`"household_display_name":"Home"`, `"inviter_user_display_name":"A"`, `"invited_email":"newbie@example.com"`} {
		if !strings.Contains(live.Body.String(), want) {
			t.Errorf("body %s lacks %s", live.Body.String(), want)
		}
	}

	unknown := f.anonymous(http.MethodPost, "/invitations/lookup", `{"token":"nobody-minted-this"}`, nil)
	mangled := f.anonymous(http.MethodPost, "/invitations/lookup", `{"token":""}`, nil)
	if unknown.Code != http.StatusConflict || !strings.Contains(unknown.Body.String(), `"code":"INVITATION_NO_LONGER_VALID"`) {
		t.Fatalf("an unknown token = %d %s, want 409 INVITATION_NO_LONGER_VALID", unknown.Code, unknown.Body.String())
	}
	if mangled.Code != unknown.Code || mangled.Body.String() != unknown.Body.String() {
		t.Errorf("an empty token answers %d %s, an unknown one %d %s; want the same bytes", mangled.Code, mangled.Body.String(), unknown.Code, unknown.Body.String())
	}
	if f.counts(t) != "1/0/0/1" {
		t.Errorf("tables = %s after lookups, want 1/0/0/1: a lookup writes nothing", f.counts(t))
	}
}

func TestLookupBodyFailuresAreTheContractsNotTheTokensOwn(t *testing.T) {
	f := newInvitationFixture(t, true)
	for name, tc := range map[string]struct{ body, want string }{
		"a missing token":                  {`{}`, `"args":{"field":"token","rule":"required"}`},
		"a token over 512 characters":      {`{"token":"` + strings.Repeat("t", 513) + `"}`, `"args":{"field":"token","rule":"max"}`},
		"a property the contract does not": {`{"token":"x","household_id":"y"}`, `"code":"INVALID_JSON_BODY"`},
		"a token that is not a string":     {`{"token":12}`, `"code":"INVALID_JSON_BODY"`},
	} {
		rec := f.anonymous(http.MethodPost, "/invitations/lookup", tc.body, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want 400 containing %s", name, rec.Code, rec.Body.String(), tc.want)
		}
	}
}

// Not provider-specific, so not behind the disabled-local gate; the join is.
func TestWithLocalOffTheLookupAnswersAndTheJoinIsAPathThatDoesNotExist(t *testing.T) {
	f := newInvitationFixture(t, false)
	f.seedInvitation(t, "newbie@example.com", joinToken)

	if rec := f.anonymous(http.MethodPost, "/invitations/lookup", `{"token":"`+joinToken+`"}`, nil); rec.Code != http.StatusOK {
		t.Errorf("lookup with local off = %d, want 200", rec.Code)
	}

	got := f.anonymous(http.MethodPost, "/auth/local/join", joinBody(""), nil)
	want := f.anonymous(http.MethodPost, "/no-such-route", joinBody(""), nil)
	if got.Code != http.StatusNotFound || got.Code != want.Code || got.Body.String() != want.Body.String() {
		t.Errorf("join with local off = %d %q, an unregistered path answers %d %q; want the same 404", got.Code, got.Body.String(), want.Code, want.Body.String())
	}
	if f.counts(t) != "1/0/0/1" {
		t.Errorf("tables = %s, want 1/0/0/1: nothing written, nothing recorded", f.counts(t))
	}
	if _, gated := localPaths[localJoinPath]; !gated {
		t.Error("the join is not in localPaths")
	}
	if _, gated := localPaths[basePath+"/invitations/lookup"]; gated {
		t.Error("the lookup is in localPaths")
	}
}

// What the contract refuses, it refuses before any handler rule: nothing hashed
// and nothing recorded, the Invitation still pending.
func TestJoinBodyFailuresAreTheContractsAndTouchNothing(t *testing.T) {
	f := newInvitationFixture(t, true)
	f.seedInvitation(t, "newbie@example.com", joinToken)
	before := f.counts(t)

	for name, tc := range map[string]struct{ body, want string }{
		"a missing user_display_name": {
			`{"token":"` + joinToken + `","password":"` + joinPassword + `"}`,
			`"args":{"field":"user_display_name","rule":"required"}`},
		"a name of 256 code points": {
			`{"token":"` + joinToken + `","user_display_name":"` + strings.Repeat("é", 256) + `","password":"` + joinPassword + `"}`,
			`"args":{"field":"user_display_name","rule":"max"}`},
		"a missing token": {
			`{"user_display_name":"Dewi","password":"` + joinPassword + `"}`,
			`"args":{"field":"token","rule":"required"}`},
		"a token over 512 characters": {
			`{"token":"` + strings.Repeat("t", 513) + `","user_display_name":"Dewi","password":"` + joinPassword + `"}`,
			`"args":{"field":"token","rule":"max"}`},
		"a missing password": {
			`{"token":"` + joinToken + `","user_display_name":"Dewi"}`,
			`"args":{"field":"password","rule":"required"}`},
		"a household_id":   {joinBody(`,"household_id":"0192f0a0-0000-7000-8000-000000000001"`), `"code":"INVALID_JSON_BODY"`},
		"an email":         {joinBody(`,"email":"someone.else@example.com"`), `"code":"INVALID_JSON_BODY"`},
		"an invited_email": {joinBody(`,"invited_email":"someone.else@example.com"`), `"code":"INVALID_JSON_BODY"`},
		"not JSON":         {`{`, `"code":"INVALID_JSON_BODY"`},
	} {
		rec := f.anonymous(http.MethodPost, "/auth/local/join", tc.body, nil)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want 400 containing %s", name, rec.Code, rec.Body.String(), tc.want)
		}
		if got := f.counts(t); got != before {
			t.Errorf("%s: tables = %s, was %s", name, got, before)
		}
	}
}

// A cross-site POST is refused by the guard before the handler: nothing hashed,
// so no attempt recorded, and the Invitation still pending.
func TestACrossSiteJoinIsBlockedAndHashesNothing(t *testing.T) {
	f := newInvitationFixture(t, true)
	f.seedInvitation(t, "newbie@example.com", joinToken)

	rec := f.anonymous(http.MethodPost, "/auth/local/join", joinBody(""), map[string]string{secFetchSite: "cross-site"})
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"CROSS_SITE_REQUEST_BLOCKED"`) {
		t.Fatalf("a cross-site join = %d %s, want 403 CROSS_SITE_REQUEST_BLOCKED", rec.Code, rec.Body.String())
	}
	if f.counts(t) != "1/0/0/1" {
		t.Errorf("tables = %s, want 1/0/0/1", f.counts(t))
	}
}

// The whole thing through the router: a 204 with the session cookie and no
// onboarding cookie, a /me that answers for the new User, and a second join of
// the same token that is the 409.
func TestJoinThroughTheRouterSignsThePersonIn(t *testing.T) {
	f := newInvitationFixture(t, true)
	f.seedInvitation(t, "newbie@example.com", joinToken)

	rec := f.anonymous(http.MethodPost, "/auth/local/join", joinBody(""), nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("join = %d (%s), want 204", rec.Code, rec.Body.String())
	}
	var session *http.Cookie
	for _, c := range rec.Result().Cookies() {
		switch c.Name {
		case auth.SessionCookieName:
			session = c
		case auth.OnboardingCookieName:
			t.Errorf("an onboarding cookie was set: %v", c)
		}
	}
	if session == nil || !session.HttpOnly || session.Path != "/" {
		t.Fatalf("session cookie = %v, want an HttpOnly one at /", session)
	}

	me := f.anonymous(http.MethodGet, "/me", "", map[string]string{"Cookie": auth.SessionCookieName + "=" + session.Value})
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"email":"newbie@example.com"`) || !strings.Contains(me.Body.String(), `"household_display_name":"Home"`) {
		t.Errorf("GET /me = %d %s, want the new User in Home", me.Code, me.Body.String())
	}

	again := f.anonymous(http.MethodPost, "/auth/local/join", joinBody(""), nil)
	if again.Code != http.StatusConflict || !strings.Contains(again.Body.String(), `"code":"INVITATION_NO_LONGER_VALID"`) {
		t.Errorf("a second join = %d %s, want 409 INVITATION_NO_LONGER_VALID", again.Code, again.Body.String())
	}
}

// "lookup" is a static path beside DELETE /invitations/{id}: it is never read as
// an id that revokes something.
func TestInvitationsLookupPathIsNeverARevokeOfAnIdCalledLookup(t *testing.T) {
	f := newInvitationFixture(t, true)
	f.seedInvitation(t, "newbie@example.com", joinToken)

	rec := f.do(http.MethodDelete, "/invitations/lookup", "", true)
	if rec.Code == http.StatusNoContent {
		t.Errorf("DELETE /invitations/lookup = 204, want a refusal")
	}
	if f.counts(t) != "1/0/0/1" {
		t.Errorf("tables = %s, want 1/0/0/1", f.counts(t))
	}
}

// Neither the token, the password nor any field of the body reaches a log
// line, from the router's request log through the handlers'.
func TestNeitherTheTokenNorThePasswordNorTheJoinBodyIsLoggedThroughTheRouter(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newInvitationFixture(t, true)
	f.seedInvitation(t, "a-distinctive-address-for-the-log-test@example.com", joinToken)
	const name = "A Distinctive Name For The Log Test"
	f.anonymous(http.MethodPost, "/invitations/lookup", `{"token":"`+joinToken+`","distinctive-extra":1}`, nil) // refused
	f.anonymous(http.MethodPost, "/invitations/lookup", `{"token":"`+joinToken+`"}`, nil)
	f.anonymous(http.MethodPost, "/auth/local/join", `{"token":"`+joinToken+`","user_display_name":"`+name+`","password":"`+joinPassword+`","distinctive-extra":1}`, nil) // refused
	rec := f.anonymous(http.MethodPost, "/auth/local/join", `{"token":"`+joinToken+`","user_display_name":"`+name+`","password":"`+joinPassword+`"}`, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("join = %d %s, want 204", rec.Code, rec.Body.String())
	}

	out := logs.String()
	if !strings.Contains(out, "request") {
		t.Fatalf("nothing was logged, so this proves nothing: %q", out)
	}
	for name, secret := range map[string]string{
		"the token":    joinToken,
		"its hash":     auth.HashToken(joinToken),
		"the password": joinPassword,
		"the name":     name,
		"the address":  "a-distinctive-address-for-the-log-test",
		"a body field": "user_display_name",
		"a body value": "distinctive-extra",
		"a session id": sessionCookieValue(t, rec),
	} {
		if strings.Contains(out, secret) {
			t.Errorf("a log line contains %s (%q):\n%s", name, secret, out)
		}
	}
}

// sessionCookieValue is the session cookie's value, picked by name.
func sessionCookieValue(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.SessionCookieName {
			return c.Value
		}
	}
	t.Fatal("no session cookie in the response")
	return ""
}

// AFLOAT_FOUNDING_DISABLED (#204, D7) closes registration at the door and leaves the
// contract's own body checks in front of it and joining untouched, through the
// router: a valid or weak-password register is 403 and writes nothing, a
// malformed body is still the validator's 400, and the seeded Invitation joins.
func TestFoundingDisabledRefusesRegistrationAndNeverJoining(t *testing.T) {
	f := newInvitationFixtureWith(t, true, true)
	f.seedInvitation(t, "newbie@example.com", joinToken)

	state := func() string {
		var s string
		if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT
			(SELECT count(*) FROM onboarding_handshakes) || '/' || (SELECT count(*) FROM login_attempts)`).Scan(&s); err != nil {
			t.Fatalf("count: %v", err)
		}
		return s // handshakes/login_attempts
	}

	for name, tc := range map[string]struct {
		body   string
		status int
		want   string
	}{
		"a valid register":       {`{"email":"new@example.com","password":"` + joinPassword + `"}`, http.StatusForbidden, `"code":"FOUNDING_DISABLED"`},
		"a weak password":        {`{"email":"new@example.com","password":"short"}`, http.StatusForbidden, `"code":"FOUNDING_DISABLED"`},
		"a malformed email":      {`{"email":"not-an-address","password":"short"}`, http.StatusBadRequest, `"args":{"field":"email","rule":"email"}`},
		"an undeclared property": {`{"email":"new@example.com","password":"` + joinPassword + `","household_id":"x"}`, http.StatusBadRequest, `"code":"INVALID_JSON_BODY"`},
		"a missing password":     {`{"email":"new@example.com"}`, http.StatusBadRequest, `"args":{"field":"password","rule":"required"}`},
	} {
		rec := f.anonymous(http.MethodPost, "/auth/local/register", tc.body, nil)
		if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s: %d %s, want %d containing %s", name, rec.Code, rec.Body.String(), tc.status, tc.want)
		}
		if got := rec.Result().Cookies(); len(got) != 0 {
			t.Errorf("%s: set cookies %v, want none", name, got)
		}
		if got := state(); got != "0/0" {
			t.Errorf("%s: handshakes/login_attempts = %s, want 0/0", name, got)
		}
	}

	rec := f.anonymous(http.MethodPost, "/auth/local/join", joinBody(""), nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("a join with founding disabled = %d %s, want 204", rec.Code, rec.Body.String())
	}
}
