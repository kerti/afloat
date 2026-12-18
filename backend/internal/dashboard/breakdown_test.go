package dashboard_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/sqlite"

	"github.com/kerti/afloat/backend/internal/dashboard"
	"github.com/kerti/afloat/backend/internal/db"
)

// The fold itself, on rows built by hand: no database, so a case that would be
// awkward to seed (a tie, an id the database never minted) is exact.

func uid(last byte) uuid.UUID {
	var b [16]byte
	b[6], b[8], b[15] = 0x70, 0x80, last // a UUIDv7's version and variant, so it is a plausible id
	return b
}

func spendRow(t *testing.T, day string, category uuid.UUID, name string, active bool, bucket string, pocket uuid.UUID, pocketName string, amount string) db.PeriodSpendRow {
	t.Helper()
	r := db.PeriodSpendRow{
		OccurredOn: pgd(t, day), CategoryID: uuid.NullUUID{UUID: category, Valid: category != uuid.Nil}, PocketID: pocket, Bucket: bucket,
		PocketDisplayName: pocketName, PocketActive: true, Amount: sqlite.NewMoney(decimal.RequireFromString(amount)),
	}
	if category != uuid.Nil {
		r.CategoryDisplayName, r.CategoryActive = &name, &active
	}
	return r
}

func allocationRow(category uuid.UUID, bucket, amount string) db.CurrentAllocationsRow {
	return db.CurrentAllocationsRow{CategoryID: category, Bucket: bucket, Allocation: sqlite.Money{Decimal: decimal.RequireFromString(amount), Valid: true}}
}

func liveCategory(id uuid.UUID, name string, active bool) db.Category {
	return db.Category{ID: id, CategoryDisplayName: name, Bucket: "daily", Active: active}
}

func TestFoldBreakdownCountsOnlyWhatIsOnOrBeforeToday(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	food, wallet := uid(1), uid(10)
	got, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-13", food, "Food", true, "daily", wallet, "Wallet", "100"),
		spendRow(t, "2026-11-14", food, "Food", true, "daily", wallet, "Wallet", "7"),
		spendRow(t, "2026-11-15", food, "Food", true, "daily", wallet, "Wallet", "50"),   // future
		spendRow(t, "2026-11-20", food, "Food", true, "daily", wallet, "Wallet", "-900"), // a future refund lowers nothing
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if len(got.Categories) != 1 || got.Categories[0].Spent.String() != "107" {
		t.Errorf("categories = %+v, want Food at 107", got.Categories)
	}
	if len(got.Pockets) != 1 || got.Pockets[0].Spent.String() != "107" {
		t.Errorf("pockets = %+v, want Wallet at 107: the two lists add up the same Expenses", got.Pockets)
	}
}

// A row dated wholly in the future leaves no row at all: "with spend" means
// spend that counts.
func TestFoldBreakdownHasNoRowForACategoryOrPocketWhoseOnlySpendIsInTheFuture(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	got, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-20", uid(1), "Food", true, "daily", uid(10), "Wallet", "50"),
		spendRow(t, "2026-11-20", uuid.UUID{}, "", false, "daily", uid(10), "Wallet", "5"),
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if len(got.Categories) != 0 || len(got.Pockets) != 0 {
		t.Errorf("breakdown = %+v, want neither list", got)
	}
}

func TestFoldBreakdownLeavesACommitmentOutOfCategoriesAndKeepsItInPockets(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	food, rent, wallet, card := uid(1), uid(2), uid(10), uid(11)
	got, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-05", rent, "Rent", true, "commitment", card, "Card", "3000"),
		spendRow(t, "2026-11-06", food, "Food", true, "daily", wallet, "Wallet", "10"),
	}, []db.Category{liveCategory(food, "Food", true), {ID: rent, CategoryDisplayName: "Rent", Bucket: "commitment", Active: true}},
		[]db.CurrentAllocationsRow{allocationRow(rent, "commitment", "3000"), allocationRow(food, "daily", "500")}, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if len(got.Categories) != 1 || got.Categories[0].ID != (uuid.NullUUID{UUID: food, Valid: true}) {
		t.Errorf("categories = %+v, want Food alone: a Commitment is in the Commitments panel, not here", got.Categories)
	}
	if len(got.Pockets) != 2 || got.Pockets[0].ID != card || got.Pockets[0].Spent.String() != "3000" {
		t.Errorf("pockets = %+v, want Card (3000) then Wallet: a Pocket is where money went, whatever it was for", got.Pockets)
	}
}

func TestFoldBreakdownGivesUncategorisedSpendItsOwnRowWithNoIdentityAndNoAllocation(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	got, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-05", uuid.UUID{}, "", false, "daily", uid(10), "Wallet", "20"),
		spendRow(t, "2026-11-06", uuid.UUID{}, "", false, "daily", uid(11), "Card", "25"),
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if len(got.Categories) != 1 {
		t.Fatalf("categories = %+v, want the one uncategorised row, both Pockets together", got.Categories)
	}
	if u := got.Categories[0]; u.ID.Valid || u.Name != "" || u.Allocation != nil || u.Spent.String() != "45" {
		t.Errorf("uncategorised row = %+v, want no id, no name, no allocation, 45", u)
	}
	fig := (dashboard.Breakdown{Categories: got.Categories}).CategoriesOnTheWireForTest()
	raw, _ := json.Marshal(fig)
	if string(raw) != `[{"spent":"45.0000"}]` {
		t.Errorf("wire = %s, want the figure alone", raw)
	}
}

func TestFoldBreakdownAllocationOnlyCategoryIsARowAtZeroAndANullAllocationIsNone(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	gym, off := uid(3), uid(4)
	got, err := dashboard.FoldBreakdown(nil,
		[]db.Category{liveCategory(gym, "Gym", false), liveCategory(off, "Off", true)},
		[]db.CurrentAllocationsRow{
			allocationRow(gym, "daily", "0"), // an allocation of zero is an allocation
			{CategoryID: off, Bucket: "daily"},
		}, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if len(got.Categories) != 1 {
		t.Fatalf("categories = %+v, want Gym alone: a Category with none has no row without spend", got.Categories)
	}
	g := got.Categories[0]
	if g.Name != "Gym" || g.Active || !g.Spent.IsZero() || g.Allocation == nil || !g.Allocation.IsZero() {
		t.Errorf("row = %+v, want inactive Gym, spent 0, allocation 0", g)
	}
	if len(got.Pockets) != 0 {
		t.Errorf("pockets = %+v, want none: an allocation is not a Pocket's", got.Pockets)
	}
}

func TestFoldBreakdownAnAllocationOfACategoryThatIsNotLiveIsAnError(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	_, err := dashboard.FoldBreakdown(nil, nil, []db.CurrentAllocationsRow{allocationRow(uid(9), "daily", "5")}, at)
	if err == nil {
		t.Error("an allocation of an unknown Category was folded, want an error: the two reads are one snapshot")
	}
}

func TestFoldBreakdownRefusesARowOutsideThePeriodOrOfAnUnknownBucket(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	for _, day := range []string{"2026-10-31", "2026-12-01"} {
		if _, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{spendRow(t, day, uid(1), "Food", true, "daily", uid(10), "Wallet", "1")}, nil, nil, at); err == nil {
			t.Errorf("a row dated %s was folded into the November Period, want an error", day)
		}
	}
	if _, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{spendRow(t, "2026-11-05", uid(1), "Food", true, "other", uid(10), "Wallet", "1")}, nil, nil, at); err == nil {
		t.Error("an unknown bucket was folded, want an error")
	}
}

// The order is spent descending, then id ascending, the uncategorised row after
// the rows of equal spent; a refund-heavy row sinks below zero.
func TestFoldBreakdownOrdersBySpentThenIdAndTheUncategorisedRowLastOnATie(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	a, b, c, d := uid(1), uid(2), uid(3), uid(4)
	p1, p2, p3 := uid(10), uid(11), uid(12)
	// Handed over in an order that is neither by id nor by spend.
	got, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-05", c, "C", true, "daily", p3, "P3", "100"),
		spendRow(t, "2026-11-05", uuid.UUID{}, "", false, "daily", p2, "P2", "100"),
		spendRow(t, "2026-11-05", a, "A", true, "daily", p1, "P1", "100"),
		spendRow(t, "2026-11-05", d, "D", true, "daily", p1, "P1", "-40"),
		spendRow(t, "2026-11-05", b, "B", true, "daily", p2, "P2", "250"),
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	var cats []string
	for _, r := range got.Categories {
		if r.ID.Valid {
			cats = append(cats, r.Name)
		} else {
			cats = append(cats, "uncategorised")
		}
	}
	if s := strings.Join(cats, " "); s != "B A C uncategorised D" {
		t.Errorf("categories = %s, want B (250), then the 100s by id (A, C) with the uncategorised row after them, then D (-40)", s)
	}
	var pockets []string
	for _, r := range got.Pockets {
		pockets = append(pockets, r.Name+"="+r.Spent.String())
	}
	if s := strings.Join(pockets, " "); s != "P2=350 P3=100 P1=60" {
		t.Errorf("pockets = %s, want P2=350 P3=100 P1=60", s)
	}
}

func TestFoldBreakdownTiesBreakOnIdWhateverTheOrderTheRowsCameIn(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	ids := []uuid.UUID{uid(9), uid(3), uid(7), uid(1)}
	var rows []db.PeriodSpendRow
	for _, id := range ids {
		rows = append(rows, spendRow(t, "2026-11-05", id, "X", true, "daily", id, "P", "5"))
	}
	for run := 0; run < 20; run++ { // a map's iteration order is random: so must the answer not be
		got, err := dashboard.FoldBreakdown(rows, nil, nil, at)
		if err != nil {
			t.Fatalf("FoldBreakdown: %v", err)
		}
		for i, want := range []byte{1, 3, 7, 9} {
			if got.Categories[i].ID != (uuid.NullUUID{UUID: uid(want), Valid: true}) || got.Pockets[i].ID != uid(want) {
				t.Fatalf("run %d: row %d is %v / %v, want id %d: equal spent is ordered by id ascending", run, i, got.Categories[i].ID.UUID[15], got.Pockets[i].ID[15], want)
			}
		}
	}
}

func TestAnEmptyBreakdownPutsNothingOnTheWire(t *testing.T) {
	var b dashboard.Breakdown
	if b.CategoriesOnTheWireForTest() != nil || b.PocketsOnTheWireForTest() != nil {
		t.Error("an empty list was put on the wire: it is omitted, never [] and never null")
	}
}

// The Total rows (#332): the daily bucket's spending and both buckets' are the
// sums of the lists' rows, counted by the rows' own rule (live, in the Period,
// on or before Today), so the Total and its section cannot disagree.
func TestFoldBreakdownTotalsAreTheSumsOfTheRowsTheyHeadAndNothingMore(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	food, rent, wallet, card := uid(1), uid(2), uid(10), uid(11)
	got, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-05", rent, "Rent", true, "commitment", card, "Card", "3000"),
		spendRow(t, "2026-11-06", food, "Food", true, "daily", wallet, "Wallet", "100"),
		spendRow(t, "2026-11-07", food, "Food", true, "daily", wallet, "Wallet", "-30"),    // a refund subtracts
		spendRow(t, "2026-11-08", uuid.UUID{}, "", false, "daily", wallet, "Wallet", "20"), // uncategorised is Daily
		spendRow(t, "2026-11-14", food, "Food", true, "daily", wallet, "Wallet", "5"),      // Today counts
		spendRow(t, "2026-11-15", food, "Food", true, "daily", wallet, "Wallet", "900"),    // future: in neither
		spendRow(t, "2026-11-20", rent, "Rent", true, "commitment", card, "Card", "-7000"), // a future refund lowers neither
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if got.DailySpent.String() != "95" {
		t.Errorf("DailySpent = %s, want 95 (100 - 30 + 20 + 5; no Commitment, nothing after Today)", got.DailySpent)
	}
	if got.PeriodSpent.String() != "3095" {
		t.Errorf("PeriodSpent = %s, want 3095: both buckets", got.PeriodSpent)
	}
	var categories, pockets decimal.Decimal
	for _, c := range got.Categories {
		categories = categories.Add(c.Spent)
	}
	for _, p := range got.Pockets {
		pockets = pockets.Add(p.Spent)
	}
	if !categories.Equal(got.DailySpent) || !pockets.Equal(got.PeriodSpent) {
		t.Errorf("the rows add up to %s and %s, the totals say %s and %s", categories, pockets, got.DailySpent, got.PeriodSpent)
	}
}

func TestTotalsAreOnTheWireAtFourDecimalsWithOrWithoutAnyRow(t *testing.T) {
	at := positionOf(t, "2026-11-14")
	wallet := uid(10)
	// A Period with a Budget and nothing spent: no row in either list, and both
	// totals are there at zero, since they hang on the Budget and not on a row.
	none, err := dashboard.FoldBreakdown(nil, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	daily := none.DailyTotalOnTheWireForTest(decimal.NewFromInt(4000))
	period := none.PeriodTotalOnTheWireForTest(decimal.NewFromInt(6500))
	if daily == nil || daily.DailyPool != "4000.0000" || daily.Spent != "0.0000" {
		t.Errorf("daily_total = %+v, want pool 4000.0000 and spent 0.0000 with no row", daily)
	}
	if period == nil || period.MonthlyBudget != "6500.0000" || period.Spent != "0.0000" {
		t.Errorf("period_total = %+v, want budget 6500.0000 and spent 0.0000 with no row", period)
	}
	// A negative pool is signed and not clamped; a refund-only Period is a negative total.
	refund, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-05", uid(1), "Food", true, "daily", wallet, "Wallet", "-12.5"),
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	daily = refund.DailyTotalOnTheWireForTest(decimal.NewFromInt(-1000000))
	if daily == nil || daily.DailyPool != "-1000000.0000" || daily.Spent != "-12.5000" {
		t.Errorf("daily_total = %+v, want pool -1000000.0000 and spent -12.5000", daily)
	}
	period = refund.PeriodTotalOnTheWireForTest(decimal.NewFromInt(0))
	if period == nil || period.MonthlyBudget != "0.0000" || period.Spent != "-12.5000" {
		t.Errorf("period_total = %+v, want budget 0.0000 and spent -12.5000", period)
	}
	// Only a Commitment is spent: the daily total is zero, the all-spending total is not.
	only, err := dashboard.FoldBreakdown([]db.PeriodSpendRow{
		spendRow(t, "2026-11-05", uid(2), "Rent", true, "commitment", wallet, "Wallet", "3000"),
	}, nil, nil, at)
	if err != nil {
		t.Fatalf("FoldBreakdown: %v", err)
	}
	if got := only.DailyTotalOnTheWireForTest(decimal.NewFromInt(4000)); got.Spent != "0.0000" {
		t.Errorf("daily spent = %s, want 0.0000: a Commitment is in no daily figure", got.Spent)
	}
	if got := only.PeriodTotalOnTheWireForTest(decimal.NewFromInt(7000)); got.Spent != "3000.0000" {
		t.Errorf("period spent = %s, want 3000.0000: both buckets", got.Spent)
	}
}
