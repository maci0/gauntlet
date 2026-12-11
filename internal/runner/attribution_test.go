// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// TestLanesMatchOneThreadResults pins the banded form against the
// one-thread form: the same seeded reviews with the same deterministic
// agent must record the same per-review outcome in either mode. Lane
// narration compares two --jobs runs with each other, so a fault present
// in both lane runs passed it; this comparison is the one that fails when
// the lane split changes which agent a review gets or drops a result.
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
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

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
			// EvReviewEnd carries no lane; the branch names it
			// (`<tag>-lane<idx>-<slot>`), which is the lane's own record.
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
		bus.Now = func() time.Time { return stamp }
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
			if ev.Review == "" {
				t.Fatalf("a lane published narration naming no review, so a replay cannot place it: %q", ev.Text)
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
	// carries a kind, but a replay reading ev/review/text loses the
	// attribution this test exists to pin. Decode the marshalled form and
	// compare all three fields, so a rename on any one fails here.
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
	if decoded["ev"] != string(loggedEv.Kind) || decoded["review"] != loggedEv.Review || decoded["text"] != loggedEv.Text {
		t.Fatalf("journal encoding changed attribution: %s, want ev=%q review=%q text=%q",
			raw, loggedEv.Kind, loggedEv.Review, loggedEv.Text)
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
