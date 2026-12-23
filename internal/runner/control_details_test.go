// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

func TestControlDetailsShowQueueResultsAndPendingMerge(t *testing.T) {
	set, _ := promptSet(t, "a-review", "b-review")
	r := &Runner{
		cfg:     Config{Reviews: []string{"a-review", "b-review"}, Set: set},
		st:      NewStats(time.Time{}, nil),
		pending: []queued{{review: "b-review"}, {review: "a-review"}, {review: "b-review"}},
	}
	r.live.paused = true
	for range controlDetailLimit {
		r.st.Add(Result{Review: "b-review", Status: StatusOK, HaveLines: true})
	}
	r.st.Add(Result{Review: "b-review", Status: StatusConflict, Branch: "conflict/ref", Elapsed: 2 * time.Second})
	landed := r.controlActivity.startMerge("b-review", "pending/ref")
	detail := func() string {
		t.Helper()
		for _, row := range r.Controls().Reviews {
			if row.ID == "b-review" {
				return row.Detail
			}
		}
		t.Fatal("missing review row")
		return ""
	}
	got := detail()
	for _, want := range []string{
		"#1 (loop 1), #3 (loop 1)", "Waiting: run dispatch paused",
		"conflict · changes n/a · 2s", "Branches retained at conflict: conflict/ref",
		"+0 −0 lines", "Pending or active merges: pending/ref",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Count(got, "lines · n/a") != controlDetailLimit-1 {
		t.Fatalf("result history did not respect its cap: %q", got)
	}
	landed()
	for range controlDetailLimit {
		r.st.Add(Result{Review: "b-review", Status: StatusOK})
	}
	got = detail()
	if strings.Contains(got, "Pending or active merges") || strings.Contains(got, "conflict ·") ||
		!strings.Contains(got, "Branches retained at conflict: conflict/ref") {
		t.Fatalf("merge state or older conflict history is wrong: %q", got)
	}
}

func TestControlDetailsShowRealAgentWaitAndUsage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		set, _ := promptSet(t, "a-review")
		bus := NewBus()
		events := bus.Subscribe(16)
		r := &Runner{cfg: Config{
			Agents: []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}, Set: set,
		}, bus: bus}
		poolCommand(t, r, "agent-limit", "claude", "1")
		poolCommand(t, r, "agent-pin", "a-review", "claude")
		lease, err := r.acquireAgent(t.Context(), "a-review", nil, "", true)
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan error, 1)
		go func() {
			next, err := r.acquireAgent(t.Context(), "a-review", nil, "", true)
			r.releaseAgent(&next, procResult{}, 0, false)
			got <- err
		}()
		synctest.Wait()
		detail := r.Controls().Reviews[0].Detail
		if !strings.Contains(detail, "Waiting for an agent: 1") || !strings.Contains(detail, "claude (at capacity)") ||
			!strings.Contains(detail, "Eligible for a new assignment: none") || strings.Contains(detail, "codex") {
			t.Fatalf("incorrect waiting and eligibility details: %q", detail)
		}
		if ev := <-events; ev.Review != "a-review" || ev.Lane != 0 || !strings.Contains(ev.Text, "claude (at capacity)") {
			t.Fatalf("waiting log = %+v, want it to name the review and no worker", ev)
		}
		lease.elapsed = 1750 * time.Millisecond
		r.releaseAgent(&lease, procResult{}, 12, false)
		if err := <-got; err != nil {
			t.Fatal(err)
		}
		snap := r.Controls()
		if detail := snap.Reviews[0].Detail; strings.Contains(detail, "Waiting for an agent") || !strings.Contains(detail, "Eligible for a new assignment: claude") {
			t.Fatalf("agent remained unavailable: %q", detail)
		}
		if detail := snap.Agents[0].Detail; !strings.Contains(detail, "12 tokens") || !strings.Contains(detail, "1.75s") {
			t.Fatalf("missing measured usage or time: %q", detail)
		}
	})
}
