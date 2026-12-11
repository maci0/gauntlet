// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"sync"
	"testing"
)

// Every queued occurrence is taken exactly once when takers compete, and
// none is taken twice: a duplicate take runs a review twice and a lost one
// abandons it. takeNext's lock is the only thing deciding that, so the
// proof has to race the takers, as the lane drain in reviewcap_extra_test.go
// does for nextFor; the sequential queue exercised here is what
// runLoopSequential and abandonQueue drain.
func TestTakeNextHandsEveryOccurrenceOnceUnderContention(t *testing.T) {
	const total = 64
	names := make([]string, total)
	for i := range names {
		names[i] = "dup-review"
	}
	r := &Runner{bus: NewBus(), st: &Stats{}}
	r.setPending(names)

	got := make([]queued, 0, total)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				q, ok := r.takeNext()
				if !ok {
					return
				}
				mu.Lock()
				got = append(got, q)
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if len(got) != total {
		t.Fatalf("took %d occurrences, want %d", len(got), total)
	}
	seen := make(map[int]bool, total)
	for _, q := range got {
		if seen[q.seq] {
			t.Fatalf("occurrence seq %d taken twice", q.seq)
		}
		seen[q.seq] = true
	}
	for seq := range total {
		if !seen[seq] {
			t.Fatalf("occurrence seq %d never taken", seq)
		}
	}
	if _, ok := r.takeNext(); ok {
		t.Fatal("queue still hands out work after the drain")
	}
	r.pendingMu.Lock()
	taken := append([]queued(nil), r.taken...)
	r.pendingMu.Unlock()
	if len(taken) != total {
		t.Fatalf("taken log holds %d occurrences, want %d", len(taken), total)
	}
	for _, q := range taken {
		if !seen[q.seq] {
			t.Fatalf("taken log holds seq %d, which was never handed out", q.seq)
		}
	}
}
