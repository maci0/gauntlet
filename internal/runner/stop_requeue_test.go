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

var stopModes = []string{"sequential", "lanes", "stack"}

// stopConfig is a three-review run in one of stopModes.
func stopConfig(t *testing.T, mode, body string) Config {
	t.Helper()
	reviews := []string{"a-review", "b-review", "c-review"}
	if mode == "stack" {
		repo, _ := stackRepo(t)
		fakeGH(t)
		return stackConfig(t, repo, reviews, body)
	}
	set, _ := promptSet(t, reviews...)
	cfg := baseConfig(t, testRepo(t), set, reviews, fakeAgent(t, t.TempDir(), "claude", body))
	if mode == "lanes" {
		cfg.Jobs = 2
	}
	return cfg
}

func (r *Runner) claimedReviews() int {
	r.pendingMu.Lock()
	defer r.pendingMu.Unlock()
	if r.roll != nil {
		return len(r.roll.running)
	}
	return len(r.taken)
}

// A review claimed from the queue but not launched has no result. A soft stop
// hands it to the successor, a finish drops it with the rest of the queue, and
// a cancel records it like every other stranded review.
func TestStopBeforeLaunchKeepsTheClaimedReviewQueued(t *testing.T) {
	for _, mode := range stopModes {
		for _, hold := range []string{"web pause", "agent pause"} {
			for _, stop := range []string{"soft", "finish", "cancel"} {
				t.Run(mode+"/"+hold+"/"+stop, func(t *testing.T) {
					cfg := stopConfig(t, mode, "exit 0")
					gate := NewPauseGate()
					cfg.Gate = gate
					bus := NewBus()
					events := bus.Subscribe(256)
					done := make(chan []Event, 1)
					go collect(events, done)
					r, err := New(t.Context(), cfg, bus)
					if err != nil {
						t.Fatal(err)
					}
					want := slices.Clone(cfg.Reviews)
					if mode != "stack" {
						want = r.order(1)
					}
					if hold == "web pause" {
						gate.Pause()
					} else {
						poolCommand(t, r, "agent-pause", "claude", "")
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					ended := make(chan struct{})
					go func() { defer close(ended); r.Run(ctx) }()
					for deadline := time.Now().Add(20 * time.Second); r.claimedReviews() == 0; {
						if time.Now().After(deadline) {
							t.Fatal("no review was claimed")
						}
						time.Sleep(time.Millisecond)
					}
					switch stop {
					case "soft":
						r.RequestStop()
					case "finish":
						r.RequestFinish()
					case "cancel":
						cancel()
					}
					select {
					case <-ended:
					case <-time.After(20 * time.Second):
						t.Fatal("the stop did not end the run")
					}
					bus.Close()
					got := <-done

					counts := r.Stats().Counts()
					if n := countKind(got, EvReviewEnd); n != counts.Total() {
						t.Errorf("%d review_end events for %d recorded results", n, counts.Total())
					}
					if n := countKind(got, EvReviewStart); n != 0 {
						t.Errorf("%d reviews launched", n)
					}
					queue, recorded := []string{}, 0
					switch stop {
					case "soft":
						queue = want
					case "cancel":
						recorded = len(want)
					}
					if pending := r.pendingQueue(); !slices.Equal(pending, queue) {
						t.Errorf("queue after %s = %v, want %v", stop, pending, queue)
					}
					if counts.Total() != recorded || counts.Interrupted != recorded {
						t.Errorf("counts after %s = %+v, want %d interrupted", stop, counts, recorded)
					}
				})
			}
		}
	}
}

// A stop that catches a retry before it launches leaves the failure it was
// retrying as the review's result.
func TestStopBeforeRetryLaunchKeepsTheFailure(t *testing.T) {
	oldBase, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryDelays(oldBase, oldMax) })
	paused := filepath.Join(t.TempDir(), "paused")
	cfg := stopConfig(t, "sequential", `
while [ ! -e "`+paused+`" ]; do sleep 0.01; done
echo out of cheese; exit 7`)
	cfg.Retries, cfg.Gate = 1, NewPauseGate()
	cfg.Reviews = cfg.Reviews[:1]
	bus := NewBus()
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	onFirstEvent(bus, EvReviewStart, func() {
		cfg.Gate.Pause()
		if err := os.WriteFile(paused, nil, 0o600); err != nil {
			t.Error(err)
		}
	})
	ended := make(chan struct{})
	go func() { defer close(ended); r.Run(t.Context()) }()
	// The second lease is the retry's.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(time.Millisecond) {
		if row := r.agentRows()[0]; row.Failed == 1 && row.Busy == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the retry never claimed its agent")
		}
	}
	r.RequestStop()
	<-ended
	bus.Close()
	got := <-done
	if starts, ends := countKind(got, EvReviewStart), countKind(got, EvReviewEnd); starts != 1 || ends != 1 {
		t.Fatalf("started/ended = %d/%d, want 1/1", starts, ends)
	}
	results := r.Stats().Results()
	if len(results) != 1 || results[0].Status != StatusFail || !strings.Contains(results[0].Detail, "out of cheese") {
		t.Fatalf("results = %+v, want the first attempt's failure", results)
	}
}
