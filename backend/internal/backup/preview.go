package backup

import (
	"bytes"
	"slices"
	"strings"
)

// Counts is what a Restore does to one kind of row (ADR 0007, D1, and N3 ruled
// 19 Dec 2026): how many rows the Household holds now that the file does not
// (Leave), how many the file holds that the Household does not (ComeBack), and
// how many are in both with different content (Changed). The three never
// overlap, and soft-deleted rows count, so the Recycle Bin is in the figures.
type Counts struct {
	Leave, ComeBack, Changed int
}

// Preview is the counts for each kind of row a Restore replaces. Users and the
// Household are not in it: a Restore never removes a User, and the Household's
// own row is one row that is always there.
type Preview struct {
	Pockets, Categories, Budgets, Expenses Counts
}

// Compare is what a Restore of file would do to a Household holding live. Rows
// are matched by id, and a Budget Period by its natural key: it is changed when
// its Budget row, its Monthly Budget or any of its allocations differs. A row's
// content is its serialised bytes, so "different" is the question the change
// hash asks of the whole Household, asked of one row. Both are in canonical
// form already, which a Rows.sections and a decoded file's CheckRows make so.
func Compare(live, file Sections) (Preview, error) {
	var p Preview
	var err error
	if p.Pockets, err = compareByKey(live.Pockets, file.Pockets, func(r Pocket) string { return r.ID }); err != nil {
		return Preview{}, err
	}
	if p.Categories, err = compareByKey(live.Categories, file.Categories, func(r Category) string { return r.ID }); err != nil {
		return Preview{}, err
	}
	if p.Expenses, err = compareByKey(live.Expenses, file.Expenses, func(r Expense) string { return r.ID }); err != nil {
		return Preview{}, err
	}
	livePeriods, err := periodFingerprints(live)
	if err != nil {
		return Preview{}, err
	}
	filePeriods, err := periodFingerprints(file)
	if err != nil {
		return Preview{}, err
	}
	p.Budgets = tally(livePeriods, filePeriods)
	return p, nil
}

func compareByKey[T any](live, file []T, key func(T) string) (Counts, error) {
	l, err := fingerprints(live, key)
	if err != nil {
		return Counts{}, err
	}
	f, err := fingerprints(file, key)
	if err != nil {
		return Counts{}, err
	}
	return tally(l, f), nil
}

func fingerprints[T any](rows []T, key func(T) string) (map[string]string, error) {
	out := make(map[string]string, len(rows))
	for _, r := range rows {
		raw, err := marshal(r)
		if err != nil {
			return nil, err
		}
		out[key(r)] = string(raw)
	}
	return out, nil
}

func tally(live, file map[string]string) Counts {
	var c Counts
	for k, lv := range live {
		fv, ok := file[k]
		switch {
		case !ok:
			c.Leave++
		case fv != lv:
			c.Changed++
		}
	}
	for k := range file {
		if _, ok := live[k]; !ok {
			c.ComeBack++
		}
	}
	return c
}

// periodFingerprints is, for each Budget Period, the bytes of its Budget row,
// its Monthly Budget (or the lack of one) and its allocations in the canonical
// order, so that a change to any of the three changes the Period's.
func periodFingerprints(s Sections) (map[string]string, error) {
	type period struct {
		budget      Budget
		monthly     *MonthlyBudget
		allocations []Allocation
	}
	periods := make(map[string]*period, len(s.Budgets))
	for _, b := range s.Budgets {
		periods[b.YearMonth] = &period{budget: b}
	}
	for i := range s.MonthlyBudgets {
		m := &s.MonthlyBudgets[i]
		if p, ok := periods[m.YearMonth]; ok {
			p.monthly = m
		}
	}
	for _, a := range s.Allocations {
		if p, ok := periods[a.YearMonth]; ok {
			p.allocations = append(p.allocations, a)
		}
	}
	out := make(map[string]string, len(periods))
	for ym, p := range periods {
		slices.SortFunc(p.allocations, func(a, b Allocation) int { return strings.Compare(a.CategoryID, b.CategoryID) })
		var buf bytes.Buffer
		for _, v := range []any{p.budget, p.monthly, p.allocations} {
			raw, err := marshal(v)
			if err != nil {
				return nil, err
			}
			buf.Write(raw)
			buf.WriteByte('\n')
		}
		out[ym] = buf.String()
	}
	return out, nil
}
