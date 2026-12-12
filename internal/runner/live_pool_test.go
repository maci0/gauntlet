// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

func poolCommand(t *testing.T, r *Runner, action, target, value string) {
	t.Helper()
	if err := r.agentControl(ControlCommand{Action: action, Target: target, Value: value}); err != nil {
		t.Fatalf("%s %s: %v", action, target, err)
	}
}

func TestLivePoolRoutesAndStableRows(t *testing.T) {
	set, _ := promptSet(t, "a-review")
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}}
	r := &Runner{cfg: Config{Agents: agents, Set: set}, seed: 42}

	expect := func(route, want string) {
		t.Helper()
		lease, err := r.acquireAgent(t.Context(), route, nil, "", false)
		if err != nil || lease.id != want {
			t.Fatalf("%s selected %q, want %q: %v", route, lease.id, want, err)
		}
		r.releaseAgent(&lease, procResult{}, 0, false)
	}
	for range 3 {
		expect("a-review", r.pickAgent("a-review", nil).Tool)
	}
	poolCommand(t, r, "agent-prefer", "a-review", "gemini,codex")
	expect("a-review", "gemini")
	poolCommand(t, r, "agent-pin", "a-review", "claude,codex")
	poolCommand(t, r, "agent-fallback", "a-review", "codex,gemini")
	poolCommand(t, r, "agent-pin", "commit", "gemini")
	poolCommand(t, r, "agent-pin", "conflict", "codex")
	poolCommand(t, r, "agent-model", "claude", "opus")
	poolCommand(t, r, "agent-effort", "claude", "high")
	expect("a-review", "claude")
	expect("commit", "gemini")
	expect("conflict", "codex")
	rows := r.agentRows()
	if rows[0].ID != "claude" || rows[0].Label != "claude:opus@high" || rows[0].Busy != 0 {
		t.Fatalf("edited row = %+v", rows[0])
	}
	poolCommand(t, r, "agent-drain", "claude", "")
	expect("a-review", "codex")
	poolCommand(t, r, "agent-exclude", "a-review", "codex")
	expect("a-review", "gemini")
	poolCommand(t, r, "agent-remove", "gemini", "")
	if _, err := r.acquireAgent(t.Context(), "a-review", nil, "", false); err == nil || !strings.Contains(err.Error(), "draining") {
		t.Fatalf("unavailable route reason = %v", err)
	}
	poolCommand(t, r, "agent-enable", "claude", "")
	expect("a-review", "claude")
	poolCommand(t, r, "agent-weight", "claude", "0")
	if _, err := r.acquireAgent(t.Context(), "a-review", nil, "", false); err == nil {
		t.Fatal("zero weight row selected")
	}
	if !reflect.DeepEqual(agents, []agent.Spec{{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}}) {
		t.Fatal("agent controls mutated startup config")
	}
}

func TestLivePoolWaitsForCapacityAndWakesOnRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}}
		poolCommand(t, r, "agent-limit", "claude", "1")
		lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if _, err := r.acquireAgent(ctx, "conflict", nil, "", false); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("saturated acquire = %v", err)
		}
		got := make(chan error, 1)
		go func() {
			next, err := r.acquireAgent(t.Context(), "conflict", nil, "", false)
			r.releaseAgent(&next, procResult{}, 0, false)
			got <- err
		}()
		synctest.Wait()
		r.releaseAgent(&lease, procResult{}, 10, false)
		select {
		case err := <-got:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("release did not wake the blocked acquisition")
		}
		row := r.agentRows()[0]
		if row.Busy != 0 || row.OK != 2 || !strings.Contains(row.Detail, "10 tokens") {
			t.Fatalf("released row = %+v", row)
		}
	})
}

func TestLivePoolPauseCooldownAndFailureThreshold(t *testing.T) {
	now := time.Unix(100, 0)
	bus := NewBus()
	bus.Now = func() time.Time { return now }
	bus.After = func(d time.Duration) <-chan time.Time {
		now = now.Add(d)
		timer := make(chan time.Time, 1)
		timer <- now
		return timer
	}
	r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}, bus: bus}
	poolCommand(t, r, "agent-pause", "claude", "5s")
	poolCommand(t, r, "agent-failure-threshold", "claude", "2")
	lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
	if err != nil || !now.Equal(time.Unix(105, 0)) {
		t.Fatalf("timed pause ended at %v: %v", now, err)
	}
	failure := procResult{Note: "HTTP 429: too many requests", ExitCode: 1}
	r.releaseAgent(&lease, failure, 10, false)
	if row := r.agentRows()[0]; row.State != "cooldown" || row.Failed != 1 {
		t.Fatalf("failed row = %+v", row)
	}
	poolCommand(t, r, "agent-retry", "claude", "")
	lease, err = r.acquireAgent(t.Context(), "commit", nil, "", false)
	if err != nil || !now.Equal(time.Unix(105, 0)) {
		t.Fatalf("manual retry still waited for cooldown, clock now %v: %v", now, err)
	}
	r.releaseAgent(&lease, failure, 10, false)
	if row := r.agentRows()[0]; row.State != "failure threshold" || row.Failed != 2 {
		t.Fatalf("threshold row = %+v", row)
	}
	poolCommand(t, r, "agent-resume", "claude", "")
	poolCommand(t, r, "agent-budget", "claude", "20")
	if row := r.agentRows()[0]; row.State != "budget exhausted" || !strings.Contains(row.Detail, "20/20 tokens") {
		t.Fatalf("budget row = %+v", row)
	}
}

func TestLivePoolAddUsesInstalledAgentAndValidatesOverrides(t *testing.T) {
	bin := fakeAgent(t, t.TempDir(), "codex", "exit 0")
	r := &Runner{cfg: Config{Bin: map[string]string{
		"codex": bin, "claude": bin + ".missing", "clanker": bin,
	}}}
	for _, c := range []ControlCommand{
		{Action: "agent-add", Value: "/bin/sh"},
		{Action: "agent-add", Value: "mixed"},
		{Action: "agent-add", Value: "claude"},
		{Action: "agent-add", Value: "clanker"},
	} {
		if err := r.agentControl(c); err == nil {
			t.Errorf("accepted %q", c.Value)
		}
	}
	poolCommand(t, r, "agent-add", "", "codex")
	for _, c := range []ControlCommand{
		{Action: "agent-model", Target: "codex", Value: "--config"},
		{Action: "agent-effort", Target: "codex", Value: "high;sh"},
		{Action: "agent-retry", Target: "codex", Value: "6"},
	} {
		if err := r.agentControl(c); err == nil {
			t.Errorf("accepted %s=%q", c.Action, c.Value)
		}
	}
	lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
	if err != nil || lease.bin != bin || lease.spec.Label() != "codex" {
		t.Fatalf("acquire = %+v, %v", lease, err)
	}
	r.releaseAgent(&lease, procResult{}, 0, false)
}

func TestLivePoolReviewRetriesThroughTheConfiguredFallback(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "echo 'Error: invalid api key'; exit 1")
	backup := fakeAgent(t, t.TempDir(), "codex", "echo 'RESULT: no-changes'")
	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Retries = 0
	cfg.Bin["codex"] = backup
	r, err := New(t.Context(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	poolCommand(t, r, "agent-add", "", "codex")
	poolCommand(t, r, "agent-pin", "a-review", "claude")
	poolCommand(t, r, "agent-fallback", "a-review", "codex")
	r.Run(t.Context())
	results := r.Stats().Results()
	if len(results) != 1 || results[0].Agent.Tool != "codex" || results[0].Status != StatusOK {
		t.Fatalf("review results = %+v", results)
	}
	rows := r.agentRows()
	if len(rows) != 2 || rows[0].Failed != 1 || rows[1].OK != 1 {
		t.Fatalf("agent rows after fallback = %+v", rows)
	}
}

func TestLivePoolBudgetReroutesLaterReviews(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo '{"usage":{"output_tokens":900}}'`)
	backup := fakeAgent(t, t.TempDir(), "codex", "echo 'RESULT: changed=0'")
	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Stream, cfg.Retries, cfg.NoSandbox = true, 0, true
	cfg.Bin["codex"] = backup
	r, err := New(t.Context(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	poolCommand(t, r, "agent-add", "", "codex")
	poolCommand(t, r, "agent-budget", "claude", "800")
	for _, review := range cfg.Reviews {
		poolCommand(t, r, "agent-prefer", review, "claude")
	}
	r.Run(t.Context())
	rows := r.agentRows()
	if len(rows) != 2 || rows[0].State != "budget exhausted" || rows[0].Failed != 1 || rows[1].OK != 1 {
		t.Fatalf("agent rows after budget = %+v", rows)
	}
}

func TestLivePoolGracefulStopWakesAPausedRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}}
		poolCommand(t, r, "agent-pause", "claude", "")
		got := make(chan error, 1)
		go func() {
			_, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
			got <- err
		}()
		synctest.Wait()
		r.RequestFinish()
		select {
		case err := <-got:
			if !errors.Is(err, errPoolStopped) {
				t.Fatalf("acquire after graceful finish = %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("graceful finish did not wake the agent pool")
		}
	})
}
