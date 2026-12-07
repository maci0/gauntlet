// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/humanize"
)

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
