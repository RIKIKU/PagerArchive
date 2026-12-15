package server

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// R33c: a user's searches take turns, one given up on leaves the queue, and
// nothing is kept for a user with none.
func TestSearchTurns(t *testing.T) {
	var turns searchTurns
	var now, peak atomic.Int32
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			if err := turns.run(t.Context(), 1, 3, time.Minute, func() error {
				n := now.Add(1)
				defer now.Add(-1)
				for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
				}
				time.Sleep(time.Millisecond)
				return nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if peak.Load() != 3 {
		t.Errorf("%d ran at once, want 3", peak.Load())
	}

	hold, held := make(chan struct{}), make(chan struct{})
	wg.Go(func() {
		_ = turns.run(t.Context(), 1, 1, time.Minute, func() error { close(held); <-hold; return nil })
	})
	<-held
	never := func() error { t.Error("a search ran out of turn"); return nil }
	if err := turns.run(t.Context(), 1, 1, time.Millisecond, never); !errors.Is(err, errTooManySearches) {
		t.Errorf("a wait that ran out: %v", err)
	}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if err := turns.run(gone, 1, 1, time.Minute, never); !errors.Is(err, context.Canceled) {
		t.Errorf("a request given up on: %v", err)
	}
	ran := false
	if err := turns.run(t.Context(), 2, 1, time.Millisecond, func() error { ran = true; return nil }); err != nil || !ran {
		t.Errorf("another user's search: ran %t, %v", ran, err)
	}
	close(hold)
	wg.Wait()
	if len(turns.users) != 0 {
		t.Errorf("%d users kept, want none", len(turns.users))
	}
}
