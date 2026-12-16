package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/category"
	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/expense"
	"github.com/kerti/afloat/backend/internal/household"
	"github.com/kerti/afloat/backend/internal/invitation"
	"github.com/kerti/afloat/backend/internal/pocket"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/system"
	"github.com/kerti/afloat/backend/internal/testutil"
)

// A database that fails is the server's problem and never a statement about the
// caller (#23, #27, #108). Whatever the route, an answer that needs the database
// and cannot have it is a 500 INTERNAL; no cookie is set or cleared, so the same
// credential works once the database is back; no failure is counted against an
// address; and nothing is written.
//
// These were the conformance suite's outage cases, 38 of them, which took the
// database away from a running server with ALLOW_CONNECTIONS. A file database
// has no state an outside process can set that fails reads (in WAL mode a held
// write lock fails writes only, and unlinking or chmod-ing the file does not
// touch an open connection), so the failure is made the way a Go program meets
// it: the real server over a real database, the pool closed before the request.
// What the cases proved was error classification, and that is what this proves.
//
// The proof that "nothing is written" is the whole database, every table and row,
// read through a second handle after the request and compared with what it held
// before. A list of counts per case would only prove what its author thought of.
type outageCase struct {
	name   string
	method string
	// path may name a seeded row as {pocket}, {category}, {expense},
	// {deleted_pocket}, {deleted_category}, {deleted_expense} or {invitation}.
	path string
	body string
	// session sends the signed-in User's cookie, handshake the onboarding gate's.
	session, handshake bool
	// status and wantBody are the answer; most are the 500 envelope.
	status   int
	wantBody string
}

const internalBody = `{"code":"INTERNAL"}`

func internal500(name, method, path, body string, session bool) outageCase {
	return outageCase{name: name, method: method, path: path, body: body, session: session, status: http.StatusInternalServerError, wantBody: internalBody}
}

var outageCases = []outageCase{
	// Needs no session and no database to be read at all: the answer is the
	// route's own, which says the database is down.
	{name: "health is 503 degraded", method: http.MethodGet, path: "/health", status: http.StatusServiceUnavailable, wantBody: `{"status":"degraded","version":"test"}`},
	// Nothing in it touches the database.
	{name: "auth methods still answers", method: http.MethodGet, path: "/auth/methods", status: http.StatusOK, wantBody: `{"local":true,"google":false,"founding_open":true}`},

	// Login and registration are the places a failure could be mistaken for the
	// caller's: neither burns a backoff slot the account did nothing to earn.
	internal500("login", http.MethodPost, "/auth/local/login", `{"email":"alice@example.com","password":"conformance-correct-horse"}`, false),
	internal500("register", http.MethodPost, "/auth/local/register", `{"email":"new@example.com","password":"kucing oranye di atap"}`, false),
	{name: "onboarding options", method: http.MethodGet, path: "/onboarding/options", handshake: true, status: 500, wantBody: internalBody},
	{name: "onboarding choice", method: http.MethodPost, path: "/onboarding/choice", handshake: true, status: 500, wantBody: internalBody,
		body: `{"found":true,"household_display_name":"Rumah","pocket_display_name":"Cash"}`},

	// The session is unreadable, not invalid: a cleared cookie would sign every
	// User out for the length of the outage, and a 401 would tell the client to
	// sign in again over a fault that is ours.
	internal500("me", http.MethodGet, "/me", "", true),
	internal500("me patch", http.MethodPatch, "/me", `{"user_display_name":"Dewi"}`, true),
	internal500("logout", http.MethodPost, "/auth/logout", "", true),
	internal500("change email", http.MethodPost, "/auth/local/change-email", `{"email":"alice.new@example.com","current_password":"conformance-correct-horse"}`, true),
	internal500("change password", http.MethodPost, "/auth/local/change-password", `{"current_password":"conformance-correct-horse","new_password":"kucing oranye di atap"}`, true),
	internal500("household patch", http.MethodPatch, "/household", `{"household_display_name":"Hijacked"}`, true),

	internal500("invitations create", http.MethodPost, "/invitations", `{"invited_email":"new@example.com"}`, true),
	internal500("invitations list", http.MethodGet, "/invitations", "", true),
	internal500("invitations revoke", http.MethodDelete, "/invitations/{invitation}", "", true),

	internal500("budget", http.MethodGet, "/budget", "", true),
	internal500("budget change", http.MethodPatch, "/budget", `{"monthly_budget":"9000000"}`, true),
	internal500("budget change carrying allocations", http.MethodPatch, "/budget", `{"allocations":[{"category_id":"{category}","allocation":"1"}]}`, true),

	internal500("pockets list", http.MethodGet, "/pockets", "", true),
	internal500("pockets create", http.MethodPost, "/pockets", `{"id":"0192f0a0-0000-7000-8001-000000000005","pocket_display_name":"OVO"}`, true),
	internal500("pocket update", http.MethodPatch, "/pockets/{pocket}", `{"active":false}`, true),
	internal500("pocket update, malformed id", http.MethodPatch, "/pockets/not-a-uuid", `{"active":false}`, true),
	internal500("pocket delete", http.MethodDelete, "/pockets/{pocket}", "", true),
	internal500("pocket delete, malformed id", http.MethodDelete, "/pockets/not-a-uuid", "", true),
	internal500("pocket put back", http.MethodPost, "/pockets/{deleted_pocket}/put-back", "", true),
	internal500("pocket put back, malformed id", http.MethodPost, "/pockets/not-a-uuid/put-back", "", true),

	internal500("categories list", http.MethodGet, "/categories", "", true),
	internal500("categories create", http.MethodPost, "/categories", `{"id":"0192f0a0-0000-7000-8003-000000000009","category_display_name":"Rent","bucket":"commitment","allocation":"1"}`, true),
	internal500("category update", http.MethodPatch, "/categories/{category}", `{"category_display_name":"Hijacked","active":false}`, true),
	internal500("category delete", http.MethodDelete, "/categories/{category}", "", true),
	internal500("category delete, malformed id", http.MethodDelete, "/categories/not-a-uuid", "", true),
	internal500("category put back", http.MethodPost, "/categories/{deleted_category}/put-back", "", true),
	internal500("category put back, malformed id", http.MethodPost, "/categories/not-a-uuid/put-back", "", true),

	internal500("expenses list", http.MethodGet, "/expenses", "", true),
	internal500("expenses create", http.MethodPost, "/expenses", `{"id":"0192f0a0-0000-7000-8004-000000000009","amount":"1","pocket_id":"{pocket}"}`, true),
	internal500("expense update", http.MethodPatch, "/expenses/{expense}", `{"amount":"1"}`, true),
	internal500("expense delete", http.MethodDelete, "/expenses/{expense}", "", true),
	internal500("expense put back", http.MethodPost, "/expenses/{deleted_expense}/put-back", "", true),
}

func TestADatabaseFailureIsA500AndNeverAStatementAboutTheCaller(t *testing.T) {
	for _, tc := range outageCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newOutageFixture(t, tc.handshake)
			path := f.fill(tc.path)
			body := f.fill(tc.body)
			before := f.dump(t)
			f.breakTheDatabase(t)

			req := httptest.NewRequest(tc.method, "/api"+path, strings.NewReader(body))
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			switch {
			case tc.session:
				req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: f.sessionToken})
			case tc.handshake:
				req.AddCookie(&http.Cookie{Name: auth.OnboardingCookieName, Value: f.handshakeToken})
			}
			rec := httptest.NewRecorder()
			f.srv.ServeHTTP(rec, req)

			if rec.Code != tc.status {
				t.Fatalf("%s %s = %d, want %d (body %s)", tc.method, path, rec.Code, tc.status, rec.Body.String())
			}
			var got, want any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
			}
			if err := json.Unmarshal([]byte(tc.wantBody), &want); err != nil {
				t.Fatalf("the case's own body is not JSON: %v", err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("body = %s, want %s", strings.TrimSpace(rec.Body.String()), tc.wantBody)
			}
			if set := rec.Header().Values("Set-Cookie"); len(set) != 0 {
				t.Errorf("Set-Cookie = %q: a database failure must neither set nor clear a cookie", set)
			}
			if after := f.dumpThroughASecondHandle(t); after != before {
				t.Errorf("the database changed under a failed request:\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

type outageFixture struct {
	tdb  *testutil.TestDB
	srv  http.Handler
	ids  map[string]string
	path string

	sessionToken, handshakeToken string
}

// newOutageFixture is the whole server over one real, migrated database, with
// one of everything a route above names: a signed-in User, a Pocket, a Category,
// an Expense, an Invitation, and the same three again in the Recycle Bin, and
// an onboarding handshake when the case needs the gate's cookie.
func newOutageFixture(t *testing.T, handshake bool) *outageFixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	ctx := context.Background()
	hh := tdb.CreateHousehold(t, "Home")
	user := tdb.CreateUser(t, hh, "alice@example.com", "Alice")

	f := &outageFixture{tdb: tdb, path: tdb.Path, ids: map[string]string{}, sessionToken: "a-session-token-for-the-outage-tests"}
	now := time.Now()
	if _, err := tdb.Queries.CreateSession(ctx, db.CreateSessionParams{
		ID: auth.HashToken(f.sessionToken), Now: sqlite.NewInstant(now), UserID: user, ExpiresAt: sqlite.NewInstant(now.Add(24 * time.Hour)),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	pk := tdb.CreatePocket(t, hh, "OVO")
	cat := tdb.CreateCategory(t, hh, "Rent", "commitment")
	exp := tdb.CreateExpense(t, hh, pk, testutil.ExpenseOpts{Category: cat})
	delPocket := tdb.CreatePocket(t, hh, "Gopay")
	delCat := tdb.CreateCategory(t, hh, "Typo", "daily")
	delExp := tdb.CreateExpense(t, hh, pk, testutil.ExpenseOpts{Deleted: true})
	for _, table := range []struct{ name, id string }{{"pockets", delPocket.String()}, {"categories", delCat.String()}} {
		if _, err := tdb.Pool.Exec(ctx, "UPDATE "+table.name+" SET deleted_at = ?1 WHERE id = ?2", testutil.Stamp, table.id); err != nil {
			t.Fatalf("soft-delete %s: %v", table.name, err)
		}
	}
	inv := testutil.NewUUID(t)
	if _, err := tdb.Queries.CreateInvitation(ctx, db.CreateInvitationParams{
		ID: inv, HouseholdID: hh, InvitedEmail: "pending@example.com", TokenHash: auth.HashToken("an-invitation-token"),
		CreatedBy: user, Now: sqlite.NewInstant(now), ExpiresAt: sqlite.NewInstant(now.Add(72 * time.Hour)),
	}); err != nil {
		t.Fatalf("CreateInvitation: %v", err)
	}
	f.ids = map[string]string{
		"pocket": pk.String(), "category": cat.String(), "expense": exp.String(),
		"deleted_pocket": delPocket.String(), "deleted_category": delCat.String(), "deleted_expense": delExp.String(),
		"invitation": inv.String(),
	}

	pool := tdb.Pool
	f.srv = New(Deps{
		System: system.New(system.Deps{Querier: tdb.Queries, Version: "test", LocalEnabled: true, FoundingDisabled: false}),
		Auth: auth.New(auth.Deps{
			Querier: tdb.Queries, Beginner: pool, SessionTTL: 30 * 24 * time.Hour, SessionMaxLifetime: 90 * 24 * time.Hour,
			CookieSecure: true, Now: time.Now, FirstBackoff: time.Second, MaxBackoff: 5 * time.Minute,
		}),
		Household:      household.New(household.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		Invitation:     invitation.New(invitation.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		Pocket:         pocket.New(pocket.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		Budget:         budget.New(budget.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		Category:       category.New(category.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		Expense:        expense.New(expense.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		Dashboard:      dashboard.New(dashboard.Deps{Querier: tdb.Queries, Beginner: pool, Now: time.Now}),
		HandlerTimeout: testHandlerTimeout,
	})
	if handshake {
		f.handshakeToken = f.register(t)
	}
	return f
}

// register opens an onboarding handshake through the real route, while the
// database still works, and returns the token the gate's cookie carries.
func (f *outageFixture) register(t *testing.T) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/local/register", strings.NewReader(`{"email":"new@example.com","password":"kucing oranye di atap"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	f.srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("register = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.OnboardingCookieName {
			return c.Value
		}
	}
	t.Fatalf("register set no %s cookie: %q", auth.OnboardingCookieName, rec.Header().Values("Set-Cookie"))
	return ""
}

func (f *outageFixture) fill(s string) string {
	for k, v := range f.ids {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// breakTheDatabase closes the pool the server holds: every statement from here
// answers "sql: database is closed".
func (f *outageFixture) breakTheDatabase(t *testing.T) {
	t.Helper()
	if err := f.tdb.DB.Close(); err != nil {
		t.Fatalf("close the pool: %v", err)
	}
}

// dump is every row of every table, through the server's own pool.
func (f *outageFixture) dump(t *testing.T) string {
	t.Helper()
	return dumpDatabase(t, f.tdb.DB)
}

// dumpThroughASecondHandle reads the file again after the server's pool is
// closed, on a connection of its own.
func (f *outageFixture) dumpThroughASecondHandle(t *testing.T) string {
	t.Helper()
	second, err := sqlite.Open(context.Background(), f.path)
	if err != nil {
		t.Fatalf("reopen the database: %v", err)
	}
	defer func() { _ = second.Close() }()
	return dumpDatabase(t, second)
}

// dumpDatabase is every row of every Afloat table, in table and row order, as
// text: equal dumps are the same database.
func dumpDatabase(t *testing.T, d *sql.DB) string {
	t.Helper()
	ctx := context.Background()
	tables, err := d.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY name`)
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	var names []string
	for tables.Next() {
		var n string
		if err := tables.Scan(&n); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		names = append(names, n)
	}
	if err := tables.Close(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	var out strings.Builder
	for _, name := range names {
		rows, err := d.QueryContext(ctx, `SELECT * FROM "`+name+`" ORDER BY rowid`)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		cols, _ := rows.Columns()
		fmt.Fprintf(&out, "%s %v\n", name, cols)
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatalf("scan %s: %v", name, err)
			}
			fmt.Fprintf(&out, "  %v\n", vals)
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
	}
	return out.String()
}
