// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shIn runs a script in dir, as an agent would.
func shIn(t *testing.T, dir, script string) string {
	t.Helper()
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v: %s", script, err, out)
	}
	return string(out)
}

// Whatever an agent did to the files git keeps for its checkout, its edits are
// one commit on the base, the next review starts from a clean tree, and the
// checkout around it, the user's, stays as it was.
func TestRepairedCheckoutCommitsAndCleans(t *testing.T) {
	for name, script := range map[string]string{
		"nothing":               "",
		"no .git":               "rm .git",
		"a repository in place": "rm .git; git init -q; git add -A; git -c user.name=a -c user.email=a@example.invalid commit -qm own",
		"locks":                 `d=$(git rev-parse --git-dir); : > "$d/index.lock"; : > "$d/HEAD.lock"`,
		"no permission":         "chmod 000 .",
		"an open merge":         "git merge -q --no-ff --no-commit side",
		"an open bisect":        "git bisect start -q; git bisect bad",
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			shIn(t, r.Dir, "echo .gauntlet >> .git/info/exclude; git switch -qc side; echo s > side.txt; git add -A; git commit -qm side; git switch -q main; echo mine > user.txt")
			head := gitOut(t, r.Dir, "rev-parse", "main")
			w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", head)
			if err != nil {
				t.Fatal(err)
			}
			shIn(t, w.Dir, "echo edit > edit.txt; "+script)

			if err := w.Repair(); err != nil {
				t.Fatal(err)
			}
			if changed, err := w.CommitAll(t.Context(), "fix: edit"); err != nil || !changed {
				t.Fatalf("CommitAll = %v, %v", changed, err)
			}
			if got := gitOut(t, r.Dir, "log", "--format=%P", "--max-count=1", w.Branch); got != head {
				t.Errorf("the commit's parents are %q, want the base %s alone", got, head)
			}
			if got := gitOut(t, r.Dir, "show", "--format=", "--name-only", w.Branch); !strings.HasPrefix(got, "edit.txt") {
				t.Errorf("the commit holds %q, want edit.txt", got)
			}
			if err := w.Advance(t.Context(), head); err != nil {
				t.Fatal(err)
			}
			if err := w.StartBranch(t.Context(), LaneBranch("run-l1-2", "next"), head); err != nil {
				t.Errorf("the next review cannot start: %v", err)
			}
			if got := gitOut(t, r.Dir, "status", "--porcelain", "--branch"); got != "## main\n?? user.txt" {
				t.Errorf("the user's checkout is %q", got)
			}
		})
	}
}

// A link to another repository in place of the checkout, or of what git keeps
// for it, is dropped, and that repository keeps its .git, its modes, its files
// and the rebase it is in.
func TestRepairLeavesALinkedRepositoryAlone(t *testing.T) {
	for name, places := range map[string]func(w *Worktree, other string) (at, to string){
		"the checkout":      func(w *Worktree, other string) (string, string) { return w.Dir, other },
		"its git directory": func(w *Worktree, other string) (string, string) { return w.gitDir, filepath.Join(other, ".git") },
	} {
		t.Run(name, func(t *testing.T) {
			r, other := newRepo(t), newRepo(t)
			shIn(t, other.Dir, "chmod 755 .; echo mine > user.txt; mkdir .git/rebase-merge; : > .git/HEAD.lock")
			head := gitOut(t, r.Dir, "rev-parse", "HEAD")
			w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", head)
			if err != nil {
				t.Fatal(err)
			}
			at, to := places(w, other.Dir)
			if err := os.RemoveAll(at); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(to, at); err != nil {
				t.Fatal(err)
			}
			if err := w.Repair(); err == nil {
				t.Error("Repair accepted a link")
			}
			if changed, err := w.CommitAll(t.Context(), "fix: edit"); err == nil || changed {
				t.Errorf("CommitAll = %v, %v, want a refusal", changed, err)
			}
			if err := w.Advance(t.Context(), head); err != nil {
				t.Errorf("the next review cannot start: %v", err)
			}
			if got := gitOut(t, other.Dir, "status", "--porcelain", "--branch"); got != "## main\n?? user.txt" {
				t.Errorf("the other repository is %q", got)
			}
			for _, kept := range []string{"rebase-merge", "HEAD.lock"} {
				if _, err := os.Lstat(filepath.Join(other.Dir, ".git", kept)); err != nil {
					t.Errorf("the other repository lost its %s: %v", kept, err)
				}
			}
			if fi, err := os.Stat(other.Dir); err != nil || fi.Mode().Perm() != 0o755 {
				t.Errorf("the other repository's directory is %v, %v", fi.Mode(), err)
			}
		})
	}
}

// Git deletes what is behind a link among its records of worktrees, in a prune
// and in the gc a commit starts. An agent that may write only its checkout and
// .git would have it empty any directory of the user's.
func TestNoGitCallDeletesBehindALink(t *testing.T) {
	ctx := t.Context()
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "gc.auto", "1")
	gitIn(t, r.Dir, "config", "gc.autoDetach", "false")
	outside := t.TempDir()
	put(t, "mine\n", outside, "file")
	w, err := r.AddWorktree(ctx, "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.Dir, ".git", "worktrees", "planted")); err != nil {
		t.Fatal(err)
	}
	left := func(after string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(outside, "file")); err != nil {
			t.Fatalf("%s: %v", after, err)
		}
	}
	// Git takes two objects with ids in 17 for more than one in all.
	put(t, "263\n", w.Dir, "a")
	put(t, "410\n", w.Dir, "b")
	if _, err := w.CommitAll(ctx, "fix: edit"); err != nil {
		t.Fatal(err)
	}
	left("the commit")
	if mr := r.Merge(ctx, w.Branch, "fix: edit"); !mr.Merged {
		t.Fatal(mr.Detail)
	}
	left("the landing")
	if err := os.RemoveAll(w.Dir); err != nil {
		t.Fatal(err)
	}
	if err := w.Remove(ctx); err != nil {
		t.Error(err)
	}
	left("the removal")
	if err := r.forgetGone(); err != nil {
		t.Error(err)
	}
	left("the prune")
}

// A worktree of the user's can be on a disk that is not mounted. Only what this
// package cut is forgotten with its directory.
func TestPruneKeepsTheUsersWorktrees(t *testing.T) {
	for name, relative := range map[string]bool{"absolute": false, "relative": true} { // worktree.useRelativePaths
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			r := newRepo(t)
			theirs := filepath.Join(t.TempDir(), "theirs")
			gitIn(t, r.Dir, "worktree", "add", "-q", "-b", "theirs", theirs)
			w, err := r.AddWorktree(ctx, "lane-0", "run-l1", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			records, err := filepath.Glob(filepath.Join(r.Dir, ".git", "worktrees", "*"))
			if err != nil || len(records) != 2 {
				t.Fatalf("records are %q, %v", records, err)
			}
			for _, record := range records {
				if !relative {
					break
				}
				dotGit, err := filepath.Rel(RealPath(record), RealPath(strings.TrimSpace(readFile(t, filepath.Join(record, "gitdir")))))
				if err != nil {
					t.Fatal(err)
				}
				put(t, dotGit+"\n", record, "gitdir")
			}
			for _, dir := range []string{theirs, w.Dir} {
				if err := os.Rename(dir, dir+"-away"); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.forgetGone(); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(theirs+"-away", theirs); err != nil {
				t.Fatal(err)
			}
			if got := gitOut(t, theirs, "status", "--porcelain", "--branch"); got != "## theirs" {
				t.Errorf("the user's worktree is %q", got)
			}
			if err := r.DeleteBranch(ctx, w.Branch); err != nil {
				t.Errorf("a checkout that is gone holds its branch: %v", err)
			}
		})
	}
}

// Git records the path it resolved, which can spell the repository's in another
// way: on macOS it composes accents. A link gives it a second one anywhere.
func TestCheckoutsAreFoundUnderAnotherSpelling(t *testing.T) {
	ctx := t.Context()
	r := newRepo(t)
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(r.Dir, alias); err != nil {
		t.Fatal(err)
	}
	respell := func(w *Worktree) {
		dotGit := filepath.Join(strings.Replace(w.Dir, r.Dir, alias, 1), ".git")
		put(t, dotGit+"\n", w.gitDir, "gitdir")
	}
	w, err := r.AddStackWorktree(ctx, "layer", "s1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	respell(w)
	if again, err := r.AdoptStackWorktree(ctx, "s1"); err != nil || again == nil {
		t.Fatalf("the stack checkout is not found again: %v", err)
	}
	if err := os.RemoveAll(w.Dir); err != nil {
		t.Fatal(err)
	}
	if err := r.forgetGone(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.gitDir); !os.IsNotExist(err) {
		t.Errorf("the record of a checkout that is gone stayed: %v", err)
	}
}

func TestOpenDirsFollowsNoLink(t *testing.T) {
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	openDirs(link)
	if fi, err := os.Stat(outside); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("the directory behind the link is %v, %v", fi.Mode(), err)
	}
}

// A discarded review leaves nothing for the next one's commit to pick up.
func TestAdvanceLeavesNothingOfADiscardedReview(t *testing.T) {
	for name, script := range map[string]string{
		"a read-only directory":       "mkdir -p ro/sub; echo x > ro/sub/left; chmod -R a-w ro",
		"files its own rules hid":     "echo '*.o' > .gitignore; echo x > left.o; mkdir -p d; echo '*.o' > d/.gitignore; echo x > d/left.o",
		"rules within an ignored one": "echo d > .gitignore; mkdir d; echo '*.o' > d/.gitignore; echo x > d/left.o",
		"the checkout deleted":        `d=$PWD; cd /; rm -rf "$d"`,
		"its git directory deleted":   `echo x > left; rm -rf "$(git rev-parse --git-dir)"`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRepo(t)
			w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			shIn(t, w.Dir, script)
			if err := w.Advance(t.Context(), "HEAD"); err != nil {
				t.Fatal(err)
			}
			if got := gitOut(t, w.Dir, "status", "--porcelain", "--ignored"); got != "" {
				t.Errorf("left in the checkout: %q", got)
			}
			if err := w.Remove(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
}

// Removing a checkout takes what an agent made read-only with it: it is a copy
// of a tree that can be private.
func TestRemoveTakesReadOnlyDirectories(t *testing.T) {
	r := newRepo(t)
	w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	dir := w.Dir
	shIn(t, dir, "mkdir -p ro/sub; echo x > ro/sub/left; chmod -R a-w ro; chmod 000 ro")
	if err := w.Remove(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Errorf("the checkout is still there: %v", err)
	}
}

// One path git cannot add does not cost the rest of the review.
func TestCommitAllCommitsWhatGitCanAdd(t *testing.T) {
	r := newRepo(t)
	w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	shIn(t, w.Dir, "echo a > a.txt; git init -q nested; echo z > z.txt")
	changed, err := w.CommitAll(t.Context(), "fix: edit")
	if !changed || err == nil || !strings.Contains(err.Error(), "nested") || strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("CommitAll = %v, %v, want a commit and one line that names nested", changed, err)
	}
	if got := gitOut(t, r.Dir, "show", "--format=", "--name-only", w.Branch); got != "a.txt\nz.txt" {
		t.Errorf("the commit holds %q, want a.txt and z.txt", got)
	}
}

// The second try, for what git can add, may find nothing in its way any more.
func TestCommitAllAfterAnAddThatFailedOnce(t *testing.T) {
	r := newRepo(t)
	w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	put(t, "a\n", w.Dir, "a.txt")
	fakeGit(t, `case " $* " in *" --ignore-errors "*) ;; *" add "*) echo "fatal: busy" >&2; exit 128 ;; esac`)
	if changed, err := w.CommitAll(t.Context(), "fix: edit"); err != nil || !changed {
		t.Errorf("CommitAll = %v, %v", changed, err)
	}
}

// Git adds a repository inside the checkout as the id of its commit: a commit
// of that lands a submodule nobody can check out and loses the files.
func TestCommitAllLeavesOutARepositoryInTheCheckout(t *testing.T) {
	r := newRepo(t)
	w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	nest := func(name string) {
		t.Helper()
		shIn(t, w.Dir, "git init -q '"+name+"'; cd '"+name+"'; echo x > x.txt; git add x.txt; git -c user.name=t -c user.email=t@example.com commit -qm own")
	}
	nest("ne[s]ted")
	if changed, err := w.CommitAll(t.Context(), "fix: edit"); changed || err == nil || !strings.Contains(err.Error(), "ne[s]ted") {
		t.Errorf("CommitAll = %v, %v, want no commit and an error that names the repository", changed, err)
	}
	shIn(t, w.Dir, "echo a > a.txt")
	if changed, err := w.CommitAll(t.Context(), "fix: edit"); !changed || err == nil || !strings.Contains(err.Error(), "ne[s]ted") {
		t.Errorf("CommitAll = %v, %v, want a commit and an error that names the repository", changed, err)
	}
	if got := gitOut(t, r.Dir, "show", "--format=", "--name-only", w.Branch); got != "a.txt" {
		t.Errorf("the commit holds %q, want a.txt", got)
	}

	if err := os.RemoveAll(filepath.Join(w.Dir, "ne[s]ted")); err != nil {
		t.Fatal(err)
	}
	nest("sub")
	shIn(t, w.Dir, "git config -f .gitmodules submodule.lib.path sub")
	if changed, err := w.CommitAll(t.Context(), "feat: add a submodule"); !changed || err != nil {
		t.Errorf("CommitAll = %v, %v, want the submodule committed", changed, err)
	}
	if got := gitOut(t, r.Dir, "ls-tree", w.Branch, "sub"); !strings.HasPrefix(got, "160000 commit ") {
		t.Errorf("the commit holds %q, want a submodule", got)
	}
}

// Git takes no edit inside a submodule into a commit of the checkout, and the
// checkout's own copy of the submodule goes with it.
func TestCommitAllNamesTheWorkInASubmodule(t *testing.T) {
	origin := newRepo(t)
	shIn(t, origin.Dir, "git commit -q --allow-empty -m next")
	r := newRepo(t)
	shIn(t, r.Dir, "git -c protocol.file.allow=always submodule --quiet add '"+origin.Dir+"' lib; git commit -qm lib")
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", base)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		agent string
		lost  bool
	}{
		"an edit":            {"echo x >> lib/main.go", true},
		"a commit":           {"cd lib; echo x >> main.go; git -c user.name=t -c user.email=t@example.com commit -qam own", true},
		"a build":            {"echo o > lib/main.o", false},
		"a commit of theirs": {"cd lib; git checkout -q HEAD~1", false},
	} {
		shIn(t, w.Dir, "git -c protocol.file.allow=always submodule --quiet update --init; "+c.agent)
		_, err := w.CommitAll(t.Context(), "fix: edit")
		if named := err != nil && strings.Contains(err.Error(), `"lib"`); named != c.lost || named != (err != nil) {
			t.Errorf("CommitAll after %s in a submodule = %v", name, err)
		}
		if err := w.Advance(t.Context(), base); err != nil {
			t.Fatal(err)
		}
		if left := shIn(t, w.Dir, "ls -A lib; git status --porcelain"); left != "" {
			t.Errorf("after %s the next review finds %q", name, left)
		}
	}
}

// Without its .git a checkout is no repository to its handle, never the one
// around it: the next command would switch, clean, or commit the user's.
func TestCheckoutWithoutGitIsNotTheUsersRepository(t *testing.T) {
	r := newRepo(t)
	w, err := r.AddWorktree(t.Context(), "lane-0", "run-l1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(w.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "config", "status.showUntrackedFiles", "no")
	if tip, err := r.SubRepo(w.Dir).Tip(t.Context(), "HEAD"); err == nil {
		t.Errorf("HEAD of a checkout without .git reads %s", tip)
	}
	if err := w.StartBranch(t.Context(), LaneBranch("run-l1-2", "next"), "HEAD"); err == nil {
		t.Error("a branch started in a checkout without .git")
	}
	if got := gitOut(t, r.Dir, "status", "--porcelain", "--branch"); got != "## main" {
		t.Errorf("the user's checkout is %q", got)
	}
}
