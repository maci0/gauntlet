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

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/humanize"
)

// reviewCap is the run's --token-budget applied to one launch. A review that
// reaches the whole ceiling on its own is stopped: no run spends its entire
// budget in one review, so the figure is the runaway rather than the plan, and
// the work is dropped rather than committed on the strength of what it cost.
//
// Only a figure the provider itself stated reaches it. A number matched out of
// the agent's prose can be a fixture the model read, a line it invented, or a
// figure quoted from a file in the reviewed tree, and a model that printed one
// would otherwise be able to stop its own review and end the run. So the two
// sources are kept apart here: the machine-readable usage envelope and the
// session transcript, both written by the provider rather than by the model.
// Prose supplies no trusted figure, but an available transcript still can.
// Without either source, the review is bounded by its timeout instead.
type reviewCap struct {
	limit int
	stop  context.CancelFunc

	mu      sync.Mutex
	tokens  int
	tripped bool
}

// newReviewCap returns the cap for one review. A limit of zero (no budget) is
// a cap that never trips, which is what the same code path then does.
func newReviewCap(limit int, stop context.CancelFunc) *reviewCap {
	return &reviewCap{limit: limit, stop: stop}
}

// reading records what the provider has reported for the review so far and
// stops the launch the first time it reaches the ceiling. Readings are
// cumulative, so the first crossing is also the one that ends it.
func (c *reviewCap) reading(tokens int) {
	if c == nil || c.limit <= 0 || tokens < c.limit {
		return
	}
	c.mu.Lock()
	if c.tripped {
		c.mu.Unlock()
		return
	}
	c.tokens, c.tripped = tokens, true
	c.mu.Unlock()
	c.stop()
}

// spent reports the reading that stopped this review, and whether it did. The
// caller reads it after the launch returns, so the answer is the ceiling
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
// resolution) under the same two bounds a review lives by: the run's token
// budget, applied live to this launch alone, and the run tally, which the
// launch's spend joins when it ends. A review row carries those for a
// review; these launches have no row, and without this their tokens were
// invisible to the ceiling that reads the tally between reviews and to the
// summary that reports what the run spent.
//
// start names the launch in the over-budget log line, the way a review is
// named there. The boolean reports an over-budget stop, which the caller
// reads as its launch having failed: the work it was asked for did not land,
// and counting it as landed would free a tree git still sees dirty or merge
// a resolution nothing finished.
func (r *Runner) boundedLaunch(ctx context.Context, start string, o procOpts) (procResult, bool) {
	launchCtx, stop := context.WithCancel(ctx)
	defer stop()
	cap := newReviewCap(r.cfg.TokenBudget, stop)
	o.Envelope = func(u agent.Usage) { cap.reading(u.Reported()) }
	pr := runProc(launchCtx, o)
	spentTokens, overBudget := cap.spent()
	tokens := max(pr.Usage.Reported(), 0)
	if overBudget && spentTokens > tokens {
		tokens = spentTokens
	}
	r.st.addTokens(tokens, max(pr.Usage.Thinking, 0))
	if overBudget {
		r.log("OVER BUDGET: %s stopped after spending %d tokens, the run's whole budget (%s)",
			start, spentTokens, humanize.Duration(r.cfg.Timeout))
	}
	return pr, overBudget
}
