// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// The token budget is read between reviews, so a single launch that keeps
// extending itself is the one spend no ceiling catches: the provider is billed
// for every turn until the timeout kills it. A review that reaches the whole
// budget on its own is stopped, and nothing starts after it.
func TestReviewCapStopsARunawayLaunch(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	// An envelope counter past the budget, then a run of turns that would
	// otherwise keep the launch alive for the whole timeout.
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo '{"usage":{"output_tokens":900}}'
i=0
while [ $i -lt 300 ]; do
  echo '{"usage":{"output_tokens":900}}'
  i=$((i+1))
done`)

	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.Stream, cfg.TokenBudget, cfg.Timeout, cfg.NoSandbox = true, 800, 30*time.Second, true

	// No wall-clock verdict on how fast the cap stops the launch: under
	// -race on a loaded runner a correct stop can take longer than any
	// fixed bound, and a stop at the timeout ends the review the same
	// few events later. The verdicts below are the work counts: a cap
	// that never fires lets the second review start, and a timeout stop
	// never says OVER BUDGET.
	r, events := runRecorded(t, cfg)

	if n := countKind(events, EvReviewStart); n != 1 {
		t.Fatalf("started %d reviews, want 1: the budget stops what starts next", n)
	}
	if c := r.Stats().Counts(); c.Failures() != 1 {
		t.Fatalf("counts: %+v, want one failure", c)
	}
	if !sawLog(events, "OVER BUDGET") {
		t.Fatal("the run did not say the review went over budget")
	}
}

// The cap stops work, so only the provider's own figure may stop it. A model
// that prints a usage-shaped line, whether from a fixture it read or from its
// own invention, is prose like any other and cannot end the review it is in.
// That prose still reaches the run tally the schedule reads between reviews:
// the review that printed it finishes, the next one does not start.
func TestReviewCapIgnoresAFigureTheModelPrinted(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "Total tokens: 900000"
echo "RESULT: changed=0"`)

	cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
	cfg.Stream, cfg.TokenBudget, cfg.NoSandbox = true, 1000, true

	r, events := runRecorded(t, cfg)
	if sawLog(events, "OVER BUDGET") {
		t.Fatal("a figure the model printed stopped the review it was printed in")
	}
	if c := r.Stats().Counts(); c.OK != 1 {
		t.Fatalf("counts: %+v, want the one review that started to finish", c)
	}
	if n := countKind(events, EvReviewEnd); n != 1 {
		t.Fatalf("ended %d reviews, want 1", n)
	}
}

// No budget is no cap: the same runaway runs to its own end, which is what
// every run before the cap did.
func TestReviewCapIsOffWithoutABudget(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo '{"usage":{"output_tokens":900}}'`)

	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.Stream, cfg.TokenBudget, cfg.NoSandbox = true, 0, true

	r, events := runRecorded(t, cfg)
	if sawLog(events, "OVER BUDGET") {
		t.Fatal("a run with no token budget stopped a review anyway")
	}
	if c := r.Stats().Counts(); c.OK != 1 {
		t.Fatalf("counts: %+v, want 1 ok", c)
	}
}

// The cap ends the review and the run takes the number with it: the tokens
// spent before the stop are counted, so the budget is reported as spent
// rather than as untouched.
func TestReviewCapCountsWhatItSpent(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo '{"usage":{"output_tokens":4000}}'
i=0
while [ $i -lt 300 ]; do
  echo '{"usage":{"output_tokens":4000}}'
  i=$((i+1))
done`)

	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.Stream, cfg.TokenBudget, cfg.NoSandbox = true, 1000, true

	r, _ := runRecorded(t, cfg)
	if got := r.Stats().Tokens(); got < 1000 {
		t.Fatalf("run tally = %d tokens, want the stopped review's spend counted", got)
	}
}

// replayReader is a transcriptReader whose Run plays a fixed script of
// readings to onChange, then waits for cancellation: the threaded watcher
// without a transcript file behind it. Final is the inline reading settle
// takes after the launch ends, so the two halves name the same script a
// caller reports inline (usage.report in the launch path) and a caller
// follows on the watcher goroutine.
type replayReader struct {
	script [][2]int
	final  [2]int
}

func (r replayReader) Run(ctx context.Context, onChange func(int, int)) {
	for _, s := range r.script {
		select {
		case <-ctx.Done():
			return
		default:
		}
		onChange(s[0], s[1])
	}
	<-ctx.Done()
}

func (r replayReader) Final() (int, int) { return r.final[0], r.final[1] }

// The watcher goroutine and the inline report settle the same usage: the
// threaded path must produce exactly the inline path's published ticks and
// final counts for the same readings. A report rule changed in one path
// would otherwise stay invisible until a live run under-reports tokens; this
// pins the two against each other, tick for tick.
func TestUsageWatchThreadedMatchesInlineReport(t *testing.T) {
	script := [][2]int{{10, 2}, {5, 9}, {30, 4}, {25, 20}, {0, 0}, {40, 1}}
	final := [2]int{35, 12}

	run := func(threaded bool) ([][2]int, int, int) {
		var published [][2]int
		w := &usageWatch{
			reader:  replayReader{script: script, final: final},
			stop:    func() {},
			publish: func(tokens, thinking int) { published = append(published, [2]int{tokens, thinking}) },
		}
		if threaded {
			ctx, cancel := context.WithCancel(context.Background())
			w.stop = cancel
			w.done.Go(func() { w.reader.Run(ctx, w.report) })
			deadline := time.Now().Add(5 * time.Second)
			for {
				w.mu.Lock()
				best, bestThink := w.best, w.bestThink
				w.mu.Unlock()
				if best == 40 && bestThink == 20 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("threaded watcher never reported the script: best=(%d,%d)", best, bestThink)
				}
				time.Sleep(time.Millisecond)
			}
		} else {
			for _, s := range script {
				w.report(s[0], s[1])
			}
		}
		tokens, thinking := w.settle()
		return published, tokens, thinking
	}

	inlinePub, inlineTok, inlineThink := run(false)
	threadedPub, threadedTok, threadedThink := run(true)

	wantPub := [][2]int{{10, 2}, {10, 9}, {30, 9}, {30, 20}, {40, 20}}
	if len(inlinePub) != len(wantPub) {
		t.Fatalf("inline published = %v, want %v", inlinePub, wantPub)
	}
	for i := range wantPub {
		if inlinePub[i] != wantPub[i] {
			t.Fatalf("inline published[%d] = %v, want %v (all: %v)", i, inlinePub[i], wantPub[i], inlinePub)
		}
	}
	if inlineTok != 40 || inlineThink != 20 {
		t.Fatalf("inline settle = (%d,%d), want (40,20)", inlineTok, inlineThink)
	}
	if len(threadedPub) != len(inlinePub) {
		t.Fatalf("threaded published = %v, want inline %v", threadedPub, inlinePub)
	}
	for i := range inlinePub {
		if threadedPub[i] != inlinePub[i] {
			t.Errorf("threaded published[%d] = %v, want inline %v", i, threadedPub[i], inlinePub[i])
		}
	}
	if threadedTok != inlineTok || threadedThink != inlineThink {
		t.Errorf("threaded settle = (%d,%d), want inline (%d,%d)", threadedTok, threadedThink, inlineTok, inlineThink)
	}
}

// lingeringReader wraps a replayReader and lingers after cancellation the
// way a transcript reader finishing a tail read does, so a settle that
// skipped its join returns while this reader is still up.
type lingeringReader struct {
	base    replayReader
	exited  chan struct{}
	release chan struct{}
}

func (r lingeringReader) Run(ctx context.Context, onChange func(int, int)) {
	<-ctx.Done()
	// Work that outlasts the stop: only a join waits it out. Signalled on
	// a channel the test owns rather than slept over, so the test cannot
	// pass on a fast machine while the reader was merely slow to start
	// its linger, nor need a fixed 200ms tax on every run.
	<-r.release
	close(r.exited)
}

func (r lingeringReader) Final() (int, int) { return r.base.Final() }

// settle joins the watcher goroutine it started: a review that returns
// early still leaves nothing reading its transcript behind it, and a
// second settle (or halt) is safe, because the launch path and the
// deferred halt both reach the join. The watcher here blocks until its
// context ends, so settle returning at all is the join doing its work; a
// settle that skipped the wait would return with the goroutine still up.
func TestUsageWatchSettleJoinsWatcherAndIsIdempotent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		exited := make(chan struct{})
		release := make(chan struct{})
		w := &usageWatch{
			reader:  lingeringReader{base: replayReader{script: nil, final: [2]int{7, 3}}, exited: exited, release: release},
			publish: func(int, int) {},
		}
		w.stop = cancel
		w.done.Go(func() { w.reader.Run(ctx, w.report) })

		// Settle runs in its own goroutine while the reader lingers on
		// release: a settle that skipped the join returns at once, one
		// that joins stays parked until the reader finishes. Parked is
		// decided by quiescence, not by a wall-clock window: under load
		// the settle goroutine may not be scheduled within a fixed
		// window, and the old poll passed a settle that simply had not
		// run yet. synctest's bubble schedules every goroutine until
		// each is durably blocked, so once Wait returns, a join-
		// skipping settle has already returned and a joining settle
		// is parked inside halt.
		type settledResult struct{ tokens, thinking int }
		settled := make(chan settledResult, 1)
		go func() {
			tokens, thinking := w.settle()
			settled <- settledResult{tokens, thinking}
		}()
		synctest.Wait()
		select {
		case r := <-settled:
			t.Fatalf("settle returned (%d,%d) while the watcher was still lingering; the join was skipped", r.tokens, r.thinking)
		default:
		}
		close(release)
		select {
		case r := <-settled:
			if r.tokens != 7 || r.thinking != 3 {
				t.Fatalf("settle = (%d,%d), want the final reading (7,3)", r.tokens, r.thinking)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("settle never returned after the watcher was released")
		}
		// The join has happened: the watcher goroutine ran to its end before
		// settle returned, so nothing can still publish a tick for this review
		// onto whatever runs next.
		select {
		case <-exited:
		default:
			t.Fatal("settle returned before the watcher goroutine exited")
		}
		if tokens, thinking := w.settle(); tokens != 7 || thinking != 3 {
			t.Fatalf("second settle = (%d,%d), want (7,3)", tokens, thinking)
		}
		// halt after settle is the deferred pair in the launch path: cancelling
		// an already-cancelled context and waiting a finished group is a no-op.
		w.halt()
	})
}

// Concurrent reports must publish in the order they raised best: the inline
// launch path and the transcript watcher call report from different
// goroutines, and a tick that overtakes an earlier one reads as a regressed
// (then recovered) counter on the dashboard, which keys lanes by agent.
func TestUsageWatchReportPublishesInOrderUnderConcurrency(t *testing.T) {
	var mu sync.Mutex
	var order []int
	var calls int
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	w := &usageWatch{
		reader: replayReader{},
		stop:   func() {},
		publish: func(tokens, thinking int) {
			mu.Lock()
			calls++
			first := calls == 1
			mu.Unlock()
			if first {
				close(firstStarted)
				<-releaseFirst
			}
			mu.Lock()
			order = append(order, tokens)
			mu.Unlock()
		},
	}
	go w.report(10, 0)
	<-firstStarted
	secondDone := make(chan struct{})
	go func() {
		w.report(20, 0)
		close(secondDone)
	}()
	select {
	case <-secondDone:
		close(releaseFirst)
		mu.Lock()
		got := append([]int(nil), order...)
		mu.Unlock()
		t.Fatalf("second report finished ahead of first publish, order=%v", got)
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseFirst)
	<-secondDone
	mu.Lock()
	defer mu.Unlock()
	if len(order) != 2 || order[0] != 10 || order[1] != 20 {
		t.Fatalf("publish order = %v, want [10 20]", order)
	}
}

// A non-positive retry bound would make the wait negative -- retrying at
// once and logging a negative duration -- instead of clamped to no wait.
func TestBackoffNonPositiveBoundWaitsNothing(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r := &Runner{}
	for _, tc := range []struct{ base, max time.Duration }{
		{-time.Second, 2 * time.Minute},
		{time.Second, -time.Minute},
		{0, 0},
	} {
		setRetryDelays(tc.base, tc.max)
		for _, attempt := range []int{-1, 0, 1, 5} {
			if d := r.backoff("sec-review", attempt); d != 0 {
				t.Errorf("backoff(base=%s, max=%s, attempt=%d) = %s, want 0", tc.base, tc.max, attempt, d)
			}
		}
	}
}

// sawLog reports whether a log line matching sub was published.
func sawLog(events []Event, sub string) bool {
	for _, ev := range events {
		if ev.Kind == EvLog && strings.Contains(ev.Text, sub) {
			return true
		}
	}
	return false
}

// A base large enough that doubling it wraps the Duration ceiling must
// read as the cap, not as the wrapped remainder: the guard must hold at
// every attempt the type admits, not only the small ones the flags allow
// today. The second base is worked so base shifted by 2 wraps to exactly
// 1s, which a sign-and-size guard on a shifted value alone would accept.
func TestBackoffHugeBaseStaysAtCapInsteadOfWrapping(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	const cap2m = 2 * time.Minute
	r := &Runner{cfg: Config{Seed: 1}}
	for _, base := range []time.Duration{
		time.Duration(1) << 62,
		1281023*time.Hour + 53*time.Minute + 38*time.Second + 677387904*time.Nanosecond,
	} {
		setRetryDelays(base, cap2m)
		for attempt := 1; attempt < maxBackoffDoublings; attempt++ {
			if d := r.backoff("sec-review", attempt); d < cap2m/2 || d > cap2m {
				t.Errorf("backoff(base=%s, attempt=%d) = %s, want within [%s, %s] (the cap, jittered)",
					base, attempt, d, cap2m/2, cap2m)
			}
		}
	}
}

// A cap past half the Duration range must still read as the cap: the last
// doubling toward it overflows a plain grown+grown, and the wrapped sum
// would pass as a small grown. An attempt at 32 with a 1ns base is owed
// 2^32ns, not the cap: 32 doublings fit a Duration, so the only honest
// bound is the type's width.
func TestBackoffLargeCapAndBoundAttemptsStayHonest(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r := &Runner{cfg: Config{Seed: 1}}

	hugeCap := time.Duration(9010575328357783639)
	setRetryDelays(time.Duration(4657131523995266014), hugeCap)
	if d := r.backoff("sec-review", 31); d < hugeCap/2 || d > hugeCap {
		t.Errorf("backoff(huge base, huge cap, attempt=31) = %s, want within [%s, %s] (the cap, jittered)",
			d, hugeCap/2, hugeCap)
	}

	setRetryDelays(time.Nanosecond, time.Duration(1)<<62)
	want := time.Duration(1) << 32
	if d := r.backoff("sec-review", 32); d < want/2 || d > want {
		t.Errorf("backoff(1ns, attempt=32) = %s, want within [%s, %s]", d, want/2, want)
	}
}

// Concurrent lanes read the retry delays through backoff while another
// goroutine replaces them: the pair is read and written as one unit, or
// the race detector reports the unsynchronized access. The race detector
// is not the whole assertion: every backoff result must also lie within
// the jittered bound of one of the two delay pairs in force (the pair
// before and the pair being written). A torn read pairing the new 1ms
// base with the old 2m cap (or vice versa) still races only sometimes
// under -race, but it produces a wait outside both pairs' bounds on
// every torn read: attempt 1 with base 1ms owes at most 2ms, with the
// production defaults base 5s owes at most 10s, and neither pair allows
// a wait above 10s at attempt 1. A no-op backoff returning 0 or a
// torn-pair backoff returning minutes therefore fails here even on a
// run without -race, instead of the test passing on while lanes retry
// with a wrong wait.
func TestBackoffConcurrentWithDelayReplacement(t *testing.T) {
	oldBase, oldMax := retryDelays()
	t.Cleanup(func() { setRetryDelays(oldBase, oldMax) })
	// Deliberately set the pre-concurrency pair far from the written
	// pair so a torn read lands outside both bounds visibly.
	setRetryDelays(5*time.Second, 2*time.Minute)
	r := &Runner{cfg: Config{Seed: 1}}
	var wg sync.WaitGroup
	var bad atomic.Int32
	for range 4 {
		wg.Go(func() {
			for range 2000 {
				d := r.backoff("x-review", 1)
				// Attempt 1: base doubled once, jittered to at
				// least half. Pairs in force: (5s, 2m) owes
				// [5s, 10s]; (1ms, 2m) owes [1ms, 2ms]. A
				// result in neither band is a torn pair or a
				// broken backoff.
				inOld := d >= 5*time.Second && d <= 10*time.Second
				inNew := d >= time.Millisecond && d <= 2*time.Millisecond
				if !inOld && !inNew {
					bad.Add(1)
				}
			}
		})
	}
	wg.Go(func() {
		for range 2000 {
			setRetryDelays(time.Millisecond, 2*time.Minute)
		}
	})
	wg.Wait()
	if n := bad.Load(); n != 0 {
		t.Fatalf("%d concurrent backoff results fell outside both delay pairs in force (torn pair or broken backoff)", n)
	}
}

// A saturated line count must not read as an untouched tree: Ins and Del
// each clamp at MaxInt on a sample that hit the line bound, and their sum
// wraps past zero. The in-place skip check tests each side, so saturated
// counts read as the change they are.
func TestLeftTreeAloneRefusesSaturatedCounts(t *testing.T) {
	r := &Runner{cfg: Config{Jobs: 1}}
	for _, res := range []Result{
		{HaveLines: true, Ins: math.MaxInt, Del: 1},
		{HaveLines: true, Ins: 1, Del: math.MaxInt},
		{HaveLines: true, Ins: math.MaxInt, Del: math.MaxInt},
	} {
		if r.leftTreeAlone(context.Background(), nil, res) {
			t.Errorf("leftTreeAlone(%+v) = true, want false: saturated counts are a change", res)
		}
	}
	if !r.leftTreeAlone(context.Background(), nil, Result{HaveLines: true}) {
		t.Error("leftTreeAlone(0 lines) = false, want true")
	}
}
