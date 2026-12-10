package httpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
)

// GET /users (#201), through the router, the session check, the spec validator
// and the generated binding, over a real database.

type listedUser struct {
	ID              string `json:"id"`
	UserDisplayName string `json:"user_display_name"`
}

// getUsers sends GET /api/users with the fixture's session, or none.
func (f householdFixture) getUsers(withSession bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/users", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if withSession {
		req.Header.Set("Cookie", f.cookie)
	}
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	return rec
}

func (f householdFixture) users(t *testing.T) (rec *httptest.ResponseRecorder, items []listedUser) {
	t.Helper()
	rec = f.getUsers(true)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /users = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	var body struct {
		Items []listedUser `json:"items"`
	}
	dec := json.NewDecoder(strings.NewReader(rec.Body.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	if body.Items == nil {
		t.Fatalf("items is null, want an array: %s", rec.Body.String())
	}
	return rec, body.Items
}

// addUser inserts a User with a fixed created_at, so an order test does not rest
// on the insert order or the clock.
func (f householdFixture) addUser(t *testing.T, household uuid.UUID, email, name, createdAt string) uuid.UUID {
	t.Helper()
	id := f.tdb.CreateUser(t, household, email, name)
	if _, err := f.tdb.Pool.Exec(context.Background(),
		`UPDATE users SET created_at = ?2 WHERE id = ?1`, id, createdAt); err != nil {
		t.Fatalf("set created_at: %v", err)
	}
	return id
}

func TestListUsersAHouseholdOfOneListsTheCaller(t *testing.T) {
	f := newHouseholdFixture(t)
	_, items := f.users(t)
	if len(items) != 1 || items[0].UserDisplayName != "A" {
		t.Fatalf("items = %+v, want the caller alone", items)
	}
}

func TestListUsersAnswersOnlyTheCallersHousehold(t *testing.T) {
	f := newHouseholdFixture(t)
	other := f.tdb.CreateHousehold(t, "Other")
	f.addUser(t, other, "x@example.com", "Xena", "2020-01-01T00:00:00.000Z")
	f.addUser(t, other, "y@example.com", "Yuri", "2020-01-02T00:00:00.000Z")
	mine := f.addUser(t, f.householdID, "b@example.com", "B", "2999-01-01T00:00:00.000Z")

	rec, items := f.users(t)
	if len(items) != 2 {
		t.Fatalf("items = %+v, want the caller's two Users", items)
	}
	for _, it := range items {
		if it.UserDisplayName == "Xena" || it.UserDisplayName == "Yuri" {
			t.Errorf("another Household's User %q is listed", it.UserDisplayName)
		}
	}
	if items[1].ID != uuidText(mine) {
		t.Errorf("second item id = %s, want %s", items[1].ID, uuidText(mine))
	}
	if strings.Contains(rec.Body.String(), "Xena") {
		t.Errorf("body names another Household's User: %s", rec.Body.String())
	}

	// And the other Household sees only its own: sign in as one of its Users.
	const token = "another-household-session-token-for-users"
	otherUser := f.addUser(t, other, "z@example.com", "Zed", "2020-01-03T00:00:00.000Z")
	if _, err := f.tdb.Queries.CreateSession(context.Background(), db.CreateSessionParams{
		ID:        auth.HashToken(token),
		Now:       pgtypeTimestamptz(time.Now()),
		UserID:    otherUser,
		ExpiresAt: pgtypeTimestamptz(time.Now().Add(24 * time.Hour)),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	f.cookie = auth.SessionCookieName + "=" + token
	_, theirs := f.users(t)
	if len(theirs) != 3 {
		t.Fatalf("other Household items = %+v, want its three Users", theirs)
	}
	for _, it := range theirs {
		if it.UserDisplayName == "A" || it.UserDisplayName == "B" {
			t.Errorf("the first Household's User %q is listed to the other", it.UserDisplayName)
		}
	}
}

func TestListUsersLeavesOutASoftDeletedUser(t *testing.T) {
	f := newHouseholdFixture(t)
	gone := f.addUser(t, f.householdID, "gone@example.com", "Gone", "2020-01-01T00:00:00.000Z")
	if _, err := f.tdb.Pool.Exec(context.Background(),
		`UPDATE users SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, gone); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	_, items := f.users(t)
	if len(items) != 1 || items[0].UserDisplayName != "A" {
		t.Fatalf("items = %+v, want the caller alone", items)
	}
}

// Oldest first by created_at, ties broken by id, and a rename moves no one.
func TestListUsersOrderIsOldestFirstThenIDAndStable(t *testing.T) {
	f := newHouseholdFixture(t)
	// The caller is created now. Two older Users share an instant: id decides.
	first := f.addUser(t, f.householdID, "p@example.com", "Pat", "2020-01-01T00:00:00.000Z")
	second := f.addUser(t, f.householdID, "q@example.com", "Quinn", "2020-01-01T00:00:00.000Z")
	wantFirst, wantSecond := first, second
	if uuidText(second) < uuidText(first) {
		wantFirst, wantSecond = second, first
	}

	order := func() []string {
		_, items := f.users(t)
		ids := make([]string, len(items))
		for i, it := range items {
			ids[i] = it.ID
		}
		return ids
	}
	got := order()
	if len(got) != 3 || got[0] != uuidText(wantFirst) || got[1] != uuidText(wantSecond) {
		t.Fatalf("order = %v, want %s, %s, then the caller", got, uuidText(wantFirst), uuidText(wantSecond))
	}
	if _, err := f.tdb.Pool.Exec(context.Background(),
		`UPDATE users SET user_display_name = 'Zzz', updated_at = '2026-11-23T00:00:00.000Z' WHERE id = ?1`, wantFirst); err != nil {
		t.Fatalf("rename: %v", err)
	}
	again := order()
	for i := range got {
		if got[i] != again[i] {
			t.Fatalf("a rename reordered the list: %v then %v", got, again)
		}
	}
}

// The wire shape is id and user_display_name and nothing else. An address is
// the sign-in handle (#199 D14), so it is checked in the bytes, not only the
// decoded struct.
func TestListUsersNeverCarriesAnAddress(t *testing.T) {
	f := newHouseholdFixture(t)
	f.addUser(t, f.householdID, "second-member@example.com", "Second", "2020-01-01T00:00:00.000Z")
	rec, _ := f.users(t)
	body := rec.Body.String()
	for _, leak := range []string{"@", "email", "a@example.com", "second-member"} {
		if strings.Contains(body, leak) {
			t.Errorf("body contains %q: %s", leak, body)
		}
	}
	var raw struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	for _, it := range raw.Items {
		if len(it) != 2 || it["id"] == nil || it["user_display_name"] == nil {
			t.Errorf("item keys = %v, want exactly id and user_display_name", it)
		}
	}
}

func TestListUsersWithoutASessionIs401(t *testing.T) {
	f := newHouseholdFixture(t)
	rec := f.getUsers(false)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if got := rec.Body.String(); got != `{"code":"UNAUTHORIZED"}`+"\n" {
		t.Errorf("body = %q", got)
	}
}

// HEAD answers as GET does: same status, empty body.
func TestHeadUsersAnswersLikeGet(t *testing.T) {
	f := newHouseholdFixture(t)
	req := httptest.NewRequest(http.MethodHead, "/api/users", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Cookie", f.cookie)
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Errorf("HEAD /users = %d with %d body bytes, want 200 and none", rec.Code, rec.Body.Len())
	}
}
