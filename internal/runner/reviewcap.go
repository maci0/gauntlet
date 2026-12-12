// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Stopping one review that has spent the run's whole token budget on its own.
// The budget itself is a scheduling bound: it is read before a loop, before a
// review, and before a retry, so it decides what starts next and never what is
// already running. That is the right shape for fifty reviews of ordinary size
// and the wrong one for a single launch an agent keeps extending, where the
// provider is charged for every turn until the timeout kills it.

package runner

import (
	"context"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// reviewCap is the run's --token-budget applied to one launch. A launch that
// reaches the whole ceiling on its own is stopped and its work dropped: no
// run spends its entire budget in one launch, so the figure is a runaway,
// not the plan.
//
// Only a figure the provider itself stated reaches it. A number matched out
// of the agent's prose can be a fixture the model read or a figure it
// invented, and a model that printed one would otherwise stop its own review
// and end the run. The machine-readable usage envelope and the session
// transcript are both written by the provider, so either can trip it; prose
// cannot. Without either source, the timeout bounds the launch instead.
type reviewCap struct {
	limit    int
	limitNow func() int
	stop     context.CancelFunc

	mu      sync.Mutex
	tokens  int
	tripped bool
}

// newReviewCap returns the cap for one review. A limit of zero (no budget) is
// a cap that never trips, which is what the same code path then does.
func newReviewCap(limit int, stop context.CancelFunc) *reviewCap {
	return &reviewCap{limit: limit, stop: stop}
}

func (r *Runner) liveReviewCap(stop context.CancelFunc) *reviewCap {
	c := newReviewCap(0, stop)
	c.limitNow = func() int { return r.liveLimits().tokens }
	return c
}

// reading records what the provider has reported for the review so far and
// stops the launch the first time it reaches the ceiling. Readings are
// cumulative, so the first crossing is also the one that ends it.
func (c *reviewCap) reading(tokens int) {
	if c == nil {
		return
	}
	limit := c.limit
	if c.limitNow != nil {
		limit = c.limitNow()
	}
	if limit <= 0 || tokens < limit {
		return
	}
	c.mu.Lock()
	if c.tripped {
		c.mu.Unlock()
		return
	}
	c.tokens, c.tripped = tokens, true
	stop := c.stop
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
}

// spent reports the reading that stopped this launch, and whether it did.
// The caller reads it after the launch returns, so the answer is the ceiling
// rather than whatever the agent printed while being killed.
func (c *reviewCap) spent() (tokens int, tripped bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tokens, c.tripped
}

// helperCapLimit is the most one helper launch, or one run of helper
// launches, may report before it is stopped. A suggest triage or a
// standalone commit is one short prompt, not a review: spending the run's
// whole budget in it is a runaway by the same argument as a review, and
// without a cap of its own the launch runs to its timeout on the same
// loop a review would be stopped in seconds. The bound is the per-launch
// ceiling, so the triage's tries share it through one cap: each try is
// capped at what remains, and the caller stops when the cap trips. Zero,
// unbounded, when the run has no token budget at all.
const helperCapLimit = 250_000

// helperBudget overrides a run's token budget for one helper step, lowered
// to the helper ceiling and never raised, so a smaller run budget still
// binds first. A nil RunTokens leaves the tally at the caller's own.
func helperBudget(limit int, run *Tokens) (int, *Tokens) {
	if limit <= 0 {
		return 0, run
	}
	return min(limit, helperCapLimit), run
}

// boundedLaunch runs one non-review agent launch (a commit step, a conflict
// resolution) under the same two bounds as a review: the run's token budget,
// applied live to this launch alone, and the run tally, which the launch's
// spend joins when it ends. These launches have no review row, so without
// this their tokens would be invisible to the ceiling that reads the tally
// between reviews and to the summary that reports what the run spent. No
// transcript watcher bills them: the live cap reads only the envelope, and
// the tally takes the launch's final usage, so a launch with neither counts
// nothing toward either.
//
// start names the launch in the over-budget log line, the way a review is
// named there. The boolean reports an over-budget stop, which the caller
// reads as its launch having failed: the work it did not land, and counting
// it as landed would free a tree git still sees dirty or merge a resolution
// nothing finished.
func (r *Runner) boundedLaunch(ctx context.Context, lease *agentLease, start string, o procOpts) (procResult, bool) {
	launchCtx, stop := context.WithCancel(ctx)
	defer stop()
	cap := r.liveReviewCap(stop)
	poolCap := newReviewCap(lease.remaining, stop)
	o.Envelope = func(u agent.Usage) {
		cap.reading(u.Reported())
		poolCap.reading(u.Reported())
	}
	started := r.now()
	pr := r.runBilledProc(launchCtx, lease.spec, o)
	lease.elapsed = max(r.now().Sub(started), 0)
	spentTokens, overBudget := cap.spent()
	poolSpent, overPoolBudget := poolCap.spent()
	tokens := max(pr.Usage.Reported(), spentTokens, poolSpent, 0)
	r.st.addTokens(tokens, max(pr.Usage.Thinking, 0))
	r.releaseAgent(lease, pr, tokens, overBudget || overPoolBudget)
	r.wakeBudgetWaiters()
	if overBudget {
		r.log("OVER BUDGET: %s stopped after spending %d tokens, the run's whole budget", start, spentTokens)
	} else if overPoolBudget {
		r.log("OVER BUDGET: %s stopped after spending %d tokens, reaching its agent budget", start, poolSpent)
	}
	return pr, overBudget || overPoolBudget
}

// cappedLaunch runs one helper agent launch (suggest triage, a standalone
// commit) under a token cap on its own, outside a Runner: a fresh Stats
// tally when the caller has none, or the passed run tally when it does, so
// helper spend counts against the same ceiling reviews do. The cap is the
// helper ceiling lowered over whatever the caller passed, applied live to
// the machine-readable usage this launch reports. No transcript watcher
// bills it, exactly as boundedLaunch: without envelope usage the launch
// runs to its timeout, and its final usage still joins the tally when it
// ends.
//
// The caller keeps one cap across its tries: pass the same cap and stats
// to every try, and each try is capped at what remains of the shared
// ceiling, so five agents in a triage cannot each spend the whole helper
// budget. hold reports whether the launch was stopped for spending it.
func cappedLaunch(ctx context.Context, o procOpts, cap *reviewCap, st *Stats) (procResult, bool) {
	launchCtx, stop := context.WithCancel(ctx)
	defer stop()
	cap.stop = stop
	o.Envelope = func(u agent.Usage) { cap.reading(u.Reported()) }
	pr := runProc(launchCtx, o)
	spentTokens, overBudget := cap.spent()
	tokens := max(pr.Usage.Reported(), spentTokens, 0)
	st.addTokens(tokens, max(pr.Usage.Thinking, 0))
	return pr, overBudget
}

// helperTally builds the shared tally and cap for a sequence of helper
// launches under one ceiling: the caller's run tally when it has one, else
// its own, with the helper ceiling lowered over the caller's limit. A zero
// limit means no budget was configured and the cap never trips, so a
// caller with no --token-budget behaves exactly as before.
func helperTally(limit int, run *Tokens, now func() time.Time) (*Stats, *reviewCap) {
	// Optional clock: callers on the run path pass theirs so a seeded
	// replay stamps helper stats from the run clock, not wall time.
	// A zero time leaves Start unset, as a test hand-built Stats does.
	var start time.Time
	if now != nil {
		start = now()
	}
	st := NewStats(start, run)
	st.helperStart = st.Tokens()
	lim, _ := helperBudget(limit, run)
	cap := newReviewCap(0, nil)
	cap.limitNow = func() int {
		if lim <= 0 {
			return 0
		}
		// st.Tokens() with a shared run tally reads every directory's
		// reviews too, so the helper spend the cap still has is the
		// ceiling less the run total at helper start, less what this
		// sequence has added since. st.tallyAtStart is that anchor when
		// a shared tally exists; addTokens grows Tokens() by exactly
		// what the helpers spent, so the difference is the spend.
		return lim - (st.Tokens() - st.helperStart)
	}
	return st, cap
}
