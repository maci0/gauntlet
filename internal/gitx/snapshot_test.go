// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Restore must put the checkout back to the snapshot even when the "agent"
// committed, staged, edited tracked files, and left untracked scratch: that
// is the in-place retry path, and a second restore over an already-restored
// tree must be a no-op.
func TestSnapshotRestoreConverges(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	main := filepath.Join(r.Dir, "main.go")
	wip := filepath.Join(r.Dir, "wip.go")
	staged := filepath.Join(r.Dir, "staged.go")
	if err := os.WriteFile(main, []byte("package main\n// dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wip, []byte("package wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(staged, []byte("package staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "staged.go")

	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Valid() {
		t.Fatal("snapshot of a committed repo with dirty files must be valid")
	}

	head := gitOut(t, r.Dir, "rev-parse", "HEAD")
	wantMain := readFile(t, main)
	wantWIP := readFile(t, wip)
	wantStaged := readFile(t, staged)
	wantIndex := gitOut(t, r.Dir, "show", ":staged.go")

	if err := os.WriteFile(main, []byte("package broken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wip, []byte("package wip\n// clobbered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "scratch.go"),
		[]byte("package scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "agent commit")

	if err := r.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}
	assertRestored(t, r, head, main, wip, staged, wantMain, wantWIP, wantStaged, wantIndex)

	if err := r.Restore(ctx, snap); err != nil {
		t.Fatalf("a repeated Restore must succeed: %v", err)
	}
	assertRestored(t, r, head, main, wip, staged, wantMain, wantWIP, wantStaged, wantIndex)
}

// What a failed attempt's own ignore file hides goes with the attempt. The
// user's ignored files stay, and every nested repository: one made meanwhile
// may be the user's.
func TestRestoreRemovesWhatTheAttemptHid(t *testing.T) {
	r := newRepo(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	put := func(name, text string) {
		t.Helper()
		p := filepath.Join(r.Dir, name)
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
			t.Fatal(err)
		}
	}
	nested := func(name string) {
		t.Helper()
		put(name+"/file", "x")
		dir := filepath.Join(r.Dir, name)
		gitIn(t, dir, "init", "-q")
		gitIn(t, dir, "add", "file")
		gitIn(t, dir, "-c", "user.name=t", "-c", "user.email=t@example.test", "commit", "-qm", "nested")
	}
	put(".gitignore", "*.log\n")
	put("user.log", "mine")
	nested("userrepo")
	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	put("sub/.gitignore", "*.o\n")
	put("sub/left.o", "x")
	put("sub/deep/.gitignore", "*.tmp\n")
	put("sub/deep/left.tmp", "x")
	nested("new.gitignore")
	if err := r.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(r.Dir, "sub")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("sub of the failed attempt is still there: %v", err)
	}
	for _, kept := range []string{"user.log", ".gitignore", "userrepo/file", "userrepo/.git/HEAD", "new.gitignore/file", "new.gitignore/.git/HEAD"} {
		if _, err := os.Lstat(filepath.Join(r.Dir, kept)); err != nil {
			t.Errorf("%s is gone: %v", kept, err)
		}
	}
}

// The user's own work is more than the files git reports: what an index entry
// is flagged to hide, what lies outside a sparse checkout, and a merge that
// waits for its commit.
func TestRestoreLeavesTheCheckoutAsItWas(t *testing.T) {
	const conflict = `
		git switch -qc side; echo side > f; git commit -qam side
		git switch -q -; echo main > f; git commit -qam main
		! git merge -q side >/dev/null; `
	const state = `
		git --no-optional-locks status --porcelain --ignored; git ls-files -sv
		grep -s . .git/MERGE_HEAD .git/MERGE_MSG .git/CHERRY_PICK_HEAD
		find . -path ./.git -prune -o -type f -print | sort | xargs grep -H .`
	for name, tc := range map[string]struct{ setup, attempt string }{
		"assume-unchanged": {"git update-index --assume-unchanged f; echo mine > f", "echo agent > d/x"},
		"skip-worktree":    {"git update-index --skip-worktree f; echo mine > f", "echo agent > f"},
		"both flags, committed": {
			"git update-index --assume-unchanged f; git update-index --skip-worktree d/x; echo mine | tee f > d/x",
			"git update-index --no-assume-unchanged f; git commit -qam agent; echo agent > d/x",
		},
		"sparse checkout":                          {"git sparse-checkout set d; echo mine > d/new", "echo agent > d/x; mkdir e; echo agent > e/x"},
		"file beyond the patterns":                 {"git sparse-checkout set --no-cone /d/; echo mine > f", "echo agent > d/x"},
		"intent to add":                            {"echo mine > new; git add -N new", "git add -A; echo agent > f"},
		"resolved merge":                           {conflict + "echo both > f; git add f", "echo agent > f"},
		"resolved merge, committed by the attempt": {conflict + "echo both > f; git add f", "git commit -qm agent"},
		"unresolved merge":                         {conflict, "git merge --abort"},
		"resolved cherry-pick":                     {conflict + "git merge --abort; ! git cherry-pick side 2>&0; echo both > f; git add f", "echo agent > f"},
		"merge the attempt began":                  {conflict + "git merge --abort; echo mine > d/x", "git checkout -qf; ! git merge -q side"},
		"ignored file the attempt committed":       {"echo secret > .gitignore; echo mine > secret", "rm .gitignore; git add -A; git commit -qm agent"},
		"directory moved behind a link":            {"echo mine > d/x", "mv d moved; ln -s moved d"},
		"a file as new as the index": {
			"git config core.checkStat minimal; echo 2 > f; touch -t 202001010000 f; git update-index f; echo 3 > f; touch -t 202001010000 f .git/index",
			"echo agent > f",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRepo(t)
			shIn(t, r.Dir, "set -e; mkdir d e; echo 1 | tee f d/x d/y > e/x; git add -A; git commit -qm files; "+tc.setup)
			before := shIn(t, r.Dir, state)
			snap, err := r.Snapshot(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			shIn(t, r.Dir, tc.attempt)
			if err := r.Restore(t.Context(), snap); err != nil {
				t.Fatal(err)
			}
			if after := shIn(t, r.Dir, state); after != before {
				t.Errorf("the checkout was\n%s\nand is\n%s", before, after)
			}
		})
	}
}

func assertRestored(t *testing.T, r *Repo, head, main, wip, staged string, wantMain, wantWIP, wantStaged, wantIndex string) {
	t.Helper()
	if got := gitOut(t, r.Dir, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD moved: %s != %s", got, head)
	}
	if got := readFile(t, main); got != wantMain {
		t.Fatalf("main.go = %q, want %q", got, wantMain)
	}
	if got := readFile(t, wip); got != wantWIP {
		t.Fatalf("wip.go = %q, want %q", got, wantWIP)
	}
	if got := readFile(t, staged); got != wantStaged {
		t.Fatalf("staged.go = %q, want %q", got, wantStaged)
	}
	if got := gitOut(t, r.Dir, "show", ":staged.go"); got != wantIndex {
		t.Fatalf("index staged.go = %q, want %q", got, wantIndex)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "scratch.go")); err == nil {
		t.Fatal("the attempt's scratch.go is still in the tree")
	}
	ch, err := r.Status(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(ch.Untracked) != 1 || ch.Untracked[0] != "wip.go" {
		t.Fatalf("untracked = %v, want [wip.go]", ch.Untracked)
	}
}

// What an attempt destroyed is only in the snapshot's tree. A restore that
// cannot start, on a full disk for one, says how to get it from there.
func TestRestoreThatCannotStartNamesTheTree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes to a directory of any mode")
	}
	r := newRepo(t)
	main := filepath.Join(r.Dir, "main.go")
	if err := os.WriteFile(main, []byte("package mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := r.Snapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(main); err != nil {
		t.Fatal(err)
	}
	gitDir := filepath.Join(r.Dir, ".git")
	if err := os.Chmod(gitDir, 0o500); err != nil {
		t.Fatal(err)
	}
	err = r.Restore(t.Context(), snap)
	if err := os.Chmod(gitDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err == nil || !strings.Contains(err.Error(), "git restore --source="+snap.fullTree+" :/ writes the files") {
		t.Fatalf("Restore = %v, want the command that writes the files", err)
	}
	gitIn(t, r.Dir, "restore", "--source="+snap.fullTree, ":/")
	if got := readFile(t, main); got != "package mine\n" {
		t.Errorf("main.go = %q, want the user's edit", got)
	}
}

// A snapshot's trees are unreachable, so a gc that prunes them leaves a
// snapshot nothing can be restored from. Restore checks the trees before
// any step touches the tree, so a pruned snapshot is reported with the
// attempt's work still in place.
func TestRestoreReportsAPrunedSnapshotBeforeTouchingTheTree(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	main := filepath.Join(r.Dir, "main.go")
	wip := filepath.Join(r.Dir, "wip.go")
	if err := os.WriteFile(wip, []byte("package wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// The attempt's work, as a restore would find it.
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "agent commit")
	agentMain := readFile(t, main)
	head := gitOut(t, r.Dir, "rev-parse", "HEAD")

	gitDir := filepath.Join(r.Dir, ".git")
	loose := filepath.Join(gitDir, "objects", snap.fullTree[:2], snap.fullTree[2:])
	if err := os.Remove(loose); err != nil {
		t.Skipf("the snapshot tree is not a loose object here: %v", err)
	}

	err = r.Restore(ctx, snap)
	if err == nil {
		t.Fatal("restoring a snapshot the object store has pruned must fail")
	}
	if !strings.Contains(err.Error(), snap.fullTree) {
		t.Errorf("error does not name the missing tree: %v", err)
	}
	if got := gitOut(t, r.Dir, "rev-parse", "HEAD"); got != head {
		t.Errorf("HEAD moved: %s != %s", got, head)
	}
	if got := readFile(t, main); got != agentMain {
		t.Errorf("the tree was reset before the snapshot was checked: %q != %q", got, agentMain)
	}
	if _, err := os.Stat(wip); err != nil {
		t.Errorf("the untracked file the snapshot held is gone: %v", err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSnapshotCleansStaleIndices(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	gitDir := filepath.Join(r.Dir, ".git")
	stale := filepath.Join(gitDir, "gauntlet-snap-old")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory and a symlink under the prefix are not a snapshot index, and
	// the sweep says so from the stat rather than from the type the directory
	// entry carries, so a git directory on a mount that reports no entry type
	// still sweeps the same set this one does.
	keep := map[string]string{
		"gauntlet-snap-dir":  "",
		"gauntlet-snap-link": stale,
	}
	if err := os.Mkdir(filepath.Join(gitDir, "gauntlet-snap-dir"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, target := range keep {
		if target == "" {
			continue
		}
		if err := os.Symlink(target, filepath.Join(gitDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	for name := range keep {
		if err := os.Chtimes(filepath.Join(gitDir, name), oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(stale, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Snapshot(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("stale snapshot file %s still exists", stale)
	}
	for name := range keep {
		if _, err := os.Lstat(filepath.Join(gitDir, name)); err != nil {
			t.Errorf("%s is not a snapshot index and must survive: %v", name, err)
		}
	}
}

// A stack checkout nested under .gauntlet is this run's scratch. Moving it
// must not look like an edit of the launch checkout, and a file beside it must.
func TestLaunchTreeIgnoresScratch(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	before, err := r.LaunchTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(r.Dir, ".gauntlet", "worktrees", "stack")
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "edited.go"), []byte("package edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, ".gauntlet.lock"), []byte("lock\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	afterScratch, err := r.LaunchTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterScratch != before {
		t.Fatalf("scratch changed the launch tree: %s != %s", afterScratch, before)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "leaked.go"), []byte("package leaked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	afterEdit, err := r.LaunchTree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if afterEdit == before {
		t.Fatal("an edit outside scratch left the launch tree unchanged")
	}
}

// What git cannot add is no reason to stop every stacked run in a checkout that
// has it. A retry gives up instead: it would delete the file.
func TestLaunchTreeLeavesOutWhatGitCannotAdd(t *testing.T) {
	r := newRepo(t)
	shIn(t, r.Dir, "git init -q empty; echo x > empty/x")
	before, err := r.LaunchTree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	put(t, "x\n", r.Dir, "zz.txt")
	if after, err := r.LaunchTree(t.Context()); err != nil || after == before {
		t.Errorf("LaunchTree = %s, %v after an edit, and was the same before", after, err)
	}
	if _, err := r.Snapshot(t.Context()); err == nil {
		t.Error("Snapshot holds a file git cannot add")
	}
}

// The run lock is at the root of the checkout, above a run started in a
// subdirectory, and the notes written into it are not edits.
func TestLaunchTreeIgnoresTheLockAboveIt(t *testing.T) {
	r := newRepo(t)
	put(t, "x\n", r.Dir, "sub", "file")
	sub := Open(filepath.Join(r.Dir, "sub"))
	before, err := sub.LaunchTree(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	put(t, "note\n", r.Dir, LockName)
	if after, err := sub.LaunchTree(t.Context()); err != nil || after != before {
		t.Fatalf("LaunchTree = %s, %v; want %s", after, err, before)
	}
}

// The private index a snapshot writes is a descriptor this function owns on
// every exit. A tree whose real index cannot be opened took the branch that
// returned with the descriptor still held, and one snapshot is taken per
// review of an in-place run, so that was one leaked descriptor per review for
// as long as the run lasted. A FIFO planted at .git/index is the refusal that
// reaches it: safefile.OpenRead answers "not a regular file", which is not the
// ErrNotExist the empty-index branch is for.
func TestSnapshotReleasesItsIndexWhenTheRealOneIsRefused(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	gitDir := filepath.Join(r.Dir, ".git")
	if err := os.Remove(filepath.Join(gitDir, "index")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(gitDir, "index"), 0o600); err != nil {
		t.Skipf("cannot plant a FIFO: %v", err)
	}
	before, ok := openFDs()
	if !ok {
		t.Skip("no /proc or /dev/fd to count descriptors")
	}
	// One call would see one descriptor; several make the growth a rate, and
	// the per-review rate is what the bound is for.
	for range 5 {
		if _, err := r.LaunchTree(ctx); err == nil {
			t.Fatal("a FIFO in place of the index should fail the worktree tree")
		}
	}
	after, ok := openFDs()
	if !ok {
		t.Skip("no /proc or /dev/fd to count descriptors")
	}
	if after > before {
		t.Fatalf("five refused worktree trees leaked %d file descriptors", after-before)
	}
}

// openFDs counts this process's open descriptors. Linux exposes them under
// /proc/self/fd and macOS under /dev/fd; a kernel with neither is skipped
// rather than failed, since the count is not portable.
func openFDs() (int, bool) {
	for _, dir := range []string{"/proc/self/fd", "/dev/fd"} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		// ReadDir holds the directory it is listing, but only the difference
		// across two calls is read, so that one cancels.
		return len(entries), true
	}
	return 0, false
}
