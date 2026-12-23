// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// pauseTracker records starts/ends as they publish, so a test can poll
// for the first review's end instead of sleeping a guessed duration:
// on a loaded host a fixed sleep can expire before the first review
// even started, and the held assertions below would then hold vacuously.
type pauseTracker struct {
	mu     sync.Mutex
	starts []string
	ends   []string
}

// observe records one event and reports whether it was the first start,
// mirroring onFirstEvent's fire-once contract for the pause tests.
func (p *pauseTracker) observe(ev Event) (firstStart bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch ev.Kind {
	case EvReviewStart:
		firstStart = len(p.starts) == 0
		p.starts = append(p.starts, ev.Review)
	case EvReviewEnd:
		p.ends = append(p.ends, ev.Review)
	}
	return firstStart
}

func (p *pauseTracker) snapshot() (starts, ends []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.starts), slices.Clone(p.ends)
}

// drainTracker forwards events to tracker, pausing on the first start,
// and keeps draining so publishes never block.
func drainTracker(bus *Bus, tracker *pauseTracker, onFirstStart func()) {
	events := bus.Subscribe(512)
	go func() {
		for ev := range events {
			if tracker.observe(ev) {
				onFirstStart()
			}
		}
	}()
}

// waitForEnd polls until the named review has ended.
func (p *pauseTracker) waitForEnd(t *testing.T, review string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, ends := p.snapshot(); slices.Contains(ends, review) {
			return
		}
		if time.Now().After(deadline) {
			starts, ends := p.snapshot()
			t.Fatalf("%s never ended (starts=%v ends=%v)", review, starts, ends)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// assertHeld proves the gate is holding scheduling: no second start
// publishes while paused. A closed gate with no waiter yet is the
// window this polls inside; the count must stay at one start and one
// end (the in-flight review) for the whole window. Bug this catches:
// gate.Wait skipped in runReviewAttempt, so b-review's EvReviewStart
// publishes and the count climbs to two while paused.
func (p *pauseTracker) assertHeld(t *testing.T, first string) {
	t.Helper()
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if starts, ends := p.snapshot(); len(starts) != 1 || len(ends) != 1 || starts[0] != first {
			t.Fatalf("paused gate let scheduling through: starts=%v ends=%v, want only %q started and ended", starts, ends, first)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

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
	tracker := &pauseTracker{}
	drainTracker(bus, tracker, gate.Pause)
	done := make(chan []Event, 1)
	events := bus.Subscribe(512)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	// Record the first review's name from its start so the held check
	// names it without assuming the shuffle's order.
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		r.Run(context.Background())
	}()

	// Poll for the first review's end, then prove no second review
	// started while the gate stayed paused. A fixed sleep races agent
	// startup on a loaded host and can pass before anything ran.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if starts, _ := tracker.snapshot(); len(starts) > 0 {
			tracker.waitForEnd(t, starts[0])
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no review ever started")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !gate.Paused() {
		t.Fatal("gate did not pause")
	}
	first, _ := tracker.snapshot()
	tracker.assertHeld(t, first[0])
	if !gate.Paused() {
		t.Fatal("gate resumed itself while held")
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
	tracker := &pauseTracker{}
	drainTracker(bus, tracker, gate.Pause)
	done := make(chan []Event, 1)
	events := bus.Subscribe(512)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	runDone := make(chan struct{})
	go func() {
		defer close(runDone)
		r.Run(context.Background())
	}()

	// Poll for the first review's end, then prove the next review is
	// held at the gate before asking finish to wake it.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if starts, _ := tracker.snapshot(); len(starts) > 0 {
			tracker.waitForEnd(t, starts[0])
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no review ever started")
		}
		time.Sleep(2 * time.Millisecond)
	}
	if !gate.Paused() {
		t.Fatal("gate did not pause")
	}
	first, _ := tracker.snapshot()
	tracker.assertHeld(t, first[0])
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
	if started != 1 {
		t.Fatalf("started = %d, want only the review already in flight", started)
	}
	// Finish drops the queue, not defers it: nothing remains for a successor.
	if pending := r.pendingQueue(); len(pending) != 0 {
		t.Fatalf("%v is still queued: finish must drop what never started", pending)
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

// A retry restores the tree its first attempt started from. The user is free
// to edit while the web pause holds that attempt, so those edits are part of
// the tree a retry comes back to.
func TestRetryKeepsEditsMadeWhileTheReviewWasPaused(t *testing.T) {
	oldBase, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryDelays(oldBase, oldMax) })
	repo := testRepo(t)
	failed := filepath.Join(t.TempDir(), "failed")
	set, _ := promptSet(t, "a-review")
	cfg := baseConfig(t, repo, set, []string{"a-review"}, fakeAgent(t, t.TempDir(), "claude", `
if [ ! -e "`+failed+`" ]; then
	echo half-applied > agent.txt
	: > "`+failed+`"
	exit 7
fi`))
	cfg.Retries, cfg.Gate = 1, NewPauseGate()
	cfg.Gate.Pause()
	bus := NewBus()
	drain(bus)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); r.Run(t.Context()) }()
	for deadline := time.Now().Add(20 * time.Second); r.agentRows()[0].Busy == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the review never reached the pause")
		}
	}
	const edit = "package main // edited while paused\n"
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte(edit), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg.Gate.Resume()
	<-ended
	bus.Close()
	if c := r.Stats().Counts(); c.OK != 1 {
		t.Fatalf("counts %+v, want the retry to pass", c)
	}
	if body, err := os.ReadFile(filepath.Join(repo, "main.go")); err != nil || string(body) != edit {
		t.Errorf("main.go = %q (%v), want the user's edit", body, err)
	}
	if _, err := os.Stat(filepath.Join(repo, "agent.txt")); !os.IsNotExist(err) {
		t.Errorf("the failed attempt's file survived the retry: %v", err)
	}
}

// A run budget that ends while the web pause holds a review ends the run on
// resume: the held review does not get one launch past it.
func TestPausePastTheRuntimeBudgetLaunchesNothing(t *testing.T) {
	set, _ := promptSet(t, "a-review")
	cfg := baseConfig(t, testRepo(t), set, []string{"a-review"}, fakeAgent(t, t.TempDir(), "claude", "exit 0"))
	cfg.Runtime, cfg.Gate = time.Hour, NewPauseGate()
	cfg.Gate.Pause()
	bus := NewBus()
	var skew atomic.Int64
	bus.SetClock(func() time.Time { return time.Now().Add(time.Duration(skew.Load())) })
	recorded := make(chan []Event, 1)
	go collect(bus.Subscribe(256), recorded)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { defer close(ended); r.Run(t.Context()) }()
	for deadline := time.Now().Add(20 * time.Second); r.agentRows()[0].Busy == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the review never reached the pause")
		}
	}
	skew.Store(int64(2 * time.Hour))
	cfg.Gate.Resume()
	select {
	case <-ended:
	case <-time.After(20 * time.Second):
		t.Fatal("the run did not end")
	}
	bus.Close()
	if n := countKind(<-recorded, EvReviewStart); n != 0 {
		t.Errorf("%d reviews launched past the runtime budget", n)
	}
	if c := r.Stats().Counts(); c.Total() != 0 {
		t.Errorf("counts %+v, want nothing recorded", c)
	}
}

// A paused run that reaches its time budget ends there. It must say why, as a
// run that spends the budget on reviews does.
func TestPausedRunNamesTheBudgetThatEndedIt(t *testing.T) {
	set, _ := promptSet(t, "a-review")
	cfg := baseConfig(t, testRepo(t), set, []string{"a-review"}, "/bin/false")
	cfg.Runtime = 500 * time.Millisecond
	cfg.ResumeControls = ControlHandoff{Paused: true}

	_, events := runRecorded(t, cfg)

	if n := countKind(events, EvReviewStart); n != 0 {
		t.Fatalf("a paused run started %d reviews", n)
	}
	if !sawLog(events, "Runtime budget exhausted") {
		t.Fatalf("the run ended without naming its budget: %+v", events)
	}
}
