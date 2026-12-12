// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

func TestControlHandoffRoundTrip(t *testing.T) {
	now := time.Date(2026, time.December, 12, 0, 0, 0, 0, time.UTC)
	bus := NewBus()
	bus.SetClock(func() time.Time { return now })
	events := bus.Subscribe(4)
	cfg := Config{
		Dir: "/tree", Reviews: []string{"a", "b"}, Jobs: 3, ResumeLoops: 2,
		Agents:          []agent.Spec{{Tool: "claude"}},
		ExcludedReviews: map[string]bool{"b": true},
	}
	r := &Runner{bus: bus, cfg: cfg, loopCount: 1, pending: []queued{{review: "a"}}}
	r.live = liveControl{
		paused: true, maxLoops: new(5), maxReviews: new(4), next: []string{"a", "b"},
		reviews: map[string]liveReview{
			"a": {weight: new(3), until: now.Add(time.Minute), skip: true},
			"b": {weight: new(2)},
		},
	}
	p := r.lockPool()
	p.agents["claude"].cooldown = now.Add(30 * time.Second)
	p.agents["claude"].budget, p.agents["claude"].tokens = 100, 90
	p.agents["claude"].busy = 1
	p.routes["a"] = agentRoute{pin: "claude"}
	p.mu.Unlock()
	r.settings.limits = &runLimits{tokens: 500, timeout: time.Hour}
	r.settings.resumeAt = now.Add(15 * time.Second)
	r.workers.jobs, r.workers.shared = 2, true
	r.workers.lanes = []liveWorker{{enabled: true, paused: true}, {}, {enabled: true, ok: 1}}
	r.recordControl(ControlCommand{Action: "review-next", Target: "a"})
	ev := <-events
	if ev.Kind != EvLog || ev.Control == nil || ev.Control.Boundary != "one queue occurrence" {
		t.Fatalf("control journal event = %+v", ev)
	}

	completed, pending, handoff := r.ControlHandoff(true)
	if completed != 1 || !slices.Equal(pending, []string{"a"}) {
		t.Fatalf("checkpoint count and queue = %d, %v", completed, pending)
	}
	data, err := json.Marshal(handoff)
	if err != nil {
		t.Fatal(err)
	}
	var read ControlHandoff
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatal(err)
	}
	cfg.ResumeLoops += completed
	now = now.Add(20 * time.Second)
	next := &Runner{bus: bus, cfg: cfg, resume: pending}
	next.restoreControls(read)
	if !next.live.paused || *next.live.maxLoops != 4 || *next.live.maxReviews != 4 {
		t.Fatalf("restored scheduler limits = %+v", next.live)
	}
	review := next.live.reviews["a"]
	if *review.weight != 3 || !review.skip || !review.until.Equal(now.Add(40*time.Second)) ||
		!slices.Equal(next.live.next, []string{"a"}) {
		t.Fatalf("restored review = %+v, next = %v", review, next.live.next)
	}
	if _, excluded := next.live.reviews["b"]; excluded {
		t.Fatal("restored a control for an excluded review")
	}
	a := next.pool.agents["claude"]
	if !a.cooldown.Equal(now.Add(10*time.Second)) || a.busy != 0 || a.tokens != 90 ||
		next.pool.routes["a"].pin != "claude" {
		t.Fatalf("restored agent = %+v, route = %+v", a, next.pool.routes["a"])
	}
	if next.settings.limits.tokens != 500 || !next.settings.resumeAt.Before(now) ||
		next.workers.jobs != 2 || !next.hasResumeWorkerSlots() {
		t.Fatalf("restored limits, scheduled resume or worker slots lost")
	}
	next.workers.lanes = make([]liveWorker, 2)
	next.restoreWorkerSlotsLocked()
	if !next.workers.lanes[0].paused || next.workers.lanes[1].enabled ||
		!next.workers.lanes[2].enabled || next.workers.lanes[2].ok != 1 {
		t.Fatalf("restored workers = %+v", next.workers.lanes)
	}
	if !slices.Equal(next.controlHistory(), r.controlHistory()) {
		t.Fatalf("restored history = %v, want %v", next.controlHistory(), r.controlHistory())
	}
	select {
	case event := <-events:
		t.Fatalf("restore published %+v", event)
	default:
	}

	now = now.Add(time.Minute)
	later := &Runner{bus: bus, cfg: cfg}
	later.restoreControls(read)
	if !later.pool.agents["claude"].cooldown.IsZero() || !later.live.reviews["a"].until.IsZero() {
		t.Fatal("expired deadlines were rearmed")
	}
}

func TestControlHandoffPreservesStackSkipPositions(t *testing.T) {
	cfg := Config{StackedPRs: true, Reviews: []string{"a", "a", "a"}}
	r := &Runner{cfg: cfg, taken: []queued{{review: "a"}}, pending: []queued{{review: "a", skip: true}}}
	_, queue, h := r.ControlHandoff(true)
	if !slices.Equal(h.StackSkips, []int{1}) {
		t.Fatalf("stack skips = %v, want queue position 1", h.StackSkips)
	}
	next := &Runner{cfg: cfg, resume: queue, pending: []queued{{review: "a"}, {review: "a"}}}
	next.restoreControls(h)
	next.restoreStackSkipsLocked()
	if next.pending[0].skip || !next.pending[1].skip || len(next.resumeStackSkips) > 0 {
		t.Fatalf("restored duplicate queue = %+v", next.pending)
	}
}

func TestControlHandoffRemainingLoops(t *testing.T) {
	for _, tc := range []struct {
		h         ControlHandoff
		remaining int
		done      bool
	}{
		{ControlHandoff{}, 0, true},
		{ControlHandoff{MaxLoops: new(9)}, 4, false},
		{ControlHandoff{MaxLoops: new(0)}, 0, false},
		{ControlHandoff{MaxLoops: new(0), FinishLoop: new(6)}, 1, false},
		{ControlHandoff{MaxLoops: new(0), FinishLoop: new(0)}, 0, true},
		{ControlHandoff{MaxLoops: new(-1)}, 0, true},
	} {
		if n, done := tc.h.RemainingLoops(4, 5); n != tc.remaining || done != tc.done {
			t.Errorf("remaining = %d, done = %t, want %d, %t", n, done, tc.remaining, tc.done)
		}
	}
}
