// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"strings"
	"testing"
)

// agentCommits are the ways an agent told to run no git command moves HEAD
// anyway. Each leaves a.txt and b.txt as the review's work.
var agentCommits = map[string]string{
	"all of its work": `
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"
echo 'RESULT: changed=2'`,
	"part of its work": `
echo a > a.txt
git add -A
git commit -qm "agent words" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"
echo b > b.txt
echo 'RESULT: changed=2'`,
	"on a branch of its own": `
git switch -qc agent-branch
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"
echo 'RESULT: changed=2'`,
	"uncommitted on a branch of its own": `
git switch -qc agent-branch
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`,
	"uncommitted on a detached HEAD": `
echo a > a.txt; echo b > b.txt
git switch -q --detach
echo 'RESULT: changed=2'`,
}

func assertOneReviewCommit(t *testing.T, repo, revs string) {
	t.Helper()
	if got := gitOut(t, repo, "rev-list", "--count", revs); got != "1" {
		t.Fatalf("%s holds %s commits, want the review's one", revs, got)
	}
	if got := gitOut(t, repo, "log", "--format=%B", revs); strings.Contains(got, "agent words") || strings.Contains(got, "Co-Authored-By") {
		t.Fatalf("the agent's own message was published:\n%s", got)
	}
	base, tip, _ := strings.Cut(revs, "..")
	if got := gitOut(t, repo, "diff", "--name-only", base, tip); got != "a.txt\nb.txt" {
		t.Fatalf("the commit changed %q, want a.txt and b.txt", got)
	}
}

func TestLaneLandsWorkTheAgentCommitted(t *testing.T) {
	for name, body := range agentCommits {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			before := gitOut(t, repo, "rev-parse", "HEAD")
			set, _ := promptSet(t, "a-review")
			cfg := baseConfig(t, repo, set, []string{"a-review"}, fakeAgent(t, t.TempDir(), "claude", body))
			cfg.Jobs = 2

			r := runQuiet(t, cfg)

			if got := r.Stats().Results(); len(got) != 1 || got[0].Status != StatusOK || got[0].Ins != 2 {
				t.Fatalf("results = %+v, want one review landing two lines", got)
			}
			assertOneReviewCommit(t, repo, before+"..HEAD")
			if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
				t.Fatalf("a landed review left its branch behind:\n%s", out)
			}
		})
	}
}

// The skip line of an agent that committed is false: believing it deleted the
// branch with the commit.
func TestLaneLandsCommittedWorkReportedAsSkipped(t *testing.T) {
	repo := testRepo(t)
	before := gitOut(t, repo, "rev-parse", "HEAD")
	set, _ := promptSet(t, "a-review")
	cfg := baseConfig(t, repo, set, []string{"a-review"}, fakeAgent(t, t.TempDir(), "claude", `
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words"
echo 'RESULT: skipped (nothing to do)'`))
	cfg.Jobs = 2

	r := runQuiet(t, cfg)

	if got := r.Stats().Counts(); got.OK != 1 || got.Skipped != 0 {
		t.Fatalf("counts = %+v, want the review reported as done", got)
	}
	assertOneReviewCommit(t, repo, before+"..HEAD")
}

func TestStackedPRsPublishWorkTheAgentCommitted(t *testing.T) {
	for name, body := range agentCommits {
		t.Run(name, func(t *testing.T) {
			repo, remote := stackRepo(t)
			fakeGH(t)
			cfg := stackConfig(t, repo, []string{"a-review"}, body)

			r := runQuiet(t, cfg)

			if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
				t.Fatalf("counts = %+v, want one published layer", got)
			}
			branches := gitOut(t, remote, "for-each-ref", "--format=%(refname:short)", "refs/heads/review")
			if len(strings.Fields(branches)) != 1 {
				t.Fatalf("published branches = %q, want one", branches)
			}
			assertOneReviewCommit(t, remote, "main.."+branches)
		})
	}
}

// A resolver that commits, or leaves its work on another branch, leaves
// nothing on the branch to merge, the state of a resolution that kept only the
// target's side. Reading it as that one deleted the review's branch with its
// work unmerged.
func TestParallelModeKeepsABranchWhoseResolverMovedHEAD(t *testing.T) {
	for name, move := range map[string]string{
		"commit": `git commit -qm "agent words"`,
		"switch": "git switch -qc agent-branch",
	} {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			set, _ := promptSet(t, "a-review", "b-review")
			bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*)
	grep -v -e '^<<<<<<<' -e '^=======$' -e '^>>>>>>>' main.go > merged.tmp
	mv merged.tmp main.go
	git add -A
	`+move+` ;;
*a-review*)
	printf 'package main\n\nfunc main() { a() }\n' > main.go
	echo "RESULT: changed=1" ;;
*)
	printf 'package main\n\nfunc main() { b() }\n' > main.go
	echo "RESULT: changed=1" ;;
esac`)
			cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
			cfg.Jobs = 2
			cfg.ResolveConflicts = true

			r := runQuiet(t, cfg)

			if c := r.Stats().Counts(); c.Conflict != 1 || c.OK != 1 {
				t.Fatalf("counts = %+v, want one merge and one conflict", c)
			}
			if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out == "" {
				t.Fatal("the conflicting branch was deleted, losing that review's work")
			}
		})
	}
}
