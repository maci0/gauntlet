// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
)

// The commit step is an agent launch like any other, so its tokens count
// against the run budget: a run that reports reviews alone under-reports
// its spend by every commit launch it made.
func TestCommitStepTokensCountAgainstTheBudget(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in *"commit assistant"*)
  echo '{"usage":{"output_tokens":700}}'
  git add -A
  git commit -qm "work"
  exit 0;;
esac
echo '{"usage":{"output_tokens":100}}'
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit, cfg.Stream, cfg.TokenBudget = true, true, 10000

	r := runQuiet(t, cfg)

	if r.Stats().CommitRuns() != 1 || r.Stats().CommitFails() != 0 {
		t.Fatalf("commit step not run once cleanly: runs=%d fails=%d",
			r.Stats().CommitRuns(), r.Stats().CommitFails())
	}
	if got := r.Stats().Tokens(); got != 800 {
		t.Fatalf("run tally = %d tokens, want 800 (review 100 + commit step 700)", got)
	}
}

// A commit agent that keeps spending past the budget ceiling is stopped, and
// the step fails rather than freeing work it never landed.
func TestReviewCapStopsARunawayCommitStep(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in *"commit assistant"*)
  echo '{"usage":{"output_tokens":4000}}'
  i=0
  while [ $i -lt 300 ]; do
    echo '{"usage":{"output_tokens":4000}}'
    i=$((i+1))
  done
  exit 0;;
esac
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit, cfg.Stream, cfg.TokenBudget = true, true, 1000

	start := time.Now()
	r, events := runRecorded(t, cfg)
	elapsed := time.Since(start)

	// The verdict is the over-budget stop below, read from the log the
	// cap writes when it trips; wall time is only an order-of-magnitude
	// guard (the run timeout is 30s) against a step that never stops,
	// so a loaded host cannot fail an unchanged build for taking
	// longer to reach the same stop.
	if elapsed > 20*time.Second {
		t.Fatalf("the runaway commit step ran for %s, want it stopped well inside its timeout", elapsed)
	}
	t.Logf("runaway commit step stopped after %s (timeout %s)", elapsed, cfg.Timeout)
	if !sawLog(events, "OVER BUDGET") {
		t.Fatal("the run did not say the commit step went over budget")
	}
	if r.Stats().CommitFails() != 1 {
		t.Fatalf("CommitFails = %d, want 1: an over-budget commit attempt is a failed attempt", r.Stats().CommitFails())
	}
}

// TestShortScheduleHandsEveryReviewOnceToItsLane pins the short-batch case
// of the lane split: fewer reviews than lanes, drained concurrently. Each
// review must be handed out exactly once, to its scheduled lane, and every
// other lane must report done without opening a second loop. The lane a
// review lands in is its schedule position modulo Jobs (openNextLocked), so
// the expectation is derived from the schedule itself, not from which
// goroutine asked first; a drain that fell back to one thread would still
// hand out the right names but put them all on lane 0.
func TestShortScheduleHandsEveryReviewOnceToItsLane(t *testing.T) {
	reviews := []string{"aa-review", "ab-review"}
	const jobs = 4
	dir := testRepo(t)

	cfg := seedConfig(t, reviews, []agent.Spec{{Tool: "claude"}}, 42)
	cfg.Dir, cfg.Jobs = dir, jobs
	r, err := New(context.Background(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	sched := r.order(1)
	r.roll, r.cfg.MaxLoops = newRolling(), 1

	got := make([][]string, jobs)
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
				got[lane] = append(got[lane], q.review)
			}
		})
	}
	wg.Wait()

	if len(sched) != len(reviews) {
		t.Fatalf("schedule = %v, want %d reviews", sched, len(reviews))
	}
	for i, name := range sched {
		wantLane := i % jobs
		if !slices.Contains(got[wantLane], name) {
			t.Errorf("lane %d = %v, want %s at slot %d (schedule %v)", wantLane, got[wantLane], name, i, sched)
		}
	}
	for lane := range jobs {
		if lane >= len(sched) && len(got[lane]) != 0 {
			t.Errorf("lane %d beyond the schedule ran %v, want no work", lane, got[lane])
		}
	}
	total := 0
	for _, lane := range got {
		total += len(lane)
	}
	if total != len(reviews) {
		t.Fatalf("%d reviews handed out, want %d: %v", total, len(reviews), got)
	}
	if p := r.Pending(); len(p) != 0 {
		t.Fatalf("pending after drain: %v", p)
	}
}

// Two Stats sharing one run tally count the run once between them: the
// multi-directory ceiling reads the shared total, so each directory's
// results add their tokens once there, a direct add and a seeded reload
// alike, and neither Stats reads the other's rows as its own total.
func TestSharedRunTallyCountsEveryDirectoryOnce(t *testing.T) {
	run := &Tokens{}
	a := NewStats(time.Time{}, run)
	b := NewStats(time.Time{}, run)

	a.Add(Result{Review: "a-review", Status: StatusOK, Tokens: 100})
	b.Add(Result{Review: "b-review", Status: StatusOK, Tokens: 250})
	a.addTokens(50, 0)
	// Seed carries a predecessor's spend onto the same shared tally.
	b.Seed([]Result{{Review: "c-review", Status: StatusOK, Tokens: 400}}, 0, 0)

	const want = 100 + 250 + 50 + 400
	if got := run.Total(); got != want {
		t.Fatalf("shared tally = %d, want %d", got, want)
	}
	if got := a.Tokens(); got != want {
		t.Fatalf("a.Tokens() = %d, want shared %d", got, want)
	}
	if got := b.Tokens(); got != want {
		t.Fatalf("b.Tokens() = %d, want shared %d", got, want)
	}
	// The local folds stay per-directory: a reads back only its own rows.
	if _, _, got, _, _, _ := a.Totals(); got != 150 {
		t.Fatalf("a local tokens = %d, want 150", got)
	}
	if _, _, got, _, _, _ := b.Totals(); got != 650 {
		t.Fatalf("b local tokens = %d, want 650", got)
	}
	// A single-directory Stats (nil tally) still reads its local total.
	solo := NewStats(time.Time{}, nil)
	solo.Add(Result{Review: "s-review", Status: StatusOK, Tokens: 7})
	if got := solo.Tokens(); got != 7 {
		t.Fatalf("solo.Tokens() = %d, want 7", got)
	}
}

// A tally seeded from a handoff at the ceiling in two buckets must not
// wrap negative: Total and Failures feed the persisted review count and
// the exit code, so MaxInt+MaxInt reading -2 reports a run with no
// failures and fewer reviews than it ran. A negative bucket, likewise
// from a corrupt handoff, contributes nothing rather than subtracting.
func TestCountsTotalsSaturateInsteadOfWrapping(t *testing.T) {
	if got := (Counts{OK: math.MaxInt, Fail: math.MaxInt}).Total(); got != math.MaxInt {
		t.Errorf("Total at ceiling = %d, want %d", got, math.MaxInt)
	}
	if got := (Counts{Fail: math.MaxInt, Timeout: math.MaxInt}).Failures(); got != math.MaxInt {
		t.Errorf("Failures at ceiling = %d, want %d", got, math.MaxInt)
	}
	if got := (Counts{Fail: -4, Timeout: 3}).Failures(); got != 3 {
		t.Errorf("Failures with negative bucket = %d, want 3", got)
	}
	if got := (Counts{OK: -5, Fail: 10}).Total(); got != 10 {
		t.Errorf("Total with negative bucket = %d, want 10", got)
	}
	if got, want := (Counts{OK: 1, Fail: 2, Timeout: 3, Skipped: 4, Interrupted: 5, Conflict: 6, Other: 7}).Total(), 28; got != want {
		t.Errorf("Total ordinary = %d, want %d", got, want)
	}
}
