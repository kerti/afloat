package sqlite

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

// The two column types sqlc is told to use (backend/sqlc.yaml, overrides by
// column; docs/adr/go/0006 R8). Both carry a Valid flag, as pgtype's did and as
// decimal.NullDecimal does, so a nullable column and a NOT NULL one are the one
// Go type, and a handler reads `.Decimal` or `.Time` the same way for either.
// A NOT NULL column never holds an invalid one: the database refuses the NULL.

// moneyScale is the number of decimals a money column keeps: the INTEGER is
// the amount scaled by 10^4 (ADR 0006 R1).
const moneyScale = 4

// Money is a money column: an INTEGER holding the amount times 10^4, read and
// written as a shopspring decimal so that no float is ever involved.
type Money struct {
	Decimal decimal.Decimal
	Valid   bool
}

// NewMoney is a valid Money of d.
func NewMoney(d decimal.Decimal) Money { return Money{Decimal: d, Valid: true} }

// Scan reads the stored INTEGER. Any other type is an error: a REAL here would
// mean a float had reached a money column, which CLAUDE.md rule 1 forbids.
func (m *Money) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*m = Money{}
	case int64:
		*m = Money{Decimal: decimal.New(v, -moneyScale), Valid: true}
	default:
		return fmt.Errorf("sqlite: money column holds %T, want INTEGER", src)
	}
	return nil
}

// Value is the amount scaled by 10^4. An amount with more than four decimals,
// or one that does not fit an int64, is an error and never rounded: the input
// patterns of the contract refuse both before a handler gets this far.
func (m Money) Value() (driver.Value, error) {
	if !m.Valid {
		return nil, nil
	}
	scaled := m.Decimal.Shift(moneyScale)
	if !scaled.IsInteger() {
		return nil, fmt.Errorf("sqlite: money %s has more than %d decimals", m.Decimal.String(), moneyScale)
	}
	n := scaled.BigInt()
	if !n.IsInt64() {
		return nil, errors.New("sqlite: money does not fit an int64")
	}
	return n.Int64(), nil
}

// instantLayout is the one form every instant column takes (ADR 0006 P2):
// UTC, fixed width, to the millisecond, so string order is time order.
const instantLayout = "2006-01-02T15:04:05.000Z"

// Instant is an instant column: TEXT in instantLayout.
type Instant struct {
	Time  time.Time
	Valid bool
}

// NewInstant is a valid Instant of t.
func NewInstant(t time.Time) Instant { return Instant{Time: t, Valid: true} }

// FormatInstant is t in the stored form: UTC, truncated to the millisecond.
func FormatInstant(t time.Time) string {
	return t.UTC().Truncate(time.Millisecond).Format(instantLayout)
}

// ParseInstant reads the stored form, and only it.
func ParseInstant(s string) (time.Time, error) {
	t, err := time.Parse(instantLayout, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("sqlite: %q is not an instant in the stored form", s)
	}
	return t, nil
}

// Scan reads the stored TEXT.
func (i *Instant) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*i = Instant{}
	case string:
		t, err := ParseInstant(v)
		if err != nil {
			return err
		}
		*i = Instant{Time: t, Valid: true}
	case []byte:
		t, err := ParseInstant(string(v))
		if err != nil {
			return err
		}
		*i = Instant{Time: t, Valid: true}
	default:
		return fmt.Errorf("sqlite: instant column holds %T, want TEXT", src)
	}
	return nil
}

// Value is the stored form of the instant, or NULL when it is not Valid.
func (i Instant) Value() (driver.Value, error) {
	if !i.Valid {
		return nil, nil
	}
	return FormatInstant(i.Time), nil
}
