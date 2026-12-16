// Package namesort is the one order every named list is sent in (BOOTSTRAP.md
// section 4): by name under the Unicode root collation, ties broken by id.
//
// It is done in Go after the query because SQLite's lower() and its default
// collation fold ASCII only, so a name such as "Eclair" with an accent would
// sort after "zebra" in SQL.
package namesort

import (
	"bytes"
	"sort"

	"github.com/google/uuid"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"
)

// Sort orders items by name, then by id. A collate.Collator is not safe for
// concurrent use, so each call makes its own.
func Sort[T any](items []T, name func(T) string, id func(T) uuid.UUID) {
	c := collate.New(language.Und)
	sort.SliceStable(items, func(i, j int) bool {
		if n := c.CompareString(name(items[i]), name(items[j])); n != 0 {
			return n < 0
		}
		a, b := id(items[i]), id(items[j])
		return bytes.Compare(a[:], b[:]) < 0
	})
}
