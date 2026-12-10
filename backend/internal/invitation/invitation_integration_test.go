package invitation_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/db"
	"github.com/kerti/afloat/backend/internal/invitation"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"
)

// Real Postgres, no t.Parallel (docs/adr/go/0004).

type fixture struct {
	tdb      *testutil.TestDB
	handlers *invitation.Handlers
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	return fixture{tdb: tdb, handlers: invitation.New(invitation.Deps{Querier: tdb.Queries, Beginner: tdb.Pool})}
}

func newFixtureWith(t *testing.T, q func(db.Querier) db.Querier, b func(auth.Beginner) auth.Beginner) fixture {
	t.Helper()
	tdb := testutil.NewTestDB(t)
	var querier db.Querier = tdb.Queries
	var beginner auth.Beginner = tdb.Pool
	if q != nil {
		querier = q(querier)
	}
	if b != nil {
		beginner = b(beginner)
	}
	return fixture{tdb: tdb, handlers: invitation.New(invitation.Deps{Querier: querier, Beginner: beginner})}
}

// member creates a Household with one User and returns the Household's id and
// the context of a request that User's session produced.
func (f fixture) member(t *testing.T, name, email string) (uuid.UUID, context.Context) {
	t.Helper()
	householdID := f.tdb.CreateHousehold(t, name)
	return householdID, f.userIn(t, householdID, email)
}

func (f fixture) userIn(t *testing.T, householdID uuid.UUID, email string) context.Context {
	t.Helper()
	userID := f.tdb.CreateUser(t, householdID, email, "A")
	user, err := f.tdb.Queries.GetUserByID(context.Background(), userID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	return auth.WithUser(context.Background(), user)
}

func (f fixture) create(ctx context.Context, t *testing.T, email string) api.CreateInvitationResponseObject {
	t.Helper()
	resp, err := f.handlers.CreateInvitation(ctx, api.CreateInvitationRequestObject{Body: &api.CreateInvitationRequest{InvitedEmail: email}})
	if err != nil {
		t.Fatalf("CreateInvitation returned an error: %v", err)
	}
	return resp
}

func (f fixture) created(ctx context.Context, t *testing.T, email string) api.InvitationCreated {
	t.Helper()
	got, ok := f.create(ctx, t, email).(api.CreateInvitation201JSONResponse)
	if !ok {
		t.Fatalf("create %q was not a 201", email)
	}
	return api.InvitationCreated(got)
}

func (f fixture) list(ctx context.Context, t *testing.T) []api.Invitation {
	t.Helper()
	resp, err := f.handlers.ListInvitations(ctx, api.ListInvitationsRequestObject{})
	if err != nil {
		t.Fatalf("ListInvitations returned an error: %v", err)
	}
	got, ok := resp.(api.ListInvitations200JSONResponse)
	if !ok {
		t.Fatalf("list = %#v, want 200", resp)
	}
	if got.Items == nil {
		t.Fatal("items is nil, want an empty slice (the wire says [] never null)")
	}
	return got.Items
}

func (f fixture) revoke(ctx context.Context, t *testing.T, id string) api.RevokeInvitationResponseObject {
	t.Helper()
	resp, err := f.handlers.RevokeInvitation(ctx, api.RevokeInvitationRequestObject{Id: mustUUID(t, id)})
	if err != nil {
		t.Fatalf("RevokeInvitation returned an error: %v", err)
	}
	return resp
}

func (f fixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.tdb.Pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func (f fixture) count(t *testing.T, where string, args ...any) int {
	t.Helper()
	var n int
	if err := f.tdb.Pool.QueryRow(context.Background(), `SELECT count(*) FROM invitations WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	return n
}

// insert puts a row in by hand, with a hash made from the given token text.
func (f fixture) insert(t *testing.T, householdID, createdBy uuid.UUID, email, token, expiresAt string, accepted bool) uuid.UUID {
	t.Helper()
	id := testutil.NewUUID(t)
	var acceptedAt *string
	if accepted {
		now := "2026-01-01T00:00:00.000Z"
		acceptedAt = &now
	}
	f.exec(t, `INSERT INTO invitations (id, household_id, invited_email, token_hash, created_by, expires_at, accepted_at, created_at) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, '2026-11-23T00:00:00.000Z')`,
		id, householdID, email, auth.HashToken(token), createdBy, expiresAt, acceptedAt)
	return id
}

func (f fixture) userID(t *testing.T, email string) uuid.UUID {
	t.Helper()
	u, err := f.tdb.Queries.GetUserByEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("GetUserByEmail %s: %v", email, err)
	}
	return u.ID
}

func mustUUID(t *testing.T, s string) [16]byte {
	t.Helper()
	var u uuid.UUID
	if err := u.Scan(s); err != nil {
		t.Fatalf("uuid %q: %v", s, err)
	}
	return u
}

func uuidString(u [16]byte) string {
	return uuid.UUID(u).String()
}

var tokenShape = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// looseToken finds a 43-character base64url run standing alone, which is what
// a token looks like inside a log line (a 64-character hash does not match).
var looseToken = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])[A-Za-z0-9_-]{43}(?:[^A-Za-z0-9_-]|$)`)

const farFuture = "2999-01-01T00:00:00.000Z"
const past = "2000-01-01T00:00:00.000Z"

// ---------------------------------------------------------------------------
// Create
// ---------------------------------------------------------------------------

func TestCreateStoresOnlyTheHashAndAnswersTheTokenOnce(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")

	got := f.created(ctx, t, "  Bob@Example.COM ")

	if !tokenShape.MatchString(got.Token) {
		t.Fatalf("token %q is not 43 base64url characters", got.Token)
	}
	if got.Invitation.InvitedEmail != "bob@example.com" {
		t.Errorf("invited_email = %q, want it trimmed and lower-cased", got.Invitation.InvitedEmail)
	}
	if v := got.Invitation.Id[6] >> 4; v != 7 {
		t.Errorf("id %s is a version %d UUID, want 7 (server-minted)", uuidString(got.Invitation.Id), v)
	}

	var storedHash, storedEmail string
	var storedHousehold, storedBy uuid.UUID
	if err := f.tdb.Pool.QueryRow(context.Background(),
		`SELECT token_hash, invited_email, household_id, created_by FROM invitations WHERE id = ?1`,
		got.Invitation.Id).Scan(&storedHash, &storedEmail, &storedHousehold, &storedBy); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if storedHash != auth.HashToken(got.Token) {
		t.Errorf("token_hash = %q, want HashToken(token)", storedHash)
	}
	if storedEmail != "bob@example.com" {
		t.Errorf("stored invited_email = %q", storedEmail)
	}
	if storedHousehold != householdID {
		t.Errorf("household_id = %v, want the session's", storedHousehold)
	}
	user, _ := auth.UserFromContext(ctx)
	if storedBy != user.ID {
		t.Errorf("created_by = %v, want the session's User", storedBy)
	}

	// The plaintext exists nowhere in the table: not in any column of any row.
	if n := f.count(t, `id IN (SELECT id FROM invitations_j WHERE j LIKE '%' || ?1 || '%')`, got.Token); n != 0 {
		t.Errorf("%d row(s) hold the plaintext token", n)
	}
}

// expires_at is the database's now() plus 72 hours, on the same clock that set
// created_at: the difference is exact, and the application's clock is not in it.
func TestCreateExpiresSeventyTwoHoursAfterCreationOnTheApplicationsClock(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")

	got := f.created(ctx, t, "bob@example.com")

	if d := got.Invitation.ExpiresAt.Sub(got.Invitation.CreatedAt); d != 72*time.Hour {
		t.Errorf("expires_at - created_at = %v, want 72h", d)
	}
	if n := f.count(t, `unixepoch(expires_at, 'subsec') - unixepoch(created_at, 'subsec') = 72 * 3600`); n != 1 {
		t.Errorf("the stored row's expiry is not exactly 72 hours after its creation")
	}
}

func TestEachCreateMintsADifferentTokenAndId(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")

	a := f.created(ctx, t, "bob@example.com")
	b := f.created(ctx, t, "bob@example.com")
	if a.Token == b.Token || a.Invitation.Id == b.Invitation.Id {
		t.Error("a repeated create answered the same token or id: it is not replay-safe")
	}
}

func TestReplaceOnCreateKillsTheFirstToken(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")

	first := f.created(ctx, t, "bob@example.com")
	second := f.created(ctx, t, "  BOB@example.com")

	if n := f.count(t, `token_hash = ?1`, auth.HashToken(first.Token)); n != 0 {
		t.Errorf("the first token's row survives a second create for the address (%d)", n)
	}
	if n := f.count(t, `token_hash = ?1`, auth.HashToken(second.Token)); n != 1 {
		t.Errorf("the second token's row is missing (%d)", n)
	}
	if n := f.count(t, `true`); n != 1 {
		t.Errorf("%d rows, want the one", n)
	}
	if items := f.list(ctx, t); len(items) != 1 || items[0].Id != second.Invitation.Id {
		t.Errorf("list = %+v, want only the second", items)
	}
}

func TestReplaceOnCreateTouchesOnlyThisHouseholdsSameAddress(t *testing.T) {
	f := newFixture(t)
	_, ours := f.member(t, "Ours", "ours@example.com")
	_, theirs := f.member(t, "Theirs", "theirs@example.com")

	a := f.created(theirs, t, "bob@example.com")
	b := f.created(ours, t, "carol@example.com")
	f.created(ours, t, "bob@example.com")

	if n := f.count(t, `token_hash = ?1`, auth.HashToken(a.Token)); n != 1 {
		t.Error("another Household's Invitation to the same address was replaced")
	}
	if n := f.count(t, `token_hash = ?1`, auth.HashToken(b.Token)); n != 1 {
		t.Error("this Household's Invitation to another address was replaced")
	}
}

// A joined row is the record that the link was used: replacing a pending one
// leaves it.
func TestReplaceOnCreateKeepsAJoinedRow(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")
	f.insert(t, householdID, by, "bob@example.com", "joined-token", farFuture, true)

	f.created(ctx, t, "bob@example.com")

	if n := f.count(t, `accepted_at IS NOT NULL`); n != 1 {
		t.Errorf("the joined row was deleted (%d)", n)
	}
}

func TestCreateSweepsThisHouseholdsExpiredUnjoinedRowsOnly(t *testing.T) {
	f := newFixture(t)
	ourID, ours := f.member(t, "Ours", "ours@example.com")
	theirID, _ := f.member(t, "Theirs", "theirs@example.com")
	ourBy, theirBy := f.userID(t, "ours@example.com"), f.userID(t, "theirs@example.com")

	f.insert(t, ourID, ourBy, "old@example.com", "ours-expired", past, false)
	f.insert(t, ourID, ourBy, "used@example.com", "ours-joined-expired", past, true)
	f.insert(t, ourID, ourBy, "live@example.com", "ours-live", farFuture, false)
	f.insert(t, theirID, theirBy, "old@example.com", "theirs-expired", past, false)

	f.created(ours, t, "new@example.com")

	if n := f.count(t, `token_hash = ?1`, auth.HashToken("ours-expired")); n != 0 {
		t.Error("an expired unjoined row of this Household was not swept")
	}
	for _, kept := range []string{"ours-joined-expired", "ours-live", "theirs-expired"} {
		if n := f.count(t, `token_hash = ?1`, auth.HashToken(kept)); n != 1 {
			t.Errorf("row %q was swept, and must not be", kept)
		}
	}
}

func TestEmailTakenForALiveUsersAddressInAnyHouseholdAndNothingIsWritten(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Ours", "ours@example.com")
	f.userIn(t, f.tdb.CreateHousehold(t, "Theirs"), "Theirs@Example.com")
	f.created(ctx, t, "pending@example.com")
	expired := f.insert(t, householdID, f.userID(t, "ours@example.com"), "old@example.com", "expired-token", past, false)
	before := f.count(t, `true`)

	for _, address := range []string{
		"ours@example.com",     // the caller's own
		"  OURS@example.COM  ", // spelled differently
		"theirs@example.com",   // another Household's User
	} {
		resp := f.create(ctx, t, address)
		got, ok := resp.(api.CreateInvitation409JSONResponse)
		if !ok || got.Code != api.EMAILTAKEN || got.Args != nil {
			t.Errorf("create %q = %#v, want 409 EMAIL_TAKEN with no args", address, resp)
		}
	}
	if after := f.count(t, `true`); after != before {
		t.Errorf("a refused create changed the table: %d -> %d rows", before, after)
	}
	// The refusal comes first: it swept nothing either.
	if n := f.count(t, `id = ?1`, expired); n != 1 {
		t.Error("a refused create swept the Household's expired row")
	}
}

func TestASoftDeletedUsersAddressIsFree(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	f.tdb.CreateUser(t, householdID, "gone@example.com", "Gone")
	f.exec(t, `UPDATE users SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE email = 'gone@example.com'`)

	if _, ok := f.create(ctx, t, "gone@example.com").(api.CreateInvitation201JSONResponse); !ok {
		t.Error("a soft-deleted User's address was refused")
	}
}

// Two creates for one address at once may leave two live rows, and neither
// errors: no unique key can clash.
func TestConcurrentCreatesForOneAddressLeaveALiveRowAndNoError(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")

	const n = 12
	var wg sync.WaitGroup
	errs := make(chan string, n)
	tokens := make(chan string, n)
	start := make(chan struct{})
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, err := f.handlers.CreateInvitation(ctx, api.CreateInvitationRequestObject{Body: &api.CreateInvitationRequest{InvitedEmail: "bob@example.com"}})
			if err != nil {
				errs <- err.Error()
				return
			}
			got, ok := resp.(api.CreateInvitation201JSONResponse)
			if !ok {
				errs <- "not a 201"
				return
			}
			tokens <- got.Token
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(tokens)

	for e := range errs {
		t.Errorf("a concurrent create failed: %s", e)
	}
	live := f.count(t, `invited_email = 'bob@example.com' AND accepted_at IS NULL AND expires_at > '2026-11-23T00:00:00.000Z'`)
	if live < 1 || live > n {
		t.Errorf("%d live rows, want at least one and at most %d", live, n)
	}
	// Whatever survives is a row some create answered a token for.
	answered := map[string]bool{}
	for tok := range tokens {
		answered[auth.HashToken(tok)] = true
	}
	rows, err := f.tdb.Pool.Query(context.Background(), `SELECT token_hash FROM invitations`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			t.Fatal(err)
		}
		if !answered[h] {
			t.Error("a stored row belongs to no answered token")
		}
	}
}

// A revoke of the pending row racing the create that replaces it ends in one
// live row (the replacement), never a 500 and never a failed statement.
func TestRevokeRacingReplaceOnCreateNeverFails(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")

	for range 25 {
		f.exec(t, `DELETE FROM invitations`)
		first := f.created(ctx, t, "bob@example.com")

		var wg sync.WaitGroup
		start := make(chan struct{})
		var createResp api.CreateInvitationResponseObject
		var revokeResp api.RevokeInvitationResponseObject
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			createResp, _ = f.handlers.CreateInvitation(ctx, api.CreateInvitationRequestObject{Body: &api.CreateInvitationRequest{InvitedEmail: "bob@example.com"}})
		}()
		go func() {
			defer wg.Done()
			<-start
			revokeResp, _ = f.handlers.RevokeInvitation(ctx, api.RevokeInvitationRequestObject{Id: first.Invitation.Id})
		}()
		close(start)
		wg.Wait()

		if _, ok := createResp.(api.CreateInvitation201JSONResponse); !ok {
			t.Fatalf("create raced with a revoke answered %#v, want 201", createResp)
		}
		switch revokeResp.(type) {
		case api.RevokeInvitation204Response, api.RevokeInvitation404JSONResponse:
		default:
			t.Fatalf("revoke raced with a create answered %#v, want 204 or 404", revokeResp)
		}
		if live := f.count(t, `accepted_at IS NULL AND expires_at > '2026-11-23T00:00:00.000Z'`); live > 1 {
			t.Fatalf("%d live rows after the race, want one or none", live)
		}
		if n := f.count(t, `id = ?1`, first.Invitation.Id); n != 0 {
			t.Fatalf("the replaced Invitation is still there")
		}
	}
}

// A create that fails halfway rolls back the replace and the sweep with it, so
// the link the person already holds still works.
func TestAFailedCreateLeavesThePendingRowAndTheSweepUndone(t *testing.T) {
	f := newFixtureWith(t, nil, func(b auth.Beginner) auth.Beginner { return failingInsertBeginner{b} })
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")
	pending := f.insert(t, householdID, by, "bob@example.com", "pending-token", farFuture, false)
	expired := f.insert(t, householdID, by, "old@example.com", "expired-token", past, false)

	resp := f.create(ctx, t, "bob@example.com")
	assertCreateInternal(t, resp)

	if n := f.count(t, `id = ?1`, pending); n != 1 {
		t.Error("a failed create deleted the pending row it was to replace")
	}
	if n := f.count(t, `id = ?1`, expired); n != 1 {
		t.Error("a failed create kept its sweep")
	}
}

type failingInsertBeginner struct{ auth.Beginner }

func (b failingInsertBeginner) Begin(ctx context.Context) (txguard.Tx, error) {
	tx, err := b.Beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return failingInsertTx{tx}, nil
}

type failingInsertTx struct{ txguard.Tx }

// QueryRowContext fails the insert's row read: *sql.Row has no constructor, so
// the statement is run on a context that is already cancelled, and Scan reports
// that.
func (tx failingInsertTx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	if strings.Contains(query, "INSERT INTO invitations") {
		dead, cancel := context.WithCancel(context.Background())
		cancel()
		return tx.Tx.QueryRowContext(dead, query, args...)
	}
	return tx.Tx.QueryRowContext(ctx, query, args...)
}

// ---------------------------------------------------------------------------
// List
// ---------------------------------------------------------------------------

func TestListAnswersAnEmptyArrayNotNull(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	resp, err := f.handlers.ListInvitations(ctx, api.ListInvitationsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitListInvitationsResponse(rec); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"items":[]}` {
		t.Errorf("empty list = %s, want {\"items\":[]}", got)
	}
}

// The list carries an id, an address and two instants, and neither the token
// nor anything derived from it.
func TestListNeverCarriesATokenOrItsHash(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	made := f.created(ctx, t, "bob@example.com")

	resp, err := f.handlers.ListInvitations(ctx, api.ListInvitationsRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitListInvitationsResponse(rec); err != nil {
		t.Fatal(err)
	}
	body := rec.Body.String()
	for _, secret := range []string{made.Token, auth.HashToken(made.Token), "token"} {
		if strings.Contains(body, secret) {
			t.Errorf("the list body contains %q: %s", secret, body)
		}
	}
	var decoded struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil || len(decoded.Items) != 1 {
		t.Fatalf("decode %s: %v", body, err)
	}
	for key := range decoded.Items[0] {
		switch key {
		case "id", "invited_email", "created_at", "expires_at":
		default:
			t.Errorf("the list carries %q", key)
		}
	}
}

func TestListIsOldestFirstByCreatedAtThenId(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")
	late := f.insert(t, householdID, by, "late@example.com", "t1", farFuture, false)
	early := f.insert(t, householdID, by, "early@example.com", "t2", farFuture, false)
	f.exec(t, `UPDATE invitations SET created_at = '2026-01-02T00:00:00.000Z' WHERE id = ?1`, late)
	f.exec(t, `UPDATE invitations SET created_at = '2026-01-01T00:00:00.000Z' WHERE id = ?1`, early)

	items := f.list(ctx, t)
	if len(items) != 2 || items[0].InvitedEmail != "early@example.com" || items[1].InvitedEmail != "late@example.com" {
		t.Errorf("list = %+v, want early then late", items)
	}
}

// What is pending: unexpired, unjoined, and for an address no live User holds.
func TestListHidesExpiredJoinedAndNowJoinedRows(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")

	f.insert(t, householdID, by, "pending@example.com", "t1", farFuture, false)
	f.insert(t, householdID, by, "expired@example.com", "t2", past, false)
	f.insert(t, householdID, by, "accepted@example.com", "t3", farFuture, true)
	f.insert(t, householdID, by, "joined@example.com", "t4", farFuture, false)
	f.insert(t, householdID, by, "freed@example.com", "t5", farFuture, false)
	// Joined another way since: a live User holds the address (in whichever
	// Household), or held it and was deleted, which frees it again.
	f.tdb.CreateUser(t, f.tdb.CreateHousehold(t, "Elsewhere"), "Joined@Example.com", "J")
	f.tdb.CreateUser(t, householdID, "freed@example.com", "F")
	f.exec(t, `UPDATE users SET deleted_at = '2026-11-23T00:00:00.000Z' WHERE email = 'freed@example.com'`)

	got := map[string]bool{}
	for _, it := range f.list(ctx, t) {
		got[it.InvitedEmail] = true
	}
	if len(got) != 2 || !got["pending@example.com"] || !got["freed@example.com"] {
		t.Errorf("list = %v, want pending and freed only", got)
	}
}

// This proves the list drops a row once its expiry has passed. It does not prove
// whose clock decides: TestCreateExpiresSeventyTwoHoursAfterCreationOnTheApplicationsClock
// is the guard on that.
func TestAListedRowDropsOutOnceItsExpiryPasses(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")
	f.insert(t, householdID, by, "soon@example.com", "t1", farFuture, false)
	if n := len(f.list(ctx, t)); n != 1 {
		t.Fatalf("a live row is not listed (%d)", n)
	}
	// Moved into the past: the very next read drops it.
	f.exec(t, `UPDATE invitations SET expires_at = '2000-01-01T00:00:00.000Z'`)
	if n := len(f.list(ctx, t)); n != 0 {
		t.Errorf("an expired row is listed (%d)", n)
	}
}

// ---------------------------------------------------------------------------
// Tenancy
// ---------------------------------------------------------------------------

func TestTwoHouseholdsNeverSeeOrRevokeEachOthers(t *testing.T) {
	f := newFixture(t)
	_, ours := f.member(t, "Ours", "ours@example.com")
	_, theirs := f.member(t, "Theirs", "theirs@example.com")
	ourInvite := f.created(ours, t, "o@example.com")
	theirInvite := f.created(theirs, t, "t@example.com")

	if items := f.list(ours, t); len(items) != 1 || items[0].Id != ourInvite.Invitation.Id {
		t.Errorf("our list = %+v, want only ours", items)
	}
	if items := f.list(theirs, t); len(items) != 1 || items[0].Id != theirInvite.Invitation.Id {
		t.Errorf("their list = %+v, want only theirs", items)
	}

	foreign := f.revoke(ours, t, uuidString(theirInvite.Invitation.Id))
	unknown := f.revoke(ours, t, uuidString(mustUUID(t, "0192f0a0-0000-7000-8000-00000000dead")))
	foreignWire, unknownWire := wire(t, foreign), wire(t, unknown)
	if foreignWire.status != 404 || foreignWire.body != `{"code":"NOT_FOUND"}` {
		t.Errorf("revoking another Household's id = %d %s, want 404 NOT_FOUND", foreignWire.status, foreignWire.body)
	}
	if foreignWire != unknownWire {
		t.Errorf("a foreign id (%+v) and an unknown one (%+v) answer differently", foreignWire, unknownWire)
	}
	if n := f.count(t, `id = ?1`, theirInvite.Invitation.Id); n != 1 {
		t.Error("another Household's Invitation was deleted")
	}
}

// ---------------------------------------------------------------------------
// Revoke
// ---------------------------------------------------------------------------

type wired struct {
	status int
	body   string
}

func wire(t *testing.T, resp api.RevokeInvitationResponseObject) wired {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := resp.VisitRevokeInvitationResponse(rec); err != nil {
		t.Fatal(err)
	}
	return wired{rec.Code, strings.TrimSpace(rec.Body.String())}
}

func TestRevokeReallyDeletesAndASecondRevokeIs404(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	made := f.created(ctx, t, "bob@example.com")
	id := uuidString(made.Invitation.Id)

	first := wire(t, f.revoke(ctx, t, id))
	if first.status != 204 || first.body != "" {
		t.Errorf("first revoke = %+v, want an empty 204", first)
	}
	if n := f.count(t, `true`); n != 0 {
		t.Errorf("%d rows after a revoke, want none: it is a real delete", n)
	}
	if second := wire(t, f.revoke(ctx, t, id)); second.status != 404 || second.body != `{"code":"NOT_FOUND"}` {
		t.Errorf("second revoke = %+v, want 404 NOT_FOUND", second)
	}
	if items := f.list(ctx, t); len(items) != 0 {
		t.Errorf("list after a revoke = %+v", items)
	}
}

func TestRevokeOfAJoinedInvitationIsTheSame404AndKeepsTheRow(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")
	joined := f.insert(t, householdID, by, "bob@example.com", "t1", farFuture, true)

	got := wire(t, f.revoke(ctx, t, uuidString(joined)))
	unknown := wire(t, f.revoke(ctx, t, "0192f0a0-0000-7000-8000-00000000dead"))
	if got.status != 404 || got != unknown {
		t.Errorf("revoke of a joined id = %+v, want the unknown id's answer %+v", got, unknown)
	}
	if n := f.count(t, `id = ?1`, joined); n != 1 {
		t.Error("a joined Invitation was deleted: accepted rows are kept")
	}
}

func TestRevokeOfAnExpiredUnjoinedRowIs204(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	by := f.userID(t, "a@example.com")
	stale := f.insert(t, householdID, by, "bob@example.com", "t1", past, false)

	if got := wire(t, f.revoke(ctx, t, uuidString(stale))); got.status != 204 {
		t.Errorf("revoke of an expired unjoined row = %+v, want 204", got)
	}
	if n := f.count(t, `id = ?1`, stale); n != 0 {
		t.Error("the expired row survived its revoke")
	}
}

// ---------------------------------------------------------------------------
// The defensive and failing paths
// ---------------------------------------------------------------------------

func TestWithNoUserInContextEveryOperationIsUnauthorized(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	if resp, _ := f.handlers.ListInvitations(ctx, api.ListInvitationsRequestObject{}); !is[api.ListInvitations401JSONResponse](resp) {
		t.Errorf("list = %#v, want 401", resp)
	}
	if resp, _ := f.handlers.CreateInvitation(ctx, api.CreateInvitationRequestObject{Body: &api.CreateInvitationRequest{InvitedEmail: "a@example.com"}}); !is[api.CreateInvitation401JSONResponse](resp) {
		t.Errorf("create = %#v, want 401", resp)
	}
	if resp, _ := f.handlers.RevokeInvitation(ctx, api.RevokeInvitationRequestObject{}); !is[api.RevokeInvitation401JSONResponse](resp) {
		t.Errorf("revoke = %#v, want 401", resp)
	}
	if n := f.count(t, `true`); n != 0 {
		t.Errorf("%d rows written with no User", n)
	}
}

func is[T any](v any) bool {
	_, ok := v.(T)
	return ok
}

func assertCreateInternal(t *testing.T, resp api.CreateInvitationResponseObject) {
	t.Helper()
	got, ok := resp.(api.CreateInvitation500JSONResponse)
	if !ok || got.Code != api.INTERNAL || got.Args != nil {
		t.Fatalf("response = %#v, want 500 INTERNAL with no args", resp)
	}
}

type failingQuerier struct {
	db.Querier
	failList, failRevoke bool
}

var errDown = errors.New("connection reset by peer")

func (q failingQuerier) ListPendingInvitations(ctx context.Context, arg db.ListPendingInvitationsParams) ([]db.ListPendingInvitationsRow, error) {
	if q.failList {
		return nil, errDown
	}
	return q.Querier.ListPendingInvitations(ctx, arg)
}

func (q failingQuerier) RevokeInvitation(ctx context.Context, arg db.RevokeInvitationParams) (int64, error) {
	if q.failRevoke {
		return 0, errDown
	}
	return q.Querier.RevokeInvitation(ctx, arg)
}

type failingBeginner struct{}

func (failingBeginner) Begin(context.Context) (txguard.Tx, error) { return nil, errDown }

func TestADatabaseFailureIs500InternalAndSaysNothingOfTheCause(t *testing.T) {
	t.Run("list", func(t *testing.T) {
		f := newFixtureWith(t, func(q db.Querier) db.Querier { return failingQuerier{Querier: q, failList: true} }, nil)
		_, ctx := f.member(t, "Home", "a@example.com")
		resp, _ := f.handlers.ListInvitations(ctx, api.ListInvitationsRequestObject{})
		got, ok := resp.(api.ListInvitations500JSONResponse)
		if !ok || got.Code != api.INTERNAL || got.Args != nil {
			t.Errorf("response = %#v, want 500 INTERNAL", resp)
		}
	})
	t.Run("revoke", func(t *testing.T) {
		f := newFixtureWith(t, func(q db.Querier) db.Querier { return failingQuerier{Querier: q, failRevoke: true} }, nil)
		_, ctx := f.member(t, "Home", "a@example.com")
		resp := f.revoke(ctx, t, "0192f0a0-0000-7000-8000-00000000dead")
		got, ok := resp.(api.RevokeInvitation500JSONResponse)
		if !ok || got.Code != api.INTERNAL || got.Args != nil {
			t.Errorf("response = %#v, want 500 INTERNAL", resp)
		}
	})
	t.Run("create, the address lookup", func(t *testing.T) {
		// The lookup runs inside the create's transaction, so the outage is the
		// transaction's statement, not the handler's querier.
		f := newFixtureWith(t, nil, func(b auth.Beginner) auth.Beginner {
			return testutil.HookBeginner{Inner: b, Tx: testutil.HookTx{FailOn: "-- name: LiveUserHoldsEmail"}}
		})
		_, ctx := f.member(t, "Home", "a@example.com")
		assertCreateInternal(t, f.create(ctx, t, "bob@example.com"))
		if n := f.count(t, `true`); n != 0 {
			t.Errorf("%d rows after a failed lookup", n)
		}
	})
	t.Run("create, the transaction cannot begin", func(t *testing.T) {
		f := newFixtureWith(t, nil, func(auth.Beginner) auth.Beginner { return failingBeginner{} })
		_, ctx := f.member(t, "Home", "a@example.com")
		assertCreateInternal(t, f.create(ctx, t, "bob@example.com"))
		if n := f.count(t, `true`); n != 0 {
			t.Errorf("%d rows after a failed begin", n)
		}
	})
}

// ---------------------------------------------------------------------------
// Logging
// ---------------------------------------------------------------------------

// captureLogs routes slog's default logger into a buffer, at every level, for
// the length of the test. Tests here do not run in parallel, so the swap is safe.
func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

// The token and the address the request named never reach a log line: neither
// on the way to a 201, nor when the create then fails with both in hand.
func TestNeitherTheTokenNorTheRequestIsEverLogged(t *testing.T) {
	logs := captureLogs(t)
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	const address = "distinctive-address-for-the-log-test@example.com"

	made := f.created(ctx, t, address)
	f.list(ctx, t)
	f.revoke(ctx, t, uuidString(made.Invitation.Id))

	// A failure after the token is minted and the address is normalised.
	failing := fixture{tdb: f.tdb, handlers: invitation.New(invitation.Deps{Querier: f.tdb.Queries, Beginner: failingInsertBeginner{f.tdb.Pool}})}
	assertCreateInternal(t, failing.create(ctx, t, address))

	out := logs.String()
	if !strings.Contains(out, "create invitation") {
		t.Fatalf("the failing create logged nothing, so this test proves nothing: %q", out)
	}
	// The failing create's own token is never answered, so it cannot be named:
	// any token-shaped run of characters in a log line is one.
	if m := looseToken.FindString(out); m != "" {
		t.Errorf("a log line holds a token-shaped value %q: %s", m, out)
	}
	for name, secret := range map[string]string{
		"the token":      made.Token,
		"its hash":       auth.HashToken(made.Token),
		"the address":    address,
		"the id":         uuidString(made.Invitation.Id),
		"the whole body": `"invited_email"`,
	} {
		if strings.Contains(out, secret) {
			t.Errorf("a log line contains %s (%q): %s", name, secret, out)
		}
	}
}
