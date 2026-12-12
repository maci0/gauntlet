// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"sync"
	"sync/atomic"
	"testing"
)

// Concurrent readings past the ceiling stop the launch once: the first
// crossing wins, later ones neither stop again nor overwrite the figure
// spent reports. Two pumps call reading at once (the envelope path and the
// transcript watcher in attempt.go), so the tripped guard has to be raced,
// not only read serially as the existing cap tests do; a second stop call
// is invisible to a context cancel, which is why it is counted here.
func TestReviewCapStopsOnceUnderConcurrentReadings(t *testing.T) {
	const limit = 1000
	var stops atomic.Int32
	stop := func() { stops.Add(1) }
	c := newReviewCap(limit, stop)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		wg.Go(func() {
			<-start
			c.reading(limit + 7)
			c.reading(limit + 99)
		})
	}
	close(start)
	wg.Wait()

	if got := stops.Load(); got != 1 {
		t.Fatalf("stop called %d times, want 1", got)
	}
	tokens, tripped := c.spent()
	if !tripped || tokens != limit+7 {
		t.Fatalf("spent = %d, %v; want %d, true", tokens, tripped, limit+7)
	}
	// A reading below the ceiling after the trip changes neither.
	c.reading(limit - 1)
	if again, _ := c.spent(); again != tokens {
		t.Fatalf("spent moved to %d after a later reading, want %d", again, tokens)
	}
	// A cap with no budget never trips, even raced.
	unbounded := newReviewCap(0, stop)
	for range 8 {
		wg.Go(func() { unbounded.reading(limit) })
	}
	wg.Wait()
	if _, tripped := unbounded.spent(); tripped {
		t.Fatal("a zero-limit cap tripped")
	}
	if got := stops.Load(); got != 1 {
		t.Fatalf("stop called %d times after the unbounded cap, want 1", got)
	}
}
