// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"testing"
	"time"
)

// Pausing after the first review starts holds every later review at the
// gate (before its EvReviewStart), in-flight work drains, and resuming
// runs the rest of the queue.
func TestPauseGateHoldsScheduling(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review", "d-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
echo "RESULT: changed=1"
sleep 0.2`)

	gate := NewPauseGate()
	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review", "d-review"}, bin)
	cfg.MaxLoops = 1
	cfg.Gate = gate
	bus := NewBus()
	events := bus.Subscribe(512)
	done := make(chan []Event, 1)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	onFirstEvent(bus, EvReviewStart, gate.Pause)
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		r.Run(context.Background())
	}()

	// The first review finishes (~0.2s in); the second must be held at
	// the gate: give it ample time to (wrongly) start.
	time.Sleep(900 * time.Millisecond)
	if !gate.Paused() {
		t.Fatal("gate did not pause")
	}

	gate.Resume()
	<-runDone
	bus.Close()
	got := <-done
	if started, ended := countKind(got, EvReviewStart), countKind(got, EvReviewEnd); started != 4 || ended != 4 {
		t.Fatalf("started/ended = %d/%d, want 4/4 after resume", started, ended)
	}
}

// Finish while paused must not hang: RequestFinish resumes the gate so
// the scheduler wakes, drops the queue, and ends after draining.
func TestRequestFinishWakesPausedGate(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
echo "RESULT: changed=1"
sleep 0.2`)

	gate := NewPauseGate()
	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review"}, bin)
	cfg.MaxLoops = 1
	cfg.Gate = gate
	bus := NewBus()
	events := bus.Subscribe(512)
	done := make(chan []Event, 1)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	onFirstEvent(bus, EvReviewStart, gate.Pause)
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		r.Run(context.Background())
	}()

	// Let the first review finish and the second reach the gate.
	time.Sleep(700 * time.Millisecond)
	r.RequestFinish()
	select {
	case <-runDone:
	case <-time.After(10 * time.Second):
		t.Fatal("run hung after RequestFinish while paused")
	}
	bus.Close()
	got := <-done
	started, ended := countKind(got, EvReviewStart), countKind(got, EvReviewEnd)
	if started != ended {
		t.Fatalf("started/ended = %d/%d: finish must drain in-flight work", started, ended)
	}
	if started == 0 || started == len(cfg.Reviews) {
		t.Fatalf("started = %d, want the pause to have held the queue", started)
	}
}

func TestPauseGateWaitReleasePaths(t *testing.T) {
	gate := NewPauseGate()
	if err := gate.Wait(context.Background()); err != nil {
		t.Fatalf("unpaused Wait: %v", err)
	}
	gate.Pause()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- gate.Wait(ctx) }()
	select {
	case err := <-errCh:
		t.Fatalf("paused Wait returned early: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	if err := <-errCh; err == nil {
		t.Fatal("Wait on a cancelled context returned nil")
	}

	gate2 := NewPauseGate()
	gate2.Pause()
	go func() {
		time.Sleep(30 * time.Millisecond)
		gate2.Resume()
	}()
	if err := gate2.Wait(context.Background()); err != nil {
		t.Fatalf("resumed Wait: %v", err)
	}
	if gate2.Paused() {
		t.Fatal("gate still paused after Resume")
	}
	// Nil gate is a no-op everywhere (the CLI default path).
	var nilGate *PauseGate
	nilGate.Pause()
	nilGate.Resume()
	if err := nilGate.Wait(context.Background()); err != nil {
		t.Fatalf("nil gate Wait: %v", err)
	}
}
