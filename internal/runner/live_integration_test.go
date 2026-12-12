// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

func TestLiveControlsDuringDispatch(t *testing.T) {
	const (
		repeat  = "repeat-review"
		disable = "disable-review"
		pending = "pending-review"
		ready   = "live control gate ready"
		quiet   = 250 * time.Millisecond
	)
	set, _ := promptSet(t, repeat, disable, pending)
	binDir, gateDir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LIVE_CONTROL_TEST_GATE", gateDir)
	script := `echo "` + ready + `"
echo "waiting for release"
while [ ! -f "$LIVE_CONTROL_TEST_GATE/${0##*/}" ]; do sleep 0.05; done
echo "RESULT: no-changes"`
	claude := fakeAgent(t, binDir, "claude", script)
	codex := fakeAgent(t, binDir, "codex", script)
	queue := []string{repeat, disable, repeat, pending}
	cfg := baseConfig(t, testRepo(t), set, queue, claude)
	cfg.Agents = append(cfg.Agents, agent.Spec{Tool: "codex"})
	cfg.Bin["codex"] = codex
	cfg.ResumeQueue = queue
	cfg.Seed = 7
	cfg.NoSandbox = true

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	bus := NewBus()
	events := bus.Subscribe(256)
	r, err := New(ctx, cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer bus.Close()
		r.Run(ctx)
	}()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("runner did not exit after cleanup cancellation")
		}
	}()

	wait := func(kind Kind, review string, within time.Duration) Event {
		t.Helper()
		timer := time.NewTimer(within)
		defer timer.Stop()
		for {
			select {
			case ev, ok := <-events:
				if !ok {
					t.Fatalf("event stream closed while waiting for %q for %q", kind, review)
				}
				if ev.Kind == kind && ev.Review == review && (kind != EvOutput || ev.Text == ready) {
					return ev
				}
				if ev.Kind == EvReviewStart || ev.Kind == EvRunEnd {
					t.Fatalf("unexpected %s for %q with %q while waiting for %q for %q",
						ev.Kind, ev.Review, ev.Agent, kind, review)
				}
			case <-timer.C:
				if kind == "" {
					return Event{}
				}
				t.Fatalf("timed out waiting for %q for %q", kind, review)
			case <-ctx.Done():
				t.Fatalf("run deadline while waiting for %q for %q: %v", kind, review, ctx.Err())
			}
		}
	}
	control := func(action, target string) {
		t.Helper()
		result := make(chan error, 1)
		go func() {
			result <- r.Control(ControlCommand{Action: action, Target: target})
		}()
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("%s %q: %v", action, target, err)
			}
		case <-ctx.Done():
			t.Fatalf("%s %q did not return: %v", action, target, ctx.Err())
		}
	}
	release := func(tool string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(gateDir, tool), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if ev := wait(EvReviewEnd, repeat, 5*time.Second); ev.Status != StatusOK {
			t.Fatalf("%s finished with %s, want %s", tool, ev.Status, StatusOK)
		}
	}

	first := wait(EvReviewStart, repeat, 5*time.Second)
	wait(EvOutput, repeat, 5*time.Second)
	control("pause", "")
	release(first.Agent)
	wait("", "", quiet)

	control("review-disable", disable)
	control("agent-disable", first.Agent)
	control("resume", "")
	second := wait(EvReviewStart, repeat, 5*time.Second)
	// With no pool change, the same seed draws the same agent for both copies.
	if second.Agent == first.Agent {
		t.Fatalf("disabled agent %q started the next review", second.Agent)
	}
	wait(EvOutput, repeat, 5*time.Second)
	control("pause", "")
	release(second.Agent)
	wait("", "", quiet)

	go r.RequestFinish()
	wait(EvRunEnd, "", 5*time.Second)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("runner did not return after finishing while paused")
	}
}
