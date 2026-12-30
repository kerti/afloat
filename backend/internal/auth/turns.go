package auth

import (
	"context"
	"sync"

	"github.com/google/uuid"
)

// turns lets one caller per User through at a time. The zero value is ready.
//
// The Argon2 permit cannot do this: up to the cap's worth of callers hold one at
// once, so that many guesses sent together would all read the throttle before the
// first had recorded its failure (#448).
type turns struct {
	mu sync.Mutex
	of map[uuid.UUID]*turn
}

type turn struct {
	// taken holds one token while somebody has the turn.
	taken chan struct{}
	// callers are the holder and those waiting; the last to go drops the entry.
	callers int
}

// take waits for the User's turn, bounded by ctx, and gives the function that
// hands it on, which is safe to call more than once.
func (t *turns) take(ctx context.Context, user uuid.UUID) (handOn func(), err error) {
	t.mu.Lock()
	if t.of == nil {
		t.of = map[uuid.UUID]*turn{}
	}
	mine, ok := t.of[user]
	if !ok {
		mine = &turn{taken: make(chan struct{}, 1)}
		t.of[user] = mine
	}
	mine.callers++
	t.mu.Unlock()

	leave := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if mine.callers--; mine.callers == 0 {
			delete(t.of, user)
		}
	}
	select {
	case mine.taken <- struct{}{}:
		return sync.OnceFunc(func() {
			<-mine.taken
			leave()
		}), nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}
