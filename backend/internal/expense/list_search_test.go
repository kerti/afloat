package expense

import (
	"strings"
	"testing"
)

// searchOf is the handler's reading of `q` (#309, PRD E12): what is trimmed, what
// is too long, and what an all-digit text asks of the amount column.
func TestSearchOfReadsQ(t *testing.T) {
	str := func(s string) *string { return &s }

	for name, tc := range map[string]struct {
		q       *string
		text    string // "" for no search
		tooLong bool
		// amount is the whole units the digits spell, "" for no amount match.
		amount string
	}{
		"absent":                 {q: nil},
		"empty":                  {q: str("")},
		"spaces only":            {q: str("   ")},
		"every kind of space":    {q: str(" \t\n\u00a0\u3000\u2003 ")},
		"text, trimmed":          {q: str("  Food  "), text: "Food"},
		"inner space is kept":    {q: str(" a  b "), text: "a  b"},
		"a text with a digit":    {q: str("50000x"), text: "50000x"},
		"a sign is not a digit":  {q: str("-50000"), text: "-50000"},
		"a decimal is not":       {q: str("500.5"), text: "500.5"},
		"digits":                 {q: str("50000"), text: "50000", amount: "50000"},
		"digits, trimmed":        {q: str(" 50000\n"), text: "50000", amount: "50000"},
		"leading zeros ignored":  {q: str("0050000"), text: "0050000", amount: "50000"},
		"the widest amount":      {q: str("999999999999"), text: "999999999999", amount: "999999999999"},
		"13 digits is no amount": {q: str("1000000000000"), text: "1000000000000"},
		"13 digits, 0-led, fits": {q: str("0999999999999"), text: "0999999999999", amount: "999999999999"},
		"100 digits is no error": {q: str(strings.Repeat("9", 100)), text: strings.Repeat("9", 100)},
		"zero is no amount":      {q: str("0"), text: "0"},
		"zeros are no amount":    {q: str("0000"), text: "0000"},
		// Arabic-Indic and fullwidth digits are digits to unicode.IsDigit and not
		// to an amount: money is spelt in ASCII on the wire.
		"other scripts' digits":  {q: str("\u0665\u0660"), text: "\u0665\u0660"},
		"fullwidth digits":       {q: str("\uff15\uff10"), text: "\uff15\uff10"},
		"100 code points":        {q: str(strings.Repeat("\u00e9", 100)), text: strings.Repeat("\u00e9", 100)},
		"101 code points":        {q: str(strings.Repeat("\u00e9", 101)), tooLong: true},
		"101 ASCII":              {q: str(strings.Repeat("a", 101)), tooLong: true},
		"100 beside padding":     {q: str("  " + strings.Repeat("a", 100) + "  "), text: strings.Repeat("a", 100)},
		"101 once trimmed":       {q: str("  " + strings.Repeat("a", 101) + "  "), tooLong: true},
		"101 digits is too long": {q: str(strings.Repeat("1", 101)), tooLong: true},
	} {
		got := searchOf(tc.q)
		if tc.tooLong != got.tooLong {
			t.Errorf("%s: tooLong = %v, want %v", name, got.tooLong, tc.tooLong)
		}
		switch {
		case tc.text == "" && got.text != nil:
			t.Errorf("%s: text = %q, want no search", name, *got.text)
		case tc.text != "" && (got.text == nil || *got.text != tc.text):
			t.Errorf("%s: text = %v, want %q", name, got.text, tc.text)
		}
		if tc.amount == "" {
			if got.amountPos.Valid || got.amountNeg.Valid {
				t.Errorf("%s: an amount is asked for, want none", name)
			}
			continue
		}
		if !got.amountPos.Valid || got.amountPos.Decimal.String() != tc.amount {
			t.Errorf("%s: amountPos = %v, want %s", name, got.amountPos, tc.amount)
		}
		if !got.amountNeg.Valid || got.amountNeg.Decimal.String() != "-"+tc.amount {
			t.Errorf("%s: amountNeg = %v, want -%s", name, got.amountNeg, tc.amount)
		}
		if _, err := got.amountPos.Value(); err != nil {
			t.Errorf("%s: amountPos does not bind: %v", name, err)
		}
		if _, err := got.amountNeg.Value(); err != nil {
			t.Errorf("%s: amountNeg does not bind: %v", name, err)
		}
	}
}
