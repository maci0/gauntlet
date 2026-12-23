// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"github.com/maci0/gauntlet/internal/gitx"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func applyReviewControl(t *testing.T, r *Runner, action, target, value string) {
	t.Helper()
	if err := r.Control(ControlCommand{Action: action, Target: target, Value: value}); err != nil {
		t.Fatal(err)
	}
}

func TestLiveReviewEditsPreserveResumeOccurrences(t *testing.T) {
	const a, b, c = "code-review", "error-review", "perf-review"
	set, _ := promptSet(t, a, b, c)
	r := &Runner{cfg: Config{Set: set, Reviews: []string{a, b, a}},
		resume: []string{b, a, a}, st: &Stats{}, bus: NewBus()}
	if got := r.Controls().Reviews; len(got) != 3 {
		t.Fatalf("review roster = %v", got)
	}

	applyReviewControl(t, r, "max-reviews", "", "1")
	applyReviewControl(t, r, "review-weight", a, "1")
	applyReviewControl(t, r, "review-enable", c, "")
	r.schedule(1)
	applyReviewControl(t, r, "review-next", a, "")
	applyReviewControl(t, r, "review-skip-once", a, "")
	applyReviewControl(t, r, "review-once", c, "")
	applyReviewControl(t, r, "review-disable", b, "")
	if got := r.pendingQueue(); !slices.Equal(got, []string{a, c}) {
		t.Fatalf("pending = %v, want %v", got, []string{a, c})
	}
	if got := r.order(2); len(got) != 1 || got[0] == b {
		t.Fatalf("second loop did not honor cap and disable: %v", got)
	}
}

func TestLiveSplitRetilesUntouchedGroups(t *testing.T) {
	const review = "code-review"
	r := &Runner{cfg: Config{Jobs: 3, MaxLoops: 2, Reviews: []string{review}, Split: map[string]int{review: 2}},
		st: &Stats{}, bus: NewBus(), roll: newRolling()}
	first, ok := r.nextFor(t.Context(), 0)
	if !ok || first.parts != 2 {
		t.Fatalf("first shard = %+v, ready = %t", first, ok)
	}
	r.pendingMu.Lock()
	_, opened := r.openNextLocked(0)
	r.pendingMu.Unlock()
	if !opened {
		t.Fatal("second loop did not open")
	}

	applyReviewControl(t, r, "review-split", review, "3")
	if got := r.roll.queue; len(got) != 4 || got[0].parts != 2 ||
		got[1].parts != 3 || got[2].parts != 3 || got[3].parts != 3 || r.roll.open[2].left != 3 {
		t.Fatalf("retiled queue = %+v, second loop left = %d", got, r.roll.open[2].left)
	}
	if got := r.unfinished(); !slices.Equal(got, []string{review}) {
		t.Fatalf("split handoff duplicated occurrence: %v", got)
	}
	applyReviewControl(t, r, "review-disable", review, "")
	if got := r.roll.queue; len(got) != 1 || got[0].parts != 2 || r.roll.open[2].left != 0 {
		t.Fatalf("disable affected an in-flight split: %+v", got)
	}
}

// TestLiveSplitResizeHandsEveryGrownShardOnceAcrossLanes pins the
// handed-over cell beside TestLiveSplitRetilesUntouchedGroups: that test
// checks the retiled queue shape single-threaded and never drains it.
// Grow a queued split group 2->3 parts mid-run, then drain every lane
// concurrently over two loops: the grown copies (slot set, part/parts
// renumbered) and every other job run exactly once, whole, on their
// assigned lane, and no loop is left with a stale count.
func TestLiveSplitResizeHandsEveryGrownShardOnceAcrossLanes(t *testing.T) {
	const review = "code-review"
	const jobs = 3
	r := &Runner{cfg: Config{Jobs: jobs, MaxLoops: 2, Reviews: []string{review}, Split: map[string]int{review: 2}},
		st: &Stats{}, bus: NewBus(), roll: newRolling()}
	r.live.lanes = true
	if _, opened := r.openNextLocked(0); !opened {
		t.Fatal("loop did not open")
	}
	applyReviewControl(t, r, "review-split", review, "3")
	r.pendingMu.Lock()
	queue := slices.Clone(r.roll.queue)
	left := r.roll.open[1].left
	r.pendingMu.Unlock()
	if len(queue) != 3 || left != 3 {
		t.Fatalf("grown queue = %v, loop left = %d, want 3 shards", queue, left)
	}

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
				mu.Lock()
				got[lane] = append(got[lane], q)
				mu.Unlock()
				r.settle(q, Result{Review: q.review, Status: StatusOK})
			}
		})
	}
	wg.Wait()

	seen := map[laneItem]int{}
	total := 0
	for lane, items := range got {
		for _, q := range items {
			if q.lane != lane {
				t.Errorf("lane %d was handed lane %d's %s part %d/%d loop %d", lane, q.lane, q.review, q.part, q.parts, q.loop)
			}
			seen[q]++
			total++
		}
	}
	for lane := range jobs {
		if len(got[lane]) == 0 {
			t.Fatalf("grown batch did not spread over %d lanes: %v", jobs, got)
		}
	}
	for _, q := range queue {
		if seen[q] != 1 {
			t.Fatalf("grown shard %+v handed out %d times, want once (all %v)", q, seen[q], got)
		}
	}
	// Loop 2 opens fresh under the live split: three copies, slot 0.
	loop2 := 0
	for q, n := range seen {
		if q.loop == 2 {
			loop2 += n
			if q.slot != 0 || q.parts != 3 || n != 1 {
				t.Fatalf("loop 2 copy %+v handed out %d times, want once, slot 0, parts 3", q, n)
			}
		}
	}
	if want := len(queue) + 3; total != want || loop2 != 3 {
		t.Fatalf("handed out %d jobs (%d in loop 2), want %d grown + 3 loop-2 (%v)", total, loop2, want, got)
	}
	if p := r.pendingQueue(); len(p) != 0 {
		t.Fatalf("pending after batch: %v", p)
	}
}

func TestTimedReviewPauseReleasesQueuedReview(t *testing.T) {
	const a, b = "code-review", "error-review"
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{cfg: Config{Reviews: []string{a, b}}, st: &Stats{}, bus: NewBus()}
		r.setPending([]string{a, b})
		applyReviewControl(t, r, "group-pause-for", "quick", "1s")
		results := make(chan string, 1)
		start := time.Now()
		go func() {
			q, _ := r.takeControlled(t.Context())
			results <- q.review
		}()
		synctest.Wait()
		select {
		case name := <-results:
			t.Fatalf("started %q before timed pause elapsed", name)
		default:
		}
		if name, elapsed := <-results, time.Since(start); name != a || elapsed != time.Second {
			t.Fatalf("first review = %q after %s, want %q after 1s", name, elapsed, a)
		}
	})
}

func TestRollingReviewPauseLeavesOtherLaneWorkReady(t *testing.T) {
	const a, b, c = "code-review", "error-review", "perf-review"
	order := []string{a, c, b}
	r := &Runner{cfg: Config{Jobs: 2, MaxLoops: 1, Reviews: order}, resume: slices.Clone(order),
		st: &Stats{}, bus: NewBus(), roll: newRolling()}
	applyReviewControl(t, r, "review-pause", a, "")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	q, ok := r.nextFor(ctx, 0)
	if !ok || q.review != b {
		t.Fatalf("lane picked %+v, ready = %t, want %q", q, ok, b)
	}
	if got := r.pendingQueue(); !slices.Equal(got, []string{a, c}) {
		t.Fatalf("pending = %v, want %v", got, []string{a, c})
	}
}

func TestWorkerRetiresFromPausedEmptyDispatch(t *testing.T) {
	for _, workerPaused := range []bool{false, true} {
		r := &Runner{cfg: Config{Jobs: 2, MaxLoops: 1}, st: &Stats{}, bus: NewBus(), roll: newRolling()}
		r.roll.next = 2
		r.workers.lanes = []liveWorker{{enabled: true, paused: workerPaused, live: true}}
		applyReviewControl(t, r, "pause", "", "")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		_, ok := r.nextFor(ctx, 0)
		cancel()
		if ok || !r.workers.lanes[0].finished {
			t.Fatalf("worker paused=%t: claimed=%t, worker=%+v", workerPaused, ok, r.workers.lanes[0])
		}
	}
}

func TestDisableLastReviewClosesOpenLoopsWhilePaused(t *testing.T) {
	const name = "code-review"
	r := &Runner{cfg: Config{Jobs: 2, MaxLoops: 2, Reviews: []string{name}},
		st: &Stats{}, bus: NewBus(), roll: newRolling()}
	r.live.lanes = true
	for range 2 {
		if _, opened := r.openNextLocked(0); !opened {
			t.Fatal("loop did not open")
		}
	}
	applyReviewControl(t, r, "pause", "", "")
	applyReviewControl(t, r, "review-disable", name, "")
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, ok := r.nextFor(ctx, 0); ok || r.Loops() != 2 || len(r.roll.open) != 0 {
		t.Fatalf("completed loops = %d, open loops = %d, dispatched = %t", r.Loops(), len(r.roll.open), ok)
	}
}

// A lane with nothing to open must sleep until a control changes that, also
// while unchanged loops are counted. The runtime limit makes every turn of the
// lane's loop read the clock, so the reads count its turns.
func TestIdleLaneSleepsWithEveryReviewDisabledWhileCountingUnchangedLoops(t *testing.T) {
	const name = "code-review"
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		const spinning = 1000
		var reads atomic.Int64
		bus := NewBus()
		bus.SetClock(func() time.Time {
			if reads.Add(1) == spinning {
				cancel()
			}
			return time.Now()
		})
		r := &Runner{cfg: Config{Jobs: 2, MaxLoops: 3, Runtime: time.Hour, Reviews: []string{name}},
			st: &Stats{Start: time.Now()}, bus: bus, roll: newRolling()}
		r.live.lanes = true
		setLive(t, r, "stop-unchanged-loops", "2")
		applyReviewControl(t, r, "review-disable", name, "")

		took := make(chan bool, 1)
		go func() {
			_, ok := r.nextFor(ctx, 0)
			took <- ok
		}()
		synctest.Wait()
		if n := reads.Load(); n >= spinning {
			t.Fatalf("an idle lane read the clock %d times without sleeping", n)
		}
		applyReviewControl(t, r, "review-enable", name, "")
		if !<-took {
			t.Fatal("enabling a review did not wake the lane")
		}
	})
}

func TestRollingLimitsOpenLoopsBehindOutstandingWork(t *testing.T) {
	r := &Runner{cfg: Config{Jobs: 2, Reviews: []string{"code-review"}},
		st: &Stats{}, bus: NewBus(), roll: newRolling()}
	r.live.lanes = true
	for range maxOpenRollingLoops {
		if _, opened := r.openNextLocked(0); !opened {
			t.Fatal("rolling overlap was lost")
		}
	}
	if _, opened := r.openNextLocked(0); opened {
		t.Fatal("opened another loop while the window was full")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	q, ok := r.nextFor(ctx, 0)
	if !ok {
		t.Fatal("did not dispatch from the open window")
	}
	r.settle(q, Result{Review: q.review, Status: StatusOK})
	r.endLoops(ctx)
	if _, opened := r.openNextLocked(0); !opened {
		t.Fatal("closing the oldest loop did not make room")
	}
}

func TestLivePathsRespectLaunchAndFrozenSplitScopes(t *testing.T) {
	const name = "code-review"
	r := &Runner{cfg: Config{Reviews: []string{name}, Paths: []string{"src/", "tests/"}},
		st: &Stats{}, bus: NewBus()}
	if err := r.Control(ControlCommand{Action: "review-paths", Target: name, Value: "."}); err == nil {
		t.Fatal("live paths overrode launch paths")
	}
	r.restoreControls(ControlHandoff{Reviews: map[string]reviewHandoff{name: {Paths: []string{"."}}}})
	if got := r.reviewScope(name, 0, nil); !slices.Equal(got, []string{"src/", "tests/"}) ||
		len(r.live.reviews[name].paths) != 0 {
		t.Fatalf("restored review scope = %v, live paths = %v", got, r.live.reviews[name].paths)
	}

	applyReviewControl(t, r, "review-paths", name, "src/")
	if got := r.reviewScope(name, 0, nil); !slices.Equal(got, []string{"src/"}) {
		t.Fatalf("narrowed launch paths = %v", got)
	}
	applyReviewControl(t, r, "review-paths", name, "")
	r.cfg.Paths = nil
	r.cfg.Jobs = 2
	r.cfg.Split = map[string]int{name: 2}
	r.roll = newRolling()
	first, ok := r.nextFor(t.Context(), 0)
	if !ok || first.parts != 2 {
		t.Fatalf("first shard = %+v, dispatched = %t", first, ok)
	}
	applyReviewControl(t, r, "review-split", name, "0")
	applyReviewControl(t, r, "review-paths", name, "other/")
	r.laneScope = map[int][]string{1: {"shard/"}}
	if got := r.reviewScope(name, 1, &gitx.Worktree{}); !slices.Equal(got, []string{"shard/"}) {
		t.Fatalf("scope of frozen shard = %v", got)
	}
	if got := r.reviewScope(name, 0, nil); !slices.Equal(got, []string{"other/"}) {
		t.Fatalf("scope of future unsplit review = %v", got)
	}
}

func TestReviewNextRejectsDisabledAndExcludedReviews(t *testing.T) {
	const active, disabled, excluded = "code-review", "error-review", "perf-review"
	set, _ := promptSet(t, active, disabled, excluded)
	r := &Runner{cfg: Config{Set: set, Reviews: []string{active, disabled},
		ExcludedReviews: map[string]bool{excluded: true}}, st: &Stats{}, bus: NewBus()}
	r.setPending([]string{active, disabled})
	applyReviewControl(t, r, "review-disable", disabled, "")
	for _, name := range []string{disabled, excluded} {
		if err := r.Control(ControlCommand{Action: "review-next", Target: name}); err == nil {
			t.Fatalf("promoted unavailable review %q", name)
		}
	}
	if got := r.pendingQueue(); !slices.Equal(got, []string{active}) {
		t.Fatalf("pending = %v", got)
	}
}

func TestReviewOnceCanJoinFinalLoopUntilItCloses(t *testing.T) {
	const name = "code-review"
	for _, rolling := range []bool{false, true} {
		t.Run(fmt.Sprint(rolling), func(t *testing.T) {
			r := &Runner{cfg: Config{Jobs: 2, MaxLoops: 1, Reviews: []string{name}}, st: &Stats{}, bus: NewBus()}
			var take func()
			if rolling {
				r.roll = newRolling()
				take = func() {
					q, ok := r.nextFor(t.Context(), 0)
					if !ok || q.review != name || q.loop != 1 {
						t.Fatalf("dispatched %+v, ready = %t", q, ok)
					}
					r.settle(q, Result{Review: name, Status: StatusOK})
				}
				r.workers.shared = true
			} else {
				if !r.waitOpenSequential(t.Context(), 1) {
					t.Fatal("final loop did not open")
				}
				take = func() {
					q, ok := r.takeControlled(t.Context())
					if !ok || q.review != name {
						t.Fatalf("dispatched %+v, ready = %t", q, ok)
					}
					r.recordTaken(Result{Review: name, Status: StatusOK}, q)
				}
			}
			take()
			applyReviewControl(t, r, "review-once", name, "")
			take()
			if rolling {
				r.endLoops(t.Context())
			} else if r.hasPending() {
				t.Fatal("queue still has work")
			}
			if err := r.Control(ControlCommand{Action: "review-once", Target: name}); err == nil {
				t.Fatal("accepted work after the last loop closed")
			}
		})
	}
}

func TestLiveExtraQueueHasAnAdmissionLimit(t *testing.T) {
	const name = "code-review"
	r := &Runner{cfg: Config{Reviews: []string{name}}, st: &Stats{}, bus: NewBus()}
	r.live.once = make([]string, maxPendingControlItems)
	if err := r.Control(ControlCommand{Action: "review-once", Target: name}); err == nil {
		t.Fatal("accepted work after the queue reached the limit")
	}
}

func TestLiveSplitKeepsItsCutUntilTheLastShardSettles(t *testing.T) {
	const name = "code-review"
	r := &Runner{cfg: Config{Jobs: 2, MaxLoops: 1, Reviews: []string{name}, Split: map[string]int{name: 2}},
		st: &Stats{}, bus: NewBus(), roll: newRolling()}
	if _, opened := r.openNextLocked(0); !opened {
		t.Fatal("loop did not open")
	}
	applyReviewControl(t, r, "review-once", name, "")
	for lane := range 2 {
		q, ok := r.nextFor(t.Context(), lane)
		if !ok || q.slot != 0 {
			t.Fatalf("original shard = %+v, dispatched = %t", q, ok)
		}
		r.settle(q, Result{Review: name, Status: StatusOK})
	}
	first, ok := r.nextFor(t.Context(), 0)
	if !ok || first.slot == 0 {
		t.Fatalf("inserted shard = %+v, dispatched = %t", first, ok)
	}
	key := first.splitKey()
	r.splits = map[splitKey]*splitCut{key: landedCut([]string{"a"}, []string{"b"})}
	r.settle(first, Result{Review: name, Status: StatusOK})
	if _, exists := r.splits[key]; !exists {
		t.Fatal("split cut was discarded before the second shard")
	}
	last, ok := r.nextFor(t.Context(), 1)
	if !ok || last.splitKey() != key {
		t.Fatalf("remaining shard = %+v, dispatched = %t", last, ok)
	}
	r.settle(last, Result{Review: name, Status: StatusOK})
	if _, exists := r.splits[key]; exists {
		t.Fatal("finished split retained its cut")
	}
}
