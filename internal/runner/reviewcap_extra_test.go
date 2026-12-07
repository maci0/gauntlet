// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"
	"time"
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

// A launch that reaches the whole budget on its own is stopped wherever it
// runs: a commit agent that keeps spending past the ceiling is stopped and
// the step fails rather than freeing the work it never landed.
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

	if elapsed > 20*time.Second {
		t.Fatalf("the runaway commit step ran for %s, want it stopped well inside its timeout", elapsed)
	}
	if !sawLog(events, "OVER BUDGET") {
		t.Fatal("the run did not say the commit step went over budget")
	}
	if r.Stats().CommitFails() != 1 {
		t.Fatalf("CommitFails = %d, want 1: an over-budget commit attempt is a failed attempt", r.Stats().CommitFails())
	}
}
