// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"slices"
	"testing"
)

// A weighted review schedules the same name twice. Recording the result of
// one occurrence must retire that occurrence from the unfinished set, not
// whichever same-named entry sits first: the first is still running, and
// dropping it would lose it from a crash checkpoint while the finished one
// still shows unfinished.
func TestRecordTakenRetiresTheOccurrenceThatFinished(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	r.setPending([]string{"dup-review", "dup-review"})

	first, ok := r.takeNext()
	if !ok {
		t.Fatal("first takeNext failed")
	}
	second, ok := r.takeNext()
	if !ok {
		t.Fatal("second takeNext failed")
	}
	if first == second {
		t.Fatalf("two occurrences share identity %+v", first)
	}

	// The second occurrence finishes first.
	r.recordTaken(Result{Review: "dup-review", Status: StatusOK}, second)

	if got := r.Unfinished(); !slices.Equal(got, []string{"dup-review"}) {
		t.Fatalf("Unfinished after recording the second = %v, want one dup-review left", got)
	}
	// The survivor is the first occurrence, still running.
	r.pendingMu.Lock()
	left := append([]queued(nil), r.taken...)
	r.pendingMu.Unlock()
	if len(left) != 1 || left[0] != first {
		t.Fatalf("remaining taken = %+v, want the first occurrence %+v", left, first)
	}

	r.recordTaken(Result{Review: "dup-review", Status: StatusOK}, first)
	if got := r.Unfinished(); len(got) != 0 {
		t.Fatalf("Unfinished after both recorded = %v, want empty", got)
	}
	// A duplicate record of an already-retired occurrence retires nothing
	// further: stack layers record on the way to publish, and a second
	// record may name a review that is queued again.
	r.setPending([]string{"dup-review"})
	if _, ok := r.takeNext(); !ok {
		t.Fatal("third takeNext failed")
	}
	r.recordTaken(Result{Review: "dup-review", Status: StatusOK}, first)
	if got := r.Unfinished(); !slices.Equal(got, []string{"dup-review"}) {
		t.Fatalf("a stale record retired the queued occurrence: %v", got)
	}
}
