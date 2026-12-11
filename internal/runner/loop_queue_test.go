// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"slices"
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

// A listing in any order cuts the same split shards: splitScope lists
// through git, whose output is sorted today, but a cut that changed with
// input order would deal one file to two copies (or none) the day
// ls-files ordering changed, and that order is no part of the contract
// the copies replay from. Reversed and interleaved listings exercise
// the map grouping behind the sorted run fast path in splitShards.
// Two directories with the same file count tie for the subdivision the
// entry cap allows only one of: with n=2 the cap admits splitting one of
// alpha/beta (30 children each) but not both, so which one is split
// decides the cut. The tie must break on the name, not on which directory
// the listing named first, or the same tree cut from a reversed listing
// hands the copies different scopes — the listing-alone contract above,
// at the cap the small listing never reaches.
func TestSplitShardsIndependentOfListingOrder(t *testing.T) {
	sorted := []string{
		"a/w.go", "a/x.go", "a/y.go", "a/z.go",
		"b/p/q.go", "b/p/r.go", "b/s.go", "b/t.go",
		"c/zz.go", "main.go",
	}
	reversed := slices.Clone(sorted)
	slices.Reverse(reversed)
	interleaved := []string{
		"b/s.go", "a/z.go", "main.go", "b/p/q.go", "a/w.go",
		"c/zz.go", "b/t.go", "a/y.go", "b/p/r.go", "a/x.go",
	}
	for _, n := range []int{2, 3, 4} {
		want := splitShards(sorted, n)
		for name, listing := range map[string][]string{
			"reversed": reversed, "interleaved": interleaved,
		} {
			if got := splitShards(listing, n); !slices.EqualFunc(want, got, slices.Equal[[]string]) {
				t.Fatalf("n=%d %s listing cut %v, sorted listing cut %v", n, name, got, want)
			}
		}
	}
}

func TestSplitShardsTieBreakIndependentOfListingOrder(t *testing.T) {
	var sorted []string
	for _, d := range []string{"alpha", "beta"} {
		for c := range 30 {
			for f := range 2 {
				sorted = append(sorted, fmt.Sprintf("%s/c%02d/f%d.go", d, c, f))
			}
		}
	}
	for f := range 30 {
		sorted = append(sorted, fmt.Sprintf("gamma/f%02d.go", f))
	}
	reversed := slices.Clone(sorted)
	slices.Reverse(reversed)
	want := splitShards(sorted, 2)
	if got := splitShards(reversed, 2); !slices.EqualFunc(want, got, slices.Equal[[]string]) {
		t.Fatalf("reversed listing cut %v, sorted listing cut %v", got, want)
	}
	whole := map[string]int{}
	for _, s := range want {
		for _, e := range s {
			if e == "alpha/" {
				whole["alpha"]++
			}
			if e == "beta/" {
				whole["beta"]++
			}
		}
	}
	if whole["alpha"]+whole["beta"] != 1 {
		t.Fatalf("tied directories named whole: %v, want exactly one of %v", whole, want)
	}
}
