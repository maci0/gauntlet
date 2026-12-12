// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// TestConcurrentLanesRunEveryReviewOnce checks that the reviews assigned across
// N lanes run exactly once and are all represented in the shared results and
// events. The fake agent sleeps so pending-state, stats, and event-bus access
// overlap. Run under -race.
func TestConcurrentLanesRunEveryReviewOnce(t *testing.T) {
	repo := testRepo(t)
	reviews := []string{
		"sec-review", "doc-review", "perf-review", "test-review",
		"build-review", "api-review", "deps-review", "ui-review",
	}
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "Reading main.go"
sleep 0.05
echo "RESULT: changed=0"`)

	cfg := baseConfig(t, repo, set, reviews, bin)
	const jobs = 4
	cfg.Jobs = jobs
	// One loop: a second would rerun every review and the counting below could
	// no longer tell a doubled result from a review that simply ran twice.
	cfg.MaxLoops = 1

	r, events := runRecorded(t, cfg)

	if got := r.Loops(); got != 1 {
		t.Fatalf("completed loops = %d, want 1", got)
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after the loop, want it empty", left)
	}

	results := r.Stats().Results()
	if len(results) != len(reviews) {
		t.Fatalf("results = %d, want %d: %v", len(results), len(reviews), names(results))
	}
	if got := r.Stats().Counts().Total(); got != len(reviews) {
		t.Fatalf("counted results = %d, want %d", got, len(reviews))
	}
	if got := countByReview(results); !equalNames(got, reviews) {
		t.Fatalf("recorded reviews = %v, want each of %v exactly once", got, reviews)
	}

	// One review_end per review, each on a branch of its own. A run that fell
	// back to the sequential in-place loop reports a review with no branch at
	// all, so the branch is also what says the lanes really ran: two lanes
	// sharing a review would still report the right count if a result were
	// also missing.
	ends := map[string]int{}
	branches := map[string]string{}
	for _, ev := range events {
		if ev.Kind != EvReviewEnd {
			continue
		}
		ends[ev.Review]++
		if ev.Review != "" {
			branches[ev.Review] = ev.Branch
			if ev.Branch == "" {
				t.Fatalf("%s ended with no branch: the run did not use lane worktrees", ev.Review)
			}
		}
	}
	if !equalNames(ends, reviews) {
		t.Fatalf("review_end events = %v, want one for each of %v", ends, reviews)
	}
	seen := map[string]string{}
	for review, branch := range branches {
		if other, dup := seen[branch]; dup {
			t.Fatalf("lanes %s and %s shared branch %q", other, review, branch)
		}
		seen[branch] = review
	}
}

// names is the review names of results, in the order recorded, for a failure
// message that has to show which review is missing.
func names(results []Result) []string {
	out := make([]string, 0, len(results))
	for _, r := range results {
		out = append(out, r.Review)
	}
	return out
}

// countByReview tallies results per review name, so a review recorded twice
// reads as a count of two rather than as a name that looks right.
func countByReview(results []Result) map[string]int {
	out := make(map[string]int, len(results))
	for _, r := range results {
		out[r.Review]++
	}
	return out
}

// equalNames reports whether got holds every want exactly once, whatever order
// the two are in.
func equalNames(got map[string]int, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for _, name := range want {
		if got[name] != 1 {
			return false
		}
	}
	return true
}

// TestPendingQueueIsDrainedOncePerLane checks the queue the lanes take from
// directly, with no git, no agent, and no tree: every review must be handed
// out exactly once, and only to the lane it was scheduled for, whichever
// goroutine asks first. A lane that took another's review would run it in the
// wrong worktree, and a queue entry taken twice would run a review twice in
// one tree.
func TestPendingQueueIsDrainedOncePerLane(t *testing.T) {
	const jobs, reviews = 4, 40
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	scheduled := make([]string, 0, reviews)
	for i := range reviews {
		scheduled = append(scheduled, fmt.Sprintf("review-%02d", i))
	}
	r.cfg = Config{Jobs: jobs, Reviews: scheduled, MaxLoops: 1}

	var mu sync.Mutex
	taken := make(map[string]int, reviews)
	var wg sync.WaitGroup
	for lane := range jobs {
		wg.Go(func() {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				mu.Lock()
				if q.lane != lane {
					t.Errorf("lane %d was handed lane %d's %s", lane, q.lane, q.review)
				}
				taken[q.review]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()

	if len(taken) != len(scheduled) {
		t.Fatalf("%d reviews handed out, want %d", len(taken), len(scheduled))
	}
	for _, name := range scheduled {
		if n := taken[name]; n != 1 {
			t.Fatalf("%s handed out %d times, want once", name, n)
		}
	}
	if left := r.pendingQueue(); len(left) != 0 {
		// The drain above took every scheduled review.
		t.Fatalf("queue still holds %d entries, want it empty", len(left))
	}
}

// TestPendingQueueMultiLoopOddSizesEveryJobOnce extends the single-loop drain
// above: several loops, review counts below, equal to, and not divisible by
// the lane count, drained concurrently. Every (loop, lane, slot) job must be
// handed out exactly once, to its seeded lane.
func TestPendingQueueMultiLoopOddSizesEveryJobOnce(t *testing.T) {
	for _, tc := range []struct{ jobs, reviews, loops int }{
		{jobs: 4, reviews: 2, loops: 3},
		{jobs: 4, reviews: 4, loops: 2},
		{jobs: 4, reviews: 7, loops: 3},
		{jobs: 3, reviews: 5, loops: 2},
		{jobs: 2, reviews: 1, loops: 3},
		{jobs: 5, reviews: 11, loops: 2},
	} {
		t.Run(fmt.Sprintf("jobs=%d/reviews=%d/loops=%d", tc.jobs, tc.reviews, tc.loops), func(t *testing.T) {
			scheduled := make([]string, 0, tc.reviews)
			for i := range tc.reviews {
				scheduled = append(scheduled, fmt.Sprintf("review-%02d", i))
			}
			r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
			r.cfg = Config{Jobs: tc.jobs, Reviews: scheduled, MaxLoops: tc.loops}
			type job struct{ loop, lane, idx int }
			var mu sync.Mutex
			taken := make(map[job]int)
			var wg sync.WaitGroup
			for lane := range tc.jobs {
				wg.Go(func() {
					for {
						q, ok := r.nextFor(context.Background(), lane)
						if !ok {
							return
						}
						mu.Lock()
						taken[job{q.loop, q.lane, q.idx}]++
						if q.lane != lane {
							t.Errorf("lane %d was handed lane %d's %s (loop %d)", lane, q.lane, q.review, q.loop)
						}
						mu.Unlock()
						r.settle(q, Result{Review: q.review})
					}
				})
			}
			wg.Wait()
			want := tc.loops * tc.reviews
			total := 0
			for j, n := range taken {
				total += n
				if n != 1 {
					t.Fatalf("job (loop %d, lane %d, slot %d) handed out %d times, want once", j.loop, j.lane, j.idx, n)
				}
				if j.lane < 0 || j.lane >= tc.jobs || j.loop < 1 || j.loop > tc.loops {
					t.Fatalf("job %+v is outside the scheduled loops/lanes", j)
				}
			}
			if len(taken) != want || total != want {
				t.Fatalf("handed out %d distinct jobs (%d total), want %d", len(taken), total, want)
			}
			if left := r.pendingQueue(); len(left) != 0 {
				t.Fatalf("queue still holds %v after all loops, want it empty", left)
			}
		})
	}
}

// TestSplitQueueMultiLoopEveryJobOnce fills the matrix cell the drains above
// leave open: split copies over several loops. The non-split multi-loop drain
// keys jobs without a part, and the split drains run one loop, so a loop-2
// copy handed with loop 1's part (or dropped, or on loop 1's lane) passed
// both. Every (loop, lane, idx, part) runs exactly once, on its lane.
func TestSplitQueueMultiLoopEveryJobOnce(t *testing.T) {
	for _, tc := range []struct {
		jobs, loops int
		reviews     []string
		split       map[string]int
	}{
		{jobs: 4, loops: 3, reviews: []string{"review-00", "review-01"}, split: map[string]int{"review-00": 3}},
		{jobs: 3, loops: 2, reviews: []string{"review-00", "review-01", "review-02"}, split: map[string]int{"review-01": 2, "review-02": 4}},
		{jobs: 5, loops: 2, reviews: []string{"review-00"}, split: map[string]int{"review-00": 5}},
	} {
		t.Run(fmt.Sprintf("jobs=%d/loops=%d/reviews=%d", tc.jobs, tc.loops, len(tc.reviews)), func(t *testing.T) {
			r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
			r.cfg = Config{Jobs: tc.jobs, Reviews: tc.reviews, MaxLoops: tc.loops, Split: tc.split}
			type job struct{ loop, lane, idx, part, parts int }
			var mu sync.Mutex
			taken := make(map[job]int)
			var wg sync.WaitGroup
			for lane := range tc.jobs {
				wg.Go(func() {
					for {
						q, ok := r.nextFor(context.Background(), lane)
						if !ok {
							return
						}
						mu.Lock()
						taken[job{q.loop, q.lane, q.idx, q.part, q.parts}]++
						if q.lane != lane {
							t.Errorf("lane %d was handed lane %d's %s part %d/%d (loop %d)", lane, q.lane, q.review, q.part, q.parts, q.loop)
						}
						mu.Unlock()
						r.settle(q, Result{Review: q.review})
					}
				})
			}
			wg.Wait()
			want := 0
			for _, name := range tc.reviews {
				want += max(tc.split[name], 1)
			}
			want *= tc.loops
			total := 0
			for j, n := range taken {
				total += n
				if n != 1 {
					t.Fatalf("job %+v handed out %d times, want once", j, n)
				}
				if j.lane < 0 || j.lane >= tc.jobs || j.loop < 1 || j.loop > tc.loops || j.part < 1 || j.part > max(j.parts, 1) {
					t.Fatalf("job %+v is outside the scheduled loops/lanes/parts", j)
				}
			}
			if len(taken) != want || total != want {
				t.Fatalf("handed out %d distinct jobs (%d total), want %d", len(taken), total, want)
			}
			for loop := 1; loop <= tc.loops; loop++ {
				for lane := range tc.jobs {
					found := false
					for j := range taken {
						if j.loop == loop && j.lane == lane {
							found = true
							break
						}
					}
					if !found {
						t.Fatalf("loop %d lane %d took no job; want the seeded band, not a one-lane fallback", loop, lane)
					}
				}
			}
			if left := r.pendingQueue(); len(left) != 0 {
				t.Fatalf("queue still holds %v after all loops, want it empty", left)
			}
		})
	}
}

// TestCappedSplitLoopsAfterResumeRunEveryJobOnce pins the one drain cell
// the tests above leave open: a capped (--max-reviews) split schedule
// after a resumed first loop, drained concurrently across loops. The
// resume drain carries no split and no cap, the split drains carry no
// resume, and the capped drains run one loop, so a loop-2 cap or split
// expansion keyed on the resume remainder (or a copy dropped at the cap
// boundary) passed all of them. The expected schedule is the contract,
// expanded here: loop 1 is the resume queue verbatim (the cap never
// recuts it), later loops are order(loop) cut at the cap, each review
// expanded into consecutive split copies. Every (loop, lane, idx, part)
// must be handed exactly once, to its seeded lane, with the band forced:
// loop 3 alone spreads over more than one lane, so a one-lane fallback
// fails here rather than comparing the schedule with itself.
func TestCappedSplitLoopsAfterResumeRunEveryJobOnce(t *testing.T) {
	const jobs = 4
	reviews := []string{"review-00", "review-01", "review-02", "review-03", "review-04"}
	split := map[string]int{"review-01": 3, "review-03": 2}
	// The resume remainder names a split review twice: expanded, loop 1 is
	// six items on lanes 0-3, so the gate question is whether loop 1 hands
	// the copies whole and uncapped, not whether lanes stay alive.
	resume := []string{"review-01", "review-01"}
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.resume = append([]string(nil), resume...) // New copies cfg.ResumeQueue here.
	r.cfg = Config{Jobs: jobs, Reviews: reviews, MaxLoops: 3, MaxReviews: 3, Split: split, ResumeQueue: resume}

	// The contract schedule, built from order() (the one-thread schedule)
	// and the resume rule, never from the queue under test.
	type job struct{ loop, lane, idx, part, parts int }
	expand := func(loopNo int, order []string) []job {
		var want []job
		i := 0
		for _, name := range order {
			parts := max(split[name], 0)
			for part := range max(parts, 1) {
				want = append(want, job{loopNo, i % jobs, i / jobs, part + 1, parts})
				i++
			}
		}
		return want
	}
	// Expectations come from a twin: order() consumes the resume queue, so
	// asking the runner under test for loops 2-3 would answer with the
	// two-item remainder instead of the capped shuffle.
	twin := &Runner{cfg: r.cfg}
	want := expand(1, resume)
	loop3Lanes := map[int]bool{}
	for loopNo := 2; loopNo <= 3; loopNo++ {
		ord := twin.order(loopNo)
		if len(ord) != 3 {
			t.Fatalf("order(%d) = %d reviews, want the cap at 3", loopNo, len(ord))
		}
		expanded := expand(loopNo, ord)
		if loopNo == 3 {
			for _, j := range expanded {
				loop3Lanes[j.lane] = true
			}
		}
		want = append(want, expanded...)
	}
	if len(loop3Lanes) < 2 {
		t.Fatalf("want schedule bands loop 3 over %v lanes, want the banded path over more than one lane", len(loop3Lanes))
	}
	wantSet := make(map[job]int, len(want))
	for _, j := range want {
		wantSet[j]++
	}

	var mu sync.Mutex
	taken := make(map[job]int)
	var wg sync.WaitGroup
	for lane := range jobs {
		wg.Go(func() {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				mu.Lock()
				taken[job{q.loop, q.lane, q.idx, q.part, q.parts}]++
				if q.lane != lane {
					t.Errorf("lane %d was handed lane %d's %s part %d/%d (loop %d)", lane, q.lane, q.review, q.part, q.parts, q.loop)
				}
				mu.Unlock()
				r.settle(q, Result{Review: q.review})
			}
		})
	}
	wg.Wait()
	total := 0
	for j, n := range taken {
		total += n
		if n != 1 {
			t.Fatalf("job %+v handed out %d times, want once", j, n)
		}
		if wantSet[j] != 1 {
			t.Fatalf("job %+v is not in the capped split schedule after the resume loop", j)
		}
	}
	if len(taken) != len(want) || total != len(want) {
		t.Fatalf("handed out %d distinct jobs (%d total), want %d (resume loop + capped loops 2-3)", len(taken), total, len(want))
	}
	for j, n := range wantSet {
		if taken[j] != n {
			t.Fatalf("job %+v handed out %d times, want %d", j, taken[j], n)
		}
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after all loops, want it empty", left)
	}
}

// TestNonpositiveSplitDrainRunsEveryJobOnce pins the drain cell the split
// matrices leave open: a Config built outside parseSplit can carry a zero or
// negative split count, which openNextLocked normalizes to one unsplit copy
// (parts 0, part 1) rather than the raw count. The queue drains above key
// split jobs on positive parts only, so a raw negative reaching the queue
// (parts -3, part 1/-3 in the log lines, the split discriminator inverted)
// passed them. Every (loop, lane, idx) still runs exactly once per loop.
func TestNonpositiveSplitDrainRunsEveryJobOnce(t *testing.T) {
	const jobs, loops = 2, 2
	reviews := []string{"review-00", "review-01"}
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: jobs, Reviews: reviews, MaxLoops: loops,
		Split: map[string]int{"review-00": 0, "review-01": -3}}
	type job struct{ loop, lane, idx, part, parts int }
	var mu sync.Mutex
	taken := make(map[job]int)
	var wg sync.WaitGroup
	for lane := range jobs {
		wg.Go(func() {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				mu.Lock()
				taken[job{q.loop, q.lane, q.idx, q.part, q.parts}]++
				if q.lane != lane {
					t.Errorf("lane %d was handed lane %d's %s (loop %d)", lane, q.lane, q.review, q.loop)
				}
				mu.Unlock()
				r.settle(q, Result{Review: q.review})
			}
		})
	}
	wg.Wait()
	want := loops * len(reviews)
	total := 0
	for j, n := range taken {
		total += n
		if n != 1 {
			t.Fatalf("job %+v handed out %d times, want once", j, n)
		}
		if j.part != 1 || j.parts != 0 {
			t.Fatalf("job %+v: a zero/negative split is one unsplit copy (part 1, parts 0)", j)
		}
		if j.idx != 0 || j.loop < 1 || j.loop > loops {
			t.Fatalf("job %+v is outside the two-loop schedule", j)
		}
	}
	if len(taken) != want || total != want {
		t.Fatalf("handed out %d distinct jobs (%d total), want %d: %v", len(taken), total, want, taken)
	}
	for loop := 1; loop <= loops; loop++ {
		for lane := range jobs {
			found := false
			for j := range taken {
				if j.loop == loop && j.lane == lane {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("loop %d lane %d took no job; want the banded schedule, not a one-lane fallback", loop, lane)
			}
		}
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after all loops, want it empty", left)
	}
}

// TestPutBackDrainRunsEveryJobOnce pins the handed-over cell the drains
// above never take: a lane that took an item and found the run finishing
// puts it back (runLane's second finish check) instead of settling it. The
// sandbox pin checks the queue shape once; no drain runs the put-back item
// to completion, so a put-back that duplicated the item, moved it behind
// its lane successor, or left it in running where Unfinished counts it
// twice passed every drain. Take lane 0's first item, put it back, then
// drain every lane concurrently: the item runs exactly once, ahead of its
// lane successor, and the queue empties.
func TestPutBackDrainRunsEveryJobOnce(t *testing.T) {
	const jobs, loops = 4, 2
	scheduled := []string{"review-00", "review-01", "review-02", "review-03", "review-04", "review-05"}
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: jobs, Reviews: scheduled, MaxLoops: loops}

	first, ok := r.nextFor(context.Background(), 0)
	if !ok {
		t.Fatal("lane 0 took nothing from an opened loop")
	}
	if first.lane != 0 {
		t.Fatalf("lane 0 was handed lane %d's %s", first.lane, first.review)
	}
	r.putBack(first)
	r.pendingMu.Lock()
	if len(r.roll.running) != 0 {
		r.pendingMu.Unlock()
		t.Fatalf("put-back item still in running: %v", r.roll.running)
	}
	r.pendingMu.Unlock()

	type job struct{ loop, lane, idx int }
	var mu sync.Mutex
	taken := make(map[job]int)
	order := make(map[int][]job)
	var wg sync.WaitGroup
	for lane := range jobs {
		wg.Go(func() {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				j := job{q.loop, q.lane, q.idx}
				mu.Lock()
				taken[j]++
				if q.lane != lane {
					t.Errorf("lane %d was handed lane %d's %s (loop %d)", lane, q.lane, q.review, q.loop)
				}
				if lane == 0 && q.loop == first.loop {
					order[lane] = append(order[lane], j)
				}
				mu.Unlock()
				r.settle(q, Result{Review: q.review})
			}
		})
	}
	wg.Wait()
	want := loops * len(scheduled)
	total := 0
	for j, n := range taken {
		total += n
		if n != 1 {
			t.Fatalf("job %+v handed out %d times, want once", j, n)
		}
	}
	if len(taken) != want || total != want {
		t.Fatalf("handed out %d distinct jobs (%d total), want %d: %v", len(taken), total, want, taken)
	}
	seq := order[0]
	if len(seq) == 0 {
		t.Fatal("lane 0 took no loop-1 job after the put-back")
	}
	if seq[0] != (job{first.loop, 0, first.idx}) {
		t.Fatalf("lane 0 loop-1 order after put-back starts %v, want put-back job %+v first", seq, first)
	}
	for lane := range jobs {
		found := false
		for j := range taken {
			if j.loop == 2 && j.lane == lane {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("lane %d took no loop-2 job after the put-back drain", lane)
		}
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after all loops, want it empty", left)
	}
}

// TestSharedQueueDrainRunsEveryJobOnce pins the drain cell the tests
// above leave open: the shared queue, entered on any live resize, where
// nextFor hands the first ready item to whichever lane asks instead of
// each lane taking only its seeded band. Every drain above runs
// non-shared and asserts q.lane == lane, so a shared dispatch that
// dropped a job, handed one out twice, or confined itself to one lane
// (the seeded schedule compared with itself) passed them all. Here the
// seeded schedule is the contract and the taker is free: every
// (loop, lane, idx) runs exactly once, every lane takes work, and two
// lanes take another lane's seeded job, so a fall-back to seeded bands
// fails here rather than passing.
func TestSharedQueueDrainRunsEveryJobOnce(t *testing.T) {
	const jobs, loops = 4, 3
	scheduled := []string{"review-00", "review-01", "review-02", "review-03", "review-04", "review-05", "review-06"}
	// The contract is the one-thread schedule: order(loop) expanded by
	// position modulo Jobs, built here from a twin that never drains.
	twin := &Runner{cfg: Config{Jobs: jobs, Reviews: scheduled, MaxLoops: loops}}
	type job struct{ loop, lane, idx int }
	want := make(map[job]string)
	for loop := 1; loop <= loops; loop++ {
		for pos, name := range twin.order(loop) {
			want[job{loop, pos % jobs, pos / jobs}] = name
		}
	}
	if len(want) != loops*len(scheduled) {
		t.Fatalf("sequential schedule = %d slots, want %d", len(want), loops*len(scheduled))
	}

	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: jobs, Reviews: scheduled, MaxLoops: loops}
	r.workers.shared = true
	var mu sync.Mutex
	taken := make(map[job]int)
	got := make(map[job]string)
	takers := make(map[int]int)
	cross := 0
	var wg sync.WaitGroup
	// Holders wait on release before their first ask, so lane 0 alone
	// opens loop 1 and takes its first job. Lane 0 then holds itself out
	// of loop 1 until the holders drain it, so loop 1's remaining lane-0
	// job can only be taken across bands: the cross assertion below is a
	// scheduling fact, not a race outcome it hopes for.
	release := make(chan struct{})
	for lane := range jobs {
		wg.Go(func() {
			if lane != 0 {
				<-release
			}
			released := lane != 0
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				j := job{q.loop, q.lane, q.idx}
				mu.Lock()
				taken[j]++
				got[j] = q.review
				takers[lane]++
				if q.lane != lane {
					cross++
				}
				if lane == 0 && !released {
					released = true
					close(release)
				}
				mu.Unlock()
				r.settle(q, Result{Review: q.review})
				// Yield after every take: without it the lane the
				// scheduler runs first re-asks before the others wake
				// and takes the whole schedule itself.
				runtime.Gosched()
				// Lane 0 holds out of loop 1 until the holders drain
				// it: its remaining lane-0 job can then only be taken
				// across bands, which is what the cross check below
				// asserts happened.
				// Bound the hold-out by a cross-band take, not a drained
				// loop: if shared dispatch fell back to seeded bands,
				// lane 0's own loop-1 job would wait here forever and
				// the test would hang instead of failing on cross.
				if lane == 0 && q.loop == 1 && q.lane == 0 && q.idx == 0 {
					for spins := 0; spins < 100000; spins++ {
						mu.Lock()
						seen := cross > 0
						mu.Unlock()
						if seen {
							break
						}
						runtime.Gosched()
					}
				}
			}
		})
	}
	wg.Wait()
	total := 0
	for j, n := range taken {
		total += n
		if n != 1 {
			t.Fatalf("job (loop %d, lane %d, slot %d) handed out %d times, want once", j.loop, j.lane, j.idx, n)
		}
		if w, ok := want[j]; !ok || got[j] != w {
			t.Fatalf("job %+v handed out %q, want sequential schedule %q", j, got[j], w)
		}
	}
	if len(taken) != len(want) || total != len(want) {
		t.Fatalf("handed out %d distinct jobs (%d total), want %d", len(taken), total, len(want))
	}
	for lane := range jobs {
		if takers[lane] == 0 {
			t.Fatalf("lane %d took no job on the shared queue; want every lane taking work, not a one-lane fallback", lane)
		}
	}
	if cross < 2 {
		t.Fatalf("%d jobs taken across seeded bands, want at least 2: the shared dispatch never ran", cross)
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after all loops, want it empty", left)
	}
}

// TestShortResumeLoopDoesNotStarveLaterLanes pins the lane exit gate for a
// short handed-over remainder as loop 1: lanes past that remainder must still
// open the next loop, where the full schedule has a slot for them.
func TestShortResumeLoopDoesNotStarveLaterLanes(t *testing.T) {
	const jobs = 4
	scheduled := []string{"review-00", "review-01", "review-02", "review-03", "review-04"}
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.resume = []string{"queued-review"} // New copies cfg.ResumeQueue here.
	r.cfg = Config{Jobs: jobs, Reviews: scheduled, MaxLoops: 2, ResumeQueue: []string{"queued-review"}}
	type job struct{ loop, lane, idx int }
	var mu sync.Mutex
	taken := make(map[job]int)
	var wg sync.WaitGroup
	for lane := range jobs {
		wg.Go(func() {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				mu.Lock()
				taken[job{q.loop, q.lane, q.idx}]++
				if q.lane != lane {
					t.Errorf("lane %d was handed lane %d's %s (loop %d)", lane, q.lane, q.review, q.loop)
				}
				mu.Unlock()
				r.settle(q, Result{Review: q.review})
			}
		})
	}
	wg.Wait()
	want := 1 + len(scheduled)
	total := 0
	for j, n := range taken {
		total += n
		if n != 1 {
			t.Fatalf("job (loop %d, lane %d, slot %d) handed out %d times, want once", j.loop, j.lane, j.idx, n)
		}
		if j.loop == 1 && (j.lane != 0 || j.idx != 0) {
			t.Fatalf("resume-loop job %+v, want the single lane-0 job", j)
		}
	}
	if len(taken) != want || total != want {
		t.Fatalf("handed out %d distinct jobs (%d total), want %d (1 resume + %d loop-2): %v", len(taken), total, want, len(scheduled), taken)
	}
	for lane := range jobs {
		found := false
		for j := range taken {
			if j.loop == 2 && j.lane == lane {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("lane %d took no loop-2 job after the short resume loop", lane)
		}
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after all loops, want it empty", left)
	}
}

// TestDuplicateScheduleDrainRunsEveryJobOnce pins the drain cell the
// drains above leave open: a weighted schedule that names one review
// several times in a loop. Those drains key jobs on distinct names or on
// (loop, lane, idx) with unique reviews, so a queue that retired or
// handed out by name alone -- collapsing the duplicates onto one slot,
// or settling one occurrence against another -- passed them. Every
// (loop, lane, idx) slot of the sequential schedule runs exactly once,
// on its seeded lane, and each loop carries the duplicate count whole.
func TestDuplicateScheduleDrainRunsEveryJobOnce(t *testing.T) {
	const jobs, loops = 4, 2
	reviews := []string{"dup-review", "solo-review", "dup-review", "mid-review", "dup-review"}
	// The contract is the one-thread schedule: order(loop) expanded by
	// position modulo Jobs, built here from a twin that never drains.
	twin := &Runner{cfg: Config{Jobs: jobs, Reviews: reviews, MaxLoops: loops}}
	type job struct{ loop, lane, idx int }
	want := make(map[job]string)
	perLoop := make(map[string]int)
	for _, name := range reviews {
		perLoop[name]++
	}
	for loop := 1; loop <= loops; loop++ {
		for pos, name := range twin.order(loop) {
			want[job{loop, pos % jobs, pos / jobs}] = name
		}
	}
	if len(want) != loops*len(reviews) {
		t.Fatalf("sequential schedule = %d slots, want %d", len(want), loops*len(reviews))
	}

	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: jobs, Reviews: reviews, MaxLoops: loops}
	var mu sync.Mutex
	taken := make(map[job]int)
	got := make(map[job]string)
	var wg sync.WaitGroup
	for lane := range jobs {
		wg.Go(func() {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					return
				}
				mu.Lock()
				taken[job{q.loop, q.lane, q.idx}]++
				got[job{q.loop, q.lane, q.idx}] = q.review
				if q.lane != lane {
					t.Errorf("lane %d was handed lane %d's %s (loop %d)", lane, q.lane, q.review, q.loop)
				}
				mu.Unlock()
				r.settle(q, Result{Review: q.review})
			}
		})
	}
	wg.Wait()

	total := 0
	for j, n := range taken {
		total += n
		if n != 1 {
			t.Fatalf("job (loop %d, lane %d, slot %d) handed out %d times, want once", j.loop, j.lane, j.idx, n)
		}
		if w, ok := want[j]; !ok || got[j] != w {
			t.Fatalf("job %+v handed out %q, want sequential schedule %q", j, got[j], w)
		}
	}
	if len(taken) != len(want) || total != len(want) {
		t.Fatalf("handed out %d distinct jobs (%d total), want %d", len(taken), total, len(want))
	}
	for loop := 1; loop <= loops; loop++ {
		dups := 0
		for j, name := range got {
			if j.loop == loop && name == "dup-review" {
				dups++
			}
		}
		if dups != perLoop["dup-review"] {
			t.Fatalf("loop %d handed out dup-review %d times, want %d", loop, dups, perLoop["dup-review"])
		}
	}
	r.pendingMu.Lock()
	running := len(r.roll.running)
	r.pendingMu.Unlock()
	if running != 0 {
		t.Fatalf("%d jobs still counted running after the drain, want none", running)
	}
	if left := r.pendingQueue(); len(left) != 0 {
		t.Fatalf("queue still holds %v after all loops, want it empty", left)
	}
}

// TestRollingUnfinishedMatchesSequentialSchedule pins the handoff bytes
// the drains above never compare: they take and settle every job and only
// then read Pending, so an Unfinished that dropped a running duplicate,
// read a later loop as the oldest, or left a settled job in the list
// passed them all. Open loop 1 through the banded queue, settle one
// occurrence, and hold jobs in running across lanes: Unfinished and
// Pending must equal the one-thread schedule's loop-1 remainder --
// running occurrences first, then queued in schedule order, duplicates
// whole. With no loop-1 work left they must hand loop 2's remainder whole
// instead, never mixing loops. A lane starting its band one slot late
// (or retiring by name, collapsing the duplicate) fails here.
func TestRollingUnfinishedMatchesSequentialSchedule(t *testing.T) {
	const jobs = 3
	reviews := []string{"dup-review", "solo-review", "dup-review", "mid-review", "tail-review", "last-review"}
	twin := &Runner{cfg: Config{Jobs: jobs, Reviews: reviews, MaxLoops: 2}}
	sched1, sched2 := twin.order(1), twin.order(2)
	if len(sched1) != len(reviews) {
		t.Fatalf("sequential loop-1 schedule %v, want %d reviews", sched1, len(reviews))
	}
	dups := 0
	for _, name := range sched1 {
		if name == "dup-review" {
			dups++
		}
	}
	if dups != 2 {
		t.Fatalf("loop-1 schedule %v, want the duplicate twice", sched1)
	}
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: jobs, Reviews: reviews, MaxLoops: 2}
	held := make([]laneItem, jobs)
	for lane := range jobs {
		q, ok := r.nextFor(context.Background(), lane)
		if !ok {
			t.Fatalf("lane %d took nothing from loop 1", lane)
		}
		if q.review != sched1[lane] {
			t.Fatalf("lane %d band head = %+v, want sequential schedule slot %d (%q) in %v", lane, q, lane, sched1[lane], sched1)
		}
		held[lane] = q
	}
	r.settle(held[0], Result{Review: held[0].review, Status: StatusOK})
	wantPending := append([]string(nil), sched1[jobs:]...)
	wantUnfinished := append([]string{held[1].review, held[2].review}, wantPending...)
	if got := r.unfinished(); !slices.Equal(got, wantUnfinished) {
		t.Fatalf("Unfinished with loop-1 bands held = %v, want running-then-queued sequential remainder %v (schedule %v, held %v)", got, wantUnfinished, sched1, held)
	}
	if got := r.pendingQueue(); !slices.Equal(got, wantPending) {
		t.Fatalf("Pending with loop-1 bands held = %v, want queued-only %v", got, wantPending)
	}
	for _, q := range held[1:] {
		r.settle(q, Result{Review: q.review, Status: StatusOK})
	}
	for lane := range jobs {
		for {
			q, ok := r.nextFor(context.Background(), lane)
			if !ok {
				break
			}
			if q.loop != 1 {
				// This lane exhausted loop 1 and opened loop 2: hand its
				// head back (at its scheduled slot) and stop draining.
				r.putBack(q)
				break
			}
			r.settle(q, Result{Review: q.review, Status: StatusOK})
		}
	}
	if got := r.unfinished(); !slices.Equal(got, sched2) {
		t.Fatalf("Unfinished after loop 1 settled = %v, want loop 2 schedule %v whole (put-back heads at their scheduled slots)", got, sched2)
	}
	head, ok := r.nextFor(context.Background(), 0)
	if !ok || head.review != sched2[0] || head.loop != 2 {
		t.Fatalf("loop-2 head = %+v, %v, want %q from %v", head, ok, sched2[0], sched2)
	}
	want2 := append([]string{head.review}, sched2[1:]...)
	if got := r.unfinished(); !slices.Equal(got, want2) {
		t.Fatalf("Unfinished in loop 2 = %v, want sequential schedule %v", got, want2)
	}
	if got := r.pendingQueue(); !slices.Equal(got, sched2[1:]) {
		t.Fatalf("Pending in loop 2 = %v, want queued %v", got, sched2[1:])
	}
	for lane := 1; lane < jobs; lane++ {
		q, ok := r.nextFor(context.Background(), lane)
		if !ok || q.review != sched2[lane] || q.loop != 2 {
			t.Fatalf("lane %d loop-2 head = %+v, %v, want %q; want every lane banded, not a fallback", lane, q, ok, sched2[lane])
		}
	}
}

// TestNextForBlocksOnlyOnAnEarlierPassOfTheSameReview pins the other two
// cells of the guard predicate in nextFor (review ==, loop <): a running pass
// of a different review, and a running part of the same loop (split copies
// run side by side), must not block, or loops that should overlap serialize
// behind an unrelated lane with no count wrong. The earlier-pass cell is
// TestLaneWaitsForAnEarlierPassOfTheSameReview in rolling_test.go; widening
// to loop <= or dropping the review match would wait here with no job out.
func TestNextForBlocksOnlyOnAnEarlierPassOfTheSameReview(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running laneItem
	}{
		{"different review earlier loop", laneItem{review: "b-review", loop: 1, lane: 1}},
		{"same review same loop split copy", laneItem{review: "a-review", loop: 2, lane: 1, idx: 0, part: 2, parts: 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &Runner{bus: NewBus(), st: &Stats{}}
			want := laneItem{review: "a-review", loop: 2, lane: 0, idx: 1, part: 1, parts: 2}
			r.roll = &rolling{
				queue:   []laneItem{want},
				running: []laneItem{tc.running},
				open:    map[int]*openLoop{1: {left: 1}, 2: {left: 2}}, next: 3,
				wake: make(chan struct{}),
			}
			r.cfg.MaxLoops = 2
			got, ok := r.nextFor(context.Background(), 0)
			if !ok || got != want {
				t.Fatalf("nextFor = %+v, %v, want %+v handed out at once", got, ok, want)
			}
			if len(r.roll.queue) != 0 {
				t.Fatalf("queue = %v, want the wanted item taken", r.roll.queue)
			}
		})
	}
}

// closeLoop saturates through nextLoopNo at the ceiling, like the
// sequential loop: a plain ++ at math.MaxInt wraps the completed count
// negative, and endLoops' Loops()+1 lookup would then open loop MinInt
// rather than the saturated loop it closed.
func TestRollingLoopCountSaturatesAtMaxInt(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}, cfg: Config{Dir: "/repo", Jobs: 2}, roll: newRolling(), loopCount: math.MaxInt}
	r.closeLoop(context.Background(), &openLoop{left: 0})
	if got := r.Loops(); got != math.MaxInt {
		t.Errorf("Loops after closeLoop at MaxInt = %d, want saturated %d (no wrap)", got, math.MaxInt)
	}
	r.endLoops(context.Background())
	if got := r.Loops(); got != math.MaxInt {
		t.Errorf("Loops after endLoops at MaxInt = %d, want %d", got, math.MaxInt)
	}
}
