package expense_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
)

// GET /expenses?category_id=&pocket_id=&period= (#192, PRD E11) against a real
// SQLite file, at the handler. A value that is not a UUID is the binder's
// (`VALIDATION {category_id | pocket_id, invalid}`) and a `period` not shaped
// YYYY-MM is the contract's pattern; both are proven through the router in the
// conformance suite (contract/conformance/cases/expenses-filter.yaml).

// filterWorld is one Household with a period_start_day of 25, two Pockets and two
// Categories, and nine live Expenses (plus a deleted one and another
// Household's), laid out so that every filter and every Period edge is told
// apart. With a start day of 25 the Periods are:
//
//	2026-09: 25 Sep to 24 Oct     2026-10: 25 Oct to 24 Nov
//	2026-11: 25 Nov to 24 Dec     2026-12: 25 Dec to 24 Jan
type filterWorld struct {
	f               fixture
	ctx             context.Context
	household       uuid.UUID
	p1, p2          uuid.UUID
	c1, c2          uuid.UUID
	foreignCategory uuid.UUID
	foreignPocket   uuid.UUID
	byName          map[string]uuid.UUID
	otherHousehold  uuid.UUID
}

// Rows, newest first (every one has its own date, so the order is the date's):
//
//	e9  2027-03-01  c1 p2   future-dated, Period 2027-02
//	e8  2026-12-25  c1 p1   first day of 2026-12
//	e7  2026-12-24  c1 p1   LAST day of 2026-11
//	e5  2026-11-30  c2 p2   2026-11
//	e6  2026-11-26  --  p1  2026-11, uncategorised
//	e1  2026-11-25  c1 p1   FIRST day of 2026-11
//	e2  2026-11-24  c1 p2   LAST day of 2026-10
//	e3  2026-10-25  c1 p1   FIRST day of 2026-10
//	e4  2026-10-24  c2 p1   LAST day of 2026-09
func newFilterWorld(t *testing.T) filterWorld {
	t.Helper()
	f := newFixture(t)
	household, p1, ctx := f.member(t, "Home", "a@example.com")
	f.exec(t, `UPDATE households SET period_start_day = 25 WHERE id = ?1`, household)
	p2 := f.tdb.CreatePocket(t, household, "Card")
	c1 := f.tdb.CreateCategory(t, household, "Food", "daily")
	c2 := f.tdb.CreateCategory(t, household, "Rent", "commitment")

	w := filterWorld{f: f, ctx: ctx, household: household, p1: p1, p2: p2, c1: c1, c2: c2, byName: map[string]uuid.UUID{}}
	rows := []struct {
		name, on string
		cat      uuid.UUID
		pocket   uuid.UUID
	}{
		{"e1", "2026-11-25", c1, p1},
		{"e2", "2026-11-24", c1, p2},
		{"e3", "2026-10-25", c1, p1},
		{"e4", "2026-10-24", c2, p1},
		{"e5", "2026-11-30", c2, p2},
		{"e6", "2026-11-26", uuid.Nil, p1},
		{"e7", "2026-12-24", c1, p1},
		{"e8", "2026-12-25", c1, p1},
		{"e9", "2027-03-01", c1, p2},
	}
	for i, r := range rows {
		id := sid(i + 1)
		w.byName[r.name] = id
		f.insert(t, household, r.pocket, seed{id: id, occurredOn: r.on, capturedAt: "2026-11-23T05:00:00Z", category: r.cat})
	}
	// A deleted row that matches every filter below, and another Household's
	// rows on their own Category and Pocket.
	f.insert(t, household, p1, seed{id: sid(90), occurredOn: "2026-11-26", capturedAt: "2026-11-23T06:00:00Z", category: c1, deleted: true})
	other := f.tdb.CreateHousehold(t, "Elsewhere")
	w.foreignPocket = f.tdb.CreatePocket(t, other, "Theirs")
	w.foreignCategory = f.tdb.CreateCategory(t, other, "Theirs", "daily")
	f.insert(t, other, w.foreignPocket, seed{id: sid(91), occurredOn: "2026-11-26", capturedAt: "2026-11-23T06:00:00Z", category: w.foreignCategory})

	w.otherHousehold = other
	return w
}

// want names rows in the order given.
func (w filterWorld) want(names ...string) []uuid.UUID {
	out := make([]uuid.UUID, 0, len(names))
	for _, n := range names {
		out = append(out, w.byName[n])
	}
	return out
}

func (w filterWorld) page(t *testing.T, p api.ListExpensesParams) api.ExpenseList {
	t.Helper()
	if p.Limit == nil {
		p.Limit = ptr(100)
	}
	resp := w.f.binResp(w.ctx, t, p)
	assertStatus(t, resp, "200")
	return api.ExpenseList(resp.(api.ListExpenses200JSONResponse))
}

// walk reads every page of the filtered list at the given size.
func (w filterWorld) walk(t *testing.T, p api.ListExpensesParams, limit int) (rows []uuid.UUID, pages []int) {
	t.Helper()
	p.Limit = &limit
	for n := 1; ; n++ {
		page := w.page(t, p)
		rows = append(rows, ids(page)...)
		pages = append(pages, len(page.Items))
		if page.Next == nil {
			return rows, pages
		}
		if n > 100 {
			t.Fatal("paging does not end")
		}
		p.After = page.Next
	}
}

func TestEachFilterAloneKeepsOnlyTheRowsThatMatchIt(t *testing.T) {
	w := newFilterWorld(t)

	for name, tc := range map[string]struct {
		p    api.ListExpensesParams
		want []string
	}{
		"no filter":   {api.ListExpensesParams{}, []string{"e9", "e8", "e7", "e5", "e6", "e1", "e2", "e3", "e4"}},
		"category c1": {api.ListExpensesParams{CategoryId: idPtr(w.c1)}, []string{"e9", "e8", "e7", "e1", "e2", "e3"}},
		"category c2": {api.ListExpensesParams{CategoryId: idPtr(w.c2)}, []string{"e5", "e4"}},
		"pocket p1":   {api.ListExpensesParams{PocketId: idPtr(w.p1)}, []string{"e8", "e7", "e6", "e1", "e3", "e4"}},
		"pocket p2":   {api.ListExpensesParams{PocketId: idPtr(w.p2)}, []string{"e9", "e5", "e2"}},
		// 2026-11 is 25 Nov to 24 Dec, both ends in: e1 is its first day and e7
		// its last, and the deleted row of the 26th is not there.
		"period 2026-11": {api.ListExpensesParams{Period: ptr("2026-11")}, []string{"e7", "e5", "e6", "e1"}},
		// 25 Oct to 24 Nov: e2 is the last day, e3 the first.
		"period 2026-10": {api.ListExpensesParams{Period: ptr("2026-10")}, []string{"e2", "e3"}},
		"period 2026-09": {api.ListExpensesParams{Period: ptr("2026-09")}, []string{"e4"}},
		"period 2026-12": {api.ListExpensesParams{Period: ptr("2026-12")}, []string{"e8"}},
	} {
		page := w.page(t, tc.p)
		if got, want := ids(page), w.want(tc.want...); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
		if page.Next != nil {
			t.Errorf("%s: a short list carries next", name)
		}
		// The filter hides nothing from the figure: the count is the Household's.
		if uncount(page) != 1 {
			t.Errorf("%s: uncategorised_count = %d, want 1 whatever the filter", name, uncount(page))
		}
	}
}

func TestTheFiltersCombine(t *testing.T) {
	w := newFilterWorld(t)

	for name, tc := range map[string]struct {
		p    api.ListExpensesParams
		want []string
	}{
		"category and pocket":           {api.ListExpensesParams{CategoryId: idPtr(w.c1), PocketId: idPtr(w.p1)}, []string{"e8", "e7", "e1", "e3"}},
		"category and period":           {api.ListExpensesParams{CategoryId: idPtr(w.c1), Period: ptr("2026-11")}, []string{"e7", "e1"}},
		"pocket and period":             {api.ListExpensesParams{PocketId: idPtr(w.p2), Period: ptr("2026-11")}, []string{"e5"}},
		"all three":                     {api.ListExpensesParams{CategoryId: idPtr(w.c1), PocketId: idPtr(w.p1), Period: ptr("2026-10")}, []string{"e3"}},
		"all three, no row matches":     {api.ListExpensesParams{CategoryId: idPtr(w.c2), PocketId: idPtr(w.p1), Period: ptr("2026-11")}, nil},
		"uncategorised and pocket":      {api.ListExpensesParams{Uncategorised: ptr(true), PocketId: idPtr(w.p1)}, []string{"e6"}},
		"uncategorised and pocket 2":    {api.ListExpensesParams{Uncategorised: ptr(true), PocketId: idPtr(w.p2)}, nil},
		"uncategorised and period":      {api.ListExpensesParams{Uncategorised: ptr(true), Period: ptr("2026-11")}, []string{"e6"}},
		"uncategorised, other period":   {api.ListExpensesParams{Uncategorised: ptr(true), Period: ptr("2026-10")}, nil},
		"uncategorised, pocket, period": {api.ListExpensesParams{Uncategorised: ptr(true), PocketId: idPtr(w.p1), Period: ptr("2026-11")}, []string{"e6"}},
		"uncategorised false is absent": {api.ListExpensesParams{Uncategorised: ptr(false), CategoryId: idPtr(w.c2)}, []string{"e5", "e4"}},
	} {
		page := w.page(t, tc.p)
		got, want := ids(page), w.want(tc.want...)
		if len(got) != len(want) || (len(want) > 0 && !slices.Equal(got, want)) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
		if page.Items == nil {
			t.Errorf("%s: items is null, want an array", name)
		}
	}
}

// A period_start_day change re-cuts every Period at once, as the dashboard's
// does: the window is the Household's current one, not the one a row was written
// under.
func TestThePeriodWindowFollowsTheHouseholdsCurrentStartDay(t *testing.T) {
	w := newFilterWorld(t)
	w.f.exec(t, `UPDATE households SET period_start_day = 1 WHERE id = ?1`, w.household)

	page := w.page(t, api.ListExpensesParams{Period: ptr("2026-11")})
	if got, want := ids(page), w.want("e5", "e6", "e1", "e2"); !slices.Equal(got, want) {
		t.Errorf("2026-11 under a start day of 1 = %v, want %v", got, want)
	}
}

// The day-keyed page subquery carries the filter, so limit counts days that have
// a matching Expense. Newest days belong to another Category, so a subquery that
// ignored the filter would spend its days on them and answer an empty first page.
func TestPagingAcrossABoundaryWithAFilter(t *testing.T) {
	f := newFixture(t)
	household, pocket, ctx := f.member(t, "Home", "a@example.com")
	food := f.tdb.CreateCategory(t, household, "Food", "daily")
	other := f.tdb.CreateCategory(t, household, "Rent", "commitment")
	card := f.tdb.CreatePocket(t, household, "Card")

	// Eight days of the other Category, newest. Then six of Food's days, the
	// middle one holding three rows, with a Card row on every second one.
	n := 1
	for d := 20; d >= 13; d-- {
		f.insert(t, household, pocket, seed{id: sid(n), occurredOn: fmt.Sprintf("2026-11-%02d", d), capturedAt: "2026-11-23T05:00:00Z", category: other})
		n++
	}
	var foodRows []uuid.UUID
	foodDays := []string{"2026-11-12", "2026-11-11", "2026-11-10", "2026-11-09", "2026-11-08", "2026-11-07"}
	for i, day := range foodDays {
		rows := 1
		if i == 2 {
			rows = 3
		}
		for r := 0; r < rows; r++ {
			f.insert(t, household, pocket, seed{id: sid(n), occurredOn: day, occurredTime: fmt.Sprintf("1%d:00", r), capturedAt: "2026-11-23T05:00:00Z", category: food})
			foodRows = append(foodRows, sid(n))
			n++
		}
		if i%2 == 1 {
			f.insert(t, household, card, seed{id: sid(n), occurredOn: day, capturedAt: "2026-11-23T05:00:00Z", category: other})
			n++
		}
	}
	w := filterWorld{f: f, ctx: ctx}

	// The whole filtered list, in the list's order: newest day first and, within
	// day 10, the latest time first.
	whole := w.page(t, api.ListExpensesParams{CategoryId: idPtr(food)})
	if len(ids(whole)) != len(foodRows) {
		t.Fatalf("the filtered list holds %d rows, want %d: %v", len(ids(whole)), len(foodRows), ids(whole))
	}
	for _, e := range whole.Items {
		if e.CategoryId == nil || *e.CategoryId != food {
			t.Fatalf("%v is not Food's", e.Id)
		}
	}

	for _, limit := range []int{1, 2, 3, 4, 7} {
		rows, pages := w.walk(t, api.ListExpensesParams{CategoryId: idPtr(food)}, limit)
		if !slices.Equal(rows, ids(whole)) {
			t.Errorf("limit %d: walked %v, want %v", limit, rows, ids(whole))
		}
		// Every page but the last is full: nothing is wasted on a day of rows the
		// filter excluded.
		for i, got := range pages[:len(pages)-1] {
			if got != limit {
				t.Errorf("limit %d: page %d holds %d rows, want %d (pages %v)", limit, i+1, got, limit, pages)
			}
		}
	}

	// The same walk under two filters, and under the uncategorised list's
	// own statement (Pocket and Period beside it).
	cardOnly, _ := w.walk(t, api.ListExpensesParams{PocketId: idPtr(card)}, 1)
	if len(cardOnly) != 3 {
		t.Errorf("Card rows = %d, want 3", len(cardOnly))
	}
	both, _ := w.walk(t, api.ListExpensesParams{CategoryId: idPtr(food), PocketId: idPtr(pocket), Period: ptr("2026-11")}, 2)
	if !slices.Equal(both, ids(whole)) {
		t.Errorf("category, pocket and period walked %v, want %v", both, ids(whole))
	}
}

func TestUncategorisedWithAPocketPagesOverItsOwnDays(t *testing.T) {
	f := newFixture(t)
	household, pocket, ctx := f.member(t, "Home", "a@example.com")
	card := f.tdb.CreatePocket(t, household, "Card")
	food := f.tdb.CreateCategory(t, household, "Food", "daily")

	n := 1
	for d := 20; d >= 15; d-- { // newest: Pocket rows that are categorised
		f.insert(t, household, card, seed{id: sid(n), occurredOn: fmt.Sprintf("2026-11-%02d", d), capturedAt: "2026-11-23T05:00:00Z", category: food})
		n++
	}
	var want []uuid.UUID
	for d := 14; d >= 10; d-- {
		f.insert(t, household, card, seed{id: sid(n), occurredOn: fmt.Sprintf("2026-11-%02d", d), capturedAt: "2026-11-23T05:00:00Z"})
		want = append(want, sid(n))
		n++
		f.insert(t, household, pocket, seed{id: sid(n), occurredOn: fmt.Sprintf("2026-11-%02d", d), capturedAt: "2026-11-23T05:00:00Z"})
		n++
	}
	// The newest uncategorised days hold only a row of the other Pocket, so a day
	// lookup that ignored pocket_id would spend its days on them and answer short
	// or empty pages. Dated after the rows above, so they sort first.
	for d := 25; d >= 21; d-- {
		f.insert(t, household, pocket, seed{id: sid(n), occurredOn: fmt.Sprintf("2026-11-%02d", d), capturedAt: "2026-11-23T05:00:00Z"})
		n++
	}
	w := filterWorld{f: f, ctx: ctx}

	for _, limit := range []int{1, 2, 3} {
		rows, pages := w.walk(t, api.ListExpensesParams{Uncategorised: ptr(true), PocketId: idPtr(card)}, limit)
		if !slices.Equal(rows, want) {
			t.Errorf("limit %d: walked %v, want %v", limit, rows, want)
		}
		for i, got := range pages[:len(pages)-1] {
			if got != limit {
				t.Errorf("limit %d: page %d holds %d rows, want %d (pages %v)", limit, i+1, got, limit, pages)
			}
		}
	}
}

// The Period's window bounds the day lookup too, on both statements: days newer
// than the window (a future-dated row, the next Period) must not spend the page's
// days, or a page comes back short or empty. The Household's start day is 1, so
// 2026-11 is the whole of November.
func TestPagingWithAPeriodSpendsNoDaysOutsideTheWindow(t *testing.T) {
	for name, uncategorised := range map[string]bool{"every Expense": false, "uncategorised only": true} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			household, pocket, ctx := f.member(t, "Home", "a@example.com")
			food := f.tdb.CreateCategory(t, household, "Food", "daily")
			rowCategory := food
			if uncategorised {
				rowCategory = uuid.Nil
			}

			n := 1
			add := func(on string, rows int) (ids []uuid.UUID) {
				for r := 0; r < rows; r++ {
					f.insert(t, household, pocket, seed{id: sid(n), occurredOn: on, occurredTime: fmt.Sprintf("1%d:00", r), capturedAt: "2026-11-23T05:00:00Z", category: rowCategory})
					ids = append(ids, sid(n))
					n++
				}
				return ids
			}
			// Newer than the window.
			add("2027-03-01", 1)
			add("2026-12-25", 1)
			add("2026-12-01", 2)
			// The window, newest first; the busiest day is read whole.
			var want []uuid.UUID
			for _, d := range []struct {
				on   string
				rows int
			}{{"2026-11-30", 1}, {"2026-11-28", 2}, {"2026-11-15", 1}, {"2026-11-02", 3}, {"2026-11-01", 1}} {
				got := add(d.on, d.rows)
				// Within a day the later time is newer.
				slices.Reverse(got)
				want = append(want, got...)
			}
			// Older than the window.
			add("2026-10-31", 1)
			add("2026-10-01", 2)
			w := filterWorld{f: f, ctx: ctx}

			for _, limit := range []int{1, 2, 3} {
				p := api.ListExpensesParams{Period: ptr("2026-11")}
				if uncategorised {
					p.Uncategorised = ptr(true)
				}
				rows, pages := w.walk(t, p, limit)
				if !slices.Equal(rows, want) {
					t.Errorf("limit %d: walked %v, want exactly the window's rows %v", limit, rows, want)
				}
				for i, got := range pages[:len(pages)-1] {
					if got != limit {
						t.Errorf("limit %d: page %d holds %d rows, want %d (pages %v)", limit, i+1, got, limit, pages)
					}
				}
			}
		})
	}
}

// A cursor names a position in the order, so a page of one filter resumes under
// another without error (the list is only ever the whole list less some rows).
func TestACursorIsAcceptedUnderOtherFilters(t *testing.T) {
	w := newFilterWorld(t)
	first := w.page(t, api.ListExpensesParams{Limit: ptr(2)})
	if first.Next == nil {
		t.Fatal("no next")
	}
	page := w.page(t, api.ListExpensesParams{CategoryId: idPtr(w.c1), After: first.Next})
	// The cursor is after e8 (the second row), so e9 is not seen again.
	if got, want := ids(page), w.want("e7", "e1", "e2", "e3"); !slices.Equal(got, want) {
		t.Errorf("resumed = %v, want %v", got, want)
	}
}

// A well-formed id that names nothing of the caller's Household, another
// Household's included, is an empty list and never that Household's rows, and
// never an error or a 404.
func TestAnIdOfNoCategoryOrPocketOfTheHouseholdIsAnEmptyList(t *testing.T) {
	w := newFilterWorld(t)

	for name, p := range map[string]api.ListExpensesParams{
		"another Household's category":          {CategoryId: idPtr(w.foreignCategory)},
		"another Household's pocket":            {PocketId: idPtr(w.foreignPocket)},
		"an unknown category":                   {CategoryId: idPtr(uuid.MustParse("019212e0-0000-7000-8000-00000000ffff"))},
		"an unknown pocket":                     {PocketId: idPtr(uuid.MustParse("019212e0-0000-7000-8000-00000000fffe"))},
		"a nil uuid":                            {PocketId: idPtr(uuid.Nil)},
		"a foreign category with a real pocket": {CategoryId: idPtr(w.foreignCategory), PocketId: idPtr(w.p1)},
		"a foreign pocket, uncategorised":       {Uncategorised: ptr(true), PocketId: idPtr(w.foreignPocket)},
	} {
		page := w.page(t, p)
		if len(page.Items) != 0 || page.Next != nil {
			t.Errorf("%s: %s, want an empty list", name, wire(t, page))
		}
		if page.Items == nil {
			t.Errorf("%s: items is null, want []", name)
		}
	}

	// And the other Household reads its own rows with its own ids, so the empty
	// answers above are the filter's and not the fixture's.
	other := w.f.userIn(t, w.otherHousehold, "b@example.com")
	resp := w.f.binResp(other, t, api.ListExpensesParams{CategoryId: idPtr(w.foreignCategory), Limit: ptr(100)})
	assertStatus(t, resp, "200")
	if got := ids(api.ExpenseList(resp.(api.ListExpenses200JSONResponse))); !slices.Equal(got, []uuid.UUID{sid(91)}) {
		t.Errorf("the other Household's own filter = %v, want its one row", got)
	}
}

func TestAnInactiveOrDeletedCategoryOrPocketStillFilters(t *testing.T) {
	w := newFilterWorld(t)
	w.f.exec(t, `UPDATE categories SET active = 0 WHERE id = ?1`, w.c2)
	w.f.exec(t, `UPDATE pockets SET active = 0 WHERE id = ?1`, w.p2)

	if got, want := ids(w.page(t, api.ListExpensesParams{CategoryId: idPtr(w.c2)})), w.want("e5", "e4"); !slices.Equal(got, want) {
		t.Errorf("inactive category = %v, want %v", got, want)
	}
	if got, want := ids(w.page(t, api.ListExpensesParams{PocketId: idPtr(w.p2)})), w.want("e9", "e5", "e2"); !slices.Equal(got, want) {
		t.Errorf("inactive pocket = %v, want %v", got, want)
	}
}

// The Period is a filter, not the dashboard's lookup: a Period with nothing in
// it, one in the future and one before the first Budget are all empty, never
// refused.
func TestAPeriodWithNothingInItIsEmptyNotRefused(t *testing.T) {
	w := newFilterWorld(t)
	for _, label := range []string{"2026-08", "2031-01", "0001-01", "9999-12"} {
		page := w.page(t, api.ListExpensesParams{Period: ptr(label)})
		if len(page.Items) != 0 {
			t.Errorf("%s: %s, want empty", label, wire(t, page))
		}
	}
	// A future-dated Expense is in its own Period.
	if got, want := ids(w.page(t, api.ListExpensesParams{Period: ptr("2027-02")})), w.want("e9"); !slices.Equal(got, want) {
		t.Errorf("2027-02 = %v, want %v", got, want)
	}
}

func TestARefundIsFilteredLikeAnyOtherRow(t *testing.T) {
	w := newFilterWorld(t)
	w.f.exec(t, `UPDATE expenses SET amount = money(-25000) WHERE id = ?1`, w.byName["e1"])
	if got, want := ids(w.page(t, api.ListExpensesParams{CategoryId: idPtr(w.c1), Period: ptr("2026-11")})), w.want("e7", "e1"); !slices.Equal(got, want) {
		t.Errorf("= %v, want %v", got, want)
	}
}

func TestTheFilterConflictsAreValidation(t *testing.T) {
	w := newFilterWorld(t)
	cat, pocket := idPtr(w.c1), idPtr(w.p1)

	for name, tc := range map[string]struct {
		p    api.ListExpensesParams
		want string
	}{
		"category beside uncategorised":          {api.ListExpensesParams{CategoryId: cat, Uncategorised: ptr(true)}, "VALIDATION category_id invalid"},
		"category beside uncategorised and more": {api.ListExpensesParams{CategoryId: cat, PocketId: pocket, Period: ptr("2026-11"), Uncategorised: ptr(true)}, "VALIDATION category_id invalid"},
		"category beside uncategorised=false":    {api.ListExpensesParams{CategoryId: cat, Uncategorised: ptr(false)}, "200"},
		"a period not shaped YYYY-MM":            {api.ListExpensesParams{Period: ptr("2026-13")}, "VALIDATION period pattern"},
		"a period with no month":                 {api.ListExpensesParams{Period: ptr("2026")}, "VALIDATION period pattern"},
		"an empty period":                        {api.ListExpensesParams{Period: ptr("")}, "VALIDATION period pattern"},
		"a period with a day":                    {api.ListExpensesParams{Period: ptr("2026-11-01")}, "VALIDATION period pattern"},

		"the bin beside a category":      {api.ListExpensesParams{Deleted: ptr(true), CategoryId: cat}, "VALIDATION category_id invalid"},
		"the bin beside a pocket":        {api.ListExpensesParams{Deleted: ptr(true), PocketId: pocket}, "VALIDATION pocket_id invalid"},
		"the bin beside a period":        {api.ListExpensesParams{Deleted: ptr(true), Period: ptr("2026-11")}, "VALIDATION period invalid"},
		"the bin beside every filter":    {api.ListExpensesParams{Deleted: ptr(true), CategoryId: cat, PocketId: pocket, Period: ptr("2026-11"), Uncategorised: ptr(true)}, "VALIDATION category_id invalid"},
		"the bin, a pocket and uncat":    {api.ListExpensesParams{Deleted: ptr(true), PocketId: pocket, Uncategorised: ptr(true)}, "VALIDATION pocket_id invalid"},
		"the bin, a bad cursor first":    {api.ListExpensesParams{Deleted: ptr(true), CategoryId: cat, After: ptr("garbage")}, "VALIDATION after invalid"},
		"deleted=false is the live list": {api.ListExpensesParams{Deleted: ptr(false), CategoryId: cat}, "200"},
		"a bad cursor beside filters":    {api.ListExpensesParams{CategoryId: cat, After: ptr("garbage")}, "VALIDATION after invalid"},
	} {
		if got := status(w.f.binResp(w.ctx, t, tc.p)); got != tc.want {
			t.Errorf("%s: answered %s, want %s", name, got, tc.want)
		}
	}
}

// The Recycle Bin stays unfiltered and still lists the Household's deleted rows.
func TestTheBinIsStillTheWholeBin(t *testing.T) {
	w := newFilterWorld(t)
	page := w.page(t, api.ListExpensesParams{Deleted: ptr(true)})
	if got := ids(page); !slices.Equal(got, []uuid.UUID{sid(90)}) {
		t.Errorf("bin = %v, want the one deleted row", got)
	}
}
