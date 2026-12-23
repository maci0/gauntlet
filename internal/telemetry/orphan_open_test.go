// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// TestOrphanOpenSweptAtLoopEnd pins the release for a start whose end
// never arrives: the loop_end sweep drops the entry and settles
// inFlight, so one orphaned attempt cannot pin the gauge and the map
// entry for the life of the process.
func TestOrphanOpenSweptAtLoopEnd(t *testing.T) {
	tel := &Telemetry{open: map[openKey]*openReview{}, tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{}, lastSpan: map[point]exemplar{}}
	events := make(chan runner.Event, 16)
	done := make(chan struct{})
	go func() { tel.Consume(events); close(done) }()
	t0 := time.Now()
	events <- runner.Event{Kind: runner.EvReviewStart, Dir: "/r", Review: "a-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "aaaaaaaaaaaaaaaa", Time: t0}
	events <- runner.Event{Kind: runner.EvLoopEnd, Dir: "/r", Loop: 1, Time: t0.Add(time.Second)}
	close(events)
	<-done
	tel.mu.Lock()
	defer tel.mu.Unlock()
	if len(tel.open) != 0 || tel.inFlight != 0 {
		t.Fatalf("orphan retained after loop_end: open=%d inFlight=%d", len(tel.open), tel.inFlight)
	}
}

// TestOrphanOpenSweptAtRunEnd pins the run-end release: a start with no
// end and no loop_end (a run cut short) leaves nothing registered once
// the run ends.
func TestOrphanOpenSweptAtRunEnd(t *testing.T) {
	tel := &Telemetry{open: map[openKey]*openReview{}, tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{}, lastSpan: map[point]exemplar{}}
	events := make(chan runner.Event, 16)
	done := make(chan struct{})
	go func() { tel.Consume(events); close(done) }()
	t0 := time.Now()
	events <- runner.Event{Kind: runner.EvReviewStart, Dir: "/r", Review: "a-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "aaaaaaaaaaaaaaaa", Time: t0}
	events <- runner.Event{Kind: runner.EvRunEnd, Dir: "/r", Loop: 1, Time: t0.Add(2 * time.Second)}
	close(events)
	<-done
	tel.mu.Lock()
	defer tel.mu.Unlock()
	if len(tel.open) != 0 || tel.inFlight != 0 {
		t.Fatalf("orphan retained after run_end: open=%d inFlight=%d", len(tel.open), tel.inFlight)
	}
}

// TestLiveReviewSurvivesEarlierLoopEnd pins that the sweep is loop-scoped:
// a review still running in loop 2 is not dropped by loop 1's end, and
// its own end still pairs and decrements once.
func TestLiveReviewSurvivesEarlierLoopEnd(t *testing.T) {
	tel := &Telemetry{open: map[openKey]*openReview{}, tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{}, lastSpan: map[point]exemplar{}}
	events := make(chan runner.Event, 16)
	done := make(chan struct{})
	go func() { tel.Consume(events); close(done) }()
	t0 := time.Now()
	events <- runner.Event{Kind: runner.EvReviewStart, Dir: "/r", Review: "a-review", Agent: "claude", Loop: 2, Attempt: 1, SpanID: "bbbbbbbbbbbbbbbb", Time: t0}
	events <- runner.Event{Kind: runner.EvLoopEnd, Dir: "/r", Loop: 1, Time: t0.Add(time.Second)}
	events <- runner.Event{Kind: runner.EvReviewEnd, Dir: "/r", Review: "a-review", Agent: "claude", Loop: 2, Attempt: 1, SpanID: "bbbbbbbbbbbbbbbb", Status: runner.StatusOK, Elapsed: 2, Time: t0.Add(2 * time.Second)}
	close(events)
	<-done
	tel.mu.Lock()
	defer tel.mu.Unlock()
	if len(tel.open) != 0 || tel.inFlight != 0 {
		t.Fatalf("live review mispairing: open=%d inFlight=%d", len(tel.open), tel.inFlight)
	}
	if got := tel.reviews[point{agent: "claude", review: "a-review", label: string(runner.StatusOK)}]; got != 1 {
		t.Fatalf("reviews counter = %d, want 1", got)
	}
}

// A start for a later attempt used to drop an entry with neither span nor
// attempt without uncounting it, so the gauge stayed one high for good.
func TestLostEndDoesNotPinTheInFlightGauge(t *testing.T) {
	tel := &Telemetry{open: map[openKey]*openReview{}, tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{}}
	ev := runner.Event{Kind: runner.EvReviewStart, Dir: "/r", Review: "a-review", Agent: "claude", Loop: 1}
	retry := ev
	retry.Attempt = 2
	end := retry
	end.Kind, end.Status = runner.EvReviewEnd, runner.StatusOK
	events := make(chan runner.Event, 4)
	events <- ev
	events <- retry
	events <- end
	events <- runner.Event{Kind: runner.EvLoopEnd, Dir: "/r", Loop: 1}
	close(events)
	tel.Consume(events)
	if tel.inFlight != 0 {
		t.Fatalf("inFlight = %d after the loop ended, want 0", tel.inFlight)
	}
}
