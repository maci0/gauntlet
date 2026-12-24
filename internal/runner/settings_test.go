// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func setLive(t *testing.T, r *Runner, action, value string) {
	t.Helper()
	if err := r.settingControl(ControlCommand{Action: action, Value: value}); err != nil {
		t.Fatalf("%s %q: %v", action, value, err)
	}
}

func settingsRunner(t *testing.T, cfg Config, bus *Bus) *Runner {
	t.Helper()
	drain(bus)
	t.Cleanup(bus.Close)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestLiveSettingLimits(t *testing.T) {
	bus := NewBus()
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	bus.SetClock(func() time.Time { return now })
	r := &Runner{bus: bus, st: NewStats(now, nil), cfg: Config{Timeout: time.Hour, Retries: 2}}
	if limits := r.liveLimits(); limits.timeout != time.Hour || limits.retries != 2 {
		t.Fatalf("initial limits = %+v", limits)
	}
	setLive(t, r, "timeout", "45s")
	setLive(t, r, "retries", "0")
	if limits := r.liveLimits(); limits.timeout != 45*time.Second || limits.retries != 0 {
		t.Fatalf("updated limits = %+v", limits)
	}
	if err := r.settingControl(ControlCommand{Action: "timeout", Value: "0"}); err == nil {
		t.Error("timeout accepted 0, which would leave a wedged agent unbounded")
	}
	if got := r.liveLimits().timeout; got != 45*time.Second {
		t.Errorf("refused timeout 0 changed the limit to %v", got)
	}
	for action, value := range map[string]string{
		"timeout": "-1s", "retries": "6", "time-budget": "invalid",
		"token-budget": "-1", "cost-budget": "NaN", "resume-at": "yesterday",
		"jobs-for": "0@5m", "adaptive-priority": "maybe", "stop-unchanged-loops": "-2",
	} {
		if err := r.settingControl(ControlCommand{Action: action, Value: value}); err == nil {
			t.Errorf("%s accepted %q", action, value)
		}
	}
	setLive(t, r, "time-budget", "2m")
	now = now.Add(2 * time.Minute)
	if why := r.budgetExhausted(); why != "Runtime" {
		t.Fatalf("elapsed budget = %q", why)
	}
	setLive(t, r, "time-budget", "0")
	setLive(t, r, "token-budget", "20")
	r.st.addTokens(20, 0)
	if why := r.budgetExhausted(); why != "Token" {
		t.Fatalf("token budget = %q", why)
	}
}

func TestLiveCostBudgetStopsTheNextReview(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo '{"type":"assistant","message":{"total_cost_usd":900}}'
echo '{"type":"result","total_cost_usd":0.025}' >&2
echo '{"type":"result","subtype":"success","total_cost_usd":0.03}'`)
	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.Stream, cfg.NoSandbox = true, true
	r := settingsRunner(t, cfg, NewBus())
	setLive(t, r, "cost-budget", "0.03")
	r.Run(t.Context())
	if got := r.Stats().Counts().OK; got != 1 {
		t.Fatalf("%d reviews ran, want 1", got)
	}
	for _, row := range r.settingRows() {
		if row.ID == "cost-budget" && row.Detail != "Measured USD: 0.03 | Estimated USD: n/a | Unpriced attempts: 0" {
			t.Fatalf("cost row = %+v", row)
		}
	}

}

func TestLiveTimedActionsComposeAndRestoreLimits(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	bus := NewBus()
	bus.SetClock(func() time.Time { return now })
	r := &Runner{bus: bus, wallClock: func() time.Time { return now }}
	setLive(t, r, "resume-at", now.Add(time.Minute).Format(time.RFC3339))
	setLive(t, r, "runtime", "2d")
	setLive(t, r, "jobs-for", "3@2m")
	setLive(t, r, "memory-pressure", "on")

	jobs := 4
	check := func(advance time.Duration, low, known, wantResume bool, wantJobs int) {
		t.Helper()
		now = now.Add(advance)
		resume, next := r.settings.timedActions(now, now, jobs, low, known)
		if resume != wantResume || next != wantJobs {
			t.Fatalf("at %s got resume=%v jobs=%d, want %v/%d", now, resume, next, wantResume, wantJobs)
		}
		if jobs != next {
			jobs = next
			r.settings.lastJobs = next
		}
	}
	check(0, false, true, false, 3)
	check(time.Minute, true, true, true, 2)
	check(time.Minute, false, false, false, 2)
	check(time.Second, false, true, false, 4)
}

// TestJobsForShowsWholeSeconds: the limit's row counts down in seconds,
// rounded up, so a limit just set reads as it was typed.
func TestJobsForShowsWholeSeconds(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	bus := NewBus()
	bus.SetClock(func() time.Time { return now })
	r := &Runner{bus: bus, wallClock: func() time.Time { return now }}
	setLive(t, r, "jobs-for", "2@10m")
	for _, tt := range []struct {
		advance time.Duration
		want    string
	}{
		{0, "2@10m0s"},
		{791 * time.Microsecond, "2@10m0s"},
		{time.Second, "2@9m59s"},
	} {
		now = now.Add(tt.advance)
		var got string
		for _, row := range r.settingRows() {
			if row.ID == "jobs-for" {
				got = row.State
			}
		}
		if got != tt.want {
			t.Errorf("%s after the last look the limit reads %q, want %q", tt.advance, got, tt.want)
		}
	}
}

// TestResumeAtFollowsTheWallClockNotTheRunClock pins the split between
// the two clocks: resume-at names a wall instant, so an NTP step carries
// it even though the run clock (anchored start plus monotonic elapsed)
// does not move. Judged on the run clock, the forward step below would
// delay the resume by two hours and the backward step would fire it two
// hours before its wall instant. The jobs-for window in the same runner
// stays on the run clock either way.
func TestResumeAtFollowsTheWallClockNotTheRunClock(t *testing.T) {
	base := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	runNow, wallNow := base, base
	bus := NewBus()
	bus.SetClock(func() time.Time { return runNow })
	r := &Runner{bus: bus, wallClock: func() time.Time { return wallNow }}
	setLive(t, r, "resume-at", base.Add(time.Hour).Format(time.RFC3339))

	// The wall clock steps two hours forward (past the instant) while the
	// run clock has only reached half an hour: the resume is due.
	wallNow = base.Add(2 * time.Hour)
	runNow = base.Add(30 * time.Minute)
	if resume, _ := r.settings.timedActions(runNow, wallNow, 4, false, false); !resume {
		t.Fatal("resume-at did not fire on a wall clock stepped past it")
	}
	// Rearm with both clocks back at base, then step the wall clock back
	// behind the instant while the run clock runs past it: not due yet.
	wallNow, runNow = base, base
	setLive(t, r, "resume-at", base.Add(time.Hour).Format(time.RFC3339))
	wallNow = base.Add(30 * time.Minute)
	runNow = base.Add(2 * time.Hour)
	if resume, _ := r.settings.timedActions(runNow, wallNow, 4, false, false); resume {
		t.Fatal("resume-at fired on the run clock while the wall clock was still behind it")
	}
	// Intake judges futurity on the wall clock too: with the wall two
	// hours ahead of the run clock, an instant the run clock still calls
	// future is wall-past and refused; with the wall behind, an instant
	// the run clock calls past is wall-future and accepted.
	wallNow = base.Add(2 * time.Hour)
	runNow = base
	if err := r.settingControl(ControlCommand{Action: "resume-at", Value: base.Add(time.Hour).Format(time.RFC3339)}); err == nil {
		t.Fatal("resume-at accepted an instant the wall clock has already passed")
	}
	wallNow = base
	runNow = base.Add(2 * time.Hour)
	setLive(t, r, "resume-at", base.Add(time.Hour).Format(time.RFC3339))
}

func TestLiveAdaptivePoliciesUseRecordedTreeChanges(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.Paths, cfg.NoSandbox = []string{"main.go"}, true
	r := settingsRunner(t, cfg, NewBus())
	setLive(t, r, "skip-unchanged-paths", "on")
	setLive(t, r, "reduce-frequency", "on")
	setLive(t, r, "adaptive-priority", "on")
	ctx := t.Context()
	if res := r.runReview(ctx, "a-review", 1, 0, nil); res.Status != StatusOK {
		t.Fatalf("first review = %+v", res)
	}
	if res := r.runReview(ctx, "a-review", 1, 0, nil); res.Status != StatusOK {
		t.Fatalf("same-loop review = %+v", res)
	}
	if err := os.WriteFile(filepath.Join(dir, "other.txt"), []byte("unrelated"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := r.runReview(ctx, "a-review", 2, 0, nil); res.Status != StatusSkipped ||
		!strings.Contains(res.Detail, "relevant paths") {
		t.Fatalf("unrelated edit = %+v", res)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := r.runReview(ctx, "a-review", 3, 0, nil); res.Status != StatusOK {
		t.Fatalf("relevant edit = %+v", res)
	}
	setLive(t, r, "skip-unchanged-paths", "off")
	if res := r.runReview(ctx, "a-review", 4, 0, nil); res.Status != StatusSkipped ||
		!strings.Contains(res.Detail, "every other loop") {
		t.Fatalf("frequency skip = %+v", res)
	}
	if res := r.runReview(ctx, "a-review", 5, 0, nil); res.Status != StatusOK {
		t.Fatalf("frequency recheck = %+v", res)
	}
	order := []string{"a-review", "b-review"}
	r.prioritizeReviews(order)
	if !slices.Equal(order, []string{"b-review", "a-review"}) {
		t.Fatalf("priority order = %v", order)
	}
}

// A skip the agent reports is a no-change result: forgetting it launched the
// same agent on the same tree in every loop.
func TestLivePoliciesRememberAReportedSkip(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "echo 'RESULT: skipped (no charts)'")
	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.NoSandbox = true
	r := settingsRunner(t, cfg, NewBus())
	setLive(t, r, "reduce-frequency", "on")
	for i, want := range []string{"no charts", "every other loop", "no charts"} {
		if res := r.runReview(t.Context(), "a-review", i+1, noLane, nil); res.Status != StatusSkipped || !strings.Contains(res.Detail, want) {
			t.Fatalf("loop %d = %+v, want a skip saying %q", i+1, res, want)
		}
	}
}

func TestLiveUnchangedLoopStopSequentialAndParallel(t *testing.T) {
	for _, jobs := range []int{1, 2} {
		t.Run(map[int]string{1: "sequential", 2: "parallel"}[jobs], func(t *testing.T) {
			dir := testRepo(t)
			set, _ := promptSet(t, "a-review", "b-review")
			bin := fakeAgent(t, t.TempDir(), "claude", "true")
			cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
			cfg.Jobs, cfg.MaxLoops, cfg.NoSandbox = jobs, 5, true
			r := settingsRunner(t, cfg, NewBus())
			setLive(t, r, "stop-unchanged-loops", "2")
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			r.Run(ctx)
			if r.Loops() != 2 || r.Stats().Counts().OK != 4 {
				t.Fatalf("loops = %d, results = %+v", r.Loops(), r.Stats().Counts())
			}
		})
	}
}

func TestLiveTokenCapReadsChangesDuringAnAttempt(t *testing.T) {
	r := &Runner{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cap := r.liveReviewCap(cancel)
	cap.reading(20)
	if ctx.Err() != nil {
		t.Fatal("cap fired before it had a limit")
	}
	setLive(t, r, "token-budget", "20")
	cap.reading(20)
	if ctx.Err() == nil {
		t.Fatal("new limit did not stop the launch")
	}
}

func TestLiveRetriesCanBeReducedDuringBackoff(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "exit 3")
	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.Retries, cfg.NoSandbox = 2, true
	bus := NewBus()
	r := settingsRunner(t, cfg, bus)
	waits := 0
	bus.SetSleep(func(context.Context, time.Duration) bool {
		waits++
		setLive(t, r, "retries", "0")
		return true
	})
	r.Run(t.Context())
	if waits != 1 || r.Stats().Counts().Fail != 1 {
		t.Fatalf("waits = %d, results = %+v", waits, r.Stats().Counts())
	}
}

func TestLiveTimeoutAppliesToTheNextLaunch(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "sleep 30")
	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.NoSandbox = true
	r := settingsRunner(t, cfg, NewBus())
	setLive(t, r, "timeout", "50ms")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r.Run(ctx)
	if got := r.Stats().Counts().Timeout; got != 1 {
		t.Fatalf("timeouts = %d, want 1", got)
	}
}

func TestLiveResetRestoresLaunchSettingsAndKeepsConsumption(t *testing.T) {
	bus := NewBus()
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	bus.SetClock(func() time.Time { return now })
	r := &Runner{bus: bus, wallClock: func() time.Time { return now }, cfg: Config{Jobs: 4, Timeout: time.Minute, TokenBudget: 100}, st: NewStats(now, nil)}
	launch := r.liveLimits()
	for action, value := range map[string]string{
		"timeout": "30s", "cost-budget": "1", "token-budget": "40", "jobs-for": "2@1h",
		"resume-at": now.Add(time.Minute).Format(time.RFC3339), "adaptive-priority": "on",
		"reduce-frequency": "on", "skip-unchanged-paths": "on", "memory-pressure": "on",
		"stop-unchanged-loops": "2",
	} {
		setLive(t, r, action, value)
	}
	r.settings.baseJobs, r.settings.lastJobs = 6, 2
	r.settings.unchanged = 1
	r.settings.reviews = map[policyKey]policyResult{{review: "a-review"}: {tree: "known"}}
	r.st.addTokens(27, 0)
	r.recordBilling("claude", billingReport{USD: new(int64(250_000_000))})
	r.recordBilling("", billingReport{})

	r.resetSettings()
	if limits := r.liveLimits(); limits != launch {
		t.Fatalf("reset limits = %+v, want %+v", limits, launch)
	}
	if r.st.Tokens() != 27 || r.settings.cost != 250_000_000 ||
		r.settings.costReports != 1 || r.settings.missingCosts != 1 {
		t.Fatal("reset discarded measured usage")
	}
	s := &r.settings
	if s.adaptive || s.frequency || s.skipPaths || s.memory || s.stopUnchanged != 0 || s.unchanged != 0 || len(s.reviews) != 0 {
		t.Fatal("reset retained adaptive policies")
	}
	if resume, next := s.timedActions(now.Add(time.Minute), now.Add(time.Minute), 2, false, false); resume || next != 4 {
		t.Fatalf("reset left scheduled actions: resume=%v, next jobs=%d", resume, next)
	}
}
