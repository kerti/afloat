package auth_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

// Failures on one key, concurrent, still count N. The first failure on a key is
// an INSERT, and N workers can all find no row: the insert that loses the race
// waits for the winner, takes no row, and goes on to lock the winner's row and
// add to it (auth/backoff.go). An update-only path would lose the failures that
// saw no row; a blind insert would fail with a duplicate key.
func TestConcurrentFailuresOnOneKeyCountEveryOne(t *testing.T) {
	const workers = 24
	h := newHarness(t, func() time.Time { return fixedNow })
	fx, _, maxBackoff := loadBackoffFixture(t)

	fail := func(key string) {
		t.Helper()
		var wg sync.WaitGroup
		errs := make(chan error, workers)
		start := make(chan struct{})
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs <- h.auth.RecordLoginFailureForTest(context.Background(), key, fixedNow)
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("recordLoginFailure(%s): %v", key, err)
			}
		}
	}

	// Fresh keys, so every round is an insert race, not an update.
	for round := 0; round < 5; round++ {
		key := fmt.Sprintf("ip:race-%d", round)
		fail(key)
		failures, window := h.rowOf(t, key)
		if failures != workers {
			t.Fatalf("%s: failure_count = %d after %d concurrent first failures, want %d", key, failures, workers, workers)
		}
		// Past the fixture's cap (its curve reaches max_backoff well before 24).
		if window != maxBackoff.Seconds() {
			t.Errorf("%s: window = %vs, want the cap, %vs", key, window, maxBackoff.Seconds())
		}
	}

	// An existing row: every failure is an update, one write transaction after another.
	const key = "ip:race-existing"
	fx.recordFailure(t, h, key, fixedNow)
	fail(key)
	if failures, _ := h.rowOf(t, key); failures != workers+1 {
		t.Errorf("%s: failure_count = %d, want %d", key, failures, workers+1)
	}
}
