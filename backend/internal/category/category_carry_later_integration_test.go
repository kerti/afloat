package category_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/auth"
)

// #133: each User's Today comes from their own time zone, so in a Household
// spread across zones one member can materialise Period N+1 while another, still
// in N, creates or puts back a Category. The write lands in N, and the later
// Periods that exist already ran their copy and never will again, so the create
// and the put-back carry the Category into each of them (budget.CarryCategoryIntoLaterPeriods).

const (
	// 18:00 UTC on 30 Nov is 08:00 on 1 Dec at UTC+14 (Period 2026-12) and 07:00
	// on 30 Nov at UTC-11 (Period 2026-11); both are past day_starts_at 04:00.
	boundary = "2026-11-30T18:00:00Z"
	// Early enough in November that both Users are still in 2026-11.
	earlyNovember = "2026-11-20T12:00:00Z"
)

// twoZones is a Household of A, in Pacific/Pago_Pago, and B, in Pacific/Kiritimati.
func (f fixture) twoZones(t *testing.T) (householdID uuid.UUID, a, b context.Context) {
	t.Helper()
	householdID = f.tdb.CreateHousehold(t, "Home")
	user := func(email, zone string) context.Context {
		id := f.tdb.CreateUser(t, householdID, email, "A")
		f.exec(t, `UPDATE users SET time_zone = ?1 WHERE id = ?2`, zone, id)
		u, err := f.tdb.Queries.GetUserByID(context.Background(), id)
		if err != nil {
			t.Fatalf("GetUserByID: %v", err)
		}
		return auth.WithUser(context.Background(), u)
	}
	return householdID, user("a@example.com", "Pacific/Pago_Pago"), user("b@example.com", "Pacific/Kiritimati")
}

func TestACreateInAnEarlierZoneAfterTheNextPeriodWasReadCarriesTheAllocationIntoIt(t *testing.T) {
	f := newFixture(t)
	_, a, b := f.twoZones(t)
	f.setClock(t, earlyNovember)
	assertCreated(t, f.create(a, t, newID(t), "Food", api.Daily, ptr("1000")))

	f.setClock(t, boundary)
	f.getBudget(b, t)
	if got := f.markers(t); got != "2026-11,2026-12" {
		t.Fatalf("setup: markers = %q, want B to have materialised 2026-12", got)
	}

	assertCreated(t, f.create(a, t, newID(t), "Rent", api.Commitment, ptr("3000000")))

	want := "2026-11 Food 1000.0000; 2026-11 Rent 3000000.0000; " +
		"2026-12 Food 1000.0000; 2026-12 Rent 3000000.0000"
	if got := f.allocations(t); got != want {
		t.Errorf("allocations = %q, want %q", got, want)
	}
	// B's Period shows the Commitment, as it would had the create landed first.
	if got := f.getBudget(b, t).CommitmentsBudget; got != "3000000.0000" {
		t.Errorf("B's Commitments Budget = %s, want 3000000.0000", got)
	}
}

// Every later Period that exists, oldest first. The state (two Periods ahead of
// the one the creator is in) is built by moving the clock on and back: no two
// time zones are 2 Periods apart.
func TestACreateCarriesTheAllocationIntoEveryLaterExistingPeriod(t *testing.T) {
	f := newFixture(t)
	_, a, b := f.twoZones(t)
	f.setClock(t, earlyNovember)
	assertCreated(t, f.create(a, t, newID(t), "Food", api.Daily, ptr("1000")))
	f.setClock(t, boundary)
	f.getBudget(b, t)
	f.setClock(t, "2027-01-05T12:00:00Z")
	f.getBudget(b, t)
	if got := f.markers(t); got != "2026-11,2026-12,2027-01" {
		t.Fatalf("setup: markers = %q", got)
	}

	f.setClock(t, boundary)
	assertCreated(t, f.create(a, t, newID(t), "Rent", api.Commitment, ptr("3000000")))

	want := "2026-11 Food 1000.0000; 2026-11 Rent 3000000.0000; " +
		"2026-12 Food 1000.0000; 2026-12 Rent 3000000.0000; " +
		"2027-01 Food 1000.0000; 2027-01 Rent 3000000.0000"
	if got := f.allocations(t); got != want {
		t.Errorf("allocations = %q, want %q", got, want)
	}
}

// A create with no allocation writes no row in any Period, the later one included.
func TestACreateWithoutAnAllocationWritesNothingInALaterPeriod(t *testing.T) {
	f := newFixture(t)
	_, a, b := f.twoZones(t)
	f.setClock(t, earlyNovember)
	assertCreated(t, f.create(a, t, newID(t), "Food", api.Daily, ptr("1000")))
	f.setClock(t, boundary)
	f.getBudget(b, t)
	rows, markers := f.allocationRows(t), f.markers(t)

	assertCreated(t, f.create(a, t, newID(t), "Rent", api.Commitment, nil))
	assertCreated(t, f.create(a, t, newID(t), "Snacks", api.Daily, nil))

	if got := f.allocationRows(t); got != rows {
		t.Errorf("allocation rows changed:\n%s\n%s", rows, got)
	}
	if got := f.markers(t); got != markers {
		t.Errorf("markers = %q, want %q", got, markers)
	}
}

// A put-back from the earlier zone after the later Period was read: the Category
// was deleted in N, so N+1's copy skipped it.
func TestAPutBackInAnEarlierZoneCarriesTheAllocationIntoTheLaterPeriod(t *testing.T) {
	f := newFixture(t)
	_, a, b := f.twoZones(t)
	f.setClock(t, earlyNovember)
	rent := newID(t)
	assertCreated(t, f.create(a, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertDeleted(t, f.del(a, t, rent))

	f.setClock(t, boundary)
	f.getBudget(b, t)
	if got := f.allocations(t); got != "2026-11 Rent 3000000.0000" {
		t.Fatalf("setup: allocations = %q, want December to have skipped the deleted Rent", got)
	}

	assertPutBack(t, f.putBack(a, t, rent))

	want := "2026-11 Rent 3000000.0000; 2026-12 Rent 3000000.0000"
	if got := f.allocations(t); got != want {
		t.Errorf("allocations = %q, want %q", got, want)
	}
}

// A later Period that already holds a row for the Category keeps it, an amount
// or "none". Only a hand-built state has one for a Category that is deleted (a
// delete is refused while another Period holds an amount), so the rows are
// inserted.
func TestAPutBackNeverOverwritesALaterPeriodsRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  any
		want string
	}{
		{"an amount", 3500000, "2026-11 Rent 3000000.0000; 2026-12 Rent 3500000.0000"},
		{"none", nil, "2026-11 Rent 3000000.0000; 2026-12 Rent none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			householdID, a, b := f.twoZones(t)
			f.setClock(t, earlyNovember)
			rent := newID(t)
			assertCreated(t, f.create(a, t, rent, "Rent", api.Commitment, ptr("3000000")))
			assertDeleted(t, f.del(a, t, rent))
			f.setClock(t, boundary)
			f.getBudget(b, t)
			f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-12', ?2, money(?3), '2026-11-23T00:00:00.000Z')`, householdID, rent, tc.row)

			assertPutBack(t, f.putBack(a, t, rent))

			if got := f.allocations(t); got != tc.want {
				t.Errorf("allocations = %q, want %q", got, tc.want)
			}
		})
	}
}
