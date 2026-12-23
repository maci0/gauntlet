// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// landingRepo is a repository on main with one commit its upstream lacks, an
// upstream with one that main lacks, a branch review with a change that merges
// cleanly, and a branch clash whose change to main.go conflicts with main's.
func landingRepo(t *testing.T) *Repo {
	t.Helper()
	r := newRepo(t)
	origin := t.TempDir()
	gitIn(t, origin, "init", "-q", "--bare", "-b", "main")
	gitIn(t, r.Dir, "remote", "add", "origin", origin)
	commit := func(branch, file, body string) {
		t.Helper()
		gitIn(t, r.Dir, "switch", "-q", branch)
		put(t, body, r.Dir, file)
		gitIn(t, r.Dir, "add", "-A")
		gitIn(t, r.Dir, "commit", "-qm", "change "+file)
	}
	for _, branch := range []string{"review", "clash", "theirs"} {
		gitIn(t, r.Dir, "branch", branch)
	}
	commit("review", "review.txt", "x\n")
	commit("clash", "main.go", "package clash\n")
	commit("theirs", "theirs.txt", "x\n")
	commit("main", "main.go", "package other\n")
	commit("main", "ours.txt", "x\n")
	gitIn(t, r.Dir, "push", "-q", "origin", "theirs:main")
	gitIn(t, r.Dir, "branch", "-q", "--set-upstream-to=origin/main")
	return r
}

// wantFiles checks that the commit at ref holds the files.
func wantFiles(t *testing.T, r *Repo, ref string, files ...string) {
	t.Helper()
	held := strings.Fields(gitOut(t, r.Dir, "ls-tree", "--name-only", ref))
	for _, file := range files {
		if !strings.Contains(" "+strings.Join(held, " ")+" ", " "+file+" ") {
			t.Errorf("%s holds %q, not %s", ref, held, file)
		}
	}
}

// Whatever merge options and strategies are configured, every landing carries
// the change it reports, and none loses what was there.
func TestLandingsIgnoreConfiguredMergeOptions(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ name, key, value string }{
		{"squash", "mergeOptions", "--squash"},
		{"no commit", "mergeOptions", "--no-commit"},
		{"ours", "mergeOptions", "-s ours"},
		{"twohead", "pull.twohead", "ours"},
		{"operator", "pull.twohead", "ours"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := landingRepo(t)
			base := gitOut(t, r.Dir, "rev-parse", "main")
			gitIn(t, r.Dir, "branch", "into")
			gitIn(t, r.Dir, "branch", "pinned")
			gitIn(t, r.Dir, "switch", "-qc", "ahead")
			put(t, "x\n", r.Dir, "ahead.txt")
			gitIn(t, r.Dir, "add", "-A")
			gitIn(t, r.Dir, "commit", "-qm", "ahead")
			gitIn(t, r.Dir, "switch", "-q", "main")
			switch {
			case tc.name == "operator":
				operatorConfig(t, "[user]\n\tname = t\n\temail = t@example.invalid\n[pull]\n\ttwohead = ours\n")
			case tc.key == "mergeOptions":
				for _, branch := range []string{"main", "into", LaneBranch("squash", "a"), LaneBranch("merge", "a")} {
					gitIn(t, r.Dir, "config", "branch."+branch+".mergeOptions", tc.value)
				}
			default:
				gitIn(t, r.Dir, "config", tc.key, tc.value)
			}
			scratch := func(tag string) *Worktree {
				t.Helper()
				wt, err := r.AddWorktree(ctx, "a", tag, base)
				if err != nil {
					t.Fatal(err)
				}
				return wt
			}

			wt := scratch("squash")
			if paths, err := wt.SquashIn(ctx, "review"); err != nil || len(paths) > 0 {
				t.Errorf("SquashIn = %q, %v", paths, err)
			}
			if changed, err := wt.CommitAll(ctx, "land"); err != nil || !changed {
				t.Errorf("CommitAll after SquashIn = %v, %v", changed, err)
			}
			wantFiles(t, r, wt.Branch, "ours.txt", "review.txt")

			wt = scratch("merge")
			if paths, err := wt.MergeIn(ctx, "theirs"); err != nil || len(paths) > 0 {
				t.Errorf("MergeIn = %q, %v", paths, err)
			}
			if err := wt.CommitMerge(ctx, "merge"); err != nil {
				t.Error(err)
			}
			wantFiles(t, r, wt.Branch, "ours.txt", "theirs.txt")
			if got := gitOut(t, r.Dir, "rev-parse", wt.Branch+"^2"); got != gitOut(t, r.Dir, "rev-parse", "theirs") {
				t.Errorf("the merge's second parent is %s, not the merged branch", got)
			}

			if mr := r.MergeInto(ctx, "into", "review", "land"); !mr.Merged {
				t.Errorf("MergeInto = %+v", mr)
			}
			wantFiles(t, r, "into", "ours.txt", "review.txt")
			if mr := r.MergePinned(ctx, "pinned", "review", "land"); !mr.Merged {
				t.Errorf("MergePinned = %+v", mr)
			}
			wantFiles(t, r, "pinned", "ours.txt", "review.txt")

			if err := r.FastForward(ctx, "ahead"); err != nil {
				t.Error(err)
			}
			wantFiles(t, r, "main", "ours.txt", "ahead.txt")
			if mr := r.Merge(ctx, "review", "land"); !mr.Merged {
				t.Errorf("Merge = %+v", mr)
			}
			wantFiles(t, r, "main", "ours.txt", "ahead.txt", "review.txt")
			if err := r.PullRebase(ctx); err != nil {
				t.Error(err)
			}
			wantFiles(t, r, "main", "ours.txt", "ahead.txt", "review.txt", "theirs.txt")
		})
	}
}

// A conflict stays one whatever is configured to settle it: neither side is
// dropped, and the caller hears of it.
func TestConfigurationSettlesNoConflict(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ key, value string }{
		{"branch.main.mergeOptions", "-X ours"},
		{"branch.main.mergeOptions", "-X theirs"},
		{"rerere.autoUpdate", "true"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			r := landingRepo(t)
			gitIn(t, r.Dir, "config", "rerere.enabled", "true")
			_ = exec.Command("git", "-C", r.Dir, "merge", "-q", "--squash", "clash").Run()
			put(t, "package resolved\n", r.Dir, "main.go")
			gitIn(t, r.Dir, "rerere") // records the resolution
			gitIn(t, r.Dir, "reset", "-q", "--hard")

			gitIn(t, r.Dir, "config", tc.key, tc.value)
			main := gitOut(t, r.Dir, "rev-parse", "main")
			if mr := r.Merge(ctx, "clash", "land"); mr.Merged || !mr.Conflict {
				t.Errorf("Merge = %+v, want a conflict", mr)
			}
			if got := gitOut(t, r.Dir, "rev-parse", "main"); got != main {
				t.Errorf("a conflicting landing moved main to %s", got)
			}
			if got := gitOut(t, r.Dir, "status", "--porcelain"); got != "" {
				t.Errorf("a conflicting landing left %q", got)
			}
		})
	}
}

// A message keeps the lines that start with "#", whatever git is told to clean
// from the ones it edits.
func TestMessagesKeepLinesWithAHash(t *testing.T) {
	ctx := context.Background()
	const want = "#12 land it\n\n# Why\nbecause"
	r := landingRepo(t)
	gitIn(t, r.Dir, "config", "commit.cleanup", "strip")
	message := func(ref string) string {
		t.Helper()
		return gitOut(t, r.Dir, "log", "-1", "--format=%B", ref)
	}
	since := gitOut(t, r.Dir, "rev-parse", "main")
	wt, err := r.AddWorktree(ctx, "a", "run-l1", since)
	if err != nil {
		t.Fatal(err)
	}
	put(t, "x\n", wt.Dir, "lane.txt")
	if _, err := wt.CommitAll(ctx, want); err != nil {
		t.Error(err)
	}
	if got := message(wt.Branch); got != want {
		t.Errorf("CommitAll wrote %q", got)
	}
	gitIn(t, r.Dir, "branch", "into")
	if mr := r.MergeInto(ctx, "into", "review", want); !mr.Merged {
		t.Errorf("MergeInto = %+v", mr)
	}
	if got := message("into"); got != want {
		t.Errorf("MergeInto wrote %q", got)
	}
	if mr := r.Merge(ctx, "review", want+"\nMade-with: Cursor"); !mr.Merged {
		t.Errorf("Merge = %+v", mr)
	}
	if stripped, err := r.StripAITrailers(ctx, since); err != nil || !stripped {
		t.Errorf("StripAITrailers = %v, %v", stripped, err)
	}
	if got := message("main"); got != want {
		t.Errorf("Merge and StripAITrailers wrote %q", got)
	}
}

// core.ignoreStat has git take the files it checks out for unchanged, so an
// edit to one was left out of the commit without a word.
func TestCommitAllSeesAnEditUnderIgnoreStat(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "core.ignoreStat", "true")
	wt, err := r.AddWorktree(ctx, "a", "run-l1", gitOut(t, r.Dir, "rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, "package edited\n", wt.Dir, "main.go")
	if changed, err := wt.CommitAll(ctx, "test: edit"); err != nil || !changed {
		t.Fatalf("CommitAll = %v, %v", changed, err)
	}
	if got := gitOut(t, r.Dir, "show", wt.Branch+":main.go"); got != "package edited" {
		t.Errorf("the commit holds %q", got)
	}
}

// The main tree is the one its user works in while reviews land there, so a
// landing that fails takes back its own changes and none of theirs.
func TestMergeKeepsTheUsersEdits(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name, branch, file string
		stage, lands       bool
	}{
		{"another file, clean", "review", "ours.txt", false, true},
		{"another file, conflict", "clash", "ours.txt", false, false},
		{"the same file", "clash", "main.go", false, false},
		{"staged, clean", "review", "ours.txt", true, false},
		{"staged, conflict", "clash", "ours.txt", true, false},
	} {
		for _, autostash := range []string{"false", "true"} {
			t.Run(tc.name+", autostash "+autostash, func(t *testing.T) {
				r := landingRepo(t)
				gitIn(t, r.Dir, "config", "merge.autoStash", autostash)
				put(t, "edited\n", r.Dir, tc.file)
				if tc.stage {
					gitIn(t, r.Dir, "add", "-A")
				}
				before := gitOut(t, r.Dir, "status", "--porcelain")
				if mr := r.Merge(ctx, tc.branch, "land"); mr.Merged != tc.lands {
					t.Errorf("Merge = %+v, want merged %v", mr, tc.lands)
				}
				if got := gitOut(t, r.Dir, "status", "--porcelain"); got != before {
					t.Errorf("status is %q, was %q", got, before)
				}
				if got := readFile(t, r.Dir+"/"+tc.file); got != "edited\n" {
					t.Errorf("%s holds %q, not the user's edit", tc.file, got)
				}
			})
		}
	}
}

// stagings are the ways a checkout with a tracked file b can hold something
// staged that no landing put there.
var stagings = map[string]func(t *testing.T, dir string){
	"an edit":     func(t *testing.T, dir string) { put(t, "mine\n", dir, "b"); gitIn(t, dir, "add", "b") },
	"a deletion":  func(t *testing.T, dir string) { gitIn(t, dir, "rm", "-q", "b") },
	"a rename":    func(t *testing.T, dir string) { gitIn(t, dir, "mv", "b", "bb") },
	"untracking":  func(t *testing.T, dir string) { gitIn(t, dir, "rm", "-q", "--cached", "b") },
	"an intent":   func(t *testing.T, dir string) { put(t, "mine\n", dir, "bb"); gitIn(t, dir, "add", "-N", "bb") },
	"a file mode": func(t *testing.T, dir string) { gitIn(t, dir, "update-index", "--chmod=+x", "b") },
}

// stagingRepo is a repository on main with a tracked file b, and a branch review
// one commit ahead of it.
func stagingRepo(t *testing.T) *Repo {
	t.Helper()
	r := newRepo(t)
	put(t, "b\n", r.Dir, "b")
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "b")
	gitIn(t, r.Dir, "switch", "-qc", "review")
	put(t, "x\n", r.Dir, "review.txt")
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "review")
	gitIn(t, r.Dir, "switch", "-q", "main")
	return r
}

// The commit of a landing takes the whole index and a failed one resets it, so
// what the user has staged keeps every landing out, whether or not HEAD has
// moved past the branch's base.
func TestMergeRefusesOverStagedChanges(t *testing.T) {
	for name, stage := range stagings {
		for _, at := range []string{"at the base", "past the base", "without an identity"} {
			t.Run(name+", "+at, func(t *testing.T) {
				r := stagingRepo(t)
				switch at {
				case "past the base":
					gitIn(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "moved")
				case "without an identity":
					gitIn(t, r.Dir, "config", "user.name", "")
				}
				stage(t, r.Dir)
				state := func() string {
					return gitOut(t, r.Dir, "rev-parse", "HEAD") + "\n" +
						gitOut(t, r.Dir, "status", "--porcelain") + "\n" + gitOut(t, r.Dir, "ls-files", "-s")
				}
				before := state()
				mr := r.Merge(context.Background(), "review", "land")
				if mr.Merged || mr.Conflict || !strings.Contains(mr.Detail, "staged changes in the checkout are in the way") ||
					!strings.Contains(mr.Detail, ": b") {
					t.Errorf("Merge = %+v, want a refusal that names the path", mr)
				}
				if got := state(); got != before {
					t.Errorf("the checkout is\n%s\nwas\n%s", got, before)
				}
			})
		}
	}
}

// The other two ways a landing moves the user's checkout commit nothing of the
// index and leave it as it is.
func TestFastForwardAndPullKeepStagedChanges(t *testing.T) {
	ctx := context.Background()
	for name, stage := range stagings {
		t.Run(name, func(t *testing.T) {
			r := stagingRepo(t)
			stage(t, r.Dir)
			staged := func() string {
				return gitOut(t, r.Dir, "diff", "--cached", "--raw", "--ita-visible-in-index") + "\n" +
					gitOut(t, r.Dir, "status", "--porcelain")
			}
			before := staged()
			if err := r.FastForward(ctx, gitOut(t, r.Dir, "rev-parse", "review")); err != nil {
				t.Fatal(err)
			}
			if got := staged(); got != before {
				t.Errorf("after the fast-forward\n%s\nis staged, was\n%s", got, before)
			}
			origin := t.TempDir()
			gitIn(t, origin, "init", "-q", "--bare", "-b", "main")
			gitIn(t, r.Dir, "remote", "add", "origin", origin)
			gitIn(t, r.Dir, "push", "-qu", "origin", "main")
			if err := r.PullRebase(ctx); err == nil {
				t.Error("PullRebase ran over staged changes")
			}
			if got := staged(); got != before {
				t.Errorf("after the pull\n%s\nis staged, was\n%s", got, before)
			}
		})
	}
}

// A merge the user has not concluded is not a landing's to abort.
func TestMergeLeavesTheUsersOwnMergeOpen(t *testing.T) {
	r := landingRepo(t)
	_ = exec.Command("git", "-C", r.Dir, "merge", "-q", "clash").Run()
	before := gitOut(t, r.Dir, "status", "--porcelain")
	if mr := r.Merge(context.Background(), "review", "land"); mr.Merged || mr.Conflict {
		t.Errorf("Merge = %+v, want a refused merge", mr)
	}
	if got := gitOut(t, r.Dir, "status", "--porcelain"); got != before || !strings.HasPrefix(got, "UU") {
		t.Errorf("status is %q, was %q", got, before)
	}
	gitIn(t, r.Dir, "rev-parse", "--verify", "MERGE_HEAD")
}

// skipVerb has the git on PATH succeed at verb without doing it, as an option
// nobody here knows of might.
func skipVerb(t *testing.T, verb string) {
	t.Helper()
	fakeGit(t, "for arg; do [ \"$arg\" != "+verb+" ] || exit 0; done")
}

// fakeGit has the git on PATH run the shell line first.
func fakeGit(t *testing.T, line string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" + line + "\nexec '" + git + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// A branch is deleted once it has landed, so a landing that git reports without
// having done it must not count.
func TestLandingsAreNotTakenOnTrust(t *testing.T) {
	ctx := context.Background()
	r := landingRepo(t)
	gitIn(t, r.Dir, "branch", "into")
	wt, err := r.AddWorktree(ctx, "a", "run-l1", gitOut(t, r.Dir, "rev-parse", "main"))
	if err != nil {
		t.Fatal(err)
	}
	landings := map[string]func() error{
		"Merge":       func() error { return landed(r.Merge(ctx, "review", "land")) },
		"MergeInto":   func() error { return landed(r.MergeInto(ctx, "into", "review", "land")) },
		"MergePinned": func() error { return landed(r.MergePinned(ctx, "into", "review", "land")) },
		"SquashIn":    func() error { _, err := wt.SquashIn(ctx, "review"); return err },
		"FastForward": func() error { return r.FastForward(ctx, wt.Branch) },
		"CommitAll": func() error {
			put(t, "x\n", wt.Dir, "more.txt")
			_, err := wt.CommitAll(ctx, "more")
			return err
		},
	}
	put(t, "x\n", wt.Dir, "ahead.txt")
	if _, err := wt.CommitAll(ctx, "ahead"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		verb     string
		landings []string
	}{
		{"merge", []string{"Merge", "MergeInto", "MergePinned", "SquashIn", "FastForward"}},
		{"commit", []string{"Merge", "MergePinned", "CommitAll"}},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			skipVerb(t, tc.verb)
			for _, name := range tc.landings {
				if err := landings[name](); err == nil {
					t.Errorf("%s succeeded", name)
				}
			}
			if got := gitOut(t, r.Dir, "status", "--porcelain", "-uno"); got != "" {
				t.Errorf("the main tree is left with %q", got)
			}
		})
	}
}

// A pinned branch moves only while no checkout is on it: one it moved under
// would show the landed work as changes that take it back.
func TestPinnedLandingLeavesABranchCheckedOutElsewhere(t *testing.T) {
	ctx := context.Background()
	r := landingRepo(t)
	linked := filepath.Join(t.TempDir(), "linked")
	gitIn(t, r.Dir, "worktree", "add", "-q", "-b", "pinned", linked)
	for _, branch := range []string{"review", "theirs"} {
		if err := landed(r.MergePinned(ctx, "pinned", branch, "land")); err != nil {
			t.Fatal(err)
		}
	}
	if got := gitOut(t, linked, "status", "--porcelain"); got != "" {
		t.Errorf("the linked checkout shows %q", got)
	}
	wantFiles(t, r, JobsTargetRef("pinned"), "review.txt", "theirs.txt")

	gitIn(t, linked, "switch", "-q", "--detach")
	if err := r.AttachJobsTarget(ctx, "pinned"); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, r, "refs/heads/pinned", "review.txt", "theirs.txt")
	if names, err := r.LaneBranches(ctx); err != nil || len(names) > 0 {
		t.Errorf("still parked: %q, %v", names, err)
	}
}

// The HEAD of a bare repository names a branch that no checkout is on.
func TestPinnedLandingBesideABareRepository(t *testing.T) {
	src := landingRepo(t)
	bare := filepath.Join(t.TempDir(), "bare")
	gitIn(t, src.Dir, "clone", "-q", "--bare", src.Dir, bare)
	gitIn(t, bare, "config", "user.name", "t")
	gitIn(t, bare, "config", "user.email", "t@example.invalid")
	linked := filepath.Join(t.TempDir(), "linked")
	gitIn(t, bare, "worktree", "add", "-q", linked, "theirs")
	r := Open(linked)
	if err := landed(r.MergePinned(t.Context(), "main", "review", "land")); err != nil {
		t.Fatal(err)
	}
	wantFiles(t, r, "refs/heads/main", "review.txt")
}

func landed(mr MergeResult) error {
	if mr.Merged {
		return nil
	}
	return errors.New(mr.Detail)
}

// A review may add or change a file beyond the patterns of a sparse checkout.
func TestCommitAllBeyondASparseCheckout(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	for _, name := range []string{"in/x", "out/x", "far/x"} {
		put(t, "x\n", r.Dir, name)
	}
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "more")
	gitIn(t, r.Dir, "sparse-checkout", "set", "in")
	wt, err := r.AddWorktree(ctx, "a", "run-l1", gitOut(t, r.Dir, "rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(wt.Dir, "out")); err == nil {
		t.Skip("this git checks a new worktree out in full")
	}
	for _, name := range []string{"in/x", "out/x", "out/new"} {
		put(t, "edited\n", wt.Dir, name)
	}
	if _, err := wt.CommitAll(ctx, "test: edit"); err != nil {
		t.Fatal(err)
	}
	if got := gitOut(t, r.Dir, "diff", "--name-status", "main", wt.Branch); got != "M\tin/x\nA\tout/new\nM\tout/x" {
		t.Errorf("the commit holds\n%s", got)
	}
}
