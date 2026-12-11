// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
)

// A weighted review schedules the same name twice. recordTaken(retires by
// queued identity (seq), not by name: recording the second occurrence must
// leave the first, still running, in Unfinished, or a crash checkpoint
// loses it while the finished one still shows unfinished.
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
	// Re-recording an already-retired occurrence retires nothing further
	// (recordTaken drops by identity; see runner.go): stack layers record
	// on the way to publish, and a second record may name a review that is
	// queued again.
	r.setPending([]string{"dup-review"})
	if _, ok := r.takeNext(); !ok {
		t.Fatal("third takeNext failed")
	}
	r.recordTaken(Result{Review: "dup-review", Status: StatusOK}, first)
	if got := r.Unfinished(); !slices.Equal(got, []string{"dup-review"}) {
		t.Fatalf("a stale record retired the queued occurrence: %v.", got)
	}
}

// TestRollingLanesHandEveryJobOnceAcrossBatchSizes pins the --jobs queue
// across consecutive batches with one drain each: batch 1 has fewer reviews
// than lanes (MaxLoops 1, so idle lanes exit), then a fresh rolling queue
// over the same lanes runs batch 2 with more reviews than lanes. The lane
// tests beside this one drain a single batch size; this one also checks
// the short batch against its seeded schedule, so a queue that lost the
// short batch's second job, handed it twice, or collapsed it onto one lane
// fails. Items taken are compared whole (part included) against
// position-modulo-Jobs expectations.
func TestRollingLanesHandEveryJobOnceAcrossBatchSizes(t *testing.T) {
	const jobs = 4
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review", "ae-review"}
	twin := func(maxReviews, maxLoops int) *Runner {
		r, err := New(context.Background(), seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, 42), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		r.cfg.Jobs, r.cfg.MaxLoops, r.cfg.MaxReviews = jobs, maxLoops, maxReviews
		return r
	}
	exp1 := twin(2, 1).order(1)
	exp2 := twin(0, 1).order(1)
	if len(exp1) != 2 || len(exp2) != len(reviews) {
		t.Fatalf("schedules = %v / %v, want 2 and %d reviews", exp1, exp2, len(reviews))
	}
	drain := func(r *Runner) [][]laneItem {
		t.Helper()
		got := make([][]laneItem, jobs)
		var mu sync.Mutex
		var wg sync.WaitGroup
		for lane := range jobs {
			wg.Go(func() {
				for {
					q, ok := r.nextFor(context.Background(), lane)
					if !ok {
						return
					}
					if q.lane != lane {
						t.Errorf("lane %d was handed lane %d's %s", lane, q.lane, q.review)
					}
					mu.Lock()
					got[lane] = append(got[lane], q)
					mu.Unlock()
					r.settle(q, Result{Review: q.review, Status: StatusOK})
				}
			})
		}
		wg.Wait()
		return got
	}
	checkBatch := func(got [][]laneItem, sched []string) {
		t.Helper()
		total := 0
		seen := map[laneItem]int{}
		for lane := range jobs {
			for j, q := range got[lane] {
				pos := lane + j*jobs
				if pos >= len(sched) {
					t.Fatalf("lane %d item %d %+v has no schedule slot", lane, j, q)
				}
				want := laneItem{review: sched[pos], loop: 1, lane: lane, idx: j, part: 1}
				if q != want {
					t.Errorf("lane %d item %d = %+v, want %+v (schedule %v)", lane, j, q, want, sched)
				}
				seen[q]++
				total++
			}
		}
		if total != len(sched) {
			t.Fatalf("%d jobs handed out, want %d (schedule %v)", total, len(sched), sched)
		}
		for q, n := range seen {
			if n != 1 {
				t.Fatalf("job %+v handed out %d times, want once", q, n)
			}
		}
	}
	r1 := twin(2, 1)
	r1.roll = newRolling()
	got1 := drain(r1)
	checkBatch(got1, exp1)
	if len(got1[0]) != 1 || len(got1[1]) != 1 {
		t.Fatalf("loop 1 short batch lanes 0/1 took %d/%d jobs, want one each (no one-lane fallback)", len(got1[0]), len(got1[1]))
	}
	r2 := twin(0, 1)
	r2.roll = newRolling()
	got2 := drain(r2)
	checkBatch(got2, exp2)
	for lane, items := range got2 {
		if len(items) == 0 {
			t.Errorf("lane %d got no job; want the 5-job batch spread over 4 lanes", lane)
		}
	}
	if p := r2.Pending(); len(p) != 0 {
		t.Fatalf("pending after batch: %v", p)
	}
}

// TestRollingLanesHandSplitPartsOnceAcrossBatchSizes pins the same queue
// contract for --split: each copy of a split review is a distinct laneItem
// (part/parts set, idx the lane-local slot), so handed whole against the
// seeded schedule expanded part by part in position order. A queue that
// collapsed copies onto one lane, dropped parts, or miscounted idx would
// run a copy's scope twice or never, which the part-less batch above cannot
// catch. Batch 1 is shorter than the lane count expanded (2 reviews, one
// split by 3, over 4 lanes: lanes 0-2 take the copies in order, lane 3 the
// second review), batch 2 longer (5 reviews, one split by 3, over 4 lanes).
func TestRollingLanesHandSplitPartsOnceAcrossBatchSizes(t *testing.T) {
	const jobs = 4
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review", "ae-review"}
	split := map[string]int{"ab-review": 3}
	twin := func(maxReviews int) *Runner {
		r, err := New(context.Background(), seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, 42), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		r.cfg.Jobs, r.cfg.MaxLoops, r.cfg.MaxReviews, r.cfg.Split = jobs, 1, maxReviews, split
		return r
	}
	expanded := func(sched []string) []laneItem {
		out := []laneItem{}
		i := 0
		for _, name := range sched {
			parts := split[name]
			for part := range max(parts, 1) {
				out = append(out, laneItem{review: name, loop: 1, lane: i % jobs, idx: i / jobs, part: part + 1, parts: parts})
				i++
			}
		}
		return out
	}
	drain := func(r *Runner) [][]laneItem {
		t.Helper()
		got := make([][]laneItem, jobs)
		var mu sync.Mutex
		var wg sync.WaitGroup
		for lane := range jobs {
			wg.Go(func() {
				for {
					q, ok := r.nextFor(context.Background(), lane)
					if !ok {
						return
					}
					if q.lane != lane {
						t.Errorf("lane %d was handed lane %d's %s part %d/%d", lane, q.lane, q.review, q.part, q.parts)
					}
					mu.Lock()
					got[lane] = append(got[lane], q)
					mu.Unlock()
					r.settle(q, Result{Review: q.review, Status: StatusOK})
				}
			})
		}
		wg.Wait()
		return got
	}
	checkBatch := func(got [][]laneItem, want []laneItem) {
		t.Helper()
		seen := map[laneItem]int{}
		total := 0
		for lane := range jobs {
			for j, q := range got[lane] {
				pos := lane + j*jobs
				if pos >= len(want) {
					t.Fatalf("lane %d item %d %+v has no schedule slot", lane, j, q)
				}
				if q != want[pos] {
					t.Errorf("lane %d item %d = %+v, want %+v (expanded %v)", lane, j, q, want[pos], want)
				}
				seen[q]++
				total++
			}
		}
		if total != len(want) {
			t.Fatalf("%d jobs handed out, want %d (expanded %v)", total, len(want), want)
		}
		for q, n := range seen {
			if n != 1 {
				t.Fatalf("job %+v handed out %d times, want once", q, n)
			}
		}
	}
	twin1 := func() *Runner {
		for seed := uint64(1); ; seed++ {
			r, err := New(context.Background(), seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, seed), NewBus())
			if err != nil {
				t.Fatal(err)
			}
			r.cfg.Jobs, r.cfg.MaxLoops, r.cfg.MaxReviews, r.cfg.Split = jobs, 1, 2, split
			if slices.Contains(r.order(1), "ab-review") {
				return r
			}
		}
	}
	exp1 := expanded(twin1().order(1))
	if len(exp1) != jobs {
		t.Fatalf("short batch expanded = %v, want %d items over %d lanes", exp1, jobs, jobs)
	}
	r1 := twin1()
	r1.roll = newRolling()
	checkBatch(drain(r1), exp1)
	exp2 := expanded(twin(0).order(1))
	if len(exp2) != len(reviews)+2 {
		t.Fatalf("long batch expanded = %v, want %d items", exp2, len(reviews)+2)
	}
	r2 := twin(0)
	r2.roll = newRolling()
	got2 := drain(r2)
	checkBatch(got2, exp2)
	for lane, items := range got2 {
		if len(items) == 0 {
			t.Errorf("lane %d got no job; want the %d-item batch spread over %d lanes", lane, len(exp2), jobs)
		}
	}
	if p := r2.Pending(); len(p) != 0 {
		t.Fatalf("pending after batch: %v", p)
	}
}
