package backup

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/testutil"
)

// mutate takes the golden's compact bytes and applies one textual edit, which
// must hit, so a test of a refusal is never a test of nothing.
func mutate(t *testing.T, from, to string) []byte {
	t.Helper()
	_, raw := loadGolden(t)
	if !bytes.Contains(raw, []byte(from)) {
		t.Fatalf("the golden has no %q to edit: the test would pass by not testing", from)
	}
	return bytes.Replace(raw, []byte(from), []byte(to), 1)
}

// edited is the golden with one edit made to its decoded form (key order is not
// kept, which a reader does not need).
func edited(t *testing.T, edit func(m map[string]any)) []byte {
	t.Helper()
	_, raw := loadGolden(t)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	edit(m)
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func section(m map[string]any, name string) []any { return m[name].([]any) }

func TestDecodeRefusesWhatTheSpecRefuses(t *testing.T) {
	_, golden := loadGolden(t)
	cases := map[string][]byte{
		"not gzip":                []byte(`{"format_version":1}`),
		"gzip of nothing":         gzipped(t, nil),
		"not an object":           gzipped(t, []byte(`[]`)),
		"two objects":             gzipped(t, append(append([]byte{}, golden...), golden...)),
		"trailing garbage":        gzipped(t, append(append([]byte{}, golden...), []byte(" x")...)),
		"an unknown key":          gzipped(t, mutate(t, `"app_version":`, `"surprise":1,"app_version":`)),
		"an unknown key in a row": gzipped(t, mutate(t, `"pocket_display_name":"Cash"`, `"extra":true,"pocket_display_name":"Cash"`)),
		"a duplicate key":         gzipped(t, mutate(t, `"app_version":`, `"taken_at":"2026-12-18T09:30:00.000Z","app_version":`)),
		"a key missing":           gzipped(t, mutate(t, `"app_version":"0.1.0-alpha.5",`, ``)),
		"a key missing in a row":  gzipped(t, mutate(t, `"pocket_display_name":"Cash",`, ``)),
		"money as a number": gzipped(t, edited(t, func(m map[string]any) {
			section(m, "monthly_budgets")[0].(map[string]any)["monthly_budget"] = 9000000.5
		})),
		"a boolean as 0 or 1": gzipped(t, edited(t, func(m map[string]any) {
			section(m, "pockets")[0].(map[string]any)["active"] = 1
		})),
		"null where not nullable": gzipped(t, edited(t, func(m map[string]any) {
			section(m, "users")[0].(map[string]any)["locale"] = nil
		})),
		"null for a whole section": gzipped(t, edited(t, func(m map[string]any) { m["users"] = nil })),
		"an id as a number": gzipped(t, edited(t, func(m map[string]any) {
			section(m, "pockets")[0].(map[string]any)["id"] = 7
		})),
		"a version of 0":              gzipped(t, mutate(t, `"format_version":1`, `"format_version":0`)),
		"a version as a string":       gzipped(t, mutate(t, `"format_version":1`, `"format_version":"1"`)),
		"a fractional version":        gzipped(t, mutate(t, `"format_version":1`, `"format_version":1.0`)),
		"a byte-order mark":           gzipped(t, append([]byte("\xef\xbb\xbf"), golden...)),
		"invalid UTF-8":               gzipped(t, mutate(t, `"Cash"`, "\"Ca\xffsh\"")),
		"truncated gzip":              gzipped(t, golden)[:40],
		"gzip with a corrupt payload": corrupt(gzipped(t, golden)),
	}
	for name, file := range cases {
		t.Run(name, func(t *testing.T) {
			f, err := Decode(bytes.NewReader(file))
			if !errors.Is(err, ErrUnreadable) {
				t.Fatalf("Decode = (%v, %v), want ErrUnreadable", f != nil, err)
			}
		})
	}
}

func corrupt(z []byte) []byte {
	out := bytes.Clone(z)
	out[len(out)/2] ^= 0xff
	return out
}

// The version is read before the rest is looked at: a newer file is told so
// whatever else it holds, and a file that is merely malformed is not.
func TestANewerVersionIsToldSoWhateverElseItHolds(t *testing.T) {
	for name, raw := range map[string][]byte{
		"a newer version":                      mutate(t, `"format_version":1`, `"format_version":2`),
		"a newer version and an unknown key":   mutate(t, `"format_version":1,`, `"format_version":2,"future_field":{},`),
		"a far newer version":                  mutate(t, `"format_version":1`, `"format_version":99999999999999999999`),
		"a newer version and nothing else too": []byte(`{"format_version":3}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Decode(bytes.NewReader(gzipped(t, raw)))
			var tooNew *FormatTooNewError
			if !errors.As(err, &tooNew) {
				t.Fatalf("Decode = %v, want FormatTooNewError", err)
			}
			if tooNew.Supported != FormatVersion {
				t.Errorf("Supported = %d, want %d", tooNew.Supported, FormatVersion)
			}
		})
	}
}

// What a file expands to is counted from the bytes actually read: a bomb that
// declares nothing is stopped at the cap, and the writer refuses to make one.
func TestTheExpandedCapIsCountedFromTheBytesRead(t *testing.T) {
	old := ExpandedMaxBytes
	ExpandedMaxBytes = 1024
	t.Cleanup(func() { ExpandedMaxBytes = old })

	var big bytes.Buffer
	zw := gzip.NewWriter(&big)
	_, _ = zw.Write(bytes.Repeat([]byte(" "), 4096))
	_ = zw.Close()
	_, err := Decode(&big)
	var tooLarge *TooLargeError
	if !errors.As(err, &tooLarge) || tooLarge.Limit != LimitExpandedBytes || tooLarge.Max != 1024 {
		t.Fatalf("Decode of a file over the cap = %v, want TooLargeError{expanded_bytes, 1024}", err)
	}

	if _, err := Gzip(bytes.Repeat([]byte("x"), 2048)); !errors.As(err, &tooLarge) || tooLarge.Limit != LimitExpandedBytes {
		t.Errorf("Gzip over the expanded cap = %v, want TooLargeError{expanded_bytes}", err)
	}
}

func TestTheWriterRefusesAFileOverItsCompressedCap(t *testing.T) {
	old := BackupFileMaxBytes
	BackupFileMaxBytes = 10
	t.Cleanup(func() { BackupFileMaxBytes = old })
	var tooLarge *TooLargeError
	if _, err := Gzip([]byte(`{"format_version":1}`)); !errors.As(err, &tooLarge) || tooLarge.Limit != LimitUploadBytes || tooLarge.Max != 10 {
		t.Fatalf("Gzip over the compressed cap = %v, want TooLargeError{upload_bytes, 10}", err)
	}
}

func TestARowCapRefusesTheWriterAndTheReader(t *testing.T) {
	old := RowsMaxPerTable
	RowsMaxPerTable = 1
	t.Cleanup(func() { RowsMaxPerTable = old })

	tdb := testutil.NewTestDB(t)
	hid := tdb.CreateHousehold(t, "Home")
	tdb.CreatePocket(t, hid, "Cash")
	tdb.CreatePocket(t, hid, "Card")
	rows, err := ReadRows(context.Background(), tdb.Pool, hid)
	if err != nil {
		t.Fatal(err)
	}
	var tooLarge *TooLargeError
	if _, err := rows.Sections(); !errors.As(err, &tooLarge) || tooLarge.Limit != LimitRows || tooLarge.Max != 1 {
		t.Fatalf("Sections over the row cap = %v, want TooLargeError{rows, 1}", err)
	}

	_, golden := loadGolden(t)
	if _, err := Decode(bytes.NewReader(gzipped(t, golden))); !errors.As(err, &tooLarge) || tooLarge.Limit != LimitRows {
		t.Errorf("Decode of a file over the row cap = %v, want TooLargeError{rows}", err)
	}
}

func TestVerifyRefusesAnotherHouseholdAndWrongTotals(t *testing.T) {
	_, golden := loadGolden(t)
	read := func(raw []byte) *File {
		t.Helper()
		f, err := Decode(bytes.NewReader(gzipped(t, raw)))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}

	f := read(golden)
	if err := f.Verify(uuid.NewString()); !errors.Is(err, ErrWrongHousehold) {
		t.Errorf("Verify(another Household) = %v, want ErrWrongHousehold", err)
	}
	for name, edit := range map[string]func(m map[string]any){
		"a row count": func(m map[string]any) {
			m["totals"].(map[string]any)["rows"].(map[string]any)["expenses"] = 10
		},
		"a sum": func(m map[string]any) {
			m["totals"].(map[string]any)["sums"].(map[string]any)["monthly_budgets"] = "18500000.5001"
		},
		"a month's sum": func(m map[string]any) {
			m["totals"].(map[string]any)["expenses_by_month"].([]any)[0].(map[string]any)["amount"] = "4085011.0001"
		},
		"a month with no Expense listed": func(m map[string]any) {
			t := m["totals"].(map[string]any)
			t["expenses_by_month"] = append(t["expenses_by_month"].([]any), map[string]any{"month": "2026-12", "amount": "0.0000"})
		},
		"a month left out": func(m map[string]any) {
			t := m["totals"].(map[string]any)
			t["expenses_by_month"] = t["expenses_by_month"].([]any)[1:]
		},
		"the households row": func(m map[string]any) {
			m["totals"].(map[string]any)["rows"].(map[string]any)["households"] = 2
		},
		"a row added without its total": func(m map[string]any) {
			m["expenses"] = append(section(m, "expenses"), section(m, "expenses")[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			if err := read(edited(t, edit)).Verify(f.HouseholdID); !errors.Is(err, ErrTotalsMismatch) {
				t.Fatalf("Verify = %v, want ErrTotalsMismatch", err)
			}
		})
	}
}

// A sum past int64 is exact: more than 922 Expenses of 999999999999.9999 come to
// more than 9223372036854775807 once scaled by 10^4, which no 64-bit integer
// holds (#321 ruling, 19 Dec: the golden stays small and this test proves it).
func TestASumPastInt64IsExact(t *testing.T) {
	const count = 1000 // 9999999999999999 * 1000 = 9999999999999999000 > 9223372036854775807
	tdb := testutil.NewTestDB(t)
	ctx := context.Background()
	hid := tdb.CreateHousehold(t, "Home")
	pocket := tdb.CreatePocket(t, hid, "Cash")
	tx, err := tdb.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for i := range count {
		// Alternate the month so the per-month sums are exercised too: 600 in
		// January, 400 in February.
		day := "2026-01-15"
		if i >= 600 {
			day = "2026-02-15"
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO expenses (id, household_id, occurred_on, captured_at, amount, currency, pocket_id, created_at, updated_at)
			 VALUES (newid(), ?1, ?2, ?3, money('999999999999.9999'), 'IDR', ?4, ?3, ?3)`,
			hid, day, testutil.Stamp, pocket); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	rows, err := ReadRows(ctx, tdb.Pool, hid)
	if err != nil {
		t.Fatal(err)
	}
	sections, err := rows.Sections()
	if err != nil {
		t.Fatal(err)
	}
	totals, err := sections.NewTotals()
	if err != nil {
		t.Fatal(err)
	}

	// The independent figure: the integer arithmetic done here, in big integers.
	one, _ := new(big.Int).SetString("9999999999999999", 10)
	want := func(n int64) string {
		v := new(big.Int).Mul(one, big.NewInt(n))
		if v.IsInt64() && n >= 1000 {
			t.Fatalf("%d rows fit an int64: the test would not test the overflow", n)
		}
		s := v.String()
		return s[:len(s)-4] + "." + s[len(s)-4:]
	}
	if totals.Sums.Expenses != want(1000) {
		t.Fatalf("expenses sum = %s, want %s", totals.Sums.Expenses, want(1000))
	}
	if totals.Sums.Expenses != "999999999999999.9000" {
		t.Fatalf("expenses sum = %s, want 999999999999999.9000", totals.Sums.Expenses)
	}
	if len(totals.ExpensesByMonth) != 2 ||
		totals.ExpensesByMonth[0] != (MonthTotal{Month: "2026-01", Amount: want(600)}) ||
		totals.ExpensesByMonth[1] != (MonthTotal{Month: "2026-02", Amount: want(400)}) {
		t.Fatalf("expenses_by_month = %+v", totals.ExpensesByMonth)
	}
	if totals.Rows.Expenses != count {
		t.Errorf("rows.expenses = %d, want %d", totals.Rows.Expenses, count)
	}

	// And the whole file round trips and proves itself.
	file, err := NewFile(hid, testNow, "test", sections)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := file.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(bytes.NewReader(gzipped(t, raw)))
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := back.Verify(hid.String()); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	again, err := back.Encode()
	if err != nil || !bytes.Equal(again, raw) {
		t.Fatalf("a file of %d rows does not re-encode byte-equal (%v)", count, err)
	}
}

// Money's edges: zero is "0.0000" and never "-0.0000", a negative is a refund, and
// the smallest unit is 0.0001.
func TestMoneyStringsAreExactAtTheEdges(t *testing.T) {
	for in, want := range map[string]string{
		"0.0000":                "0.0000",
		"-0.0000":               "0.0000",
		"0.0001":                "0.0001",
		"-35000.0000":           "-35000.0000",
		"-0.0001":               "-0.0001",
		"999999999999.9999":     "999999999999.9999",
		"-999999999999.9999":    "-999999999999.9999",
		"199999999999999980.00": "",
	} {
		n, err := parseMoney(in)
		if want == "" {
			if err == nil {
				t.Errorf("parseMoney(%q) accepted a string that is not at four decimals", in)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseMoney(%q) = %v", in, err)
			continue
		}
		if got := formatMoney(n); got != want {
			t.Errorf("formatMoney(parseMoney(%q)) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", ".5000", "1.5", "1.50000", "1e3", "+1.0000", "1,0000", "abc", "-", "1.000a"} {
		if _, err := parseMoney(bad); err == nil {
			t.Errorf("parseMoney(%q) accepted it", bad)
		}
	}
	if got := strings.Count(fmt.Sprint(formatMoney(big.NewInt(-5))), "-"); got != 1 {
		t.Errorf("formatMoney(-5) = %s", formatMoney(big.NewInt(-5)))
	}
}
