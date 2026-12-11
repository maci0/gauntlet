// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/runner"
)

// An empty-status result is publication metadata recovered without an
// agent: fold skips it before ByAgent, so it has no per-agent row. The run
// totals must not carry its elapsed or timed tokens either: summing
// Stats.Totals there printed a tok/s (and an Agent time average) over work
// no review ran, a verdict over units the per-agent rows never held. The
// mixed run pins the same rule beside a real result: phantom seconds and
// tokens beside 100 over 20s must not move the rate off ~5 tok/s.
func TestSummaryRateIgnoresEmptyStatusResults(t *testing.T) {
	claude := agent.Spec{Tool: "claude"}
	only := Dir{Loops: 1, Stats: &runner.Stats{}}
	only.Stats.Add(runner.Result{Review: "pub", Agent: claude, Status: "", Tokens: 100, Elapsed: 20 * time.Second})
	only.Stats.Add(runner.Result{Review: "pub2", Agent: claude, Status: "", Tokens: 900})
	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{only}, time.Second)
	got := out.String()
	if strings.Contains(got, "tok/s") || strings.Contains(got, "Agent time:") {
		t.Errorf("a run of only empty-status results printed a timed rate:\n%s", got)
	}
	mixed := Dir{Loops: 1, Stats: &runner.Stats{}}
	mixed.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK, Tokens: 100, Elapsed: 20 * time.Second})
	mixed.Stats.Add(runner.Result{Review: "pub", Agent: claude, Status: "", Tokens: 900, Elapsed: 20 * time.Second})
	var out2 bytes.Buffer
	Summary(&out2, Palette{}, []Dir{mixed}, time.Second)
	got2 := out2.String()
	if !strings.Contains(got2, "~5 tok/s") {
		t.Errorf("run figures include the empty-status result's seconds:\n%s", got2)
	}
	if strings.Contains(got2, "~25 tok/s") {
		t.Errorf("run rate counts the empty-status result's tokens:\n%s", got2)
	}
	// The Agent time average divides the same set: agentTime excludes
	// the empty-status result, so its count must too. Pairing the
	// excluded seconds with a count that includes it printed
	// "20s across 2 reviews (avg 10s)" for one timed review.
	if !strings.Contains(got2, "Agent time: 20s across 1 reviews (avg 20s, summed wall)") {
		t.Errorf("agent time average pairs mismatched units:\n%s", got2)
	}
}
