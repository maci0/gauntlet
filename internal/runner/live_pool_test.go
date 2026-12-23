// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"net/http"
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
	bus.SetClock(func() time.Time { return now })
	bus.SetAfter(func(d time.Duration) (<-chan time.Time, func()) {
		now = now.Add(d)
		timer := make(chan time.Time, 1)
		timer <- now
		return timer, nil
	})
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

func TestSoftStopRefusesNewLeases(t *testing.T) {
	r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "test"}}}, st: &Stats{}}
	r.RequestStop()
	for _, only := range []string{"", "test"} {
		if _, err := r.acquireAgent(t.Context(), "a-review", nil, only, true); !errors.Is(err, errPoolStopped) {
			t.Fatalf("lease for %q after stop = %v", only, err)
		}
	}
	// The commit step of a review already done still gets its helper.
	lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	r.releaseAgent(&lease, procResult{}, 0, false)
}

func TestLivePoolShutdownWakesCapacityWaits(t *testing.T) {
	for _, tc := range []struct {
		name string
		stop func(*Runner)
	}{
		{"stop", (*Runner).RequestStop},
		{"finish", (*Runner).RequestFinish},
		{"token budget", func(r *Runner) {
			r.st.addTokens(1, 0)
			r.progress()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}, TokenBudget: 1}, st: &Stats{}}
				poolCommand(t, r, "agent-limit", "claude", "1")
				lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
				if err != nil {
					t.Fatal(err)
				}
				defer r.releaseAgent(&lease, procResult{}, 0, false)
				got := make(chan error, 1)
				go func() {
					_, err := r.acquireAgent(t.Context(), "conflict", nil, "", false)
					got <- err
				}()
				synctest.Wait()
				tc.stop(r)
				select {
				case err := <-got:
					if !errors.Is(err, errPoolStopped) {
						t.Fatalf("acquire after shutdown = %v", err)
					}
				case <-time.After(time.Second):
					t.Fatal("shutdown did not wake the agent pool")
				}
			})
		})
	}
}

func TestLivePoolResetRestoresStartupPolicyAndKeepsUsage(t *testing.T) {
	claude := agent.Spec{Tool: "claude", Model: "opus", Effort: "high"}
	codex := agent.Spec{Tool: "codex"}
	bin := fakeAgent(t, t.TempDir(), "gemini", "exit 0")
	r := &Runner{cfg: Config{
		Agents: []agent.Spec{claude, claude, codex},
		Bin:    map[string]string{"gemini": bin},
	}}
	id := claude.Label()
	poolCommand(t, r, "agent-weight", id, "7")
	poolCommand(t, r, "agent-limit", id, "2")
	poolCommand(t, r, "agent-model", id, "sonnet")
	poolCommand(t, r, "agent-effort", id, "low")
	poolCommand(t, r, "agent-pin", "commit", id)
	lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
	if err != nil {
		t.Fatal(err)
	}
	poolCommand(t, r, "agent-pause", id, "5m")
	poolCommand(t, r, "agent-budget", id, "10")
	poolCommand(t, r, "agent-failure-threshold", id, "2")
	poolCommand(t, r, "agent-remove", "codex", "")
	poolCommand(t, r, "agent-add", "", "gemini")
	poolCommand(t, r, "agent-pin", "conflict", "gemini")
	added, err := r.acquireAgent(t.Context(), "conflict", nil, "", false)
	if err != nil {
		t.Fatal(err)
	}

	r.resetAgentPool()
	r.resetAgentPool()
	rows := r.agentRows()
	if len(rows) != 3 || rows[0].Label != id || rows[0].Weight != 2 || rows[0].Limit != 0 ||
		rows[0].Busy != 1 || rows[0].State != poolEnabled || rows[0].Detail != "n/a tokens" ||
		rows[1].ID != "codex" || rows[1].State != poolEnabled ||
		rows[2].ID != "gemini" || rows[2].State != "removed" || rows[2].Busy != 1 {
		t.Fatalf("reset rows = %+v", rows)
	}
	if lease.spec.Model != "sonnet" || lease.spec.Effort != "low" {
		t.Fatalf("reset changed the active lease: %+v", lease)
	}
	next, err := r.acquireAgent(t.Context(), "commit", map[string]bool{id: true}, "", false)
	if err != nil || next.id != "codex" {
		t.Fatalf("reset route selected %q: %v", next.id, err)
	}
	r.releaseAgent(&next, procResult{}, 0, false)
	r.releaseAgent(&lease, procResult{}, 11, false)
	r.releaseAgent(&added, procResult{ExitCode: 1}, 12, false)
	r.resetAgentPool()
	rows = r.agentRows()
	if len(rows) != 2 || rows[0].Busy != 0 || rows[0].OK != 1 || rows[0].Detail != "11 tokens" {
		t.Fatalf("settled rows = %+v", rows)
	}
	poolCommand(t, r, "agent-add", "", "gemini")
	if row := r.agentRows()[2]; row.Busy != 0 || row.Failed != 1 || row.Detail != "12 tokens" {
		t.Fatalf("re-added row = %+v", row)
	}
}

func TestLivePoolFallbackSkipsDisabledAndDrainedAgents(t *testing.T) {
	r := &Runner{cfg: Config{Agents: []agent.Spec{
		{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}, {Tool: "qwen"},
	}}}
	poolCommand(t, r, "agent-pin", "conflict", "claude")
	poolCommand(t, r, "agent-fallback", "conflict", "codex,gemini,qwen")
	poolCommand(t, r, "agent-disable", "codex", "")
	poolCommand(t, r, "agent-drain", "gemini", "")
	exclude := map[string]bool{"claude": true}
	lease, err := r.acquireAgent(t.Context(), "conflict", exclude, "", false)
	if err != nil || lease.id != "qwen" {
		t.Fatalf("fallback selected %q: %v", lease.id, err)
	}
	r.releaseAgent(&lease, procResult{}, 0, false)
	exclude["qwen"] = true
	if _, err := r.acquireAgent(t.Context(), "conflict", exclude, "", false); err == nil {
		t.Fatal("fallback accepted a disabled or drained row")
	}
}

func TestLivePoolResetWakesPausedRoute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}}
		poolCommand(t, r, "agent-pause", "claude", "")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		got := make(chan error, 1)
		go func() {
			lease, err := r.acquireAgent(ctx, "commit", nil, "", false)
			r.releaseAgent(&lease, procResult{}, 0, false)
			got <- err
		}()
		synctest.Wait()
		r.resetAgentPool()
		if err := <-got; err != nil {
			t.Fatalf("reset did not wake the paused route: %v", err)
		}
	})
}

func TestLivePoolRuntimeEndsCleanupWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{
			cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}, Runtime: time.Second},
			st:  &Stats{Start: time.Now()},
		}
		poolCommand(t, r, "agent-pause", "claude", "")
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		if _, err := r.acquireAgent(ctx, "commit", nil, "", false); !errors.Is(err, errPoolStopped) {
			t.Fatalf("cleanup waiting past runtime: %v", err)
		}
	})
}

func TestLivePoolProviderRetryAfter(t *testing.T) {
	for _, tc := range []struct {
		name string
		pr   procResult
		want time.Duration
	}{
		{"header seconds", procResult{Note: "HTTP 429, Retry-After: 1200"}, 20 * time.Minute},
		{"long duration", procResult{Note: "429 Too Many Requests, retry after 20m"}, 20 * time.Minute},
		{"text duration", procResult{Note: "429 Too Many Requests, retry after 1m30s"}, 90 * time.Second},
		{"structured delay", procResult{StreamErr: errors.New(`429: {"retryDelay":"1.5s"}`)}, 1500 * time.Millisecond},
		{"spaced unit", procResult{Err: errors.New("retry in 250 milliseconds")}, 250 * time.Millisecond},
		{"spaced abbreviation", procResult{Note: "retry after 250 ms"}, 250 * time.Millisecond},
		{"clamped", procResult{Note: "Retry-After: 48h"}, maxProviderCooldown},
		{"overflowing seconds", procResult{Note: "Retry-After: 999999999999999999999"}, maxProviderCooldown},
		{"overflowing duration", procResult{Note: "Retry-After: 999999999999999999999h"}, maxProviderCooldown},
		{"HTTP date", procResult{}, 20 * time.Minute},
		{"immediate", procResult{Note: "HTTP 429, Retry-After: 0"}, 0},
		{"missing", procResult{Note: "HTTP 429"}, -1},
		{"malformed", procResult{Note: "HTTP 429, retry after 20unknown"}, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}}
				ctx := t.Context()
				lease, err := r.acquireAgent(ctx, "commit", nil, "", false)
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now()
				pr := tc.pr
				pr.ExitCode = 1
				if tc.name == "HTTP date" {
					pr.Note = "HTTP 429, Retry-After: " + now.Add(tc.want).UTC().Format(http.TimeFormat)
				}
				r.releaseAgent(&lease, pr, 0, false)
				want := tc.want
				if want < 0 {
					want = r.backoff("commit", 0)
				}
				next, err := r.acquireAgent(ctx, "commit", nil, "", false)
				if err != nil || time.Since(now) != want {
					t.Fatalf("acquire after %v, want %v: %v", time.Since(now), want, err)
				}
				r.releaseAgent(&next, procResult{}, 0, false)
			})
		})
	}
}

// An HTTP-date Retry-After names a wall instant: with the wall clock
// stepped 30m ahead of the run clock, a retry time 10m past the wall
// reading is a 10m remainder, stored 10m out on the run clock the
// cooldown is judged on. Measured against the run clock the remainder
// would read 40m and retry half an hour past the provider's instant.
func TestLivePoolRetryAfterDateMeasuredOnWallClock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
		bus := NewBus()
		bus.SetClock(func() time.Time { return base })
		r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}, bus: bus,
			wallClock: func() time.Time { return base.Add(30 * time.Minute) }}
		lease, err := r.acquireAgent(t.Context(), "commit", nil, "", false)
		if err != nil {
			t.Fatal(err)
		}
		pr := procResult{ExitCode: 1, Note: "HTTP 429, Retry-After: " +
			base.Add(40*time.Minute).UTC().Format(http.TimeFormat)}
		r.releaseAgent(&lease, pr, 0, false)
		p := r.lockPool()
		got := p.agents["claude"].cooldown
		p.mu.Unlock()
		if want := base.Add(10 * time.Minute); !got.Equal(want) {
			t.Fatalf("cooldown = %v, want %v (10m past the stepped wall reading, on the run clock)", got, want)
		}
	})
}

func TestLivePoolDisabledReviewWaitsForOperator(t *testing.T) {
	for _, stop := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			set, _ := promptSet(t, "a-review")
			bus := NewBus()
			defer bus.Close()
			events := bus.Subscribe(4)
			r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}, Set: set}, bus: bus}
			poolCommand(t, r, "agent-disable", "claude", "")
			got := make(chan error, 1)
			go func() {
				lease, err := r.acquireAgent(t.Context(), "a-review", nil, "", true)
				r.releaseAgent(&lease, procResult{}, 0, false)
				got <- err
			}()
			synctest.Wait()
			select {
			case err := <-got:
				t.Fatalf("disabled pool did not wait: %v", err)
			default:
			}
			select {
			case ev := <-events:
				if ev.Kind != EvLog || ev.Review != "a-review" || !strings.Contains(ev.Text, "claude (disabled)") {
					t.Fatalf("waiting event = %+v", ev)
				}
			default:
				t.Fatal("missing waiting event")
			}
			if stop {
				r.RequestFinish()
			} else {
				poolCommand(t, r, "agent-enable", "claude", "")
			}
			select {
			case err := <-got:
				if (stop && !errors.Is(err, errPoolStopped)) || (!stop && err != nil) {
					t.Fatalf("acquire with stop=%v: %v", stop, err)
				}
			case <-time.After(time.Second):
				t.Fatal("operator action did not wake the waiting review")
			}
		})
	}
}

func TestLivePoolRetryAndRouteExhaustionFailWithoutWaiting(t *testing.T) {
	set, _ := promptSet(t, "a-review")
	r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}, Set: set}}
	poolCommand(t, r, "agent-disable", "claude", "")
	poolCommand(t, r, "agent-disable", "codex", "")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	for _, tc := range []struct {
		exclude map[string]bool
		only    string
	}{
		{only: "claude"},
		{exclude: map[string]bool{"claude": true}},
	} {
		if _, err := r.acquireAgent(ctx, "a-review", tc.exclude, tc.only, true); err == nil ||
			!strings.Contains(err.Error(), "disabled") {
			t.Fatalf("retry exhaustion returned %v", err)
		}
	}
	poolCommand(t, r, "agent-exclude", "a-review", "claude,codex")
	if _, err := r.acquireAgent(ctx, "a-review", nil, "", true); err == nil ||
		!strings.Contains(err.Error(), "route has no remaining candidates") {
		t.Fatalf("route exhaustion returned %v", err)
	}
}

func TestProviderRetryAfterHTTPDates(t *testing.T) {
	now := time.Date(2026, time.December, 2, 10, 0, 0, 0, time.FixedZone("GMT", 0))
	for _, tc := range []struct {
		layout string
		offset time.Duration
		want   time.Duration
	}{
		{http.TimeFormat, 20 * time.Minute, 20 * time.Minute},
		{time.RFC850, 45 * time.Minute, 45 * time.Minute},
		{time.ANSIC, 2 * time.Hour, 2 * time.Hour},
		{http.TimeFormat, -time.Minute, 0},
		{http.TimeFormat, 48 * time.Hour, maxProviderCooldown},
	} {
		answer := `HTTP 429, "Retry-After": "` + now.Add(tc.offset).Format(tc.layout) + `", retry later`
		if delay, ok := explicitRetryDelay(answer, now); !ok || delay != tc.want {
			t.Errorf("%q returned (%v, %v), want %v", answer, delay, ok, tc.want)
		}
	}
	if delay, ok := explicitRetryDelay("Retry-After: Wed, 32 Dec 2026 10:00:00 GMT", now); ok {
		t.Errorf("invalid date returned %v", delay)
	}
}

func TestLivePoolGlobalPauseHoldsCapacityWait(t *testing.T) {
	for _, action := range []string{"resume", "finish"} {
		t.Run(action, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &Runner{cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}}}
				poolCommand(t, r, "agent-limit", "claude", "1")
				lease, err := r.acquireAgent(t.Context(), "a-review", nil, "", true)
				if err != nil {
					t.Fatal(err)
				}
				got := make(chan error, 1)
				go func() {
					lease, err := r.acquireAgent(t.Context(), "b-review", nil, "", true)
					r.releaseAgent(&lease, procResult{}, 0, false)
					got <- err
				}()
				synctest.Wait()
				if err := r.Control(ControlCommand{Action: "pause"}); err != nil {
					t.Fatal(err)
				}
				r.releaseAgent(&lease, procResult{}, 0, false)
				synctest.Wait()
				select {
				case err := <-got:
					t.Fatalf("review left the capacity wait while globally paused: %v", err)
				default:
				}
				if action == "resume" {
					if err := r.Control(ControlCommand{Action: "resume"}); err != nil {
						t.Fatal(err)
					}
				} else {
					r.RequestFinish()
				}
				select {
				case err := <-got:
					if action == "resume" && err != nil || action == "finish" && !errors.Is(err, errPoolStopped) {
						t.Fatalf("acquire after %s returned %v", action, err)
					}
				case <-time.After(time.Second):
					t.Fatalf("%s did not wake the waiting review", action)
				}
			})
		})
	}
}
