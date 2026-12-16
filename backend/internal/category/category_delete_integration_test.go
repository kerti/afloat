package category_test

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kerti/afloat/backend/internal/category"
	"github.com/kerti/afloat/backend/internal/sqlite"
	"github.com/kerti/afloat/backend/internal/testutil"
	"github.com/kerti/afloat/backend/internal/txguard"

	"github.com/google/uuid"
	"github.com/oapi-codegen/nullable"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/budget"
	"github.com/kerti/afloat/backend/internal/db"
)

// DeleteCategory and PutBackCategory against a real SQLite file, no t.Parallel
// (ADR-0004). Delete is soft, idempotent and keeps the first deletion instant;
// it is refused (CATEGORY_IN_USE) while another Budget Period holds an
// allocation, and that refusal is race-free: see the race tests at the end.
// Put back is its Undo: within the Period it was deleted in it writes no
// allocation; after a rollover it carries the allocation forward.

func (f fixture) del(ctx context.Context, t *testing.T, id uuid.UUID) api.DeleteCategoryResponseObject {
	t.Helper()
	resp, err := f.handlers.DeleteCategory(ctx, api.DeleteCategoryRequestObject{Id: id})
	if err != nil {
		t.Fatalf("DeleteCategory returned an error: %v", err)
	}
	return resp
}

func (f fixture) putBack(ctx context.Context, t *testing.T, id uuid.UUID) api.PutBackCategoryResponseObject {
	t.Helper()
	resp, err := f.handlers.PutBackCategory(ctx, api.PutBackCategoryRequestObject{Id: id})
	if err != nil {
		t.Fatalf("PutBackCategory returned an error: %v", err)
	}
	return resp
}

func deleteStatus(resp api.DeleteCategoryResponseObject) string {
	switch r := resp.(type) {
	case api.DeleteCategory204Response:
		return "204"
	case api.DeleteCategory400JSONResponse:
		return "400"
	case api.DeleteCategory401JSONResponse:
		return "401"
	case api.DeleteCategory404JSONResponse:
		return "404 " + string(r.Code)
	case api.DeleteCategory409JSONResponse:
		return "409 " + string(r.Code)
	case api.DeleteCategory500JSONResponse:
		return "500"
	}
	return fmt.Sprintf("%T", resp)
}

func putBackStatus(resp api.PutBackCategoryResponseObject) string {
	switch r := resp.(type) {
	case api.PutBackCategory200JSONResponse:
		return "200"
	case api.PutBackCategory400JSONResponse:
		return "400"
	case api.PutBackCategory401JSONResponse:
		return "401"
	case api.PutBackCategory404JSONResponse:
		return "404 " + string(r.Code)
	case api.PutBackCategory409JSONResponse:
		return "409 " + string(r.Code)
	case api.PutBackCategory500JSONResponse:
		return "500"
	}
	return fmt.Sprintf("%T", resp)
}

func assertDeleted(t *testing.T, resp api.DeleteCategoryResponseObject) {
	t.Helper()
	if got := deleteStatus(resp); got != "204" {
		t.Fatalf("DeleteCategory = %s, want 204", got)
	}
}

func assertPutBack(t *testing.T, resp api.PutBackCategoryResponseObject) api.Category {
	t.Helper()
	got, is := resp.(api.PutBackCategory200JSONResponse)
	if !is {
		t.Fatalf("PutBackCategory = %s, want 200", putBackStatus(resp))
	}
	return api.Category(got)
}

func wireOfDelete(t *testing.T, resp api.DeleteCategoryResponseObject) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := resp.VisitDeleteCategoryResponse(rec); err != nil {
		t.Fatalf("visit: %v", err)
	}
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func wireOfPutBack(t *testing.T, resp api.PutBackCategoryResponseObject) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	if err := resp.VisitPutBackCategoryResponse(rec); err != nil {
		t.Fatalf("visit: %v", err)
	}
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func (f fixture) isDeleted(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	return f.scalar(t, `SELECT (deleted_at IS NOT NULL) FROM categories WHERE id = ?1`, id) == "1"
}

func (f fixture) setBudget(ctx context.Context, t *testing.T, changes ...api.AllocationChange) api.Budget {
	t.Helper()
	body := api.UpdateBudgetJSONRequestBody{Allocations: &changes}
	resp, err := f.budget.UpdateBudget(ctx, api.UpdateBudgetRequestObject{Body: &body})
	if err != nil {
		t.Fatalf("UpdateBudget returned an error: %v", err)
	}
	got, is := resp.(api.UpdateBudget200JSONResponse)
	if !is {
		t.Fatalf("UpdateBudget = %#v, want 200", resp)
	}
	return api.Budget(got)
}

// ---- soft delete -----------------------------------------------------------

func TestDeleteIsSoftAndHidesTheCategoryFromListAndUpdateAndReleasesTheName(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent, food := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, nil))

	resp := f.del(ctx, t, rent)
	assertDeleted(t, resp)
	if code, body := wireOfDelete(t, resp); code != 204 || body != "" {
		t.Errorf("wire = %d %q, want 204 with no body", code, body)
	}

	if !f.isDeleted(t, rent) || f.count(t, "categories") != 2 {
		t.Error("the row must stay, with deleted_at set")
	}
	if got := f.list(ctx, t); len(got) != 1 || got[0].Id != food {
		t.Errorf("list = %+v, want only Food", got)
	}
	assertNotFound(t, f.update(ctx, t, rent, ptr("x"), nil))
	// Its name is free at once, in either bucket.
	assertCreated(t, f.create(ctx, t, newID(t), "rent", api.Daily, nil))
}

func TestDeleteOfAnInactiveCategoryWorksAndPutBackKeepsItInactive(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))
	assertUpdated(t, f.update(ctx, t, id, nil, ptr(false)))

	assertDeleted(t, f.del(ctx, t, id))
	got := assertPutBack(t, f.putBack(ctx, t, id))
	if got.Active || got.CategoryDisplayName != "Food" || got.Bucket != api.Daily || got.Id != id {
		t.Errorf("put back = %+v, want Food as it was, inactive", got)
	}
}

func TestDeletingADeletedCategoryIs204AndKeepsTheFirstInstant(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))

	assertDeleted(t, f.del(ctx, t, id))
	first := f.row(t, id)
	// The instant is the application's clock (ADR 0006 R2), fixed in this
	// fixture: time passes only once the clock moves.
	f.advance(time.Minute)
	assertDeleted(t, f.del(ctx, t, id))
	if after := f.row(t, id); after != first {
		t.Errorf("a repeat delete changed the row:\n%s\n%s", first, after)
	}
}

// The first instant is the first delete's, even when the Category is put back
// and deleted again: the second delete is a new first.
func TestDeletePutBackDeleteSetsANewInstant(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))
	assertDeleted(t, f.del(ctx, t, id))
	first := f.scalar(t, `SELECT deleted_at FROM categories WHERE id = ?1`, id)
	assertPutBack(t, f.putBack(ctx, t, id))
	if f.isDeleted(t, id) {
		t.Fatal("still deleted after a put-back")
	}
	// The instant is the application's clock (ADR 0006 R2), fixed in this
	// fixture: time passes only once the clock moves.
	f.advance(time.Minute)
	assertDeleted(t, f.del(ctx, t, id))
	if second := f.scalar(t, `SELECT deleted_at FROM categories WHERE id = ?1`, id); second == first {
		t.Error("the second delete kept the first one's instant")
	}
}

// ---- what a delete does to the figures --------------------------------------

// A delete drops the Category out of every figure of the current Period at once,
// and a put-back brings them back exactly; the allocation rows are never touched
// (#130 C8).
func TestDeleteDropsTheCategoryOutOfTheFiguresAndPutBackBringsThemBackExactly(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent, food := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, ptr("2000000.5")))
	if _, err := f.budget.UpdateBudget(ctx, api.UpdateBudgetRequestObject{Body: &api.UpdateBudgetJSONRequestBody{MonthlyBudget: ptr("9000000")}}); err != nil {
		t.Fatal(err)
	}
	before := f.getBudget(ctx, t)
	if before.CommitmentsBudget != "3000000.0000" || *before.DailyPool != "6000000.0000" || *before.Unallocated != "3999999.5000" {
		t.Fatalf("setup: %+v", before)
	}
	rows := f.allocationRows(t)

	assertDeleted(t, f.del(ctx, t, rent))
	got := f.getBudget(ctx, t)
	if got.CommitmentsBudget != "0.0000" || *got.DailyPool != "9000000.0000" || *got.Unallocated != "6999999.5000" || len(got.Allocations) != 1 {
		t.Errorf("after the delete: commitments %s pool %s unallocated %s allocations %d",
			got.CommitmentsBudget, *got.DailyPool, *got.Unallocated, len(got.Allocations))
	}
	if f.allocationRows(t) != rows {
		t.Error("a delete changed an allocation row")
	}

	assertDeleted(t, f.del(ctx, t, food))
	got = f.getBudget(ctx, t)
	if *got.Unallocated != "9000000.0000" || len(got.Allocations) != 0 {
		t.Errorf("after both: unallocated %s allocations %d", *got.Unallocated, len(got.Allocations))
	}

	assertPutBack(t, f.putBack(ctx, t, rent))
	assertPutBack(t, f.putBack(ctx, t, food))
	if after := f.getBudget(ctx, t); !reflect.DeepEqual(after, before) {
		t.Errorf("after the put-back:\n%+v\nwant\n%+v", after, before)
	}
	if f.allocationRows(t) != rows {
		t.Error("a put-back changed an allocation row")
	}
}

// A deleted Category is not carried into the next Period (PR 2's copy joins live
// Categories).
func TestADeletedCategoryIsNotCarriedForward(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-11-05T10:00:00+07:00")
	rent, food := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, ptr("1000")))
	assertDeleted(t, f.del(ctx, t, rent))

	f.setClock(t, "2026-12-02T10:00:00+07:00")
	got := f.getBudget(ctx, t)
	if len(got.Allocations) != 1 || got.Allocations[0].CategoryId != food {
		t.Errorf("December allocations = %+v, want only Food", got.Allocations)
	}
	if v := f.allocations(t); v != "2026-11 Food 1000.0000; 2026-11 Rent 3000000.0000; 2026-12 Food 1000.0000" {
		t.Errorf("allocations = %q: Rent must not be copied into December", v)
	}
}

// ---- the in-use guard --------------------------------------------------------

// An earlier Period holds an amount: refused, with nothing changed, and the
// answer is one code with no args. Whether the current Period has been read yet
// does not matter.
func TestDeleteRefusedWhileAnEarlierPeriodHoldsAnAllocation(t *testing.T) {
	for _, materialiseNovember := range []bool{false, true} {
		t.Run(fmt.Sprintf("november read first: %v", materialiseNovember), func(t *testing.T) {
			f := newFixture(t)
			_, ctx := f.member(t, "Home", "a@example.com")
			f.setClock(t, "2026-10-10T10:00:00+07:00")
			rent := newID(t)
			assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))

			f.setClock(t, day14)
			if materialiseNovember {
				f.getBudget(ctx, t)
			}
			rowBefore, allocBefore, markersBefore := f.row(t, rent), f.allocationRows(t), f.markers(t)

			resp := f.del(ctx, t, rent)
			if got := deleteStatus(resp); got != "409 CATEGORY_IN_USE" {
				t.Fatalf("DeleteCategory = %s, want 409 CATEGORY_IN_USE", got)
			}
			if code, body := wireOfDelete(t, resp); code != 409 || body != `{"code":"CATEGORY_IN_USE"}` {
				t.Errorf("wire = %d %s, want 409 {\"code\":\"CATEGORY_IN_USE\"}", code, body)
			}
			if f.row(t, rent) != rowBefore || f.allocationRows(t) != allocBefore || f.markers(t) != markersBefore {
				t.Error("a refused delete changed something")
			}
			// What it offers instead.
			assertUpdated(t, f.update(ctx, t, rent, nil, ptr(false)))
		})
	}
}

// Only the current Period's own allocation never blocks: a Category made today
// and deleted today is a mistake that can be undone.
func TestTheCurrentPeriodsOwnAllocationNeverBlocksADelete(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	// Several versions in the Period, all the current one's.
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: rent, Allocation: amount(ptr("3100000"))})
	f.setClock(t, "2026-11-20T10:00:00+07:00")
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: rent, Allocation: amount(ptr("3200000"))})

	assertDeleted(t, f.del(ctx, t, rent))
}

// A later Period counts as another: after a period_start_day change, or a
// clock that moved back, "other than the current one" is not "earlier".
func TestAnAllocationInALaterPeriodAlsoBlocks(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-12-03T10:00:00+07:00")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))

	f.setClock(t, day14)
	if got := deleteStatus(f.del(ctx, t, rent)); got != "409 CATEGORY_IN_USE" {
		t.Errorf("DeleteCategory = %s, want 409 CATEGORY_IN_USE", got)
	}
}

// The test is the amount, not the row: an earlier Period that holds only "none"
// for the Category does not block (a Daily Category may have none), nor does one
// whose amount was cleared (the edit overwrote it: a Period keeps no history of
// its edits), while one that holds an amount does (it is part of that Period's
// record).
func TestOnlyANonNullAmountInAnotherPeriodBlocks(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-10-10T10:00:00+07:00")
	onlyNone, clearedLater, held := newID(t), newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, onlyNone, "OnlyNone", api.Daily, nil))
	assertCreated(t, f.create(ctx, t, clearedLater, "ClearedLater", api.Daily, ptr("500")))
	assertCreated(t, f.create(ctx, t, held, "Held", api.Daily, ptr("700")))
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: onlyNone, Allocation: nullable.NewNullNullable[string]()})
	f.setClock(t, "2026-10-12T10:00:00+07:00")
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: clearedLater, Allocation: nullable.NewNullNullable[string]()})
	if got := f.scalar(t, `SELECT count(*) FROM allocations WHERE category_id = ?1 AND allocation IS NULL`, onlyNone); got != "1" {
		t.Fatalf("setup: the None row is missing (%s)", got)
	}

	f.setClock(t, day14)
	if got := deleteStatus(f.del(ctx, t, onlyNone)); got != "204" {
		t.Errorf("a Category with only a none row in October: %s, want 204", got)
	}
	if got := deleteStatus(f.del(ctx, t, clearedLater)); got != "204" {
		t.Errorf("a Category that held an amount in October and cleared it: %s, want 204: the clear overwrote the amount", got)
	}
	if got := deleteStatus(f.del(ctx, t, held)); got != "409 CATEGORY_IN_USE" {
		t.Errorf("a Category that holds an amount in October: %s, want 409", got)
	}
}

// Deleting what is already deleted is the idempotent 204 and is never refused,
// even after the Period moved on and the guard would now say no: a repeat is not
// a new act.
func TestARepeatDeleteIsNeverRefused(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertDeleted(t, f.del(ctx, t, rent))
	first := f.row(t, rent)

	f.setClock(t, "2026-12-05T10:00:00+07:00")
	assertDeleted(t, f.del(ctx, t, rent))
	if f.row(t, rent) != first {
		t.Error("the repeat changed the row")
	}
}

// ---- put back ----------------------------------------------------------------

func TestPuttingBackALiveCategoryIs200AndChangesNothing(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))
	before := f.row(t, id)

	got := assertPutBack(t, f.putBack(ctx, t, id))
	if got.Id != id || got.CategoryDisplayName != "Food" || !got.Active {
		t.Errorf("put back = %+v", got)
	}
	if f.row(t, id) != before {
		t.Error("putting back a live Category changed it")
	}
	code, body := wireOfPutBack(t, f.putBack(ctx, t, id))
	if code != 200 || body != `{"active":true,"bucket":"daily","category_display_name":"Food","id":"`+id.String()+`"}` {
		t.Errorf("wire = %d %s", code, body)
	}
}

// A put-back into a name that another live Category holds, in either bucket and
// in any case, is 409 NAME_TAKEN with the Category still deleted; the unique
// index decides it, and it stays put-back-able once the name is free.
func TestPutBackIntoAHeldNameIsNameTakenAndChangesNothing(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	gone, other := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, gone, "Rent", api.Commitment, ptr("3000000")))
	assertDeleted(t, f.del(ctx, t, gone))
	assertCreated(t, f.create(ctx, t, other, "RENT", api.Daily, nil))
	before := f.row(t, gone)

	resp := f.putBack(ctx, t, gone)
	if got := putBackStatus(resp); got != "409 NAME_TAKEN" {
		t.Fatalf("put back = %s, want 409 NAME_TAKEN", got)
	}
	if code, body := wireOfPutBack(t, resp); code != 409 || body != `{"code":"NAME_TAKEN"}` {
		t.Errorf("wire = %d %s", code, body)
	}
	if f.row(t, gone) != before || !f.isDeleted(t, gone) {
		t.Error("a refused put back changed the row")
	}

	assertUpdated(t, f.update(ctx, t, other, ptr("Housing"), nil))
	assertPutBack(t, f.putBack(ctx, t, gone))
}

// The maintainer's ruling on a put-back: Undo is "as if it was never deleted". A
// Commitment deleted in November and put back after December has been read was
// skipped by December's copy, so the put-back gives it what the copy would have:
// its latest November amount, dated December's first day. R10 holds, a
// Commitment never has none.
func TestAPutBackAfterTheNextPeriodWasReadCarriesTheAllocationForward(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent, food := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, ptr("1000")))
	f.setClock(t, "2026-11-20T10:00:00+07:00")
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: rent, Allocation: amount(ptr("3100000"))})
	if _, err := f.budget.UpdateBudget(ctx, api.UpdateBudgetRequestObject{Body: &api.UpdateBudgetJSONRequestBody{MonthlyBudget: ptr("9000000")}}); err != nil {
		t.Fatal(err)
	}
	assertDeleted(t, f.del(ctx, t, rent))

	f.setClock(t, "2026-12-02T10:00:00+07:00")
	f.getBudget(ctx, t)
	if v := f.allocations(t); strings.Contains(v, "2026-12 Rent") {
		t.Fatalf("setup: December carried the deleted Rent: %q", v)
	}

	got := assertPutBack(t, f.putBack(ctx, t, rent))
	if got.Bucket != api.Commitment || !got.Active || got.CategoryDisplayName != "Rent" {
		t.Errorf("put back = %+v", got)
	}
	want := "2026-11 Food 1000.0000; 2026-11 Rent 3100000.0000; " +
		"2026-12 Food 1000.0000; 2026-12 Rent 3100000.0000"
	if v := f.allocations(t); v != want {
		t.Errorf("allocations = %q, want %q: November's allocation as it stands", v, want)
	}
	b := f.getBudget(ctx, t)
	if len(b.Allocations) != 2 || b.CommitmentsBudget != "3100000.0000" || *b.DailyPool != "5900000.0000" {
		t.Errorf("December: allocations %+v commitments %s pool %s", b.Allocations, b.CommitmentsBudget, *b.DailyPool)
	}
	// The same state a Category that was never deleted would have: nothing more
	// happens on a repeat, on a later first read, or on a later put back.
	rows := f.allocationRows(t)
	assertPutBack(t, f.putBack(ctx, t, rent))
	if f.allocationRows(t) != rows {
		t.Error("a repeat put back wrote an allocation")
	}
	// A Category an earlier Period held an amount for can be deactivated, never deleted.
	if got := deleteStatus(f.del(ctx, t, rent)); got != "409 CATEGORY_IN_USE" {
		t.Errorf("a second delete = %s, want 409 CATEGORY_IN_USE (November holds an amount)", got)
	}
}

// The Period has not been read at all: the put-back brings it into being as a first
// read does, in the same transaction, and the Category is carried exactly once.
func TestAPutBackInAPeriodNobodyHasReadMaterialisesItAndCarriesOnce(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent, food := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, ptr("1000")))
	assertDeleted(t, f.del(ctx, t, rent))

	f.setClock(t, "2026-12-02T10:00:00+07:00")
	if strings.Contains(f.markers(t), "2026-12") {
		t.Fatal("setup: December exists")
	}
	assertPutBack(t, f.putBack(ctx, t, rent))

	if got := f.markers(t); got != "2026-11,2026-12" {
		t.Errorf("budgets = %q, want December brought into being", got)
	}
	want := "2026-11 Food 1000.0000; 2026-11 Rent 3000000.0000; 2026-12 Food 1000.0000; 2026-12 Rent 3000000.0000"
	if v := f.allocations(t); v != want {
		t.Errorf("allocations = %q, want %q", v, want)
	}
	// The ordinary first read after it finds a Period that exists and writes nothing.
	rows := f.allocationRows(t)
	f.getBudget(ctx, t)
	if f.allocationRows(t) != rows {
		t.Error("a later read wrote an allocation")
	}
}

// The Period that the put-back lands in was materialised from a Period that never
// held the Category (it was deleted there): the source is the nearest earlier
// Period that held an allocation for THIS Category, not for anyone.
func TestAPutBackTwoPeriodsLaterTakesTheNearestPeriodThatHeldItsAllocation(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-10-10T10:00:00+07:00")
	rent, food := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, ptr("1000")))
	assertDeleted(t, f.del(ctx, t, rent))
	f.setClock(t, "2026-11-10T10:00:00+07:00")
	f.getBudget(ctx, t) // November: Food only
	f.setClock(t, "2026-12-10T10:00:00+07:00")
	assertPutBack(t, f.putBack(ctx, t, rent))

	if v := f.allocations(t); !strings.HasSuffix(v, "2026-12 Food 1000.0000; 2026-12 Rent 3000000.0000") {
		t.Errorf("allocations = %q: December must carry Rent from October, as if it had never been deleted", v)
	}
}

// Deleted and put back within one Period: it already holds the Category's
// allocation, whatever day the version is dated, and nothing is written.
func TestAPutBackWithinThePeriodItWasDeletedInWritesNothing(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-11-10T10:00:00+07:00")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	f.setClock(t, "2026-11-20T10:00:00+07:00")
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: rent, Allocation: amount(ptr("3200000"))}) // a second version, dated the 20th
	assertDeleted(t, f.del(ctx, t, rent))
	rows := f.allocationRows(t)

	assertPutBack(t, f.putBack(ctx, t, rent))
	if f.allocationRows(t) != rows {
		t.Errorf("a put-back within the Period wrote an allocation:\n%s\nwas\n%s", f.allocationRows(t), rows)
	}
}

// A Daily Category is carried only if its allocation was an amount: "none"
// is a value and stays none, and one that never had an allocation gets none.
func TestAPutBackDailyCategoryIsCarriedOnlyIfItsAllocationWasAnAmount(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-10-10T10:00:00+07:00")
	amount, cleared, never, anchor := newID(t), newID(t), newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, amount, "Amount", api.Daily, ptr("500")))
	assertCreated(t, f.create(ctx, t, cleared, "Cleared", api.Daily, ptr("700")))
	assertCreated(t, f.create(ctx, t, never, "Never", api.Daily, nil))
	assertCreated(t, f.create(ctx, t, anchor, "Anchor", api.Daily, ptr("1")))
	f.setClock(t, "2026-10-12T10:00:00+07:00")
	f.setBudget(ctx, t, api.AllocationChange{CategoryId: cleared, Allocation: nullable.NewNullNullable[string]()})
	for _, id := range []uuid.UUID{amount, cleared, never} {
		assertDeleted(t, f.del(ctx, t, id))
	}

	f.setClock(t, "2026-11-10T10:00:00+07:00")
	for _, id := range []uuid.UUID{amount, cleared, never} {
		assertPutBack(t, f.putBack(ctx, t, id))
	}
	want := "2026-11 Amount 500.0000; 2026-11 Anchor 1.0000"
	if v := f.allocations(t); !strings.HasSuffix(v, want) {
		t.Errorf("allocations = %q, want November to end %q: Cleared stays none and Never has none", v, want)
	}
	if got := f.scalar(t, `SELECT count(*) FROM allocations WHERE year_month = '2026-11'`); got != "2" {
		t.Errorf("November rows = %s, want 2", got)
	}
}

// Putting back a Category that is not deleted writes nothing, and brings no Period
// into being.
func TestPuttingBackALiveCategoryWritesNoAllocationAndMaterialisesNothing(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	f.setClock(t, "2026-12-02T10:00:00+07:00")
	rows, markers := f.allocationRows(t), f.markers(t)

	assertPutBack(t, f.putBack(ctx, t, rent))
	if f.allocationRows(t) != rows || f.markers(t) != markers {
		t.Error("putting back a live Category wrote something")
	}
}

// A put-back into a held name is refused with nothing written at all: not the
// Category, not an allocation, not the Period.
func TestARefusedPutBackWritesNoAllocationAndMaterialisesNothing(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertDeleted(t, f.del(ctx, t, rent))
	assertCreated(t, f.create(ctx, t, newID(t), "rent", api.Daily, nil))
	f.setClock(t, "2026-12-02T10:00:00+07:00")
	rows, markers := f.allocationRows(t), f.markers(t)

	if got := putBackStatus(f.putBack(ctx, t, rent)); got != "409 NAME_TAKEN" {
		t.Fatalf("put back = %s", got)
	}
	if f.allocationRows(t) != rows || f.markers(t) != markers || !f.isDeleted(t, rent) {
		t.Error("a refused put back wrote something")
	}
}

// A Commitment put back into a Period that no other Period held an allocation for
// is impossible (a Commitment is created with one), but a Category whose only
// allocation is in a LATER Period (a period_start_day change) is carried from it.
func TestAPutBackCarriesFromALaterPeriodWhenNoEarlierOneHoldsAnAllocation(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-12-03T10:00:00+07:00")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	assertDeleted(t, f.del(ctx, t, rent))
	f.setClock(t, day14)
	assertPutBack(t, f.putBack(ctx, t, rent))
	if v := f.allocations(t); v != "2026-11 Rent 3000000.0000; 2026-12 Rent 3000000.0000" {
		t.Errorf("allocations = %q", v)
	}
}

// A put-back and the Period's first read, raced: one allocation row for the
// Category, no 500, whichever commits first. (The copy's ON CONFLICT DO NOTHING and
// NOT EXISTS, and the put-back's own, are what make this hold.)
func TestAPutBackRacingThePeriodsFirstReadLeavesOneAllocationRowAndNoError(t *testing.T) {
	f := newFixture(t)
	const rounds = 25
	for round := range rounds {
		// A Household of its own each round: the clock goes back to November, and a
		// Period the last round read would hold the new Category's allocation (#133).
		_, ctx := f.member(t, "Home", fmt.Sprintf("a%d@example.com", round))
		rent := newID(t)
		f.setClock(t, "2026-11-10T10:00:00+07:00")
		assertCreated(t, f.create(ctx, t, rent, fmt.Sprintf("Rent %d", round), api.Commitment, ptr("3000000")))
		assertDeleted(t, f.del(ctx, t, rent))

		// A Period nobody has read: a different one every round, a month on from the last.
		next := time.Date(2026, 12, 10, 10, 0, 0, 0, time.FixedZone("", 7*3600)).AddDate(0, round, 0)
		f.setClock(t, next.Format(time.RFC3339))
		results := race(2, func(i int) string {
			if i == 0 {
				return putBackStatus(f.putBack(ctx, t, rent))
			}
			resp, err := f.budget.GetBudget(ctx, api.GetBudgetRequestObject{})
			if err != nil {
				return "error"
			}
			if _, is := resp.(api.GetBudget200JSONResponse); !is {
				return "not 200"
			}
			return "200"
		})
		if counts := tally(results); counts["200"] != 2 {
			t.Fatalf("round %d: statuses = %v, want two 200s", round, results)
		}
		ym := next.Format("2006-01")
		if got := f.scalar(t, `SELECT count(*) FROM allocations WHERE category_id = ?1 AND year_month = ?2`, rent, ym); got != "1" {
			t.Fatalf("round %d: allocation rows for the put back Category in %s = %s, want exactly 1", round, ym, got)
		}
	}
}

// The copy meeting a row that is already there writes nothing and fails nothing:
// ON CONFLICT DO NOTHING on the natural key, a backstop beside the copy's NOT
// EXISTS. (With one writer no row can appear between the two; the clause is what
// keeps a copy that meets one from being a 500 for a request that did nothing
// wrong.)
func TestTheCopyMeetingARowAlreadyThereWritesNothingAndFailsNothing(t *testing.T) {
	f := newFixture(t)
	householdID, ctx := f.member(t, "Home", "a@example.com")
	f.setClock(t, "2026-10-10T10:00:00+07:00")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
	f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`, householdID)
	f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-11', ?2, money(9), '2026-11-23T00:00:00.000Z')`, householdID, rent)

	n, err := f.tdb.Queries.CopyAllocationsForward(context.Background(), db.CopyAllocationsForwardParams{
		HouseholdID: householdID,
		YearMonth:   "2026-11",
		Source:      "2026-10",
		Now:         sqlite.NewInstant(decemberNoon),
	})
	if err != nil || n != 0 {
		t.Errorf("copy = %d rows, %v; want 0 rows and no error", n, err)
	}
	if got := f.scalar(t, `SELECT group_concat(moneystr(allocation), ',') FROM allocations WHERE year_month = '2026-11'`); got != "9.0000" {
		t.Errorf("November = %s, want the row that was there", got)
	}
}

// A Category that already has ANY row in the Period is not carried again, an
// amount or "none" (a NULL row): the copy writes nothing over it.
func TestTheCopyWritesNothingForACategoryThatAlreadyHasARowInThePeriod(t *testing.T) {
	for _, tc := range []struct {
		name string
		row  any
		want string
	}{
		{"an amount", "9", "9.0000"},
		{"none", nil, "<nil>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			householdID, ctx := f.member(t, "Home", "a@example.com")
			f.setClock(t, "2026-10-10T10:00:00+07:00")
			rent := newID(t)
			assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
			f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`, householdID)
			f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-11', ?2, money(?3), '2026-11-23T00:00:00.000Z')`, householdID, rent, tc.row)

			n, err := f.tdb.Queries.CopyAllocationsForward(context.Background(), db.CopyAllocationsForwardParams{
				HouseholdID: householdID,
				YearMonth:   "2026-11",
				Source:      "2026-10",
			})
			if err != nil || n != 0 {
				t.Errorf("copy = %d rows, %v; want 0 rows and no error", n, err)
			}
			if got := f.count(t, "allocations"); got != 2 {
				t.Errorf("allocations = %d, want the October row and the November one", got)
			}
			var got *string
			if err := f.tdb.Pool.QueryRow(context.Background(),
				`SELECT moneystr(allocation) FROM allocations WHERE household_id = ?1 AND year_month = '2026-11' AND category_id = ?2`,
				householdID, rent).Scan(&got); err != nil {
				t.Fatal(err)
			}
			gotText := "<nil>"
			if got != nil {
				gotText = *got
			}
			if gotText != tc.want {
				t.Errorf("November's row = %s, want %s, untouched", gotText, tc.want)
			}
		})
	}
}

// ---- tenancy, auth ----------------------------------------------------------

func TestUnknownAndForeignIdsAreOneNotFoundForDeleteAndPutBack(t *testing.T) {
	f := newFixture(t)
	_, mine := f.member(t, "Mine", "a@example.com")
	_, theirs := f.member(t, "Theirs", "b@example.com")
	theirRent, theirFood := newID(t), newID(t)
	assertCreated(t, f.create(theirs, t, theirRent, "Rent", api.Commitment, ptr("3000000")))
	assertCreated(t, f.create(theirs, t, theirFood, "Food", api.Daily, ptr("1000")))
	assertDeleted(t, f.del(theirs, t, theirFood))
	before := f.snapshotOf(t, "Theirs")

	unknown := newID(t)
	dCode, dBody := wireOfDelete(t, f.del(mine, t, unknown))
	rCode, rBody := wireOfPutBack(t, f.putBack(mine, t, unknown))
	if dCode != 404 || dBody != `{"code":"NOT_FOUND"}` || rCode != 404 || rBody != `{"code":"NOT_FOUND"}` {
		t.Fatalf("unknown id: delete %d %s, put back %d %s", dCode, dBody, rCode, rBody)
	}
	for _, id := range []uuid.UUID{theirRent, theirFood} {
		if c, b := wireOfDelete(t, f.del(mine, t, id)); c != dCode || b != dBody {
			t.Errorf("DELETE of a foreign %v = %d %s, want the unknown id's", id, c, b)
		}
		if c, b := wireOfPutBack(t, f.putBack(mine, t, id)); c != rCode || b != rBody {
			t.Errorf("put back of a foreign %v = %d %s, want the unknown id's", id, c, b)
		}
	}
	if after := f.snapshotOf(t, "Theirs"); after != before {
		t.Errorf("the other Household's rows changed:\n%s\n%s", before, after)
	}
}

// The Household is the session's, in every statement of the delete's
// transaction: the state read, the guard (the allocations it reads are the
// Household's), and the soft delete, each carrying the path's id.
func TestTheDeleteStatementsCarryTheSessionsHouseholdAndThePathsId(t *testing.T) {
	var seen []recorded
	f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { return recordingBeginner{Beginner: b, seen: &seen} })
	householdID, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))
	seen = nil

	assertDeleted(t, f.del(ctx, t, id))

	want := map[string]bool{marker("GetCategoryState"): false, marker("CategoryHeldElsewhere"): false, marker("SoftDeleteCategory"): false}
	for _, r := range seen {
		for mk := range want {
			if !strings.Contains(r.sql, mk) {
				continue
			}
			want[mk] = true
			var hasHousehold, hasID bool
			for _, a := range r.args {
				if a == householdID {
					hasHousehold = true
				}
				if p, ok := a.(uuid.UUID); ok && p == id {
					hasID = true
				}
			}
			if !hasHousehold || !hasID {
				t.Errorf("the statement with %q carried household=%v id=%v: %v", mk, hasHousehold, hasID, r.args)
			}
		}
	}
	for mk, ok := range want {
		if !ok {
			t.Errorf("no statement with %q ran", mk)
		}
	}
}

func TestDeleteAndPutBackWithoutAUserAre401AndWriteNothing(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))
	before := f.row(t, id)

	if got := deleteStatus(f.del(context.Background(), t, id)); got != "401" {
		t.Errorf("DeleteCategory = %s, want 401", got)
	}
	assertDeleted(t, f.del(ctx, t, id))
	deleted := f.row(t, id)
	if got := putBackStatus(f.putBack(context.Background(), t, id)); got != "401" {
		t.Errorf("PutBackCategory = %s, want 401", got)
	}
	if f.row(t, id) != deleted || before == deleted {
		t.Error("an unauthenticated call changed the row")
	}
	if code, body := wireOfDelete(t, f.del(context.Background(), t, id)); code != 401 || body != `{"code":"UNAUTHORIZED"}` {
		t.Errorf("wire = %d %s", code, body)
	}
}

// ---- failure ----------------------------------------------------------------

// A failure at any step of the delete's transaction is a 500, never a 404 or a
// refusal, changes nothing, and logs no name. The 404 is the state read finding
// no row, and only that.
func TestAFailureAnywhereInTheDeleteTransactionIsA500AndChangesNothing(t *testing.T) {
	for _, tc := range []struct {
		name string
		brk  breakingBeginner
	}{
		{"begin", breakingBeginner{failBegin: true}},
		{"the state read", breakingBeginner{failOn: marker("GetCategoryState")}},
		{"the Household lookup", breakingBeginner{failOn: marker("GetHouseholdByID")}},
		{"the guard", breakingBeginner{failOn: marker("CategoryHeldElsewhere")}},
		{"the expense check", breakingBeginner{failOn: marker("CategoryHasExpenses")}},
		{"the delete", breakingBeginner{failOn: marker("SoftDeleteCategory")}},
		{"commit", breakingBeginner{failCommit: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			brk := tc.brk
			armed := false
			brk.armed = &armed
			f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { brk.Beginner = b; return brk })
			_, ctx := f.member(t, "Home", "a@example.com")
			id := newID(t)
			assertCreated(t, f.create(ctx, t, id, "Secret Food Name", api.Daily, nil))
			armed = true
			before := f.row(t, id)
			var buf bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			if got := deleteStatus(f.del(ctx, t, id)); got != "500" {
				t.Errorf("DeleteCategory = %s, want 500", got)
			}
			if f.row(t, id) != before {
				t.Error("a failed delete left the row changed")
			}
			if strings.Contains(buf.String(), "Secret Food Name") {
				t.Errorf("the log leaks the name:\n%s", buf.String())
			}
			if buf.Len() == 0 {
				t.Error("nothing was logged")
			}
		})
	}
}

func TestADeleteWhoseUpdateTouchesNoRowIsA500(t *testing.T) {
	f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { return zeroRowsBeginner{b} })
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))
	slog.SetDefault(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if got := deleteStatus(f.del(ctx, t, id)); got != "500" {
		t.Errorf("DeleteCategory = %s, want 500", got)
	}
}

func TestAnUnknownTimeZoneIsA500ForADeleteOfALiveCategoryOnly(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	live, gone := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, live, "Food", api.Daily, nil))
	assertCreated(t, f.create(ctx, t, gone, "Gone", api.Daily, nil))
	assertDeleted(t, f.del(ctx, t, gone))
	f.exec(t, `UPDATE users SET time_zone = 'Mars/Olympus'`)
	ctx = f.refresh(ctx, t)
	slog.SetDefault(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	if got := deleteStatus(f.del(ctx, t, live)); got != "500" {
		t.Errorf("DeleteCategory = %s, want 500", got)
	}
	if f.isDeleted(t, live) {
		t.Error("the failed delete deleted")
	}
	// A repeat needs no Period, so it needs no zone.
	assertDeleted(t, f.del(ctx, t, gone))
}

// A put-back that fails for any reason but the Category not being there or its
// name being held is a 500: an outage at any step, or a unique violation the
// pre-check did not see (the constraint is the backstop and logs only its code).
func TestAPutBackErrorThatIsNotNoRowsOrTheNameIsA500(t *testing.T) {
	for _, tc := range []struct {
		name    string
		tx      testutil.HookTx
		unknown bool
		holder  bool // a live Category already holds the deleted one's name
		want    string
	}{
		{"an outage at the update", testutil.HookTx{FailOn: marker("PutBackCategory")}, false, false, "500"},
		{"an outage at the state read", testutil.HookTx{FailOn: marker("GetCategoryState")}, false, false, "500"},
		{"an outage at the name read", testutil.HookTx{FailOn: marker("GetCategoryName")}, false, false, "500"},
		{"an outage at the name check", testutil.HookTx{FailOn: marker("CategoryNameHeld")}, false, false, "500"},
		{"a unique violation on the name index", testutil.HookTx{Before: conflictBefore("PutBackCategory", "Gone")}, false, false, "500"},
		{"another live Category holds the name", testutil.HookTx{}, false, true, "409 NAME_TAKEN"},
		{"no such Category", testutil.HookTx{}, true, false, "404 NOT_FOUND"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixtureHooked(t, nil, tc.tx)
			_, ctx := f.member(t, "Home", "a@example.com")
			slog.SetDefault(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
			// A Category to find, deleted, so every statement of the put-back is reached.
			id := newID(t)
			if !tc.unknown {
				f.exec(t, `INSERT INTO categories (id, household_id, category_display_name, bucket, deleted_at, created_at, updated_at) VALUES (?1, (SELECT id FROM households LIMIT 1), 'Gone', 'daily', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`, id)
			}
			if tc.holder {
				f.exec(t, seedCategory, newID(t), "Gone", testutil.Stamp)
			}
			if got := putBackStatus(f.putBack(ctx, t, id)); got != tc.want {
				t.Errorf("PutBackCategory = %s, want %s", got, tc.want)
			}
		})
	}
}

// A failure at any step of the put-back's transaction is a 500 and leaves the
// Category deleted and nothing written: not the clear, not the Period, not the copy.
func TestAFailureAnywhereInThePutBackTransactionIsA500AndLeavesNothingBehind(t *testing.T) {
	for _, tc := range []struct {
		name         string
		brk          breakingBeginner
		materialised bool
	}{
		{"begin", breakingBeginner{failBegin: true}, false},
		{"the state read", breakingBeginner{failOn: marker("GetCategoryState")}, false},
		{"the name check", breakingBeginner{failOn: marker("CategoryNameHeld")}, false},
		{"the update", breakingBeginner{failOn: marker("PutBackCategory")}, false},
		{"the Household lookup", breakingBeginner{failOn: marker("GetHouseholdByID")}, false},
		{"the marker", breakingBeginner{failOn: marker("InsertBudget")}, false},
		{"the Period's source choice", breakingBeginner{failOn: marker("CopySource")}, false},
		{"the Period's copy", breakingBeginner{failOn: marker("CopyAllocationsForward")}, false},
		{"the Category's source choice", breakingBeginner{failOn: marker("CopySource")}, true},
		{"the Category's copy", breakingBeginner{failOn: marker("CopyAllocationsForward")}, true},
		{"commit", breakingBeginner{failCommit: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			brk := tc.brk
			f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { brk.Beginner = b; return brk })
			householdID, ctx := f.member(t, "Home", "a@example.com")
			f.setClock(t, "2026-11-10T10:00:00+07:00")
			rent := newID(t)
			f.exec(t, `INSERT INTO categories (id, household_id, category_display_name, bucket, deleted_at, created_at, updated_at) VALUES (?1, ?2, 'Secret Rent Name', 'commitment', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`, rent, householdID)
			f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-10', '2026-11-23T00:00:00.000Z')`, householdID)
			f.exec(t, `INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, '2026-10', ?2, money(424242), '2026-11-23T00:00:00.000Z')`, householdID, rent)
			if tc.materialised {
				f.exec(t, `INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, '2026-11', '2026-11-23T00:00:00.000Z')`, householdID)
			}
			rows, markers, row := f.allocationRows(t), f.markers(t), f.row(t, rent)
			var buf bytes.Buffer
			previous := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(previous) })

			if got := putBackStatus(f.putBack(ctx, t, rent)); got != "500" {
				t.Errorf("PutBackCategory = %s, want 500", got)
			}
			if f.row(t, rent) != row || f.allocationRows(t) != rows || f.markers(t) != markers {
				t.Error("a failed put back left something behind")
			}
			for _, secret := range []string{"Secret Rent Name", "424242"} {
				if strings.Contains(buf.String(), secret) {
					t.Errorf("the log leaks %q", secret)
				}
			}
		})
	}
}

func TestAnUnknownTimeZoneIsA500ForAPutBackOfADeletedCategoryOnly(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	gone, live := newID(t), newID(t)
	assertCreated(t, f.create(ctx, t, gone, "Gone", api.Daily, nil))
	assertCreated(t, f.create(ctx, t, live, "Live", api.Daily, nil))
	assertDeleted(t, f.del(ctx, t, gone))
	f.exec(t, `UPDATE users SET time_zone = 'Mars/Olympus'`)
	ctx = f.refresh(ctx, t)
	slog.SetDefault(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	if got := putBackStatus(f.putBack(ctx, t, gone)); got != "500" {
		t.Errorf("PutBackCategory = %s, want 500", got)
	}
	if !f.isDeleted(t, gone) {
		t.Error("the failed put back put back")
	}
	// A live Category needs no Period, so it needs no zone.
	assertPutBack(t, f.putBack(ctx, t, live))
}

// What reaches the put-back's statements is the session's Household and the path's
// id, and nothing else.
func TestThePutBackStatementsCarryTheSessionsHouseholdAndThePathsId(t *testing.T) {
	var seen []recorded
	f := newFixtureWith(t, nil, func(b budget.Beginner) budget.Beginner { return recordingBeginner{Beginner: b, seen: &seen} })
	householdID, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	f.setClock(t, "2026-10-10T10:00:00+07:00")
	assertCreated(t, f.create(ctx, t, id, "Rent", api.Commitment, ptr("1")))
	assertDeleted(t, f.del(ctx, t, id))
	f.setClock(t, "2026-11-10T10:00:00+07:00")
	seen = nil

	assertPutBack(t, f.putBack(ctx, t, id))

	want := map[string]bool{marker("GetCategoryState"): false, marker("PutBackCategory"): false, marker("CopyAllocationsForward"): false}
	for _, r := range seen {
		for mk := range want {
			if !strings.Contains(r.sql, mk) {
				continue
			}
			want[mk] = true
			var hasHousehold, hasID bool
			for _, a := range r.args {
				if a == householdID {
					hasHousehold = true
				}
				if p, ok := a.(uuid.UUID); ok && p == id {
					hasID = true
				}
			}
			if !hasHousehold || (mk != marker("CopyAllocationsForward") && !hasID) {
				t.Errorf("the statement with %q carried household=%v id=%v: %v", mk, hasHousehold, hasID, r.args)
			}
		}
	}
	for mk, ok := range want {
		if !ok {
			t.Errorf("no statement with %q ran", mk)
		}
	}
}

// ---- concurrency -------------------------------------------------------------

func TestConcurrentDeletesOfOneCategoryAreAll204(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Rent", api.Commitment, ptr("1")))

	results := race(12, func(int) string { return deleteStatus(f.del(ctx, t, id)) })
	if counts := tally(results); counts["204"] != 12 {
		t.Errorf("statuses = %v, want 12 x 204", counts)
	}
	if !f.isDeleted(t, id) {
		t.Error("not deleted")
	}
}

func TestConcurrentDeleteAndPutBackOfOneCategoryNeverFail(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	id := newID(t)
	assertCreated(t, f.create(ctx, t, id, "Food", api.Daily, nil))

	for round := range 20 {
		results := race(2, func(i int) string {
			if i == 0 {
				return deleteStatus(f.del(ctx, t, id))
			}
			return putBackStatus(f.putBack(ctx, t, id))
		})
		for _, r := range results {
			if r != "204" && r != "200" {
				t.Fatalf("round %d: statuses = %v, want 204 and 200 only", round, results)
			}
		}
	}
}

func TestConcurrentPutBacksIntoOneNameAnswerOne200AndOne409(t *testing.T) {
	f := newFixture(t)
	_, ctx := f.member(t, "Home", "a@example.com")
	for round := range 10 {
		name := fmt.Sprintf("Contested %d", round)
		a, b := newID(t), newID(t)
		assertCreated(t, f.create(ctx, t, a, name, api.Daily, nil))
		assertDeleted(t, f.del(ctx, t, a))
		assertCreated(t, f.create(ctx, t, b, strings.ToUpper(name), api.Daily, nil))
		assertDeleted(t, f.del(ctx, t, b))

		results := race(2, func(i int) string {
			if i == 0 {
				return putBackStatus(f.putBack(ctx, t, a))
			}
			return putBackStatus(f.putBack(ctx, t, b))
		})
		if counts := tally(results); counts["200"] != 1 || counts["409 NAME_TAKEN"] != 1 {
			t.Fatalf("round %d: statuses = %v, want one 200 and one 409 NAME_TAKEN", round, results)
		}
	}
}

// ---- the in-use race ----------------------------------------------------------
//
// #130 C8. The rule: a deleted Category never holds an allocation in a Period
// other than the one it was deleted in. What can break it is a writer that puts
// an allocation in ANOTHER Period while the delete runs: the first read of the
// next Period carrying the Category forward, or a write from a User whose Today
// is already in the next Period (two time zones, or the delete a minute before a
// boundary the reader has crossed). The delete's guard sees only what has
// committed, so the write has to be ordered against the delete.
//
// Under ADR 0006 that is the write transaction: BEGIN IMMEDIATE takes the one
// writer's lock, so the guard's read and the delete's write are one step no
// other writer can enter. Each scenario holds the delete's transaction open
// between its guard and its write, by a Beginner wrapper, until the writer has
// finished too (or 500ms pass); with the lock the writer cannot start, the wait
// times out, and the outcome is one order or the other, never both. In the
// unserialised variant the writer is started only once the guard has passed. The same
// scenario is run against a delete whose statements are not one transaction
// (each autocommits), to show the invariant breaks without it.

// decemberNoon is the instant the writers below run at: the delete's clock is in
// November, the writers' in December.
var decemberNoon = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// A writer is something that puts an allocation for Rent in December.
type writer struct {
	name string
	run  func(t *testing.T, december *budget.Handlers, ctx context.Context, rent uuid.UUID)
}

var writers = []writer{
	{
		// A first read of December by a User already in it: the Period is
		// materialised and the Categories carried forward.
		"the carry-forward of a first read",
		func(t *testing.T, december *budget.Handlers, ctx context.Context, _ uuid.UUID) {
			if _, err := december.GetBudget(ctx, api.GetBudgetRequestObject{}); err != nil {
				t.Errorf("GetBudget: %v", err)
			}
		},
	},
	{
		// A PATCH /budget by a User already in December.
		"an allocation write",
		func(t *testing.T, december *budget.Handlers, ctx context.Context, rent uuid.UUID) {
			if _, err := december.UpdateBudget(ctx, api.UpdateBudgetRequestObject{Body: &api.UpdateBudgetJSONRequestBody{
				Allocations: &[]api.AllocationChange{{CategoryId: rent, Allocation: amount(ptr("5"))}},
			}}); err != nil {
				t.Errorf("UpdateBudget: %v", err)
			}
		},
	},
}

type raceOutcome struct {
	status       string // the deleter's answer
	deleted      bool
	decemberRows int
}

func (o raceOutcome) broken() bool { return o.deleted && o.decemberRows > 0 }

// runInUseRace: November holds Rent's only allocation (so a delete in November
// is allowed), and the delete, issued by a User in November, races a writer in
// December. The delete is held after its guard until the writer has finished.
func (f fixture) runInUseRace(t *testing.T, w writer, unserialised bool) raceOutcome {
	t.Helper()
	_, ctx := f.member(t, "Home", "a@example.com")
	rent := newID(t)
	assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))

	m := testutil.NewMeet(2)
	guardPassed := make(chan struct{})
	var once sync.Once
	deleter := category.New(category.Deps{
		Querier: f.tdb.Queries,
		Now:     f.clock,
		Beginner: testutil.HookBeginner{Inner: f.tdb.Pool, Raw: f.tdb.DB, Unserialised: unserialised, Tx: testutil.HookTx{
			Before: func(_ txguard.Tx, query string, _ []any) {
				if strings.Contains(query, marker("SoftDeleteCategory")) {
					once.Do(func() { close(guardPassed) })
					m.Arrive()
				}
			},
		}},
	})
	december := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: func() time.Time { return decemberNoon }})

	statuses := race(2, func(i int) string {
		if i == 0 {
			resp, err := deleter.DeleteCategory(ctx, api.DeleteCategoryRequestObject{Id: rent})
			if err != nil {
				return "error " + err.Error()
			}
			return deleteStatus(resp)
		}
		if unserialised {
			// Ordered by the test: the writer runs between the guard and the write.
			<-guardPassed
		}
		w.run(t, december, ctx, rent)
		m.Arrive()
		return "writer"
	})

	return raceOutcome{
		status:       statuses[0],
		deleted:      f.isDeleted(t, rent),
		decemberRows: f.count2(t, `SELECT count(*) FROM allocations WHERE category_id = ?1 AND year_month = '2026-12'`, rent),
	}
}

func (f fixture) count2(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := f.tdb.Pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s -> %v", sql, err)
	}
	return n
}

// Whichever of the delete and the writer takes the lock first, the other sees
// it: either the delete is refused (December holds an allocation) or the writer
// finds the Category not live and writes nothing. Never both.
func TestADeleteRacingAnAllocationWriteForAnotherPeriodNeverLeavesBoth(t *testing.T) {
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			for round := range 3 {
				f := newFixture(t)
				got := f.runInUseRace(t, w, false)
				if got.broken() {
					t.Fatalf("round %d: a deleted Category holds an allocation in another Period: %+v", round, got)
				}
				if got.status != "204" && got.status != "409 CATEGORY_IN_USE" {
					t.Errorf("round %d: the delete answered %q, want 204 or 409 CATEGORY_IN_USE", round, got.status)
				}
				if (got.status == "204") != got.deleted {
					t.Errorf("round %d: the delete answered %q but deleted = %v", round, got.status, got.deleted)
				}
			}
		})
	}
}

// The red proof, kept: the same scenarios against a delete whose guard and write
// are separate autocommitted statements leave a deleted Category holding
// December's allocation. If this ever stops failing the guard, the transaction is
// no longer what holds the rule and the handler needs a rethink, not a quiet
// deletion.
func TestADeleteWithoutATransactionLosesTheRace(t *testing.T) {
	for _, w := range writers {
		t.Run(w.name, func(t *testing.T) {
			f := newFixture(t)
			got := f.runInUseRace(t, w, true)
			if !got.broken() {
				t.Errorf("outcome = %+v: the unserialised delete was expected to delete a Category that December holds an allocation for", got)
			}
		})
	}
}

// After a committed delete a writer adds nothing to the deleted Category: a
// first read of December carries every other Category forward but not it, and an
// allocation write for it is refused as not live.
func TestAWriterAfterTheDeleteAddsNothingToTheDeletedCategory(t *testing.T) {
	t.Run("the carry-forward of a first read copies nothing", func(t *testing.T) {
		f := newFixture(t)
		_, ctx := f.member(t, "Home", "a@example.com")
		rent, food := newID(t), newID(t)
		assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
		assertCreated(t, f.create(ctx, t, food, "Food", api.Daily, ptr("1000")))
		assertDeleted(t, f.del(ctx, t, rent))

		december := budget.New(budget.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: func() time.Time { return decemberNoon }})
		if _, err := december.GetBudget(ctx, api.GetBudgetRequestObject{}); err != nil {
			t.Fatalf("GetBudget: %v", err)
		}
		if v := f.allocations(t); v != "2026-11 Food 1000.0000; 2026-11 Rent 3000000.0000; 2026-12 Food 1000.0000" {
			t.Errorf("allocations = %q: December must carry Food and not the deleted Category", v)
		}
	})

	t.Run("an allocation write is refused as not live", func(t *testing.T) {
		f := newFixture(t)
		_, ctx := f.member(t, "Home", "a@example.com")
		rent := newID(t)
		assertCreated(t, f.create(ctx, t, rent, "Rent", api.Commitment, ptr("3000000")))
		assertDeleted(t, f.del(ctx, t, rent))

		resp, err := f.budget.UpdateBudget(ctx, api.UpdateBudgetRequestObject{Body: &api.UpdateBudgetJSONRequestBody{
			Allocations: &[]api.AllocationChange{{CategoryId: rent, Allocation: amount(ptr("1"))}},
		}})
		if err != nil {
			t.Fatalf("UpdateBudget: %v", err)
		}
		bad, is := resp.(api.UpdateBudget400JSONResponse)
		if !is || bad.Code != api.VALIDATION || fmt.Sprint(*bad.Args) != "map[field:category_id rule:invalid]" {
			t.Errorf("UpdateBudget = %#v, want 400 VALIDATION {category_id, invalid}", resp)
		}
		if got := f.allocations(t); got != "2026-11 Rent 3000000.0000" {
			t.Errorf("allocations = %q, want only the original", got)
		}
	})
}
