package offsite

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"
)

// Afloat's own (#328): the one scrypt slot is what keeps two requests that each
// derive a 128 MiB key from running at once on a small host (ADR 0007,
// Consequences). The slot is one, and a second decrypt waits for it.
func TestTwoDecryptsTakeTurnsAtTheOneSlotAndTheSecondIsBoundedByItsOwnDeadline(t *testing.T) {
	if cap(scryptSlot) != 1 {
		t.Fatalf("the scrypt slot holds %d at once, want 1", cap(scryptSlot))
	}
	golden := readTestdata(t, "golden-wf17.age")

	release, err := acquireSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	finished := make(chan error, 2)
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out bytes.Buffer
			finished <- Decrypt(context.Background(), &out, bytes.NewReader(golden), goldenPassphrase, testCap)
		}()
	}
	select {
	case err := <-finished:
		t.Fatalf("a decrypt finished (%v) while the slot was held by another", err)
	case <-time.After(300 * time.Millisecond):
	}

	// A third, with a deadline of its own, gives up at it and spends nothing.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	if err := Decrypt(ctx, &out, bytes.NewReader(golden), goldenPassphrase, testCap); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("a decrypt queued behind the slot = %v, want its own deadline", err)
	}
	if out.Len() != 0 {
		t.Errorf("a decrypt that never got the slot wrote %d bytes", out.Len())
	}

	release()
	wg.Wait()
	close(finished)
	for err := range finished {
		if err != nil {
			t.Errorf("a queued decrypt = %v, want it to open the file once the slot was free", err)
		}
	}
}

// Afloat's own (#358): one derive at a time bounds memory only if the last
// derive's buffer is collected before the next one allocates.
func TestReleasingTheSlotCollectsBeforeTheNextHolder(t *testing.T) {
	release, err := acquireSlot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	release()
	runtime.ReadMemStats(&after)
	if after.NumGC <= before.NumGC {
		t.Fatalf("releasing the slot ran no collection (NumGC %d, then %d)", before.NumGC, after.NumGC)
	}
}
