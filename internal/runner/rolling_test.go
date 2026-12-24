// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// A lane that has finished its part of a loop starts its part of the next one
// without waiting for the other lanes. The slow review only ends once the
// fast one has started its second pass, so a loop that still waited for every
// lane would time the slow review out.
func TestLaneStartsTheNextLoopWhileAnotherLaneIsBusy(t *testing.T) {
	repo := testRepo(t)
	names := []string{"fast-review", "slow-review"}
	set, _ := promptSet(t, names...)
	marks := t.TempDir()
	bin := fakeAgent(t, t.TempDir(), "claude", `
# Both prompts mention both review names (the set lists every review), so
# the last argument cannot tell the passes apart. The lane worktree can:
# the seed search below keeps each review in its own lane in both loops,
# and one lane is the slow one. It waits for the other lane's second pass
# to have started, which the fast lane marks with the second file.
case "$PWD" in
*lane-1*)
	while [ ! -e "`+marks+`/second" ]; do sleep 0.05; done ;;
*)
	if [ -e "`+marks+`/first" ]; then : > "`+marks+`/second"; else : > "`+marks+`/first"; fi ;;
esac
echo "RESULT: no-changes"`)
	cfg := baseConfig(t, repo, set, names, bin)
	cfg.Jobs, cfg.MaxLoops, cfg.Timeout = 2, 2, 20*time.Second

	// A lane's share in a loop is its positions modulo Jobs in that loop's
	// seeded order, so the lane a review runs in depends on the seed. Take a
	// seed whose two orders agree, which keeps each review in its lane in
	// both loops, so the fast lane's second item is the fast review and not
	// the one still running.
	for seed := uint64(1); ; seed++ {
		if seed > 1000 {
			t.Fatal("no seed in 1000 gives both loops the same order")
		}
		cfg.Seed = seed
		probe, err := New(context.Background(), cfg, NewBus())
		if err != nil {
			t.Fatal(err)
		}
		// The lane a review sits in is its position modulo Jobs, so the
		// order alone does not say which lane waits: pin slow-review to
		// lane 1, the lane the fake agent above treats as slow.
		if ord := probe.order(1); slices.Equal(ord, probe.order(2)) && len(ord) == 2 && ord[1] == "slow-review" {
			break
		}
	}

	r, events := runRecorded(t, cfg)
	if c := r.Stats().Counts(); c.OK != 4 || c.Total() != 4 {
		t.Fatalf("counts %+v, want four passes: the second fast pass must not wait for the slow review", c)
	}
	if r.Loops() != 2 {
		t.Errorf("Loops = %d, want 2", r.Loops())
	}
	var ends []int
	for _, ev := range events {
		if ev.Kind == EvLoopEnd {
			ends = append(ends, ev.Loop)
		}
	}
	if !slices.Equal(ends, []int{1, 2}) {
		t.Errorf("loop_end order %v, want 1 then 2", ends)
	}
	if out := gitOut(t, repo, "worktree", "list"); strings.Count(out, "\n") != 0 {
		t.Errorf("lane checkouts were left behind:\n%s", out)
	}
}

// A lane with nothing left in a loop opens the next one early. When the run
// ends before a review of that one starts, it is not a completed loop.
func TestLoopOpenedAheadThatRanNothingIsNotCounted(t *testing.T) {
	repo := testRepo(t)
	names := []string{"a-review", "b-review"}
	set, _ := promptSet(t, names...)
	started, finishing := filepath.Join(t.TempDir(), "started"), filepath.Join(t.TempDir(), "finishing")
	// Lane 0 waits for lane 1's review: the finish would drop one not started.
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$PWD" in
*lane-1*) : > "`+started+`"; while [ ! -e "`+finishing+`" ]; do sleep 0.02; done ;;
*) while [ ! -e "`+started+`" ]; do sleep 0.02; done ;;
esac
echo "RESULT: no-changes"`)
	cfg := baseConfig(t, repo, set, names, bin)
	cfg.Jobs, cfg.MaxLoops, cfg.Timeout = 2, 2, 20*time.Second

	bus := NewBus()
	var r *Runner
	// Two orders that differ leave lane 0 waiting, in loop 2, for the review
	// lane 1 still runs.
	for cfg.Seed = 1; ; cfg.Seed++ {
		var err error
		if r, err = New(t.Context(), cfg, bus); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.order(1), r.order(2)) {
			break
		}
	}
	ch := bus.Subscribe(256)
	ended := make(chan struct{})
	go func() { defer close(ended); defer bus.Close(); r.Run(t.Context()) }()
	var ends []int
	for ev := range ch {
		switch {
		case ev.Kind == EvLoopStart && ev.Loop == 2:
			r.RequestFinish()
			if err := os.WriteFile(finishing, nil, 0o644); err != nil {
				t.Error(err)
			}
		case ev.Kind == EvLoopEnd:
			ends = append(ends, ev.Loop)
		}
	}
	<-ended
	if c := r.Stats().Counts(); c.OK != 2 || c.Total() != 2 {
		t.Fatalf("counts %+v, want the two reviews of loop 1", c)
	}
	if r.Loops() != 1 || !slices.Equal(ends, []int{1}) {
		t.Errorf("Loops = %d, loop_end %v, want only loop 1", r.Loops(), ends)
	}
}

// A canceled run did not finish the loop it was in, in lanes as in place.
func TestCanceledLoopIsNotCounted(t *testing.T) {
	for _, jobs := range []int{1, 2} {
		t.Run(strconv.Itoa(jobs), func(t *testing.T) {
			names := []string{"a-review", "b-review"}
			set, _ := promptSet(t, names...)
			bin := fakeAgent(t, t.TempDir(), "claude", `echo ready; sleep 30`)
			cfg := baseConfig(t, testRepo(t), set, names[:jobs], bin)
			cfg.Jobs = jobs

			bus := NewBus()
			r, err := New(t.Context(), cfg, bus)
			if err != nil {
				t.Fatal(err)
			}
			ch := bus.Subscribe(256)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go func() { defer bus.Close(); r.Run(ctx) }()
			started, ends := 0, 0
			for ev := range ch {
				switch ev.Kind {
				case EvReviewStart:
					if started++; started == jobs {
						cancel()
					}
				case EvLoopEnd:
					ends++
				}
			}
			if c := r.Stats().Counts(); c.Interrupted != jobs || c.Total() != jobs {
				t.Fatalf("counts %+v, want %d interrupted", c, jobs)
			}
			if r.Loops() != 0 || ends != 0 {
				t.Errorf("Loops = %d with %d loop_end, want none", r.Loops(), ends)
			}
		})
	}
}

// A review never runs twice at once across loops: the lane whose next item
// is a review an earlier loop is still running waits for that pass to end.
func TestLaneWaitsForAnEarlierPassOfTheSameReview(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runner{bus: NewBus(), st: &Stats{}}
		earlier := laneItem{review: "a-review", loop: 1, lane: 1}
		later := laneItem{review: "a-review", loop: 2, lane: 0}
		r.roll = &rolling{
			queue: []laneItem{later}, running: []laneItem{earlier},
			open: map[int]*openLoop{1: {left: 1}, 2: {left: 1}}, next: 3,
			wake: make(chan struct{}),
		}
		r.cfg.MaxLoops = 2
		got := make(chan laneItem, 1)
		go func() {
			q, _ := r.nextFor(t.Context(), 0)
			got <- q
		}()
		synctest.Wait()
		select {
		case q := <-got:
			t.Fatalf("lane 0 took %+v while loop 1's pass of it was running", q)
		default:
		}
		r.settle(earlier, Result{Review: "a-review", Status: StatusOK})
		synctest.Wait()
		select {
		case q := <-got:
			if q != later {
				t.Fatalf("lane 0 took %+v, want %+v", q, later)
			}
		default:
			t.Fatal("lane 0 still waits after the earlier pass ended")
		}
	})
}

// A handoff may seed every counter at MaxInt (Seed saturates there), and the
// next increments must saturate too: a bare ++ wraps to MinInt, and the
// summary then reports a negative count of commit steps and failures for
// the run with the most work.
func TestStatsCountersSaturateAtMaxInt(t *testing.T) {
	st := NewStats(time.Now(), nil)
	st.Seed([]Result{{Review: "a-review", Status: StatusFail, Elapsed: time.Second}}, math.MaxInt, math.MaxInt)
	st.addCommitRun()
	st.addCommitFail()
	if got := st.CommitRuns(); got != math.MaxInt {
		t.Errorf("CommitRuns = %d, want %d", got, math.MaxInt)
	}
	if got := st.CommitFails(); got != math.MaxInt {
		t.Errorf("CommitFails = %d, want %d", got, math.MaxInt)
	}
	c := Counts{Fail: math.MaxInt, OK: math.MaxInt}
	c.tally(Result{Status: StatusFail})
	c.tally(Result{Status: StatusOK})
	if c.Fail != math.MaxInt || c.OK != math.MaxInt {
		t.Errorf("tally at MaxInt gave %+v, want both buckets held", c)
	}
	if got := c.Total(); got != math.MaxInt {
		t.Errorf("Total at the ceiling = %d, want %d", got, math.MaxInt)
	}
	st.mu.Lock()
	st.detailDropped = math.MaxInt
	st.timed = math.MaxInt
	st.results = nil
	st.resultsStart = 0
	st.mu.Unlock()
	for range MaxDetailResults + 1 {
		st.mu.Lock()
		st.keepDetail(Result{Review: "b-review"})
		st.mu.Unlock()
	}
	st.mu.Lock()
	gotDropped := st.detailDropped
	st.mu.Unlock()
	if gotDropped != math.MaxInt {
		t.Errorf("DetailDropped after drops at MaxInt = %d, want %d", gotDropped, math.MaxInt)
	}
	st.Add(Result{Review: "c-review", Status: StatusOK, Elapsed: time.Second})
	st.mu.Lock()
	gotTimed := st.timed
	st.mu.Unlock()
	if gotTimed != math.MaxInt {
		t.Errorf("timed after a timed result at MaxInt = %d, want %d", gotTimed, math.MaxInt)
	}
}

// A cancel that reaches git while the workers are set up is no failure of the
// setup: nothing falls back to one checkout, and no landing failed.
func TestCancelWhileWorkersAreSetUpIsNoFailure(t *testing.T) {
	for _, target := range []string{"", "HEAD"} {
		reviews := []string{"a-review", "b-review"}
		set, _ := promptSet(t, reviews...)
		cfg := baseConfig(t, testRepo(t), set, reviews, "/bin/true")
		cfg.Jobs, cfg.JobsTarget = 2, target
		bus := NewBus()
		drain(bus)
		r, err := New(t.Context(), cfg, bus)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan []Event, 1)
		go collect(bus.Subscribe(16), done)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		ended := r.runLanes(ctx, 2)

		bus.Close()
		if said := logText(<-done); !ended || said != "" || r.Stats().CommitFails() != 0 {
			t.Errorf("target %q: the run goes on = %t, commit failures = %d, log:\n%s", target, !ended, r.Stats().CommitFails(), said)
		}
	}
}

// The coordinator starts the workers of a resumed run, and one added to a run
// that is going. A cancel under its git is no failure either.
func TestCancelWhileAWorkerIsAddedIsNoFailure(t *testing.T) {
	repo := testRepo(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	begun := filepath.Join(t.TempDir(), "begun")
	shim := fakeAgent(t, t.TempDir(), "git", fmt.Sprintf(`
for arg; do [ "$arg" != worktree ] || { touch %q; exec sleep 60; }; done
exec %q "$@"`, begun, realGit))
	t.Setenv("PATH", filepath.Dir(shim)+string(os.PathListSeparator)+os.Getenv("PATH"))
	reviews := []string{"a-review", "b-review"}
	set, _ := promptSet(t, reviews...)
	cfg := baseConfig(t, repo, set, reviews, "/bin/true")
	cfg.Jobs, cfg.ResumeQueue = 2, reviews
	cfg.ResumeControls = ControlHandoff{Workers: workersHandoff{Jobs: 2, Slots: []workerHandoff{{Enabled: true}, {Enabled: true}}}}
	bus := NewBus()
	done := make(chan []Event, 1)
	go collect(bus.Subscribe(16), done)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, err := New(ctx, cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	go cancelOnFile(ctx, cancel, begun)

	r.runLanes(ctx, 2)

	bus.Close()
	if _, err := os.Stat(begun); err != nil {
		t.Fatal("no worker was added: the test proved nothing")
	}
	if said := logText(<-done); strings.Contains(said, "Cannot create") {
		t.Errorf("the log says\n%s", said)
	}
}
