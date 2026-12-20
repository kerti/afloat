package expense

import (
	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/auth"
	"github.com/kerti/afloat/backend/internal/period"
)

// The rules of an Expense's own fields that the contract cannot state. Each is
// the one function the create and the edit call and that a Restore calls on
// every row of a Backup (docs/adr/go/0007-backups.md, G3), so that no two of
// them can disagree about what a valid Expense is.

// CheckAmount reads an amount as the wire spells it and returns the rule it
// breaks, or "": `pattern` for text that is not a decimal, `nonzero` for zero
// (the contract's pattern cannot say "not zero"). A negative amount is a refund
// and valid.
func CheckAmount(text string) (amount decimal.Decimal, rule string) {
	amount, err := decimal.NewFromString(text)
	switch {
	case err != nil:
		return decimal.Decimal{}, "pattern"
	case amount.IsZero():
		return decimal.Decimal{}, ruleNonzero
	}
	return amount, ""
}

// CheckOccurredOn reads a Period Day: the canonical YYYY-MM-DD spelling of a
// real date. time.Parse reads year 0000; the wire refuses it (a date with no
// year), though the column could hold it.
func CheckOccurredOn(text string) (date string, ok bool) {
	d, err := period.ParseDate(text)
	if err != nil || d.Year < 1 {
		return "", false
	}
	return d.String(), true
}

// CheckOccurredTime reads an Expense's wall-clock time, HH:MM, by the reader a
// Household's day_starts_at uses, and returns it in its stored spelling.
func CheckOccurredTime(text string) (hhmm string, ok bool) {
	d, err := period.ParseDayStartsAt(text)
	if err != nil {
		return "", false
	}
	return period.FormatHHMM(d), true
}

// CheckDescription is the rule for an Expense's description: the trimmed text,
// at most maxDescriptionCodePoints, and the rule it breaks, or "".
func CheckDescription(raw string) (text, rule string) {
	return auth.CheckBoundedName(raw, maxDescriptionCodePoints)
}

// OwnershipPairHolds is the pair rule of a create: sole_owner names a User, and
// joint names none.
func OwnershipPairHolds(soleOwner, namesOwner bool) bool { return soleOwner == namesOwner }
