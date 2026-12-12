// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// TestLanesMatchOneThreadResults pins the banded form against the
// one-thread form: the same seeded reviews with the same deterministic
// agent must record the same per-review outcome in either mode. Lane
// narration compares two --jobs runs with each other, so a fault present
// in both lane runs passed it; this comparison is the one that fails when
// the lane split changes which agent a review gets or drops a result.
// The agent prints two PATH notes per review in a fixed order, so the
// FileNotes comparison below pins note order on real bytes, not two
// empty slices.
// Elapsed, Branch and HaveLines are mode state the
// sequential run sets differently by design (only a sole writer can
// attribute line counts, and a landed or unchanged lane review records
// no branch), so they are dropped; events carry the branch a review ran
// on, so the band proof rides on the review_end events. The lane
// side must carry a branch per event and more than one lane must have
// run, or the test compares the one-thread code with itself.
func TestLanesMatchOneThreadResults(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review", "ae-review"}
	repo := testRepo(t)
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `
name=$(echo "$*" | grep -o '[a-z]*-review' | head -1)
echo "PATH: ${name}.go: first note"
echo "PATH: ${name}-two.go: second note"
echo "SUBJECT: fix(${name}): touch ${name}.go"
echo "RESULT: changed=1"`)

	run := func(jobs int) ([]Result, []Event) {
		t.Helper()
		cfg := baseConfig(t, repo, set, reviews, bin)
		cfg.Jobs, cfg.Seed = jobs, 4242
		r, events := runRecorded(t, cfg)
		return r.Stats().Results(), events
	}
	key := func(rs []Result) map[string]Result {
		out := make(map[string]Result, len(rs))
		for _, r := range rs {
			if _, dup := out[r.Review]; dup {
				t.Fatalf("review %q recorded twice", r.Review)
			}
			r.Elapsed, r.Branch, r.HaveLines, r.Ins, r.Del = 0, "", false, 0, 0
			out[r.Review] = r
		}
		return out
	}
	seqResults, _ := run(1)
	seq := key(seqResults)
	laneResults, laneEvents := run(3)
	lanes := key(laneResults)
	if len(seq) != len(reviews) || len(lanes) != len(reviews) {
		t.Fatalf("recorded %d sequential and %d lane results, want %d each", len(seq), len(lanes), len(reviews))
	}
	branches := map[string]bool{}
	for _, name := range reviews {
		got, want := lanes[name], seq[name]
		if got.Agent != want.Agent || got.Status != want.Status || got.ExitCode != want.ExitCode ||
			got.Tokens != want.Tokens || got.Thinking != want.Thinking || got.Subject != want.Subject ||
			!slices.Equal(got.FileNotes, want.FileNotes) {
			t.Errorf("%s lane result %+v differs from the one-thread result %+v", name, got, want)
		}
		wantNotes := []agent.FileNote{{Path: name + ".go", Note: "first note"}, {Path: name + "-two.go", Note: "second note"}}
		if !slices.Equal(got.FileNotes, wantNotes) || !slices.Equal(want.FileNotes, wantNotes) {
			t.Errorf("%s file notes lanes %v / one-thread %v, want %v in printed order", name, got.FileNotes, want.FileNotes, wantNotes)
		}
	}
	for _, ev := range laneEvents {
		if ev.Kind == EvReviewEnd && ev.Review != "" {
			if ev.Branch == "" {
				t.Fatalf("%s ended with no branch: the lanes did not run", ev.Review)
			}
			branches[ev.Branch] = true
		}
	}
	if len(branches) < 2 {
		t.Fatalf("lane reviews ran on %v: want the banded path over more than one lane", branches)
	}
}

// TestLanesMatchOneThreadAcrossLoopsAndShortBatch extends the one-loop
// banded proof above to a rolling run: two loops over fewer reviews than
// lanes, where a lane opens its next loop before the slowest lane finishes
// the current one. The one-loop proof cannot catch a fault only the
// overlap carries (a loop-2 item dealt from loop 1's schedule, a review
// repeated across the overlap, a lane past the short batch exiting before
// loop 2). Results are compared as multisets because Result carries no
// loop number and lane completion order is the scheduler's; the
// (loop, review) pairing is pinned on the review_end events, which carry
// both. The lane side must use more than one branch per loop, or the test
// compares the one-thread code with itself.
func TestLanesMatchOneThreadAcrossLoopsAndShortBatch(t *testing.T) {
	reviews := []string{"aa-review", "ab-review"}
	const loops = 2
	repo := testRepo(t)
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	run := func(jobs int) ([]Result, []Event) {
		t.Helper()
		cfg := baseConfig(t, repo, set, reviews, bin)
		cfg.Jobs, cfg.Seed, cfg.MaxLoops = jobs, 4242, loops
		r, events := runRecorded(t, cfg)
		if r.Loops() != loops {
			t.Fatalf("jobs=%d loops = %d, want %d", jobs, r.Loops(), loops)
		}
		return r.Stats().Results(), events
	}
	strip := func(rs []Result) map[string]int {
		out := map[string]int{}
		for _, r := range rs {
			r.Elapsed, r.Branch, r.HaveLines, r.Ins, r.Del = 0, "", false, 0, 0
			key := strings.Join([]string{r.Review, r.Agent.Tool, string(r.Status), r.Subject}, "\x00")
			out[key]++
		}
		return out
	}
	seqResults, _ := run(1)
	want := strip(seqResults)
	laneResults, laneEvents := run(3)
	got := strip(laneResults)
	if len(got) != len(want) {
		t.Fatalf("lane outcomes %v, want one-thread outcomes %v", got, want)
	}
	for k, n := range want {
		if got[k] != n {
			t.Fatalf("outcome %q recorded %d times in lanes, want %d (one-thread %v)", k, got[k], n, want)
		}
	}
	type loopReview struct {
		loop   int
		review string
	}
	// The seeded schedule each loop deals, from a probe runner with the
	// same seed: lane = position%jobs+1 (Event.Lane is 1-based). A band
	// starting one position late deals the right reviews to the wrong
	// lanes and passes the multiset above, so the assignment itself is
	// pinned per (loop, review).
	probe, err := New(context.Background(), Config{
		Dir: repo, Set: set, Reviews: reviews,
		Agents: []agent.Spec{{Tool: "claude"}}, Seed: 4242, Jobs: 3, MaxLoops: loops,
	}, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	wantLane := map[loopReview]int{}
	for loop := 1; loop <= loops; loop++ {
		for pos, name := range probe.order(loop) {
			wantLane[loopReview{loop, name}] = pos%3 + 1
		}
	}
	ends := map[loopReview]int{}
	branchesPerLoop := map[int]map[string]bool{}
	for _, ev := range laneEvents {
		if ev.Kind != EvReviewEnd || ev.Review == "" {
			continue
		}
		if ev.Branch == "" {
			t.Fatalf("loop %d %s ended with no branch: the lanes did not run", ev.Loop, ev.Review)
		}
		ends[loopReview{ev.Loop, ev.Review}]++
		if want, ok := wantLane[loopReview{ev.Loop, ev.Review}]; ok {
			if ev.Lane != want {
				t.Fatalf("loop %d %s ended on worker %d, want %d", ev.Loop, ev.Review, ev.Lane, want)
			}
			marker := fmt.Sprintf("-lane%d-", want-1)
			if !strings.Contains(ev.Branch, marker) {
				t.Fatalf("loop %d %s ran on branch %q, want lane %d (seeded position %% jobs)", ev.Loop, ev.Review, ev.Branch, want)
			}
		}
		if branchesPerLoop[ev.Loop] == nil {
			branchesPerLoop[ev.Loop] = map[string]bool{}
		}
		branchesPerLoop[ev.Loop][ev.Branch] = true
	}
	for loop := 1; loop <= loops; loop++ {
		for _, name := range reviews {
			if n := ends[loopReview{loop, name}]; n != 1 {
				t.Fatalf("loop %d %s review_end x%d, want once", loop, name, n)
			}
		}
		if len(branchesPerLoop[loop]) < 2 {
			t.Fatalf("loop %d ran on %d lane branch(es), want the banded path over more than one lane with fewer reviews than lanes", loop, len(branchesPerLoop[loop]))
		}
	}
}

// TestLaneNarrationIsAttributable pins what a --jobs run's journal needs to be
// replayable: a line a lane published while running a review names that review
// and that lane. The lanes publish concurrently, so which lane's line lands
// first is the scheduler's choice and a second run of the same seed interleaves
// them differently; the attribution is what a reader sorts by to put the two
// recordings back in the same order. A log line with an empty review cannot be
// placed at all.
func TestLaneNarrationIsAttributable(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review"}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	repo := testRepo(t)
	set, _ := promptSet(t, reviews...)
	dir := t.TempDir()
	bin := map[string]string{
		"claude": fakeAgent(t, dir, "claude", `echo "RESULT: no-changes"`),
		"codex":  fakeAgent(t, dir, "codex", `echo "RESULT: no-changes"`),
	}
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	record := func() []Event {
		t.Helper()
		cfg := baseConfig(t, repo, set, reviews, bin["claude"])
		cfg.Agents, cfg.Bin, cfg.Seed, cfg.Jobs = agents, bin, 4242, 2
		bus := NewBus()
		bus.SetClock(func() time.Time { return stamp })
		events := bus.Subscribe(1024)
		done := make(chan []Event, 1)
		go collect(events, done)
		runOn(t, cfg, bus)
		return <-done
	}

	// Two runs of one seed: same reviews, same agents, same lane assignment.
	// Order is the scheduler's, so the comparison is on the attributed set.
	first, second := record(), record()
	if len(first) == 0 {
		t.Fatal("the recorded run published no events, so nothing was compared")
	}
	names := func(evs []Event) []string {
		out := make([]string, 0, len(evs))
		for _, ev := range evs {
			if ev.Kind != EvLog {
				continue
			}
			if ev.Review == "" || ev.Loop != 1 || ev.Lane < 1 || ev.Lane > 2 {
				t.Fatalf("narration lost review, loop, or worker attribution: %+v", ev)
			}
			out = append(out, ev.Text)
		}
		return out
	}
	firstNames, secondNames := names(first), names(second)
	slices.Sort(firstNames)
	slices.Sort(secondNames)
	if !slices.Equal(firstNames, secondNames) {
		t.Fatalf("two seeded lane runs narrated different work:\nfirst:  %s\nsecond: %s",
			strings.Join(firstNames, "\n"), strings.Join(secondNames, "\n"))
	}
	if len(firstNames) == 0 {
		t.Fatal("the run narrated nothing, so the attribution was never exercised")
	}
	// Every journaled line is JSON a run can be replayed from, so the fields
	// this test reads have to survive the encoding. Checking only `"ev"`
	// passes when the tag is renamed on Review/Text. The journal line still
	// carries a kind, but a replay needs the review, loop, and worker ID
	// to place the text.
	var loggedEv *Event
	for _, ev := range first {
		if ev.Kind == EvLog && ev.Review != "" {
			loggedEv = &ev
			break
		}
	}
	if loggedEv == nil {
		t.Fatal("no attributable log event to encode")
	}
	raw, err := json.Marshal(*loggedEv)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("journal encoding does not decode: %v (%s)", err, raw)
	}
	if decoded["ev"] != string(loggedEv.Kind) || decoded["review"] != loggedEv.Review || decoded["text"] != loggedEv.Text ||
		decoded["loop"] != float64(loggedEv.Loop) || decoded["lane"] != float64(loggedEv.Lane) {
		t.Fatalf("journal encoding lost attribution from %+v: %s", loggedEv, raw)
	}
}

// TestLaneExitWidthCoversEverySplitLoop pins the lane exit gate as a
// widest-loop bound: with --max-reviews 1 and two split reviews of unlike
// widths, every loop holds exactly one of them, so lanes up to the widest
// split (11 items) must stay alive, and the width must not depend on map
// order. A gate taken from one split value strands the lanes a later loop
// would have used, and the stranded lanes' copies never run.
func TestLaneExitWidthCoversEverySplitLoop(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review"}
	split := map[string]int{"aa-review": 2, "ab-review": 11, "ac-review": 3}
	r, err := New(context.Background(), seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, 7), NewBus())
	if err != nil {
		t.Fatal(err)
	}
	r.cfg.MaxReviews, r.cfg.Split = 1, split
	// The widest single-review loop the cap can leave is 11 items.
	for range 50 {
		if got := r.laneExitWidth(); got != 11 {
			t.Fatalf("laneExitWidth = %d, want 11 (widest split loop)", got)
		}
	}
	// The resume remainder expands by parts too: two copies of the 11-wide
	// review are 22 items, as lane 21's slot in that loop is real.
	r.resume = []string{"ab-review", "ab-review"}
	if got := r.laneExitWidth(); got != 22 {
		t.Fatalf("laneExitWidth with split resume = %d, want 22", got)
	}
}

// TestNextForDoesNotSelfDeadlock pins the lock contract nextFor and
// openNextLocked share: nextFor holds pendingMu while opening a loop, so
// the exit gate it consults must not re-acquire that mutex. A re-acquiring
// gate parked every lane on its first loop open; the timeout turns that
// park into a failure instead of a hung suite.
func TestNextForDoesNotSelfDeadlock(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}, roll: newRolling()}
	r.cfg = Config{Jobs: 2, Reviews: []string{"a-review", "b-review"}, MaxLoops: 1}
	done := make(chan struct{})
	go func() {
		defer close(done)
		q, ok := r.nextFor(context.Background(), 0)
		if !ok || q.review == "" {
			t.Errorf("nextFor = %+v, %v, want lane 0's first job", q, ok)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("nextFor self-deadlocked opening its first loop")
	}
}

// TestNextForParkedLaneExitsOnStopAndFinish pins the wake half of the
// same-review wait in nextFor: a lane parked while an earlier loop's pass
// of its next review is still running must leave with no job when a stop
// or finish is requested, not stay parked until that pass settles. The
// settle wake is pinned in rolling_test.go; this is the other wake the
// parked select waits on (RequestStop/RequestFinish close roll.wake under
// pendingMu), and the drains above never park a lane this way because
// they settle every take. Dropping the soft/finish exit at the top of
// nextFor, or a RequestStop that stored without waking, keeps every
// drain green while a real stop hangs the parked lane until the earlier
// pass ends.
func TestNextForParkedLaneExitsOnStopAndFinish(t *testing.T) {
	earlier := laneItem{review: "a-review", loop: 1, lane: 1}
	later := laneItem{review: "a-review", loop: 2, lane: 0}
	for _, tc := range []struct {
		name string
		stop func(r *Runner)
	}{
		{"stop", func(r *Runner) { r.RequestStop() }},
		{"finish", func(r *Runner) { r.RequestFinish() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := &Runner{bus: NewBus(), st: &Stats{}}
				r.roll = &rolling{
					queue: []laneItem{later}, running: []laneItem{earlier},
					open: map[int]*openLoop{1: {left: 1}, 2: {left: 1}}, next: 3,
					wake: make(chan struct{}),
				}
				r.cfg.MaxLoops = 2
				got := make(chan bool, 1)
				go func() {
					_, ok := r.nextFor(t.Context(), 0)
					got <- ok
				}()
				synctest.Wait()
				select {
				case ok := <-got:
					t.Fatalf("lane 0 returned ok=%v while loop 1's pass was running and no stop was requested", ok)
				default:
				}
				tc.stop(r)
				synctest.Wait()
				select {
				case ok := <-got:
					if ok {
						t.Fatal("parked lane 0 was handed its job after the stop request")
					}
				default:
					t.Fatal("parked lane 0 did not exit on the stop request")
				}
				// The job it refused stays queued for a successor, once.
				r.pendingMu.Lock()
				queued := append([]laneItem(nil), r.roll.queue...)
				r.pendingMu.Unlock()
				if len(queued) != 1 || queued[0] != later {
					t.Fatalf("queue after parked exit = %v, want [%+v] once", queued, later)
				}
			})
		})
	}
}

// TestRollingLanesHandSplitPartsOnceAcrossLoops pins the --split queue
// contract across overlapping loops: every expanded copy of every loop is
// handed exactly once, whole (loop, lane, idx, part, parts) against the
// seeded schedule per loop. The one-loop split drain cannot catch a loop
// boundary fault (loop 2 dealt from loop 1's schedule, idx restarted on
// the wrong loop, a copy repeated across the overlap), and the multi-loop
// banded proof carries no split, so its per-(loop, review) check passes
// with part/parts/idx wrong. The band must be forced: a one-lane fallback
// hands the right names to lane 0 and fails here.
func TestRollingLanesHandSplitPartsOnceAcrossLoops(t *testing.T) {
	const jobs = 3
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review"}
	split := map[string]int{"ab-review": 3, "ad-review": 2}
	const loops = 3
	twin := func() *Runner {
		r, err := New(context.Background(), seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, 42), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		r.cfg.Jobs, r.cfg.MaxLoops, r.cfg.Split = jobs, loops, split
		return r
	}
	expand := func(sched []string, loop int) []laneItem {
		out := []laneItem{}
		i := 0
		for _, name := range sched {
			parts := split[name]
			for part := range max(parts, 1) {
				out = append(out, laneItem{review: name, loop: loop, lane: i % jobs, idx: i / jobs, part: part + 1, parts: parts})
				i++
			}
		}
		return out
	}
	want := map[laneItem]int{}
	wantTotal := 0
	probe := twin()
	for loop := 1; loop <= loops; loop++ {
		for _, q := range expand(probe.order(loop), loop) {
			want[q]++
			wantTotal++
		}
	}
	if wantTotal != 3*(len(reviews)+3) {
		t.Fatalf("expanded schedule = %d jobs over %d loops, want %d", wantTotal, loops, 3*(len(reviews)+3))
	}
	r := twin()
	r.roll = newRolling()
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
					t.Errorf("lane %d was handed lane %d's %s part %d/%d loop %d", lane, q.lane, q.review, q.part, q.parts, q.loop)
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
	for lane := range jobs {
		if len(got[lane]) == 0 {
			t.Errorf("lane %d got no job; want the multi-loop split batch spread over %d lanes", lane, jobs)
		}
		perLoop := map[int][]laneItem{}
		for _, q := range got[lane] {
			seen[q]++
			total++
			perLoop[q.loop] = append(perLoop[q.loop], q)
			if q.parts > 0 && (q.part < 1 || q.part > q.parts) {
				t.Errorf("split job %+v part out of 1..%d", q, q.parts)
			}
		}
		for loop, items := range perLoop {
			for slot, q := range items {
				if q.idx != slot {
					t.Errorf("lane %d loop %d item %d idx = %d, want %d (%+v)", lane, loop, slot, q.idx, slot, q)
				}
			}
		}
	}
	if total != wantTotal {
		t.Fatalf("%d jobs handed out, want %d", total, wantTotal)
	}
	for q, n := range seen {
		if n != 1 {
			t.Fatalf("job %+v handed out %d times, want once", q, n)
		}
		if want[q] != 1 {
			t.Errorf("job %+v not in the seeded expanded schedule", q)
		}
	}
	for q := range want {
		if seen[q] != 1 {
			t.Fatalf("scheduled job %+v never handed out", q)
		}
	}
	if p := r.pendingQueue(); len(p) != 0 {
		t.Fatalf("pending after drain: %v", p)
	}
}

func TestContainsFoldMatchesMayCarry(t *testing.T) {
	for _, s := range []string{"prompt token count: 50", "Total Tokens: 120", "ToKeN used: 12", "tOkEn count: 3", "", "running review", "checking TOKENs here", "no match", "oken", "OKEN", "oKeN"} {
		old := agent.MayCarryUsage(s)
		nw := containsFoldASCII(s, "oken")
		if old != nw {
			t.Errorf("%q old=%v new=%v", s, old, nw)
		}
	}
}

var foldSinkB bool

// BenchmarkContainsFoldASCII times the live usage probe's cost
// classes as sub-benchmarks, never pooled. A line with no "oken" walks
// the whole string gating on the needle's first byte; a line carrying
// it — the handful per run that proceed to ParseUsage — stops at the
// hit and takes the inner compare. Timing only the miss let the hit
// class regress unseen, and a gate that stopped searching still
// returns the miss benchmark's false, so its sink alone proved
// nothing. Each class is therefore pinned to its expected result
// before the timer and the sink is read back and checked every
// iteration, matching BenchmarkClosest in internal/fuzzy: the
// compiler cannot prove the value dead, and a gate that stops finding
// the hit fails inside the loop rather than reporting the dropped
// work as a speed-up. The compare is charged to the loop, so no
// per-iteration Fatalf formats.
//
// Three classes, one per arm a narrowed gate could lose unseen: the
// miss (lowercase 'o' gates that fail the inner compare, then the
// walk), the lowercase hit (the gate's lowercase arm plus the inner
// compare), and the uppercase hit (the gate's upper-case arm plus the
// inner compare's fold of 'K', 'E', 'N'). "Total Tokens: 120" reaches
// its hit through lowercase 'o' in "Tokens", so as the only hit
// class it never exercised the upper-case arm: deleting that arm
// still passed hit and miss while every "TOKEN" line went unseen by
// the live probe. The uppercase class is the packed form "OKENS"
// would need a longer needle to time, so "OKEN used: 12" — the whole
// needle uppercase, hit at the first position — times that arm.
func BenchmarkContainsFoldASCII(b *testing.B) {
	for _, tc := range []struct {
		name string
		line string
		want bool
	}{
		{name: "miss", line: "running the review across all of the scheduled prompts now", want: false},
		{name: "hit", line: "Total Tokens: 120", want: true},
		{name: "hit_upper", line: "OKEN used: 12", want: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			if got := containsFoldASCII(tc.line, "oken"); got != tc.want {
				b.Fatalf("containsFoldASCII(%q) = %v, want %v", tc.line, got, tc.want)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				foldSinkB = containsFoldASCII(tc.line, "oken")
				if foldSinkB != tc.want {
					b.Fatalf("containsFoldASCII(%q) = %v, want %v", tc.line, foldSinkB, tc.want)
				}
			}
			b.StopTimer()
			if foldSinkB != tc.want {
				b.Fatalf("containsFoldASCII(%q) = %v, want %v", tc.line, foldSinkB, tc.want)
			}
		})
	}
}

// TestContainsFoldASCIIKelvinDivergence pins the documented divergence
// between the allocation-free live probe and its reference: the Kelvin
// sign (U+212A) folds to k for MayCarryUsage, and for ParseUsage's byte
// scan so the final tail parse recovers the count, but containsFoldASCII
// gates on the ASCII first byte and misses it. The loss is a display-only
// live-rate miss (see the observe comment in exec.go); pinning both sides
// fails if either copy drifts.
func TestContainsFoldASCIIKelvinDivergence(t *testing.T) {
	for _, s := range []string{"TO\u212aEN used: 12"} {
		if !agent.MayCarryUsage(s) {
			t.Errorf("%q: MayCarryUsage = false, want true", s)
		}
		if containsFoldASCII(s, "oken") {
			t.Errorf("%q: containsFoldASCII = true, want false", s)
		}
	}
}

func TestWorkerOutputKeepsItsLaneAndLoopAcrossAttempts(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	repo := testRepo(t)
	reviews := []string{"a-review", "b-review"}
	set, _ := promptSet(t, reviews...)
	attempts := t.TempDir()
	binDir := t.TempDir()
	body := `
branch=$(git symbolic-ref --short HEAD) || exit 5
key=$(printf '%s' "$branch" | tr / _)
counter="` + attempts + `/$key"
echo x >> "$counter" || exit 6
try=$(wc -l < "$counter")
printf 'worker output %s\n' "$branch"
if [ "$try" -lt 3 ]; then exit 1; fi
echo "RESULT: no-changes"`
	claude := fakeAgent(t, binDir, "claude", body)
	codex := fakeAgent(t, binDir, "codex", body)
	cfg := baseConfig(t, repo, set, reviews, claude)
	cfg.Jobs, cfg.MaxLoops, cfg.Retries = 2, 2, 1
	cfg.Agents = []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	cfg.Bin["codex"] = codex
	r, events := runRecorded(t, cfg)
	if counts := r.Stats().Counts(); counts.OK != 4 || counts.Total() != 4 {
		t.Fatalf("expected both workers to finish both loops after retrying: %+v", counts)
	}

	type workerPass struct{ loop, lane int }
	starts := make(map[workerPass][]Event)
	outputs := make(map[workerPass][]Event)
	for _, ev := range events {
		pass := workerPass{loop: ev.Loop, lane: ev.Lane}
		switch {
		case ev.Kind == EvReviewStart:
			starts[pass] = append(starts[pass], ev)
		case ev.Kind == EvOutput && strings.HasPrefix(ev.Text, "worker output "):
			outputs[pass] = append(outputs[pass], ev)
		}
	}
	if len(starts) != 4 || len(outputs) != 4 {
		t.Fatalf("expected starts and output for two workers in two loops, got starts %v and output %v", starts, outputs)
	}
	for loop := 1; loop <= 2; loop++ {
		for lane := 1; lane <= 2; lane++ {
			pass := workerPass{loop, lane}
			launches, lines := starts[pass], outputs[pass]
			if len(launches) != 3 || len(lines) != 3 {
				t.Fatalf("worker %d loop %d: got %d starts and %d lines, want one of each per attempt", lane, loop, len(launches), len(lines))
			}
			if launches[0].Agent != launches[1].Agent || launches[1].Agent == launches[2].Agent {
				t.Fatalf("worker %d loop %d did not exercise same-agent retry followed by fallback: %v", lane, loop, launches)
			}
			for i, launch := range launches {
				branchTag := fmt.Sprintf("-l%d-lane%d-", loop, lane-1)
				if launch.Attempt != i+1 || !strings.Contains(launch.Branch, branchTag) {
					t.Fatalf("attempt sequence or zero-based worktree branch changed: %+v", launch)
				}
				if ev := lines[i]; ev.Review != launch.Review || ev.Agent != launch.Agent || ev.Text != "worker output "+launch.Branch {
					t.Fatalf("output %+v does not match launch %+v", ev, launch)
				}
			}
		}
	}
}

func TestSequentialReviewOutputKeepsLoopAndLaneZero(t *testing.T) {
	repo := testRepo(t)
	reviews := []string{"a-review"}
	set, _ := promptSet(t, reviews...)
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "sequential output"`)
	cfg := baseConfig(t, repo, set, reviews, bin)
	cfg.MaxLoops = 2
	_, events := runRecorded(t, cfg)

	var loops []int
	for _, ev := range events {
		if ev.Kind == EvOutput && ev.Text == "sequential output" {
			if ev.Lane != 0 {
				t.Fatalf("sequential output has worker lane %d", ev.Lane)
			}
			loops = append(loops, ev.Loop)
		}
	}
	if !slices.Equal(loops, []int{1, 2}) {
		t.Fatalf("sequential output came from loops %v, want [1, 2]", loops)
	}
}
