// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"testing"

	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

// TestWebAttachKeepsGatePausedWhenTransferFails pins the startup-pause
// handoff: when the runner rejects the transferred pause, the gate must
// stay paused rather than release reviews the operator paused. Resuming
// through the endpoint is the recovery.
func TestWebAttachKeepsGatePausedWhenTransferFails(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	catalog, _, err := prompt.Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := parseFlags([]string{"--dir=" + dir, "--agents=claude"})
	if err != nil {
		t.Fatal(err)
	}
	bus := runner.NewBus()
	defer bus.Close()
	r, err := runner.New(t.Context(), runner.Config{Dir: dir, Set: catalog, Reviews: []string{"doc-review"}, Agents: opts.agents, Bin: map[string]string{"claude": "/bin/true"}, Jobs: 1, Timeout: opts.timeout}, bus)
	if err != nil {
		t.Fatal(err)
	}
	// A finished runner rejects every control, the way a run that ended
	// between the web pause and the attach would.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.Run(ctx)
	if !r.ControlsFinished() {
		t.Fatal("runner did not finish")
	}
	before := webRun
	webRun = newWebRunState()
	t.Cleanup(func() { webRun = before })
	gate := runner.NewPauseGate()
	gate.Pause()
	webRun.mu.Lock()
	webRun.paused, webRun.gate = true, gate
	webRun.mu.Unlock()
	webRun.attach(dashboardControls{runs: []*dirRun{{dir: dir, set: catalog, reviews: []string{"doc-review"}, r: r}}})
	if !gate.Paused() {
		t.Fatal("failed pause transfer released the gate; reviews would start unpaused")
	}
}
