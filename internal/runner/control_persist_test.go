// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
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
	p.routes["a"] = agentRoute{pin: []string{"claude"}}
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
	if *review.weight != 3 || !review.skip || !review.until.Equal(time.Date(2026, time.December, 12, 0, 1, 0, 0, time.UTC)) ||
		!slices.Equal(next.live.next, []string{"a"}) {
		t.Fatalf("restored review = %+v, next = %v", review, next.live.next)
	}
	if _, excluded := next.live.reviews["b"]; excluded {
		t.Fatal("restored a control for an excluded review")
	}
	a := next.pool.agents["claude"]
	if !a.cooldown.Equal(time.Date(2026, time.December, 12, 0, 0, 30, 0, time.UTC)) || a.busy != 0 || a.tokens != 90 ||
		!slices.Equal(next.pool.routes["a"].pin, []string{"claude"}) {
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

func TestControlHandoffSkipsDurationOnClockStepNotResumeAt(t *testing.T) {
	base := time.Date(2026, time.March, 8, 1, 30, 0, 0, time.UTC)
	cur := base
	bus := NewBus()
	bus.SetClock(func() time.Time { return cur })
	// The predecessor anchored at base and recorded one hour of elapsed;
	// its duration deadlines sit one to three minutes past that hour.
	// The wall clock steps forward two hours during the exec, so the
	// successor anchors two hours later and its clock reads one hour
	// behind the anchor. Every duration deadline keeps its remainder;
	// resume-at, a wall schedule, is not translated at all.
	cfg := Config{Dir: "/tree", Reviews: []string{"a"}, Agents: []agent.Spec{{Tool: "claude"}},
		Started: base.Add(2 * time.Hour)}
	h := ControlHandoff{Anchor: base, Elapsed: time.Hour,
		Reviews: map[string]reviewHandoff{"a": {Paused: true, Until: base.Add(time.Hour + time.Minute)}},
		Pool: poolHandoff{Agents: []agentHandoff{{ID: "claude", Mode: "paused",
			PauseUntil: base.Add(time.Hour + 2*time.Minute), Cooldown: base.Add(time.Hour + 30*time.Second)}}},
		Settings: settingsHandoff{JobsFor: 2, JobsEnd: base.Add(time.Hour + 3*time.Minute)},
	}
	cur = base.Add(2*time.Hour + time.Hour)
	next := &Runner{bus: bus, cfg: cfg}
	next.restoreControls(h)
	if got := next.live.reviews["a"].until.Sub(cur); got != time.Minute {
		t.Fatalf("review pause remainder = %v, want 1m", got)
	}
	a := next.pool.agents["claude"]
	if a.mode != "paused" || a.pauseUntil.Sub(cur) != 2*time.Minute ||
		a.cooldown.Sub(cur) != 30*time.Second {
		t.Fatalf("restored agent pause/cooldown = %q %v %v", a.mode, a.pauseUntil, a.cooldown)
	}
	if next.settings.jobsFor != 2 || next.settings.jobsEnd.Sub(cur) != 3*time.Minute {
		t.Fatalf("restored jobs window = %d %v", next.settings.jobsFor, next.settings.jobsEnd.Sub(cur))
	}
	// A deadline already elapsed at the predecessor's handoff drops:
	// judged on elapsed, the one-minute pause is behind the run.
	h.Elapsed = 2 * time.Hour
	next = &Runner{bus: bus, cfg: cfg}
	next.restoreControls(h)
	if !next.live.reviews["a"].until.IsZero() || next.pool.agents["claude"].mode != "" ||
		!next.pool.agents["claude"].cooldown.IsZero() || next.settings.jobsFor != 0 {
		t.Fatal("elapsed duration deadlines were rearmed")
	}
	// resume-at is a wall-clock schedule: a step past it fires it, no
	// translation.
	cur = base.Add(2 * time.Hour)
	eh := ControlHandoff{Anchor: base, Elapsed: time.Hour,
		Settings: settingsHandoff{ResumeAt: base.Add(time.Minute)}}
	next = &Runner{bus: bus, cfg: cfg}
	next.restoreControls(eh)
	if !next.settings.resumeAt.Equal(base.Add(time.Minute)) || next.settings.resumeAt.After(cur) {
		t.Fatalf("resume-at = %v, want the wall instant", next.settings.resumeAt)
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

func TestControlHandoffKeepsPoolRestrictionsAndUnavailableAgents(t *testing.T) {
	cfg := Config{
		Agents: []agent.Spec{{Tool: "claude"}, {Tool: "gemini"}},
		Bin:    map[string]string{"codex": filepath.Join(t.TempDir(), "missing")},
	}
	saved := poolHandoff{
		Agents: []agentHandoff{
			{ID: "claude", Mode: "disabled", Weight: 1},
			{ID: "codex", Mode: "removed", Weight: 1},
		},
		Routes: map[string]routeHandoff{"commit": {
			Prefer: []string{"codex", "gemini"}, Pin: []string{"codex", "claude"}, Exclude: []string{"gemini"},
		}},
	}
	r := &Runner{cfg: cfg}
	r.restorePool(ControlHandoff{Pool: saved})
	h := r.poolHandoff()
	if route := h.Routes["commit"]; !slices.Equal(route.Prefer, saved.Routes["commit"].Prefer) ||
		!slices.Equal(route.Pin, saved.Routes["commit"].Pin) || !slices.Equal(route.Exclude, []string{"gemini"}) {
		t.Fatalf("route restrictions changed across handoff: %+v", route)
	}
	cfg.Agents = append(cfg.Agents, agent.Spec{Tool: "codex"})
	next := &Runner{cfg: cfg}
	next.restorePool(ControlHandoff{Pool: h})
	if next.pool.agents["claude"].mode != "disabled" || next.pool.agents["codex"].mode != "removed" {
		t.Fatal("a disabled or removed agent rejoined the eligible pool")
	}
	if id, _, _ := next.pool.choose(1, time.Now(), "commit", nil, "", false); id != "" {
		t.Fatalf("restored route unexpectedly chose %q", id)
	}
}

func TestControlHandoffRunKeepsAllWorkersDrainedUntilResumed(t *testing.T) {
	repo := testRepo(t)
	reviews := []string{"a-review"}
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: changed=0"`)
	cfg := baseConfig(t, repo, set, reviews, bin)
	cfg.ResumeQueue = reviews
	cfg.ResumeControls.Workers = workersHandoff{Shared: true, Slots: []workerHandoff{{}, {}}}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	bus := NewBus()
	events := bus.Subscribe(256)
	r, err := New(ctx, cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.workerJobs(); got != 0 {
		t.Fatalf("restored target jobs = %d, want 0", got)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer bus.Close()
		r.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-done })
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		rows := r.workerRows()
		if len(rows) == 2 {
			for _, row := range rows {
				if row.State != "drained" {
					t.Fatalf("restored worker = %+v", row)
				}
			}
			break
		}
		select {
		case <-done:
			t.Fatal("run exited instead of waiting for a worker")
		case <-ctx.Done():
			t.Fatal("run did not restore worker slots")
		case <-ticker.C:
		}
	}
	if err := r.Control(ControlCommand{Action: "worker-resume", Target: "2"}); err != nil {
		t.Fatal(err)
	}
	starts := 0
	for ev := range events {
		if ev.Kind == EvReviewStart {
			starts++
			if ev.Branch == "" {
				t.Fatal("review ran without an isolated branch")
			}
		}
	}
	if starts != 1 || r.Stats().Counts().OK != 1 {
		t.Fatalf("started %d reviews, counts %+v", starts, r.Stats().Counts())
	}
	rows := r.workerRows()
	if len(rows) != 2 || rows[0].State != "drained" || rows[0].OK != 0 || rows[1].OK != 1 {
		t.Fatalf("only worker 2 should have run a review, got %+v", rows)
	}
}

// The journal cap is in code points: 600 CJK characters are 1800 bytes,
// and a byte count dropped text the 1024-character limit admits.
func TestControlTextCountsCodePoints(t *testing.T) {
	if got := controlText(strings.Repeat("界", 600)); got == "" {
		t.Error("600-rune text dropped by the byte-counted cap")
	}
	if got := controlText(strings.Repeat("界", 1100)); got != "" {
		t.Error("1100-rune text admitted past the 1024 code-point cap")
	}
}

// singleAgentSpec keyword check folds the way ParseSpecs folds a name
// (NFC, lowercase, NFC). A bare ToLower missed the decomposed spelling
// of the set keyword (I plus combining dot above), and ParseSpecs then
// accepted that set name as the microagent tool, returning an unnamed spec.
func TestSingleAgentSpecRejectsDecomposedMixed(t *testing.T) {
	for _, in := range []string{"mixed", "MIXED", "MİXED"} {
		if _, err := singleAgentSpec(in); err == nil {
			t.Errorf("singleAgentSpec(%q) accepted the set keyword", in)
		}
	}
}

func TestControlJournalRecordsCostRateEdits(t *testing.T) {
	bus := NewBus()
	t.Cleanup(bus.Close)
	events := bus.Subscribe(4)
	r := &Runner{bus: bus}
	applySetting(t, r, "cost-rate:claude:provider/model", "tokens:03.00,15.000")
	applySetting(t, r, "cost-rate:claude:provider/model", "off")
	want := []ControlChange{
		{Action: "cost-rate", Target: "claude:provider/model", Value: "tokens:3,15", Boundary: "next dispatch decision"},
		{Action: "cost-rate", Target: "claude:provider/model", Value: "off", Boundary: "next dispatch decision"},
	}
	for _, change := range want {
		select {
		case ev := <-events:
			if ev.Kind != EvLog || ev.Control == nil || *ev.Control != change || ev.Text != change.summary() {
				t.Fatalf("cost rate event = %+v", ev)
			}
		default:
			t.Fatal("cost rate event was not published")
		}
	}
	_, _, saved := r.ControlHandoff(false)
	if !slices.Equal(saved.History, want) {
		t.Fatalf("saved history = %+v", saved.History)
	}
	next := &Runner{}
	next.restoreControls(saved)
	if !slices.Equal(next.controlHistory(), r.controlHistory()) {
		t.Fatalf("restored history = %v, want %v", next.controlHistory(), r.controlHistory())
	}
}

func TestSafeControlChangeValidatesAndRedactsCostRates(t *testing.T) {
	for _, command := range []ControlCommand{
		{Action: "cost-rate:", Value: "flat:1"},
		{Action: "cost-rate:claude:", Value: "off"},
		{Action: "cost-rate::model", Value: "off"},
		{Action: "cost-rate:[redacted]", Value: "off"},
		{Action: "cost-rate:claude:bad\nmodel", Value: "off"},
		{Action: "cost-rate:claude@high", Value: "off"},
		{Action: "cost-rate:claude", Value: "flat:1e9"},
		{Action: "cost-rate", Target: "claude", Value: "tokens:1,2,3"},
		{Action: "cost-rate", Target: "claude:\x1b[31msecret", Value: "off"},
	} {
		if change, ok := safeControlChange(command); ok {
			t.Errorf("accepted invalid cost rate %+v as %+v", command, change)
		}
	}
	change, ok := safeControlChange(ControlCommand{
		Action: "cost-rate:claude:sk-proj-abcdefghijklmnopqrstuvwxyz0123456789",
		Target: "ignored",
		Value:  "flat:.02500",
	})
	if !ok || change.Target != "[redacted]" || change.Value != "flat:0.025" {
		t.Fatalf("redacted rate = %+v, ok = %t", change, ok)
	}
	if restored, ok := safeControlChange(ControlCommand{Action: change.Action, Target: change.Target, Value: change.Value}); !ok || restored != change {
		t.Fatalf("restored redacted rate = %+v, ok = %t", restored, ok)
	}
}

// A screen reads the controls on the same goroutine that reads its events, so
// a change that waits for that screen to take an event must not hold what the
// read needs.
func TestControlsReadableWhileAChangeWaitsForASubscriber(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bus := NewBus()
		stalled := bus.Subscribe(0)
		r := &Runner{cfg: Config{Reviews: []string{"code-review"}}, st: &Stats{}, bus: bus}
		changed := make(chan error, 1)
		go func() { changed <- r.Control(ControlCommand{Action: "pause"}) }()
		synctest.Wait() // the change is waiting to publish
		free := r.controlJournal.mu.TryLock()
		if free {
			r.controlJournal.mu.Unlock()
			if got := r.Controls(); len(got.Reviews) != 1 || r.ControlsFinished() {
				t.Errorf("controls = %+v, want the one review of an unfinished run", got)
			}
		} else {
			t.Error("the control history is locked while a subscriber stalls")
		}
		<-stalled
		if err := <-changed; err != nil {
			t.Fatal(err)
		}
		if got := r.controlHistory(); len(got) != 1 {
			t.Errorf("history = %v, want the pause", got)
		}
	})
}
