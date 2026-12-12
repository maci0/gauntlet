// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// waitControl waits out a pause: it reports whether dispatch may proceed
// (not paused, not stopped). Test-only helper: production dispatch waits
// inline in takeControlled and waitOpenSequential.
func (r *Runner) waitControl(ctx context.Context) bool {
	for !r.dispatchStopped(ctx) {
		r.pendingMu.Lock()
		paused := r.live.paused
		wake := r.controlWakeLocked()
		r.pendingMu.Unlock()
		if !paused {
			return true
		}
		r.waitSchedule(ctx, wake, time.Time{})
	}
	return false
}

func TestWaitControlUnblocksPausedDispatch(t *testing.T) {
	for _, action := range []string{"resume", "cancel", "stop", "finish"} {
		t.Run(action, func(t *testing.T) {
			cfg := seedConfig(t, []string{"pause-review"}, []agent.Spec{{Tool: "claude"}}, 1)
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				r, err := New(ctx, cfg, NewBus())
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Control(ControlCommand{Action: "pause"}); err != nil {
					t.Fatal(err)
				}

				result := make(chan bool, 1)
				go func() { result <- r.waitControl(ctx) }()
				synctest.Wait()
				select {
				case got := <-result:
					t.Fatalf("paused waitControl returned %t before %s", got, action)
				default:
				}

				switch action {
				case "resume":
					if err := r.Control(ControlCommand{Action: "resume"}); err != nil {
						t.Fatal(err)
					}
				case "cancel":
					cancel()
				case "stop":
					r.RequestStop()
				case "finish":
					r.RequestFinish()
				}
				synctest.Wait()
				select {
				case got := <-result:
					if want := action == "resume"; got != want {
						t.Errorf("waitControl after %s returned %t, want %t", action, got, want)
					}
				default:
					t.Fatalf("%s did not unblock waitControl", action)
				}
			})
		})
	}
}

func TestLiveResetRestoresLaunchSettings(t *testing.T) {
	cfg := seedConfig(t, []string{"code-review"}, []agent.Spec{{Tool: "claude"}}, 1)
	cfg.Timeout = time.Minute
	r, err := New(t.Context(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	applyReviewControl(t, r, "pause", "", "")
	applyReviewControl(t, r, "review-weight", "code-review", "4")
	applyReviewControl(t, r, "agent-disable", "claude", "")
	applyReviewControl(t, r, "jobs", "", "3")
	applyReviewControl(t, r, "timeout", "", "2m")
	applyReviewControl(t, r, "reset", "", "")
	if r.live.paused || r.weightLocked("code-review") != 1 || r.workerJobs() != 1 ||
		r.liveLimits().timeout != cfg.Timeout || r.agentRows()[0].State != poolEnabled {
		t.Fatalf("reset left overrides: %+v", r.Controls())
	}
}
