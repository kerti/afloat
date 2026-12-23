package offsite

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

// Afloat's own (#328, review R-a): a reader of an untrusted destination keeps
// only what it accepts as the pages arrive. A listing that ignores the prefix
// and sends ten thousand keys is read, and none of what the caller refused is
// held.
func hostilePages(pages, perPage int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("continuation-token"))
		keys := make([]string, 0, perPage)
		for i := range perPage {
			key := fmt.Sprintf("junk-%d-%d", page, i)
			if i == 0 && page%4 == 0 {
				key = fmt.Sprintf("keep-%d", page)
			}
			keys = append(keys, key)
		}
		more := page+1 < pages
		next := ""
		if more {
			next = strconv.Itoa(page + 1)
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
		fmt.Fprintf(&b, "<IsTruncated>%v</IsTruncated>", more)
		if next != "" {
			fmt.Fprintf(&b, "<NextContinuationToken>%s</NextContinuationToken>", next)
		}
		for _, k := range keys {
			fmt.Fprintf(&b, "<Contents><Key>%s</Key><LastModified>2026-10-01T00:30:00.000Z</LastModified><Size>10</Size></Contents>", k)
		}
		b.WriteString("</ListBucketResult>")
		_, _ = io.WriteString(w, b.String())
	}
}

func TestListKeepsOnlyWhatAcceptLetsThroughWhateverTheDestinationSends(t *testing.T) {
	c, _ := newTestClient(t, hostilePages(20, 500), nil) // 10,000 keys, the prefix ignored
	var asked int
	got, err := c.List(context.Background(), ListOptions{
		Prefix: "keep-",
		Accept: func(o ObjectInfo) bool { asked++; return len(o.Key) > 5 && o.Key[:5] == "keep-" },
	})
	if err != nil {
		t.Fatal(err)
	}
	if asked != 10000 {
		t.Errorf("Accept was asked about %d keys, want all 10000 (they are read, and judged as they arrive)", asked)
	}
	if len(got) != 5 {
		t.Fatalf("kept %d keys, want the 5 it accepted: %v", len(got), got)
	}
	for _, o := range got {
		if o.Key[:5] != "keep-" {
			t.Errorf("kept %q, which Accept refused", o.Key)
		}
	}
}

func TestListLimitCapsTheKeysReadKeptOrNot(t *testing.T) {
	c, _ := newTestClient(t, hostilePages(20, 500), nil)
	var asked int
	got, err := c.List(context.Background(), ListOptions{
		Limit:  1200,
		Accept: func(ObjectInfo) bool { asked++; return false },
	})
	var e *Error
	if !errors.As(err, &e) || e.Category != CategoryOther || got != nil {
		t.Fatalf("a listing past its Limit = %v, %v, want category other", got, err)
	}
	// The cap is checked as a page arrives, before its keys are looked at: the
	// third page (1500 keys read) is the first past 1200, and it is not judged.
	if asked != 1000 {
		t.Errorf("Accept was asked about %d keys, want the 1000 of the two pages inside the Limit", asked)
	}

	// A Limit is a lower cap and never a higher one.
	c.maxKeys = 700
	if _, err := c.List(context.Background(), ListOptions{Limit: 100000}); !errors.As(err, &e) {
		t.Errorf("a Limit above the client's cap raised it: %v", err)
	}
	// At the Limit exactly is fine.
	c.maxKeys = maxListKeys
	if got, err := c.List(context.Background(), ListOptions{Limit: 10000}); err != nil || len(got) != 10000 {
		t.Errorf("at the Limit: %d keys, %v", len(got), err)
	}
}
