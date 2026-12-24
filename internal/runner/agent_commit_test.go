// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
)

// movedHEADs are the ways an agent told to run no git command leaves commits
// between its base and HEAD, or on its branch. Each leaves a.txt and b.txt as
// the review's work.
var movedHEADs = map[string]string{
	"commits all": `
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words"
echo 'RESULT: changed=2'`,
	"commits part": `
echo a > a.txt
git add -A
git commit -qm "agent words"
echo b > b.txt
echo 'RESULT: changed=2'`,
	"commits and says it skipped": `
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words"
echo 'RESULT: skipped (nothing to do)'`,
	"commits on a branch of its own": `
git switch -qc agent-branch
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words"
echo 'RESULT: changed=2'`,
	"commits and goes back": `
start=$(git rev-parse HEAD)
echo a > a.txt; echo b > b.txt
git add -A
git commit -qm "agent words"
git switch -q --detach "$start"
echo 'RESULT: changed=2'`,
	"switches to the user's branch": `
git switch -q feature
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`,
	"resets to the user's branch": `
git reset -q --hard feature
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`,
	"merges the user's branch": `
git merge -q --no-ff -m "agent words" feature
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`,
}

// movedBranches leave the same work uncommitted on the base commit, away from
// the review's branch.
var movedBranches = map[string]string{
	"a branch of its own": `
git switch -qc agent-branch
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`,
	"the user's branch": `
git switch -q twin
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`,
	"a detached HEAD": `
echo a > a.txt; echo b > b.txt
git switch -q --detach
echo 'RESULT: changed=2'`,
}

// userBranches gives repo the branches feature, one commit past main, and twin,
// at main's commit. The returned check fails when a run moved either.
func userBranches(t *testing.T, repo string) (check func()) {
	t.Helper()
	gitOut(t, repo, "branch", "twin")
	gitOut(t, repo, "switch", "-qc", "feature")
	if err := os.WriteFile(filepath.Join(repo, "feature.txt"), []byte("feature\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "feature")
	gitOut(t, repo, "switch", "-q", "main")
	tips := func() string { return gitOut(t, repo, "rev-parse", "refs/heads/feature", "refs/heads/twin") }
	before := tips()
	return func() {
		t.Helper()
		if got := tips(); got != before {
			t.Errorf("the run moved the user's branches from\n%s\nto\n%s", before, got)
		}
	}
}

func assertKeptForAHuman(t *testing.T, repo string) {
	t.Helper()
	branches := gitOut(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/"+gitx.LaneBranchPrefix)
	for branch := range strings.FieldsSeq(branches) {
		files := strings.Fields(gitOut(t, repo, "ls-tree", "--name-only", branch))
		if slices.Contains(files, "a.txt") && slices.Contains(files, "b.txt") {
			return
		}
	}
	t.Errorf("no kept branch holds the review's work: %q", branches)
}

func assertOneReviewCommit(t *testing.T, repo, base, tip string) {
	t.Helper()
	if got := gitOut(t, repo, "rev-list", "--count", base+".."+tip); got != "1" {
		t.Errorf("%s..%s holds %s commits, want the review's one", base, tip, got)
	}
	if got := gitOut(t, repo, "diff", "--name-only", base, tip); got != "a.txt\nb.txt" {
		t.Errorf("the commit changed %q, want a.txt and b.txt", got)
	}
}

func laneRun(t *testing.T, repo, body string) *Runner {
	t.Helper()
	set, _ := promptSet(t, "a-review")
	cfg := baseConfig(t, repo, set, []string{"a-review"}, fakeAgent(t, t.TempDir(), "claude", body))
	cfg.Jobs = 2
	return runQuiet(t, cfg)
}

// Commits an agent made, or brought in from another branch, are not known to be
// the review's work: they never land, and they are never dropped.
func TestLaneKeepsCommitsOfTheAgentUnlanded(t *testing.T) {
	for name, body := range movedHEADs {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			checkUser := userBranches(t, repo)
			before := gitOut(t, repo, "rev-parse", "main")

			r := laneRun(t, repo, body)

			if got := r.Stats().Results(); len(got) != 1 || got[0].Status != StatusFail || !strings.HasPrefix(got[0].Branch, gitx.LaneBranchPrefix) {
				t.Errorf("results = %+v, want one failure naming its kept branch", got)
			}
			if got := gitOut(t, repo, "rev-parse", "main"); got != before {
				t.Error("the agent's commits landed on main")
			}
			checkUser()
			assertKeptForAHuman(t, repo)
		})
	}
}

func TestLaneLandsEditsLeftOffTheReviewBranch(t *testing.T) {
	for name, body := range movedBranches {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			checkUser := userBranches(t, repo)
			before := gitOut(t, repo, "rev-parse", "main")

			r := laneRun(t, repo, body)

			if got := r.Stats().Results(); len(got) != 1 || got[0].Status != StatusOK || got[0].Ins != 2 {
				t.Errorf("results = %+v, want one review landing two lines", got)
			}
			assertOneReviewCommit(t, repo, before, "main")
			checkUser()
			if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
				t.Errorf("a landed review left its branch behind:\n%s", out)
			}
		})
	}
}

// stackRun runs body as a-review, then an obedient b-review.
func stackRun(t *testing.T, repo, body string) *Runner {
	t.Helper()
	fakeGH(t)
	return runQuiet(t, stackConfig(t, repo, []string{"a-review", "b-review"}, `
case "$*" in
*b-review*)
	echo c > c.txt
	echo 'RESULT: changed=1'
	exit 0 ;;
esac
`+body))
}

func TestStackedPRsKeepCommitsOfTheAgentUnpublished(t *testing.T) {
	for name, body := range movedHEADs {
		t.Run(name, func(t *testing.T) {
			repo, remote := stackRepo(t)
			checkUser := userBranches(t, repo)

			r := stackRun(t, repo, body)

			if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 1 {
				t.Errorf("counts = %+v, want the moved layer failed and the next one published", got)
			}
			for where, dir := range map[string]string{"remote": remote, "local": repo} {
				layers := gitOut(t, dir, "for-each-ref", "--format=%(refname)", "refs/heads/"+gitx.StackBranchPrefix)
				if len(strings.Fields(layers)) != 1 {
					t.Errorf("%s layers = %q, want the second review's alone", where, layers)
				} else if got := gitOut(t, dir, "diff", "--name-only", "main", layers); got != "c.txt" {
					t.Errorf("the %s layer changed %q, want c.txt", where, got)
				}
			}
			checkUser()
			assertKeptForAHuman(t, repo)
		})
	}
}

func TestStackedPRsPublishEditsLeftOffTheLayerBranch(t *testing.T) {
	for name, body := range movedBranches {
		t.Run(name, func(t *testing.T) {
			repo, remote := stackRepo(t)
			checkUser := userBranches(t, repo)

			r := stackRun(t, repo, body)

			if got := r.Stats().Counts(); got.OK != 2 || got.Failures() != 0 {
				t.Errorf("counts = %+v, want two published layers", got)
			}
			layers := strings.Fields(gitOut(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/"+gitx.StackBranchPrefix))
			if len(layers) != 2 {
				t.Fatalf("published layers = %q, want two", layers)
			}
			assertOneReviewCommit(t, remote, "main", layers[0])
			checkUser()
		})
	}
}

// A run can die between a stacked agent's own commit and the check that keeps
// it off the remote. The next run finds that layer, and possibly a branch the
// agent cut under such a name, and must publish neither.
func TestStackedPRsKeepCommitsOfAnAgentWhoseRunDied(t *testing.T) {
	for name, commits := range map[string]int{"one commit": 1, "two commits": 2} {
		t.Run(name, func(t *testing.T) {
			repo, remote := stackRepo(t)
			fakeGH(t)
			base := gitOut(t, repo, "rev-parse", "main")
			dead, err := gitx.Open(repo).AddStackWorktree(t.Context(),
				gitx.StackLoopProvisionalBranch(base, 1, 0, "a-review"), "dead", base)
			if err != nil {
				t.Fatal(err)
			}
			own := gitx.StackLoopFinalBranch(1, 0, "a-review", "fix: agent words")
			for i := range commits {
				gitOut(t, dead.Dir, "commit", "-q", "--allow-empty", "-m", "agent words")
				if i == 0 {
					gitOut(t, repo, "branch", own, dead.Branch)
				}
			}
			tip := gitOut(t, dead.Dir, "rev-parse", "HEAD")

			r, events := runRecorded(t, stackConfig(t, repo, []string{"a-review"}, `
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`))

			if c := r.Stats().Counts(); c.OK != 1 || c.Failures() != 0 {
				t.Errorf("counts = %+v, want the review to run and pass", c)
			}
			layers := gitOut(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/"+gitx.StackBranchPrefix)
			assertOneReviewCommit(t, remote, "main", layers)
			kept := gitOut(t, repo, "for-each-ref", "--format=%(refname:short)", "refs/heads/gauntlet/")
			if got := gitOut(t, repo, "rev-parse", kept); got != tip {
				t.Errorf("kept branch %q is at %s, want the agent's %s", kept, got, tip)
			}
			gitOut(t, repo, "show-ref", "--verify", "refs/heads/"+own)
			var logged strings.Builder
			for _, ev := range events {
				logged.WriteString(ev.Text + "\n")
			}
			for _, want := range []string{r.landingHint(kept, "agent words"), "Not publishing " + own} {
				if !strings.Contains(logged.String(), want) {
					t.Errorf("no log line says %q:\n%s", want, logged.String())
				}
			}
		})
	}
}

// A failed attempt that switched to a branch of the user's is undone without
// moving that branch, and the retry starts where the failed one did.
func TestRetryLeavesTheUsersBranchTheAttemptSwitchedTo(t *testing.T) {
	setRetryDelays(time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryDelays(5*time.Second, 2*time.Minute) })
	body := `
if mkdir "$(dirname "$0")/failed" 2>/dev/null; then
	git switch -q feature
	echo half > a.txt
	exit 1
fi
echo a > a.txt; echo b > b.txt
echo 'RESULT: changed=2'`
	for mode, retries := range map[string]int{"lane": 1, "stack": 1, "stack without a retry": 0} {
		t.Run(mode, func(t *testing.T) {
			repo, remote := stackRepo(t)
			checkUser := userBranches(t, repo)
			cfg := stackConfig(t, repo, []string{"a-review"}, body)
			cfg.Retries, cfg.StackedPRs = retries, strings.HasPrefix(mode, "stack")
			if cfg.StackedPRs {
				fakeGH(t)
			} else {
				cfg.PRBase, cfg.PushRemote, cfg.PRRepo, cfg.PRHost = "", "", "", ""
			}
			if mode == "lane" {
				cfg.Jobs = 2
			}

			r := runQuiet(t, cfg)

			checkUser()
			if c := r.Stats().Counts(); c.OK != retries || c.Fail != 1-retries {
				t.Errorf("counts = %+v, want the review to pass if it is retried", c)
			}
			if got := gitOut(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); got != "main" {
				t.Errorf("the launch checkout is on %s, want main", got)
			}
			switch {
			case mode == "lane":
				assertOneReviewCommit(t, repo, "origin/main", "main")
			case retries > 0:
				layers := gitOut(t, remote, "for-each-ref", "--format=%(refname)", "refs/heads/"+gitx.StackBranchPrefix)
				assertOneReviewCommit(t, remote, "main", layers)
			}
		})
	}
}

// In place, the one who switched branches during a failing attempt can be the
// user. Undoing the attempt would throw away what they are writing there.
func TestInPlaceRetryLeavesTheBranchTheCheckoutMovedTo(t *testing.T) {
	setRetryDelays(time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryDelays(5*time.Second, 2*time.Minute) })
	repo := testRepo(t)
	checkUser := userBranches(t, repo)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo r >> "$(dirname "$0")/reviews"
git switch -q feature
echo mine > mine.txt; echo more >> feature.txt
exit 1`)
	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Retries = 1

	r, events := runRecorded(t, cfg)

	checkUser()
	if got := gitOut(t, repo, "status", "--porcelain", "--branch"); got != "## feature\n M feature.txt\n?? mine.txt" {
		t.Errorf("status = %q, want the user's edits on feature", got)
	}
	if ran, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), "reviews")); string(ran) != "r\n" {
		t.Errorf("the agent ran %d times, want once", len(ran)/2)
	}
	if c := r.Stats().Counts(); c.Fail != 1 || !strings.Contains(logText(events), "Not retrying a-review: the checkout moved from main to feature") {
		t.Errorf("counts = %+v, want the failure and its reason:\n%s", c, logText(events))
	}
}

// A commit made during a failed attempt leaves the branch with it, and the log
// has to say where it went: it can be the user's.
func TestInPlaceRetryNamesTheCommitItUndoes(t *testing.T) {
	setRetryDelays(time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryDelays(5*time.Second, 2*time.Minute) })
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
if mkdir "$(dirname "$0")/failed" 2>/dev/null; then
	echo mine > mine.txt; git add mine.txt; git commit -qm mine
	git rev-parse HEAD > "$(dirname "$0")/failed/tip"
	exit 1
fi
echo 'RESULT: no-changes'`)
	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Retries = 1

	r, events := runRecorded(t, cfg)

	tip, err := os.ReadFile(filepath.Join(filepath.Dir(bin), "failed", "tip"))
	if err != nil || r.Stats().Counts().OK != 1 {
		t.Fatalf("counts = %+v, %v, want a retry that passed", r.Stats().Counts(), err)
	}
	if hint := "git branch NAME " + strings.TrimSpace(string(tip)); !strings.Contains(logText(events), hint) {
		t.Errorf("no log line says %q:\n%s", hint, logText(events))
	}
}

// What the user writes while an attempt runs, or while its retry waits, goes
// with the attempt's own edits. The log names the tree that still has it.
func TestInPlaceRetryNamesTheEditsItUndoes(t *testing.T) {
	setRetryDelays(time.Millisecond, time.Millisecond)
	t.Cleanup(func() { setRetryDelays(5*time.Second, 2*time.Minute) })
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
if mkdir "$(dirname "$0")/failed" 2>/dev/null; then exit 1; fi
if mkdir "$(dirname "$0")/again" 2>/dev/null; then echo mine > mine.txt; exit 1; fi
echo 'RESULT: no-changes'`)
	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Retries = 2

	r, events := runRecorded(t, cfg)

	const hint = "undoes every edit since it started, by anyone: git restore --source="
	log := logText(events)
	_, rest, _ := strings.Cut(log, hint)
	tree, _, _ := strings.Cut(rest, " ")
	if r.Stats().Counts().OK != 2 || strings.Count(log, hint) != 1 {
		t.Fatalf("counts = %+v, want one line for the one attempt that left an edit:\n%s", r.Stats().Counts(), log)
	}
	gitOut(t, repo, "restore", "--source="+tree, "mine.txt")
	if got, err := os.ReadFile(filepath.Join(repo, "mine.txt")); string(got) != "mine\n" {
		t.Errorf("mine.txt = %q, %v, want it back", got, err)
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

// A run works on one branch. Once the checkout is on another, whoever switched
// it, no review starts and nothing is committed, merged, or pushed there: the
// user's own commits would go out with the run's.
func TestRunStopsWhenTheCheckoutLeavesItsBranch(t *testing.T) {
	const agentBody = `
case "$*" in
*"commit assistant"*) echo c >> "$(dirname "$0")/commits"; git add -A; git commit -qm "chore: step"; exit;;
esac
echo r >> "$(dirname "$0")/reviews"
echo a > a.txt; echo b > b.txt
`
	run := func(t *testing.T, repo, body string, set func(*Config)) (r *Runner, events []Event, launches func(string) int) {
		t.Helper()
		prompts, _ := promptSet(t, "a-review", "b-review", "c-review")
		bin := fakeAgent(t, t.TempDir(), "claude", agentBody+body+"\necho 'RESULT: changed=2'")
		cfg := baseConfig(t, repo, prompts, []string{"a-review", "b-review", "c-review"}, bin)
		set(&cfg)
		r, events = runRecorded(t, cfg)
		return r, events, func(kind string) int {
			data, _ := os.ReadFile(filepath.Join(filepath.Dir(bin), kind))
			return strings.Count(string(data), "\n")
		}
	}

	for name, move := range map[string]string{
		"in place, onto a new branch": "git switch -qc elsewhere",
		"in place, onto the user's":   "git switch -q feature",
		"in place, detached":          "git switch -q --detach",
	} {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			checkUser := userBranches(t, repo)
			gitOut(t, repo, "branch", "line")
			before := gitOut(t, repo, "rev-parse", "main", "line")
			r, _, launches := run(t, repo, move, func(cfg *Config) { cfg.Commit, cfg.MergeInto = true, "line" })
			checkUser()
			if after := gitOut(t, repo, "rev-parse", "main", "line"); after != before {
				t.Errorf("main and line moved from %s to %s", before, after)
			}
			if got := gitOut(t, repo, "status", "--porcelain"); got != "?? a.txt\n?? b.txt" {
				t.Errorf("status = %q, want the review's work left in the tree", got)
			}
			if launches("reviews") != 1 || launches("commits") != 0 {
				t.Errorf("%d reviews and %d commit steps ran, want the first review alone", launches("reviews"), launches("commits"))
			}
			if c := r.Stats().Counts(); c.Fail != 1 || c.Total() != 1 || r.Stats().CommitFails() == 0 {
				t.Errorf("counts = %+v and %d failed steps, want one failed review and the steps it kept from running", c, r.Stats().CommitFails())
			}
		})
	}

	// A lane cut from main and squashed onto line would land main's own commit
	// there under the review's subject.
	t.Run("lanes", func(t *testing.T) {
		repo := testRepo(t)
		checkUser := userBranches(t, repo)
		gitOut(t, repo, "branch", "line")
		gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "main's own")
		before := gitOut(t, repo, "rev-parse", "main", "line")
		r, events, launches := run(t, repo, `git -C "`+repo+`" switch -q line`, func(cfg *Config) { cfg.Jobs, cfg.NoSandbox = 2, true })
		checkUser()
		if after := gitOut(t, repo, "rev-parse", "main", "line"); after != before {
			t.Errorf("main and line moved from %s to %s", before, after)
		}
		assertKeptForAHuman(t, repo)
		if n := launches("reviews"); n > 2 {
			t.Errorf("%d reviews ran on 2 lanes, want none after the first landing", n)
		}
		if c := r.Stats().Counts(); c.Fail == 0 || c.OK != 0 {
			t.Errorf("counts = %+v, want failed reviews", c)
		}
		if !slices.ContainsFunc(events, func(ev Event) bool { return strings.Contains(ev.Text, `from branch "main", run git merge --squash`) }) {
			t.Error("no log line says how to land a kept branch")
		}
	})

	// A process that takes the run over works on the same branch or not at all.
	t.Run("taken over", func(t *testing.T) {
		repo := testRepo(t)
		userBranches(t, repo)
		prompts, _ := promptSet(t, "a-review")
		cfg := baseConfig(t, repo, prompts, []string{"a-review"}, fakeAgent(t, t.TempDir(), "claude", agentBody))
		bus := NewBus()
		drain(bus)
		defer bus.Close()
		cfg.Branch = "feature"
		if _, err := New(t.Context(), cfg, bus); err == nil || !strings.Contains(err.Error(), "works on feature, and main is checked out") {
			t.Errorf("New = %v, want both branches named", err)
		}
		cfg.Branch = "main"
		if r, err := New(t.Context(), cfg, bus); err != nil || r.Branch() != "main" {
			t.Errorf("New on the run's branch = %v", err)
		}
	})
}
