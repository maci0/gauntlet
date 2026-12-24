// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
		want, _ := splitShards(sorted, n)
		for name, listing := range map[string][]string{
			"reversed": reversed, "interleaved": interleaved,
		} {
			if got, _ := splitShards(listing, n); !slices.EqualFunc(want, got, slices.Equal[[]string]) {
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
	want, _ := splitShards(sorted, 2)
	if got, _ := splitShards(reversed, 2); !slices.EqualFunc(want, got, slices.Equal[[]string]) {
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
// split relies on: laneScope is keyed by lane, and reviewScope must return
// exactly the registering lane's scope, never another lane's and never
// the operator's --paths while a band is registered. The disjoint-scope
// run tests read this seam only through logged scopes and prompt
// bodies, so a reviewScope that ignored the lane key (every lane reading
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

	if got := r.reviewScope("code-review", 0, wt); !slices.Equal(got, band0) {
		t.Errorf("lane 0 scope = %v, want its own band %v", got, band0)
	}
	if got := r.reviewScope("code-review", 1, wt); !slices.Equal(got, band1) {
		t.Errorf("lane 1 scope = %v, want its own band %v", got, band1)
	}
	// An unregistered lane (a non-split review on a lane beside split
	// copies) reads the operator's --paths, not a neighbour's band.
	if got := r.reviewScope("code-review", 2, wt); !slices.Equal(got, r.cfg.Paths) {
		t.Errorf("unregistered lane 2 scope = %v, want --paths %v", got, r.cfg.Paths)
	}
	// A nil worktree never carries a band, split or not.
	if got := r.reviewScope("code-review", 0, nil); !slices.Equal(got, r.cfg.Paths) {
		t.Errorf("nil-worktree lane 0 scope = %v, want --paths %v", got, r.cfg.Paths)
	}
	// The registration clears with the part (runSplitPart's deferred
	// delete): the lane then reads --paths again, not the finished
	// band's scope a later non-split review would wrongly inherit.
	r.mu.Lock()
	delete(r.laneScope, 0)
	r.mu.Unlock()
	if got := r.reviewScope("code-review", 0, wt); !slices.Equal(got, r.cfg.Paths) {
		t.Errorf("cleared lane 0 scope = %v, want --paths %v", got, r.cfg.Paths)
	}
	if got := r.reviewScope("code-review", 1, wt); !slices.Equal(got, band1) {
		t.Errorf("lane 1 scope after lane 0 cleared = %v, want its band %v", got, band1)
	}
}

// TestSplitShardsPartitionEveryFileOnceAtOddSizes pins the banded-vs-
// one-thread partition contract at sizes the balanced fixtures skip:
// odd file counts, fewer files than bands, and one file. The one-thread
// cut is splitShards itself; the banded form is its shards read back
// through covers, so the assertion is that the bands partition the
// listing: every source file in exactly one band, no band naming a
// file twice, and every band non-empty exactly when there are at
// least as many files as bands (an empty band is the caller's skip
// signal, never an unscoped fallback). A dealing fault that dropped
// the last short batch, dealt a unit twice, or started a band one
// unit late at an odd size passes the balanced cover test and is
// caught here. Non-source files stay in no band, as in
// TestSplitShardsCoverEveryFileOnce.
func TestSplitShardsPartitionEveryFileOnceAtOddSizes(t *testing.T) {
	listing := func(n int) []string {
		files := make([]string, 0, n+1)
		for i := range n {
			files = append(files, fmt.Sprintf("pkg%02d/f%d.go", i%3, i))
		}
		return append(files, "README.md")
	}
	for _, tc := range []struct{ files, bands int }{
		{1, 4}, {2, 4}, {5, 4}, {7, 3}, {11, 5}, {3, 2},
	} {
		files := listing(tc.files)
		shards, _ := splitShards(files, tc.bands)
		if len(shards) != tc.bands {
			t.Fatalf("files=%d bands=%d: %d shards, want %d", tc.files, tc.bands, len(shards), tc.bands)
		}
		for _, f := range files {
			hits := 0
			for _, s := range shards {
				if covers(s, f) {
					hits++
				}
			}
			want := 0
			if strings.HasSuffix(f, ".go") {
				want = 1
			}
			if hits != want {
				t.Fatalf("files=%d bands=%d: %s in %d shards, want %d: %v", tc.files, tc.bands, f, hits, want, shards)
			}
		}
		for k, s := range shards {
			if len(s) > splitEntriesMax {
				t.Errorf("files=%d bands=%d: shard %d has %d entries, over cap %d", tc.files, tc.bands, k, len(s), splitEntriesMax)
			}
			seen := map[string]bool{}
			for _, e := range s {
				if seen[e] {
					t.Errorf("files=%d bands=%d: shard %d names %q twice: %v", tc.files, tc.bands, k, e, s)
				}
				seen[e] = true
			}
			if tc.files >= tc.bands && len(s) == 0 {
				t.Errorf("files=%d bands=%d: shard %d empty, want work while files outnumber bands: %v", tc.files, tc.bands, k, shards)
			}
		}
		reversed := slices.Clone(files)
		slices.Reverse(reversed)
		if got, _ := splitShards(reversed, tc.bands); !slices.EqualFunc(shards, got, slices.Equal[[]string]) {
			t.Fatalf("files=%d bands=%d: reversed listing cut %v, want %v", tc.files, tc.bands, got, shards)
		}
	}
}

// A second loop of the same split pass must re-cut, not replay batch 1's
// bands. splitScope caches by (review, loop); a key that dropped the loop
// would hand batch 2 batch 1's shards, so a tree that gained a file
// between loops would be split as if it had not. Drain loop 1
// concurrently (every copy once, its own shard byte-for-byte against the
// one-thread cut), add a file, then drain loop 2 the same way and compare
// every part against the fresh one-thread cut of the new listing. The
// bands are forced (>1 part, every part non-empty) so a one-thread
// fallback cannot pass by comparing the cut with itself.
func TestSplitScopeSecondLoopRecutsBandVsOneThread(t *testing.T) {
	repo := testRepo(t)
	for _, d := range []string{"nalpha", "nbravo", "ncharlie", "ndelta"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
		for f := range 3 {
			if err := os.WriteFile(filepath.Join(repo, d, fmt.Sprintf("f%d.go", f)), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	wt := &gitx.Worktree{Dir: repo}
	r := &Runner{bus: NewBus(), st: &Stats{}}
	const parts = 4
	drain := func(loop int) [][]string {
		got := make([][]string, parts)
		errs := make([]error, parts)
		var wg sync.WaitGroup
		for part := range parts {
			wg.Add(1)
			go func(part int) {
				defer wg.Done()
				got[part], errs[part] = r.splitScope(t.Context(), wt, laneItem{review: "sec-review", loop: loop, part: part + 1, parts: parts}, 0)
			}(part)
		}
		wg.Wait()
		for part := range parts {
			if errs[part] != nil {
				t.Fatalf("loop %d part %d: %v", loop, part+1, errs[part])
			}
			if len(got[part]) == 0 {
				t.Fatalf("loop %d part %d: empty band, want forced multi-band work in %v", loop, part+1, got)
			}
		}
		return got
	}
	listing := func() []string {
		return strings.Split(strings.TrimSpace(gitOut(t, repo, "ls-files")), "\n")
	}
	covered := func(bands [][]string, f string) bool {
		for _, b := range bands {
			if covers(b, f) {
				return true
			}
		}
		return false
	}
	for loop := 1; loop <= 2; loop++ {
		if loop == 2 {
			if err := os.MkdirAll(filepath.Join(repo, "necho"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "necho", "new.go"), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitOut(t, repo, "add", "-A")
			gitOut(t, repo, "commit", "-qm", "grow")
		}
		got := drain(loop)
		want, _ := splitShards(listing(), parts)
		for part := range parts {
			if !slices.Equal(got[part], want[part]) {
				t.Errorf("loop %d part %d scope = %v, want one-thread shard %v", loop, part+1, got[part], want[part])
			}
		}
		if loop == 2 && !covered(got, "necho/new.go") {
			t.Errorf("loop 2 bands %v miss the file added after loop 1: stale batch-1 cut replayed", got)
		}
	}
}

// Concurrent copies of one split pass still share one cut and one listing:
// every part reads back its own shard, the shards are the deterministic
// splitShards cut, and no copy aliases another's returned slice.
func TestSplitScopeConcurrentCopiesShareOneCut(t *testing.T) {
	repo := testRepo(t)
	for _, d := range []string{"calpha", "cbravo", "ccharlie", "cdelta"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
		for f := range 3 {
			if err := os.WriteFile(filepath.Join(repo, d, fmt.Sprintf("f%d.go", f)), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	wt := &gitx.Worktree{Dir: repo}
	r := &Runner{bus: NewBus(), st: &Stats{}}
	const parts = 4
	want, _ := splitShards(strings.Split(strings.TrimSpace(gitOut(t, repo, "ls-files")), "\n"), parts)
	var wg sync.WaitGroup
	errs := make([]error, parts)
	got := make([][]string, parts)
	for part := range parts {
		wg.Add(1)
		go func(part int) {
			defer wg.Done()
			got[part], errs[part] = r.splitScope(t.Context(), wt, laneItem{review: "sec-review", loop: 1, part: part + 1, parts: parts}, 0)
		}(part)
	}
	wg.Wait()
	for part := range parts {
		if errs[part] != nil {
			t.Fatalf("part %d: %v", part+1, errs[part])
		}
		if !slices.Equal(got[part], want[part]) {
			t.Errorf("part %d scope = %v, want %v", part+1, got[part], want[part])
		}
	}
	if len(got[0]) > 0 {
		got[0][0] = "mutated/"
	}
	again, err := r.splitScope(t.Context(), wt, laneItem{review: "sec-review", loop: 1, part: 1, parts: parts}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again, want[0]) {
		t.Errorf("cached scope after caller mutation = %v, want %v", again, want[0])
	}
}
