// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// The loop: what one pass over the schedule does. Sequential runs review in
// place, --jobs > 1 gives each lane a persistent worktree, and --stacked-prs
// advances one isolated worktree sequentially (see stack.go); the merge step
// folds what a loop committed back into the tree the caller named.

package runner

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/prompt"
)

// prepareWorktreeMode checks that lanes can start from a commit and that
// their landing checkout is ready. In-place landing requires a clean launch
// tree. Pinned landing only requires the target branch.
func (r *Runner) prepareWorktreeMode(ctx context.Context) error {
	if !gitx.Available() {
		return errors.New("--jobs > 1 needs git: each review runs in its own worktree")
	}
	if r.cfg.JobsTarget == "" && !r.repo.HasBaseline() {
		return fmt.Errorf("--jobs > 1 needs a git repository with at least one commit: %s", r.cfg.Dir)
	}
	if r.cfg.JobsTarget != "" {
		if err := r.pinJobsTarget(ctx); err != nil {
			return err
		}
	} else if err := r.checkLaunchTree(ctx); err != nil {
		return err
	}
	// The run lock on this directory is held, so nothing under the worktree
	// root belongs to a live run: whatever is in it is scratch a previous
	// process was killed before it could remove, and each entry is a full
	// copy of the tree. What the sweep could not remove is named: a copy of
	// a private tree left on disk with nothing saying so is the failure this
	// sweep exists to prevent, and the run that swept it is the only one that
	// can still see it.
	if err := r.repo.SweepWorktreeRoot(ctx); err != nil {
		r.log("Warning: %v", err)
	}
	if r.cfg.Generation > 0 && r.cfg.JobsTarget == "" {
		// An earlier process of this run may have been killed between cutting
		// a review branch and landing it. Its branches that HEAD already
		// contains carry nothing; one with a commit HEAD lacks is work, and
		// stays for `gauntlet doctor` to name.
		n, err := r.repo.DeleteMergedBranchesMatching(ctx, gitx.LaneBranchPrefix+r.cfg.RunID+"-*")
		switch {
		case err != nil:
			r.log("Cannot sweep the branches an earlier process of this run left: %v", err)
		case n > 0:
			r.log("Deleted %d branch(es) an earlier process of this run left with nothing on them", n)
		}
	}
	return nil
}

// checkMergeInto refuses a branch no loop could be merged into, before its
// reviews are paid for.
func (r *Runner) checkMergeInto(ctx context.Context) error {
	branch := r.cfg.MergeInto
	if branch == "" {
		return nil
	}
	if err := r.repo.ValidateBranchName(ctx, branch); err != nil {
		return fmt.Errorf("--merge-into: %w", err)
	}
	if _, err := r.repo.Tip(ctx, "refs/heads/"+branch); err != nil {
		return fmt.Errorf("--merge-into: cannot read local branch %q: %w", branch, err)
	}
	return nil
}

func (r *Runner) pinJobsTarget(ctx context.Context) error {
	branch := r.cfg.JobsTarget
	if branch == "HEAD" {
		var err error
		branch, err = r.repo.CurrentBranch(ctx)
		if err != nil {
			return fmt.Errorf("--jobs-target HEAD: %w", err)
		}
		if branch == "" {
			return errors.New("--jobs-target HEAD requires a checked-out branch")
		}
	}
	if err := r.repo.ValidateBranchName(ctx, branch); err != nil {
		return fmt.Errorf("--jobs-target: %w", err)
	}
	// Under r.mu, which guards every cfg mutation a live run makes: a
	// checkpoint goroutine reads cfg.JobsTarget through JobsTarget while
	// lanes run, and this assignment must not tear against that read.
	r.mu.Lock()
	r.cfg.JobsTarget = branch
	r.mu.Unlock()
	if _, err := r.repo.Tip(ctx, "refs/heads/"+branch); err != nil {
		return fmt.Errorf("--jobs-target: cannot read local branch %q: %w", branch, err)
	}
	if r.cfg.Push {
		remote, ref, err := r.repo.BranchUpstream(ctx, branch)
		if err != nil {
			return fmt.Errorf("--jobs-target with --push: %w", err)
		}
		r.jobsPushRemote, r.jobsPushRef = remote, ref
	}
	switch at, err := r.repo.CheckedOutAt(ctx, branch); {
	case err != nil:
		return fmt.Errorf("--jobs-target: %w", err)
	case at == r.repo.Dir:
		r.log("%s stays checked out here, so this checkout's HEAD and files stay put; reviews land beside it until it leaves %s", branch, branch)
	case at != "":
		r.log("%s is checked out in %s, whose HEAD and files stay put; reviews land on %s until it leaves %s",
			branch, at, gitx.JobsTargetRef(branch), branch)
	}
	return nil
}

// pinBranch ties the run to the branch checked out now. A tree git cannot name
// a branch of is left unpinned: there is nothing to commit, merge, or push.
func (r *Runner) pinBranch(ctx context.Context) error {
	branch, err := r.checkedOut(ctx)
	if err != nil {
		return nil
	}
	if want := r.cfg.Branch; want != "" && branch != want {
		return fmt.Errorf("the run works on %s, and %s is checked out in %s: switch back, then resume the run",
			headName(want), headName(branch), r.cfg.Dir)
	}
	r.branch = branch
	return nil
}

func (r *Runner) checkedOut(ctx context.Context) (string, error) {
	branch, err := r.repo.CurrentBranch(ctx)
	return cmp.Or(branch, "HEAD"), err
}

// strayed is an error while the checkout is not on the branch the run works on,
// and the first one ends the run once what is running is done. A review there
// would edit, and a commit, merge, or push would publish, what nobody asked it
// to. A branch git cannot read is left to the step that needs it.
func (r *Runner) strayed(ctx context.Context) error {
	if r.branch == "" {
		return nil
	}
	branch, err := r.checkedOut(context.WithoutCancel(ctx))
	if err != nil || branch == r.branch {
		return nil
	}
	if !r.strayedOnce.Swap(true) {
		r.log("Stopping: the run works on %s, and the checkout moved to %s. Nothing is reviewed, committed, merged, or pushed there",
			headName(r.branch), headName(branch))
		r.RequestFinish()
	}
	return fmt.Errorf("the checkout moved from %s to %s", headName(r.branch), headName(branch))
}

func (r *Runner) jobsBase(ctx context.Context) string {
	if r.cfg.JobsTarget == "" {
		if r.branch == "" || r.branch == "HEAD" {
			return "HEAD"
		}
		return "refs/heads/" + r.branch
	}
	if _, err := r.repo.Tip(ctx, gitx.JobsTargetRef(r.cfg.JobsTarget)); err == nil {
		return gitx.JobsTargetRef(r.cfg.JobsTarget)
	}
	return "refs/heads/" + r.cfg.JobsTarget
}

func (r *Runner) checkLaunchTree(ctx context.Context) error {
	// Only tracked modifications block: a review works from a commit, so
	// uncommitted edits to files git knows about would be invisible to it and
	// then collide with its merge. An untracked file is in nobody's way; it is
	// simply not reviewed, which is worth saying once rather than refusing to
	// run over.
	changes, err := r.repo.Status(ctx, r.cfg.OwnArtifacts)
	if err != nil {
		return fmt.Errorf("cannot read git status in %s: %w", r.cfg.Dir, err)
	}
	if len(changes.Tracked) > 0 {
		// The paths are named in an error the caller may print raw, so they
		// are sanitized here rather than left to every consumer.
		return fmt.Errorf("%w: commit or stash your changes first, "+
			"or run without --jobs to review the tree in place (%s)",
			ErrDirtyTree, safePathList(changes.Tracked, pathListLimit))
	}
	if n := len(changes.Untracked); n > 0 {
		r.log("%d untracked file(s) stay put and are not reviewed: %s",
			n, safePathList(changes.Untracked, pathListLimit))
	}
	return nil
}

// orderLocked returns loop loopNo's review order. The first call consumes a
// resume queue handed over by a previous process.
//
// The shuffle is a keyed draw per Fisher-Yates step, not a random stream: loop
// 3's order is the same pure function of the seed whether this process has
// scheduled two loops before it or inherited the run from a hot reload, which
// is what lets the successor continue the interrupted schedule exactly.
func (r *Runner) orderLocked(loopNo int) []string {
	resume := r.resume
	r.resume = nil
	if len(resume) > 0 {
		return r.applyScheduleEditsLocked(resume)
	}
	order := slices.Clone(r.scheduledReviewsLocked())
	// The draw key is "shuffle\x00<loop>\x00<i>". A seeded run replays only
	// while those bytes stay the same.
	shuffleSeeded(order, r.seed, "shuffle\x00"+strconv.Itoa(r.stackPass(loopNo))+"\x00")
	// The cap cuts after the shuffle, which always draws over the full list:
	// capping first would change the draw keys and break seeded replay, and
	// cutting here is what makes different loops sample different reviews.
	if n := r.reviewLimitLocked(); n > 0 && n < len(order) {
		order = order[:n]
	}
	r.prioritizeReviews(order)
	return r.applyScheduleEditsLocked(order)
}

func (r *Runner) applyScheduleEditsLocked(order []string) []string {
	if len(r.live.next)+len(r.live.once) != 0 {
		order = slices.Concat(r.live.next, order, r.live.once)
		r.live.next, r.live.once = nil, nil
	}
	out := order[:0]
	for _, name := range order {
		review := r.live.reviews[name]
		if review.disabled {
			continue
		}
		if review.skip {
			review.skip = false
			r.live.reviews[name] = review
			continue
		}
		out = append(out, name)
	}
	return out
}

func (r *Runner) perLoop() int {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	return r.perLoopLocked()
}

func (r *Runner) perLoopLocked() int {
	n := len(r.scheduledReviewsLocked())
	if limit := r.reviewLimitLocked(); limit > 0 {
		n = min(n, limit)
	}
	return n
}

// queued is one unstarted review. seq is its identity: a weighted review
// schedules the same name twice, and identity by name alone would retire the
// wrong occurrence when its result is recorded.
type queued struct {
	review string
	seq    int
	idx    int
	skip   bool
}

// takeNext pops the head of the pending queue.
// The single-actor loops (sequential, stacked) and the cancel drain run one
// review at a time and own the whole queue.
func (r *Runner) takeNext() (queued, bool) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if len(r.pending) == 0 {
		return queued{}, false
	}
	return r.takeQueuedLocked(0), true
}

func (r *Runner) takeQueuedLocked(i int) queued {
	next := r.pending[i]
	if i == 0 {
		r.pending[0] = queued{}
		r.pending = r.pending[1:]
	} else {
		r.pending = slices.Delete(r.pending, i, i+1)
	}
	r.taken = append(r.taken, next)
	return next
}

// returnTaken puts a review that never started back at the head of the queue.
func (r *Runner) returnTaken(q queued) {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if i := slices.Index(r.taken, q); i >= 0 {
		r.taken = slices.Delete(r.taken, i, i+1)
		r.pending = slices.Insert(r.pending, 0, q)
	}
}

func (r *Runner) setPendingLocked(names []string, start int) {
	r.pending = slices.Grow(r.pending[:0], len(names))[:0]
	for i, name := range names {
		q := r.queueItemLocked(name)
		q.idx = start + i
		if r.cfg.StackedPRs {
			review := r.live.reviews[name]
			q.skip = review.skip
			if review.skip {
				review.skip = false
				r.live.reviews[name] = review
			}
		}
		r.pending = append(r.pending, q)
	}
}

func (r *Runner) queueItemLocked(name string) queued {
	q := queued{review: name, seq: r.queueSeq}
	if r.queueSeq < math.MaxInt {
		r.queueSeq++
	}
	return q
}

func (r *Runner) hasPending() bool {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if len(r.pending) == 0 {
		r.live.seqOpen = false
		return false
	}
	return true
}

// dropPending clears the unstarted queue, for a run that is ending on purpose
// and has no successor to hand it to.
func (r *Runner) dropPending() {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	r.pending = nil
}

// stackPass is the 1-based stacked pass a loop number belongs to, counting
// loops a predecessor already finished so branch names stay stable across a
// hot reload. It saturates at math.MaxInt rather than wrapping negative:
// ResumeLoops comes from a handoff read back from disk, so a corrupt or
// planted MaxInt would otherwise wrap loop 1 to MinInt, colliding with a
// fresh run's keys and naming stacked branches for a negative pass no run
// reached. Ordinary values are the plain sum, which the seeded schedule
// keys its shuffles on.
func (r *Runner) stackPass(loopNo int) int {
	if loopNo > 0 && r.cfg.ResumeLoops > math.MaxInt-loopNo {
		return math.MaxInt
	}
	if loopNo < 0 && r.cfg.ResumeLoops < math.MinInt-loopNo {
		return math.MinInt
	}
	return r.cfg.ResumeLoops + loopNo
}

// pickAgent samples an agent from the pool, skipping any the caller excluded
// (a previous attempt at the same review). The sample is keyed by review
// name, so lanes running concurrently cannot change each other's draws and a
// seeded run replays regardless of scheduling.
func (r *Runner) pickAgent(review string, exclude map[agent.Spec]bool) agent.Spec {
	// Pick in place over the pool without materializing it: the draw
	// index is over the eligible list, so nth eligible is the pick.
	// Exclusions are rare (a retry), so the common no-exclude case is
	// one index into the configured slice and no allocation.
	if len(exclude) == 0 {
		return r.cfg.Agents[drawIndex(r.seed, "agent\x00"+review, len(r.cfg.Agents))]
	}
	pool := make([]agent.Spec, 0, len(r.cfg.Agents))
	for _, a := range r.cfg.Agents {
		if !exclude[a] {
			pool = append(pool, a)
		}
	}
	if len(pool) == 0 {
		pool = r.cfg.Agents
	}
	return pool[drawIndex(r.seed, "agent\x00"+review, len(pool))]
}

// toolsFor splits one review's helpers into what this machine has and what it
// does not, from the paths resolveTools probed once for the whole schedule.
func (r *Runner) toolsFor(review string) prompt.Tools {
	have, missing := agent.SplitTools(agent.ToolsFor(review), r.tools)
	return prompt.Tools{Have: have, Missing: missing}
}

// resolveTools probes, in one parallel pass, every helper binary the
// scheduled reviews might reach for. The answer goes into each prompt, so an
// agent knows what is here before it starts guessing.
func resolveTools(reviews []string) map[string]string {
	var entries []string
	for _, review := range reviews {
		entries = append(entries, agent.ToolsFor(review)...)
	}
	return agent.ResolveMany(agent.ToolBins(entries))
}

// log is run-scope narration: it names no review, because it is about the run
// rather than one lane's work. Lane narration goes through logReview, which
// names the review it belongs to.
func (r *Runner) log(format string, args ...any) {
	r.bus.Publish(Event{Kind: EvLog, Dir: r.cfg.Dir, Text: oneLine(fmt.Sprintf(format, args...))})
}

// oneLine keeps joined errors apart: display drops the newline between them.
func oneLine(s string) string { return strings.ReplaceAll(s, "\n", "; ") }

// logReview is narration about one review in one lane. A --jobs run publishes
// it from every lane at once, so which lane's line lands first is the
// scheduler's choice and a replay cannot reproduce it; naming the loop, lane,
// and review is what lets a reader (the journal, a test) put a line back in
// the same place twice. Sequential reviews use noLane.
func (r *Runner) logReview(loopNo, laneIdx int, review, format string, args ...any) {
	ev := Event{Kind: EvLog, Dir: r.cfg.Dir, Review: review, Text: oneLine(fmt.Sprintf(format, args...))}
	if laneIdx != noLane {
		ev.Loop, ev.Lane = loopNo, laneIdx+1
	}
	r.bus.Publish(ev)
}

// logFailed narrates that an attempt that started has failed. A retried review
// publishes no review_end for it, so the event itself says which attempt ended
// and how.
func (r *Runner) logFailed(res Result, loopNo, laneIdx, attempt int, format string, args ...any) {
	r.bus.Publish(Event{
		Kind: EvLog, Dir: r.cfg.Dir, Review: res.Review,
		Agent: res.Agent.Label(), Loop: loopNo, Lane: laneIdx + 1, Attempt: attempt,
		Status: StatusFail, ExitCode: new(res.ExitCode), SpanID: res.SpanID,
		Text: oneLine(fmt.Sprintf(format, args...)),
	})
}

// now is the runner's clock: the bus's injected Now, or wall time.
func (r *Runner) now() time.Time { return r.bus.now() }

// wallNow is the wall clock, kept apart from now: the run clock is
// anchored on the start instant and advanced by the monotonic reading so
// an NTP step cannot move a budget, which makes it the wrong reader for
// the two instants that are wall schedules in their own right. A
// resume-at timestamp and an HTTP-date Retry-After name a wall instant;
// judged on the run clock, a step forward delays the resume by the step
// and a step back fires it early by the step, the same error the reload
// handoff already refuses by keeping resume-at untranslated. Durations
// measured against the wall reading are still stored on the run clock:
// only the remainder crosses over, never the instant.
func (r *Runner) wallNow() time.Time {
	if r.wallClock != nil {
		return r.wallClock()
	}
	return time.Now()
}

// sleep is the runner's wait: the bus's injected Sleep, or a real timer.
func (r *Runner) sleep(ctx context.Context, d time.Duration) bool { return r.bus.sleep(ctx, d) }

// budgetExhausted names the run budget that has run out, or "" while reviews
// may still start. --runtime is monotonic elapsed, so an NTP step cannot
// exhaust or extend it; --token-budget is the total tokens recorded so far, a
// hot reload's predecessor included, so a ceiling survives the exec that
// reloads the run. Both are checked before a loop and before a review is taken.
func (r *Runner) budgetExhausted() string {
	limits := r.liveLimits()
	if limits.runtime > 0 && r.st != nil && r.now().Sub(r.st.Start) >= limits.runtime {
		return "Runtime"
	}
	if limits.tokens > 0 && r.st != nil && r.st.Tokens() >= limits.tokens {
		return "Token"
	}
	return r.costBudgetStop()
}

// stopForBudget latches a dispatch stop before the queue drains.
func (r *Runner) stopForBudget() bool {
	if r.budgetStop.Load() {
		return true
	}
	if why := r.budgetExhausted(); why != "" {
		if r.budgetStop.CompareAndSwap(false, true) {
			r.log("%s budget exhausted, finishing up", why)
			r.wakeAgentPool()
			r.wakeLanes()
		}
		return true
	}
	return false
}

func (r *Runner) wakeBudgetWaiters() {
	if r.budgetExhausted() != "" {
		r.wakeAgentPool()
		r.wakeLanes()
	}
}

// windowSpent reports whether no further attempt may start, asking the
// provider's own window the question the token budget cannot: --usage-limit
// reads a percentage of a quota shared by every agent on the account, and the
// review path is the only place that quota is consulted.
//
// A retry is where it matters most. The review loops check the window once
// per review before they take one off the queue, but a retry starts no new
// review: it relaunches the one already in hand, up to --retries times and then
// once per remaining agent in the pool, after a backoff that can be minutes.
// A window checked only at the queue is a window a retry chain walks past, and
// the chain is the part of the run that spends the most of it in the least
// wall time.
func (r *Runner) windowSpent(ctx context.Context) bool {
	if ctx.Err() != nil || r.budgetStop.Load() || r.budgetExhausted() != "" {
		return true
	}
	r.checkUsageLimit(ctx)
	return r.finish.Load()
}

// runLoopSequential reviews the working tree in place, one review at a time.
// This is the original's behavior, and the only mode that can review
// uncommitted work.
func (r *Runner) runLoopSequential(ctx context.Context, loopNo int) bool {
	for r.hasPending() {
		if r.soft.Load() {
			return false
		}
		if ctx.Err() != nil {
			// A hard cancel strands whatever never started: no successor will
			// ever start it, so each is recorded as interrupted rather than
			// let vanish from the stats, the summary, and the journal, exactly
			// as the parallel loop records its stranded lanes.
			r.abandonQueue(loopNo)
			return false
		}
		r.checkUsageLimit(ctx)
		if r.finish.Load() || r.stopForBudget() {
			// No new review starts, and what was never started is dropped:
			// there is no successor to hand it to. What this loop did still
			// commits and merges below.
			r.dropPending()
			break
		}
		q, ok := r.takeControlled(ctx)
		if !ok {
			if ctx.Err() != nil {
				r.abandonQueue(loopNo)
				return false
			}
			if r.soft.Load() {
				return false
			}
			continue // recheck the queue and finish conditions under their guards
		}
		if r.strayed(ctx) != nil {
			r.returnTaken(q)
			r.st.addCommitFail()
			continue // the stop above drops the queue
		}
		res := r.runReview(ctx, q.review, loopNo, noLane, nil)
		if res.unstarted {
			r.returnTaken(q)
			continue
		}
		r.recordTaken(res, q)
		if ctx.Err() != nil {
			// The cancel landed while this review ran or right after it; the
			// rest of the loop's queue dies with this process, so it is
			// recorded, not dropped.
			r.abandonQueue(loopNo)
			return false
		}
		if r.cfg.Commit || r.cfg.Push {
			r.runCommitStep(ctx)
		}
	}
	r.runMergeStep(ctx, loopNo)
	return true
}

// removeLanes takes down the lane worktrees it is given and the branches they
// checked out. A nil entry is a lane whose worktree was never created.
func (r *Runner) removeLanes(ctx context.Context, lanes []*gitx.Worktree) {
	cleanCtx := context.WithoutCancel(ctx)
	for _, wt := range lanes {
		if wt == nil {
			continue
		}
		if err := wt.Remove(cleanCtx); err != nil {
			r.log("Cannot remove lane worktree %s: %v", wt.Dir, err)
		}
		if wt.Branch != "" {
			if err := r.repo.DeleteBranch(cleanCtx, wt.Branch); err != nil {
				r.log("Cannot delete lane branch %s: %v", wt.Branch, err)
			}
		}
	}
}

// abandonQueue records every queued review a hard cancel will never start,
// in either loop. There is no successor to hand them to, so letting them
// vanish would drop them from the stats, the summary, and the journal alike.
// Soft stops never call this: their queue is the handoff.
func (r *Runner) abandonQueue(loopNo int) {
	for {
		q, ok := r.takeNext()
		if !ok {
			return
		}
		res := r.interrupted(q.review)
		r.publishReviewEnd(res, loopNo, noLane, "", "", 1)
		r.recordTaken(res, q)
	}
}

// interrupted is the result of a review that was taken from the queue but
// never launched, because the run was canceled first. The agent is drawn the
// same way a real launch would draw it, so a replay names the same one.
func (r *Runner) interrupted(review string) Result {
	return Result{Review: review, Agent: r.pickAgent(review, nil),
		ExitCode: -1, Status: StatusInterrupted, unstarted: true}
}

func (r *Runner) mergeReview(ctx context.Context, branch, message string) gitx.MergeResult {
	if r.cfg.JobsTarget != "" {
		return r.repo.MergePinned(ctx, r.cfg.JobsTarget, branch, message)
	}
	if err := r.strayed(ctx); err != nil {
		return gitx.MergeResult{Detail: err.Error()}
	}
	return r.repo.Merge(ctx, branch, message)
}

// pushLanded pushes what just landed on this branch and returns the lines to
// publish. A failure is counted, never fatal: the work is committed, and the
// next review's push (or the commit step) carries it. It runs under the merge
// lock, so the caller publishes the lines once that lock is free. A remote
// that moved is recovered under --yolo the way the commit step recovers it;
// the lock keeps the rebase or upstream merge from racing a merge into this
// checkout. A cancel lets the push finish and stops only a conflict agent.
func (r *Runner) pushLanded(ctx context.Context, review string) []string {
	pushCtx := context.WithoutCancel(ctx)
	var notes []string
	var err error
	if r.cfg.JobsTarget != "" {
		err = r.repo.PushRef(pushCtx, r.jobsPushRemote, r.jobsBase(pushCtx), r.jobsPushRef)
	} else {
		err = pushAfterCommit(pushCtx, r.repo, r.cfg.Yolo, r.upstreamMerger(ctx, func(format string, args ...any) {
			notes = append(notes, fmt.Sprintf(format, args...))
		}))
	}
	if err != nil {
		r.st.addCommitFail()
		return append(notes, fmt.Sprintf("Push after %s failed: %v", review, err))
	}
	return append(notes, fmt.Sprintf("Pushed %s", review))
}

// runMergeStep merges what this loop produced into --merge-into. It runs
// after the commit step, because only committed work can be merged: tracked
// files still dirty are not in the branch, and merging then would report a
// success that moved none of them. Untracked files stay in the original tree
// either way: the merge is a scratch checkout of committed work, the same
// rule --jobs uses when it lets them sit.
//
// The merge happens in a scratch checkout of the target, so the branch the
// reviews ran on stays checked out and the run stays watchable. A conflict
// aborts and keeps everything where it is: the work is on this branch, and a
// human resolves it.
func (r *Runner) runMergeStep(ctx context.Context, loopNo int) {
	r.mergeMu.Lock()
	defer r.mergeMu.Unlock()
	r.mergeStep(ctx, loopNo)
}

// mergeStep is runMergeStep for a caller that already holds the merge lock.
func (r *Runner) mergeStep(ctx context.Context, loopNo int) {
	if r.cfg.MergeInto == "" || ctx.Err() != nil || r.repo == nil {
		return
	}
	if err := r.strayed(ctx); err != nil {
		r.log("Not merging into %s: %v", r.cfg.MergeInto, err)
		r.st.addCommitFail()
		return
	}
	from, err := r.repo.CurrentBranch(ctx)
	if err != nil {
		r.log("Not merging into %s: cannot read the current branch: %v", r.cfg.MergeInto, err)
		r.st.addCommitFail()
		return
	}
	if from == "" {
		r.log("Not merging into %s: this tree is on a detached HEAD", r.cfg.MergeInto)
		r.st.addCommitFail()
		return
	}
	if from == r.cfg.MergeInto {
		return // the work is already there
	}
	changes, err := r.repo.Status(ctx, r.cfg.OwnArtifacts)
	if err != nil {
		r.log("Not merging into %s: cannot read git status: %v", r.cfg.MergeInto, err)
		r.st.addCommitFail()
		return
	}
	if len(changes.Tracked) > 0 {
		r.log("Not merging into %s: %d uncommitted path(s) would be left behind",
			r.cfg.MergeInto, len(changes.Tracked))
		r.st.addCommitFail()
		return
	}

	mr := r.repo.MergeInto(context.WithoutCancel(ctx), r.cfg.MergeInto, from,
		fmt.Sprintf("Merge branch '%s'", from))

	ev := Event{
		Kind: EvMerge, Dir: r.cfg.Dir, Loop: loopNo,
		Review: from, Branch: r.cfg.MergeInto, Text: mr.Detail,
	}
	switch {
	case mr.Merged:
		r.log("Merged %s into %s", from, r.cfg.MergeInto)
		ev.Status = StatusOK
	case mr.Conflict:
		r.log("MERGE CONFLICT: %s does not merge into %s (%s)", from, r.cfg.MergeInto, mr.Detail)
		ev.Status = StatusConflict
		r.st.addCommitFail()
	default:
		r.log("Cannot merge %s into %s: %s", from, r.cfg.MergeInto, mr.Detail)
		ev.Status = StatusFail
		r.st.addCommitFail()
	}
	r.bus.Publish(ev)
}

// sample reads cumulative worktree line stats.
func (r *Runner) sample(ctx context.Context) (gitx.Stats, bool) {
	if r.cfg.Jobs > 1 {
		// In worktree mode the main tree only changes through merges, which
		// are attributed per review from their own commits.
		return gitx.Stats{}, false
	}
	return r.repo.Sample(ctx, r.cfg.OwnArtifacts)
}

// delta converts two cumulative samples into this review's contribution. Both
// are diffs against the same baseline, so every line changed moves one count:
// adding a line raises Ins and removing it again lowers Ins, deleting a
// baseline line raises Del and restoring it lowers Del. Fresh lines and
// restored ones are both insertions, and the reverse for deletions. A negative
// field is no count and reads as zero.
func delta(before, after gitx.Stats) (ins, del int) {
	dIns := max(after.Ins, 0) - max(before.Ins, 0)
	dDel := max(after.Del, 0) - max(before.Del, 0)
	return saturatingAdd(max(dIns, 0), max(-dDel, 0)), saturatingAdd(max(dDel, 0), max(-dIns, 0))
}
