package budget_test

import (
	"testing"

	"github.com/shopspring/decimal"

	"github.com/kerti/afloat/backend/internal/budget"
)

// S9: Monthly Budget is authoritative, allocations are advisory; the pool and
// Unallocated can be negative and are sent as such.
func TestComputeFigures(t *testing.T) {
	d := decimal.RequireFromString
	for _, tc := range []struct {
		name                                 string
		monthly                              string
		has                                  bool
		commitments, daily                   string
		wantPool, wantUnallocated, wantMonth string
	}{
		{"CONTEXT's worked case: 9.000.000 with 3.000.000 rent", "9000000", true, "3000000", "0", "6000000", "6000000", "9000000"},
		{"no Categories at all: the pool is the Budget", "9000000", true, "0", "0", "9000000", "9000000", "9000000"},
		{"Daily allocations move only Unallocated", "9000000", true, "3000000", "2000000", "6000000", "4000000", "9000000"},
		{"over-allocated: Unallocated is negative and not an error", "9000000", true, "3000000", "7000000", "6000000", "-1000000", "9000000"},
		{"Commitments above the Budget: the pool is negative", "2000000", true, "3000000", "0", "-1000000", "-1000000", "2000000"},
		{"a zero Budget", "0", true, "0", "0", "0", "0", "0"},
		{"no Monthly Budget yet", "0", false, "0", "0", "", "", ""},
		{"exact at four decimals", "100.0001", true, "0.0001", "0.0002", "100.0000", "99.9998", "100.0001"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := budget.ComputeFigures(d(tc.monthly), tc.has, d(tc.commitments), d(tc.daily))
			if f.HasMonthlyBudget != tc.has {
				t.Fatalf("HasMonthlyBudget = %v, want %v", f.HasMonthlyBudget, tc.has)
			}
			if !f.CommitmentsBudget.Equal(d(tc.commitments)) {
				t.Errorf("CommitmentsBudget = %s, want %s", f.CommitmentsBudget, tc.commitments)
			}
			if !tc.has {
				return
			}
			if !f.MonthlyBudget.Equal(d(tc.wantMonth)) || !f.DailyPool.Equal(d(tc.wantPool)) || !f.Unallocated.Equal(d(tc.wantUnallocated)) {
				t.Errorf("monthly %s, pool %s, unallocated %s; want %s, %s, %s", f.MonthlyBudget, f.DailyPool, f.Unallocated, tc.wantMonth, tc.wantPool, tc.wantUnallocated)
			}
		})
	}
}
