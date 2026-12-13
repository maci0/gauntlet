// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/prompt"
)

type policyKey struct {
	review string
	lane   int
}

type policyResult struct {
	tree, scope, prompt string
	loop                int
	changed             bool
}

type policyStart struct {
	repo  *gitx.Repo
	key   policyKey
	state policyResult
}

func (r *Runner) policyReviewStart(ctx context.Context, review string, loop, lane int, wt *gitx.Worktree) (policyStart, string) {
	s := &r.settings
	s.mu.Lock()
	enabled := s.adaptive || s.frequency || s.skipPaths
	s.mu.Unlock()
	if !enabled || ctx.Err() != nil {
		return policyStart{}, ""
	}

	paths := r.reviewScope(review, lane, wt)
	key := policyKey{review: review}
	if wt != nil && len(paths) > 0 {
		key.lane = lane
	}
	s.mu.Lock()
	frequency, skip := s.frequency, s.skipPaths
	last := s.reviews[key]
	s.mu.Unlock()

	repo := r.repo
	if wt != nil {
		if r.repo != nil {
			repo = r.repo.SubRepo(wt.Dir)
		} else {
			repo = gitx.Open(wt.Dir)
		}
	}
	start := policyStart{repo: repo, key: key}
	if repo == nil {
		return start, ""
	}
	rev, ok := r.cfg.Set.Get(review)
	if !ok {
		return start, ""
	}
	body, err := rev.Body()
	if err != nil {
		return start, ""
	}
	tree, err := repo.LaunchTree(ctx)
	if err != nil {
		return start, ""
	}
	start.state = policyResult{
		tree: tree, scope: strings.Join(paths, "\x00"), prompt: prompt.Fingerprint(body), loop: loop,
	}

	if last.tree == "" || last.changed || last.loop >= loop ||
		last.scope != start.state.scope || last.prompt != start.state.prompt {
		return start, ""
	}
	if skip {
		changed, err := repo.TreeChanged(ctx, last.tree, tree, paths)
		if err == nil && !changed {
			return start, "relevant paths unchanged since the previous review"
		}
	}
	if frequency && last.loop == loop-1 && last.tree == tree {
		return start, "reviewing every other loop after a no-change result"
	}
	return start, ""
}

func (r *Runner) policyReviewDone(ctx context.Context, start policyStart, res Result, lane int, wt *gitx.Worktree) {
	state := start.state
	if res.Status == StatusOK && state.tree != "" &&
		state.scope == strings.Join(r.reviewScope(start.key.review, lane, wt), "\x00") {
		tree, err := start.repo.LaunchTree(ctx)
		if err != nil {
			state.tree = ""
		}
		state.changed = tree != state.tree
	} else {
		state.tree = ""
	}
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	if state.tree == "" {
		delete(s.reviews, start.key)
	} else if s.adaptive || s.frequency || s.skipPaths {
		if s.reviews == nil {
			s.reviews = make(map[policyKey]policyResult)
		}
		s.reviews[start.key] = state
	}
}

// prioritizeReviews orders a fresh, already capped non-stack schedule.
func (r *Runner) prioritizeReviews(order []string) {
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.adaptive || len(s.reviews) == 0 {
		return
	}
	priority := make(map[string]int, len(order))
	for key, result := range s.reviews {
		if result.changed {
			priority[key.review] = 1
		} else if priority[key.review] == 0 {
			priority[key.review] = -1
		}
	}
	slices.SortStableFunc(order, func(a, b string) int {
		return cmp.Compare(priority[b], priority[a])
	})
}

// tracksUnchangedLoops requires the scheduler to finish one loop before
// admitting another, so both tree samples belong to the same loop.
func (r *Runner) tracksUnchangedLoops() bool {
	r.settings.mu.Lock()
	defer r.settings.mu.Unlock()
	return r.settings.stopUnchanged > 0
}

// policyLoopStart omits a resumed remainder whose completed work we did not observe.
func (r *Runner) policyLoopStart(ctx context.Context, loop int) string {
	if loop == 1 && len(r.cfg.ResumeQueue) > 0 {
		return ""
	}
	return r.policyLoopTree(ctx)
}

// policyLoopTree reads the tree the next loop would review, after any prior
// loop's landing work has completed.
func (r *Runner) policyLoopTree(ctx context.Context) string {
	if !r.tracksUnchangedLoops() || r.repo == nil {
		return ""
	}
	var tree string
	var err error
	switch {
	case r.cfg.StackedPRs:
		_, tip := r.StackHead()
		if tip != "" {
			tree, err = r.repo.Tip(ctx, tip+"^{tree}")
		}
	case r.cfg.JobsTarget != "":
		tree, err = r.repo.Tip(ctx, r.jobsBase(ctx)+"^{tree}")
	default:
		tree, err = r.repo.LaunchTree(ctx)
	}
	if err != nil {
		return ""
	}
	return tree
}

// policyLoopDone records a completed loop after its commit, merge or stack
// publication. A true return stops scheduling further loops.
func (r *Runner) policyLoopDone(ctx context.Context, before string) bool {
	var after string
	if before != "" {
		after = r.policyLoopTree(ctx)
	}
	s := &r.settings
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopUnchanged == 0 || before == "" || before != after {
		s.unchanged = 0
		return false
	}
	s.unchanged = nextLoopNo(s.unchanged)
	return s.unchanged >= s.stopUnchanged
}
