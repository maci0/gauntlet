// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"
)

// A review whose agent prints the skip line the suffix asks for, and changes
// nothing, is recorded as skipped with the agent's reason. It is not a pass
// and not a failure: the grid, the journal, and the exit code all read the
// status. Sequential and lane runs agree.
func TestAgentDeclaredSkipIsRecordedAsSkipped(t *testing.T) {
	bin := fakeAgent(t, t.TempDir(), "claude",
		`echo "looking"; echo "RESULT: skipped (no charts in this tree)"`)
	for _, jobs := range []int{1, 2} {
		repo := testRepo(t)
		set, _ := promptSet(t, "helm-review")
		cfg := baseConfig(t, repo, set, []string{"helm-review"}, bin)
		cfg.Jobs = jobs
		r, events := runRecorded(t, cfg)

		results := r.Stats().Results()
		if len(results) != 1 || results[0].Status != StatusSkipped ||
			results[0].Detail != "no charts in this tree" || results[0].ExitCode != 0 {
			t.Fatalf("jobs=%d: results %+v, want one skipped result carrying the agent's reason", jobs, results)
		}
		if c := r.Stats().Counts(); c.Skipped != 1 || c.OK != 0 || c.Failures() != 0 {
			t.Errorf("jobs=%d: counts %+v with %d failures, want one skip and no failure", jobs, c, c.Failures())
		}
		var ends []Event
		for _, ev := range events {
			if ev.Kind == EvReviewEnd {
				ends = append(ends, ev)
			}
		}
		if len(ends) != 1 || ends[0].Status != StatusSkipped || ends[0].Text != "no charts in this tree" ||
			ends[0].PromptSHA == "" {
			t.Errorf("jobs=%d: review_end %+v, want one launched, skipped end with the reason", jobs, ends)
		}
	}
}

// The skip line is the agent's claim that it changed nothing. An agent that
// prints it and edits a file anyway did review work: the result stays a pass
// and a lane still commits and merges the edit rather than discarding it.
func TestSkipLineWithChangesStaysAPass(t *testing.T) {
	bin := fakeAgent(t, t.TempDir(), "claude",
		`echo "// edited" >> main.go; echo "RESULT: skipped (nothing to do)"`)
	for _, jobs := range []int{1, 2} {
		repo := testRepo(t)
		set, _ := promptSet(t, "code-review")
		cfg := baseConfig(t, repo, set, []string{"code-review"}, bin)
		cfg.Jobs = jobs
		r := runQuiet(t, cfg)

		results := r.Stats().Results()
		if len(results) != 1 || results[0].Status != StatusOK {
			t.Fatalf("jobs=%d: results %+v, want one ok result", jobs, results)
		}
		if jobs > 1 && gitOut(t, repo, "rev-list", "--count", "HEAD", "--", "main.go") != "2" {
			t.Errorf("jobs=%d: the lane's edit to main.go did not land", jobs)
		}
	}
}
