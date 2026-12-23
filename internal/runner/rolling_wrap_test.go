// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"math"
	"slices"
	"testing"
)

// A handoff seeding ResumeLoops at the ceiling must not wrap the rolling
// shuffle to a negative pass: stackPass saturates, and the rolling loop
// keys its shuffle on stackPass, so a --jobs run and a sequential run of
// the same seed schedule loop 1 identically even then.
func TestRollingShuffleSaturatesAtResumeCeiling(t *testing.T) {
	cfg := Config{ResumeLoops: math.MaxInt, Reviews: []string{"a-review", "b-review", "c-review"}, Jobs: 2, Seed: 7}
	seq := &Runner{cfg: cfg}
	want := seq.order(1)

	r := &Runner{cfg: cfg}
	r.roll = newRolling()
	// openNextLocked runs under pendingMu, as nextFor holds it; the sequential
	// order() in the want above consumes no resume queue here (ResumeLoops is
	// the ceiling, not a queue), so holding the same lock keeps the two
	// schedules comparable without either side racing the queue field.
	r.pendingMu.Lock()
	_, opened := r.openNextLocked(0)
	r.pendingMu.Unlock()
	if !opened {
		t.Fatal("loop 1 did not open")
	}
	var got []string
	for _, q := range r.roll.queue {
		got = append(got, q.review)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rolling order at ResumeLoops=MaxInt = %v, want sequential %v", got, want)
	}
}

// The lane gate widths multiply and sum split counts a Config can carry
// past any flag bound; both must saturate at the ceiling rather than wrap
// negative, which the exit gate reads as no lane alive.
func TestLaneExitWidthSaturates(t *testing.T) {
	r := &Runner{cfg: Config{Reviews: []string{"a-review"}, Split: map[string]int{"a-review": math.MaxInt}}}
	if got := r.laneExitWidthLocked(); got != math.MaxInt {
		t.Fatalf("laneExitWidthLocked with MaxInt split = %d, want %d", got, math.MaxInt)
	}
	r.cfg.Split = map[string]int{"a-review": 3}
	r.resume = []string{"a-review", "a-review"}
	if got := r.laneExitWidthLocked(); got < 3 {
		t.Fatalf("laneExitWidthLocked ordinary = %d, want at least 3", got)
	}
	if got := saturatingMul(math.MaxInt, 2); got != math.MaxInt {
		t.Errorf("saturatingMul(MaxInt,2) = %d, want %d", got, math.MaxInt)
	}
	if got := saturatingAdd(math.MaxInt, 1); got != math.MaxInt {
		t.Errorf("saturatingAdd(MaxInt,1) = %d, want %d", got, math.MaxInt)
	}
	if got := saturatingAdd(-5, 3); got != 3 {
		t.Errorf("saturatingAdd(-5,3) = %d, want 3", got)
	}
}
