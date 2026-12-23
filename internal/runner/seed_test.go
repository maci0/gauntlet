// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// seedConfig builds a runner config whose stochastic choices are fully
// observable: schedule order and agent picks, with no agent ever launched.
func seedConfig(t *testing.T, reviews []string, agents []agent.Spec, seed uint64) Config {
	t.Helper()
	set, _ := promptSet(t, reviews...)
	return Config{
		Dir: t.TempDir(), Set: set, Reviews: reviews,
		Agents: agents, Timeout: time.Second, Jobs: 1,
		RunID: "test", Version: "test", Seed: seed,
	}
}

// TestSeedReplaysScheduleAndPicks pins what the journal's recorded seed is
// good for: two runners with one seed shuffle reviews and sample agents
// identically; a different seed orders them differently.
func TestSeedReplaysScheduleAndPicks(t *testing.T) {
	reviews := []string{
		"aa-review", "ab-review", "ac-review", "ad-review",
		"ae-review", "af-review", "ag-review", "ah-review", "ai-review",
	}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}}

	schedule := func(seed uint64) []string {
		t.Helper()
		r, err := New(context.Background(), seedConfig(t, reviews, agents, seed), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		return r.schedule(1)
	}
	picks := func(seed uint64, n int) []agent.Spec {
		t.Helper()
		r, err := New(context.Background(), seedConfig(t, reviews, agents, seed), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		out := make([]agent.Spec, n)
		for i := range out {
			out[i] = r.pickAgent(reviews[i%len(reviews)], nil)
		}
		return out
	}

	if a, b := schedule(42), schedule(42); !slices.Equal(a, b) {
		t.Fatalf("same seed produced different schedules:\n%v\n%v", a, b)
	}
	if a, b := picks(42, 12), picks(42, 12); !slices.Equal(a, b) {
		t.Fatalf("same seed produced different agent picks:\n%v\n%v", a, b)
	}
	if slices.Equal(schedule(42), schedule(43)) {
		t.Fatal("different seeds produced identical schedules")
	}
	if slices.Equal(picks(42, 12), picks(43, 12)) {
		t.Fatal("different seeds produced identical agent picks")
	}
}

// TestPicksDoNotDependOnDrawOrder pins the property that lets a --jobs > 1
// run replay: sampling review B must not disturb what review A samples, no
// matter how the lanes interleave. A shared random stream would fail this on
// the first swapped call, because the OS scheduler would own the draw order.
func TestPicksDoNotDependOnDrawOrder(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review"}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}}

	build := func() *Runner {
		t.Helper()
		r, err := New(context.Background(), seedConfig(t, reviews, agents, 7), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	r := build()
	aFirst := r.pickAgent(reviews[0], nil)
	bAfterA := r.pickAgent(reviews[1], nil)

	r = build()
	bFirst := r.pickAgent(reviews[1], nil)
	aAfterB := r.pickAgent(reviews[0], nil)

	if aFirst != aAfterB || bFirst != bAfterA {
		t.Fatalf("pick order changed the picks: a %v then b %v, vs b %v then a %v",
			aFirst.Tool, bAfterA.Tool, bFirst.Tool, aAfterB.Tool)
	}

	// An agent excluded for a failed attempt must stay excluded even though
	// the draw key is unchanged.
	exclude := map[agent.Spec]bool{aFirst: true}
	for range 20 {
		if spec := r.pickAgent(reviews[0], exclude); spec == aFirst {
			t.Fatalf("excluded %s was sampled again", aFirst.Tool)
		}
	}
}

// TestLaneSplitReplaysFromTheSeed pins the other half of a --jobs > 1 replay:
// the lane a review runs in is fixed by the seed, not by which lane's
// goroutine pulled from the queue first. Draining the lanes in two different
// orders stands in for the OS scheduler's freedom, and both drains must give
// every lane the same reviews in the same order.
func TestLaneSplitReplaysFromTheSeed(t *testing.T) {
	reviews := []string{
		"aa-review", "ab-review", "ac-review", "ad-review",
		"ae-review", "af-review", "ag-review", "ah-review", "ai-review",
	}
	const jobs = 3
	dir := testRepo(t)

	drain := func(t *testing.T, order []int) [][]string {
		t.Helper()
		cfg := seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, 42)
		cfg.Dir, cfg.Jobs = dir, jobs
		r, err := New(context.Background(), cfg, NewBus())
		if err != nil {
			t.Fatal(err)
		}
		sched := r.order(1)
		r.roll, r.cfg.MaxLoops = newRolling(), 1
		lanes := make([][]string, jobs)
		for _, lane := range order {
			for {
				q, ok := r.nextFor(context.Background(), lane)
				if !ok {
					break
				}
				lanes[lane] = append(lanes[lane], q.review)
			}
		}
		// Lane i ran exactly the schedule's positions i, i+jobs, i+2*jobs, so
		// every review ran once and the handoff queue drained.
		for i := range sched {
			if got := lanes[i%jobs][i/jobs]; got != sched[i] {
				t.Fatalf("lane %d ran %s at slot %d, want %s (schedule %v)",
					i%jobs, got, i/jobs, sched[i], sched)
			}
		}
		if p := r.pendingQueue(); len(p) != 0 {
			t.Fatalf("pending after drain: %v", p)
		}
		return lanes
	}

	straight := drain(t, []int{0, 1, 2})
	scrambled := drain(t, []int{2, 0, 1})
	for lane := range straight {
		if !slices.Equal(straight[lane], scrambled[lane]) {
			t.Fatalf("lane %d differs by drain order:\n%v\n%v",
				lane, straight[lane], scrambled[lane])
		}
	}
	for lane, got := range straight {
		if len(got) == 0 {
			t.Fatalf("lane %d got none of the %d reviews", lane, len(reviews))
		}
	}
}

// TestZeroSeedDerivesFromClock checks the production default: no configured
// seed still resolves to a nonzero effective seed, which the run-start event
// then records. The value must be the clock it was derived from, not merely
// nonzero: a derived seed that ignored the clock (or read it twice) would
// still pass a nonzero check and hand the suggest step and the schedule two
// different seeds, so the recorded seed would not replay the run.
func TestZeroSeedDerivesFromClock(t *testing.T) {
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 123, time.UTC)
	bus := NewBus()
	bus.SetClock(func() time.Time { return stamp })
	r, err := New(context.Background(), seedConfig(t,
		[]string{"aa-review"}, []agent.Spec{{Tool: "claude"}}, 0), bus)
	if err != nil {
		t.Fatal(err)
	}
	if want := uint64(stamp.UnixNano()); r.seed != want {
		t.Fatalf("clock-derived seed = %d, want the frozen clock %d", r.seed, want)
	}
}

// TestZeroSeedUsesInjectedClock pins the clock seam for an unset seed: two
// runners that share one frozen Now derive the same seed, and Unix epoch
// (UnixNano 0) still yields a nonzero seed so 0 keeps meaning "unset".
func TestZeroSeedUsesInjectedClock(t *testing.T) {
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 123, time.UTC)
	bus := NewBus()
	bus.SetClock(func() time.Time { return stamp })

	build := func() *Runner {
		t.Helper()
		r, err := New(context.Background(), seedConfig(t,
			[]string{"aa-review"}, []agent.Spec{{Tool: "claude"}}, 0), bus)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	a, b := build(), build()
	want := uint64(stamp.UnixNano())
	if a.seed != want || b.seed != want {
		t.Fatalf("injected clock seed: %d and %d, want %d", a.seed, b.seed, want)
	}

	epoch := NewBus()
	epoch.SetClock(func() time.Time { return time.Unix(0, 0).UTC() })
	r, err := New(context.Background(), seedConfig(t,
		[]string{"aa-review"}, []agent.Spec{{Tool: "claude"}}, 0), epoch)
	if err != nil {
		t.Fatal(err)
	}
	if r.seed == 0 {
		t.Fatal("epoch clock derived seed 0, which means unset")
	}
}

// TestStackPassKeepsOrdinaryValues pins that stackPass is the plain
// ResumeLoops offset for ordinary values, the property the seeded
// schedule keys its shuffles on.
func TestStackPassKeepsOrdinaryValues(t *testing.T) {
	r := &Runner{cfg: Config{ResumeLoops: 2}}
	if got := r.stackPass(1); got != 3 {
		t.Errorf("stackPass(1) = %d, want 3", got)
	}
	if got := r.stackPass(0); got != 2 {
		t.Errorf("stackPass(0) = %d, want 2", got)
	}
}

// TestCountsAddSaturates pins that merging tallies cannot wrap a bucket
// negative: a handoff-seeded count near the ceiling plus another run's
// tally reported fewer failures than either held alone.
func TestCountsAddSaturates(t *testing.T) {
	c := Counts{Fail: math.MaxInt - 1, OK: 5}
	c.Add(Counts{Fail: 10, OK: math.MaxInt, Timeout: -3})
	if c.Fail != math.MaxInt {
		t.Fatalf("Fail = %d, want saturated %d", c.Fail, math.MaxInt)
	}
	if c.OK != math.MaxInt {
		t.Fatalf("OK = %d, want saturated %d", c.OK, math.MaxInt)
	}
	if c.Timeout != 0 {
		t.Fatalf("Timeout = %d, want 0 (a negative add merges nothing)", c.Timeout)
	}
}

// TestParseUsagePercentRejectsSpaceDecimal pins that a grouping space is
// never read as a decimal separator: "85 5" is not 85.5 (the space sits
// after two digits, so grouped() refused it only because the fraction
// was one digit), and a second decimal mark in the fraction refuses
// rather than leaving the last mark to decide the split.
func TestParseUsagePercentRejectsSpaceDecimal(t *testing.T) {
	for _, in := range []string{"85 5", "85 50", "1\u00a05", "1 23", "85 5,5", "1.2.3", "1,234.5,6"} {
		if got, err := parseUsagePercent(in); err == nil {
			t.Errorf("parseUsagePercent(%q) = %v, want an error", in, got)
		}
	}
	// A grouped whole still reads through its real decimal mark: the
	// space groups "1" and "234", the comma is the fraction's mark, and
	// 1234.5 is refused by the range check, not read as 1.2345.
	for _, in := range []string{"1 234,5", "1,234.5"} {
		if got, err := parseUsagePercent(in); err == nil {
			t.Errorf("parseUsagePercent(%q) = %v, want an error", in, got)
		}
	}
}

// TestElapsedUsesInjectedClock pins that review and loop elapsed, event
// timestamps, and Stats.Start all read Bus.Now, so a frozen clock makes a
// real agent launch report zero elapsed instead of wall time.
func TestElapsedUsesInjectedClock(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Seed = 1
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	bus := NewBus()
	bus.SetClock(func() time.Time { return stamp })
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)
	r := runOn(t, cfg, bus)

	if !r.Stats().Start.Equal(stamp) {
		t.Fatalf("Stats.Start %v, want injected %v", r.Stats().Start, stamp)
	}
	results := r.Stats().Results()
	if len(results) != 1 {
		t.Fatalf("results: %+v", results)
	}
	if results[0].Elapsed != 0 {
		t.Fatalf("result elapsed %s, want 0 under a frozen clock", results[0].Elapsed)
	}
	for _, ev := range <-done {
		if !ev.Time.Equal(stamp) {
			t.Fatalf("%s timestamp %v, want %v", ev.Kind, ev.Time, stamp)
		}
		if (ev.Kind == EvReviewEnd || ev.Kind == EvLoopEnd) && ev.Elapsed != 0 {
			t.Fatalf("%s elapsed %v, want 0 under a frozen clock", ev.Kind, ev.Elapsed)
		}
	}
}

// TestBudgetExhaustedUsesInjectedClock pins that --runtime compares against
// Bus.Now, not wall time: a clock already past the budget must not start a
// review, even though the process has only just launched.
func TestBudgetExhaustedUsesInjectedClock(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Seed = 1
	// Far future so a wall-clock time.Since(Started) is negative and would
	// not exhaust the budget: this test only passes if the check reads Now.
	stamp := time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC)
	cfg.Started = stamp
	cfg.Runtime = time.Second

	bus := NewBus()
	bus.SetClock(func() time.Time { return stamp.Add(2 * time.Second) })
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)
	r := runOn(t, cfg, bus)

	if got := r.Stats().Results(); len(got) != 0 {
		t.Fatalf("budget should prevent reviews, got %+v", got)
	}
	if countKind(<-done, EvReviewStart) != 0 {
		t.Fatal("a review started after the injected clock had spent the budget")
	}
}

// TestScheduleReplaysAcrossAReload pins the property a hot reload needs: a
// successor built from the recorded seed schedules every later loop exactly as
// the uninterrupted run would have. This only holds because each loop's order
// is a keyed draw rather than the next bite of a random stream; a stream would
// restart from its beginning in the successor and diverge from the lineage it
// took over.
func TestScheduleReplaysAcrossAReload(t *testing.T) {
	reviews := []string{
		"aa-review", "ab-review", "ac-review", "ad-review", "ae-review", "af-review",
	}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}}

	// The uninterrupted run: three whole loops in one process.
	r, err := New(context.Background(), seedConfig(t, reviews, agents, 7), NewBus())
	if err != nil {
		t.Fatal(err)
	}
	lineage := [][]string{r.schedule(1), r.schedule(2), r.schedule(3)}

	// The successor takes over mid-loop: loop 1 finishes from the handed-over
	// queue, then its loops 2 and 3 must match the lineage's, not restart the
	// sequence.
	cfg := seedConfig(t, reviews, agents, 7)
	cfg.ResumeQueue = []string{"ad-review"}
	succ, err := New(context.Background(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	if got := succ.schedule(1); !slices.Equal(got, []string{"ad-review"}) {
		t.Fatalf("resume queue was reordered: %v", got)
	}
	for _, l := range []int{2, 3} {
		if got := succ.schedule(l); !slices.Equal(got, lineage[l-1]) {
			t.Fatalf("loop %d: lineage %v, successor %v", l, lineage[l-1], got)
		}
	}
}

func TestScheduleResumesAfterCompletedLoops(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review", "ae-review", "af-review"}
	agents := []agent.Spec{{Tool: "claude"}}
	cfg := seedConfig(t, reviews, agents, 7)
	cfg.MaxReviews = 2
	lineage, err := New(context.Background(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	for _, pending := range [][]string{nil, {"ad-review"}} {
		cfg.ResumeLoops = 2
		cfg.ResumeQueue = pending
		succ, err := New(context.Background(), cfg, NewBus())
		if err != nil {
			t.Fatal(err)
		}
		first := 1
		if len(pending) > 0 {
			if got := succ.schedule(first); !slices.Equal(got, pending) {
				t.Fatalf("resume queue: got %v, want %v", got, pending)
			}
			first++
		}
		for loop := first; loop <= 3; loop++ {
			want := lineage.schedule(cfg.ResumeLoops + loop)
			if got := succ.schedule(loop); !slices.Equal(got, want) {
				t.Fatalf("pending %v, local loop %d: got %v, want %v", pending, loop, got, want)
			}
		}
	}
}

// TestRunStartCarriesTheSeed pins where replayability lives: the run-start
// event records the effective seed, so a journal describes its own rerun.
func TestRunStartCarriesTheSeed(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo ok`)

	bus := NewBus()
	events := bus.Subscribe(64)
	done := make(chan []Event, 1)
	go collect(events, done)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Seed = 99
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(context.Background())
	bus.Close()

	for _, ev := range <-done {
		if ev.Kind != EvRunStart {
			continue
		}
		if ev.Seed != 99 {
			t.Fatalf("run start recorded seed %d, want 99", ev.Seed)
		}
		return
	}
	t.Fatal("no run_start event published")
}

// TestSeededRunReplaysByteForByte is the end-to-end statement of what the seed
// is for: two whole runs of the same tree, with the same seed and the same
// frozen clock, publish the same events in the same order with the same
// fields. Every earlier test in this file checks one draw; this one diffs the
// run. A field that differs names the leak that leaked, so a regression here
// says which source moved rather than only that something did.
func TestSeededRunReplaysByteForByte(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review"}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	// Frozen so the timestamps, the elapsed figures, and the clock-derived
	// values are the same input twice, leaving the seed as the only thing
	// that can make the two runs differ.
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	// One tree and one pair of agent binaries, replayed: the same absolute
	// paths in both recordings, so the recorded dir is compared rather than
	// normalized away, and the fake agent changes nothing, so the second run
	// starts from the state the first one left.
	repo := testRepo(t)
	set, _ := promptSet(t, reviews...)
	dir := t.TempDir()
	bin := map[string]string{
		"claude": fakeAgent(t, dir, "claude", `echo "RESULT: no-changes"`),
		"codex":  fakeAgent(t, dir, "codex", `echo "RESULT: no-changes"`),
	}

	record := func() string {
		cfg := baseConfig(t, repo, set, reviews, bin["claude"])
		cfg.Agents, cfg.Bin, cfg.Seed = agents, bin, 4242
		bus := NewBus()
		bus.SetClock(func() time.Time { return stamp })
		return recordJSONL(t, cfg, bus)
	}

	first, second := record(), record()
	if first != second {
		t.Fatalf("two seeded runs of the same tree disagree, first at:\n%s",
			firstDifference(first, second))
	}
	if !strings.Contains(first, `"review_start"`) {
		t.Fatalf("the recorded run published no reviews, so nothing was compared:\n%s", first)
	}
}

// firstDifference names the first event line the two recordings part ways on
// and says where in each it sits, so a leak is reported as the field that
// moved rather than as two transcripts nobody reads to the end.
func firstDifference(first, second string) string {
	a, b := strings.Split(first, "\n"), strings.Split(second, "\n")
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			return fmt.Sprintf("event %d\nfirst:  %s\nsecond: %s", i+1, a[i], b[i])
		}
	}
	return fmt.Sprintf("the runs differ in length: %d events against %d", len(a), len(b))
}

// recordJSONL runs cfg on bus and returns its events as one JSON line each, so
// two recordings of the same seed compare byte for byte.
func recordJSONL(t *testing.T, cfg Config, bus *Bus) string {
	t.Helper()
	events := bus.Subscribe(4096)
	done := make(chan []Event, 1)
	go collect(events, done)
	runOn(t, cfg, bus)
	var b strings.Builder
	for _, ev := range <-done {
		line, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}

// TestSeededRunReplaysItsRetriesAndLaterLoops extends the byte-for-byte diff to
// the two paths a single sequential loop never reaches: the retry chain, whose
// jitter is a keyed draw and whose pause is the bus's injected wait, and a
// second loop, whose order is a different keyed draw of the same seed. Neither
// is covered by TestSeededRunReplaysByteForByte, which ends with every review
// passing on its first attempt in the one loop it runs: a retry delay read from
// a real timer, or a later loop that scheduled from something other than the
// seed, would leave that test green.
//
// The wait is injected rather than slept through, which is the pairing the seam
// exists for: the same run costs no real seconds, and the stream it records
// carries the same backoff narration, so the replay compares the decision the
// seed made instead of how long the machine took to make it. The frozen Now is
// what keeps every stamp in the two recordings equal.
func TestSeededRunReplaysItsRetriesAndLaterLoops(t *testing.T) {
	reviews := []string{"aa-review", "ab-review"}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)

	// claude never succeeds, so whichever review it draws walks the whole retry
	// chain: the same-agent attempt, then the fallback to codex, which passes.
	dir := t.TempDir()
	bin := map[string]string{
		"claude": fakeAgent(t, dir, "claude", `echo "RESULT: fail"; exit 1`),
		"codex":  fakeAgent(t, dir, "codex", `echo "RESULT: no-changes"`),
	}
	repo := testRepo(t)
	set, _ := promptSet(t, reviews...)

	record := func() string {
		cfg := baseConfig(t, repo, set, reviews, bin["claude"])
		cfg.Agents, cfg.Bin, cfg.Seed = agents, bin, 4242
		cfg.MaxLoops, cfg.Retries = 2, 2
		bus := NewBus()
		bus.SetClock(func() time.Time { return stamp })
		bus.SetSleep(func(context.Context, time.Duration) bool { return true })
		return recordJSONL(t, cfg, bus)
	}

	first, second := record(), record()
	if first != second {
		t.Fatalf("two seeded runs of the same tree disagree, first at:\n%s",
			firstDifference(first, second))
	}
	// The run has to have reached the paths this test is about, or two equal
	// recordings of a run that did nothing would prove nothing.
	for _, want := range []string{`"attempt":2`, `"loop":2`} {
		if !strings.Contains(first, want) {
			t.Fatalf("the recorded run never published %s, so that path went uncompared:\n%s", want, first)
		}
	}
}

// TestStatsParallelLanesMatchSequentialTally is the banded-vs-one-thread
// counterpart of the race pin: lanes Add results concurrently in scheduler
// order, and every reported figure must equal the one-thread run over the
// same results — Counts, Tokens, Totals, ByAgent, Results and Failures
// whole. The integer sums are order-insensitive, so the compare still
// catches a lost or doubled fold under contention, and the ordered lists
// carry the replay contract: the same name on two lanes keys on its
// seed-assigned branch, so insertion order must not leak. The destination
// is pre-filled with noise (cleared by Seed) so a missed fold shows instead
// of reading as zero.
func TestStatsParallelLanesMatchSequentialTally(t *testing.T) {
	agents := []agent.Spec{
		{Tool: "claude"},
		{Tool: "codex", Model: "gpt-5"},
		{Tool: "gemini", Model: "m1", Effort: "high"},
	}
	statuses := []Status{StatusOK, StatusOK, StatusFail, StatusTimeout, StatusSkipped, Status("deferred")}
	laneRows := func(lane int) []Result {
		branch := fmt.Sprintf("gauntlet/run-l1/lane-%d", lane)
		rows := []Result{
			{Review: "aa-review", Agent: agents[lane%len(agents)], Status: StatusOK,
				Tokens: 100 + lane, Thinking: lane, Elapsed: time.Second, Branch: branch,
				Ins: lane, Del: 1, HaveLines: true},
			{Review: "aa-review", Agent: agents[lane%len(agents)], Status: StatusFail,
				Tokens: 7 * lane, Elapsed: 2 * time.Second, Branch: branch, Detail: fmt.Sprintf("lane-%d failed", lane)},
		}
		for i, st := range statuses {
			rows = append(rows, Result{
				Review:   fmt.Sprintf("%s%c-review", string(rune('a'+lane)), rune('a'+i)),
				Agent:    agents[(lane+i)%len(agents)],
				Status:   st,
				Tokens:   10*lane + i,
				Thinking: i,
				Elapsed:  time.Duration(lane+i+1) * time.Second,
			})
		}
		return rows
	}
	const lanes = 4
	want := &Stats{Start: time.Now()}
	for lane := range lanes {
		for _, r := range laneRows(lane) {
			want.Add(r)
		}
	}
	got := &Stats{Start: time.Now()}
	// Noise already dropped from the ring (resultsStart past it), so Seed
	// clearing the detail leaves only what the lanes Add below.
	got.results = []Result{{Review: "noise-review", Status: StatusFail, Tokens: 99999, Agent: agent.Spec{Tool: "noise"}}}
	got.resultsStart = 1
	got.Seed(nil, 0, 0)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for lane := range lanes {
		wg.Go(func() {
			<-start
			for _, r := range laneRows(lane) {
				got.Add(r)
			}
		})
	}
	close(start)
	wg.Wait()

	if got.Counts() != want.Counts() {
		t.Errorf("Counts: parallel %+v, sequential %+v", got.Counts(), want.Counts())
	}
	if got.Tokens() != want.Tokens() {
		t.Errorf("Tokens: parallel %d, sequential %d", got.Tokens(), want.Tokens())
	}
	gIns, gDel, gTok, gTime, gTimed, gLines := got.Totals()
	wIns, wDel, wTok, wTime, wTimed, wLines := want.Totals()
	if gIns != wIns || gDel != wDel || gTok != wTok || gTime != wTime || gTimed != wTimed || gLines != wLines {
		t.Errorf("Totals: parallel (%d,%d,%d,%v,%d,%v), sequential (%d,%d,%d,%v,%d,%v)",
			gIns, gDel, gTok, gTime, gTimed, gLines, wIns, wDel, wTok, wTime, wTimed, wLines)
	}
	if !slices.Equal(got.ByAgent(), want.ByAgent()) {
		t.Errorf("ByAgent differs:\nparallel   %+v\nsequential %+v", got.ByAgent(), want.ByAgent())
	}
	rowsEqual := func(a, b Result) bool {
		return a.Review == b.Review && a.Agent == b.Agent && a.Status == b.Status &&
			a.Branch == b.Branch && a.Tokens == b.Tokens && a.Thinking == b.Thinking &&
			a.Elapsed == b.Elapsed && a.Detail == b.Detail && a.Ins == b.Ins && a.Del == b.Del &&
			a.HaveLines == b.HaveLines
	}
	if !slices.EqualFunc(got.Results(), want.Results(), rowsEqual) {
		t.Errorf("Results differ:\nparallel   %+v\nsequential %+v", got.Results(), want.Results())
	}
	if !slices.EqualFunc(got.Failures(), want.Failures(), rowsEqual) {
		t.Errorf("Failures differ:\nparallel   %+v\nsequential %+v", got.Failures(), want.Failures())
	}
	// Parallel == sequential alone also passes when both sort the same wrong
	// way, so pin the absolute order the contract states: the same-name
	// pairs read in lane order, lane 0 first.
	var wantBranches []string
	for lane := range lanes {
		wantBranches = append(wantBranches, fmt.Sprintf("gauntlet/run-l1/lane-%d", lane),
			fmt.Sprintf("gauntlet/run-l1/lane-%d", lane))
	}
	var gotBranches []string
	for _, r := range got.Results() {
		// The pair rows carry a branch; the empty-branch aa-review from
		// lane 0's status loop sorts ahead of both, as the contract states.
		if r.Branch != "" {
			gotBranches = append(gotBranches, r.Branch)
		}
	}
	if !slices.Equal(gotBranches, wantBranches) {
		t.Fatalf("aa-review rows by branch = %v, want lane order %v",
			gotBranches, wantBranches)
	}
}

// TestSeedClonesOnlyKeptRows pins the clone-skip optimization to the
// clone-everything form it replaced: rows the detail cap discards are never
// cloned, rows it keeps are cloned exactly as before. Mutating a carried row's
// FileNotes after the Seed must not reach the kept copy (sentinel), and
// the dropped count must name every discarded row.
func TestSeedClonesOnlyKeptRows(t *testing.T) {
	const sentinel = "sentinel-note"
	total := MaxDetailResults + 3
	rows := make([]Result, total)
	for i := range rows {
		rows[i] = Result{
			Review: fmt.Sprintf("r%04d-review", i), Status: StatusOK, Tokens: 1,
			FileNotes: []agent.FileNote{{Path: "a.go", Note: fmt.Sprintf("orig-%d", i)}},
		}
	}
	st := &Stats{}
	st.Seed(rows, 0, 0)
	if got := st.DetailDropped(); got != 3 {
		t.Fatalf("DetailDropped = %d, want 3", got)
	}
	kept := st.Results()
	if len(kept) != MaxDetailResults {
		t.Fatalf("kept %d rows, want %d", len(kept), MaxDetailResults)
	}
	for i := range rows {
		rows[i].FileNotes[0].Note = sentinel
	}
	for _, r := range kept {
		if len(r.FileNotes) != 1 || r.FileNotes[0].Note == sentinel {
			t.Fatalf("kept row %q aliases caller notes: %+v", r.Review, r.FileNotes)
		}
	}
	if kept[0].Review != rows[3].Review || kept[len(kept)-1].Review != rows[total-1].Review {
		t.Fatalf("kept window = %q..%q, want %q..%q", kept[0].Review, kept[len(kept)-1].Review,
			rows[3].Review, rows[total-1].Review)
	}
	// Counts fold every carried row, cloned or not.
	if st.Counts().Total() != total {
		t.Fatalf("Counts total = %d, want %d", st.Counts().Total(), total)
	}
}
