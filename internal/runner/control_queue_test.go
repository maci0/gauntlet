// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"slices"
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
	if got := r.Pending(); !slices.Equal(got, []string{a, c}) {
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
	if got := r.Unfinished(); !slices.Equal(got, []string{review}) {
		t.Fatalf("split handoff duplicated occurrence: %v", got)
	}
	applyReviewControl(t, r, "review-disable", review, "")
	if got := r.roll.queue; len(got) != 1 || got[0].parts != 2 || r.roll.open[2].left != 0 {
		t.Fatalf("disable affected an in-flight split: %+v", got)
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
	if got := r.Pending(); !slices.Equal(got, []string{a, c}) {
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
