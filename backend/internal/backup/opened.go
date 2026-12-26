package backup

import "slices"

// The Budget Periods Afloat opens on its own (#374, ADR 0007, "Undo last
// restore"). The first read of the current Period writes its Budget row and
// carries the Budget forward (budget.Materialise), which is nobody changing
// anything, so the offer to undo compares the rows without such a Period.

// withoutOpenedPeriods is s without the Budget Periods opened on their own since
// the instant since, in the stored form. A Period is left out, its Budget row,
// Monthly Budget and allocations together, only when all of it says so: its
// marker is at or after since, every row of it was written at the marker's
// instant, and it holds exactly what the carry-forward gives. In any doubt it
// stays, and counts as a change. s is not modified.
func withoutOpenedPeriods(s Sections, since string) Sections {
	monthly := make(map[string]MonthlyBudget, len(s.MonthlyBudgets))
	for _, m := range s.MonthlyBudgets {
		monthly[m.YearMonth] = m
	}
	allocations := make(map[string][]Allocation, len(s.Budgets))
	for _, a := range s.Allocations {
		allocations[a.YearMonth] = append(allocations[a.YearMonth], a)
	}
	live := make(map[string]bool, len(s.Categories))
	for _, c := range s.Categories {
		live[c.ID] = c.DeletedAt == nil
	}

	// carriedOnly is whether the Period holds what budget.Materialise writes into
	// a new one, and nothing else.
	carriedOnly := func(p Budget) bool {
		held, holds := monthly[p.YearMonth]
		if holds && held.UpdatedAt != p.CreatedAt {
			return false
		}
		for _, a := range allocations[p.YearMonth] {
			if a.UpdatedAt != p.CreatedAt {
				return false
			}
		}

		// CopySource's choice among the Periods there were when this one was
		// opened: those that hold a Monthly Budget or an allocation row, the
		// nearest earlier, else the nearest later.
		var earlier, later string
		for _, b := range s.Budgets {
			if b.YearMonth == p.YearMonth || b.CreatedAt > p.CreatedAt {
				continue
			}
			if _, ok := monthly[b.YearMonth]; !ok && len(allocations[b.YearMonth]) == 0 {
				continue
			}
			switch {
			case b.YearMonth < p.YearMonth:
				earlier = max(earlier, b.YearMonth)
			case later == "" || b.YearMonth < later:
				later = b.YearMonth
			}
		}
		source := earlier
		if source == "" {
			source = later
		}

		// CopyMonthlyBudgetForward, and CopyAllocationsForward: the amounts that
		// are not none, of Categories that are not deleted. With no source both
		// maps are empty.
		from, has := monthly[source]
		if holds != has || holds && held.MonthlyBudget != from.MonthlyBudget {
			return false
		}
		carried := map[string]string{}
		for _, a := range allocations[source] {
			if a.Allocation != nil && live[a.CategoryID] {
				carried[a.CategoryID] = *a.Allocation
			}
		}
		if len(allocations[p.YearMonth]) != len(carried) {
			return false
		}
		for _, a := range allocations[p.YearMonth] {
			amount, ok := carried[a.CategoryID]
			if !ok || a.Allocation == nil || *a.Allocation != amount {
				return false
			}
		}
		return true
	}

	// Every Period is judged against the rows as they are, opened ones included:
	// each of several opened in turn carried from one before it, and one of them
	// that was changed stays in, which is enough to end the offer.
	opened := map[string]bool{}
	for _, b := range s.Budgets {
		if b.CreatedAt >= since && carriedOnly(b) {
			opened[b.YearMonth] = true
		}
	}
	if len(opened) == 0 {
		return s
	}
	s.Budgets = slices.DeleteFunc(slices.Clone(s.Budgets), func(b Budget) bool { return opened[b.YearMonth] })
	s.MonthlyBudgets = slices.DeleteFunc(slices.Clone(s.MonthlyBudgets), func(m MonthlyBudget) bool { return opened[m.YearMonth] })
	s.Allocations = slices.DeleteFunc(slices.Clone(s.Allocations), func(a Allocation) bool { return opened[a.YearMonth] })
	return s
}
