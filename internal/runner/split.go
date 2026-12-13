// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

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
// Root files are dealt as units of their own, so a flat top level with more
// than splitEntriesMax*n entries cannot be named within the prompt's cap
// (pathsNoteMax) and its tail would go to no copy. Grouping the root files
// under one glob entry (pathsNote names a glob as readily as a file) keeps
// the cap without leaving a file unreviewed: the glob at the top level
// ("*.EXT", one per extension present) covers exactly the root files of
// that extension, and no other unit is a root file of that extension, so
// the shards stay disjoint. A root file whose extension is unique to it
// keeps its own name: a one-file glob buys nothing. Only the root level
// groups: a directory's children already name as dir/ units under the
// entry cap, and a glob there would match nested paths too.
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
	// The prompt's cap is per shard (splitEntriesMax), so the flat top level
	// overflows only when it alone exceeds splitEntriesMax*n (the divided
	// form, as the count check in the loop below: splitEntriesMax*n at a
	// huge n would wrap and read the cap as already exceeded). Grouping is
	// the finish the shortcut above named for that case: one glob unit per
	// extension, dealt like any other unit, so a shard may carry the glob
	// beside its neighbours and still sit under the cap.
	exceedsShardCap := func(count int) bool {
		return count/splitEntriesMax > n || count/splitEntriesMax == n && count%splitEntriesMax != 0
	}
	if exceedsShardCap(len(units)) {
		type rootGroup struct {
			unit  unit
			count int
		}
		groups := map[string]*rootGroup{}
		var roots []unit
		for _, u := range units {
			// Directories name whole. A root file with no extension
			// (or a dotfile) keeps its name too: its glob would be a
			// bare "*" (the whole tree, overlapping the directory
			// units) or "*.EXT" beside a dot it would not match, and
			// either would claim files past this unit's own.
			if strings.Contains(u.name, "/") || strings.HasPrefix(u.name, ".") ||
				u.name == "*" || !strings.Contains(u.name[1:], ".") {
				roots = append(roots, u)
				continue
			}
			ext := ""
			if i := strings.LastIndexByte(u.name, '.'); i > 0 {
				ext = u.name[i:]
			}
			g, ok := groups[ext]
			if !ok {
				g = &rootGroup{unit: unit{name: "*"}}
				groups[ext] = g
			}
			g.unit.files = append(g.unit.files, u.files...)
			g.unit.name = "*" + ext
			g.count++
		}
		for _, g := range groups {
			// A group holding one file keeps its name: a glob for it buys
			// nothing and reads as covering a class it does not.
			if g.count == 1 {
				g.unit.name = g.unit.files[0]
			}
			roots = append(roots, g.unit)
		}
		units = roots
	}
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
		if exceedsShardCap(len(units) - 1 + len(children)) {
			// Kept whole, and the next largest is tried: one flat directory
			// must not stop a deep one from being split.
			whole[units[i].name] = true
			continue
		}
		// Splice in place rather than Concat: units is this function's
		// own slice (group builds and copies every run), so no caller
		// aliases it, and a Concat here copied and allocated the whole
		// unit slice on every split iteration.
		units = slices.Insert(units, i, children...)
		units = slices.Delete(units, i+len(children), i+len(children)+1)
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
			// Every shard is at the cap. The root-file grouping above
			// keeps a flat top level from reaching this with the files
			// it can name as one glob per extension; what is left past
			// here is a top level whose own units (directories kept
			// whole, or extensions past the same cap) still exceed it,
			// and those units go to no copy rather than naming a glob
			// wide enough to overlap a sibling unit's files.
			break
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

func (q laneItem) splitKey() splitKey {
	key := splitKey{q.review, q.loop}
	if q.slot != 0 {
		key.review += "\x00" + strconv.Itoa(q.slot)
	}
	return key
}

func (r *Runner) releaseSplitGroupLocked(loop *openLoop, q laneItem) {
	if !loop.started[q.groupStart(max(r.cfg.Jobs, 1))] {
		return
	}
	same := func(other laneItem) bool { return r.sameGroupLocked(q, other) }
	if slices.ContainsFunc(r.roll.queue, same) || slices.ContainsFunc(r.roll.running, same) {
		return
	}
	delete(loop.started, q.groupStart(max(r.cfg.Jobs, 1)))
	if q.slot != 0 {
		r.mu.Lock()
		delete(r.splits, q.splitKey())
		r.mu.Unlock()
	}
}

// splitCut is one in-flight cut: the first copy of a pass leads it and
// the copies that arrive while it runs wait on done, then read shards
// (written before done closes, so the close publishes them). err is the
// leader's listing failure, shared so a failed listing fails the pass
// once instead of being retried once per copy.
type splitCut struct {
	done   chan struct{}
	shards [][]string
	err    error
}

// splitInflight is the single-flight registry for splitScope, keyed by
// Runner then pass. It lives beside splitScope rather than on Runner
// because the listing it dedupes runs with no lock held: a per-pass
// entry is created by the leader before it lists and removed when the
// cut lands, so the registry holds at most one entry per concurrently
// listing pass and nothing between passes. A Runner is never copied
// after New (its mutexes forbid it), so the pointer is a stable key;
// test Runners built as literals key the same way.
var splitInflight = struct {
	sync.Mutex
	byRunner map[*Runner]map[splitKey]*splitCut
}{byRunner: map[*Runner]map[splitKey]*splitCut{}}

func claimCut(r *Runner, key splitKey) (*splitCut, bool) {
	splitInflight.Lock()
	defer splitInflight.Unlock()
	if m := splitInflight.byRunner[r]; m != nil {
		if cut, ok := m[key]; ok {
			return cut, false
		}
	}
	cut := &splitCut{done: make(chan struct{})}
	m := splitInflight.byRunner[r]
	if m == nil {
		m = map[splitKey]*splitCut{}
		splitInflight.byRunner[r] = m
	}
	m[key] = cut
	return cut, true
}

func endCut(r *Runner, key splitKey, cut *splitCut) {
	splitInflight.Lock()
	defer splitInflight.Unlock()
	if m := splitInflight.byRunner[r]; m != nil {
		if m[key] == cut {
			delete(m, key)
		}
		if len(m) == 0 {
			delete(splitInflight.byRunner, r)
		}
	}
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
	key := q.splitKey()
	// Copy on the way out: shards is shared by every copy of the pass,
	// and a caller holding the slice past the lock must not alias it (a
	// later pass reusing laneScope, or a test mutating a returned
	// scope, would rewrite another copy's scope).
	clone := func(shards [][]string) ([]string, error) {
		if q.part-1 >= len(shards) {
			return nil, nil
		}
		return slices.Clone(shards[q.part-1]), nil
	}
	// One copy leads the listing and the cut (claimCut); copies of the
	// same pass that arrive while it runs wait on its cut instead of
	// each listing the tree and cutting the same shards to discard all
	// but one: up to --jobs redundant `git ls-files` runs (capped at
	// splitMaxFiles paths each) plus splitShards cuts per pass. The
	// leader lists without mu and waiters wait without mu, so other
	// lanes' scope and session reads are not stalled behind one
	// subprocess the way holding mu across the listing would stall
	// them; only copies of this one pass wait, and only for the listing
	// they would otherwise have paid for themselves. A waiter whose
	// context is cancelled stops waiting; the leader finishes (or
	// fails) with its own context, and its listing error is shared
	// through the cut, the same failure each waiting copy would have
	// reported for its own cancelled listing.
	r.mu.Lock()
	shards, cached := r.splits[key]
	r.mu.Unlock()
	if cached {
		return clone(shards)
	}
	cut, leader := claimCut(r, key)
	if !leader {
		select {
		case <-cut.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if cut.err != nil {
			return nil, cut.err
		}
		return clone(cut.shards)
	}
	// A previous leader may have published between the cache check
	// above and this claim (it removes its registry entry only after
	// storing the cut), so check once more before listing: the
	// published cut is this pass's cut, and any waiter that found this
	// claim waits on done, so publish it through cut before closing.
	r.mu.Lock()
	if shards, cached := r.splits[key]; cached {
		r.mu.Unlock()
		cut.shards = shards
		endCut(r, key, cut)
		close(cut.done)
		return clone(cut.shards)
	}
	r.mu.Unlock()
	// A panicking listing or cut must still retire its in-flight entry
	// and wake its waiters: without this, a waiter parks forever on a
	// done channel nobody closes, and its context may be Background with
	// no cancellation to escape with. The panic re-raises after cleanup
	// so it is not swallowed; the woken waiter reads cut.err and stops
	// instead of becoming a second leader a panicking listing would
	// panic again. The err is set before endCut, under no lock: waiters
	// read it only after done closes, which happens-after this write.
	defer func() {
		if p := recover(); p != nil {
			cut.err = fmt.Errorf("split cut panicked: %v", p)
			endCut(r, key, cut)
			close(cut.done)
			panic(p)
		}
	}()
	files, err := r.subRepoFor(wt.Dir).ListFilesAtMost(ctx, splitMaxFiles)
	if err != nil {
		cut.err = err
	} else {
		cut.shards = splitShards(files, q.parts)
	}
	err = cut.err
	r.mu.Lock()
	if err == nil {
		if r.splits == nil {
			r.splits = map[splitKey][][]string{}
		}
		r.splits[key] = cut.shards
	}
	r.mu.Unlock()
	endCut(r, key, cut)
	close(cut.done)
	if err != nil {
		return nil, err
	}
	return clone(cut.shards)
}

func (r *Runner) subRepoFor(dir string) *gitx.Repo {
	if r.repo != nil {
		return r.repo.SubRepo(dir)
	}
	return gitx.Open(dir)
}

func (r *Runner) splitScopeFor(lane int, wt *gitx.Worktree) []string {
	if wt == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.laneScope[lane]
}

// runSplitPart runs one copy of a split pass under its scope. A copy whose
// part is empty (fewer parts in the tree than copies) does not run: running it
// unscoped would overlap the others.
func (r *Runner) runSplitPart(ctx context.Context, wt *gitx.Worktree, q laneItem, lane int) Result {
	scope, err := r.splitScope(ctx, wt, q)
	if err != nil {
		r.logReview(q.loop, lane, q.review, "Cannot list the tree to split %s: %v", q.review, err)
		res := Result{Review: q.review, Agent: r.pickAgent(q.review, nil), ExitCode: -1,
			Status: StatusFail, Detail: "split: cannot list the tree: " + err.Error()}
		r.publishReviewEnd(res, q.loop, lane, "", "", 1)
		return res
	}
	if len(scope) == 0 {
		r.logReview(q.loop, lane, q.review, "Split: %s part %d/%d has no files left, so it does not run",
			q.review, q.part, q.parts)
		res := Result{Review: q.review, Agent: r.pickAgent(q.review, nil), ExitCode: -1,
			Status: StatusSkipped, Detail: fmt.Sprintf("split part %d/%d: no files left", q.part, q.parts)}
		r.publishReviewEnd(res, q.loop, lane, "", "", 1)
		return res
	}
	r.logReview(q.loop, lane, q.review, "Split: %s part %d/%d: %s", q.review, q.part, q.parts,
		strings.Join(scope, ", "))
	r.mu.Lock()
	if r.laneScope == nil {
		r.laneScope = map[int][]string{}
	}
	r.laneScope[lane] = scope
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		delete(r.laneScope, lane)
		r.mu.Unlock()
	}()
	return r.runLaneReview(ctx, wt, q, lane)
}
