package expense_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/api"
)

// GET /expenses?q= (#309, PRD E12) against a real SQLite file, at the handler.
// The router's side (an empty `q=`, the wire shape of a refusal, another
// Household) is proven in contract/conformance/cases/expenses-search.yaml.

// searchWorld is one Household, two Users (Alice, who is the caller, and Bob),
// two Pockets, two Categories, and Expenses whose texts and amounts are laid out
// so that each searchable field, and each way of not matching, is told apart.
// Every row has its own day, so the order is the date's:
//
//	s1  2026-11-30  Food  Cash  "Nasi goreng"             25000    joint
//	s2  2026-11-29  Rent  Dana  (none)                   -50000    joint, a refund
//	s3  2026-11-28  --    Cash  "Order 50000 ref"         12000    joint
//	s4  2026-11-27  Food  Cash  (none)                    50000    sole_owner, Bob
//	s5  2026-11-26  Food  Dana  "Cafe" + combining accent 500000   joint
//	s6  2026-11-25  Rent  Cash  "CAF" + capital E-acute   50000.5  joint
//	s7  2026-10-20  Food  Cash  "100% organic_ok"         1        joint
//	s8  2026-10-19  --    Dana  (none)                    7        sole_owner, Alice
//
// Periods start on the 1st, so s1 to s6 are 2026-11 and s7, s8 are 2026-10. s3
// and s8 have no Category, which is the uncategorised_count of 2 every answer
// carries. The Household also has a deleted Expense, and another Household an
// Expense, that match what the live ones do.
type searchWorld struct {
	filterWorld
	alice, bob uuid.UUID
	food, rent uuid.UUID
	cash, dana uuid.UUID
}

func newSearchWorld(t *testing.T) searchWorld {
	t.Helper()
	f := newFixture(t)
	household, cash, ctx := f.member(t, "Home", "alice@example.com")
	f.exec(t, `UPDATE households SET period_start_day = 1 WHERE id = ?1`, household)
	alice := mustUser(t, f)
	f.exec(t, `UPDATE users SET user_display_name = 'Alice' WHERE id = ?1`, alice)
	bob := f.tdb.CreateUser(t, household, "bob@example.com", "Bob")
	dana := f.tdb.CreatePocket(t, household, "Dana")
	food := f.tdb.CreateCategory(t, household, "Food", "daily")
	rent := f.tdb.CreateCategory(t, household, "Rent", "commitment")

	w := searchWorld{
		filterWorld: filterWorld{f: f, ctx: ctx, household: household, p1: cash, p2: dana, c1: food, c2: rent, byName: map[string]uuid.UUID{}},
		alice:       alice, bob: bob, food: food, rent: rent, cash: cash, dana: dana,
	}
	rows := []struct {
		name, on, amount, desc string
		cat, pocket, owner     uuid.UUID
	}{
		{"s1", "2026-11-30", "25000", "Nasi goreng", food, cash, uuid.Nil},
		{"s2", "2026-11-29", "-50000", "", rent, dana, uuid.Nil},
		{"s3", "2026-11-28", "12000", "Order 50000 ref", uuid.Nil, cash, uuid.Nil},
		{"s4", "2026-11-27", "50000", "", food, cash, bob},
		// s5 is "Cafe" and a combining acute (decomposed), so its ASCII letters
		// fold and "CAFE" finds it; s6 is a precomposed capital E-acute, which
		// LOWER leaves alone, so "CAFE" does not.
		{"s5", "2026-11-26", "500000", "Cafe\u0301 au lait", food, dana, uuid.Nil},
		{"s6", "2026-11-25", "50000.5", "CAF\u00c9", rent, cash, uuid.Nil},
		{"s7", "2026-10-20", "1", "100% organic_ok", food, cash, uuid.Nil},
		{"s8", "2026-10-19", "7", "", uuid.Nil, dana, alice},
	}
	for i, r := range rows {
		id := sid(i + 1)
		w.byName[r.name] = id
		var desc, cat, owner any
		ownership := "joint"
		if r.desc != "" {
			desc = r.desc
		}
		if r.cat != uuid.Nil {
			cat = r.cat
		}
		if r.owner != uuid.Nil {
			owner, ownership = r.owner, "sole_owner"
		}
		f.exec(t, `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, category_id, description, ownership, owner_user_id, created_at, updated_at) VALUES (?1, ?2, ?3, '2026-11-23T05:00:00.000Z', money(?4), 'IDR', ?5, ?6, ?7, ?8, ?9, '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
			id, household, r.on, r.amount, r.pocket, cat, desc, ownership, owner)
	}
	// Another Household's rows, which match what the caller's do, and a deleted
	// row of the caller's own that matches too.
	other := f.tdb.CreateHousehold(t, "Elsewhere")
	op, oc := f.tdb.CreatePocket(t, other, "Cash"), f.tdb.CreateCategory(t, other, "Food", "daily")
	f.exec(t, `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, category_id, description, created_at, updated_at) VALUES (?1, ?2, '2026-11-30', '2026-11-23T05:00:00.000Z', money(50000), 'IDR', ?3, ?4, 'Nasi 50000 food cash', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
		sid(91), other, op, oc)
	f.exec(t, `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, category_id, description, deleted_at, created_at, updated_at) VALUES (?1, ?2, '2026-11-30', '2026-11-23T05:00:00.000Z', money(50000), 'IDR', ?3, ?4, 'Nasi 50000 food cash', '2026-11-25T00:00:00.000Z', '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
		sid(90), household, cash, food)
	w.otherHousehold = other
	w.foreignCategory = oc
	return w
}

func (w searchWorld) search(t *testing.T, q string, more ...func(*api.ListExpensesParams)) api.ExpenseList {
	t.Helper()
	p := api.ListExpensesParams{Q: &q}
	for _, m := range more {
		m(&p)
	}
	return w.page(t, p)
}

func (w searchWorld) found(t *testing.T, q string, want ...string) {
	t.Helper()
	page := w.search(t, q)
	if got, want := ids(page), w.want(want...); len(got) != len(want) || (len(want) > 0 && !slices.Equal(got, want)) {
		t.Errorf("q=%q: %v, want %v", q, got, want)
	}
	if page.Items == nil {
		t.Errorf("q=%q: items is null, want an array", q)
	}
	if page.Next != nil {
		t.Errorf("q=%q: a short list carries next", q)
	}
	// A search hides nothing from the figure: the count is the Household's.
	if uncount(page) != 2 {
		t.Errorf("q=%q: uncategorised_count = %d, want 2 whatever the search", q, uncount(page))
	}
}

func TestEachSearchedFieldMatches(t *testing.T) {
	w := newSearchWorld(t)

	w.found(t, "goreng", "s1")           // description
	w.found(t, "order", "s3")            // description, mid-text
	w.found(t, "Rent", "s2", "s6")       // the Category's name
	w.found(t, "dana", "s2", "s5", "s8") // the Pocket's name
	w.found(t, "bob", "s4")              // the owner's display name, a sole_owner row
	w.found(t, "ALICE", "s8")            // the caller's own is no different
	w.found(t, "organic_ok", "s7")
}

func TestTheFoldIsASCIIAndOnlyASCII(t *testing.T) {
	w := newSearchWorld(t)

	w.found(t, "NASI GORENG", "s1")
	w.found(t, "nAsI", "s1")
	w.found(t, "CAFE", "s5") // the ASCII part of s5's text folds
	// The documented limit: LOWER folds ASCII only, so s6's capital E-acute is
	// not the small one, and a search finds the capital's own text and nothing
	// else.
	w.found(t, "caf\u00c9", "s6")
	w.found(t, "caf\u00e9")
	w.found(t, "CAF\u00e9")
}

func TestDigitsMatchTheAmountInEitherSignAndTheTextThatHoldsThem(t *testing.T) {
	w := newSearchWorld(t)

	// 50000 is the refund s2, the text of s3 and the purchase s4. s5 is 500000
	// and s6 is 50000.5: neither is a whole 50000, and neither says it in text.
	w.found(t, "50000", "s2", "s3", "s4")
	w.found(t, " 50000 ", "s2", "s3", "s4")
	w.found(t, "050000", "s2", "s4") // leading zeros are no part of the amount, nor found in the text
	w.found(t, "25000", "s1")
	w.found(t, "500000", "s5")
	w.found(t, "7", "s8")
	w.found(t, "12000", "s3")
}

// An all-digit q is also text, so "100" finds the "100%" of a description.
func TestDigitsAreAlsoText(t *testing.T) {
	w := newSearchWorld(t)
	w.found(t, "100", "s7")
	// The amount 1 is s7's too, and 12000 is not 1.
	w.found(t, "1", "s7")
}

func TestDigitsThatCanBeNoAmountMatchNothingAndAreNotAnError(t *testing.T) {
	w := newSearchWorld(t)
	// Zero is no Expense's amount: what these find is the text that holds them.
	w.found(t, "0", "s3", "s7")
	w.found(t, "000", "s3")
	w.found(t, "1000000000000")              // 13 digits
	w.found(t, "99999999999999999999999999") // an int64 scaled by 10^4 could not hold it
	w.found(t, strings.Repeat("9", 100))
	// Leading zeros are no part of the amount, and 12 digits are.
	w.found(t, "0000000025000", "s1")
}

func TestAWildcardIsAnOrdinaryCharacter(t *testing.T) {
	w := newSearchWorld(t)
	w.found(t, "%", "s7")
	w.found(t, "_", "s7")
	w.found(t, "*")
	w.found(t, "100%", "s7")
	w.found(t, "n_s")
}

func TestAnEmptySearchIsNoSearch(t *testing.T) {
	w := newSearchWorld(t)
	all := []string{"s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8"}
	for _, q := range []string{"", " ", " \t\n ", "\u00a0\u3000"} {
		page := w.search(t, q)
		if got, want := ids(page), w.want(all...); !slices.Equal(got, want) {
			t.Errorf("q=%q: %v, want the whole list", q, got)
		}
	}
	// And an absent one.
	if got, want := ids(w.page(t, api.ListExpensesParams{})), w.want(all...); !slices.Equal(got, want) {
		t.Errorf("no q: %v, want the whole list", got)
	}
}

func TestACategoryLessExpenseIsFoundByItsDescription(t *testing.T) {
	w := newSearchWorld(t)
	// s3 has no Category and no owner: the joins to both must not drop it.
	w.found(t, "ref", "s3")
	w.found(t, "50000 ref", "s3")
}

func TestAnInactiveOrDeletedCategoryOrPocketStillNamesItsExpenses(t *testing.T) {
	w := newSearchWorld(t)
	w.f.exec(t, `UPDATE categories SET active = 0 WHERE id = ?1`, w.rent)
	w.f.exec(t, `UPDATE pockets SET active = 0, deleted_at = '2026-11-25T00:00:00.000Z' WHERE id = ?1`, w.dana)
	w.found(t, "rent", "s2", "s6")
	w.found(t, "dana", "s2", "s5", "s8")
}

func TestASearchCombinesWithTheFilters(t *testing.T) {
	w := newSearchWorld(t)
	cat := func(id uuid.UUID) func(*api.ListExpensesParams) {
		return func(p *api.ListExpensesParams) { p.CategoryId = idPtr(id) }
	}
	pocket := func(id uuid.UUID) func(*api.ListExpensesParams) {
		return func(p *api.ListExpensesParams) { p.PocketId = idPtr(id) }
	}
	per := func(l string) func(*api.ListExpensesParams) {
		return func(p *api.ListExpensesParams) { p.Period = &l }
	}
	unc := func(p *api.ListExpensesParams) { p.Uncategorised = ptr(true) }

	for name, tc := range map[string]struct {
		q    string
		with []func(*api.ListExpensesParams)
		want []string
	}{
		"digits and a Category":         {"50000", []func(*api.ListExpensesParams){cat(w.food)}, []string{"s4"}},
		"digits and the other Category": {"50000", []func(*api.ListExpensesParams){cat(w.rent)}, []string{"s2"}},
		"a Category-name and a Pocket":  {"food", []func(*api.ListExpensesParams){pocket(w.dana)}, []string{"s5"}},
		"text and a Period":             {"o", []func(*api.ListExpensesParams){per("2026-11")}, []string{"s1", "s3", "s4", "s5"}},
		"text and the other Period":     {"o", []func(*api.ListExpensesParams){per("2026-10")}, []string{"s7"}},
		"a Period that has none of it":  {"goreng", []func(*api.ListExpensesParams){per("2026-10")}, nil},
		"a Category and a Period":       {"food", []func(*api.ListExpensesParams){cat(w.food), per("2026-10")}, []string{"s7"}},
		"digits, uncategorised":         {"50000", []func(*api.ListExpensesParams){unc}, []string{"s3"}},
		"a Pocket name, uncategorised":  {"dana", []func(*api.ListExpensesParams){unc}, []string{"s8"}},
		"uncategorised and a Pocket":    {"o", []func(*api.ListExpensesParams){unc, pocket(w.cash)}, []string{"s3"}},
		"uncategorised and a Period":    {"7", []func(*api.ListExpensesParams){unc, per("2026-10")}, []string{"s8"}},
		"a Category's name and uncat":   {"food", []func(*api.ListExpensesParams){unc}, nil},
		"a Category filter that is not": {"nasi", []func(*api.ListExpensesParams){cat(w.rent)}, nil},
		"another Household's Category":  {"nasi", []func(*api.ListExpensesParams){cat(w.foreignCategory)}, nil},
	} {
		page := w.search(t, tc.q, tc.with...)
		if got, want := ids(page), w.want(tc.want...); len(got) != len(want) || (len(want) > 0 && !slices.Equal(got, want)) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
		if uncount(page) != 2 {
			t.Errorf("%s: uncategorised_count = %d, want 2", name, uncount(page))
		}
	}
}

// The day lookup and the row read both carry q, so a page holds the next `limit`
// matching rows whatever lies between them: no page is empty or short while
// matching days remain, and next is omitted on the last matching page.
func TestASearchPagesByTheDaysThatMatchIt(t *testing.T) {
	w := newSearchWorld(t)

	// s9 shares s1's day (2026-11-30) and does not match "food". s10 shares s4's
	// day (2026-11-27) and does, so that day holds two matches. Both ids sort
	// above their day's others, so the day's order is s9, s1 and s10, s4.
	for _, r := range []struct {
		n    int
		on   string
		cat  any
		desc string
	}{{9, "2026-11-30", nil, "Bus ticket"}, {10, "2026-11-27", w.food, "Lunch"}} {
		w.f.exec(t, `INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, category_id, description, created_at, updated_at) VALUES (?1, ?2, ?3, '2026-11-23T05:00:00.000Z', money(3000), 'IDR', ?4, ?5, ?6, '2026-11-23T00:00:00.000Z', '2026-11-23T00:00:00.000Z')`,
			sid(r.n), w.household, r.on, w.cash, r.cat, r.desc)
		w.byName[fmt.Sprintf("s%d", r.n)] = sid(r.n)
	}

	// The Food Expenses, newest first. Days between them hold none.
	food := w.want("s1", "s10", "s4", "s5", "s7")
	for limit := 1; limit <= 6; limit++ {
		rows, pages := w.walk(t, api.ListExpensesParams{Q: ptr("food")}, limit)
		if !slices.Equal(rows, food) {
			t.Errorf("limit %d: rows %v, want %v", limit, rows, food)
		}
		// Every page is full but the last, which holds what is left.
		for i, n := range pages {
			want := min(limit, len(food)-i*limit)
			if n != want {
				t.Errorf("limit %d: page %d holds %d rows, want %d (pages %v)", limit, i, n, want, pages)
			}
		}
		if want := (len(food) + limit - 1) / limit; len(pages) != want {
			t.Errorf("limit %d: %d pages %v, want %d", limit, len(pages), pages, want)
		}
	}

	// A day that holds a match and a non-match is one matching day, and shows
	// only the match.
	if got := ids(w.page(t, api.ListExpensesParams{Q: ptr("goreng"), Limit: ptr(1)})); !slices.Equal(got, w.want("s1")) {
		t.Errorf("a match beside a non-match: %v, want s1 alone", got)
	}
	// A page ending on the last match carries no next, though days remain below
	// it that do not match.
	if last := w.page(t, api.ListExpensesParams{Q: ptr("goreng"), Limit: ptr(1)}); last.Next != nil {
		t.Errorf("the one matching day answers a next")
	}

	// A cursor issued without the search is accepted with it and resumes after
	// its position among the rows that match now.
	first := w.page(t, api.ListExpensesParams{Limit: ptr(2)}) // s9, s1
	if !slices.Equal(ids(first), w.want("s9", "s1")) || first.Next == nil {
		t.Fatalf("the unfiltered first page = %v, next %v", ids(first), first.Next)
	}
	if page := w.page(t, api.ListExpensesParams{Q: ptr("goreng"), After: first.Next}); len(page.Items) != 0 {
		t.Errorf("a match above the cursor is read again: %v", ids(page))
	}
	if page := w.page(t, api.ListExpensesParams{Q: ptr("food"), After: first.Next}); !slices.Equal(ids(page), w.want("s10", "s4", "s5", "s7")) {
		t.Errorf("a cursor issued without q: %v, want s10 s4 s5 s7", ids(page))
	}
	// And the other way: a cursor issued under the search is accepted without it.
	under := w.page(t, api.ListExpensesParams{Q: ptr("food"), Limit: ptr(1)}) // s1
	if under.Next == nil {
		t.Fatal("the first page of q=food has no next")
	}
	if page := w.page(t, api.ListExpensesParams{After: under.Next}); !slices.Equal(ids(page), w.want("s2", "s3", "s10", "s4", "s5", "s6", "s7", "s8")) {
		t.Errorf("a cursor issued under q: %v, want everything below s1", ids(page))
	}
}

func TestAnotherHouseholdsMatchingRowsAreNeverSeen(t *testing.T) {
	w := newSearchWorld(t)
	for _, q := range []string{"nasi", "food", "50000", "cash", "elsewhere"} {
		for _, id := range ids(w.search(t, q)) {
			if id == sid(91) {
				t.Errorf("q=%q: another Household's Expense is in the list", q)
			}
			if id == sid(90) {
				t.Errorf("q=%q: a deleted Expense is in the live list", q)
			}
		}
	}
	// The other Household's own read finds its own row alone.
	other := w.f.userIn(t, w.otherHousehold, "b@example.com")
	resp := w.f.binResp(other, t, api.ListExpensesParams{Q: ptr("nasi"), Limit: ptr(100)})
	assertStatus(t, resp, "200")
	if got := ids(api.ExpenseList(resp.(api.ListExpenses200JSONResponse))); !slices.Equal(got, []uuid.UUID{sid(91)}) {
		t.Errorf("the other Household's own search = %v, want its one row", got)
	}
}

func TestASearchOfTheBinIsRefusedAndAnEmptyOneIsNot(t *testing.T) {
	w := newSearchWorld(t)
	for name, tc := range map[string]struct {
		p    api.ListExpensesParams
		want string
	}{
		"q beside the bin":                       {api.ListExpensesParams{Deleted: ptr(true), Q: ptr("nasi")}, "VALIDATION q invalid"},
		"digits beside the bin":                  {api.ListExpensesParams{Deleted: ptr(true), Q: ptr("50000")}, "VALIDATION q invalid"},
		"an empty q beside the bin":              {api.ListExpensesParams{Deleted: ptr(true), Q: ptr("  ")}, "200"},
		"q and a Pocket beside the bin":          {api.ListExpensesParams{Deleted: ptr(true), Q: ptr("nasi"), PocketId: idPtr(w.cash)}, "VALIDATION pocket_id invalid"},
		"101 code points beside the bin":         {api.ListExpensesParams{Deleted: ptr(true), Q: ptr(strings.Repeat("a", 101))}, "VALIDATION q invalid"},
		"101 code points beside the bin, padded": {api.ListExpensesParams{Deleted: ptr(true), Q: ptr("  " + strings.Repeat("\u00e9", 101) + "  ")}, "VALIDATION q invalid"},
		"101 code points beside deleted=false":   {api.ListExpensesParams{Deleted: ptr(false), Q: ptr(strings.Repeat("a", 101))}, "VALIDATION q max"},
		"q beside deleted=false":                 {api.ListExpensesParams{Deleted: ptr(false), Q: ptr("nasi")}, "200"},
		"a bad cursor first":                     {api.ListExpensesParams{Deleted: ptr(true), Q: ptr("nasi"), After: ptr("garbage")}, "VALIDATION after invalid"},
	} {
		if got := status(w.f.binResp(w.ctx, t, tc.p)); got != tc.want {
			t.Errorf("%s: answered %s, want %s", name, got, tc.want)
		}
	}
}

func TestATooLongSearchIsValidationMax(t *testing.T) {
	w := newSearchWorld(t)
	for name, tc := range map[string]struct {
		q    string
		want string
	}{
		"100 code points":          {strings.Repeat("a", 100), "200"},
		"101 code points":          {strings.Repeat("a", 101), "VALIDATION q max"},
		"101 two-byte code points": {strings.Repeat("\u00e9", 101), "VALIDATION q max"},
		"100 two-byte code points": {strings.Repeat("\u00e9", 100), "200"},
		"100 and padding":          {"  " + strings.Repeat("a", 100) + "\n", "200"},
		"101 digits":               {strings.Repeat("1", 101), "VALIDATION q max"},
		"100 digits":               {strings.Repeat("1", 100), "200"},
		"100 with a space inside":  {strings.Repeat("a", 49) + " " + strings.Repeat("a", 50), "200"},
		"101 with a space inside":  {strings.Repeat("a", 51) + " " + strings.Repeat("a", 50), "VALIDATION q max"},
	} {
		if got := status(w.f.binResp(w.ctx, t, api.ListExpensesParams{Q: ptr(tc.q)})); got != tc.want {
			t.Errorf("%s: answered %s, want %s", name, got, tc.want)
		}
	}
	// A bad cursor and a bad Category are judged before the length.
	if got := status(w.f.binResp(w.ctx, t, api.ListExpensesParams{Q: ptr(strings.Repeat("a", 101)), After: ptr("garbage")})); got != "VALIDATION after invalid" {
		t.Errorf("a bad cursor beside a long q: %s", got)
	}
	if got := status(w.f.binResp(w.ctx, t, api.ListExpensesParams{Q: ptr(strings.Repeat("a", 101)), Period: ptr("2026-1")})); got != "VALIDATION period pattern" {
		t.Errorf("a bad period beside a long q: %s", got)
	}
}
