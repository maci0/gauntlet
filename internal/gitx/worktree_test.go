// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// commitFix writes fix.go into the worktree and commits it, the one review
// change every finish-path test needs before it has anything to merge, reset,
// or leave behind. It reports whether the commit had anything to record.
func commitFix(t *testing.T, ctx context.Context, wt *Worktree) bool {
	t.Helper()
	if err := os.WriteFile(filepath.Join(wt.Dir, "fix.go"),
		[]byte("package fix\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := wt.CommitAll(ctx, "sec-review: automated review fixes")
	if err != nil {
		t.Fatal(err)
	}
	return changed
}

// The finish path runs under retries, hot reloads, and loop after loop, so
// each step must survive being executed twice: a second pass leaves the same
// state the first one did. These tests pin that, because the property is what
// lets the runner treat "did this already happen?" as a question git answers.

func TestCommitAllTwiceCommitsOnce(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	if !commitFix(t, ctx, wt) {
		t.Fatal("the first commit must report that something was committed")
	}
	one, err := r.Tip(ctx, wt.Branch)
	if err != nil {
		t.Fatal(err)
	}

	changed, err := wt.CommitAll(ctx, "sec-review: automated review fixes")
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("a second commit with nothing staged must report false")
	}
	two, err := r.Tip(ctx, wt.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if one != two {
		t.Fatalf("a repeated CommitAll moved the branch: %s != %s", one, two)
	}
}

func TestResetToBaseRestoresAndConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	// What a failed attempt leaves behind: an edited tracked file, a staged
	// tracked file, and an untracked scratch file.
	if err := os.WriteFile(filepath.Join(wt.Dir, "fix.go"),
		[]byte("package fix\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := &Repo{Dir: wt.Dir}
	if _, err := sub.run(ctx, 30*time.Second, "add", "-A"); err != nil {
		t.Fatal(err)
	}

	if err := wt.ResetToBase(ctx); err != nil {
		t.Fatal(err)
	}
	assertWorktreeMatchesBase(t, ctx, r, wt, base)

	// A second reset over an already-restored checkout must be a no-op, not
	// an error: the retry path calls it before every attempt.
	if err := wt.ResetToBase(ctx); err != nil {
		t.Fatalf("a repeated ResetToBase must succeed: %v", err)
	}
	assertWorktreeMatchesBase(t, ctx, r, wt, base)
}

// An agent that switched the checkout to a branch of the user's leaves that
// branch where it was, however its attempt is undone.
func TestUndoingAnAttemptKeepsTheBranchItSwitchedTo(t *testing.T) {
	ctx := context.Background()
	inWorktree := func(undo func(*Worktree) error, onOwn bool) func(*testing.T, *Repo, func(string)) {
		return func(t *testing.T, r *Repo, attempt func(dir string)) {
			base := gitOut(t, r.Dir, "rev-parse", "HEAD")
			wt, err := r.AddWorktree(ctx, "a-review", "undo", base)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
			own := wt.Branch
			attempt(wt.Dir)
			if err := undo(wt); err != nil {
				t.Fatal(err)
			}
			if got := gitOut(t, wt.Dir, "status", "--porcelain"); got != "" {
				t.Errorf("the checkout is not clean: %q", got)
			}
			if got := gitOut(t, wt.Dir, "rev-parse", "HEAD"); got != base {
				t.Errorf("HEAD = %s, want the base %s", got, base)
			}
			branch, err := (&Repo{Dir: wt.Dir}).CurrentBranch(ctx)
			if want := map[bool]string{true: own}[onOwn]; err != nil || branch != want {
				t.Errorf("the checkout is on %q (%v), want %q", branch, err, want)
			}
		}
	}
	inPlace := func(detached bool) func(*testing.T, *Repo, func(string)) {
		return func(t *testing.T, r *Repo, attempt func(dir string)) {
			if detached {
				gitIn(t, r.Dir, "switch", "-q", "--detach")
			}
			where := func() string {
				branch, err := r.CurrentBranch(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return branch + " " + gitOut(t, r.Dir, "rev-parse", "HEAD")
			}
			before := where()
			snap, err := r.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			attempt(r.Dir)
			if err := r.Restore(ctx, snap); err != nil {
				t.Fatal(err)
			}
			if got := where(); got != before {
				t.Errorf("HEAD = %q, want %q", got, before)
			}
			if got := gitOut(t, r.Dir, "status", "--porcelain"); got != "" {
				t.Errorf("the tree is not clean: %q", got)
			}
		}
	}
	for name, undone := range map[string]func(*testing.T, *Repo, func(string)){
		"reset to base":       inWorktree(func(w *Worktree) error { return w.ResetToBase(ctx) }, true),
		"discard":             inWorktree(func(w *Worktree) error { return w.DiscardCurrent(ctx) }, false),
		"restore in place":    inPlace(false),
		"restore onto a HEAD": inPlace(true),
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			start := gitOut(t, r.Dir, "rev-parse", "--abbrev-ref", "HEAD")
			gitIn(t, r.Dir, "switch", "-qc", "feature")
			gitIn(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "the user's work")
			feature := gitOut(t, r.Dir, "rev-parse", "HEAD")
			gitIn(t, r.Dir, "switch", "-q", start)

			undone(t, r, func(dir string) {
				gitIn(t, dir, "switch", "-q", "feature")
				if err := os.WriteFile(filepath.Join(dir, "fix.go"), []byte("package fix\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitIn(t, dir, "add", "-A")
			})

			if got := gitOut(t, r.Dir, "rev-parse", "refs/heads/feature"); got != feature {
				t.Errorf("the user's branch moved from %s to %s", feature, got)
			}
		})
	}
}

func TestAdvanceDiscardsFailedEdits(t *testing.T) {
	for _, staged := range []bool{false, true} {
		name := "unstaged"
		if staged {
			name = "staged"
		}
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			ctx := context.Background()
			base, err := r.Tip(ctx, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			wt, err := r.AddWorktree(ctx, "lane-0", "advance", base)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
			branch := wt.Branch
			for _, path := range []string{"main.go", "scratch.go"} {
				if err := os.WriteFile(filepath.Join(wt.Dir, path), []byte("failed edit\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			sub := &Repo{Dir: wt.Dir}
			if staged {
				if _, err := sub.run(ctx, gitNormal, "add", "-A"); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := wt.Advance(ctx, base); err != nil {
					t.Fatal(err)
				}
				changes, err := sub.Status(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(changes.Tracked) != 0 || len(changes.Untracked) != 0 {
					t.Fatalf("failed edits survived advancement: %+v", changes)
				}
				if wt.Branch != "" || wt.Base() != base {
					t.Fatalf("advanced worktree: branch=%q base=%q", wt.Branch, wt.Base())
				}
				if tip, err := sub.Tip(ctx, "HEAD"); err != nil || tip != base {
					t.Fatalf("HEAD=%q, want %q: %v", tip, base, err)
				}
				if current, err := sub.CurrentBranch(ctx); err != nil || current != "" {
					t.Fatalf("checkout is not detached: %q: %v", current, err)
				}
				if tip, err := r.Tip(ctx, branch); err != nil || tip != base {
					t.Fatalf("original branch moved: %q, want %q: %v", tip, base, err)
				}
			}
		})
	}
}

func TestStartBranchTwiceConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1-lane0", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	branch := "gauntlet/run-l1-lane0-00/sec-review"
	if err := wt.StartBranch(ctx, branch, base); err != nil {
		t.Fatal(err)
	}
	if wt.Branch != branch {
		t.Fatalf("StartBranch left Branch=%q, want %s", wt.Branch, branch)
	}
	one, err := r.Tip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	if one != base {
		t.Fatalf("new branch is at %s, want base %s", one, base)
	}

	if err := wt.StartBranch(ctx, branch, base); err != nil {
		t.Fatalf("a repeated StartBranch on the same empty branch must succeed: %v", err)
	}
	two, err := r.Tip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	if two != one {
		t.Fatalf("a repeated StartBranch moved the branch: %s != %s", two, one)
	}

	// Detached, the branch still exists at base: a killed attempt leaves that,
	// and the next StartBranch must check it out rather than fail on switch -c.
	if err := wt.Advance(ctx, base); err != nil {
		t.Fatal(err)
	}
	if err := wt.StartBranch(ctx, branch, base); err != nil {
		t.Fatalf("StartBranch on a leftover empty branch must succeed: %v", err)
	}
	if wt.Branch != branch {
		t.Fatalf("recovered StartBranch left Branch=%q, want %s", wt.Branch, branch)
	}
	three, err := r.Tip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}
	if three != base {
		t.Fatalf("recovered branch moved: %s != %s", three, base)
	}
}

func TestRenameBranchTwiceConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "layer-0", "run-l1-stack", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	provisional := "review/01-sec-review-wip-abc123"
	if err := wt.StartBranch(ctx, provisional, base); err != nil {
		t.Fatal(err)
	}
	final := "review/01-sec-reviewer-topic"
	if err := wt.RenameBranch(ctx, final); err != nil {
		t.Fatal(err)
	}
	if wt.Branch != final {
		t.Fatalf("rename left Branch=%q, want %s", wt.Branch, final)
	}

	// A killed run that already renamed replays the rename: the worktree's
	// handle still carries the provisional name, and the second call has to
	// land on the state the first produced instead of failing on a missing
	// source branch.
	wt.Branch = provisional
	if err := wt.RenameBranch(ctx, final); err != nil {
		t.Fatalf("a repeated rename of the same pair must succeed: %v", err)
	}
	if wt.Branch != final {
		t.Fatalf("repeated rename left Branch=%q, want %s", wt.Branch, final)
	}
	if tip, err := r.Tip(ctx, final); err != nil || tip != base {
		t.Fatalf("repeated rename moved the branch: %q, %v", tip, err)
	}
	if _, err := r.Tip(ctx, "refs/heads/"+provisional); err == nil {
		t.Fatal("provisional branch survived the rename")
	}
}

func TestStartBranchRejectsExistingWork(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1-lane0", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	branch := "gauntlet/run-l1-lane0-00/sec-review"
	if err := wt.StartBranch(ctx, branch, base); err != nil {
		t.Fatal(err)
	}
	commitFix(t, ctx, wt)
	kept, err := r.Tip(ctx, branch)
	if err != nil {
		t.Fatal(err)
	}

	if err := wt.StartBranch(ctx, branch, base); err == nil {
		t.Fatal("StartBranch over a branch with commits must fail")
	} else if !strings.Contains(err.Error(), "already exists at") {
		t.Fatalf("leftover-work error = %v, want it to name both tips", err)
	}
	if got, err := r.Tip(ctx, branch); err != nil || got != kept {
		t.Fatalf("the kept branch was modified: %s != %s (%v)", got, kept, err)
	}
}

func assertWorktreeMatchesBase(t *testing.T, ctx context.Context, r *Repo, wt *Worktree, base string) {
	t.Helper()
	sub := &Repo{Dir: wt.Dir}
	changes, err := sub.Status(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes.Tracked) > 0 || len(changes.Untracked) > 0 {
		t.Fatalf("the checkout is not back to base: tracked=%v untracked=%v",
			changes.Tracked, changes.Untracked)
	}
	tip, err := r.Tip(ctx, wt.Branch)
	if err != nil {
		t.Fatal(err)
	}
	if tip != base {
		t.Fatalf("the branch moved during the review: %s != %s", tip, base)
	}
}

func TestSquashInNamesTheConflictedPaths(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	// Two checkouts of the same base rewrite the same line differently.
	write := func(w *Worktree, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(w.Dir, "main.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := w.CommitAll(ctx, "change"); err != nil {
			t.Fatal(err)
		}
	}
	first, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	write(first, "package main\n\nfunc main() { a() }\n")
	second, err := r.AddWorktree(ctx, "b-review", "t2", base)
	if err != nil {
		t.Fatal(err)
	}
	write(second, "package main\n\nfunc main() { b() }\n")

	// A conflicted non-ASCII filename must come back with its bytes intact:
	// git's default core.quotePath turns é into C escapes, a form neither
	// Unresolved nor the conflict prompt can match to the real file.
	cafe := filepath.Join(first.Dir, "café-notes.md")
	if err := os.WriteFile(cafe, []byte("from first\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := first.CommitAll(ctx, "café change"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second.Dir, "café-notes.md"), []byte("from second\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := second.CommitAll(ctx, "café counterchange"); err != nil {
		t.Fatal(err)
	}

	paths, err := second.SquashIn(ctx, first.Branch)
	if err != nil {
		t.Fatalf("SquashIn: %v", err)
	}
	slices.Sort(paths)
	wantPaths := []string{"café-notes.md", "main.go"}
	if !slices.Equal(paths, wantPaths) {
		t.Fatalf("conflicted paths = %q, want %q", paths, wantPaths)
	}
	left, err := second.Unresolved(ctx, paths)
	if err != nil {
		t.Fatalf("Unresolved: %v", err)
	}
	if len(left) != 2 {
		t.Fatalf("Unresolved = %q, want both files that still carry markers", left)
	}

	// Resolving means the markers are gone, whoever removed them.
	if err := os.WriteFile(filepath.Join(second.Dir, "café-notes.md"), []byte("merged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write(second, "package main\n\nfunc main() { a(); b() }\n")
	left, err = second.Unresolved(ctx, paths)
	if err != nil {
		t.Fatalf("Unresolved: %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("Unresolved = %q after the markers were removed", left)
	}
	// A path that no longer exists counts as resolved: deleting the file is a
	// valid answer to a delete/modify conflict.
	left, err = second.Unresolved(ctx, []string{"gone.go"})
	if err != nil {
		t.Fatalf("Unresolved: %v", err)
	}
	if len(left) != 0 {
		t.Fatalf("Unresolved = %q for a file that is not there", left)
	}
}

// CommitAll stages the whole checkout, so the scan a caller runs over "what
// will be committed" has to include the files the resolver touched outside the
// conflict, and the scope is what tells it those paths exist.
func TestCommitScopeCoversUnrelatedEdits(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	if err := os.WriteFile(filepath.Join(wt.Dir, "notes.md"),
		[]byte("<<<<<<< HEAD\nhalf-resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Dir, "scratch.md"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	scope, err := wt.CommitScope(ctx)
	if err != nil {
		t.Fatalf("CommitScope: %v", err)
	}
	slices.Sort(scope)
	if want := []string{"notes.md", "scratch.md"}; !slices.Equal(scope, want) {
		t.Fatalf("CommitScope = %q, want %q", scope, want)
	}
	left, err := wt.Unresolved(ctx, scope)
	if err != nil {
		t.Fatalf("Unresolved: %v", err)
	}
	if !slices.Equal(left, []string{"notes.md"}) {
		t.Fatalf("Unresolved = %q, want the marked file in the commit scope", left)
	}
}

// What git merged by itself needs no scan, and a scan of it can only refuse: a
// symlink is not opened, and a file about conflict markers holds one.
func TestCommitScopeLeavesOutWhatGitMerged(t *testing.T) {
	r := newRepo(t)
	ctx := t.Context()
	write := func(w *Worktree, name, body string) {
		t.Helper()
		path := filepath.Join(w.Dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	var cut []*Worktree
	for _, tag := range []string{"ours", "theirs"} {
		w, err := r.AddWorktree(ctx, "a-review", tag, base)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = w.Remove(context.WithoutCancel(ctx)) }()
		write(w, "main.go", "package "+tag+"\n")
		if tag == "theirs" {
			write(w, "markers.md", "<<<<<<< opens a conflict\n")
			write(w, "edited.md", "merged\n")
			if err := os.Symlink("markers.md", filepath.Join(w.Dir, "link.md")); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := w.CommitAll(ctx, tag); err != nil {
			t.Fatal(err)
		}
		cut = append(cut, w)
	}
	ours, theirs := cut[0], cut[1]
	if paths, err := ours.SquashIn(ctx, theirs.Branch); err != nil || !slices.Equal(paths, []string{"main.go"}) {
		t.Fatalf("SquashIn = %q, %v, want a conflict in main.go", paths, err)
	}
	write(ours, "main.go", "package both\n")
	write(ours, "edited.md", "merged, then edited\n")
	write(ours, "sub/deep/new.go", "package deep\n")

	scope, err := ours.CommitScope(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(scope)
	if want := []string{"edited.md", "main.go", "sub/deep/new.go"}; !slices.Equal(scope, want) {
		t.Errorf("CommitScope = %q, want what the resolver wrote, %q", scope, want)
	}
	if left, err := ours.Unresolved(ctx, scope); err != nil || len(left) > 0 {
		t.Errorf("Unresolved = %q, %v, want a resolution", left, err)
	}

	// Staging a marker does not hide it.
	write(ours, "edited.md", "<<<<<<< left\n")
	gitIn(t, ours.Dir, "add", "edited.md")
	scope, err = ours.CommitScope(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if left, err := ours.Unresolved(ctx, scope); err != nil || !slices.Equal(left, []string{"edited.md"}) {
		t.Errorf("Unresolved = %q, %v, want the staged marker", left, err)
	}
}

// A path that cannot be read proves nothing either way. Silently reading it
// as "resolved" is how markers reach history behind a permissions problem, so
// the scan must fail instead and the caller must keep the branch.
func TestUnresolvedFailsOnAnUnreadablePath(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	// A directory named like a conflicted file is readable by nobody:
	// os.ReadFile fails with something other than not-exist.
	if err := os.Mkdir(filepath.Join(wt.Dir, "blocked.go"), 0o755); err != nil {
		t.Fatal(err)
	}
	left, err := wt.Unresolved(ctx, []string{"blocked.go"})
	if err == nil {
		t.Fatal("Unresolved reported success for a path it could not read")
	}
	if len(left) != 0 {
		t.Fatalf("Unresolved = %q along with the error; want nothing claimed either way", left)
	}
}

// A file the scan could not open for want of descriptors may still hold a
// conflict marker, so it has to fail the scan the way an unreadable path does,
// or the resolution is committed. The soft limit is lowered first: the default
// one equals the hard limit under the Go runtime, and a test binary that opens
// that many files can take every descriptor the system has.
func TestUnresolvedFailsWithoutDescriptors(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	path := filepath.Join(wt.Dir, "notes.md")
	if err := os.WriteFile(path, []byte("resolved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
		t.Fatal(err)
	}
	low := limit
	low.Cur = min(limit.Cur, 256)
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &low); err != nil {
		t.Fatal(err)
	}
	var held []*os.File
	defer func() {
		for _, f := range held {
			f.Close()
		}
		if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &limit); err != nil {
			t.Error(err)
		}
	}()
	for {
		f, err := os.Open(path)
		if errors.Is(err, syscall.EMFILE) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, f)
	}
	left, err := wt.Unresolved(ctx, []string{"notes.md"})
	if !errors.Is(err, syscall.EMFILE) {
		t.Fatalf("Unresolved = %v, want the open that failed", err)
	}
	if len(left) != 0 {
		t.Fatalf("Unresolved = %q along with the error; want nothing claimed either way", left)
	}
	if !strings.Contains(err.Error(), "notes.md") {
		t.Fatalf("Unresolved error %v does not name the file", err)
	}
}

func TestSquashInReportsAMergeNobodyCanResolve(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	w, err := r.AddWorktree(ctx, "a-review", "t1", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = w.Remove(context.WithoutCancel(ctx)) }()
	if _, err := w.SquashIn(ctx, "refs/heads/does-not-exist"); err == nil {
		t.Fatal("merging a branch that does not exist should fail, not report a conflict")
	}
}

func TestCurrentBranchDistinguishesDetachedFromError(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	got, err := r.CurrentBranch(ctx)
	if err != nil || got != "main" {
		t.Fatalf("on a branch: got %q, %v; want main, nil", got, err)
	}

	gitIn(t, r.Dir, "checkout", "-q", "--detach")
	got, err = r.CurrentBranch(ctx)
	if err != nil || got != "" {
		t.Fatalf("detached HEAD: got %q, %v; want empty, nil", got, err)
	}

	outside := Open(t.TempDir())
	if _, err := outside.CurrentBranch(ctx); err == nil {
		t.Fatal("outside a repository CurrentBranch must fail, not report detached HEAD")
	}
}

func TestHasCommitDistinguishesMissingFromError(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	head, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	has, err := r.HasCommit(ctx, head)
	if err != nil || !has {
		t.Fatalf("HEAD should be present: has=%v err=%v", has, err)
	}

	missing := strings.Repeat("b", 40)
	has, err = r.HasCommit(ctx, missing)
	if err != nil || has {
		t.Fatalf("a missing object is false, nil; got has=%v err=%v", has, err)
	}

	outside := Open(t.TempDir())
	if _, err := outside.HasCommit(ctx, missing); err == nil {
		t.Fatal("outside a repository HasCommit must fail, not report the object missing")
	}
}

// A revision expression is not a sha, and an option is not a sha either. Both
// have to be refused before they reach git: "HEAD" would answer a question
// about the wrong commit, and "--output=<path>" would land in the argument
// position where rev-parse treats it as a file to write.
func TestHasCommitRefusesAnythingThatIsNotASha(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	marker := filepath.Join(t.TempDir(), "pwned")
	for _, name := range []string{
		"HEAD",
		"main",
		"zz",
		"",
		"--output=" + marker,
		strings.Repeat("a", 39),
	} {
		has, err := r.HasCommit(ctx, name)
		if err != nil || has {
			t.Errorf("HasCommit(%q) = %v, %v; want false, nil", name, has, err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("HasCommit passed an option through to rev-parse, which wrote a file")
	}
}

// The sweep deletes what HEAD contains and counts what it deleted: an unrelated
// branch, one with a commit of its own, and one checked out in a worktree stay.
func TestDeleteMergedBranchesMatchingKeepsWork(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "branch", "gauntlet/run-lane-0")
	gitIn(t, r.Dir, "branch", "gauntlet/run-lane-1")
	gitIn(t, r.Dir, "branch", "other-branch")
	gitIn(t, r.Dir, "config", "column.ui", "always")
	gitIn(t, r.Dir, "worktree", "add", "-q", "-b", "gauntlet/run-lane-2", t.TempDir())
	gitIn(t, r.Dir, "switch", "-qc", "gauntlet/run-lane-3")
	gitIn(t, r.Dir, "commit", "-q", "--allow-empty", "-m", "work")
	gitIn(t, r.Dir, "switch", "-q", "main")

	n, err := r.DeleteMergedBranchesMatching(context.Background(), "gauntlet/run-lane*")
	if err != nil || n != 2 {
		t.Errorf("deleted %d branches, %v; want 2", n, err)
	}
	want := "gauntlet/run-lane-2\ngauntlet/run-lane-3\nmain\nother-branch"
	if got := gitOut(t, r.Dir, "branch", "--list", "--no-column", "--format=%(refname:short)"); got != want {
		t.Errorf("branches left:\n%s\nwant:\n%s", got, want)
	}
}

// A directory that is not a repository cannot list its branches, which is not
// a sweep that found nothing to do.
func TestDeleteMergedBranchesMatchingReportsFailure(t *testing.T) {
	notRepo := Open(t.TempDir())
	_, err := notRepo.DeleteMergedBranchesMatching(context.Background(), "gauntlet/run-lane*")
	if err == nil || !strings.Contains(err.Error(), "list branches matching") {
		t.Fatalf("a sweep that could not list its pattern: %v", err)
	}
}

func TestRemoveTwiceConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatalf("first Remove failed: %v", err)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatalf("second Remove on already-removed worktree failed: %v", err)
	}
}

func TestRemoveMissingDirConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-01", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(wt.Dir); err != nil {
		t.Fatal(err)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatalf("Remove on deleted worktree dir failed: %v", err)
	}
}

func TestAddWorktreeConvergesOnOrphanedDir(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an unmanaged/orphaned directory left by a crashed run
	// where git metadata was pruned or never created.
	tag := "run-l1-02"
	slug := BranchSlug("sec-review")
	orphanedDir := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot), tag+"-"+slug)
	if err := os.MkdirAll(orphanedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanedDir, "leftover.txt"), []byte("debris\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wt, err := r.AddWorktree(ctx, "sec-review", tag, base)
	if err != nil {
		t.Fatalf("AddWorktree failed on orphaned directory: %v", err)
	}
	defer func() { _ = wt.Remove(ctx) }()

	// The worktree checkout must be functional and clean.
	if _, err := os.Stat(filepath.Join(wt.Dir, "leftover.txt")); !os.IsNotExist(err) {
		t.Fatal("leftover file from crashed run should have been cleaned up")
	}
}

func TestRemovePrunedMetadataConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-03", base)
	if err != nil {
		t.Fatal(err)
	}
	dir := wt.Dir

	// Simulate worktree prune while dir remains (for example, metadata removed manually or pruned).
	// We prune git's metadata by temporarily renaming dir, running prune, and renaming back.
	tmpDir := dir + "-tmp"
	if err := os.Rename(dir, tmpDir); err != nil {
		t.Fatal(err)
	}
	r.PruneWorktrees(ctx)
	if err := os.Rename(tmpDir, dir); err != nil {
		t.Fatal(err)
	}

	// wt.Remove must converge: remove the directory and succeed even though
	// git's worktree metadata is no longer present.
	if err := wt.Remove(ctx); err != nil {
		t.Fatalf("Remove on pruned metadata failed: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("worktree dir %s should be removed", dir)
	}
}

func TestRemovedWorktreeMethodsAreSafe(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-04", base)
	if err != nil {
		t.Fatal(err)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatal(err)
	}

	// All methods on removed worktree (with empty Dir) must return safe errors or no-op,
	// never touching the parent repository.
	if err := wt.ResetToBase(ctx); err != nil {
		t.Fatalf("ResetToBase on removed worktree failed: %v", err)
	}
	if err := wt.DiscardCurrent(ctx); err != nil {
		t.Fatalf("DiscardCurrent on removed worktree failed: %v", err)
	}
	if _, err := wt.CommitAll(ctx, "msg"); err == nil {
		t.Fatal("CommitAll on removed worktree should return error")
	}
	if err := wt.Advance(ctx, base); err == nil {
		t.Fatal("Advance on removed worktree should return error")
	}
	if _, err := wt.SquashIn(ctx, "branch"); err == nil {
		t.Fatal("SquashIn on removed worktree should return error")
	}
	if err := wt.StartBranch(ctx, "branch", base); err == nil {
		t.Fatal("StartBranch on removed worktree should return error")
	}
	if err := wt.RenameBranch(ctx, "new-name"); err == nil {
		t.Fatal("RenameBranch on removed worktree should return error")
	}
}

func TestCleanWorktreeRoot(t *testing.T) {
	r := newRepo(t)
	root := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))

	// CleanWorktreeRoot when worktreeRoot does not exist is a safe no-op: the
	// call must not create the root or the .gauntlet parent it would remove.
	r.CleanWorktreeRoot()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("CleanWorktreeRoot created the missing root %s: %v", root, err)
	}
	if _, err := os.Stat(filepath.Dir(root)); !os.IsNotExist(err) {
		t.Fatalf("CleanWorktreeRoot created the missing parent %s: %v", filepath.Dir(root), err)
	}

	// When worktreeRoot is empty, CleanWorktreeRoot removes it and its parent .gauntlet
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	r.CleanWorktreeRoot()
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("CleanWorktreeRoot failed to remove empty root %s", root)
	}
	gauntletDir := filepath.Dir(root)
	if _, err := os.Stat(gauntletDir); !os.IsNotExist(err) {
		t.Fatalf("CleanWorktreeRoot failed to remove empty parent %s", gauntletDir)
	}

	// When worktreeRoot contains remaining files, os.Remove fails safely and preserves them
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(root, "remaining.txt")
	if err := os.WriteFile(keepFile, []byte("preserve me"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.CleanWorktreeRoot()
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("CleanWorktreeRoot deleted non-empty root content: %v", err)
	}
}

// A killed run leaves its checkouts on disk, and CleanWorktreeRoot cannot
// remove them: os.Remove fails on a non-empty root, so one interrupted run
// would pin every checkout it left, each a full copy of the tree, for every
// run after it. The startup sweep is what reclaims them.
func TestSweepWorktreeRootReclaimsKilledRun(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	root := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	// Two checkouts from two loops, as a --jobs run cut before it was killed
	// would leave them, plus their branches still registered with git.
	for _, name := range []string{"run-l1-lane-0", "run-l2-lane-0"} {
		if _, err := r.AddWorktree(ctx, name, "tag", base); err != nil {
			t.Fatal(err)
		}
	}
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 2 {
		t.Fatalf("test setup: want 2 checkouts under %s, got %d", root, len(dirs))
	}

	// CleanWorktreeRoot cannot: the root is not empty. This is the state a
	// killed run leaves, and the reason the sweep exists.
	r.CleanWorktreeRoot()
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("CleanWorktreeRoot removed a root holding checkouts: %v", err)
	}

	if err := r.SweepWorktreeRoot(ctx); err != nil {
		t.Fatalf("SweepWorktreeRoot over reclaimable checkouts: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		entries, _ := os.ReadDir(root)
		t.Fatalf("SweepWorktreeRoot left %d entries under %s: %v", len(entries), root, err)
	}
	if _, err := os.Stat(filepath.Dir(root)); !os.IsNotExist(err) {
		t.Fatalf("SweepWorktreeRoot left the %s parent behind: %v", filepath.Dir(root), err)
	}
	// The branches the checkouts were on are swept separately, by
	// DeleteMergedBranchesMatching; the sweep only owns the disk.
	if out, err := r.run(ctx, gitNormal, "worktree", "list"); err != nil {
		t.Fatal(err)
	} else if strings.Contains(string(out), worktreeRoot) {
		t.Fatalf("git still lists a checkout under %s: %s", worktreeRoot, out)
	}
}

// The root is inside the reviewed tree, so a symlink planted there by that
// tree must not be followed: sweeping it would delete whatever it points at.
func TestSweepWorktreeRootLeavesSymlink(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	root := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	canary := filepath.Join(target, "canary.txt")
	if err := os.WriteFile(canary, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "planted")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if err := r.SweepWorktreeRoot(ctx); err != nil {
		t.Fatalf("SweepWorktreeRoot with a planted symlink: %v", err)
	}
	if _, err := os.Stat(canary); err != nil {
		t.Fatalf("SweepWorktreeRoot followed a symlink out of the root and deleted %s: %v", canary, err)
	}
}

// The threat model claims a symlinked scratch root is refused. The sweep is
// the one path that lists and deletes everything under that root, so it has to
// make the same proof: a planted `.gauntlet/worktrees` link must not turn a
// sweep into a recursive delete of whatever it points at.
func TestSweepWorktreeRootRefusesSymlinkedRoot(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	root := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))
	if err := os.MkdirAll(filepath.Dir(root), 0o700); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	canary := filepath.Join(target, "canary.txt")
	if err := os.WriteFile(canary, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory of checkouts the planted root would otherwise expose.
	victim := filepath.Join(target, "checkout")
	if err := os.MkdirAll(victim, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, root); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if err := r.SweepWorktreeRoot(ctx); err == nil {
		t.Fatal("SweepWorktreeRoot on a symlinked root: want the refusal reported, got nil")
	}
	if _, err := os.Stat(canary); err != nil {
		t.Fatalf("SweepWorktreeRoot followed a symlinked root and deleted %s: %v", canary, err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("SweepWorktreeRoot followed a symlinked root and deleted %s: %v", victim, err)
	}
}

// A missing root is the normal first run: the sweep must not create one.
func TestSweepWorktreeRootMissingRoot(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	root := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))
	if err := r.SweepWorktreeRoot(ctx); err != nil {
		t.Fatalf("SweepWorktreeRoot with no root yet: %v", err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("SweepWorktreeRoot created the missing root %s: %v", root, err)
	}
	if _, err := os.Stat(filepath.Dir(root)); !os.IsNotExist(err) {
		t.Fatalf("SweepWorktreeRoot created the missing parent %s: %v", filepath.Dir(root), err)
	}
}

// What the sweep could not remove is reported, not dropped. Every entry under
// the root is a full copy of the reviewed repository, which may be private,
// and the sweep runs unattended at startup: a removal that failed on a busy
// mount or a permission bit leaves that copy on disk, and the run that swept
// it is the only place left to say so.
func TestSweepWorktreeRootReportsWhatItCouldNotRemove(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores the directory mode the removal needs")
	}
	r := newRepo(t)
	ctx := context.Background()
	root := filepath.Join(r.Dir, filepath.FromSlash(worktreeRoot))
	stuck := filepath.Join(root, "run-l1-lane-0")
	if err := os.MkdirAll(stuck, 0o700); err != nil {
		t.Fatal(err)
	}
	// A parent this run may not write is what makes git's removal of the
	// checkout fail on an ordinary account: the directory entry cannot be
	// unlinked out of a read-only directory.
	if err := os.Chmod(root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

	err := r.SweepWorktreeRoot(ctx)
	if err == nil {
		t.Fatal("SweepWorktreeRoot on an unremovable checkout: want it reported, got nil")
	}
	if !strings.Contains(err.Error(), stuck) {
		t.Fatalf("SweepWorktreeRoot error does not name the checkout it left behind: %v", err)
	}
}

// A checkout is a second copy of the reviewed repository, and the reviewed
// repository may be private. The machine may have more than one local account,
// so every directory holding one is left readable by its owner only.
func TestWorktreeDirsAreOwnerOnly(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()

	snap, err := r.AddSnapshotWorktree(ctx, "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = snap.Remove(context.WithoutCancel(ctx)) }()

	for _, dir := range []string{
		wt.Dir,
		snap.Dir,
		r.worktreeRootDir(),
		filepath.Dir(r.worktreeRootDir()),
	} {
		fi, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		// 0o700 spelled out, not the constant the checkouts are created with:
		// the claim is that another local account cannot read them, and a
		// widened ownerOnly would otherwise keep this green.
		if got := fi.Mode().Perm(); got != 0o700 {
			t.Errorf("%s is %#o, want 0o700: another local user could read the checkout",
				dir, got)
		}
	}
}

// The handle that runs git inside a checkout is built with the checkout, not
// on first use: a Worktree is owned by one lane goroutine, and a lazily filled
// field is a check-then-act that a second goroutine would turn into a race.
// Remove retires it with the directory.
func TestSubRepoIsBuiltWithTheWorktree(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	sub := wt.subRepo()
	if sub == nil {
		t.Fatal("a fresh worktree must have its checkout handle ready")
	}
	if sub != wt.subRepo() {
		t.Fatal("the checkout handle must be the same one on every call")
	}
	if sub.Dir != wt.Dir {
		t.Fatalf("checkout handle runs in %q, want %q", sub.Dir, wt.Dir)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	if wt.subRepo() != nil {
		t.Fatal("a removed worktree must have no checkout handle")
	}
}

// A sweep pattern has to reach the branches a lane actually cuts, which live
// below a slash that sits past the pattern's star. `branch --list` globs a
// pattern through that separator; `for-each-ref` stops the star at it, so a
// sweep reading the branch list the other way would list nothing and leave
// every review branch behind for a person to clear by hand.
func TestDeleteMergedBranchesMatchingSelectsPastASlash(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	gitIn(t, r.Dir, "branch", "gauntlet/run-l1-lane0-00/a-review")
	gitIn(t, r.Dir, "branch", "gauntlet/other-lane0-00/a-review")

	// Both branches are at HEAD, so `branch -d` is willing to remove them.
	n, err := r.DeleteMergedBranchesMatching(ctx, "gauntlet/run-l1-*")
	if err != nil {
		t.Fatalf("sweep of a branch below a slash: %v", err)
	}
	if n != 1 {
		t.Errorf("deleted %d branches, want 1", n)
	}
	branches := gitOut(t, r.Dir, "branch", "--list", "--format=%(refname:short)")
	if strings.Contains(branches, "run-l1-lane0-00") {
		t.Errorf("the sweep kept the branch its pattern selected: %s", branches)
	}
	if !strings.Contains(branches, "gauntlet/other-lane0-00") {
		t.Errorf("the sweep deleted a branch another run owns: %s", branches)
	}
}

// CommonDir from a linked worktree names the main repository's metadata
// directory, not the worktree's own .git file: sandbox roots grant agents
// that directory writable, so returning the per-worktree dir (or a relative
// path) would grant the wrong tree and withhold the right one.
func TestCommonDirFromLinkedWorktree(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(r.Dir, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.CommonDir(ctx); err != nil || got != want {
		t.Fatalf("CommonDir(main) = %q, %v; want %q", got, err, want)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = wt.Remove(context.WithoutCancel(ctx)) }()
	sub := Open(wt.Dir)
	got, err := sub.CommonDir(ctx)
	if err != nil {
		t.Fatalf("CommonDir(worktree): %v", err)
	}
	if got != want {
		t.Fatalf("CommonDir(worktree) = %q, want shared %q", got, want)
	}
	if !filepath.IsAbs(got) {
		t.Fatalf("CommonDir(worktree) = %q, want absolute", got)
	}
	if _, err := (&Repo{Dir: t.TempDir()}).CommonDir(ctx); err == nil {
		t.Fatal("CommonDir outside a repository succeeded")
	}
}

// Recovery publishes what the runner committed, so its commit has to be told
// from one an agent or a person made on the same branch or on a copy of it.
func TestCommittedHereKnowsOnlyTheRunnersCommits(t *testing.T) {
	r := newRepo(t)
	ctx := t.Context()
	gitIn(t, r.Dir, "config", "core.logAllRefUpdates", "false")
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	wt, err := r.AddStackWorktree(ctx, "review/01-a-wip-abc123", "run", base)
	if err != nil {
		t.Fatal(err)
	}
	expect := func(branch string, want bool) {
		t.Helper()
		if got, err := r.CommittedHere(ctx, branch); err != nil || got != want {
			t.Errorf("CommittedHere(%s) = %v, %v, want %v", branch, got, err, want)
		}
	}
	expect("review/01-a-wip-abc123", false)
	if err := os.WriteFile(filepath.Join(wt.Dir, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, err := wt.CommitAll(ctx, "fix: a"); err != nil || !changed {
		t.Fatalf("CommitAll = %v, %v", changed, err)
	}
	expect("review/01-a-wip-abc123", true)
	if err := wt.RenameBranch(ctx, "review/01-a-topic"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt.Dir, "commit", "-q", "--amend", "-m", "fix: reworded by hand")
	expect("review/01-a-topic", true)

	gitIn(t, r.Dir, "branch", "review/01-a-copy", "review/01-a-topic")
	expect("review/01-a-copy", false)
	if err := wt.StartBranch(ctx, "review/02-b-wip-abc123", base); err != nil {
		t.Fatal(err)
	}
	gitIn(t, wt.Dir, "-c", "core.logAllRefUpdates=true", "commit", "-q", "--allow-empty", "-m", "agent words")
	expect("review/02-b-wip-abc123", false)
}

// A repository an attempt made in its checkout goes with everything else it
// left: the next commit there would hold it as a submodule nobody can fetch.
func TestANestedRepositoryGoesWithTheAttempt(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	wt, err := r.AddWorktree(ctx, "a", "run-l1", base)
	if err != nil {
		t.Fatal(err)
	}
	for name, clean := range map[string]func() error{
		"ResetToBase": func() error { return wt.ResetToBase(ctx) },
		"Advance":     func() error { return wt.Advance(ctx, base) },
	} {
		armRepo(t, filepath.Join(wt.Dir, "nested"), "true")
		if err := clean(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(wt.Dir, "nested")); err == nil {
			t.Errorf("%s left the repository in place", name)
		}
	}
}

// A cancelled git worktree add leaves its record locked, with the checkout or
// without it, and the next checkout of that name takes its place.
func TestALockedLeftoverIsReplaced(t *testing.T) {
	ctx := context.Background()
	r := newRepo(t)
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	for _, gone := range []bool{false, true} {
		wt, err := r.AddWorktree(ctx, "a", "run-l1", base)
		if err != nil {
			t.Fatal(err)
		}
		gitIn(t, r.Dir, "worktree", "lock", wt.Dir)
		if gone {
			if err := os.RemoveAll(wt.Dir); err != nil {
				t.Fatal(err)
			}
		}
		again, err := r.AddWorktree(ctx, "a", "run-l1", base)
		if err != nil {
			t.Fatalf("checkout gone %v: %v", gone, err)
		}
		if err := again.Remove(ctx); err != nil {
			t.Fatal(err)
		}
		if got := gitOut(t, r.Dir, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
			t.Errorf("checkout gone %v: a record is left:\n%s", gone, got)
		}
		if err := r.DeleteBranch(ctx, again.Branch); err != nil {
			t.Fatal(err)
		}
	}
}
