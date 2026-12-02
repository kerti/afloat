package household_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/db"
)

// No User in the context is the contract's 401, never a SELECT with a zero
// household_id (the router's sessionRequired answers first; this is the
// defensive branch).
func TestListUsersWithNoUserInContextIsUnauthorized(t *testing.T) {
	f := newFixture(t)
	f.member(t, "Home", "a@example.com")

	resp, err := f.handlers.ListUsers(context.Background(), api.ListUsersRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	got, is := resp.(api.ListUsers401JSONResponse)
	if !is {
		t.Fatalf("response = %#v, want 401", resp)
	}
	if got.Code != api.UNAUTHORIZED {
		t.Errorf("code = %s", got.Code)
	}
}

type failingListUsers struct{ db.Querier }

func (failingListUsers) ListUsersByHousehold(context.Context, pgtype.UUID) ([]db.ListUsersByHouseholdRow, error) {
	return nil, errors.New("connection reset by peer")
}

// A database failure is 500 INTERNAL and says nothing about the cause.
func TestListUsersDatabaseFailureIsInternal(t *testing.T) {
	f := newFixtureWith(t, func(q db.Querier) db.Querier { return failingListUsers{q} })
	_, ctx := f.member(t, "Home", "a@example.com")

	resp, err := f.handlers.ListUsers(ctx, api.ListUsersRequestObject{})
	if err != nil {
		t.Fatal(err)
	}
	got, is := resp.(api.ListUsers500JSONResponse)
	if !is {
		t.Fatalf("response = %#v, want 500", resp)
	}
	if got.Code != api.INTERNAL || got.Args != nil {
		t.Errorf("body = %+v, want only the INTERNAL code", got.InternalErrorJSONResponse)
	}
}
