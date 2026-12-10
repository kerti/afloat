package sqlite_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/sqlite"
)

func TestMoneyIsTheAmountTimesTenThousandAndNeverAFloat(t *testing.T) {
	for in, want := range map[string]int64{
		"25000": 250000000, "-25000": -250000000, "0.0001": 1, "-0.0001": -1,
		"999999999999.9999": 9999999999999999, "0": 0,
	} {
		d := decimal.RequireFromString(in)
		got, err := sqlite.NewMoney(d).Value()
		if err != nil || got != want {
			t.Errorf("Value(%s) = %v, %v, want %d", in, got, err, want)
		}
		var back sqlite.Money
		if err := back.Scan(want); err != nil || !back.Valid || !back.Decimal.Equal(d) {
			t.Errorf("Scan(%d) = %s, %v, want %s", want, back.Decimal, err, in)
		}
	}
}

// More than four decimals, or more than an int64, is an error and never a
// rounded or wrapped figure.
func TestMoneyRefusesWhatItCannotStoreExactly(t *testing.T) {
	for _, in := range []string{"0.00001", "1.23456", "922337203685477.5808", "100000000000000000000"} {
		if got, err := sqlite.NewMoney(decimal.RequireFromString(in)).Value(); err == nil {
			t.Errorf("Value(%s) = %v, want an error", in, got)
		}
	}
	var m sqlite.Money
	for _, src := range []any{1.5, "12.5", []byte("12"), true} {
		if err := m.Scan(src); err == nil {
			t.Errorf("Scan(%T %v) accepted: a money column holds an INTEGER", src, src)
		}
	}
	if err := m.Scan(nil); err != nil || m.Valid {
		t.Errorf("Scan(nil) = %v, valid %v", err, m.Valid)
	}
	if v, err := (sqlite.Money{}).Value(); v != nil || err != nil {
		t.Errorf("an invalid Money is %v, %v, want NULL", v, err)
	}
}

func TestAnInstantIsUTCFixedWidthToTheMillisecond(t *testing.T) {
	jakarta := time.FixedZone("WIB", 7*3600)
	at := time.Date(2026, 11, 23, 7, 0, 0, 123_999_999, jakarta)
	got := sqlite.FormatInstant(at)
	if got != "2026-11-23T00:00:00.123Z" {
		t.Errorf("FormatInstant = %s, want UTC truncated to the millisecond", got)
	}
	// String order is time order only if the width is fixed.
	if a, b := sqlite.FormatInstant(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), sqlite.FormatInstant(time.Date(2026, 1, 1, 0, 0, 0, 1_000_000, time.UTC)); a >= b {
		t.Errorf("%s is not before %s as text", a, b)
	}
	back, err := sqlite.ParseInstant(got)
	if err != nil || !back.Equal(time.Date(2026, 11, 23, 0, 0, 0, 123_000_000, time.UTC)) {
		t.Errorf("ParseInstant = %v, %v", back, err)
	}
	for _, bad := range []string{"2026-11-23", "2026-11-23T00:00:00Z", "2026-11-23T07:00:00.000+07:00", "2026-11-23 00:00:00.000", ""} {
		if _, err := sqlite.ParseInstant(bad); err == nil {
			t.Errorf("ParseInstant(%q) accepted: only the stored form is read", bad)
		}
	}
}

func TestAnInstantScansTextAndRefusesAnythingElse(t *testing.T) {
	var i sqlite.Instant
	if err := i.Scan("2026-11-23T00:00:00.000Z"); err != nil || !i.Valid {
		t.Errorf("Scan(text) = %v", err)
	}
	if err := i.Scan([]byte("2026-11-23T00:00:00.000Z")); err != nil || !i.Valid {
		t.Errorf("Scan(bytes) = %v", err)
	}
	if err := i.Scan(nil); err != nil || i.Valid {
		t.Errorf("Scan(nil) = %v, valid %v", err, i.Valid)
	}
	for _, src := range []any{int64(1), 1.5, time.Now()} {
		if err := i.Scan(src); err == nil {
			t.Errorf("Scan(%T) accepted", src)
		}
	}
	if v, err := (sqlite.Instant{}).Value(); v != nil || err != nil {
		t.Errorf("an invalid Instant is %v, %v, want NULL", v, err)
	}
}
