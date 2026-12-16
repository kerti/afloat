package namesort_test

import (
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/kerti/afloat/backend/internal/namesort"
)

type item struct {
	id   uuid.UUID
	name string
}

func sorted(items []item) []string {
	namesort.Sort(items, func(i item) string { return i.name }, func(i item) uuid.UUID { return i.id })
	out := make([]string, 0, len(items))
	for _, i := range items {
		out = append(out, i.name)
	}
	return out
}

func TestSortFoldsCaseAndAccents(t *testing.T) {
	got := sorted([]item{{name: "zebra"}, {name: "Éclair"}, {name: "apple"}, {name: "Banana"}})
	want := []string{"apple", "Banana", "Éclair", "zebra"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("order = %q, want %q", got, want)
	}
}

func TestSortBreaksATieById(t *testing.T) {
	lo := uuid.MustParse("01900000-0000-7000-8000-000000000001")
	hi := uuid.MustParse("01900000-0000-7000-8000-000000000002")
	items := []item{{id: hi, name: "Sam"}, {id: lo, name: "Sam"}}
	namesort.Sort(items, func(i item) string { return i.name }, func(i item) uuid.UUID { return i.id })
	if items[0].id != lo || items[1].id != hi {
		t.Errorf("tie order = %v, want the lower id first", items)
	}
}
