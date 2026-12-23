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

// gitBranch is what git itself says is checked out in dir.
func gitBranch(t *testing.T, dir string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", "symbolic-ref", "--quiet", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	if exitsWith(err, 1) {
		err = nil // detached
	}
	return strings.TrimPrefix(strings.TrimSuffix(string(out), "\n"), "refs/heads/"), err
}

// CurrentBranch reads HEAD itself where that is certain, and says what git
// says everywhere. Each case names whether it may do without git.
func TestCurrentBranchAgreesWithGit(t *testing.T) {
	head := func(content string) func(t *testing.T, dir string) string {
		return func(t *testing.T, dir string) string {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			return dir
		}
	}
	run := func(args ...string) func(t *testing.T, dir string) string {
		return func(t *testing.T, dir string) string {
			t.Helper()
			gitIn(t, dir, args...)
			return dir
		}
	}
	for name, tc := range map[string]struct {
		set    func(t *testing.T, dir string) (repo string)
		direct bool
	}{
		"a branch":              {run("switch", "-qc", "topic"), true},
		"slashes and non-ASCII": {run("switch", "-qc", "größe/日本/x.y-z_1"), true},
		"unborn":                {run("switch", "-q", "--orphan", "new"), true},
		"packed":                {run("pack-refs", "--all", "--prune"), true},
		"detached":              {run("switch", "-q", "--detach"), true},
		"another ref":           {run("symbolic-ref", "HEAD", "refs/notes/x"), false},
		"written by hand":       {head("ref:   refs/heads/main  \n\n"), false},
		"no valid branch":       {head("ref: refs/heads/a..b\n"), false},
		"the reftable stub":     {head("ref: refs/heads/.invalid\n"), false},
		"a branch that is a symbolic ref": {func(t *testing.T, dir string) string {
			gitIn(t, dir, "symbolic-ref", "refs/heads/master", "refs/heads/main")
			gitIn(t, dir, "symbolic-ref", "HEAD", "refs/heads/master")
			return dir
		}, false},
		"a link": {func(t *testing.T, dir string) string {
			if err := os.Remove(filepath.Join(dir, ".git", "HEAD")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("refs/heads/main", filepath.Join(dir, ".git", "HEAD")); err != nil {
				t.Fatal(err)
			}
			return dir
		}, false},
		"a linked worktree": {func(t *testing.T, dir string) string {
			linked := filepath.Join(t.TempDir(), "linked")
			gitIn(t, dir, "worktree", "add", "-q", "-b", "side/work", linked)
			return linked
		}, true},
		"a subdirectory": {func(t *testing.T, dir string) string {
			sub := filepath.Join(dir, "sub")
			if err := os.Mkdir(sub, 0o755); err != nil {
				t.Fatal(err)
			}
			return sub
		}, true},
		"reftable": {func(t *testing.T, dir string) string {
			cmd := exec.Command("git", "init", "-q", "-b", "trunk", "--ref-format=reftable", filepath.Join(dir, "rt"))
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Skipf("this git has no reftable: %s", out)
			}
			return filepath.Join(dir, "rt")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			r := Open(tc.set(t, newRepo(t).Dir))
			_, direct := r.headBranch()
			if direct != tc.direct {
				t.Errorf("read without git = %v, want %v", direct, tc.direct)
			}
			got, err := r.CurrentBranch(t.Context())
			if want, gitErr := gitBranch(t, r.Dir); (err == nil) != (gitErr == nil) || got != want {
				t.Errorf("CurrentBranch = %q, %v, git says %q, %v", got, err, want, gitErr)
			}
		})
	}

	// The next call sees a switch: nothing is remembered between them.
	r := newRepo(t)
	for _, branch := range []string{"one", "two"} {
		gitIn(t, r.Dir, "switch", "-qc", branch)
		if got, err := r.CurrentBranch(t.Context()); err != nil || got != branch {
			t.Errorf("CurrentBranch = %q, %v, want %q", got, err, branch)
		}
	}
}

func TestReadRefRefusesWhatNoRefIs(t *testing.T) {
	dir := t.TempDir()
	large := filepath.Join(dir, "large")
	if err := os.WriteFile(large, []byte(strings.Repeat("a", refFileMax+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(large, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{large, link, dir, filepath.Join(dir, "missing")} {
		if got, err := readRef(path); err == nil {
			t.Errorf("readRef(%s) = %q", path, got)
		}
	}
}

// Every name plainBranch lets past git, git lets past itself.
func FuzzPlainBranch(f *testing.F) {
	for _, s := range []string{"main", "a/b", ".invalid", "a..b", "a.lock/b", "@", "-x", "a@{b", "größe", "a\x01", "a/", "a.", "\xff"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, name string) {
		if len(name) > 200 || !plainBranch(name) {
			return
		}
		if out, err := exec.Command("git", "check-ref-format", "refs/heads/"+name).CombinedOutput(); err != nil {
			t.Errorf("git refuses %q: %v %s", name, err, out)
		}
	})
}
