// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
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
		quiet   = 250 * time.Millisecond
	)
	set, _ := promptSet(t, repeat, disable, pending)
	binDir, gateDir := t.TempDir(), t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("LIVE_CONTROL_TEST_GATE", gateDir)
	script := `gate="$LIVE_CONTROL_TEST_GATE/${0##*/}"
: > "$gate.ready" || exit 1
while [ ! -f "$gate.release" ]; do sleep 0.05; done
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
				if ev.Kind == kind && ev.Review == review {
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
	waitReady := func(tool string) {
		t.Helper()
		path := filepath.Join(gateDir, tool+".ready")
		deadline, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for {
			if _, err := os.Stat(path); err == nil {
				return
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			select {
			case <-tick.C:
			case <-done:
				t.Fatalf("run ended before %s reached its gate", tool)
			case <-deadline.Done():
				t.Fatalf("%s did not reach its gate: %v", tool, deadline.Err())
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
		if err := os.WriteFile(filepath.Join(gateDir, tool+".release"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if ev := wait(EvReviewEnd, repeat, 5*time.Second); ev.Status != StatusOK {
			t.Fatalf("%s finished with %s, want %s", tool, ev.Status, StatusOK)
		}
	}

	first := wait(EvReviewStart, repeat, 5*time.Second)
	waitReady(first.Agent)
	control("pause", "")
	release(first.Agent)
	// The paused queue must not start the next repeat: the quiet window
	// is the absence proof, and wait's timer path returns empty only
	// when nothing arrives. Tighten it by naming the forbidden event:
	// a second EvReviewStart inside the window fails via wait itself.
	wait("", "", quiet)

	control("review-disable", disable)
	control("agent-disable", first.Agent)
	control("resume", "")
	second := wait(EvReviewStart, repeat, 5*time.Second)
	// With no pool change, the same seed draws the same agent for both copies.
	if second.Agent == first.Agent {
		t.Fatalf("disabled agent %q started the next review", second.Agent)
	}
	waitReady(second.Agent)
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
