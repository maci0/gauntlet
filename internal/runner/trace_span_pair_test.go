// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
)

// review_end carries the span review_start named, so a telemetry consumer
// pairs each attempt's outcome with the span the agent was handed instead
// of re-deriving it from a key a retry shares.
func TestReviewEndCarriesItsStartSpan(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT_OK: done"`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	n := 0
	cfg.TraceChild = func() (string, []string) {
		n++
		return fmt.Sprintf("%016x", n), nil
	}
	_, events := runRecorded(t, cfg)
	var startSpan, endSpan string
	for _, ev := range events {
		switch ev.Kind {
		case EvReviewStart:
			startSpan = ev.SpanID
		case EvReviewEnd:
			endSpan = ev.SpanID
		}
	}
	if startSpan == "" || endSpan != startSpan {
		t.Fatalf("review_start span %q, review_end span %q, want equal", startSpan, endSpan)
	}
}

// A retried attempt has no review_end, so the line that reports its failure
// names it: the agent, attempt, and span its review_start did, and the outcome.
func TestFailedAttemptIsReportedAsItStarted(t *testing.T) {
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `[ -e "$0.ran" ] || { : > "$0.ran"; exit 3; }`)
	cfg := baseConfig(t, testRepo(t), set, []string{"sec-review"}, bin)
	cfg.Agents = []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	cfg.Bin["codex"] = bin
	n := 0
	cfg.TraceChild = func() (string, []string) {
		n++
		return fmt.Sprintf("%016x", n), nil
	}
	_, events := runRecorded(t, cfg)
	var starts, ends []Event
	for _, ev := range events {
		switch {
		case ev.Kind == EvReviewStart:
			starts = append(starts, ev)
		case ev.Kind == EvReviewEnd, ev.Kind == EvLog && ev.Status != "":
			ends = append(ends, ev)
		}
	}
	if len(starts) != 2 || len(ends) != 2 {
		t.Fatalf("%d starts and %d outcomes, want two attempts: %+v", len(starts), len(ends), events)
	}
	for i, want := range []struct {
		kind   Kind
		status Status
		exit   int
	}{{EvLog, StatusFail, 3}, {EvReviewEnd, StatusOK, 0}} {
		start, end := starts[i], ends[i]
		if end.Kind != want.kind || end.Status != want.status || end.ExitCode == nil || *end.ExitCode != want.exit {
			t.Errorf("attempt %d ended as %+v, want %+v", i+1, end, want)
		}
		if start.Attempt != i+1 || end.Attempt != start.Attempt || end.SpanID != start.SpanID || end.Agent != start.Agent ||
			end.Review != start.Review || end.Loop != start.Loop || end.Lane != start.Lane || end.Dir != start.Dir {
			t.Errorf("attempt %d started as %+v and ended as %+v", i+1, start, end)
		}
	}
}
