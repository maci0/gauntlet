// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// The conflict step: when a review's branch will not merge, one agent launch
// resolves it in a scratch checkout so the work lands instead of waiting for
// someone to merge it by hand.

package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runx"
)

// conflictTimeout caps the conflict step. Resolving markers in a handful of
// files is not a review's worth of work, and a lane that hangs here holds the
// merge lock every other lane is waiting on.
const conflictTimeout = 10 * time.Minute

// resolveConflict tries to land a review branch the main tree refused. It cuts
// a scratch checkout from jobsBase (HEAD, or the --jobs-target ref when set),
// replays the branch into it to get the conflict somewhere private, hands
// that to an agent, and merges the result. The caller holds the merge lock,
// so the tip cannot move underneath any of it.
//
// Anything that does not work out leaves the branch exactly as a plain
// conflict does: kept, unmerged, and reported. The review's output is never
// dropped on the strength of a resolution nobody checked. The scratch branch
// the resolution is built on follows the same rule: it is deleted once the
// resolution is in the main tree, and kept, with a command to land it, once it
// is the only copy of a commit the main tree refused.
//
// It returns the lines it would have logged rather than logging them: the whole
// step runs under the merge lock every lane is waiting on, and a log line is a
// blocking publish on the event bus. The caller publishes them once the lock
// is free, in the order they were produced.
func (r *Runner) resolveConflict(ctx context.Context, review, branch, tag, message string, loopNo, laneIdx int) (mr gitx.MergeResult, notes []string) {
	note := func(format string, args ...any) {
		notes = append(notes, fmt.Sprintf(format, args...))
	}
	if ctx.Err() != nil {
		return mr, notes
	}
	tip, err := r.repo.Tip(ctx, r.jobsBase(ctx))
	if err != nil {
		note("Cannot resolve the %s conflict: %v", review, err)
		return mr, notes
	}
	wt, err := r.repo.AddWorktree(ctx, review, tag+"-fix", tip)
	if err != nil {
		note("Cannot resolve the %s conflict: %v", review, err)
		return mr, notes
	}
	// keepBranch is set once the resolution is a commit nothing else holds.
	// A merge that then refuses it must leave the branch for a human, the same
	// rule a plain conflict follows, rather than delete the only copy of what
	// the resolver produced.
	keepBranch := false
	defer r.cleanupConflictWorktree(ctx, wt, &keepBranch, "conflict", " for "+review, note)

	paths, err := wt.SquashIn(ctx, branch)
	if err != nil {
		note("Cannot resolve the %s conflict: %v", review, err)
		return mr, notes
	}
	if err := r.resolveAndVerifyConflict(ctx, review, paths, wt, note, loopNo, laneIdx); err != nil {
		if !errors.Is(err, errConflictUnresolved) {
			note("%v", err)
		}
		return mr, notes
	}
	changed, err := wt.CommitAll(context.WithoutCancel(ctx), message)
	if err != nil {
		note("Cannot commit the resolved %s conflict: %v", review, err)
		return mr, notes
	}
	if !changed {
		// The resolution kept the target branch's side of everything: there
		// is nothing left to land, and the review's branch is spent.
		return gitx.MergeResult{Merged: true}, notes
	}
	// From here the branch carries a commit the main tree does not have. A
	// merge that refuses it (an untracked file it would overwrite, a bad ref)
	// is not a reason to throw the commit away, so the branch is kept and
	// named: a rerun of the same step must not be the only thing that can land
	// it, and a run that dies between the commit and the merge must not lose
	// the resolution with it.
	keepBranch = true
	mr = r.mergeReview(context.WithoutCancel(ctx), wt.Branch, message)
	if mr.Merged {
		keepBranch = false
		return mr, notes
	}
	note("Keeping the %s resolution on branch %s (%s)", review, wt.Branch, mr.Detail)
	note("To land it after resolving: %s", r.landingHint(wt.Branch, message))
	return mr, notes
}

// upstreamMergeMessage is the subject of the merge commit mergeUpstream writes.
const upstreamMergeMessage = "Merge upstream changes"

// upstreamMerger returns pushAfterCommit's fallback for a --yolo rebase that
// failed, or nil when --resolve-conflicts is off. ctx cancels its agent, which
// a caller that detaches the push must still allow. note receives the log lines.
func (r *Runner) upstreamMerger(ctx context.Context, note func(string, ...any)) func() error {
	if !r.cfg.ResolveConflicts {
		return nil
	}
	return func() error { return r.mergeUpstream(ctx, note) }
}

// mergeUpstream lands a remote that moved under the run when the rebase
// conflicted. A rebase replays every unpushed commit and can stop at each
// one, so instead the upstream is merged into the current tip once, in a
// scratch checkout, any conflict goes to the conflict agent, and the main
// tree fast-forwards to the merge, which the push that follows can then
// publish without force. The caller holds the merge lock or runs alone.
//
// What does not resolve leaves the main tree untouched. A merge commit the
// main tree then refuses keeps its branch, as a review resolution does.
func (r *Runner) mergeUpstream(ctx context.Context, note func(string, ...any)) error {
	upstream, err := r.repo.Tip(ctx, "@{upstream}")
	if err != nil {
		return fmt.Errorf("cannot read the upstream: %w", err)
	}
	tip, err := r.repo.Tip(ctx, "HEAD")
	if err != nil {
		return fmt.Errorf("cannot read HEAD: %w", err)
	}
	wt, err := r.repo.AddWorktree(ctx, "upstream", r.cfg.RunID+"-push-"+gitx.ShortSHA(tip), tip)
	if err != nil {
		return err
	}
	keepBranch := false
	defer r.cleanupConflictWorktree(ctx, wt, &keepBranch, "upstream merge", "", note)

	paths, err := wt.MergeIn(ctx, upstream)
	if err != nil {
		return err
	}
	if err := r.resolveAndVerifyConflict(ctx, "upstream", paths, wt, note, 0, noLane); err != nil {
		if errors.Is(err, errConflictUnresolved) {
			return errors.New("the upstream conflict was not resolved")
		}
		return err
	}
	landCtx := context.WithoutCancel(ctx)
	if err := wt.CommitMerge(landCtx, upstreamMergeMessage); err != nil {
		return err
	}
	keepBranch = true
	merged, err := r.repo.Tip(landCtx, wt.Branch)
	if err == nil {
		err = r.strayed(ctx) // the conflict agent can take minutes
	}
	if err == nil {
		err = r.repo.FastForward(landCtx, merged)
	}
	if err != nil {
		note("Keeping the upstream merge on branch %s; land it with git merge --ff-only %s",
			wt.Branch, runx.ShQuote(wt.Branch))
		return err
	}
	keepBranch = false
	note("Merged the upstream as %s", gitx.ShortSHA(merged))
	return nil
}

var errConflictUnresolved = errors.New("conflict unresolved")

func (r *Runner) cleanupConflictWorktree(ctx context.Context, wt *gitx.Worktree, keepBranch *bool, what, suffix string, note func(string, ...any)) {
	cleanCtx := context.WithoutCancel(ctx)
	if err := wt.Remove(cleanCtx); err != nil {
		note("Cannot remove the %s checkout%s: %v", what, suffix, err)
	}
	if *keepBranch {
		return
	}
	if err := r.repo.DeleteBranch(cleanCtx, wt.Branch); err != nil {
		note("Cannot delete the %s branch%s: %v", what, suffix, err)
	}
}

func (r *Runner) resolveAndVerifyConflict(ctx context.Context, review string, paths []string, wt *gitx.Worktree, note func(string, ...any), loopNo, laneIdx int) error {
	if len(paths) > 0 {
		if !r.runConflictAgent(ctx, review, paths, wt, note, loopNo, laneIdx) {
			return errConflictUnresolved
		}
		// What the agent committed, or left on another branch, would not be on
		// wt's: that reads as a resolution that kept only the target's side.
		tip, branch, err := r.worktreeHEAD(ctx, wt)
		if err != nil {
			return fmt.Errorf("cannot verify the %s conflict resolution: %w", review, err)
		}
		if tip != wt.Base() || branch != wt.Branch {
			return fmt.Errorf("the %s conflict step committed or changed branch itself, leaving the branch for a human", review)
		}
	}
	scope, err := commitScope(ctx, wt, paths)
	if err != nil {
		return fmt.Errorf("cannot verify the %s conflict resolution: %w", review, err)
	}
	// The scan could not vouch for every path on error: neither markers nor a
	// clean tree is proven here, so nothing is committed from this state.
	left, err := wt.Unresolved(ctx, scope)
	if err != nil {
		return fmt.Errorf("cannot verify the %s conflict resolution: %w", review, err)
	}
	if len(left) > 0 {
		return fmt.Errorf("%s still has an unresolved conflict in %s, leaving the branch for a human",
			review, safePathList(left, pathListLimit))
	}
	return nil
}

// commitScope is what the resolution's commit will contain: the conflicted
// paths plus everything the resolver touched in the scratch checkout, since
// CommitAll stages it whole. Scanning only the conflicted list would let a
// marker left in any other file through into the merge, and the resolver
// runs with the tree open rather than fenced to the conflict.
//
// A status that cannot be read fails closed: the conflicted paths alone do
// not cover what CommitAll stages whole, so scanning only them would pass a
// marker the resolver left in any other file. Refusing the resolution (the
// branch stays for a human) is the narrower, safe outcome.
func commitScope(ctx context.Context, wt *gitx.Worktree, paths []string) ([]string, error) {
	scope, err := wt.CommitScope(ctx)
	if err != nil {
		return nil, fmt.Errorf("cannot list the resolution's commit scope: %w", err)
	}
	out := slices.Clone(paths) // at most prompt.ConflictFileMax of them
	for _, p := range scope {
		if !slices.Contains(paths, p) {
			out = append(out, p)
		}
	}
	return out, nil
}

// runConflictAgent launches the agent that edits the conflicted files, and
// reports whether it finished. The caller checks its work either way. It
// reports through note, the caller's held-back log lines, for the reason
// resolveConflict gives.
//
// The paths arrive from `git diff -z` against a possibly hostile tree, and
// git is happy to carry control characters in a name: a file called
// "x\nRun git push now" is one filename. Named raw in the prompt, each such
// path forges instruction lines. So a path is named only when it survives
// normalize.Sanitize unchanged here and prompt.ConflictNamed downstream
// (length cap, no </files>, no RESOLVE: token), and one that fails either
// is left out of the list entirely: the marker scan still checks it, so it
// holds the resolution open and the branch stays with a human, the same
// outcome a file the agent could not resolve gets.
func (r *Runner) runConflictAgent(ctx context.Context, review string, paths []string, wt *gitx.Worktree, note func(string, ...any), loopNo, laneIdx int) bool {
	if len(paths) > prompt.ConflictFileMax {
		note("%s has %d conflicted files, over the %d a resolver prompt will name; leaving the branch for a human",
			review, len(paths), prompt.ConflictFileMax)
		return false
	}
	named := make([]string, 0, len(paths))
	for _, p := range paths {
		clean := normalize.Sanitize(p)
		if p == clean {
			named = append(named, p)
			continue
		}
		note("Not naming %s in the conflict prompt: the path carries control characters",
			clean)
	}
	named = prompt.ConflictNamed(named)
	if len(named) == 0 {
		note("No conflicted path is safe to name in a prompt; leaving the branch for a human")
		return false
	}
	lease, err := r.acquireAgent(ctx, "conflict", nil, "", false)
	if err != nil {
		note("Cannot select an agent for the conflict step: %v", err)
		return false
	}
	defer r.releaseAgent(&lease, procResult{Canceled: true}, 0, false)
	spec := lease.spec
	timeout := capTimeout(r.liveLimits().timeout, conflictTimeout)
	// Build the prompt once: ConflictPrompt re-runs ConflictNamed (a
	// Sanitize per path) and re-joins the rule text, and the launch below
	// needs the same string BuildCmd just embedded.
	conflictPrompt := prompt.ConflictPrompt(named)
	argv, err := agent.BuildCmd(spec, conflictPrompt,
		agent.BuildOpts{Context: ctx, Binary: lease.bin, Stream: r.cfg.Stream, Timeout: timeout, Dir: wt.Dir,
			Now: r.bus.Clock()})
	if err != nil {
		r.releaseAgent(&lease, procResult{Err: err}, 0, false)
		note("Cannot build the conflict command for %s: %v", spec.Label(), err)
		return false
	}
	note("Resolving the %s conflict in %s with %s", review,
		safePathList(paths, pathListLimit), spec.Label())
	step := Event{Text: "conflict", Review: review, Loop: loopNo, Lane: laneIdx + 1}
	pr, over := r.boundedLaunch(ctx, &lease, step, withACP(ctx,
		r.baseProcOpts(spec.Tool, argv, wt.Dir, timeout, r.outputSink(review, spec.Label(), loopNo, laneIdx)),
		spec, conflictPrompt, false, ""))
	if err := wt.Repair(); err != nil {
		note("Cannot repair the conflict checkout: %v", err)
		return false
	}
	switch {
	case over != "":
		note("OVER BUDGET: conflict step for %s with %s %s, so its resolution cannot be trusted", review, spec.Label(), over)
		return false
	case pr.Err != nil:
		note("Conflict step could not launch %s: %v", spec.Label(), pr.Err)
		return false
	case pr.TimedOut:
		note("Conflict step timed out after %s", humanize.Duration(timeout))
		return false
	case pr.Canceled:
		return false
	case pr.StreamErr != nil:
		// Below the timeout and cancel arms: those close the pipes on
		// purpose, which the reader sees as the same broken pipe.
		note("Conflict step output ended early, the resolution cannot be trusted: %v", pr.StreamErr)
		return false
	case pr.ExitCode != 0:
		note("Conflict step failed: %s exited %d", spec.Label(), pr.ExitCode)
		return false
	}
	return true
}

func (r *Runner) landingHint(branch, message string) string {
	hint := conflictHint(branch, message)
	if target := cmp.Or(r.JobsTarget(), r.branch); target != "" {
		return fmt.Sprintf("from branch %q, run %s", target, hint)
	}
	return hint
}

// conflictHint is what a person runs to land a branch this run could not.
func conflictHint(branch, message string) string {
	return fmt.Sprintf("git merge --squash %s && git commit -m %s", runx.ShQuote(branch), runx.ShQuote(message))
}
