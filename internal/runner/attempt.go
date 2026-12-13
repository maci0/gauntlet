// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// One review's attempt: picking the agent, composing the prompt, running it
// under the worktree isolation the mode asked for, and deciding whether the
// result is worth another try.

package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runx"
)

// outputRateLimit bounds how many lines one normalizer admits per second.
// Above this, output is summarized instead of echoed (the normalizer drops
// the excess and Flush reports the count): no dashboard and no log file is
// improved by 10k lines/s of narration. Each of an agent's two output
// streams carries its own normalizer, so the ceiling is per stream. Reasoning
// lines of a machine-readable event bypass the normalizer entirely (see
// emitStream in exec.go), with no rate limit and no duplicate collapse;
// visible lines of such an event still go through the normalizer. Text-mode
// stdout and stderr each get a normalizer too, and the ACP progress reporter
// gets one whose lines are re-tagged as tool calls.
const outputRateLimit = 200

// noLane is the index for runs outside the worker pool. Event IDs are index + 1.
const noLane = -1

// runLaneReview runs one review in a persistent lane worktree, commits the
// result, and merges it into the landing branch. Between reviews the lane
// advances to the landing tip so the next review sees all prior work.
func (r *Runner) runLaneReview(ctx context.Context, wt *gitx.Worktree, q laneItem, laneIdx int) Result {
	review, loopNo := q.review, q.loop

	if ctx.Err() != nil {
		res := r.interrupted(review)
		r.publishReviewEnd(res, loopNo, laneIdx, "", "", 1)
		return res
	}

	cleanCtx := context.WithoutCancel(ctx)
	// Keep branch names tied to queue slots when another worker takes the item.
	tag := fmt.Sprintf("%s-lane%d-%02d", r.laneTag(loopNo), q.lane, q.idx)

	// Start from the latest landing tip so the review sees work merged by other
	// lanes, not the stale tip from when the loop (or the last review) began.
	// jobsBase is itself a git probe when --jobs-target is set (it rev-parses
	// the side ref to choose it), so resolve it once here and reuse the name
	// for the tip read and the log line instead of probing again per use.
	base := wt.Base()
	baseRef := r.jobsBase(cleanCtx)
	if tip, err := r.repo.Tip(cleanCtx, baseRef); err != nil {
		r.logReview(loopNo, laneIdx, review, "Cannot read %s before %s, using the lane's previous base: %v", baseRef, review, err)
	} else if tip != "" {
		base = tip
	}

	// Switch the lane to a review-specific branch from the current tip.
	oldBranch := wt.Branch
	branch := gitx.LaneBranch(tag, gitx.BranchSlug(review))
	if err := wt.StartBranch(cleanCtx, branch, base); err != nil {
		r.logReview(loopNo, laneIdx, review, "Cannot start branch for %s in lane %d: %v", review, laneIdx, err)
		res := Result{Review: review, Agent: r.pickAgent(review, nil),
			ExitCode: -1, Status: StatusFail, Detail: err.Error()}
		r.publishReviewEnd(res, loopNo, laneIdx, "", "", 1)
		return res
	}
	if oldBranch != "" && oldBranch != branch {
		if err := r.repo.DeleteBranch(cleanCtx, oldBranch); err != nil {
			r.logReview(loopNo, laneIdx, review, "Cannot delete lane branch %s before %s: %v", oldBranch, review, err)
		}
	}

	// advance resets the lane to the landing tip so it is ready for the next
	// review. Called on every exit path after the review branch is no longer
	// needed in the worktree (merged, discarded, or conflict-kept).
	advance := func(deleteBranch bool) {
		branchToDelete := wt.Branch
		tip := base
		if t, err := r.repo.Tip(cleanCtx, baseRef); err != nil {
			r.logReview(loopNo, laneIdx, review, "Cannot read %s after %s, advancing lane %d to its previous base: %v",
				baseRef, review, laneIdx, err)
		} else if t != "" {
			tip = t
		}
		if err := wt.Advance(cleanCtx, tip); err != nil {
			r.logReview(loopNo, laneIdx, review, "Cannot advance lane %d after %s: %v", laneIdx, review, err)
			if !deleteBranch {
				// A later switch or removal must leave the unlanded branch intact.
				wt.Branch = ""
			}
		}
		if deleteBranch && branchToDelete != "" {
			if err := r.repo.DeleteBranch(cleanCtx, branchToDelete); err != nil {
				r.logReview(loopNo, laneIdx, review, "Cannot delete review branch %s for %s: %v", branchToDelete, review, err)
			}
		}
	}

	res := r.runReview(ctx, review, loopNo, laneIdx, wt)
	res.Branch = wt.Branch

	if res.Status != StatusOK {
		advance(true)
		res.Branch = ""
		return res
	}

	changes, chErr := treeChanges(context.WithoutCancel(ctx), wt.Dir)
	if chErr != nil {
		r.log("Cannot read the status of the %s worktree, so the commit subject falls back to a generic one: %v",
			review, chErr)
	}
	msg := commitSubject(res.Subject, changes)
	changed, err := wt.CommitAll(context.WithoutCancel(ctx), msg)
	if err != nil {
		r.logReview(loopNo, laneIdx, review, "Cannot commit %s worktree: %v", review, err)
		res.Status = StatusFail
		r.bus.Publish(Event{
			Kind: EvMerge, Dir: r.cfg.Dir, Review: review, Loop: loopNo, Lane: laneIdx + 1,
			Branch: wt.Branch, Status: StatusFail, Text: err.Error(),
		})
		advance(true)
		res.Branch = ""
		return res
	}
	if !changed {
		res.Ins, res.Del, res.HaveLines = 0, 0, true
		advance(true)
		res.Branch = ""
		return res
	}
	if ins, del, ok := r.repo.DiffStat(ctx, wt.Dir, base, "HEAD"); ok {
		res.Ins, res.Del, res.HaveLines = ins, del, true
	}

	clearMerge := r.controlActivity.startMerge(review, wt.Branch)
	r.mergeMu.Lock()
	mr := r.mergeReview(context.WithoutCancel(ctx), wt.Branch, msg)
	resolved := false
	// A log line is a blocking publish on the event bus, and every lane merges
	// here, so the lines the merge step produces are held back and published
	// once the lock is free. A subscriber that stalls must not park the merge
	// lock with it.
	var held []string
	if !mr.Merged && mr.Conflict && r.cfg.ResolveConflicts && ctx.Err() == nil {
		fixed, notes := r.resolveConflict(ctx, review, wt.Branch, tag, msg, loopNo, laneIdx)
		if fixed.Merged {
			mr, resolved = fixed, true
		}
		held = append(held, notes...)
	}
	if mr.Merged {
		if mr.Detail != "" {
			held = append(held, mr.Detail)
		}
		if r.cfg.Push {
			held = append(held, r.pushLanded(ctx, review)...)
		}
	}
	r.mergeMu.Unlock()
	clearMerge()
	for _, line := range held {
		if line != "" {
			r.logReview(loopNo, laneIdx, review, "%s", line)
		}
	}

	switch {
	case mr.Merged:
		if resolved {
			r.logReview(loopNo, laneIdx, review, "Merged %s after resolving a conflict%s", review, linesNote(res))
		} else {
			r.logReview(loopNo, laneIdx, review, "Merged %s%s", review, linesNote(res))
		}
		ev := Event{
			Kind: EvMerge, Dir: r.cfg.Dir, Review: review, Loop: loopNo, Lane: laneIdx + 1,
			Branch: wt.Branch, Status: StatusOK,
		}
		if res.HaveLines {
			ev.Ins, ev.Del = new(res.Ins), new(res.Del)
		}
		r.bus.Publish(ev)
		advance(true)
	default:
		if mr.Conflict {
			res.Status = StatusConflict
			r.logReview(loopNo, laneIdx, review, "MERGE CONFLICT: %s kept on branch %s (%s)", review, wt.Branch, mr.Detail)
			r.logReview(loopNo, laneIdx, review, "To land it after resolving: %s", r.landingHint(wt.Branch, msg))
		} else {
			res.Status = StatusFail
			r.logReview(loopNo, laneIdx, review, "MERGE FAILED: %s kept on branch %s (%s)", review, wt.Branch, mr.Detail)
		}
		r.bus.Publish(Event{
			Kind: EvMerge, Dir: r.cfg.Dir, Review: review, Loop: loopNo, Lane: laneIdx + 1,
			Branch: wt.Branch, Status: res.Status, Text: mr.Detail,
		})
		// Branch kept for human inspection; advance the lane without deleting it.
		advance(false)
	}
	return res
}

// runReview dispatches one review to one agent. wt is nil for in-place runs.
func (r *Runner) runReview(ctx context.Context, review string, loopNo, laneIdx int, wt *gitx.Worktree) (res Result) {
	start, reason := r.policyReviewStart(ctx, review, loopNo, laneIdx, wt)
	if reason != "" {
		lane := ""
		if wt != nil {
			lane = wt.Branch
		}
		res := Result{Review: review, ExitCode: -1, Status: StatusSkipped, Detail: reason}
		r.logReview(loopNo, laneIdx, review, "Skipped: %s (%s)", review, reason)
		r.publishReviewEnd(res, loopNo, laneIdx, start.state.prompt, lane, 1)
		return res
	}
	if start.repo != nil {
		defer func() { r.policyReviewDone(ctx, start, res, laneIdx, wt) }()
	}
	var snap gitx.Snapshot
	if wt == nil && r.repo != nil && r.mayRetry() && gitx.Available() {
		var err error
		snap, err = r.repo.Snapshot(ctx)
		if err != nil {
			r.logReview(loopNo, laneIdx, review, "Warning: cannot snapshot the tree before %s: %v", review, err)
		}
	}
	lease, err := r.acquireAgent(ctx, review, nil, "", true)
	if err != nil {
		res := Result{Review: review, ExitCode: -1, Status: StatusFail, Detail: err.Error()}
		interruptedOnCancel(ctx, &res)
		if errors.Is(err, errPoolStopped) {
			res.Status = StatusInterrupted
		}
		r.logReview(loopNo, laneIdx, review, "%s", res.Detail)
		r.publishReviewEnd(res, loopNo, laneIdx, "", "", 1)
		return res
	}
	return r.runReviewAttempt(ctx, review, loopNo, laneIdx, wt, nil, lease, 1, 0, snap)
}

// mayRetry reports whether a failed launch or nonzero exit can run again:
// either another attempt on the same agent, or a different agent in the pool.
func (r *Runner) mayRetry() bool {
	if r.liveLimits().retries > 0 {
		return true
	}
	p := r.lockPool()
	defer p.mu.Unlock()
	count := 0
	for _, a := range p.agents {
		if a.mode != "removed" {
			count++
			if count > 1 {
				return true
			}
		}
	}
	return false
}

// shouldResume reports whether this launch may resume the spec's previous
// session, and records that the spec has now started one.
func (r *Runner) shouldResume(spec agent.Spec, wt *gitx.Worktree) (bool, bool) {
	if !r.cfg.ContinueSessions || wt != nil {
		return false, false
	}
	p := r.lockPool()
	sameTool := 0
	for _, a := range p.agents {
		if a.mode != "removed" && a.spec.Tool == spec.Tool {
			sameTool++
		}
	}
	p.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	resume := r.sessionStarted[spec] && sameTool == 1
	for prior := range r.sessionStarted {
		if prior.Tool == spec.Tool && prior != spec {
			delete(r.sessionStarted, prior)
			delete(r.acpSessions, prior)
		}
	}
	r.sessionStarted[spec] = true
	return resume, sameTool == 1
}

func (r *Runner) runReviewAttempt(ctx context.Context, review string, loopNo, laneIdx int,
	wt *gitx.Worktree, exclude map[string]bool, lease agentLease, firstAttempt, attempt int, snap gitx.Snapshot) Result {

	defer r.releaseAgent(&lease, procResult{Canceled: true}, 0, false)
	spec := lease.spec
	res := Result{Review: review, Agent: spec, ExitCode: -1}
	// The attempt this launch publishes as, and the one its outcome closes.
	// Saturating, so a firstAttempt/attempt pair a caller carries past the
	// int ceiling (a hot-reload handoff, a test double) publishes the
	// ceiling rather than a wrapped negative attempt.
	number := saturatingAdd(firstAttempt, attempt)

	dir := r.cfg.Dir
	lane := ""
	if wt != nil {
		dir = wt.Dir
		// The lane's review branch is the journal's record of which worktree
		// this review ran in: with --jobs > 1 the lane a review lands in is
		// whichever goroutine won the queue race, so only the branch captured
		// here tells a replay which working directory the agent saw.
		lane = wt.Branch
	}

	// The web pause holds every attempt before it publishes a start.
	if gate := r.cfg.Gate; gate != nil {
		if err := gate.Wait(ctx); err != nil {
			res.Status, res.Detail = StatusInterrupted, err.Error()
			r.publishReviewEnd(res, loopNo, laneIdx, "", lane, number)
			return res
		}
		if r.soft.Load() || r.finish.Load() {
			res.Status = StatusInterrupted
			return res
		}
	}

	rev, ok := r.cfg.Set.Get(review)
	if !ok {
		r.logReview(loopNo, laneIdx, review, "No such review: %s", review)
		return r.neverLaunched(res, loopNo, laneIdx, lane, "unknown name")
	}
	body, err := rev.Body()
	if err != nil {
		r.logReview(loopNo, laneIdx, review, "Cannot read prompt for %s: %v", review, err)
		return r.neverLaunched(res, loopNo, laneIdx, lane, err.Error())
	}
	// Recorded on both of this attempt's events: a prompt edited mid-run makes
	// its later attempts carry a different fingerprint, and the journal says so.
	promptSHA := prompt.Fingerprint(body)

	// Session resume targets an agent CLI's most recent session in a
	// directory, not a model id. Skip it when two models of one CLI are in the
	// pool (their sessions would mix), and in worktree mode, where every
	// review runs in a different directory anyway.
	resume, mayResume := r.shouldResume(spec, wt)

	timeout := r.liveLimits().timeout
	text := prompt.Compose(body, timeout, review, r.cfg.Yolo, r.toolsFor(review), r.reviewScope(review, laneIdx, wt), r.cfg.AppendInstruction)
	argv, err := agent.BuildCmd(spec, text, agent.BuildOpts{
		Context:  ctx,
		Continue: resume,
		Binary:   lease.bin,
		Stream:   r.cfg.Stream,
		Timeout:  timeout,
		Dir:      dir,
		Now:      r.bus.Clock(),
	})
	if err != nil {
		r.logReview(loopNo, laneIdx, review, "Cannot build command for %s: %v", spec.Label(), err)
		res.Status = StatusFail
		res.Detail = err.Error()
		r.forgetSession(spec)
		r.releaseAgent(&lease, procResult{Err: err}, 0, false)
		if retry, ok := r.retry(ctx, review, "", true, loopNo, laneIdx, wt, snap, exclude, lease, firstAttempt, attempt); ok {
			return retry
		}
		interruptedOnCancel(ctx, &res)
		r.publishReviewEnd(res, loopNo, laneIdx, promptSHA, lane, number)
		return res
	}

	origin := ""
	if rev.IsProject() {
		origin = " [project]"
	}
	r.logReview(loopNo, laneIdx, review, "Running %s%s with %s (timeout %s)", review, origin, spec.Label(),
		humanize.Duration(timeout))
	var spanID string
	var traceEnv []string
	if r.cfg.TraceChild != nil {
		spanID, traceEnv = r.cfg.TraceChild()
	}
	res.SpanID = spanID
	r.bus.Publish(Event{
		Kind: EvReviewStart, Dir: r.cfg.Dir, Review: review,
		Agent: spec.Label(), Loop: loopNo, Lane: laneIdx + 1, Attempt: number,
		PromptSHA: promptSHA, Branch: lane,
		SpanID: spanID,
	})

	before, haveBefore := gitx.Stats{}, false
	if wt == nil {
		r.repo.Invalidate()
		before, haveBefore = r.sample(ctx)
	}

	start := r.now()

	// The run's token budget is read between reviews, so a launch that never
	// stops on its own is the one shape of spend no ceiling catches. A review
	// that reaches the whole budget by itself is stopped here, from the
	// provider's own counters, and starts no successor: the loop's own budget
	// check has already been passed by the time the figure arrives.
	reviewCtx, stopReview := context.WithCancel(ctx)
	defer stopReview()
	cap := r.liveReviewCap(stopReview)
	poolCap := newReviewCap(lease.remaining, stopReview)
	providerReading := func(tokens int) {
		cap.reading(tokens)
		poolCap.reading(tokens)
	}

	usage := r.watchUsageAttempt(reviewCtx, spec, dir, review, loopNo, laneIdx, start, providerReading, number, spanID)
	defer usage.halt()

	acpResume := ""
	if resume {
		r.mu.Lock()
		acpResume = r.acpSessions[spec]
		r.mu.Unlock()
	}
	pr := r.runBilledProc(reviewCtx, spec, withACP(reviewCtx, procOpts{
		Tool: spec.Tool, NoSandbox: r.cfg.NoSandbox, SandboxWrite: r.cfg.SandboxWrite,
		ACPRequireResume: mayResume,
		Argv:             argv,
		Dir:              dir,
		Timeout:          timeout,
		Raw:              r.cfg.Raw,
		MaxLinesPerSec:   outputRateLimit,
		Now:              r.now,
		After:            r.bus.AfterFn(),
		Sink:             r.outputSink(review, spec.Label(), loopNo, laneIdx),
		// Cumulative for this review: the dashboard turns successive values
		// into a rate, and a review that never reports usage sends nothing.
		Usage:    func(u agent.Usage) { usage.report(u.Reported(), max(u.Thinking, 0)) },
		Envelope: func(u agent.Usage) { providerReading(u.Reported()) },
		Stream:   r.cfg.Stream,
		Env:      traceEnv,
	}, spec, text, resume, acpResume))
	tokens, thinking := usage.settle()
	res.Elapsed = max(r.now().Sub(start), 0)
	lease.elapsed = res.Elapsed
	res.ExitCode = pr.ExitCode
	res.Subject = pr.Subject
	res.FileNotes = pr.FileNotes
	res.Tokens = max(pr.Usage.Reported(), tokens)
	res.Thinking = max(max(pr.Usage.Thinking, 0), thinking)

	if wt == nil {
		r.repo.Invalidate()
		if after, ok := r.sample(ctx); ok && haveBefore {
			// Attribution only holds when this review was the only writer.
			if r.cfg.Jobs == 1 {
				res.Ins, res.Del = delta(before, after)
				res.HaveLines = true
			}
		}
	}

	// spec.Label() is a string-allocating rendering of the one agent this
	// attempt ran; the outcome switch below reads it in more than one arm
	// (log line and Detail), so render it once, verbatim, before the switch.
	label := spec.Label()
	spentTokens, overBudget := cap.spent()
	poolSpent, overPoolBudget := poolCap.spent()
	res.Tokens = max(res.Tokens, spentTokens, poolSpent)
	r.releaseAgent(&lease, pr, res.Tokens, overBudget || overPoolBudget)
	r.wakeBudgetWaiters()
	switch {
	case overBudget:
		// A runaway is not a failure of the review and not an interruption of
		// the run, and it is not retried: every attempt at the same launch
		// costs what the last one did. The reading that stopped it is the
		// ceiling, not a sum the caller has to add up.
		r.logReview(loopNo, laneIdx, review, "OVER BUDGET: %s with %s after %s: one review spent %d tokens, "+
			"the run's whole budget", review, label,
			humanize.Duration(res.Elapsed), spentTokens)
		res.Status = StatusFail
		res.Detail = fmt.Sprintf("stopped at %d tokens, the run's token budget", spentTokens)
		r.forgetSession(spec)
	case overPoolBudget:
		res.Status = StatusFail
		res.Detail = fmt.Sprintf("stopped at %d tokens, %s reached its agent budget", poolSpent, label)
		r.logReview(loopNo, laneIdx, review, "OVER BUDGET: %s", res.Detail)
		r.forgetSession(spec)
	case pr.Canceled:
		if errors.Is(pr.Err, errCostAdmission) {
			res.Detail = pr.Err.Error()
		}
		r.logReview(loopNo, laneIdx, review, "Interrupted: %s (%s) after %s%s", review, label,
			humanize.Duration(res.Elapsed), withNote("", res.Detail))
		res.Status = StatusInterrupted
		r.forgetSession(spec)
	case pr.TimedOut:
		r.logReview(loopNo, laneIdx, review, "TIMEOUT: %s (%s) after %s", review, label, humanize.Duration(timeout))
		res.Status = StatusTimeout
		r.forgetSession(spec)
	case pr.Err != nil:
		r.logReview(loopNo, laneIdx, review, "FAILED to launch %s for %s: %v", label, review, pr.Err)
		res.Status = StatusFail
		res.Detail = pr.Err.Error()
		r.forgetSession(spec)
		note := pr.Note
		if errors.Is(pr.Err, errArchivedKimi) {
			note = pr.Err.Error()
		}
		if retry, ok := r.retry(ctx, review, note, errors.Is(pr.Err, errArchivedKimi), loopNo, laneIdx, wt, snap, exclude, lease, firstAttempt, attempt); ok {
			return retry
		}
		interruptedOnCancel(ctx, &res)
	case pr.StreamErr != nil:
		// The agent ran to its own end but its output was cut short, so the
		// subject and note were parsed from a partial stream. Retrying is
		// worth a try, and saying so beats filing a cut transcript as a
		// finished review. This sits below the cancel and timeout arms
		// because those close the pipes on purpose, which a reader sees as
		// the same broken pipe.
		r.logReview(loopNo, laneIdx, review, "LOST OUTPUT: %s (%s) after %s: %v", review, label,
			humanize.Duration(res.Elapsed), pr.StreamErr)
		res.Status = StatusFail
		res.Detail = withNote("output stream ended early", pr.StreamErr.Error())
		r.forgetSession(spec)
		note := pr.Note
		if errors.Is(pr.StreamErr, errACPPromptFailed) || errors.Is(pr.StreamErr, errACPAuthenticationRequired) {
			note = lastNote([]byte(pr.StreamErr.Error()))
		}
		if retry, ok := r.retry(ctx, review, note, errors.Is(pr.StreamErr, errACPAuthenticationRequired), loopNo, laneIdx, wt, snap, exclude, lease, firstAttempt, attempt); ok {
			return retry
		}
		interruptedOnCancel(ctx, &res)
	case pr.ExitCode != 0:
		r.logReview(loopNo, laneIdx, review, "FAILED: %s (%s) after %s, exit %d", review, label,
			humanize.Duration(res.Elapsed), pr.ExitCode)
		res.Status = StatusFail
		res.Detail = withNote(fmt.Sprintf("%s exited %d", label, pr.ExitCode), pr.Note)
		r.forgetSession(spec)
		if retry, ok := r.retry(ctx, review, pr.Note, false, loopNo, laneIdx, wt, snap, exclude, lease, firstAttempt, attempt); ok {
			return retry
		}
		interruptedOnCancel(ctx, &res)
	default:
		res.Status = StatusOK
		if pr.ACPSession != "" && r.cfg.ContinueSessions && wt == nil {
			r.mu.Lock()
			if r.acpSessions == nil {
				r.acpSessions = make(map[agent.Spec]string)
			}
			r.acpSessions[spec] = pr.ACPSession
			r.mu.Unlock()
		}
		if pr.Skipped && r.leftTreeAlone(ctx, wt, res) {
			res.Status, res.Detail = StatusSkipped, pr.SkipReason
			r.logReview(loopNo, laneIdx, review, "Skipped: %s (%s) in %s%s", review, label,
				humanize.Duration(res.Elapsed), withNote("", pr.SkipReason))
		} else {
			r.logReview(loopNo, laneIdx, review, "Done: %s (%s) in %s%s", review, label,
				humanize.Duration(res.Elapsed), linesNote(res))
		}
	}

	r.publishReviewEnd(res, loopNo, laneIdx, promptSHA, lane, number)
	return res
}

// leftTreeAlone reports whether a review that printed the skip line changed
// nothing, which is what the line claims. A lane or stack checkout starts
// clean, so any status entry is the review's own; a status that cannot be
// read counts as a change, because a lane discards the tree of a review that
// is not ok. In place the tree may already be dirty, so the measured lines
// decide, and a run that measured none takes the agent's word.
func (r *Runner) leftTreeAlone(ctx context.Context, wt *gitx.Worktree, res Result) bool {
	if wt == nil {
		// Each side tested on its own: Ins and Del arrive saturated at
		// MaxInt from a sample that hit the line bound, and their sum
		// wraps past zero, which would read a tree the review rewrote
		// as one it left alone.
		return !res.HaveLines || (res.Ins == 0 && res.Del == 0)
	}
	scope, err := wt.CommitScope(context.WithoutCancel(ctx))
	return err == nil && len(scope) == 0
}

// neverLaunched reports a review that could not start: a name the set does
// not carry, or a prompt that would not read. The fingerprint is empty, since
// no body was ever fingerprinted.
func (r *Runner) neverLaunched(res Result, loopNo, laneIdx int, branch, detail string) Result {
	res.Status = StatusFail
	res.Detail = "never launched: " + detail
	r.publishReviewEnd(res, loopNo, laneIdx, "", branch, 1)
	return res
}

// interruptedOnCancel downgrades a recorded failure to interrupted when the
// context ended the review. retry gives up on a canceled context as well as on
// an exhausted budget, and a cancel is what every other path records, so a
// review killed during its retry backoff is not a failure of the review.
func interruptedOnCancel(ctx context.Context, res *Result) {
	if ctx.Err() != nil {
		res.Status = StatusInterrupted
	}
}

// usageWatch tracks one review's live token usage from the two independent
// sources the runner has: what the agent prints, and what it writes to its own
// session transcript. Whichever reports more is the truth, and an agent that
// does neither reports nothing at all.
//
// The transcript watcher lives exactly as long as the agent does. Its context
// is derived from the review's, so an interrupt stops it too, and settle joins
// it before review_end: the lane key is the agent, not the review, so a tick
// published after this review has ended would be attributed to whatever that
// agent starts next.
type usageWatch struct {
	publish func(tokens, thinking int)

	reader transcriptReader
	stop   context.CancelFunc
	done   sync.WaitGroup

	mu        sync.Mutex
	best      int
	bestThink int
}

// watchUsage starts following spec's transcript, which only counts what it
// writes from since onward. onProvider is called with each reading the
// transcript itself reports, which is the provider's record rather than
// anything the model printed: the review's token cap acts on it. attempt
// and spanID are this attempt's own, the same pair EvReviewStart carries
// (attempt.go:395) and EvReviewEnd copies from Result (publishReviewEnd):
// telemetry pairs a usage tick to its open span by SpanID and, on replay,
// by attempt (findOpen, telemetry.go), so a tick carrying neither pairs by
// base key alone and a retry's ticks can land on the previous attempt's
// span while it is still the most recent open. Journal replay has no
// SpanID (it is not journaled), so those pair on attempt, which the
// journal does carry.
// watchUsage is watchUsageAttempt with no attempt identity: the one caller
// outside a launch (a test driving the watcher directly) has no attempt
// pair to stamp, and its ticks pair by base key as they always did.
func (r *Runner) watchUsage(ctx context.Context, spec agent.Spec, dir, review string,
	loopNo, laneIdx int, since time.Time, onProvider func(tokens int)) *usageWatch {
	return r.watchUsageAttempt(ctx, spec, dir, review, loopNo, laneIdx, since, onProvider, 0, "")
}

func (r *Runner) watchUsageAttempt(ctx context.Context, spec agent.Spec, dir, review string,
	loopNo, laneIdx int, since time.Time, onProvider func(tokens int), attempt int, spanID string) *usageWatch {

	w := &usageWatch{
		publish: func(tokens, thinking int) {
			r.bus.Publish(Event{
				Kind: EvUsage, Dir: r.cfg.Dir, Review: review,
				Agent: spec.Label(), Loop: loopNo, Lane: laneIdx + 1, Tokens: tokens, Thinking: thinking,
				Attempt: attempt, SpanID: spanID,
			})
		},
		reader: getOpenTranscript(spec.Tool, dir, since),
	}
	watchCtx, cancel := context.WithCancel(ctx)
	w.stop = cancel
	w.done.Go(func() {
		w.reader.Run(watchCtx, func(tokens, thinking int) {
			w.report(tokens, thinking)
			if onProvider != nil {
				onProvider(tokens)
			}
		})
	})
	return w
}

// report records a reading and publishes it only when it grew, so a repeated
// tick does not republish the same counts. The publish stays under mu: the
// inline launch path and the transcript watcher report from different
// goroutines, and a tick released to overtake the one already in flight
// regresses the counter a consumer reads (the dashboard keys lanes by agent
// and samples rates from successive ticks). Holding mu across the publish
// cannot park a reporter: EvUsage is droppable, so Bus.Publish never blocks
// on a full subscriber, and no other lock is taken inside it.
func (w *usageWatch) report(tokens, thinking int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if tokens <= w.best && thinking <= w.bestThink {
		return
	}
	w.best = max(w.best, tokens)
	w.bestThink = max(w.bestThink, thinking)
	w.publish(w.best, w.bestThink)
}

// settle ends the watcher and returns the highest counts either source saw.
// The agent's last records are written as it exits, so the final read happens
// here rather than on a tick that already passed.
func (w *usageWatch) settle() (tokens, thinking int) {
	w.halt()
	if out, think := w.reader.Final(); out > 0 || think > 0 {
		w.report(out, think)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.best, w.bestThink
}

// halt stops the watcher and waits for it. It is safe to call twice, so a
// review that returns early still joins the goroutine it started.
func (w *usageWatch) halt() {
	w.stop()
	w.done.Wait()
}

// publishReviewEnd puts one review's outcome on the bus. Every path that
// decides a status uses it, including a skip that never launched, so the
// journal and the dashboard cannot disagree with the stats.
func (r *Runner) publishReviewEnd(res Result, loopNo, laneIdx int, promptSHA, branch string, attempt int) {
	ev := Event{
		Kind: EvReviewEnd, Dir: r.cfg.Dir, Review: res.Review,
		Agent: res.Agent.Label(), Loop: loopNo, Lane: laneIdx + 1, Status: res.Status, Attempt: attempt,
		ExitCode: new(res.ExitCode), Elapsed: res.Elapsed.Seconds(),
		Tokens: res.Tokens, Thinking: res.Thinking,
		PromptSHA: promptSHA, Branch: branch, Text: res.Detail, SpanID: res.SpanID,
	}
	if res.HaveLines {
		ev.Ins, ev.Del = new(res.Ins), new(res.Del)
	}
	r.bus.Publish(ev)
}

// Retry delays. A rate limit or a dropped connection clears in seconds, so the
// wait starts long enough to matter and doubles from there. The delays are
// vars so tests can shrink them; production always sees 5s. Lanes retry
// concurrently, so backoff reads the pair under retryDelayMu and tests write
// it through setRetryDelays: a plain write racing a lane's read is a data
// race, and reading the two values separately could pair a new base with a
// stale cap.
var (
	retryBaseDelay = 5 * time.Second
	retryMaxDelay  = 2 * time.Minute
	retryDelayMu   sync.RWMutex
)

// retryDelays returns the current base and cap as one consistent pair.
func retryDelays() (base, max time.Duration) {
	retryDelayMu.RLock()
	defer retryDelayMu.RUnlock()
	return retryBaseDelay, retryMaxDelay
}

// setRetryDelays replaces both delays as one pair. Tests use it instead of
// assigning the vars directly, so a write never races a concurrent backoff.
func setRetryDelays(base, max time.Duration) {
	retryDelayMu.Lock()
	retryBaseDelay, retryMaxDelay = base, max
	retryDelayMu.Unlock()
}

// maxBackoffDoublings bounds the doubling loop in backoff: a Duration has
// 63 bits, so past 32 doublings even a 1ns base is owed the cap, and stopping
// there keeps the loop short when the cap itself is enormous. Attempts at or
// past it still double under the cap (see backoff), they just stop early
// once the cap is reached.
const maxBackoffDoublings = 63

// retry reruns a review after a launch failure or a nonzero exit: first on the
// same agent, backing off between tries, then on a different one. Timeouts are
// deliberately not retried: the next attempt would most likely spend the same
// budget for the same reason.
//
// A retried review starts from the same state as the first attempt: in an
// isolated review the worktree is reset to its base commit; in place, the
// working tree is restored to the snapshot taken before the first attempt,
// including the user's own uncommitted files. Either way the failed attempt's
// half-applied fixes cannot leak into what the retry sees, commits, or merges.
//
// note is the agent's own last line, and it can end the same-agent attempts
// before they start: a spent quota or a rejected key is a statement about the
// account, and the same command spends its whole budget to hear it again. The
// fallback to another agent still runs, because another CLI may hold another
// account, and the operator's --usage-limit is the one that stops a run whose
// agents share one window. terminal marks a failure that retries cannot clear.
func (r *Runner) retry(ctx context.Context, review, note string, terminal bool, loopNo, laneIdx int, wt *gitx.Worktree,
	snap gitx.Snapshot, exclude map[string]bool, failed agentLease, firstAttempt, attempt int) (Result, bool) {

	if ctx.Err() != nil || r.budgetExhausted() != "" {
		return Result{}, false
	}
	retries := r.liveLimits().retries
	label := failed.spec.Label()
	switch {
	case attempt < retries && (terminal || terminalAgentFailure(note)):
		if note != "" {
			r.logReview(loopNo, laneIdx, review, "Not retrying %s with %s: it stopped for a reason another attempt cannot clear (%s)",
				review, label, note)
		}
	case attempt < retries:
		delay := r.backoff(review, attempt)
		r.logReview(loopNo, laneIdx, review, "Retrying %s with %s in %s (attempt %d of %d)", review, label,
			humanize.Duration(delay), saturatingAdd(attempt, 2), saturatingAdd(retries, 1))
		if !r.sleep(ctx, delay) || r.windowSpent(ctx) {
			return Result{}, false
		}
		if attempt < r.liveLimits().retries {
			lease, err := r.acquireAgent(ctx, review, exclude, failed.id, true)
			switch {
			case err != nil:
				if !errors.Is(err, context.Canceled) && !errors.Is(err, errPoolStopped) {
					r.logReview(loopNo, laneIdx, review, "Cannot retry %s with %s: %v", review, label, err)
				}
			case attempt >= r.liveLimits().retries:
				r.releaseAgent(&lease, procResult{Canceled: true}, 0, false)
			case !r.resetForRetrySnap(ctx, review, loopNo, laneIdx, wt, snap):
				r.releaseAgent(&lease, procResult{Canceled: true}, 0, false)
				return Result{}, false
			default:
				return r.runReviewAttempt(ctx, review, loopNo, laneIdx, wt, exclude, lease, firstAttempt, saturatingAdd(attempt, 1), snap), true
			}
		}
	}
	next := make(map[string]bool, len(exclude)+1)
	maps.Copy(next, exclude)
	next[failed.id] = true
	lease, err := r.acquireAgent(ctx, review, next, "", true)
	if err != nil {
		return Result{}, false
	}
	r.logReview(loopNo, laneIdx, review, "Retrying %s with another agent after %s failed", review, label)
	if r.windowSpent(ctx) || !r.resetForRetrySnap(ctx, review, loopNo, laneIdx, wt, snap) {
		r.releaseAgent(&lease, procResult{Canceled: true}, 0, false)
		return Result{}, false
	}
	return r.runReviewAttempt(ctx, review, loopNo, laneIdx, wt, next, lease, saturatingAdd(saturatingAdd(firstAttempt, attempt), 1), 0, snap), true
}

func (r *Runner) resetForRetrySnap(ctx context.Context, review string, loopNo, laneIdx int, wt *gitx.Worktree, snap gitx.Snapshot) bool {
	if wt != nil {
		if err := wt.ResetToBase(ctx); err != nil {
			r.logReview(loopNo, laneIdx, review, "Cannot restore the worktree for %s before the retry: %v", review, err)
			return false
		}
		return true
	}
	if !snap.Valid() {
		r.logReview(loopNo, laneIdx, review, "Cannot retry %s: the tree before the first attempt was not captured", review)
		return false
	}
	if err := r.repo.Restore(ctx, snap); err != nil {
		r.logReview(loopNo, laneIdx, review, "Cannot restore the tree for %s before the retry: %v", review, err)
		return false
	}
	return true
}

// forgetSession drops spec from the resume set so a later launch of the same
// agent starts a new session. A failed, timed-out, or interrupted attempt must
// not be continued: --continue-sessions is for context between successful
// reviews, and retrying inside a failed conversation would replay its effects.
func (r *Runner) forgetSession(spec agent.Spec) {
	r.mu.Lock()
	delete(r.sessionStarted, spec)
	delete(r.acpSessions, spec)
	r.mu.Unlock()
}

func (r *Runner) forgetToolSessions(tool string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for spec := range r.sessionStarted {
		if spec.Tool == tool {
			delete(r.sessionStarted, spec)
			delete(r.acpSessions, spec)
		}
	}
}

// backoff is the wait before the next attempt: doubling, capped, and jittered
// so reviews that failed together do not come back together. The jitter is
// keyed by review and attempt, so a seeded run replays it exactly no matter
// how many lanes are retrying at once.
func (r *Runner) backoff(review string, attempt int) time.Duration {
	base, maxDelay := retryDelays()
	d := maxDelay
	if attempt <= 0 {
		// The cap bounds every attempt, first included: the base is a
		// var tests may raise past the cap, and an uncapped first wait
		// would exceed the stated maximum.
		d = min(base, maxDelay)
	} else {
		// Doubled by repeated addition under the cap rather than one shift:
		// base<<attempt wraps a large base (a var tests raise) past the
		// Duration ceiling, and a wrap landing small and positive would
		// pass both guards and wait a wrapped sliver where the cap is
		// owed. The loop stops at the cap, so it runs at most
		// log-doublings past it before the bound is honest again. The
		// cap check is written without subtraction: grown + grown can
		// itself overflow when the cap is past half the Duration range,
		// and the wrapped sum would read as a small grown instead of
		// the cap. Attempt is bounded by maxBackoffDoublings so a
		// caller passing MaxInt loops no longer than any Duration needs.
		grown := base
		for i := 0; i < attempt && i < maxBackoffDoublings; i++ {
			if grown >= maxDelay {
				break
			}
			if grown > maxDelay-grown {
				// The next doubling reaches or passes the cap.
				grown = maxDelay
				break
			}
			grown += grown
		}
		if grown > 0 && grown < maxDelay {
			d = grown
		}
	}
	// A non-positive bound makes the wait negative or meaningless: a
	// negative base or cap (both vars are settable) gives d <= 0 on attempt
	// 0, and a negative base on a later attempt still falls back to the cap
	// above, waiting minutes where no wait was configured. Clamp every
	// non-positive bound to no wait.
	if d <= 0 || (attempt > 0 && base <= 0) {
		return 0
	}
	jitter := drawIndex64(r.seed, fmt.Sprintf("backoff\x00%s\x00%d", review, attempt),
		int64(d/2)+1)
	return d/2 + time.Duration(jitter)
}

// outputSink forwards normalized agent lines onto the bus. --quiet drops them
// at the source, so a chatty agent costs nothing.
//
// Strip recognized credentials before publishing, because agent output can
// quote provider errors, environment values, or repository files. Display
// sanitization removes terminal controls but does not conceal credentials.
// The same redaction protects subjects, file notes, and child-process errors.
// EvOutput feeds the terminal, dashboard scrollback, and optional --log file;
// the run journal excludes output events (Droppable). Redaction covers known
// credential assignments, flags, Authorization headers, fixed token prefixes,
// and URL userinfo. An unlabelled value or an unknown token shape can still
// be displayed. It is not a source-code or confidentiality filter: quoted
// repository content and values the redactor cannot recognize remain visible.
func (r *Runner) outputSink(review, agentLabel string, loopNo, laneIdx int) func(normalize.Line) {
	if r.cfg.Quiet {
		return nil
	}
	return func(l normalize.Line) {
		r.bus.Publish(Event{
			Kind: EvOutput, Dir: r.cfg.Dir, Review: review, Agent: agentLabel,
			Loop: loopNo, Lane: laneIdx + 1,
			Text: runx.RedactSecrets(l.Text), LineKind: l.Kind, Repeat: l.Repeat,
		})
	}
}

func linesNote(res Result) string {
	if !res.HaveLines || (res.Ins == 0 && res.Del == 0) {
		return ""
	}
	return fmt.Sprintf(", +%d/-%d lines", res.Ins, res.Del)
}
