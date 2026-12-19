package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/testutil"
)

const goldenPath = "../../../contract/testdata/backup.json"

// golden is contract/testdata/backup.json: the file as a reader sees it, and what
// the spec's rules make of it (computed by scripts/backup-golden.py, which reads
// no backend code, so the writer is checked against an independent figure and not
// against itself).
type golden struct {
	FileName   string          `json:"file_name"`
	ChangeHash string          `json:"change_hash"`
	Backup     json.RawMessage `json:"backup"`
}

// loadGolden returns the golden, and the file's bytes: the `backup` object
// compacted, which is what a writer's output is compared to.
func loadGolden(t *testing.T) (golden, []byte) {
	t.Helper()
	raw, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read the golden: %v", err)
	}
	var g golden
	if err := json.Unmarshal(raw, &g); err != nil {
		t.Fatalf("decode the golden: %v", err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, g.Backup); err != nil {
		t.Fatalf("compact the golden's backup: %v", err)
	}
	return g, compact.Bytes()
}

func gzipped(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The golden decodes, and re-encodes to the same bytes it was read from: the
// reader and the writer agree with the spec on every byte, in every key order.
func TestTheGoldenDecodesAndEncodesByteEqual(t *testing.T) {
	_, want := loadGolden(t)

	f, err := Decode(bytes.NewReader(gzipped(t, want)))
	if err != nil {
		t.Fatalf("Decode(golden) = %v", err)
	}
	got, err := f.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the golden does not re-encode byte-equal:\n got %s\nwant %s", firstDifference(got, want), "")
	}
	if err := f.Verify(f.HouseholdID); err != nil {
		t.Errorf("Verify(golden) = %v: the totals the spec's script computed are not the ones the code sums", err)
	}
}

// The change hash of the golden's rows is the one the independent script computed,
// and its name's last segment is the first twelve digits.
func TestTheGoldenChangeHashAndName(t *testing.T) {
	g, raw := loadGolden(t)
	f, err := Decode(bytes.NewReader(gzipped(t, raw)))
	if err != nil {
		t.Fatal(err)
	}
	hash, err := f.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	if hash != g.ChangeHash {
		t.Fatalf("change hash = %s, want %s", hash, g.ChangeHash)
	}
	takenAt, err := time.Parse("2006-01-02T15:04:05.000Z", f.TakenAt)
	if err != nil {
		t.Fatal(err)
	}
	id, err := uuid.Parse(f.HouseholdID)
	if err != nil {
		t.Fatal(err)
	}
	name := Name{HouseholdID: id, TakenAt: takenAt, Kind: KindManual, FormatVersion: f.FormatVersion, Hash12: hash[:12]}
	if name.String() != g.FileName {
		t.Fatalf("name = %s, want %s", name.String(), g.FileName)
	}
	if parsed, ok := ParseName(g.FileName); !ok || parsed != name {
		t.Fatalf("ParseName(%s) = %+v, %v", g.FileName, parsed, ok)
	}
}

// A file out of canonical order, or pretty-printed, is valid, and its hash is the
// writer's (backup-format.md, "Order").
func TestAFileOutOfOrderOrPrettyPrintedHasTheWritersHash(t *testing.T) {
	g, raw := loadGolden(t)
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	f, err := Decode(bytes.NewReader(gzipped(t, pretty.Bytes())))
	if err != nil {
		t.Fatalf("a pretty-printed file is refused: %v", err)
	}
	// Reverse a section: out of order.
	for i, j := 0, len(f.Expenses)-1; i < j; i, j = i+1, j-1 {
		f.Expenses[i], f.Expenses[j] = f.Expenses[j], f.Expenses[i]
	}
	hash, err := f.ChangeHash()
	if err != nil {
		t.Fatal(err)
	}
	if hash != g.ChangeHash {
		t.Fatalf("the hash of a file out of order is %s, want the writer's %s", hash, g.ChangeHash)
	}
}

// seedGolden writes the golden's rows into a database, as the app would hold
// them, money scaled and every row of the Bin included.
func seedGolden(t *testing.T, tdb *testutil.TestDB, f *File) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	hid := uuid.MustParse(f.HouseholdID)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := tdb.Pool.Exec(ctx, query, args...); err != nil {
			t.Fatalf("seed: %s\n-> %v", query, err)
		}
	}
	h := f.Household
	exec(`INSERT INTO households (id, household_display_name, reporting_currency, period_start_day, day_starts_at,
	        expected_monthly_income, allowance_mode, created_at, updated_at, deleted_at)
	      VALUES (?1, ?2, ?3, ?4, ?5, money(?6), ?7, ?8, ?9, ?10)`,
		hid, h.HouseholdDisplayName, h.ReportingCurrency, h.PeriodStartDay, h.DayStartsAt,
		h.ExpectedMonthlyIncome, h.AllowanceMode, h.CreatedAt, h.UpdatedAt, h.DeletedAt)
	for _, u := range f.Users {
		exec(`INSERT INTO users (id, household_id, email, user_display_name, locale, time_zone, appearance, created_at, updated_at, deleted_at)
		      VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9, ?10)`,
			u.ID, hid, u.Email, u.UserDisplayName, u.Locale, u.TimeZone, u.Appearance, u.CreatedAt, u.UpdatedAt, u.DeletedAt)
	}
	for _, p := range f.Pockets {
		exec(`INSERT INTO pockets (id, household_id, pocket_display_name, active, created_at, updated_at, deleted_at)
		      VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)`, p.ID, hid, p.PocketDisplayName, p.Active, p.CreatedAt, p.UpdatedAt, p.DeletedAt)
	}
	for _, c := range f.Categories {
		exec(`INSERT INTO categories (id, household_id, category_display_name, bucket, active, created_at, updated_at, deleted_at)
		      VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)`, c.ID, hid, c.CategoryDisplayName, c.Bucket, c.Active, c.CreatedAt, c.UpdatedAt, c.DeletedAt)
	}
	for _, b := range f.Budgets {
		exec(`INSERT INTO budgets (household_id, year_month, created_at) VALUES (?1, ?2, ?3)`, hid, b.YearMonth, b.CreatedAt)
	}
	for _, m := range f.MonthlyBudgets {
		exec(`INSERT INTO monthly_budgets (household_id, year_month, monthly_budget, updated_at) VALUES (?1, ?2, money(?3), ?4)`,
			hid, m.YearMonth, m.MonthlyBudget, m.UpdatedAt)
	}
	for _, a := range f.Allocations {
		exec(`INSERT INTO allocations (household_id, year_month, category_id, allocation, updated_at) VALUES (?1, ?2, ?3, money(?4), ?5)`,
			hid, a.YearMonth, a.CategoryID, a.Allocation, a.UpdatedAt)
	}
	for _, e := range f.Expenses {
		exec(`INSERT INTO expenses (id, household_id, occurred_on, occurred_time, captured_at, amount, currency, pocket_id, category_id,
		        description, ownership, owner_user_id, created_at, updated_at, deleted_at)
		      VALUES (?1, ?2, ?3, ?4, ?5, money(?6), ?7, ?8, ?9, ?10, ?11, ?12, ?13, ?14, ?15)`,
			e.ID, hid, e.OccurredOn, e.OccurredTime, e.CapturedAt, e.Amount, e.Currency, e.PocketID, e.CategoryID,
			e.Description, e.Ownership, e.OwnerUserID, e.CreatedAt, e.UpdatedAt, e.DeletedAt)
	}
	return hid
}

// The writer's output for the golden's rows, read back through the real
// statements from a real database, is the golden's bytes: the rows, their order,
// the totals, the escapes. Only taken_at and the version are the clock's and the
// binary's, so a different pair changes those two values and nothing else.
func TestTheWritersOutputForTheGoldensRowsIsTheGolden(t *testing.T) {
	_, want := loadGolden(t)
	var golden File
	if err := json.Unmarshal(want, &golden); err != nil {
		t.Fatal(err)
	}
	tdb := testutil.NewTestDB(t)
	hid := seedGolden(t, tdb, &golden)

	rows, err := ReadRows(context.Background(), tdb.Pool, hid)
	if err != nil {
		t.Fatalf("ReadRows: %v", err)
	}
	sections, err := rows.Sections()
	if err != nil {
		t.Fatalf("Sections: %v", err)
	}
	takenAt, err := time.Parse("2006-01-02T15:04:05.000Z", golden.TakenAt)
	if err != nil {
		t.Fatal(err)
	}

	file, err := NewFile(hid, takenAt, golden.AppVersion, sections)
	if err != nil {
		t.Fatal(err)
	}
	got, err := file.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("the writer's bytes are not the golden's:\n%s", firstDifference(got, want))
	}

	// Another clock and another binary: those two values, and nothing else.
	later := takenAt.Add(36*time.Hour + 123*time.Millisecond)
	other, err := NewFile(hid, later, "9.9.9", sections)
	if err != nil {
		t.Fatal(err)
	}
	gotOther, err := other.Encode()
	if err != nil {
		t.Fatal(err)
	}
	patched := bytes.Replace(want, []byte(`"taken_at":"`+golden.TakenAt+`"`), []byte(`"taken_at":"2026-12-19T21:30:00.123Z"`), 1)
	patched = bytes.Replace(patched, []byte(`"app_version":"`+golden.AppVersion+`"`), []byte(`"app_version":"9.9.9"`), 1)
	if !bytes.Equal(gotOther, patched) {
		t.Fatalf("another taken_at and version changed more than those two values:\n%s", firstDifference(gotOther, patched))
	}
	// And the hash, which leaves both out, is the same.
	h1, _ := file.ChangeHash()
	h2, _ := other.ChangeHash()
	if h1 != h2 {
		t.Errorf("the change hash moved with taken_at and the version: %s vs %s", h1, h2)
	}
}

// firstDifference is where two byte slices part, with context, so a failure on a
// 20 KB file is readable.
func firstDifference(got, want []byte) string {
	n := min(len(got), len(want))
	i := 0
	for i < n && got[i] == want[i] {
		i++
	}
	from := max(i-60, 0)
	return "first difference at byte " + strconv.Itoa(i) + ":\n got ..." + string(got[from:min(i+80, len(got))]) +
		"\nwant ..." + string(want[from:min(i+80, len(want))])
}
