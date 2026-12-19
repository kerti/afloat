package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/invitation"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// POST /invitations, GET /invitations and DELETE /invitations/{id} (#202),
// through the router, the session check, the spec validator and the generated
// binding, over a real database.

type invitationFixture struct {
	tdb         *testutil.TestDB
	srv         http.Handler
	householdID uuid.UUID
	userID      uuid.UUID
	cookie      string
}

func newInvitationFixture(t *testing.T, localEnabled bool) invitationFixture {
	t.Helper()
	return newInvitationFixtureWith(t, localEnabled, false)
}

// newInvitationFixtureWith is newInvitationFixture with AFLOAT_FOUNDING_DISABLED as
// given, on both the system and auth handlers as main wires them.
func newInvitationFixtureWith(t *testing.T, localEnabled, foundingDisabled bool) invitationFixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	householdID := tdb.CreateHousehold(t, "Home")
	userID := tdb.CreateUser(t, householdID, "a@example.com", "A")

	const token = "a-session-token-for-the-invitation-tests"
	if _, err := tdb.Queries.CreateSession(context.Background(), db.CreateSessionParams{
		ID:        auth.HashToken(token),
		Now:       pgtypeTimestamptz(time.Now()),
		UserID:    userID,
		ExpiresAt: pgtypeTimestamptz(time.Now().Add(24 * time.Hour)),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	srv := New(Deps{
		System: system.New(system.Deps{Querier: tdb.Queries, Version: "test", LocalEnabled: localEnabled, GoogleEnabled: !localEnabled, FoundingDisabled: foundingDisabled}),
		Auth: auth.New(auth.Deps{
			Querier:            tdb.Queries,
			Beginner:           tdb.Pool,
			SessionTTL:         30 * 24 * time.Hour,
			SessionMaxLifetime: 90 * 24 * time.Hour,
			CookieSecure:       true,
			FoundingDisabled:   foundingDisabled,
		}),
		Invitation:     invitation.New(invitation.Deps{Querier: tdb.Queries, Beginner: tdb.Pool}),
		HandlerTimeout: testHandlerTimeout,
	})
	return invitationFixture{tdb: tdb, srv: srv, householdID: householdID, userID: userID, cookie: auth.SessionCookieName + "=" + token}
}

func (f invitationFixture) do(method, path, body string, withSession bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if withSession {
		req.Header.Set("Cookie", f.cookie)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

type createdBody struct {
	Invitation struct {
		ID           string `json:"id"`
		InvitedEmail string `json:"invited_email"`
		CreatedAt    string `json:"created_at"`
		ExpiresAt    string `json:"expires_at"`
	} `json:"invitation"`
	Token string `json:"token"`
}

func (f invitationFixture) invite(t *testing.T, email string) createdBody {
	t.Helper()
	rec := f.do(http.MethodPost, "/invitations", `{"invited_email":"`+email+`"}`, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /invitations = %d, want 201 (body %s)", rec.Code, rec.Body.String())
	}
	var out createdBody
	dec := json.NewDecoder(strings.NewReader(rec.Body.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return out
}

func (f invitationFixture) count(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT count(*) FROM invitations`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

const (
	validationBody = `{"code":"VALIDATION","args":{"field":"invited_email","rule":`
	notFoundBody   = `{"code":"NOT_FOUND"}`
	unknownID      = "0192f0a0-0000-7000-8000-00000000dead"
)

var tokenRun = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func TestCreateInvitationThroughTheRouter(t *testing.T) {
	f := newInvitationFixture(t, true)

	rec := f.do(http.MethodPost, "/invitations", `{"invited_email":"  Bob@Example.com "}`, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Errorf("Cache-Control = %q: an answer holding a secret must not be cached", cc)
	}
	var generic map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &generic); err != nil || len(generic) != 2 {
		t.Fatalf("body %s is not exactly {invitation, token}: %v", rec.Body.String(), err)
	}
	var made createdBody
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil {
		t.Fatal(err)
	}
	if !tokenRun.MatchString(made.Token) {
		t.Errorf("token %q is not 43 base64url characters", made.Token)
	}
	if made.Invitation.InvitedEmail != "bob@example.com" {
		t.Errorf("invited_email = %q", made.Invitation.InvitedEmail)
	}
	created, err1 := time.Parse(time.RFC3339Nano, made.Invitation.CreatedAt)
	expires, err2 := time.Parse(time.RFC3339Nano, made.Invitation.ExpiresAt)
	if !strings.HasSuffix(made.Invitation.CreatedAt, "Z") || !strings.HasSuffix(made.Invitation.ExpiresAt, "Z") {
		t.Errorf("created_at %q and expires_at %q are not UTC", made.Invitation.CreatedAt, made.Invitation.ExpiresAt)
	}
	if err1 != nil || err2 != nil || expires.Sub(created) != 72*time.Hour {
		t.Errorf("created_at %q and expires_at %q are not RFC 3339 instants 72h apart", made.Invitation.CreatedAt, made.Invitation.ExpiresAt)
	}

	rec = f.do(http.MethodGet, "/invitations", "", true)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), made.Token) || strings.Contains(rec.Body.String(), auth.HashToken(made.Token)) {
		t.Errorf("list = %d %s, want 200 without the token or its hash", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), made.Invitation.ID) {
		t.Errorf("list %s does not carry the new id", rec.Body.String())
	}
}

// The contract's shape first, then EMAIL_TAKEN: a body the validator refuses is
// refused whatever the address holds, so it never confirms one.
func TestCreateInvitationValidationComesBeforeEmailTaken(t *testing.T) {
	f := newInvitationFixture(t, true)

	for _, tc := range []struct {
		name, body, want string
	}{
		{"a missing address", `{}`, validationBody + `"required"}}`},
		{"a malformed address", `{"invited_email":"not-an-address"}`, validationBody + `"email"}}`},
		{"an empty address", `{"invited_email":""}`, validationBody + `"email"}}`},
		{"an over-long address", `{"invited_email":"` + strings.Repeat("a", 310) + `@example.com"}`, validationBody + `"max"}}`},
		{"a taken address with an unknown property", `{"invited_email":"a@example.com","x":1}`, `{"code":"INVALID_JSON_BODY"}`},
		{"a null address", `{"invited_email":null}`, `{"code":"INVALID_JSON_BODY"}`},
		{"a number for the address", `{"invited_email":7}`, `{"code":"INVALID_JSON_BODY"}`},
		{"no body at all", ``, `{"code":"INVALID_JSON_BODY"}`},
		{"a body that is not JSON", `{"invited_email":`, `{"code":"INVALID_JSON_BODY"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.do(http.MethodPost, "/invitations", tc.body, true)
			if rec.Code != http.StatusBadRequest || strings.TrimSpace(rec.Body.String()) != tc.want {
				t.Errorf("answer = %d %s, want 400 %s", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
	if n := f.count(t); n != 0 {
		t.Errorf("%d rows written by refused requests", n)
	}

	// And past the shape, a live User's address is EMAIL_TAKEN.
	rec := f.do(http.MethodPost, "/invitations", `{"invited_email":"A@Example.com"}`, true)
	if rec.Code != http.StatusConflict || strings.TrimSpace(rec.Body.String()) != `{"code":"EMAIL_TAKEN"}` {
		t.Errorf("a live User's address = %d %s, want 409 EMAIL_TAKEN", rec.Code, rec.Body.String())
	}
}

func TestInvitationOperationsWithNoSessionAreUnauthorizedBeforeAnythingElse(t *testing.T) {
	f := newInvitationFixture(t, true)

	for _, tc := range []struct{ method, path, body string }{
		{http.MethodGet, "/invitations", ""},
		{http.MethodPost, "/invitations", `{"invited_email":"b@example.com"}`},
		{http.MethodPost, "/invitations", `{"nonsense":`}, // a bad body is not told apart from a good one
		{http.MethodDelete, "/invitations/" + unknownID, ""},
		{http.MethodDelete, "/invitations/not-a-uuid", ""},
	} {
		rec := f.do(tc.method, tc.path, tc.body, false)
		if rec.Code != http.StatusUnauthorized || strings.TrimSpace(rec.Body.String()) != `{"code":"UNAUTHORIZED"}` {
			t.Errorf("%s %s with no session = %d %s, want 401 UNAUTHORIZED", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	if n := f.count(t); n != 0 {
		t.Errorf("%d rows written with no session", n)
	}
}

func TestRevokeInvitationThroughTheRouter(t *testing.T) {
	f := newInvitationFixture(t, true)
	made := f.invite(t, "bob@example.com")

	if rec := f.do(http.MethodDelete, "/invitations/not-a-uuid", "", true); rec.Code != http.StatusBadRequest ||
		strings.TrimSpace(rec.Body.String()) != `{"code":"VALIDATION","args":{"field":"id","rule":"invalid"}}` {
		t.Errorf("a malformed id = %d %s, want 400 VALIDATION {id, invalid}", rec.Code, rec.Body.String())
	}

	rec := f.do(http.MethodDelete, "/invitations/"+made.Invitation.ID, "", true)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("revoke = %d %q, want an empty 204", rec.Code, rec.Body.String())
	}
	if n := f.count(t); n != 0 {
		t.Errorf("%d rows after a revoke: it is a real delete", n)
	}
	again := f.do(http.MethodDelete, "/invitations/"+made.Invitation.ID, "", true)
	if again.Code != http.StatusNotFound || strings.TrimSpace(again.Body.String()) != notFoundBody {
		t.Errorf("second revoke = %d %s, want 404 NOT_FOUND", again.Code, again.Body.String())
	}
}

// An unknown id, another Household's and a joined one are one answer, byte for
// byte, headers and body.
func TestRevokeOfUnknownForeignAndJoinedIdsIsOneAnswer(t *testing.T) {
	f := newInvitationFixture(t, true)

	theirs := f.tdb.CreateHousehold(t, "Theirs")
	theirUser := f.tdb.CreateUser(t, theirs, "theirs@example.com", "T")
	foreign := testutil.NewUUID(t)
	joined := testutil.NewUUID(t)
	for _, row := range []struct {
		id        uuid.UUID
		household uuid.UUID
		by        uuid.UUID
		email     string
		accepted  bool
	}{
		{foreign, theirs, theirUser, "x@example.com", false},
		{joined, f.householdID, f.userID, "y@example.com", true},
	} {
		var acceptedAt any
		if row.accepted {
			acceptedAt = sqlite.FormatInstant(time.Now())
		}
		if _, err := f.tdb.Pool.Exec(context.Background(),
			`INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, expires_at, accepted_at, created_at) VALUES (?1, ?2, ?3, ?4, ?5, strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+1 day'), ?6, '2026-11-23T00:00:00.000Z')`,
			row.id, row.household, row.email, auth.HashToken(row.email), row.by, acceptedAt); err != nil {
			t.Fatal(err)
		}
	}

	var answers []*httptest.ResponseRecorder
	for _, id := range []string{unknownID, foreign.String(), joined.String()} {
		rec := f.do(http.MethodDelete, "/invitations/"+id, "", true)
		if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != notFoundBody {
			t.Errorf("DELETE %s = %d %s, want 404 NOT_FOUND", id, rec.Code, rec.Body.String())
		}
		answers = append(answers, rec)
	}
	for _, rec := range answers[1:] {
		if rec.Body.String() != answers[0].Body.String() || rec.Header().Get("Content-Type") != answers[0].Header().Get("Content-Type") {
			t.Errorf("an unknown id and another answered differently:\n%s\n%s", answers[0].Body.String(), rec.Body.String())
		}
	}
	if n := f.count(t); n != 2 {
		t.Errorf("%d rows, want both untouched", n)
	}
}

// None of these routes needs the local credential, so none is behind the
// disabled-local gate: with local sign-in off, an Invitation is still made.
func TestInvitationRoutesAreNotGatedByTheLocalProvider(t *testing.T) {
	f := newInvitationFixture(t, false)

	made := f.invite(t, "bob@example.com")
	if rec := f.do(http.MethodGet, "/invitations", "", true); rec.Code != http.StatusOK {
		t.Errorf("GET /invitations with local off = %d, want 200", rec.Code)
	}
	if rec := f.do(http.MethodDelete, "/invitations/"+made.Invitation.ID, "", true); rec.Code != http.StatusNoContent {
		t.Errorf("DELETE /invitations/{id} with local off = %d, want 204", rec.Code)
	}
	for path := range localPaths {
		if strings.Contains(path, "invitation") {
			t.Errorf("%s is in localPaths", path)
		}
	}
}

// Neither the token nor the body of the request that made it reaches a log
// line, from the router's request log through the handler's.
func TestNeitherTheTokenNorTheBodyIsLoggedThroughTheRouter(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newInvitationFixture(t, true)
	const address = "a-distinctive-address-for-the-log-test@example.com"
	made := f.invite(t, address)
	f.do(http.MethodPost, "/invitations", `{"invited_email":"`+address+`","distinctive-extra":1}`, true) // refused
	f.do(http.MethodPost, "/invitations", `{"invited_email":"a@example.com"}`, true)                     // EMAIL_TAKEN
	f.do(http.MethodGet, "/invitations", "", true)
	f.do(http.MethodDelete, "/invitations/"+made.Invitation.ID, "", true)

	out := logs.String()
	if !strings.Contains(out, "request") {
		t.Fatalf("nothing was logged, so this proves nothing: %q", out)
	}
	for name, secret := range map[string]string{
		"the token":        made.Token,
		"its hash":         auth.HashToken(made.Token),
		"the address":      address,
		"a body field":     "invited_email",
		"a body value":     "distinctive-extra",
		"a response field": "created_at",
	} {
		if strings.Contains(out, secret) {
			t.Errorf("a log line contains %s (%q):\n%s", name, secret, out)
		}
	}
}

// secondSession gives another Household its own User and cookie.
func (f invitationFixture) secondSession(t *testing.T) string {
	t.Helper()
	other := f.tdb.CreateHousehold(t, "Other")
	userID := f.tdb.CreateUser(t, other, "b@example.com", "B")
	const token = "a-second-session-token-for-the-invitation-tests"
	if _, err := f.tdb.Queries.CreateSession(context.Background(), db.CreateSessionParams{
		ID:        auth.HashToken(token),
		Now:       pgtypeTimestamptz(time.Now()),
		UserID:    userID,
		ExpiresAt: pgtypeTimestamptz(time.Now().Add(24 * time.Hour)),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	return auth.SessionCookieName + "=" + token
}

func (f invitationFixture) doAs(cookie, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", cookie)
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

// Two Households, two sessions, through the router: B neither sees nor revokes
// A's Invitation, and B's revoke of A's id is the answer an unknown id gets.
func TestTwoSessionsNeverSeeOrRevokeEachOthersInvitations(t *testing.T) {
	f := newInvitationFixture(t, true)
	bCookie := f.secondSession(t)
	a := f.invite(t, "invitee@example.com")

	list := f.doAs(bCookie, http.MethodGet, "/invitations", "")
	if list.Code != http.StatusOK || strings.TrimSpace(list.Body.String()) != `{"items":[]}` {
		t.Errorf("B's list = %d %s, want an empty list", list.Code, list.Body.String())
	}
	if strings.Contains(list.Body.String(), a.Invitation.ID) {
		t.Errorf("B's list shows A's Invitation: %s", list.Body.String())
	}

	foreign := f.doAs(bCookie, http.MethodDelete, "/invitations/"+a.Invitation.ID, "")
	unknown := f.doAs(bCookie, http.MethodDelete, "/invitations/"+unknownID, "")
	if foreign.Code != http.StatusNotFound || strings.TrimSpace(foreign.Body.String()) != notFoundBody {
		t.Errorf("B revoking A's id = %d %s, want 404 NOT_FOUND", foreign.Code, foreign.Body.String())
	}
	if foreign.Code != unknown.Code || foreign.Body.String() != unknown.Body.String() ||
		foreign.Header().Get("Content-Type") != unknown.Header().Get("Content-Type") {
		t.Errorf("a foreign id (%d %s) and an unknown one (%d %s) answer differently",
			foreign.Code, foreign.Body.String(), unknown.Code, unknown.Body.String())
	}
	if n := f.count(t); n != 1 {
		t.Errorf("%d rows, want A's untouched", n)
	}

	// A still sees it, and can revoke it.
	if rec := f.do(http.MethodGet, "/invitations", "", true); !strings.Contains(rec.Body.String(), a.Invitation.ID) {
		t.Errorf("A's list lost its Invitation: %s", rec.Body.String())
	}
}

// A percent-encoded id binds as the id it spells (#106: the validator sees the
// encoded path, the binder the decoded one), as for Pockets; a malformed one is
// the 400 and nothing is deleted.
func TestRevokeInvitationPathIdsAreBoundDecoded(t *testing.T) {
	f := newInvitationFixture(t, true)
	made := f.invite(t, "bob@example.com")
	invalid := `{"code":"VALIDATION","args":{"field":"id","rule":"invalid"}}`

	for _, tc := range []struct {
		name, path string
		want       int
		body       string
	}{
		{"%2541 binds %41", "/invitations/%2541", 400, invalid},
		{"an encoded slash", "/invitations/a%2fb", 400, invalid},
		{"an id with an encoded slash after it", "/invitations/" + made.Invitation.ID + "%2F", 400, invalid},
		{"%2e%2e", "/invitations/%2e%2e", 400, invalid},
		{"a trailing slash", "/invitations/" + made.Invitation.ID + "/", 404, "404 page not found"},
	} {
		rec := f.do(http.MethodDelete, tc.path, "", true)
		if rec.Code != tc.want || strings.TrimSpace(rec.Body.String()) != tc.body {
			t.Errorf("%s: DELETE %s = %d %s, want %d %s", tc.name, tc.path, rec.Code, rec.Body.String(), tc.want, tc.body)
		}
	}
	if n := f.count(t); n != 1 {
		t.Fatalf("%d rows after the refused requests, want the Invitation untouched", n)
	}

	encoded := "/invitations/%30" + made.Invitation.ID[1:]
	if rec := f.do(http.MethodDelete, encoded, "", true); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("percent-encoded first digit: DELETE %s = %d %s, want an empty 204", encoded, rec.Code, rec.Body.String())
	}
	if n := f.count(t); n != 0 {
		t.Errorf("%d rows after the percent-encoded revoke, want none", n)
	}
}
