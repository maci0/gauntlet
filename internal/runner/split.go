// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
)

// splitEntriesMax is the most entries one shard names. It matches the
// scope block's cap (prompt's pathsNoteMax), which names at most that many
// surviving entries, so a shard within the cap is named whole.
const splitEntriesMax = 20

// splitMaxFiles is the most paths one split cut lists, the same cap the
// suggester applies (evidence's scanMaxFiles). A million-file tree's whole
// listing buys a split no better shard than the first hundred thousand paths
// do (shards name at most splitEntriesMax entries each) while keeping every
// path alive as a substring of one giant string it does not need.
const splitMaxFiles = 100_000

// splitShardsMax is the largest copy count whose empty tail shards are
// allocated too. Past it the result stops at the dealing width, so a count
// past any memory (a Config built outside parseSplit) cannot panic.
const splitShardsMax = 1 << 20

// splitShards divides a file listing into n disjoint scopes for the copies of
// one --split review. Only source files are dealt (non-code files are in no
// scope) unless the tree has none. A scope entry is a directory ("dir/") or a
// file. The tree is cut at the top level, then the largest directory is split
// into its children until none holds more than half a shard; a directory
// whose children would overflow the shards' entry caps stays whole. Units are
// dealt largest first to the lightest shard.
// The result depends on the set of listed paths alone. A shard is empty when
// there are fewer units than copies.
//
// A top level with more than splitEntriesMax*n units does not fit the entry
// caps, so its root files are grouped by extension under one glob each
// ("*.EXT"), which covers exactly the root files of that extension and keeps
// the shards disjoint. Only the root level groups: a glob below it would match
// nested paths too.
//
// A top level with more directories and extensions than the caps hold deals the
// largest ones; left counts the files of the rest, which are in no shard.
//
// n below 1 is no copy at all: an empty result. Past splitShardsMax the result
// has one shard per unit at most, and splitScope reads a part past it as an
// empty scope.
func splitShards(files []string, n int) (shards [][]string, left int) {
	if n < 1 {
		return nil, 0
	}
	type unit struct {
		name  string // "dir/" or a file path
		files []string
	}
	// group cuts a sorted run of paths that all start with prefix into its
	// children. Sorted input keeps each child's files contiguous, so a unit's
	// files are a part of fs.
	group := func(prefix string, fs []string) []unit {
		childName := func(f string) string {
			if i := strings.IndexByte(f[len(prefix):], '/'); i >= 0 {
				return f[:len(prefix)+i+1]
			}
			return f
		}
		var out []unit
		for i := 0; i < len(fs); {
			name := childName(fs[i])
			j := i + 1
			for j < len(fs) && childName(fs[j]) == name {
				j++
			}
			out = append(out, unit{name, fs[i:j]})
			i = j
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
	if len(code) == 0 {
		code = slices.Clone(files)
	}
	// git lists untracked files after the tracked ones, so the listing is two
	// sorted runs, not one.
	slices.Sort(code)
	units := group("", code)
	// count > splitEntriesMax*n, without the product: n is a flag value and
	// could wrap it.
	exceedsShardCap := func(count int) bool { return (count-1)/splitEntriesMax >= n }
	if exceedsShardCap(len(units)) {
		groups := map[string]unit{}
		var roots []unit
		for _, u := range units {
			// A directory names whole. A root file with no extension, or a
			// dotfile, keeps its name: its glob would claim other files.
			dot := strings.LastIndexByte(u.name, '.')
			if strings.HasSuffix(u.name, "/") || dot <= 0 || u.name[0] == '.' {
				roots = append(roots, u)
				continue
			}
			ext := u.name[dot:]
			groups[ext] = unit{"*" + ext, append(groups[ext].files, u.files...)}
		}
		for _, g := range groups {
			if len(g.files) == 1 {
				g.name = g.files[0]
			}
			roots = append(roots, g)
		}
		units = roots
	}
	whole := map[string]bool{} // directories too wide to name child by child
	for {
		i := -1
		for j, u := range units {
			// Largest first, then by name, so the choice does not depend on
			// the order of units.
			if strings.HasSuffix(u.name, "/") && len(u.files) > 1 && !whole[u.name] &&
				(i < 0 || len(u.files) > len(units[i].files) ||
					(len(u.files) == len(units[i].files) && u.name < units[i].name)) {
				i = j
			}
		}
		if i < 0 || len(units[i].files)*2 <= len(code)/n {
			break
		}
		children := group(units[i].name, units[i].files)
		if exceedsShardCap(len(units) - 1 + len(children)) {
			// Kept whole, and the next largest is tried: one flat directory
			// must not stop a deep one from being split.
			whole[units[i].name] = true
			continue
		}
		units = slices.Replace(units, i, i+1, children...)
	}
	slices.SortFunc(units, func(a, b unit) int {
		return cmp.Or(cmp.Compare(len(b.files), len(a.files)), strings.Compare(a.name, b.name))
	})
	// Each unit goes to the lightest shard, so no shard past the first
	// len(units) can win one.
	width := min(n, max(1, len(units)))
	shardCount := width
	if n <= splitShardsMax {
		shardCount = n
	}
	shards = make([][]string, shardCount)
	load := make([]int, width)
	for _, u := range units {
		best := -1
		for k := range width {
			if len(shards[k]) < splitEntriesMax && (best < 0 || load[k] < load[best]) {
				best = k
			}
		}
		if best < 0 {
			left += len(u.files)
			continue
		}
		shards[best] = append(shards[best], u.name)
		load[best] += len(u.files)
	}
	for _, s := range shards {
		slices.Sort(s)
	}
	return shards, left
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

// splitCut is one pass's cut, claimed by the first copy that asks for it.
// shards and err are written before done closes.
type splitCut struct {
	done   chan struct{}
	shards [][]string
	err    error
}

// claimCut returns the pass's cut and whether the caller claimed it, and so
// has to fill it with fillCut.
func (r *Runner) claimCut(key splitKey) (*splitCut, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cut, ok := r.splits[key]; ok {
		return cut, false
	}
	if r.splits == nil {
		r.splits = map[splitKey]*splitCut{}
	}
	cut := &splitCut{done: make(chan struct{})}
	r.splits[key] = cut
	return cut, true
}

// fillCut lists the tree wt holds and cuts it for every copy of q's pass. A
// failure, a panic included, reaches the copies already waiting and is then
// forgotten, so the next copy to ask lists again.
func (r *Runner) fillCut(ctx context.Context, wt *gitx.Worktree, q laneItem, lane int, cut *splitCut) {
	cut.err = errors.New("split cut panicked")
	defer func() {
		if cut.err != nil {
			r.mu.Lock()
			delete(r.splits, q.splitKey())
			r.mu.Unlock()
		}
		close(cut.done)
	}()
	files, err := r.subRepoFor(wt.Dir).ListFilesAtMost(ctx, splitMaxFiles, nil)
	if err == nil {
		var left int
		cut.shards, left = splitShards(files, q.parts)
		if left > 0 {
			r.logReview(q.loop, lane, q.review, "Split: %s leaves %s to no copy: %d parts name at most %d entries each; split into more parts to cover the rest",
				q.review, humanize.Plural(left, "file", "files"), q.parts, splitEntriesMax)
		}
	}
	cut.err = err
}

// splitScope is the scope copy q of a split pass runs under. The first copy
// of a pass to ask lists the tree its lane checkout holds and cuts it; the
// rest wait for that cut and reuse it, so the copies never overlap. A part
// outside the cut (a non-split copy, parts 0, or a part past the copies the
// cut was made for) is an empty scope: indexing would hand one copy another's
// files. The returned slice is the caller's own.
func (r *Runner) splitScope(ctx context.Context, wt *gitx.Worktree, q laneItem, lane int) ([]string, error) {
	if q.part < 1 || q.part > q.parts {
		return nil, nil
	}
	cut, claimed := r.claimCut(q.splitKey())
	if claimed {
		r.fillCut(ctx, wt, q, lane, cut)
	}
	select {
	case <-cut.done:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if cut.err != nil || q.part > len(cut.shards) {
		return nil, cut.err
	}
	return slices.Clone(cut.shards[q.part-1]), nil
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
	finish := func(status Status, detail string) Result {
		res := Result{Review: q.review, Agent: r.pickAgent(q.review, nil), ExitCode: -1,
			Status: status, Detail: detail}
		r.publishReviewEnd(res, q.loop, lane, "", "", 1)
		return res
	}
	scope, err := r.splitScope(ctx, wt, q, lane)
	if ctx.Err() != nil {
		return unstarted(q.review)
	}
	if err != nil {
		r.logReview(q.loop, lane, q.review, "Cannot list the tree to split %s: %v", q.review, err)
		return finish(StatusFail, "split: cannot list the tree: "+err.Error())
	}
	if len(scope) == 0 {
		r.logReview(q.loop, lane, q.review, "Split: %s part %d/%d has no files left, so it does not run",
			q.review, q.part, q.parts)
		return finish(StatusSkipped, fmt.Sprintf("split part %d/%d: no files left", q.part, q.parts))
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
