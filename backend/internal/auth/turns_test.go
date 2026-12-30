package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestTurnsAreOnePerUserAndLeaveNothingBehind(t *testing.T) {
	var ts turns
	a, b := uuid.New(), uuid.New()

	handOnA, err := ts.take(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	// Another User does not wait for the first.
	handOnB, err := ts.take(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	handOnB()

	// A caller that gives up while waiting gets its context's error.
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ts.take(gone, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("a caller that left = %v, want context.Canceled", err)
	}

	next := make(chan func())
	go func() {
		handOn, err := ts.take(context.Background(), a)
		if err != nil {
			t.Error(err)
		}
		next <- handOn
	}()
	select {
	case <-next:
		t.Fatal("two callers had one User's turn")
	default:
	}
	handOnA()
	handOnA() // safe twice
	(<-next)()

	if len(ts.of) != 0 {
		t.Errorf("%d entries left behind", len(ts.of))
	}
}
