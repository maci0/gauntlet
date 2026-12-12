// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bytes"
	"math"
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

// The reasoning note is the same pairing: Stats.Thinking and the run
// token total fold an empty-status publication result, so a phantom
// 900 thinking tokens beside a real 100-token/50-thinking review
// printed "950 reasoning (95%)" over a denominator those 950 never
// shared with the per-agent rows below. The note must divide the
// per-agent rows' thinking by those rows' tokens.
func TestSummaryReasoningIgnoresEmptyStatusResults(t *testing.T) {
	claude := agent.Spec{Tool: "claude"}
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	d.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK, Tokens: 100, Thinking: 50, Elapsed: 20 * time.Second})
	d.Stats.Add(runner.Result{Review: "pub", Agent: claude, Status: "", Tokens: 900, Thinking: 900, Elapsed: 20 * time.Second})
	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	if !strings.Contains(got, "50 reasoning (50%)") {
		t.Errorf("run reasoning pairs mismatched units:\n%s", got)
	}
	if strings.Contains(got, "950 reasoning") {
		t.Errorf("run reasoning counts the empty-status result:\n%s", got)
	}
}

// Past the detail cap the retained rows are only the most recent ones, so
// the retained timed count would divide agentTime (still summed over every
// row) by too few reviews and overstate the average. Summary must print no
// Agent time line at all there, but still say the detail list is short.
func TestSummaryOmitsAgentTimeWhenDetailDropped(t *testing.T) {
	claude := agent.Spec{Tool: "claude"}
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	for range runner.MaxDetailResults + 1 {
		d.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK, Tokens: 100, Elapsed: 20 * time.Second})
	}
	if dropped := d.Stats.DetailDropped(); dropped != 1 {
		t.Fatalf("DetailDropped() = %d, want 1 (test setup must pass the cap)", dropped)
	}
	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	if strings.Contains(got, "Agent time:") {
		t.Errorf("agent time average printed from a truncated detail list:\n%s", got)
	}
	if !strings.Contains(got, "earlier ones are counted above but not listed") {
		t.Errorf("dropped-detail note missing:\n%s", got)
	}
}

// A positive rate under 0.5 tok/s rounded to "~0 tok/s" under %.0f: one
// token over three seconds is a measured rate, not zero. Sub-1 rates keep
// one decimal; below 0.05 they print "<0.1", as the dashboard's fmtRate
// does. No rate at all: zero, negative, NaN, infinite prints nothing.
func TestTokPerSecFormatsSubOneRates(t *testing.T) {
	cases := []struct {
		v    float64
		want string
	}{
		{0, ""}, {-1, ""}, {math.NaN(), ""}, {math.Inf(1), ""},
		{0.01, "<0.1"}, {0.04, "<0.1"}, {0.1, "0.1"}, {1.0 / 3, "0.3"},
		{0.5, "0.5"}, {1, "1"}, {5, "5"}, {999.4, "999"}, {999.5, "1.0k"}, {999.6, "1.0k"}, {1500, "1.5k"},
	}
	for _, c := range cases {
		if got := tokPerSec(c.v); got != c.want {
			t.Errorf("tokPerSec(%v) = %q, want %q", c.v, got, c.want)
		}
	}
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	claude := agent.Spec{Tool: "claude"}
	codex := agent.Spec{Tool: "codex"}
	d.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK, Tokens: 1, Elapsed: 3 * time.Second})
	d.Stats.Add(runner.Result{Review: "b-review", Agent: codex, Status: runner.StatusOK, Tokens: 1, Elapsed: 3 * time.Second})
	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	if strings.Contains(got, "~0 tok/s") || !strings.Contains(got, "~0.3 tok/s") {
		t.Errorf("a 1-token/3s rate printed as zero or missing:\n%s", got)
	}
}
