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
	"fmt"
	"sync"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/normalize"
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
// step names the launch for the dashboards, in its Text, Review, Loop and Lane.
//
// over says how a budget stopped the launch, "" when none did. The caller logs
// it and reads its launch as failed: the work it did not land, and counting
// it as landed would free a tree git still sees dirty or merge a resolution
// nothing finished.
func (r *Runner) boundedLaunch(ctx context.Context, lease *agentLease, step Event, o procOpts) (pr procResult, over string) {
	launchCtx, stop := context.WithCancel(ctx)
	defer stop()
	cap := r.liveReviewCap(stop)
	poolCap := newReviewCap(lease.remaining, stop)
	o.Envelope = func(u agent.Usage) {
		cap.reading(u.Reported())
		poolCap.reading(u.Reported())
	}
	step.Dir, step.Agent = r.cfg.Dir, lease.spec.Label()
	step.Kind = EvStepStart
	r.bus.Publish(step)
	started := r.now()
	pr = r.runBilledProc(launchCtx, lease.spec, o)
	lease.elapsed = max(r.now().Sub(started), 0)
	spentTokens, overBudget := cap.spent()
	poolSpent, overPoolBudget := poolCap.spent()
	tokens := max(pr.Usage.Reported(), spentTokens, poolSpent, 0)
	step.Kind, step.Tokens, step.Thinking = EvStepEnd, tokens, max(pr.Usage.Thinking, 0)
	r.bus.Publish(step)
	r.st.addTokens(tokens, step.Thinking)
	r.releaseAgent(lease, pr, tokens, overBudget || overPoolBudget)
	r.wakeBudgetWaiters()
	if overBudget {
		over = fmt.Sprintf("stopped after spending %d tokens, the run's whole budget", spentTokens)
	} else if overPoolBudget {
		over = fmt.Sprintf("stopped after spending %d tokens, reaching its agent budget", poolSpent)
	}
	return pr, over
}

// helperCapLimit is the most one helper launch, or one run of helper
// launches, may report before it is stopped. A suggest triage or a
// standalone commit is one short prompt, not a review: spending the run's
// whole budget in it is a runaway by the same argument as a review, and
// without a cap of its own the launch runs to its timeout on the same
// loop a review would be stopped in seconds.
const helperCapLimit = 250_000

// helperCap is one token ceiling over a sequence of helper launches (the
// suggest triage, a standalone commit) that run outside a Runner. Each launch
// is capped at what the ones before it left, so five agents in a triage cannot
// each spend the whole ceiling. The zero value has no ceiling.
type helperCap struct {
	limit, spent int
	run          *Tokens
}

// newHelperCap lowers the run's token budget to the helper ceiling, so a
// smaller budget still binds first. No budget is no ceiling.
func newHelperCap(budget int, run *Tokens) *helperCap {
	return &helperCap{limit: min(budget, helperCapLimit), run: run}
}

// launch runs one helper under what is left of the ceiling and adds its spend
// to the run tally. No transcript watcher bills it, exactly as boundedLaunch:
// without envelope usage the launch runs to its timeout. A ceiling already
// spent launches nothing.
func (h *helperCap) launch(ctx context.Context, o procOpts) procResult {
	if h.limit > 0 && h.spent >= h.limit {
		return procResult{ExitCode: -1, OverBudget: true}
	}
	launchCtx, stop := context.WithCancel(ctx)
	defer stop()
	cap := newReviewCap(h.limit-h.spent, stop)
	o.Envelope = func(u agent.Usage) { cap.reading(u.Reported()) }
	pr := runProc(launchCtx, o)
	spentTokens, overBudget := cap.spent()
	pr.OverBudget = overBudget
	tokens := max(pr.Usage.Reported(), spentTokens)
	addBounded(&h.spent, tokens)
	h.run.Add(tokens)
	return pr
}

// capture is launch with the output returned rather than streamed: the last
// agent.TailBytes of both streams, in the order they arrived. A caller parses
// the end of it, and memory stays flat however much the agent prints.
func (h *helperCap) capture(ctx context.Context, o procOpts) (string, procResult) {
	tail := agent.NewTail(agent.TailBytes)
	o.Raw = true
	o.Sink = func(l normalize.Line) { tail.WriteLine(l.Text) }
	res := h.launch(ctx, o)
	return string(tail.Bytes()), res
}
