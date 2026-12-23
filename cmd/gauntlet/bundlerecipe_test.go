// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
)

// The git half of docs/RUNS.md was documented and never run, and it is the
// half that cannot be checked by anything else on the page. The state-tree
// archive beside it is executed by backuprecipe_test.go against every shape a
// state root takes, but a review left on an unmerged lane branch is not state
// tree state: it is a commit in the reviewed repository, it is what
// `gauntlet doctor` names as the one output no copy of GAUNTLET_HOME holds,
// and the two-line block that keeps it sat in a markdown fence. A fence cannot
// fail, so the one backup protecting irreplaceable work was the one backup
// nothing ran.
//
// Running it exposed the failure the prose reads as covered. `git clone
// <bundle>` materializes every ref it fetched under refs/remotes/origin/, and
// the refs an unlanded review needs are read back from local
// refs/heads/gauntlet/ (gitx.LaneBranches). So the documented restore brought
// the commits back as remote-tracking refs: present in the repository, named by
// no local branch, invisible to doctor, and unreachable by the next run's
// merge step. The work was recovered and still unusable, which is the outcome
// the section exists to prevent, and the only way an operator learns the
// difference is by doing the restore during an incident.
//
// So the block is executed here, and the assertion is the shape a restored
// repository has to have: the unlanded review on a local branch under
// refs/heads/gauntlet/, with its commit reachable and its content intact.
//
// The same shape applies to a parked --jobs-target landing. While the launch
// checkout still has the target branch checked out, MergePinned records the
// landed tip only on refs/gauntlet/jobs-target/<branch> (gitx.JobsTargetRef);
// refs/heads/<branch> still points at the pre-run tip. `--all` bundles that
// ref, but `git clone` drops it and the fetch mappings are what put it back.
// Without the mapping a restore verified the bundle, restored every branch,
// and lost exactly the commits the parked ref alone held.

// bundleRecipe extracts the ```sh block that takes the git bundle. The
// section opens with this block, before the state-tree archive, so it is found
// by the line that creates the bundle rather than by the first fence.
func bundleRecipe(t *testing.T) string {
	t.Helper()
	return shBlockInSection(t, "git -C /path/to/repo bundle create",
		"the backup section documents no git bundle recipe", "git bundle")
}

// TestBundleRecipeRestoresUnlandedReviewsAsLocalBranches runs the documented
// block against a repository holding an unlanded review, and requires the
// restored repository to hold it the way the runner reads a review back.
func TestBundleRecipeRestoresUnlandedReviewsAsLocalBranches(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required: a skipped gate reads as a passed archive drill")
	}
	dir := t.TempDir()
	repo, run := gitRepo(t, "package main\n")
	// A review a run kept after a merge that did not land: the commit is on a
	// lane branch and nowhere else, which is the state the section says no
	// copy of the state tree holds.
	branch := gitx.LaneBranch("20260929T164112Z-3930d-l1-lane1-07", "performance")
	run("checkout", "-qb", branch)
	if err := os.WriteFile(filepath.Join(repo, "review.go"),
		[]byte("package main\n\n// the review that did not land\nfunc reviewed() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "perf: the review the merge did not carry")
	head := strings.TrimSpace(runGitIn(t, repo, "rev-parse", "HEAD"))
	run("checkout", "-q", "main")
	// A --jobs-target landing parked while main stayed checked out: the tip
	// is on the side ref only, so a restore that drops that ref loses the
	// landed commit while main still reads as restored.
	parkedRef := gitx.JobsTargetRef("main")
	run("checkout", "-qb", "landed-work")
	if err := os.WriteFile(filepath.Join(repo, "landed.go"),
		[]byte("package main\n\n// landed beside the checked-out branch\nfunc landed() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "perf: landed beside the checked-out branch")
	parkedHead := strings.TrimSpace(runGitIn(t, repo, "rev-parse", "HEAD"))
	run("update-ref", parkedRef, parkedHead)
	run("checkout", "-q", "main")
	run("branch", "-qD", "landed-work")
	// The branch is a name and a commit; nothing on main carries the work, so a
	// restore that loses the branch loses the review itself.
	if strings.Contains(runGitIn(t, repo, "cat-file", "-p", "main"), "reviewed") {
		t.Fatal("the fixture put the review on main, so losing the branch loses nothing")
	}

	bundle := filepath.Join(dir, "repo.bundle")
	restored := filepath.Join(dir, "restored-repo")
	// A previous good bundle at the destination: what an operator restores
	// from today, and what a failed create must not truncate away.
	good := []byte("previous good bundle\n")
	if err := os.WriteFile(bundle, good, 0o644); err != nil {
		t.Fatal(err)
	}
	broken := filepath.Join(dir, "empty-repo")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitIn(t, broken, "init", "-q")
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", bundleRecipeFor(t, broken, bundle, filepath.Join(dir, "never"))).CombinedOutput(); err == nil {
		t.Fatalf("a bundle create that failed reported success:\n%s", out)
	}
	if after, err := os.ReadFile(bundle); err != nil || string(after) != string(good) {
		t.Fatalf("a failed bundle create replaced the previous bundle: %q, err %v", after, err)
	}
	if err := os.WriteFile(bundle, good, 0o644); err != nil {
		t.Fatal(err)
	}
	recipe := bundleRecipeFor(t, repo, bundle, restored)
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", recipe).CombinedOutput(); err != nil {
		t.Fatalf("the documented bundle recipe failed: %v\n%s%s", err, out, recipe)
	}

	// The bundle has to hold the lane branch and the parked jobs-target ref.
	// Without this the failures below read as restore problems when they are
	// create problems.
	if heads := runGitIn(t, dir, "bundle", "list-heads", bundle); !strings.Contains(heads, "refs/heads/"+branch) {
		t.Fatalf("the bundle does not hold the unlanded review branch %s:\n%s", branch, heads)
	} else if !strings.Contains(heads, parkedRef) {
		t.Fatalf("the bundle does not hold the parked jobs-target ref %s:\n%s", parkedRef, heads)
	}

	// And the restored repository has to hold it where the runner looks for it:
	// a local branch, not a remote-tracking ref, because LaneBranches and the
	// merge step both read refs/heads/gauntlet/.
	names := runGitIn(t, restored, "for-each-ref", "--format=%(refname)", "refs/heads")
	if !strings.Contains(names, "refs/heads/"+branch) {
		// Fatal rather than reported and continued: the two assertions below
		// read that same branch, so continuing turns one finding into three
		// failures that all name the same missing ref.
		t.Fatalf("the restored repository has no local branch for the unlanded review %s;\n"+
			"the commits came back as remote-tracking refs, so doctor cannot name them "+
			"and the next run cannot merge them:\n%s", branch, names)
	}
	if got := strings.TrimSpace(runGitIn(t, restored, "rev-parse", "refs/heads/"+branch)); got != head {
		t.Errorf("the restored branch is at %s, the review commit was %s", got, head)
	}
	// The content, not just the ref: a branch pointing at a commit whose tree
	// lost the file is a restore that read back and recovered nothing.
	if !strings.Contains(runGitIn(t, restored, "cat-file", "-p", "refs/heads/"+branch+":review.go"),
		"the review that did not land") {
		t.Errorf("the restored review branch does not carry the review's content")
	}
	// And the parked landing has to come back on its side ref, at its tip,
	// with its content: `git clone` alone drops refs outside refs/heads/, so
	// only the fetch mapping restores it, and refs/heads/main alone would
	// hide the loss behind a branch that looks restored.
	if got := strings.TrimSpace(runGitIn(t, restored, "rev-parse", parkedRef)); got != parkedHead {
		t.Errorf("the restored repository has %s at %s, the parked landing was %s", parkedRef, got, parkedHead)
	}
	if !strings.Contains(runGitIn(t, restored, "cat-file", "-p", parkedRef+":landed.go"),
		"landed beside the checked-out branch") {
		t.Errorf("the restored parked landing does not carry its content")
	}
}

// TestBundleRecipeRunsTwiceOverTheSamePaths is the rerun an on-schedule job
// does every night. The bundle is written to one destination twice, which is
// what the job does, and each drill clones into a directory of its own as the
// page tells an operator to: a block that failed on the second take would pass
// a drill taken once and fail the first scheduled copy after it.
func TestBundleRecipeRunsTwiceOverTheSamePaths(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required: a skipped gate reads as a passed archive drill")
	}
	dir := t.TempDir()
	repo, run := gitRepo(t, "package main\n")
	branch := gitx.LaneBranch("20260929T164112Z-3930d-l1-lane0-03", "security")
	run("checkout", "-qb", branch)
	if err := os.WriteFile(filepath.Join(repo, "review.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "sec: a review that did not land")
	run("checkout", "-q", "main")

	bundle := filepath.Join(dir, "repo.bundle")
	var first []byte
	for i := range 2 {
		recipe := bundleRecipeFor(t, repo, bundle, filepath.Join(dir, "restored-"+strconv.Itoa(i)))
		if out, err := exec.CommandContext(t.Context(), "sh", "-c", recipe).CombinedOutput(); err != nil {
			t.Fatalf("the documented bundle recipe failed on run %d: %v\n%s%s", i+1, err, out, recipe)
		}
		// The second run keeps the first bundle beside the destination
		// before the rename replaces it, so a verified bundle of the
		// wrong repository leaves one generation to restore from.
		if i == 0 {
			var err error
			if first, err = os.ReadFile(bundle); err != nil {
				t.Fatalf("the first bundle run wrote no bundle: %v", err)
			}
		} else {
			prev, err := os.ReadFile(bundle + ".prev")
			if err != nil {
				t.Fatalf("the second bundle run kept no previous bundle: %v", err)
			}
			if string(prev) != string(first) {
				t.Fatalf("the kept previous bundle is %d bytes, not the first bundle", len(prev))
			}
		}
	}
}

// TestBundleRecipeCapturesUncommittedWork pins the half `bundle create --all`
// cannot name: edits an agent cut off before its commit step left only in the
// working tree. Capturing them with a pushed stash failed on an intent-to-add
// entry and on an unfinished merge, and the job then reported a verified backup
// holding none of the work. The source tree must come through as it was.
func TestBundleRecipeCapturesUncommittedWork(t *testing.T) {
	const edited, added = "package main\n\n// in-flight edit\n", "package main\n\n// never committed\n"
	write := func(t *testing.T, path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, prepare := range map[string]func(t *testing.T, repo string, run func(...string)){
		"edits": func(*testing.T, string, func(...string)) {},
		"intent to add": func(_ *testing.T, _ string, run func(...string)) {
			run("add", "-N", "wip.go")
		},
		"unfinished merge": func(t *testing.T, repo string, run func(...string)) {
			run("add", "-A")
			run("commit", "-qm", "ours")
			run("checkout", "-qb", "theirs", "HEAD~1")
			write(t, filepath.Join(repo, "main.go"), "package theirs\n")
			run("commit", "-qam", "theirs")
			run("checkout", "-q", "main")
			if out, err := exec.CommandContext(t.Context(), "git", "-C", repo, "merge", "theirs").CombinedOutput(); err == nil {
				t.Fatalf("the merge did not conflict: %s", out)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			repo, run := gitRepo(t, "package main\n")
			main, wip := filepath.Join(repo, "main.go"), filepath.Join(repo, "wip.go")
			write(t, main, edited)
			write(t, wip, added)
			prepare(t, repo, run)
			want := map[string]string{}
			for _, path := range []string{main, wip} {
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				want[filepath.Base(path)] = string(data)
			}
			before := runGitIn(t, repo, "status", "--porcelain")

			bundle, restored := filepath.Join(dir, "repo.bundle"), filepath.Join(dir, "restored-repo")
			recipe := bundleRecipeFor(t, repo, bundle, restored)
			if out, err := exec.CommandContext(t.Context(), "sh", "-c", recipe).CombinedOutput(); err != nil {
				t.Fatalf("the documented bundle recipe failed: %v\n%s%s", err, out, recipe)
			}
			if after := runGitIn(t, repo, "status", "--porcelain"); after != before {
				t.Errorf("the capture changed the source tree from\n%sto\n%s", before, after)
			}
			if left := partialsBeside(t, bundle, ".*"); len(left) != 0 {
				t.Errorf("the job left %v beside the bundle", left)
			}
			runGitIn(t, restored, "cherry-pick", "--no-commit", "gauntlet/wip")
			for file, content := range want {
				if data, err := os.ReadFile(filepath.Join(restored, file)); err != nil || string(data) != content {
					t.Errorf("%s was restored as %q (%v), want %q", file, data, err, content)
				}
			}
		})
	}
}

// TestBundleRecipeLeavesTheStashAlone runs the block over a clean tree whose
// owner has a stash. `git stash push` saves nothing there and still exits 0, so
// a recipe that took `stash@{0}` for its own capture applied that stash to the
// tree and dropped it.
func TestBundleRecipeLeavesTheStashAlone(t *testing.T) {
	dir := t.TempDir()
	repo, run := gitRepo(t, "package main\n")
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\n// set aside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("stash", "push", "-q")
	run("update-ref", "refs/heads/gauntlet/wip", "HEAD")
	stash := runGitIn(t, repo, "stash", "list")

	bundle := filepath.Join(dir, "repo.bundle")
	recipe := bundleRecipeFor(t, repo, bundle, filepath.Join(dir, "restored-repo"))
	if out, err := exec.CommandContext(t.Context(), "sh", "-c", recipe).CombinedOutput(); err != nil {
		t.Fatalf("the documented bundle recipe failed: %v\n%s%s", err, out, recipe)
	}
	if after := runGitIn(t, repo, "stash", "list"); after != stash {
		t.Errorf("the stash went from %q to %q", stash, after)
	}
	if status := runGitIn(t, repo, "status", "--porcelain"); status != "" {
		t.Errorf("the job changed a clean tree:\n%s", status)
	}
	if heads := runGitIn(t, dir, "bundle", "list-heads", bundle); strings.Contains(heads, "refs/heads/gauntlet/wip") {
		t.Errorf("a clean tree's bundle carries a stale capture:\n%s", heads)
	}
}

// bundleRecipeFor is the recipe as the page prints it with its placeholders
// pointed at scratch: the repository is one this test built, the bundle and
// the restored clone are under the test's own temporary directory, and nothing
// is left pointing at the paths the documentation shows as examples.
func bundleRecipeFor(t *testing.T, repo, bundle, restored string) string {
	t.Helper()
	recipe := bundleRecipe(t)
	recipe = strings.ReplaceAll(recipe, "/path/to/repo", repo)
	recipe = strings.ReplaceAll(recipe, "/path/on/other-storage/repo.bundle", bundle)
	recipe = strings.ReplaceAll(recipe, "/path/to/restored-repo", restored)
	if strings.Contains(recipe, "/path/") {
		t.Fatalf("the bundle block names a path this drill did not substitute:\n%s", recipe)
	}
	return recipe
}

// runGitIn runs one git command in a directory and returns its output.
// gitRepo's runner takes no directory, and the restored repository is a
// different tree from the one under test.
func runGitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s in %s: %v: %s", strings.Join(args, " "), dir, err, out)
	}
	return string(out)
}

// partialsBeside lists the temporaries the recipe left next to a
// destination, the shapes a killed or failed job leaves behind. Suffixes
// are glob tails appended to dest; the default is the one per-job
// temporary shape.
func partialsBeside(t *testing.T, dest string, suffixes ...string) []string {
	t.Helper()
	var out []string
	if len(suffixes) == 0 {
		suffixes = []string{".*.partial"}
	}
	for _, suffix := range suffixes {
		matches, err := filepath.Glob(dest + suffix)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, matches...)
	}
	return out
}

// TestBundleRecipeKeepsTheLastGoodBundle pins the recipe's per-job
// temporary. `git bundle create` truncates its target before writing (see
// the block in docs/RUNS.md), so the recipe builds into a per-job temporary,
// verifies that copy, records its bytes, and renames it into place. A killed
// job then leaves only its own temporary and lock: later jobs write through
// other names and never meet a stale lock on the destination. This points
// the recipe at a `git` whose bundle create writes a cut file beside a stale
// lock and fails, which is what an interrupted job leaves behind, and
// requires the previous bundle untouched and no lock on the destination.
func TestBundleRecipeKeepsTheLastGoodBundle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required: a skipped gate reads as a passed archive drill")
	}
	dir := t.TempDir()
	repo, _ := gitRepo(t, "package main\n")
	bundle := filepath.Join(dir, "repo.bundle")

	// A first, good bundle at the destination: what an operator restores
	// from today.
	if out, err := exec.CommandContext(t.Context(), "sh", "-c",
		bundleRecipeFor(t, repo, bundle, filepath.Join(dir, "restored-0"))).CombinedOutput(); err != nil {
		t.Fatalf("the first run of the recipe failed: %v\n%s", err, out)
	}
	good, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatalf("the recipe wrote no bundle: %v", err)
	}
	if out := runGitIn(t, repo, "bundle", "verify", bundle); !strings.Contains(out, "is okay") {
		t.Fatalf("the first bundle does not verify: %s", out)
	}
	if left := partialsBeside(t, bundle, ".*.partial", ".*.partial.lock"); len(left) != 0 {
		t.Errorf("the successful run left %v beside the bundle", left)
	}

	// The second job writes half a bundle and fails, which is what a
	// destination that filled up does.
	cut := t.TempDir()
	stub := filepath.Join(cut, "git")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n"+
		"# git, standing in for a killed bundle job: bundle create writes a\n"+
		"# cut file and a stale lock beside its output, then fails. The\n"+
		"# recipe reaches it as `git -C <repo> bundle create <out> --all`,\n"+
		"# so the output is the argument after the create.\n"+
		"out=\n"+
		"last=\n"+
		"for a in \"$@\"; do\n"+
		"  if [ \"$last\" = create ]; then out=$a; break; fi\n"+
		"  last=$a\n"+
		"done\n"+
		"if [ -n \"$out\" ]; then\n"+
		"  printf 'not a bundle' >\"$out\"\n"+
		"  printf 'lock' >\"$out.lock\"\n"+
		"  exit 1\n"+
		"fi\n"+
		"exec /usr/bin/git \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c",
		bundleRecipeFor(t, repo, bundle, filepath.Join(dir, "restored-1")))
	cmd.Env = append(without(os.Environ(), "PATH="),
		"PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the failing bundle job reported success, so nothing checked it:\n%s", out)
	}

	after, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatalf("the failed run removed the bundle at the destination: %v", err)
	}
	if string(after) != string(good) {
		t.Fatalf("the failed run replaced a good bundle with %d bytes of a new one, "+
			"so the copy that verified a moment ago is gone", len(after))
	}
	// Nothing half-written, and in particular no lock on the destination
	// itself, is left where a later run has to clear it by hand.
	if left := partialsBeside(t, bundle, ".*.partial", ".*.partial.lock"); len(left) != 0 {
		t.Errorf("the failed run left %v beside the bundle", left)
	}
	if _, err := os.Stat(bundle + ".lock"); err == nil {
		t.Errorf("the failed run left a lock on the bundle itself, so the next scheduled job fails until it is removed by hand")
	}
}

// TestBundleRecipeRefusesAnUnrecordedBundle pins the bytes record before
// the rename, the same record the state-tree archive carries. Recording
// only the directory after the move names blocks a power cut may never have
// flushed, so the destination can hold a verified name over a truncated
// bundle while the previous good copy is already replaced. The sync stub
// fails its first call, which is the bytes record on the partial, so the
// rename never happens and the previous bundle is untouched.
func TestBundleRecipeRefusesAnUnrecordedBundle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required: a skipped gate reads as a passed archive drill")
	}
	dir := t.TempDir()
	repo, _ := gitRepo(t, "package main\n")
	bundle := filepath.Join(dir, "repo.bundle")
	good := []byte("previous good bundle\n")
	if err := os.WriteFile(bundle, good, 0o644); err != nil {
		t.Fatal(err)
	}
	cut := t.TempDir()
	log := filepath.Join(dir, "sync.log")
	if err := os.WriteFile(filepath.Join(cut, "sync"), []byte("#!/bin/sh\n"+
		"# sync, standing in for the bundle records: it notes that it was\n"+
		"# asked, then fails, which is bytes a reboot will not remember.\n"+
		"printf '%s\n' \"$*\" >>'"+log+"'\n"+
		"exit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sh", "-c",
		bundleRecipeFor(t, repo, bundle, filepath.Join(dir, "restored-sync")))
	cmd.Env = append(without(os.Environ(), "PATH="),
		"PATH="+cut+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("a job that could not record the bundle reported success:\n%s", out)
	}
	asked, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("the recipe never asked to record the bundle: %v", err)
	}
	if !strings.Contains(string(asked), bundle+".") || !strings.Contains(string(asked), ".partial") {
		t.Errorf("the recipe recorded %q, want the temporary bundle's bytes before the rename", asked)
	}
	after, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatalf("the failed record removed the bundle at the destination: %v", err)
	}
	if string(after) != string(good) {
		t.Fatal("an unrecorded bundle replaced the previous good copy")
	}
	if left := partialsBeside(t, bundle, ".*.partial", ".*.partial.lock"); len(left) != 0 {
		t.Errorf("the failed record left %v beside the bundle", left)
	}
}
