// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/gitx"
)

// splitEntriesMax is the most entries one shard names. It matches the
// scope block's cap (prompt's pathsNoteMax), which names at most that many
// surviving entries, so a shard within the cap is named whole.
const splitEntriesMax = 20

// splitMaxFiles is the most paths one split cut lists, the same cap the
// suggester applies (evidence's scanMaxFiles). A million-file tree's whole
// listing buys a split no better shard than the first hundred thousand paths
// do — shards name at most splitEntriesMax entries each — while keeping every
// path alive as a substring of one giant string it does not need.
const splitMaxFiles = 100_000

// splitShardsMax is the largest copy count whose shards are materialized
// whole, empty tail included. Past it the result stops at the dealing
// width: splitScope reads a part past the result as an empty scope, so
// no caller needs the tail, and allocating a count past any memory
// (a Config built outside parseSplit can carry one) cannot panic.
const splitShardsMax = 1 << 20

// splitShards divides a file listing into n disjoint scopes for the copies of
// one --split review. Only source files are dealt (non-code files are in no
// scope) unless the tree has none. A scope entry is a directory ("dir/") or a
// file. The tree is cut at the top level, then the largest directory is split
// into its children until none holds more than half a shard; a directory
// whose children would overflow the shards' entry caps stays whole. Units are
// dealt largest first to the lightest shard.
// The result depends on the listing alone. A shard is empty when there are
// fewer units than copies.
//
// shortcut: a run whose top level alone holds more than splitEntriesMax*n
// entries (hundreds of root files) cannot be named within the cap, so the
// units past it go to no copy. Group root files under a glob entry if that
// shows up.
//
// n is a copy count: the flag path only ever passes >= 2 (parseSplit), and
// a non-split review passes 0 parts only on copies that never reach here.
// Anything below 1 is that no-copy case made total rather than a panic:
// an empty result, so a part index into it needs the caller's own guard.
//
// The dealing below works over a width capped by the unit count: a
// count past the listing can give at most one shard per unit, and every
// shard past the width is empty anyway (--split REVIEW=N is the
// operator's count, bounded only by --jobs, and a Config built outside
// parseSplit can carry a count past any memory). Dealing over the full
// count would zero a load slice of that size to learn the same thing,
// and allocating n shards would panic at a count past MaxInt/element
// size. The result therefore has n shards only up to splitShardsMax;
// past it, it has the width shards and splitScope reads a part past
// the width as an empty scope, so a tail part never runs unscoped and
// no caller needs the empty tail materialized to learn that.
func splitShards(files []string, n int) [][]string {
	if n < 1 {
		return nil
	}
	type unit struct {
		name  string // "dir/" or a file path
		files []string
	}
	group := func(prefix string, fs []string) []unit {
		// Every f carries prefix ("" at the top, the unit's name for its
		// children), so the child's name is f up to its next slash: a
		// slice of f, where prefix+rest built a fresh string per file
		// just to hash it.
		childName := func(f string) string {
			if i := strings.IndexByte(f[len(prefix):], '/'); i >= 0 {
				return f[:len(prefix)+i+1]
			}
			return f
		}
		// git ls-files output is sorted, so same-child files arrive
		// contiguously and one pass of runs needs no map: run names
		// increase strictly, and a name out of order means the listing
		// was not sorted, so fall back to the map below, which groups
		// regardless. The check is one comparison per run, not a scan
		// of the runs so far.
		var out []unit
		sorted := true
		for i := 0; i < len(fs); {
			name := childName(fs[i])
			j := i + 1
			for j < len(fs) && childName(fs[j]) == name {
				j++
			}
			if len(out) > 0 && name <= out[len(out)-1].name {
				sorted = false
				break
			}
			// Copy the run: fs[i:j] aliases the caller's listing, and
			// a later Concat in the caller would share it.
			run := make([]string, j-i)
			copy(run, fs[i:j])
			out = append(out, unit{name, run})
			i = j
		}
		if sorted {
			return out
		}
		byName := map[string][]string{}
		var order []string
		for _, f := range fs {
			name := childName(f)
			if _, seen := byName[name]; !seen {
				order = append(order, name)
			}
			byName[name] = append(byName[name], f)
		}
		out = make([]unit, 0, len(order))
		for _, name := range order {
			out = append(out, unit{name, byName[name]})
		}
		return out
	}
	// Only code is dealt: a copy handed LICENSE and a lockfile spends a whole
	// agent run on nothing. A tree with no code splits what it has.
	var code []string
	for _, f := range files {
		if evidence.IsSource(f) {
			code = append(code, f)
		}
	}
	if len(code) > 0 {
		files = code
	}
	units := group("", files)
	whole := map[string]bool{} // directories too wide to name child by child
	for {
		i := -1
		for j, u := range units {
			// Largest first; on a tie the smaller name wins, so the
			// choice does not depend on the order the listing named
			// the directories (the unsorted grouping's order).
			if strings.HasSuffix(u.name, "/") && len(u.files) > 1 && !whole[u.name] &&
				(i < 0 || len(u.files) > len(units[i].files) ||
					(len(u.files) == len(units[i].files) && u.name < units[i].name)) {
				i = j
			}
		}
		// The two comparisons against n are divided forms, not products:
		// len(files) and len(units) are bounded by the listing in memory,
		// but n is a flag value, and splitEntriesMax*n wrapping negative
		// at a huge n would read the entry cap as already exceeded (or
		// never exceeded) the wrong way. Dividing first is exact here
		// because the left operands are integers: f*2*n <= L iff
		// f*2 <= L/n, and count > 20*n iff count/20 > n, or count/20 == n
		// with a remainder.
		if i < 0 || len(units[i].files)*2 <= len(files)/n {
			break
		}
		children := group(units[i].name, units[i].files)
		count := len(units) - 1 + len(children)
		if count/splitEntriesMax > n || count/splitEntriesMax == n && count%splitEntriesMax != 0 {
			// Kept whole, and the next largest is tried: one flat directory
			// must not stop a deep one from being split.
			whole[units[i].name] = true
			continue
		}
		units = slices.Concat(units[:i], children, units[i+1:])
	}
	slices.SortFunc(units, func(a, b unit) int {
		return cmp.Or(cmp.Compare(len(b.files), len(a.files)), strings.Compare(a.name, b.name))
	})
	// Dealing width: no shard past the first len(units) can win a unit
	// (the lightest empty shard is the first empty one, and a unit is
	// dealt only while an under-cap shard remains), so the search and
	// the load slice stop there. The shards past the width stay empty.
	width := min(n, max(1, len(units)))
	// Materialize the empty tail only while the count is allocatable:
	// n shards at 24 bytes each past splitShardsMax is the allocation
	// that panicked, and past the width every tail shard is empty, so
	// splitScope's past-the-result guard answers those parts already.
	shardCount := width
	if n <= splitShardsMax {
		shardCount = n
	}
	shards := make([][]string, shardCount)
	load := make([]int, width)
	for _, u := range units {
		best := -1
		for k := range width {
			if len(shards[k]) < splitEntriesMax && (best < 0 || load[k] < load[best]) {
				best = k
			}
		}
		if best < 0 {
			break // every shard is at the cap: see the shortcut above
		}
		shards[best] = append(shards[best], u.name)
		load[best] += len(u.files)
	}
	for _, s := range shards {
		slices.Sort(s)
	}
	return shards
}

// splitKey names one split pass: a review's shards are cut once per loop.
type splitKey struct {
	review string
	loop   int
}

// splitScope is the scope copy q of a split pass runs under. The first copy
// of a pass to ask lists the tree its lane checkout holds and cuts it; the
// rest reuse that cut, so the copies never overlap. A part outside the cut
// (a non-split copy, parts 0, or a part past the copies the cut was made
// for) is an empty scope rather than an index into another copy's shard:
// indexing would hand one copy another's files, overlapping their work.
func (r *Runner) splitScope(ctx context.Context, wt *gitx.Worktree, q laneItem) ([]string, error) {
	if q.part < 1 || q.part > q.parts {
		return nil, nil
	}
	key := splitKey{q.review, q.loop}
	// The listing and the cut run without mu: `git ls-files` over a large
	// tree is the slow part, and holding the runner's lock across it stalls
	// every other lane's scope and session reads behind one subprocess.
	// Copies of the same pass that arrive together may each cut the same
	// listing; the result depends on the listing alone, so the cuts agree
	// and the loser's is simply discarded.
	r.mu.Lock()
	shards, ok := r.splits[key]
	r.mu.Unlock()
	if !ok {
		files, err := gitx.Open(wt.Dir).ListFilesAtMost(ctx, splitMaxFiles)
		if err != nil {
			return nil, err
		}
		shards = splitShards(files, q.parts)
		r.mu.Lock()
		if existing, raced := r.splits[key]; raced && existing != nil {
			shards = existing
		} else {
			if r.splits == nil {
				r.splits = map[splitKey][][]string{}
			}
			r.splits[key] = shards
		}
		r.mu.Unlock()
	}
	if q.part-1 >= len(shards) {
		return nil, nil
	}
	// Copy: shards is shared by every copy of the pass, and a caller
	// holding the slice past the lock must not alias it (a later pass
	// reusing laneScope, or a test mutating a returned scope, would
	// rewrite another copy's scope).
	return slices.Clone(shards[q.part-1]), nil
}

// scopeFor is the scope a review in lane runs under: its split part when it
// is one, else the operator's --paths.
func (r *Runner) scopeFor(lane int, wt *gitx.Worktree) []string {
	if wt == nil {
		return r.cfg.Paths
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.laneScope[lane]; ok {
		return s
	}
	return r.cfg.Paths
}

// runSplitPart runs one copy of a split pass under its scope. A copy whose
// part is empty (fewer parts in the tree than copies) does not run: running it
// unscoped would overlap the others.
func (r *Runner) runSplitPart(ctx context.Context, wt *gitx.Worktree, q laneItem) Result {
	scope, err := r.splitScope(ctx, wt, q)
	if err != nil {
		r.logReview(q.loop, q.lane, q.review, "Cannot list the tree to split %s: %v", q.review, err)
		res := Result{Review: q.review, Agent: r.pickAgent(q.review, nil), ExitCode: -1,
			Status: StatusFail, Detail: "split: cannot list the tree: " + err.Error()}
		r.publishReviewEnd(res, q.loop, "", "", 1)
		return res
	}
	if len(scope) == 0 {
		r.logReview(q.loop, q.lane, q.review, "Split: %s part %d/%d has no files left, so it does not run",
			q.review, q.part, q.parts)
		res := Result{Review: q.review, Agent: r.pickAgent(q.review, nil), ExitCode: -1,
			Status: StatusSkipped, Detail: fmt.Sprintf("split part %d/%d: no files left", q.part, q.parts)}
		r.publishReviewEnd(res, q.loop, "", "", 1)
		return res
	}
	r.logReview(q.loop, q.lane, q.review, "Split: %s part %d/%d: %s", q.review, q.part, q.parts,
		strings.Join(scope, ", "))
	r.mu.Lock()
	if r.laneScope == nil {
		r.laneScope = map[int][]string{}
	}
	r.laneScope[q.lane] = scope
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.laneScope, q.lane)
		r.mu.Unlock()
	}()
	return r.runLaneReview(ctx, wt, q.review, q.loop, q.lane, q.idx)
}
