// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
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

// TestScopeForHandsEachLaneItsOwnBand pins the per-band state the banded
// split relies on: laneScope is keyed by lane, and scopeFor must return
// exactly the registering lane's scope, never another lane's and never
// the operator's --paths while a band is registered. The disjoint-scope
// run tests read this seam only through logged scopes and prompt
// bodies, so a scopeFor that ignored the lane key (every lane reading
// lane 0's band, or all lanes falling back to --paths) would overlap
// every copy's work while those logs still look right. Two bands are
// forced, and a lane with no registration reads --paths, so the
// fallback is asserted too rather than assumed.
func TestScopeForHandsEachLaneItsOwnBand(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	r.cfg.Paths = []string{"operator/"}
	wt := &gitx.Worktree{Dir: t.TempDir()}
	band0 := []string{"band-zero/"}
	band1 := []string{"band-one/", "only-one.go"}
	r.mu.Lock()
	r.laneScope = map[int][]string{0: band0, 1: band1}
	r.mu.Unlock()

	if got := r.scopeFor(0, wt); !slices.Equal(got, band0) {
		t.Errorf("lane 0 scope = %v, want its own band %v", got, band0)
	}
	if got := r.scopeFor(1, wt); !slices.Equal(got, band1) {
		t.Errorf("lane 1 scope = %v, want its own band %v", got, band1)
	}
	// An unregistered lane (a non-split review on a lane beside split
	// copies) reads the operator's --paths, not a neighbour's band.
	if got := r.scopeFor(2, wt); !slices.Equal(got, r.cfg.Paths) {
		t.Errorf("unregistered lane 2 scope = %v, want --paths %v", got, r.cfg.Paths)
	}
	// A nil worktree never carries a band, split or not.
	if got := r.scopeFor(0, nil); !slices.Equal(got, r.cfg.Paths) {
		t.Errorf("nil-worktree lane 0 scope = %v, want --paths %v", got, r.cfg.Paths)
	}
	// The registration clears with the part (runSplitPart's deferred
	// delete): the lane then reads --paths again, not the finished
	// band's scope a later non-split review would wrongly inherit.
	r.mu.Lock()
	delete(r.laneScope, 0)
	r.mu.Unlock()
	if got := r.scopeFor(0, wt); !slices.Equal(got, r.cfg.Paths) {
		t.Errorf("cleared lane 0 scope = %v, want --paths %v", got, r.cfg.Paths)
	}
	if got := r.scopeFor(1, wt); !slices.Equal(got, band1) {
		t.Errorf("lane 1 scope after lane 0 cleared = %v, want its band %v", got, band1)
	}
}
