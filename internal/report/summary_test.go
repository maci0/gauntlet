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

// The run-level tok/s divides the timed token share by timed seconds, never
// the run total: a result with tokens but no Elapsed has no seconds behind it,
// so counting it against agentTime alone inflates the rate past any slowdown
// the timed work actually made. Per-agent TimedTokens must survive the merge
// across directories for the same reason. Both rows must refuse the inflated
// figure 1000/20 = 50 and show the timed 100/20 = 5.
func TestSummaryRunRateUsesTimedShare(t *testing.T) {
	claude := agent.Spec{Tool: "claude"}
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	d.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK, Tokens: 100, Elapsed: 20 * time.Second})
	d.Stats.Add(runner.Result{Review: "b-review", Agent: claude, Status: runner.StatusOK, Tokens: 900})

	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	if !strings.Contains(got, "~5 tok/s") {
		t.Errorf("run rate is not the timed share over timed seconds:\n%s", got)
	}
	if strings.Contains(got, "~50 tok/s") {
		t.Errorf("run rate counts untimed tokens against timed seconds:\n%s", got)
	}

	// Two directories, one agent, plus a second agent so the per-agent block
	// prints: the merged claude row keeps both timed shares (200 over 40s),
	// so its rate stays the timed one rather than falling back to the
	// merged total (2000 over 40s = 50).
	codex := agent.Spec{Tool: "codex"}
	e := Dir{Loops: 1, Stats: &runner.Stats{}}
	e.Stats.Add(runner.Result{Review: "c-review", Agent: claude, Status: runner.StatusOK, Tokens: 100, Elapsed: 20 * time.Second})
	e.Stats.Add(runner.Result{Review: "d-review", Agent: claude, Status: runner.StatusOK, Tokens: 900})
	e.Stats.Add(runner.Result{Review: "e-review", Agent: codex, Status: runner.StatusOK, Tokens: 40, Elapsed: 20 * time.Second})
	var out2 bytes.Buffer
	Summary(&out2, Palette{}, []Dir{d, e}, time.Second)
	got2 := out2.String()
	if !strings.Contains(got2, "claude") || !strings.Contains(got2, "~5 tok/s") {
		t.Errorf("merged per-agent rate lost the timed share:\n%s", got2)
	}
	if strings.Contains(got2, "~50 tok/s") {
		t.Errorf("merged per-agent rate counts untimed tokens:\n%s", got2)
	}
}

// A directory whose timed results reported no tokens has TimedTokens 0 but
// HasTimed set. Merging it with untimed tokens and no timed result must
// keep the flag: without it the merged row has TimedTokens 0 and
// TokensPerSec falls back to the untimed total (900 over 20s = 45), the
// inflated figure TestSummaryRunRateUsesTimedShare refuses at run level.
func TestSummaryMergedRateKeepsHasTimed(t *testing.T) {
	claude, codex := agent.Spec{Tool: "claude"}, agent.Spec{Tool: "codex"}
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	d.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK, Elapsed: 20 * time.Second})
	d.Stats.Add(runner.Result{Review: "b-review", Agent: claude, Status: runner.StatusOK, Tokens: 900})
	d.Stats.Add(runner.Result{Review: "c-review", Agent: codex, Status: runner.StatusOK, Tokens: 40, Elapsed: 20 * time.Second})

	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	if strings.Contains(got, "~45 tok/s") {
		t.Errorf("merged per-agent rate fell back to untimed tokens:\n%s", got)
	}
}

// The per-agent row names every status the run summary names. ok, fail, and
// timeout are always there; skipped, interrupted, conflict, and unrecognized
// outcomes appear only for the agent that has them, the way the summary's own
// rows stay quiet at zero.
func TestSummaryPerAgentCountsEveryStatus(t *testing.T) {
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	claude, codex := agent.Spec{Tool: "claude"}, agent.Spec{Tool: "codex"}
	d.Stats.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusOK})
	d.Stats.Add(runner.Result{Review: "b-review", Agent: claude, Status: runner.StatusSkipped})
	d.Stats.Add(runner.Result{Review: "c-review", Agent: claude, Status: runner.StatusInterrupted})
	d.Stats.Add(runner.Result{Review: "d-review", Agent: claude, Status: runner.StatusConflict})
	d.Stats.Add(runner.Result{Review: "e-review", Agent: claude, Status: runner.Status("deferred")})
	d.Stats.Add(runner.Result{Review: "f-review", Agent: codex, Status: runner.StatusFail})
	d.Stats.Add(runner.Result{Review: "g-review", Agent: codex, Status: runner.StatusTimeout})

	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	if !strings.Contains(got, "ok=1 fail=0 timeout=0 skipped=1 interrupted=1 conflict=1 other=1") {
		t.Errorf("per-agent row dropped a status the summary counts:\n%s", got)
	}
	// No trailing suffix: a zero bucket must not appear, so the line ends
	// at timeout.
	if !strings.Contains(got, "ok=0 fail=1 timeout=1\n") {
		t.Errorf("an agent with nothing skipped, interrupted, conflicting, or unrecognized gained a suffix:\n%s", got)
	}
}

// Two directories at the per-directory bound still sum to a bound, not a
// wrapped negative a rate would divide past: each directory's figure
// saturates where it was folded, and the run-wide sum saturates likewise.
func TestCollectTotalsSaturates(t *testing.T) {
	const bound = 1 << 40
	mk := func() *runner.Stats {
		s := &runner.Stats{}
		s.Add(runner.Result{Review: "a-review", Agent: agent.Spec{Tool: "claude"},
			Status: runner.StatusOK, Tokens: bound, Ins: bound, Del: bound,
			HaveLines: true, Elapsed: time.Second})
		return s
	}
	totals := collectTotals([]Dir{{Stats: mk(), Loops: 1}, {Stats: mk(), Loops: 1}})
	if totals.tokens != 2*bound || totals.ins != 2*bound {
		t.Errorf("tokens=%d ins=%d, want %d each", totals.tokens, totals.ins, 2*bound)
	}
	if len(totals.byAgent) != 1 || totals.byAgent[0].Tokens != 2*bound {
		t.Errorf("per-agent tokens = %v, want %d", totals.byAgent, 2*bound)
	}
	// A Loops figure at the int ceiling must not wrap the total negative.
	loopy := collectTotals([]Dir{{Stats: mk(), Loops: int(^uint(0) >> 1)}, {Stats: mk(), Loops: 1}})
	if loopy.loops < 0 {
		t.Errorf("loops wrapped to %d", loopy.loops) // never negative
	}
}

// The Failed line sums Fail and Timeout. At the ceiling in both buckets the
// plain sum wraps negative, so the fold saturates like the merges above.
//
// Two rows with one name (a review weighted twice, so two lanes run it)
// must order by branch in the merged lists, not by collection order: lanes
// from different directories finish in scheduler order, so a name-only
// stable sort swaps their rows between replays and the summary a seeded
// run prints is not the run a replay prints. Rows are seeded in reverse
// branch order and the directories are listed in that same reverse order,
// so a name-only stable sort keeps the wrong order and only the branch
// tie-break fixes it. The pull-request list is printed, so it gets the
// same check.
func TestCollectTotalsOrdersSameNameRowsByBranch(t *testing.T) {
	claude := agent.Spec{Tool: "claude"}
	mk := func(branch string) *runner.Stats {
		s := &runner.Stats{}
		s.Add(runner.Result{Review: "a-review", Agent: claude, Status: runner.StatusFail,
			Branch: branch, URL: "https://example.invalid/pr/" + branch})
		return s
	}
	for range 5 {
		totals := collectTotals([]Dir{{Stats: mk("zzz-lane1"), Loops: 1}, {Stats: mk("aaa-lane0"), Loops: 1}})
		if len(totals.failures) != 2 || len(totals.pullRequest) != 2 {
			t.Fatalf("failures=%d pullRequests=%d, want 2 each", len(totals.failures), len(totals.pullRequest))
		}
		if totals.failures[0].Branch != "aaa-lane0" || totals.failures[1].Branch != "zzz-lane1" {
			t.Errorf("failures order = %q, %q, want branch order aaa-lane0, zzz-lane1", totals.failures[0].Branch, totals.failures[1].Branch)
		}
		if totals.pullRequest[0].Branch != "aaa-lane0" || totals.pullRequest[1].Branch != "zzz-lane1" {
			t.Errorf("pull-request order = %q, %q, want branch order aaa-lane0, zzz-lane1", totals.pullRequest[0].Branch, totals.pullRequest[1].Branch)
		}
	}
}

func TestFailedCountSaturates(t *testing.T) {
	max := int(^uint(0) >> 1)
	if got := failedCount(runner.Counts{Fail: max, Timeout: max}); got != max {
		t.Errorf("failedCount at the ceiling both sides = %d, want %d", got, max)
	}
	if got := failedCount(runner.Counts{Fail: 2, Timeout: 3}); got != 5 {
		t.Errorf("failedCount(2, 3) = %d, want 5", got)
	}
	// Conflicts and unrecognized outcomes have their own tally rows, so
	// the Failed line excludes them: Failed + Passed + Merge conflicts +
	// Unrecognized outcomes sums to the total run.
	if got := failedCount(runner.Counts{Fail: 2, Timeout: 3, Conflict: 4, Other: 5}); got != 5 {
		t.Errorf("failedCount with conflicts and others = %d, want 5", got)
	}
}
