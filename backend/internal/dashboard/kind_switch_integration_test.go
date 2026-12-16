package dashboard_test

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
	"github.com/kerti/afloat/backend/internal/category"
)

// #312: switching a Category's Kind re-reads every Period at once, the past
// ones included, and switching back restores every figure byte for byte. The
// fixture is static, so this test drives the real PATCH /categories/{id}
// handler over the fixture's past-Periods Household and reads the dashboard
// before, between and after.

func (f fixture) switchKind(t *testing.T, h seeded, id uuid.UUID, to api.Bucket) {
	t.Helper()
	handlers := category.New(category.Deps{Querier: f.tdb.Queries, Beginner: f.tdb.Pool, Now: f.clock.now})
	resp, err := handlers.UpdateCategory(h.ctx, api.UpdateCategoryRequestObject{Id: id, Body: &api.UpdateCategoryJSONRequestBody{Bucket: &to}})
	if err != nil {
		t.Fatalf("UpdateCategory: %v", err)
	}
	if _, ok := resp.(api.UpdateCategory200JSONResponse); !ok {
		t.Fatalf("UpdateCategory = %#v, want 200", resp)
	}
}

// readBytes is the dashboard's answer for a Period ("" is the current one), as
// the bytes the server sends.
func (f fixture) readBytes(t *testing.T, h seeded, period string) []byte {
	t.Helper()
	var query api.GetDashboardParams
	if period != "" {
		query.Period = &period
	}
	resp, err := f.handlers.GetDashboard(h.ctx, api.GetDashboardRequestObject{Params: query})
	if err != nil {
		t.Fatalf("GetDashboard(%q): %v", period, err)
	}
	rec := httptest.NewRecorder()
	if err := resp.VisitGetDashboardResponse(rec); err != nil || rec.Code != 200 {
		t.Fatalf("GetDashboard(%q) = %d %v, want 200", period, rec.Code, err)
	}
	return rec.Body.Bytes()
}

func decodeWire(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func TestASwitchOfKindReReadsEveryPeriodAndSwitchingBackRestoresThemExactly(t *testing.T) {
	f := newFixture(t)
	var h seeded
	for _, s := range f.seed(t, loadFixture(t)) {
		if strings.HasPrefix(s.spec.Name, "Past Periods") {
			h = s
		}
	}
	if h.householdID == uuid.Nil {
		t.Fatal("the fixture has no past-Periods Household")
	}
	f.clock.set(t, "2026-11-14T10:00:00+07:00")
	rent, gym := uuid.Nil, uuid.Nil
	for id, key := range h.categoryKeys {
		switch key {
		case "rent":
			rent = uuid.MustParse(id)
		case "gym":
			gym = uuid.MustParse(id)
		}
	}

	periods := []string{"", "2026-10", "2026-08", "2026-06"}
	before := map[string][]byte{}
	for _, p := range periods {
		before[p] = f.readBytes(t, h, p)
	}
	rowsBefore := f.scan(t, `SELECT (SELECT coalesce(group_concat(j, ';' ORDER BY id), '') FROM expenses_j) || '|' || (SELECT coalesce(group_concat(a.j, ';' ORDER BY year_month, category_id), '') FROM allocations_j a)`)

	// Rent, a Commitment, becomes Daily.
	f.switchKind(t, h, rent, api.Daily)
	for _, p := range periods {
		if bytes.Equal(before[p], f.readBytes(t, h, p)) {
			t.Errorf("period %q: a switch left the answer as it was", p)
		}
	}
	// October: Rent's allocation (2.000.000) leaves the Commitments Budget and the
	// pool takes it back, its Expenses join the daily spend, and the Gym, which has
	// an October Expense but no allocation, is listed at zero (ruling 5).
	oct := decodeWire(t, f.readBytes(t, h, "2026-10"))
	outcome := oct["outcome"].(map[string]any)
	if outcome["daily_pool"] != "6000000.0000" {
		t.Errorf("October daily_pool = %v, want 6000000.0000 (the 2.000.000 allocation freed into the pool)", outcome["daily_pool"])
	}
	// 4.200.000 of daily spend before, plus Rent's October Expense (2.000.000).
	if got := outcome["settled_spend"]; got != "6200000.0000" {
		t.Errorf("October settled_spend = %v, want 6200000.0000", got)
	}
	items := oct["commitments"].(map[string]any)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["category_id"] != gym.String() {
		t.Errorf("October commitments = %v, want only the Gym", items)
	}

	// The records were never rewritten: only the one column moved.
	if rowsAfter := f.scan(t, `SELECT (SELECT coalesce(group_concat(j, ';' ORDER BY id), '') FROM expenses_j) || '|' || (SELECT coalesce(group_concat(a.j, ';' ORDER BY year_month, category_id), '') FROM allocations_j a)`); rowsAfter != rowsBefore {
		t.Errorf("a switch rewrote an Expense or an allocation:\n%s\n%s", rowsBefore, rowsAfter)
	}

	// Undo is switching back: every Period reads exactly as it did.
	f.switchKind(t, h, rent, api.Commitment)
	for _, p := range periods {
		if after := f.readBytes(t, h, p); !bytes.Equal(before[p], after) {
			t.Errorf("period %q after switching back:\nbefore %s\nafter  %s", p, before[p], after)
		}
	}

	// And the other way: a Daily Category becomes a Commitment and back.
	food := uuid.Nil
	for id, key := range h.categoryKeys {
		if key == "food" {
			food = uuid.MustParse(id)
		}
	}
	f.switchKind(t, h, food, api.Commitment)
	for _, p := range periods {
		if bytes.Equal(before[p], f.readBytes(t, h, p)) && p != "2026-06" {
			t.Errorf("period %q: switching Food to a Commitment changed nothing", p)
		}
	}
	f.switchKind(t, h, food, api.Daily)
	for _, p := range periods {
		if after := f.readBytes(t, h, p); !bytes.Equal(before[p], after) {
			t.Errorf("period %q after switching Food back differs", p)
		}
	}
}
