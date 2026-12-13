// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

func applySetting(t *testing.T, r *Runner, action, value string) {
	t.Helper()
	if err := r.Control(ControlCommand{Action: action, Value: value}); err != nil {
		t.Fatalf("%s %q: %v", action, value, err)
	}
}

// TestLiveTimedResumeWhileRunPaused drives the scheduled resume on the
// simulated clocks: resume-at at base+500ms, the tick armed on the bus
// timer, and the clocks stepped past the instant. Both the run clock and
// the wall clock read the same simulated instant here; the wall-step test
// in settings_test.go pulls them apart. The tick cadence still follows
// the bus timer, which is what keeps this off real sleeps: the old form
// slept a real 500ms of wall time inside Run, so a loaded host either
// timed out at 5s or passed on a resume granted before the step. The
// review can only run after the simulated instant passes, and the
// not-yet-resumed state is asserted before the step.
func TestLiveTimedResumeWhileRunPaused(t *testing.T) {
	base := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	now := base
	bus := NewBus()
	bus.SetClock(func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	})
	advance := func(d time.Duration) {
		nowMu.Lock()
		now = now.Add(d)
		nowMu.Unlock()
	}
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "true")
	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.NoSandbox = true
	var r *Runner
	cfg.OnProgress = func() { r.ControlHandoff(false) }
	r = settingsRunner(t, cfg, bus)
	r.wallClock = func() time.Time { return nowTime(&nowMu, &now) }
	applySetting(t, r, "pause", "")
	applySetting(t, r, "resume-at", base.Add(500*time.Millisecond).Format(time.RFC3339Nano))

	// Before the scheduled instant the pause must still hold: no review
	// has started, and the tick's expiry check says no resume yet.
	r.settingTick(r.workerJobs())
	if got := r.Stats().Counts().OK; got != 0 {
		t.Fatalf("paused run completed %d reviews before the scheduled resume", got)
	}
	if resume, _ := r.settings.timedActions(nowTime(&nowMu, &now), nowTime(&nowMu, &now), r.workerJobs(), false, false); resume {
		t.Fatal("timedActions resumed before the scheduled instant")
	}

	// Step past the instant and tick: timedActions must resume, and the
	// run that was paused completes its one review.
	advance(600 * time.Millisecond)
	r.settingTick(r.workerJobs())
	if resume, _ := r.settings.timedActions(nowTime(&nowMu, &now), nowTime(&nowMu, &now), r.workerJobs(), false, false); resume {
		t.Fatal("scheduled resume fired twice: resume-at was not cleared")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r.Run(ctx)
	if got := r.Stats().Counts().OK; got != 1 {
		t.Fatalf("paused run completed %d reviews after scheduled resume", got)
	}
}

func nowTime(mu *sync.Mutex, now *time.Time) time.Time {
	mu.Lock()
	defer mu.Unlock()
	return *now
}

func TestLiveTemporaryJobsRestoreWhilePaused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{cfg: Config{Jobs: 4}, st: NewStats(time.Now(), nil)}
		applySetting(t, r, "pause", "")
		applySetting(t, r, "jobs-for", "2@1s")
		stop := r.startSettingTicks(t.Context())
		defer stop()
		synctest.Wait()
		if got := r.workerJobs(); got != 2 {
			t.Fatalf("temporary jobs = %d, want 2", got)
		}
		_, _, handoff := r.ControlHandoff(false)
		if h := handoff.Settings; h.LastJobs != 2 || h.BaseJobs != 4 {
			t.Fatalf("handoff lost temporary jobs restoration: %+v", h)
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if got := r.workerJobs(); got != 4 {
			t.Fatalf("restored jobs = %d, want 4", got)
		}
	})
}

func TestLiveRuntimeReschedulesWaiters(t *testing.T) {
	for _, name := range []string{"coordinator", "pool"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &Runner{
					cfg:     Config{Agents: []agent.Spec{{Tool: "claude"}}, Reviews: []string{"a"}, Runtime: time.Second},
					st:      NewStats(time.Now(), nil),
					bus:     NewBus(),
					roll:    newRolling(),
					workers: liveWorkers{wake: make(chan struct{})},
				}
				if err := r.Control(ControlCommand{Action: "agent-pause", Target: "claude"}); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				done := make(chan error, 1)
				go func() {
					if name == "coordinator" {
						r.coordinateLanes(ctx)
						done <- ctx.Err()
						return
					}
					_, err := r.acquireAgent(ctx, "commit", nil, "", false)
					done <- err
				}()
				synctest.Wait()
				applySetting(t, r, "time-budget", "4s")
				time.Sleep(2 * time.Second)
				select {
				case err := <-done:
					t.Fatalf("wait ended at the superseded runtime limit: %v", err)
				default:
				}
				applySetting(t, r, "time-budget", "2500ms")
				time.Sleep(600 * time.Millisecond)
				select {
				case err := <-done:
					if name == "pool" && !errors.Is(err, errPoolStopped) || name == "coordinator" && err != nil {
						t.Fatalf("wait ended with %v", err)
					}
				default:
					t.Fatal("shortened runtime did not wake the waiter")
				}
			})
		})
	}
}

func TestLiveUsageWakesPoolWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{
			cfg: Config{Agents: []agent.Spec{{Tool: "claude"}}},
			st:  NewStats(time.Now(), nil),
		}
		applySetting(t, r, "token-budget", "10")
		if err := r.Control(ControlCommand{Action: "agent-pause", Target: "claude"}); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := r.acquireAgent(ctx, "commit", nil, "", false)
			done <- err
		}()
		synctest.Wait()
		r.st.addTokens(10, 0)
		r.progress()
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, errPoolStopped) {
				t.Fatal(err)
			}
		default:
			t.Fatal("token spend did not wake the agent pool")
		}
	})
}

func TestLiveAdaptiveOrderKeepsWeightsAndResume(t *testing.T) {
	set, _ := promptSet(t, "a-review", "b-review")
	r := &Runner{cfg: Config{Set: set, Reviews: []string{"a-review", "b-review"}}, seed: 9}
	if err := r.Control(ControlCommand{Action: "review-weight", Target: "a-review", Value: "3"}); err != nil {
		t.Fatal(err)
	}
	applySetting(t, r, "adaptive-priority", "on")
	r.settings.reviews = map[policyKey]policyResult{{review: "b-review"}: {tree: "changed", changed: true}}
	if got := r.order(1); !slices.Equal(got, []string{"b-review", "a-review", "a-review", "a-review"}) {
		t.Fatalf("fresh weighted order = %v", got)
	}
	r.resume = []string{"a-review", "b-review", "a-review"}
	if got := r.order(2); !slices.Equal(got, []string{"a-review", "b-review", "a-review"}) {
		t.Fatalf("resume order = %v", got)
	}
}
