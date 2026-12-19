package auth_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/txguard"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/invitation"
)

// POST /invitations/lookup and POST /auth/local/join (#203): the invitee's side
// of an Invitation, over a real SQLite file. The handlers are called directly, so
// what the router and the contract validator judge first (an absent
// user_display_name, a name of 256 code points, an undeclared property) is
// covered through the router in httpserver/join_test.go.

const (
	joinPassword = "kucing oranye di atap"
	farFuture    = "2999-01-01T00:00:00.000Z"
	longPast     = "2000-01-01T00:00:00.000Z"
)

// A token is 43 base64url characters; these are distinct, fixed ones.
var (
	tokenLive    = strings.Repeat("a", 43)
	tokenOther   = strings.Repeat("b", 43)
	tokenExpired = strings.Repeat("c", 43)
	tokenUsed    = strings.Repeat("d", 43)
	tokenRevoked = strings.Repeat("e", 43)
	tokenUnknown = strings.Repeat("z", 43)
)

// inviteFixture is a Household with an inviter, and Invitations into it.
type inviteFixture struct {
	h           harness
	householdID uuid.UUID
	inviterID   uuid.UUID
}

func newInviteFixture(t *testing.T) inviteFixture {
	t.Helper()
	h := newHarness(t, time.Now)
	householdID := h.tdb.CreateHousehold(t, "Rumah Dewi")
	inviterID := h.tdb.CreateUser(t, householdID, "ines@example.com", "Ines")
	return inviteFixture{h: h, householdID: householdID, inviterID: inviterID}
}

// invite inserts an Invitation by hand, hashed as the server hashes it.
func (f inviteFixture) invite(t *testing.T, email, token, expiresAt string, used bool) uuid.UUID {
	t.Helper()
	return f.inviteIn(t, f.householdID, f.inviterID, email, token, expiresAt, used)
}

func (f inviteFixture) inviteIn(t *testing.T, householdID, inviterID uuid.UUID, email, token, expiresAt string, used bool) uuid.UUID {
	t.Helper()
	id, err := auth.NewUUIDv7()
	if err != nil {
		t.Fatalf("NewUUIDv7: %v", err)
	}
	var acceptedAt *string
	if used {
		stamp := "2026-01-01T00:00:00.000Z"
		acceptedAt = &stamp
	}
	if _, err := f.h.tdb.Pool.Exec(context.Background(),
		`INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, expires_at, accepted_at, created_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, '2026-11-23T00:00:00.000Z')`,
		id, householdID, email, auth.HashToken(token), inviterID, expiresAt, acceptedAt); err != nil {
		t.Fatalf("insert invitation: %v", err)
	}
	return id
}

type joinRequest struct {
	token, name, password string
	locale                *string
}

func (r joinRequest) body() *api.LocalJoinJSONRequestBody {
	return &api.LocalJoinJSONRequestBody{Token: r.token, UserDisplayName: r.name, Password: r.password, Locale: r.locale}
}

func live(token string) joinRequest {
	return joinRequest{token: token, name: "Dewi Putri", password: joinPassword}
}

func (h harness) join(ctx context.Context, t *testing.T, r joinRequest) api.LocalJoinResponseObject {
	t.Helper()
	resp, err := h.auth.LocalJoin(ctx, api.LocalJoinRequestObject{Body: r.body()})
	if err != nil {
		t.Fatalf("LocalJoin returned an error: %v", err)
	}
	return resp
}

func (h harness) lookup(ctx context.Context, t *testing.T, token string) api.LookupInvitationResponseObject {
	t.Helper()
	resp, err := h.auth.LookupInvitation(ctx, api.LookupInvitationRequestObject{Body: &api.LookupInvitationJSONRequestBody{Token: token}})
	if err != nil {
		t.Fatalf("LookupInvitation returned an error: %v", err)
	}
	return resp
}

// wire writes a response as the strict handler does, so a test sees the bytes.
func wire(t *testing.T, resp interface {
	VisitLocalJoinResponse(http.ResponseWriter) error
}) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := resp.VisitLocalJoinResponse(rec); err != nil {
		t.Fatalf("visit: %v", err)
	}
	return rec
}

func wireLookup(t *testing.T, resp api.LookupInvitationResponseObject) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := resp.VisitLookupInvitationResponse(rec); err != nil {
		t.Fatalf("visit: %v", err)
	}
	return rec
}

func assertJoin(t *testing.T, resp api.LocalJoinResponseObject, status int, code api.ErrorCode) *httptest.ResponseRecorder {
	t.Helper()
	rec := wire(t, resp)
	if rec.Code != status {
		t.Fatalf("status = %d (%s), want %d %s", rec.Code, rec.Body.String(), status, code)
	}
	if code != "" && !strings.Contains(rec.Body.String(), `"code":"`+string(code)+`"`) {
		t.Errorf("body = %s, want code %s", rec.Body.String(), code)
	}
	return rec
}

func assertJoinValidation(t *testing.T, resp api.LocalJoinResponseObject, field, rule string) {
	t.Helper()
	rec := assertJoin(t, resp, http.StatusBadRequest, api.VALIDATION)
	var body struct {
		Args map[string]any `json:"args"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if body.Args["field"] != field || body.Args["rule"] != rule {
		t.Errorf("args = %v, want field %s rule %s", body.Args, field, rule)
	}
}

func (f inviteFixture) pending(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	var accepted bool
	if err := f.h.tdb.Pool.QueryRow(context.Background(),
		`SELECT accepted_at IS NOT NULL FROM invitations WHERE id = ?1`, id).Scan(&accepted); err != nil {
		t.Fatalf("read invitation: %v", err)
	}
	return !accepted
}

// tables is every table a refused join must leave alone, as one string:
// users/credentials/sessions/login_attempts/households/pockets/handshakes.
func (h harness) tables(t *testing.T) string {
	t.Helper()
	var s string
	if err := h.tdb.Pool.QueryRow(context.Background(), `SELECT
		(SELECT count(*) FROM users) || '/' || (SELECT count(*) FROM credentials) || '/' ||
		(SELECT count(*) FROM sessions) || '/' || (SELECT count(*) FROM login_attempts) || '/' ||
		(SELECT count(*) FROM households) || '/' || (SELECT count(*) FROM pockets) || '/' ||
		(SELECT count(*) FROM onboarding_handshakes)`).Scan(&s); err != nil {
		t.Fatalf("count: %v", err)
	}
	return s
}

// armWindow puts an address's registration key inside its backoff window, as a
// registration from it a moment ago would.
func (h harness) armWindow(t *testing.T, ip string) {
	t.Helper()
	if _, err := h.tdb.Pool.Exec(context.Background(),
		`INSERT INTO login_attempts (key, failure_count, backoff_until, updated_at) VALUES (?1, 1, strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+1 hour'), '2026-11-23T00:00:00.000Z')`,
		"register-ip:"+ip); err != nil {
		t.Fatalf("arm window: %v", err)
	}
}

// within bounds a request that must not reach Argon2: with every permit held, a
// handler that tried to hash would queue until this deadline and answer 500.
func within(ip string) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ipContext(ip), 3*time.Second)
}

// ---------------------------------------------------------------------------
// Lookup
// ---------------------------------------------------------------------------

func TestLookupOfALiveTokenAnswersExactlyThreeFields(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)

	rec := wireLookup(t, f.h.lookup(context.Background(), t, tokenLive))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s), want 200", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	want := map[string]any{
		"household_display_name":    "Rumah Dewi",
		"inviter_user_display_name": "Ines",
		"invited_email":             "newbie@example.com",
	}
	if len(got) != len(want) {
		t.Errorf("body = %v, want exactly %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %v, want %v", k, got[k], v)
		}
	}
}

// Unknown, expired, used and revoked are one answer, byte for byte: status,
// headers and body.
func TestLookupOfADeadTokenIsOneAnswerWhicheverWayItDied(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "expired@example.com", tokenExpired, longPast, false)
	f.invite(t, "used@example.com", tokenUsed, farFuture, true)
	revoked := f.invite(t, "revoked@example.com", tokenRevoked, farFuture, false)
	if _, err := f.h.tdb.Pool.Exec(context.Background(), `DELETE FROM invitations WHERE id = ?1`, revoked); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	reference := wireLookup(t, f.h.lookup(context.Background(), t, tokenUnknown))
	if reference.Code != http.StatusConflict || !strings.Contains(reference.Body.String(), `"code":"INVITATION_NO_LONGER_VALID"`) {
		t.Fatalf("an unknown token = %d %s, want 409 INVITATION_NO_LONGER_VALID", reference.Code, reference.Body.String())
	}
	for name, token := range map[string]string{
		"expired":                 tokenExpired,
		"used":                    tokenUsed,
		"revoked":                 tokenRevoked,
		"mangled by a chat app":   "not a token!",
		"empty":                   "",
		"a token with a trailing": tokenLive + "%20",
	} {
		rec := wireLookup(t, f.h.lookup(context.Background(), t, token))
		if rec.Code != reference.Code || rec.Body.String() != reference.Body.String() || rec.Header().Get("Content-Type") != reference.Header().Get("Content-Type") {
			t.Errorf("%s: %d %q (%s), want the unknown token's %d %q (%s)", name,
				rec.Code, rec.Body.String(), rec.Header().Get("Content-Type"),
				reference.Code, reference.Body.String(), reference.Header().Get("Content-Type"))
		}
	}
}

func TestLookupConsumesNothingAndRecordsNothing(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	snapshot := func() string {
		var s string
		if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT j FROM invitations_j WHERE id = ?1`, id).Scan(&s); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		return s
	}
	before := snapshot()
	tablesBefore := f.h.tables(t)

	for range 2 {
		if rec := wireLookup(t, f.h.lookup(context.Background(), t, tokenLive)); rec.Code != http.StatusOK {
			t.Fatalf("lookup = %d, want 200 both times", rec.Code)
		}
	}

	if after := snapshot(); after != before {
		t.Errorf("the row changed:\n before %s\n after  %s", before, after)
	}
	if got := f.h.tables(t); got != tablesBefore {
		t.Errorf("tables = %s, was %s; a lookup writes nothing", got, tablesBefore)
	}
}

// The inviter's name is read even when that User has since been soft-deleted
// (what becomes of their pending Invitations is #198's to decide).
func TestLookupStillNamesASoftDeletedInviter(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	if _, err := f.h.tdb.Pool.Exec(context.Background(), `UPDATE users SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, f.inviterID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}

	rec := wireLookup(t, f.h.lookup(context.Background(), t, tokenLive))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"inviter_user_display_name":"Ines"`) {
		t.Errorf("lookup = %d %s, want 200 naming Ines", rec.Code, rec.Body.String())
	}
}

// ---------------------------------------------------------------------------
// Join: the happy path
// ---------------------------------------------------------------------------

func TestJoinCreatesTheUserTheCredentialAndASessionAndNothingElse(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	other := f.h.tdb.CreateHousehold(t, "Somebody else's")
	before := f.h.tables(t) // users/credentials/sessions/attempts/households/pockets/handshakes

	req := live(tokenLive)
	req.name = "   Dewi Putri  "
	req.locale = ptr("id-ID")
	resp := f.h.join(ipContext("198.51.100.70"), t, req)

	ok, is := resp.(api.LocalJoin204Response)
	if !is {
		t.Fatalf("response = %T (%+v), want 204", resp, resp)
	}
	if ok.Headers.SetCookie == nil {
		t.Fatal("join returned no Set-Cookie")
	}
	cookie, err := http.ParseSetCookie(*ok.Headers.SetCookie)
	if err != nil {
		t.Fatalf("parse Set-Cookie: %v", err)
	}
	if cookie.Name != auth.SessionCookieName || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.Domain != "" {
		t.Errorf("cookie = %s HttpOnly %v Secure %v SameSite %v Path %q Domain %q, want the session cookie's attributes",
			cookie.Name, cookie.HttpOnly, cookie.Secure, cookie.SameSite, cookie.Path, cookie.Domain)
	}
	rec := wire(t, resp)
	if rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Errorf("status %d, body %q; want 204 and no body", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.OnboardingCookieName {
			t.Errorf("an onboarding cookie was set: %v", c)
		}
	}

	// Exactly one new User, in the Invitation's Household, under its address.
	var (
		userID                  uuid.UUID
		householdID             uuid.UUID
		email, name, locale, tz string
	)
	if err := f.h.tdb.Pool.QueryRow(context.Background(),
		`SELECT id, household_id, email, user_display_name, locale, time_zone FROM users WHERE email = 'newbie@example.com'`).
		Scan(&userID, &householdID, &email, &name, &locale, &tz); err != nil {
		t.Fatalf("read the new User: %v", err)
	}
	if householdID != f.householdID || householdID == other {
		t.Errorf("household = %v, want the Invitation's %v", householdID, f.householdID)
	}
	if name != "Dewi Putri" || locale != "id-ID" {
		t.Errorf("name %q locale %q, want the trimmed name and the sent locale", name, locale)
	}
	if userID[6]>>4 != 7 {
		t.Errorf("user id %v is not a UUIDv7", userID)
	}

	var hash string
	if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT password_hash FROM credentials WHERE user_id = ?1`, userID).Scan(&hash); err != nil {
		t.Fatalf("read the credential: %v", err)
	}
	if !auth.VerifyForTest(joinPassword, hash) || auth.VerifyForTest("not the password", hash) {
		t.Error("the stored hash does not verify the chosen password, and only it")
	}
	if f.pending(t, id) {
		t.Error("accepted_at is not set")
	}

	// users +1, credentials +1, sessions +1, one attempt recorded; no Household, no
	// Pocket, no handshake.
	if after := f.h.tables(t); before != "1/0/0/0/2/0/0" || after != "2/1/1/1/2/0/0" {
		t.Errorf("users/credentials/sessions/attempts/households/pockets/handshakes = %s then %s, want 1/0/0/0/2/0/0 then 2/1/1/1/2/0/0", before, after)
	}

	// The session works...
	user, found, _ := f.h.resolve(t, cookie.Value)
	if !found || user.ID != userID {
		t.Errorf("the issued session resolves to %v (found %v), want the new User", user.ID, found)
	}
	// ...and so does signing in with the password just chosen.
	if _, is := f.h.login(ipContext("198.51.100.71"), t, "Newbie@Example.com", joinPassword).(api.LocalLogin204Response); !is {
		t.Error("the new account does not sign in with the chosen password")
	}
}

func TestJoinWithNoLocaleDefaultsToEnGB(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	assertJoin(t, f.h.join(ipContext("198.51.100.72"), t, live(tokenLive)), http.StatusNoContent, "")
	var locale string
	if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT locale FROM users WHERE email = 'newbie@example.com'`).Scan(&locale); err != nil {
		t.Fatalf("read: %v", err)
	}
	if locale != "en-GB" {
		t.Errorf("locale = %q, want en-GB", locale)
	}
}

// ---------------------------------------------------------------------------
// Join: the cheap checks, and the order they run in
// ---------------------------------------------------------------------------

// Everything refused before the hash takes no Argon2 permit, records no
// attempt and leaves the Invitation pending. With every permit held, a handler
// that reached the hash would queue, and answer 500 at the deadline.
func TestJoinRefusalsBeforeTheHashTakeNoPermitAndRecordNothing(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	f.invite(t, "expired@example.com", tokenExpired, longPast, false)
	f.invite(t, "used@example.com", tokenUsed, farFuture, true)
	f.h.tdb.CreateUser(t, f.h.tdb.CreateHousehold(t, "Elsewhere"), "taken@example.com", "Holder")
	f.invite(t, "Taken@Example.com", tokenOther, farFuture, false)
	f.h.armWindow(t, "198.51.100.99")
	defer auth.HoldArgonPermitsForTest()()
	before := f.h.tables(t)

	withName := func(name string) joinRequest { r := live(tokenLive); r.name = name; return r }
	for _, tc := range []struct {
		name   string
		ip     string
		req    joinRequest
		status int
		code   api.ErrorCode
		field  string
		rule   string
	}{
		{"an unknown token", "198.51.100.80", live(tokenUnknown), 409, api.INVITATIONNOLONGERVALID, "", ""},
		{"an expired token", "198.51.100.80", live(tokenExpired), 409, api.INVITATIONNOLONGERVALID, "", ""},
		{"a used token", "198.51.100.80", live(tokenUsed), 409, api.INVITATIONNOLONGERVALID, "", ""},
		{"a weak password", "198.51.100.80", joinRequest{token: tokenLive, name: "Dewi", password: "short"}, 400, api.WEAKPASSWORD, "", ""},
		{"a breached password", "198.51.100.80", joinRequest{token: tokenLive, name: "Dewi", password: "password123"}, 400, api.WEAKPASSWORD, "", ""},
		{"an empty name", "198.51.100.80", withName(""), 400, api.VALIDATION, "user_display_name", "required"},
		{"a whitespace-only name", "198.51.100.80", withName(" \t \n "), 400, api.VALIDATION, "user_display_name", "required"},
		{"a name of U+200B only", "198.51.100.80", withName("\u200b"), 400, api.VALIDATION, "user_display_name", "required"},
		{"a name of invisible characters and spaces", "198.51.100.80", withName(" \u200b\u2060 \ufeff"), 400, api.VALIDATION, "user_display_name", "required"},
		{"a name with a U+0000", "198.51.100.80", withName("Dewi\x00Putri"), 400, api.VALIDATION, "user_display_name", "pattern"},
		// The name is judged before the throttle, which is read before EMAIL_TAKEN.
		{"a blank name inside the throttle window", "198.51.100.99", withName(" "), 400, api.VALIDATION, "user_display_name", "required"},
		{"a live token inside the throttle window", "198.51.100.99", live(tokenLive), 429, api.TOOMANYATTEMPTS, "", ""},
		{"a taken address inside the throttle window", "198.51.100.99", live(tokenOther), 429, api.TOOMANYATTEMPTS, "", ""},
		{"a taken address", "198.51.100.80", live(tokenOther), 409, api.EMAILTAKEN, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := within(tc.ip)
			defer cancel()
			resp := f.h.join(ctx, t, tc.req)
			if tc.field != "" {
				assertJoinValidation(t, resp, tc.field, tc.rule)
			} else {
				assertJoin(t, resp, tc.status, tc.code)
			}
		})
	}

	if after := f.h.tables(t); after != before {
		t.Errorf("tables = %s, was %s; a refusal before the hash writes nothing, not even an attempt", after, before)
	}
	if !f.pending(t, id) {
		t.Error("the Invitation was consumed by a refused join")
	}
}

// The relative order of the rules, each pair on a request that breaks both.
func TestJoinReportsTheEarlierRuleWhenTwoAreBroken(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	f.invite(t, "expired@example.com", tokenExpired, longPast, false)
	defer auth.HoldArgonPermitsForTest()()

	ctx, cancel := within("198.51.100.81")
	defer cancel()

	// A weak password and a blank name: the password policy first.
	assertJoin(t, f.h.join(ctx, t, joinRequest{token: tokenLive, name: " ", password: "short"}), http.StatusBadRequest, api.WEAKPASSWORD)
	// A dead token and a blank name: the token first.
	assertJoin(t, f.h.join(ctx, t, joinRequest{token: tokenExpired, name: " ", password: joinPassword}), http.StatusConflict, api.INVITATIONNOLONGERVALID)
	// A dead token and a weak password: the token first.
	assertJoin(t, f.h.join(ctx, t, joinRequest{token: tokenUnknown, name: "Dewi", password: "short"}), http.StatusConflict, api.INVITATIONNOLONGERVALID)
}

// A throttled address learns nothing about whether an address is taken.
func TestJoinThrottleIsReadBeforeTheEmailTakenLookup(t *testing.T) {
	f := newInviteFixture(t)
	f.h.tdb.CreateUser(t, f.householdID, "newbie@example.com", "Already here")
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	f.h.armWindow(t, "198.51.100.82")

	ctx, cancel := within("198.51.100.82")
	defer cancel()
	rec := assertJoin(t, f.h.join(ctx, t, live(tokenLive)), http.StatusTooManyRequests, api.TOOMANYATTEMPTS)
	if rec.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After on the 429")
	}

	// Outside the window the same request learns the address is taken.
	assertJoin(t, f.h.join(ipContext("198.51.100.83"), t, live(tokenLive)), http.StatusConflict, api.EMAILTAKEN)
	if !f.pending(t, id) {
		t.Error("the Invitation was consumed")
	}
}

// The hash is recorded against registration's own key, never login's.
func TestJoinRecordsItsAttemptOnRegistrationsKey(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	assertJoin(t, f.h.join(ipContext("198.51.100.84"), t, live(tokenLive)), http.StatusNoContent, "")

	var keys []string
	rows, err := f.h.tdb.Pool.Query(context.Background(), `SELECT key FROM login_attempts`)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			t.Fatalf("scan: %v", err)
		}
		keys = append(keys, k)
	}
	if len(keys) != 1 || keys[0] != "register-ip:198.51.100.84" {
		t.Errorf("keys = %v, want exactly register-ip:198.51.100.84", keys)
	}
}

// ---------------------------------------------------------------------------
// Join: tenancy
// ---------------------------------------------------------------------------

// Two Households inviting one address: the first join wins, and the second,
// which is still pending, answers EMAIL_TAKEN. The User lands in the Household
// of the Invitation that was consumed.
func TestJoinWithTwoHouseholdsInvitingOneAddress(t *testing.T) {
	f := newInviteFixture(t)
	otherHousehold := f.h.tdb.CreateHousehold(t, "Rumah Sebelah")
	otherInviter := f.h.tdb.CreateUser(t, otherHousehold, "joko@example.com", "Joko")
	first := f.invite(t, "both@example.com", tokenLive, farFuture, false)
	second := f.inviteIn(t, otherHousehold, otherInviter, "both@example.com", tokenOther, farFuture, false)

	assertJoin(t, f.h.join(ipContext("198.51.100.85"), t, live(tokenOther)), http.StatusNoContent, "")
	var landed uuid.UUID
	if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT household_id FROM users WHERE email = 'both@example.com'`).Scan(&landed); err != nil {
		t.Fatalf("read: %v", err)
	}
	if landed != otherHousehold {
		t.Errorf("the User is in %v, want the consumed Invitation's Household %v", landed, otherHousehold)
	}

	assertJoin(t, f.h.join(ipContext("198.51.100.86"), t, live(tokenLive)), http.StatusConflict, api.EMAILTAKEN)
	if !f.pending(t, first) || f.pending(t, second) {
		t.Errorf("pending: first %v second %v; want the first still pending and the second consumed", f.pending(t, first), f.pending(t, second))
	}
	var n int
	if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT count(*) FROM users WHERE lower(email) = 'both@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("users holding the address = %d (%v), want 1", n, err)
	}
}

// ---------------------------------------------------------------------------
// Join: rollback and the clock
// ---------------------------------------------------------------------------

// hookQuerier is the real Querier, with the seams a test needs between the
// cheap checks and the transaction. Everything else is the real thing.
type hookQuerier struct {
	db.Querier
	afterEmailCheck   func()
	failCreateSession bool
}

func (q hookQuerier) LiveUserHoldsEmail(ctx context.Context, email string) (bool, error) {
	held, err := q.Querier.LiveUserHoldsEmail(ctx, email)
	if q.afterEmailCheck != nil {
		q.afterEmailCheck()
	}
	return held, err
}

func (q hookQuerier) CreateSession(ctx context.Context, arg db.CreateSessionParams) (db.Session, error) {
	if q.failCreateSession {
		return db.Session{}, errOutage
	}
	return q.Querier.CreateSession(ctx, arg)
}

// A failing CreateCredential, the last statement of the transaction, undoes the
// consume and the User with it: the Invitation stays pending, and the same
// link joins once the outage is over. No session was issued.
func TestAFailedCredentialInsertRollsBackTheConsumeAndTheUser(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	broken := f.h.withBeginner(failingTxBeginner{Beginner: f.h.tdb.Pool, failOn: "-- name: CreateCredential"})

	assertJoin(t, broken.join(ipContext("198.51.100.87"), t, live(tokenLive)), http.StatusInternalServerError, api.INTERNAL)

	if !f.pending(t, id) {
		t.Error("the Invitation was consumed though the join failed")
	}
	// users/credentials/sessions: the inviter only.
	if got := f.h.tables(t); !strings.HasPrefix(got, "1/0/0/") {
		t.Errorf("users/credentials/sessions/... = %s, want 1/0/0/...: no User, no credential, no session", got)
	}

	assertJoin(t, f.h.join(ipContext("198.51.100.88"), t, live(tokenLive)), http.StatusNoContent, "")
}

// The address is taken after the cheap checks and before the transaction: the
// unique violation is EMAIL_TAKEN, the consume rolls back with it, and the
// Invitation stays pending.
func TestAnAddressTakenBetweenTheCheckAndTheTransactionIsEmailTaken(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	elsewhere := f.h.tdb.CreateHousehold(t, "Elsewhere")
	racing := f.h.withQuerier(hookQuerier{Querier: f.h.tdb.Queries, afterEmailCheck: func() {
		f.h.tdb.CreateUser(t, elsewhere, "NEWBIE@example.com", "Quicker")
	}})

	assertJoin(t, racing.join(ipContext("198.51.100.89"), t, live(tokenLive)), http.StatusConflict, api.EMAILTAKEN)

	if !f.pending(t, id) {
		t.Error("the Invitation was consumed though the address was taken")
	}
	// The inviter and the quicker User; no credential, no session.
	if got := f.h.tables(t); !strings.HasPrefix(got, "2/0/0/") {
		t.Errorf("users/credentials/sessions/... = %s, want 2/0/0/...", got)
	}
}

// An Invitation that lapses after the cheap check is not consumed: the
// transaction's own `expires_at > now()` decides.
func TestAnInvitationExpiringBetweenTheCheckAndTheTransactionIs409(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	racing := f.h.withQuerier(hookQuerier{Querier: f.h.tdb.Queries, afterEmailCheck: func() {
		if _, err := f.h.tdb.Pool.Exec(context.Background(), `UPDATE invitations SET expires_at = '2000-01-01T00:00:00.000Z' WHERE id = ?1`, id); err != nil {
			t.Errorf("expire: %v", err)
		}
	}})

	assertJoin(t, racing.join(ipContext("198.51.100.90"), t, live(tokenLive)), http.StatusConflict, api.INVITATIONNOLONGERVALID)

	if !f.pending(t, id) {
		t.Error("an expired Invitation was consumed")
	}
	if got := f.h.tables(t); !strings.HasPrefix(got, "1/0/0/") {
		t.Errorf("users/credentials/sessions/... = %s, want 1/0/0/...", got)
	}
}

// The session is issued only after the commit, and a failure to issue it is a
// 500 with the account created: the person signs in with the password they chose.
func TestASessionFailureAfterTheCommitLeavesTheAccount(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	broken := f.h.withQuerier(hookQuerier{Querier: f.h.tdb.Queries, failCreateSession: true})

	assertJoin(t, broken.join(ipContext("198.51.100.91"), t, live(tokenLive)), http.StatusInternalServerError, api.INTERNAL)

	if f.pending(t, id) {
		t.Error("the Invitation is still pending: the commit did not happen before the session")
	}
	if got := f.h.tables(t); !strings.HasPrefix(got, "2/1/0/") {
		t.Errorf("users/credentials/sessions/... = %s, want 2/1/0/...: the account exists, no session", got)
	}
	if _, is := f.h.login(ipContext("198.51.100.92"), t, "newbie@example.com", joinPassword).(api.LocalLogin204Response); !is {
		t.Error("the account the failed join created does not sign in")
	}
}

// The consume, the User and the credential are one transaction on a context the
// client cannot cancel (a person who commits gets an account), and so is the
// session issued after it: a client that leaves once the hash is done still
// gets the whole account.
func TestAClientThatLeavesMidTransactionStillGetsItsAccount(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	g := newGate()
	pausing := f.h.withBeginner(pausingBeginner{Beginner: f.h.tdb.Pool, after: "-- name: ConsumeInvitationByTokenHash", g: g})
	ctx, leave := context.WithCancel(ipContext("198.51.100.93"))
	defer leave()

	joined := make(chan api.LocalJoinResponseObject, 1)
	go func() { joined <- pausing.join(ctx, t, live(tokenLive)) }()
	<-g.reached
	leave()
	close(g.release)

	assertJoin(t, <-joined, http.StatusNoContent, "")
	if f.pending(t, id) {
		t.Error("the Invitation is still pending")
	}
	if got := f.h.tables(t); !strings.HasPrefix(got, "2/1/1/") {
		t.Errorf("users/credentials/sessions/... = %s, want 2/1/1/...: the whole account", got)
	}
}

// ---------------------------------------------------------------------------
// Join: concurrency
// ---------------------------------------------------------------------------

// Two accepts of one token, with different passwords, from different addresses
// so neither is throttled by the other. A barrier holds both past the cheap
// checks (the token, the address) before either may hash, so both reach the
// consume: exactly one wins, the other is INVITATION_NO_LONGER_VALID, and there
// is one account whose password is the winner's.
func TestTwoConcurrentJoinsOfOneTokenMakeOneAccount(t *testing.T) {
	for round := range 3 {
		f := newInviteFixture(t)
		f.invite(t, "newbie@example.com", tokenLive, farFuture, false)

		var arrived sync.WaitGroup
		arrived.Add(2)
		racing := f.h.withQuerier(hookQuerier{Querier: f.h.tdb.Queries, afterEmailCheck: func() {
			arrived.Done()
			arrived.Wait()
		}})

		passwords := []string{"first long password here", "second long password here"}
		answers := make([]api.LocalJoinResponseObject, len(passwords))
		var ready, wg sync.WaitGroup
		start := make(chan struct{})
		ready.Add(len(passwords))
		for i, password := range passwords {
			wg.Add(1)
			go func() {
				defer wg.Done()
				ready.Done()
				<-start
				answers[i] = racing.join(ipContext("198.51.100.1"+string(rune('0'+i))), t, joinRequest{token: tokenLive, name: "Dewi", password: password})
			}()
		}
		ready.Wait()
		close(start)
		wg.Wait()

		var won, gone int
		winner := -1
		for i, resp := range answers {
			rec := wire(t, resp)
			switch {
			case rec.Code == http.StatusNoContent:
				won++
				winner = i
			case rec.Code == http.StatusConflict && strings.Contains(rec.Body.String(), `"code":"INVITATION_NO_LONGER_VALID"`):
				gone++
			default:
				t.Errorf("round %d: a racing join answered %d %s, want 204 or 409 INVITATION_NO_LONGER_VALID", round, rec.Code, rec.Body.String())
			}
		}
		if won != 1 || gone != 1 {
			t.Fatalf("round %d: %d joined, %d refused; want exactly 1 and 1", round, won, gone)
		}
		if got := f.h.tables(t); !strings.HasPrefix(got, "2/1/1/") {
			t.Errorf("round %d: users/credentials/sessions/... = %s, want 2/1/1/...", round, got)
		}
		var hash string
		if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT password_hash FROM credentials`).Scan(&hash); err != nil {
			t.Fatalf("read credential: %v", err)
		}
		if !auth.VerifyForTest(passwords[winner], hash) {
			t.Errorf("round %d: the stored credential is not the winner's password", round)
		}
	}
}

// The consume is single use by itself: it is the statement that decides, and the
// cheap check before it is only advisory.
func TestConsumeMatchesAnInvitationOnceAndNeverAfterItsExpiry(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	f.invite(t, "expired@example.com", tokenExpired, longPast, false)
	f.invite(t, "used@example.com", tokenUsed, farFuture, true)
	ctx := context.Background()
	q := f.h.tdb.Queries

	consume := func(token string) (db.ConsumeInvitationByTokenHashRow, error) {
		return q.ConsumeInvitationByTokenHash(ctx, db.ConsumeInvitationByTokenHashParams{
			TokenHash: auth.HashToken(token),
			Now:       sqlite.Instant{Time: time.Now(), Valid: true},
		})
	}

	row, err := consume(tokenLive)
	if err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if row.ID != id || row.HouseholdID != f.householdID || row.InvitedEmail != "newbie@example.com" || row.CreatedBy != f.inviterID {
		t.Errorf("consume returned %+v, want the Invitation's own id, Household, address and inviter", row)
	}
	for name, token := range map[string]string{"again": tokenLive, "expired": tokenExpired, "used": tokenUsed, "unknown": tokenUnknown} {
		if _, err := consume(token); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("consume of the %s token = %v, want no rows", name, err)
		}
	}
}

// gate pauses a transaction part-way and lets the test act while it holds the
// database's one connection.
type gate struct {
	once    sync.Once
	reached chan struct{}
	release chan struct{}
}

func newGate() *gate { return &gate{reached: make(chan struct{}), release: make(chan struct{})} }

func (g *gate) pause() {
	g.once.Do(func() { close(g.reached) })
	<-g.release
}

// pausingBeginner begins real transactions that stop after the statement whose
// SQL contains after has run, until the gate is released.
type pausingBeginner struct {
	auth.Beginner
	after string
	g     *gate
}

func (b pausingBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	tx, err := b.Beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return pausingTx{Tx: tx, after: b.after, g: b.g}, nil
}

type pausingTx struct {
	txguard.Tx
	after string
	g     *gate
}

// QueryRowContext runs the statement and pauses once it has returned its row: a
// RETURNING statement's row is read here, not by ExecContext.
func (t pausingTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	row := t.Tx.QueryRowContext(ctx, query, args...)
	if strings.Contains(query, t.after) {
		t.g.pause()
	}
	return row
}

func (t pausingTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := t.Tx.ExecContext(ctx, query, args...)
	if err == nil && strings.Contains(query, t.after) {
		t.g.pause()
	}
	return res, err
}

// waitForConnectionWaiter is testutil's, for a test that holds a fixture.
func waitForConnectionWaiter(t *testing.T, f inviteFixture) {
	t.Helper()
	f.h.tdb.WaitForConnectionWaiter(t)
}

func (f inviteFixture) inviterContext(t *testing.T) context.Context {
	t.Helper()
	user, err := f.h.tdb.Queries.GetUserByID(context.Background(), f.inviterID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	return auth.WithUser(context.Background(), user)
}

func (f inviteFixture) invitations(t *testing.T) *invitation.Handlers {
	t.Helper()
	return invitation.New(invitation.Deps{Querier: f.h.tdb.Queries, Beginner: f.h.tdb.Pool})
}

// The join and a revoke contend on one Invitation row, and the one connection runs
// their transactions one after the other, so there is no ordering between two
// writers to get wrong. The test pins the two outcomes, each in its own interleaving.
func TestJoinFirstThenRevokeIsNotFoundAndDeletesNothing(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	g := newGate()
	pausing := f.h.withBeginner(pausingBeginner{Beginner: f.h.tdb.Pool, after: "-- name: ConsumeInvitationByTokenHash", g: g})

	joined := make(chan api.LocalJoinResponseObject, 1)
	go func() { joined <- pausing.join(ipContext("198.51.100.94"), t, live(tokenLive)) }()
	<-g.reached // the consume has run and holds the row

	revoked := make(chan api.RevokeInvitationResponseObject, 1)
	go func() {
		resp, err := f.invitations(t).RevokeInvitation(f.inviterContext(t), api.RevokeInvitationRequestObject{Id: id})
		if err != nil {
			t.Errorf("RevokeInvitation: %v", err)
		}
		revoked <- resp
	}()
	waitForConnectionWaiter(t, f)
	close(g.release)

	assertJoin(t, <-joined, http.StatusNoContent, "")
	if resp := <-revoked; resp == nil {
		t.Fatal("no revoke answer")
	} else if _, is := resp.(api.RevokeInvitation404JSONResponse); !is {
		t.Errorf("revoke = %T, want 404 NOT_FOUND: the Invitation was already consumed", resp)
	}
	if f.pending(t, id) {
		t.Error("the Invitation is pending, or gone: the join's consume must stand")
	}
	if got := f.h.tables(t); !strings.HasPrefix(got, "2/1/1/") {
		t.Errorf("users/credentials/sessions/... = %s, want 2/1/1/...", got)
	}
}

func TestRevokeFirstThenJoinIs409(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)

	// The revoke's own statement, held open: the Invitation is deleted but not
	// yet committed, so the join's cheap check still sees it.
	tx, err := f.h.tdb.Pool.Begin(context.Background())
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := db.New(tx).RevokeInvitation(context.Background(), db.RevokeInvitationParams{ID: id, HouseholdID: f.householdID}); err != nil {
		t.Fatalf("revoke: %v", err)
	}

	joined := make(chan api.LocalJoinResponseObject, 1)
	go func() { joined <- f.h.join(ipContext("198.51.100.95"), t, live(tokenLive)) }()
	waitForConnectionWaiter(t, f) // the consume is queued behind the delete
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit revoke: %v", err)
	}

	assertJoin(t, <-joined, http.StatusConflict, api.INVITATIONNOLONGERVALID)
	if got := f.h.tables(t); !strings.HasPrefix(got, "1/0/0/") {
		t.Errorf("users/credentials/sessions/... = %s, want 1/0/0/...: no account", got)
	}
}

// Replace-on-create deletes this Household's pending row for the address. A
// join that consumed it first keeps its row (it is no longer pending). The
// create's address check runs inside its write transaction, so with one writer
// it is ordered after the join, finds the address now held by the new User, and
// is refused EMAIL_TAKEN: nothing is deleted and nothing is made.
// (Under PostgreSQL the create's address check ran before the join committed, so
// it made a second row for an address that had an account by then.)
func TestJoinFirstThenReplaceOnCreateKeepsTheConsumedRow(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	g := newGate()
	pausing := f.h.withBeginner(pausingBeginner{Beginner: f.h.tdb.Pool, after: "-- name: ConsumeInvitationByTokenHash", g: g})

	joined := make(chan api.LocalJoinResponseObject, 1)
	go func() { joined <- pausing.join(ipContext("198.51.100.96"), t, live(tokenLive)) }()
	<-g.reached

	created := make(chan api.CreateInvitationResponseObject, 1)
	go func() {
		resp, err := f.invitations(t).CreateInvitation(f.inviterContext(t), api.CreateInvitationRequestObject{
			Body: &api.CreateInvitationRequest{InvitedEmail: "newbie@example.com"},
		})
		if err != nil {
			t.Errorf("CreateInvitation: %v", err)
		}
		created <- resp
	}()
	waitForConnectionWaiter(t, f)
	close(g.release)

	assertJoin(t, <-joined, http.StatusNoContent, "")
	if resp := <-created; resp == nil {
		t.Fatal("no create answer")
	} else if _, is := resp.(api.CreateInvitation409JSONResponse); !is {
		t.Errorf("create = %T, want 409 EMAIL_TAKEN: the join's User holds the address by then", resp)
	}
	if f.pending(t, id) {
		t.Error("the consumed Invitation is pending, or was deleted by the replace")
	}
	var n int
	if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT count(*) FROM invitations WHERE invited_email = 'newbie@example.com'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("invitations for the address = %d (%v), want only the consumed one", n, err)
	}
}

// A create that replaced the pending row first kills the old link: the join
// that held its token answers 409, and the new token works.
func TestReplaceOnCreateFirstThenJoinWithTheOldLinkIs409(t *testing.T) {
	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	g := newGate()
	pausedCreate := invitation.New(invitation.Deps{
		Querier:  f.h.tdb.Queries,
		Beginner: pausingBeginner{Beginner: f.h.tdb.Pool, after: "-- name: DeletePendingInvitationsForEmail", g: g},
	})

	created := make(chan api.CreateInvitationResponseObject, 1)
	go func() {
		resp, err := pausedCreate.CreateInvitation(f.inviterContext(t), api.CreateInvitationRequestObject{
			Body: &api.CreateInvitationRequest{InvitedEmail: "newbie@example.com"},
		})
		if err != nil {
			t.Errorf("CreateInvitation: %v", err)
		}
		created <- resp
	}()
	<-g.reached // the old row is deleted, uncommitted

	joined := make(chan api.LocalJoinResponseObject, 1)
	go func() { joined <- f.h.join(ipContext("198.51.100.97"), t, live(tokenLive)) }()
	waitForConnectionWaiter(t, f)
	close(g.release)

	assertJoin(t, <-joined, http.StatusConflict, api.INVITATIONNOLONGERVALID)
	made, is := (<-created).(api.CreateInvitation201JSONResponse)
	if !is {
		t.Fatalf("create = %T, want 201", made)
	}
	assertJoin(t, f.h.join(ipContext("198.51.100.98"), t, live(made.Token)), http.StatusNoContent, "")
}

// ---------------------------------------------------------------------------
// Logs
// ---------------------------------------------------------------------------

// Neither the token, nor the password, nor the name from the body reaches a log
// line: not on the way to a 204, not on a dead token and not when the
// transaction or the session fails with all three in hand.
func TestNeitherTheTokenNorThePasswordNorTheBodyIsEverLogged(t *testing.T) {
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	f := newInviteFixture(t)
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	f.invite(t, "other@example.com", tokenOther, farFuture, false)
	const password = "a-distinctive-password-for-the-log-test"
	const name = "A Distinctive Name For The Log Test"
	req := func(token string) joinRequest { return joinRequest{token: token, name: name, password: password} }

	f.h.lookup(ipContext("198.51.100.20"), t, tokenLive)
	f.h.lookup(ipContext("198.51.100.20"), t, tokenUnknown)
	f.h.join(ipContext("198.51.100.21"), t, req(tokenUnknown))
	f.h.join(ipContext("198.51.100.21"), t, joinRequest{token: tokenLive, name: name, password: "short"})
	// A failure inside the transaction, then one after the commit.
	f.h.withBeginner(failingTxBeginner{Beginner: f.h.tdb.Pool, failOn: "-- name: CreateCredential"}).
		join(ipContext("198.51.100.22"), t, req(tokenLive))
	f.h.withQuerier(hookQuerier{Querier: f.h.tdb.Queries, failCreateSession: true}).
		join(ipContext("198.51.100.23"), t, req(tokenOther))
	f.h.join(ipContext("198.51.100.24"), t, req(tokenLive))

	out := buf.String()
	if out == "" {
		t.Fatal("nothing was logged at all: the failure paths should have logged their error")
	}
	for _, secret := range []string{tokenLive, tokenOther, tokenUnknown, password, name, auth.HashToken(tokenLive)} {
		if strings.Contains(out, secret) {
			t.Errorf("the log contains %q:\n%s", secret, out)
		}
	}
}

// ---------------------------------------------------------------------------
// Soft-deleted Households and Users, and the locale
// ---------------------------------------------------------------------------

// An Invitation into a soft-deleted Household is not live (ruled): the lookup
// and the join both answer the dead-token 409, byte for byte, and no User is made.
func TestAnInvitationIntoASoftDeletedHouseholdIsNoLongerValid(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	if _, err := f.h.tdb.Pool.Exec(context.Background(), `UPDATE households SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, f.householdID); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	before := f.h.tables(t)

	reference := wireLookup(t, f.h.lookup(context.Background(), t, tokenUnknown))
	rec := wireLookup(t, f.h.lookup(context.Background(), t, tokenLive))
	if rec.Code != http.StatusConflict || rec.Body.String() != reference.Body.String() {
		t.Errorf("lookup = %d %s, want the unknown token's %d %s", rec.Code, rec.Body.String(), reference.Code, reference.Body.String())
	}

	assertJoin(t, f.h.join(ipContext("198.51.100.60"), t, live(tokenLive)), http.StatusConflict, api.INVITATIONNOLONGERVALID)
	if after := f.h.tables(t); after != before || !strings.HasPrefix(after, "1/0/0/0/") {
		t.Errorf("tables = %s, was %s; want no User, no credential, no session, no attempt", after, before)
	}
	if !f.pending(t, id) {
		t.Error("the Invitation was consumed")
	}
}

// The consume decides, whatever the cheap check saw: a Household soft-deleted
// between the two is not joined.
func TestAHouseholdSoftDeletedBetweenTheCheckAndTheTransactionIs409(t *testing.T) {
	f := newInviteFixture(t)
	id := f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
	racing := f.h.withQuerier(hookQuerier{Querier: f.h.tdb.Queries, afterEmailCheck: func() {
		if _, err := f.h.tdb.Pool.Exec(context.Background(), `UPDATE households SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, f.householdID); err != nil {
			t.Errorf("soft delete: %v", err)
		}
	}})

	assertJoin(t, racing.join(ipContext("198.51.100.61"), t, live(tokenLive)), http.StatusConflict, api.INVITATIONNOLONGERVALID)
	if !f.pending(t, id) {
		t.Error("the Invitation was consumed")
	}
	if got := f.h.tables(t); !strings.HasPrefix(got, "1/0/0/") {
		t.Errorf("users/credentials/sessions/... = %s, want 1/0/0/...", got)
	}
}

// A soft-deleted User's address is free: the join creates a live User under it.
func TestASoftDeletedUsersAddressIsFreeForAJoin(t *testing.T) {
	f := newInviteFixture(t)
	gone := f.h.tdb.CreateUser(t, f.householdID, "newbie@example.com", "Left earlier")
	if _, err := f.h.tdb.Pool.Exec(context.Background(), `UPDATE users SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, gone); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)

	assertJoin(t, f.h.join(ipContext("198.51.100.62"), t, live(tokenLive)), http.StatusNoContent, "")

	var live, deleted int
	if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT
		count(*) FILTER (WHERE deleted_at IS NULL), count(*) FILTER (WHERE deleted_at IS NOT NULL)
		FROM users WHERE lower(email) = 'newbie@example.com'`).Scan(&live, &deleted); err != nil {
		t.Fatalf("count: %v", err)
	}
	if live != 1 || deleted != 1 {
		t.Errorf("live %d, deleted %d holders of the address, want 1 and 1", live, deleted)
	}
}

// Not an enum: a locale the join does not know is a fallback, as at registration.
func TestJoinWithAnUnsupportedLocaleFallsBackToEnGB(t *testing.T) {
	for name, locale := range map[string]string{"another language": "fr-FR", "another case": "id-id", "empty": ""} {
		t.Run(name, func(t *testing.T) {
			f := newInviteFixture(t)
			f.invite(t, "newbie@example.com", tokenLive, farFuture, false)
			req := live(tokenLive)
			req.locale = &locale

			assertJoin(t, f.h.join(ipContext("198.51.100.63"), t, req), http.StatusNoContent, "")

			var got string
			if err := f.h.tdb.Pool.QueryRow(context.Background(), `SELECT locale FROM users WHERE email = 'newbie@example.com'`).Scan(&got); err != nil {
				t.Fatalf("read: %v", err)
			}
			if got != "en-GB" {
				t.Errorf("locale = %q, want en-GB", got)
			}
		})
	}
}

// AFLOAT_FOUNDING_DISABLED refuses registration and founding, never joining (#204, D7):
// with it set, an Invitation is the only way to a new account.
func TestJoinStillSucceedsWithFoundingDisabled(t *testing.T) {
	f := newInviteFixture(t)
	f.h = f.h.withFoundingDisabled()
	f.invite(t, "newbie@example.com", tokenLive, farFuture, false)

	resp := f.h.join(ipContext("198.51.100.93"), t, live(tokenLive))
	if _, is := resp.(api.LocalJoin204Response); !is {
		t.Fatalf("response = %T (%+v), want 204", resp, resp)
	}
}
