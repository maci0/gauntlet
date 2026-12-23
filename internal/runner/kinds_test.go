// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// kinds are the repositories a run can be started in. Each returns the
// directory to review, on a branch with a commit.
var kinds = map[string]func(t *testing.T) string{
	"a linked worktree": func(t *testing.T) string {
		dir := filepath.Join(t.TempDir(), "linked")
		gitOut(t, testRepo(t), "worktree", "add", "-q", "-b", "side/work", dir)
		return dir
	},
	"a linked worktree of a bare repository": func(t *testing.T) string {
		hub, dir := bareRepo(t), filepath.Join(t.TempDir(), "linked")
		gitOut(t, hub, "worktree", "add", "-q", "-b", "side/work", dir)
		return dir
	},
	"a submodule": func(t *testing.T) string {
		return asTest(t, filepath.Join(withSubmodule(t), "sub"))
	},
	"a repository with a submodule": withSubmodule,
	"a git directory elsewhere": func(t *testing.T) string {
		repo := testRepo(t)
		gitOut(t, repo, "init", "-q", "--separate-git-dir", filepath.Join(t.TempDir(), "elsewhere"))
		return repo
	},
	"a path of odd characters": func(t *testing.T) string {
		return clone(t, testRepo(t), "a b'c\"d$(x)`y`e\u0301 %s")
	},
	"behind a symlink": func(t *testing.T) string {
		link := filepath.Join(t.TempDir(), "link")
		if err := os.Symlink(testRepo(t), link); err != nil {
			t.Fatal(err)
		}
		return link
	},
	"a branch of odd characters": func(t *testing.T) string { return onBranch(t, "feat/a'b\"c$(x)`y`%s-\u00fc\u202e#1") },
	"a branch that is not UTF-8": func(t *testing.T) string { return onBranch(t, "feat/\xff\xfe") },
	"a tag of the branch's name": func(t *testing.T) string {
		repo := testRepo(t)
		gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
		gitOut(t, repo, "tag", "main", "HEAD~1")
		return repo
	},
	"SHA-256":  func(t *testing.T) string { return initRepo(t, "--object-format=sha256") },
	"reftable": func(t *testing.T) string { return initRepo(t, "--ref-format=reftable") },
	"a shallow clone": func(t *testing.T) string {
		repo := testRepo(t)
		gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "two")
		return clone(t, repo, "shallow", "--depth=1")
	},
	"a partial clone": func(t *testing.T) string {
		repo := testRepo(t)
		gitOut(t, repo, "config", "uploadpack.allowFilter", "true")
		gitOut(t, repo, "config", "uploadpack.allowAnySHA1InWant", "true")
		return clone(t, repo, "partial", "--filter=blob:none")
	},
	"a talkative configuration": func(t *testing.T) string {
		repo := testRepo(t)
		for _, kv := range []string{
			"color.ui=always", "column.ui=always", "status.branch=true", "status.short=true",
			"diff.noprefix=true", "diff.ignoreSubmodules=all", "log.decorate=full", "log.follow=true",
			"push.default=nothing", "commit.verbose=true", "commit.cleanup=scissors", "core.abbrev=5",
			"merge.conflictStyle=zdiff3", "merge.stat=true", "merge.log=true", "branch.sort=-committerdate",
			"checkout.guess=false", "format.pretty=fuller", "core.logAllRefUpdates=false",
		} {
			key, value, _ := strings.Cut(kv, "=")
			gitOut(t, repo, "config", key, value)
		}
		return repo
	},
}

func asTest(t *testing.T, dir string) string {
	t.Helper()
	gitOut(t, dir, "config", "user.email", "test@example.invalid")
	gitOut(t, dir, "config", "user.name", "test")
	return dir
}

func clone(t *testing.T, repo, name string, args ...string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	gitOut(t, repo, append(append([]string{"clone", "-q"}, args...), "file://"+repo, dir)...)
	return asTest(t, dir)
}

func bareRepo(t *testing.T) string { return clone(t, testRepo(t), "hub.git", "--bare") }

func withSubmodule(t *testing.T) string {
	t.Helper()
	repo := testRepo(t)
	gitOut(t, repo, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", testRepo(t), "sub")
	gitOut(t, repo, "commit", "-qm", "add sub")
	return repo
}

func onBranch(t *testing.T, name string) string {
	t.Helper()
	repo := testRepo(t)
	if out, err := exec.Command("git", "-C", repo, "switch", "-qc", name).CombinedOutput(); err != nil {
		t.Skipf("this file system cannot hold the branch: %s", out)
	}
	return repo
}

func initRepo(t *testing.T, args ...string) string {
	t.Helper()
	dir := t.TempDir()
	if out, err := exec.Command("git", append(append([]string{"init", "-q", "-b", "main"}, args...), dir)...).CombinedOutput(); err != nil {
		t.Skipf("this git cannot: %s", out)
	}
	asTest(t, dir)
	writeIn(t, dir, "main.go", "package main\n")
	gitOut(t, dir, "add", "-A")
	gitOut(t, dir, "commit", "-qm", "init")
	return dir
}

// Every kind of repository keeps the work of a run in each mode: it lands, with
// a conflict resolved on the way, on the branch and with nothing left behind.
func TestRunLandsInEveryKindOfRepository(t *testing.T) {
	const body = `
case "$*" in
*"commit assistant"*) git add -A; git commit -qm "chore: step

Co-Authored-By: Claude <noreply@anthropic.com>"; exit;;
*"Conflicted files:"*) grep -v -e '^<<<<<<<' -e '^|||||||' -e '^=======$' -e '^>>>>>>>' shared.txt > merged.tmp; mv merged.tmp shared.txt; echo 'RESOLVE: done'; exit;;
*a-review*) mkdir -p new; echo a > new/a.txt; echo a > shared.txt; rm -f main.go;;
*) mkdir -p new; echo b > new/b.txt; echo b > shared.txt;;
esac
echo 'RESULT: changed=2'`
	inPlace := func(cfg *Config) { cfg.Commit = true }
	lanes := func(cfg *Config) { cfg.Jobs, cfg.ResolveConflicts = 2, true }
	target := func(cfg *Config) { cfg.Jobs, cfg.JobsTarget, cfg.ResolveConflicts = 2, "HEAD", true }
	run := func(kind string, repoOf func(*testing.T) string, mode string, set func(*Config)) {
		t.Run(kind+", "+mode, func(t *testing.T) {
			t.Parallel()
			repo := repoOf(t)
			prompts, _ := promptSet(t, "a-review", "b-review")
			cfg := baseConfig(t, repo, prompts, []string{"a-review", "b-review"}, fakeAgent(t, t.TempDir(), "claude", body))
			set(&cfg)
			branch := gitOut(t, repo, "rev-parse", "--symbolic-full-name", "HEAD")
			before := gitOut(t, repo, "rev-parse", "HEAD")

			r, events := runRecorded(t, cfg)

			defer func() {
				if t.Failed() {
					t.Logf("the run said:\n%s", logText(events))
				}
			}()
			if c := r.Stats().Counts(); c.OK != 2 || c.Total() != 2 || r.Stats().CommitFails() != 0 {
				t.Errorf("counts = %+v, commit failures %d: %+v", c, r.Stats().CommitFails(), r.Stats().Failures())
			}
			landed := "HEAD"
			if cfg.JobsTarget != "" {
				landed = "refs/gauntlet/jobs-target/" + strings.TrimPrefix(branch, "refs/heads/")
				if after := gitOut(t, repo, "rev-parse", "HEAD"); after != before {
					t.Errorf("HEAD moved from %s to %s", before, after)
				}
			}
			for _, name := range []string{"new/a.txt", "new/b.txt", "shared.txt"} {
				if out, err := exec.Command("git", "-C", repo, "cat-file", "-e", landed+":"+name).CombinedOutput(); err != nil {
					t.Fatalf("%q does not hold %s: %s", landed, name, out)
				}
			}
			if after := gitOut(t, repo, "rev-parse", "--symbolic-full-name", "HEAD"); after != branch {
				t.Errorf("HEAD is on %q, was on %q", after, branch)
			}
			if got := gitOut(t, repo, "log", "--format=%B", before+".."+landed); strings.Contains(got, "Co-Authored-By") {
				t.Errorf("attribution kept: %q", got)
			}
			if got := gitOut(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/gauntlet/"); got != "" {
				t.Errorf("branches left: %q", got)
			}
			if got := gitOut(t, repo, "worktree", "list"); strings.Contains(got, ".gauntlet") {
				t.Errorf("worktrees left: %q", got)
			}
			if gitOut(t, repo, "rev-parse", "--is-bare-repository") == "false" {
				if got := gitOut(t, repo, "status", "--porcelain"); got != "" {
					t.Errorf("status = %q", got)
				}
			}
			if _, err := os.Lstat(filepath.Join(repo, ".gauntlet")); err == nil {
				t.Error(".gauntlet left")
			}
		})
	}
	for kind, repoOf := range kinds {
		run(kind, repoOf, "in place", inPlace)
		run(kind, repoOf, "lanes", lanes)
		run(kind, repoOf, "target", target)
	}
	// Reviews beside the checkout need none.
	run("a bare repository", bareRepo, "target", target)
	// In place an agent commits, and git add leaves out what is beyond the patterns.
	sparse := func(t *testing.T) string {
		repo := testRepo(t)
		gitOut(t, repo, "sparse-checkout", "set", "in")
		return repo
	}
	run("a sparse checkout", sparse, "lanes", lanes)
	run("a sparse checkout", sparse, "target", target)
}

// In place, a review of a git directory would have an agent edit the
// repository's own configuration, hooks, and objects.
func TestInPlaceRunRefusesAGitDirectory(t *testing.T) {
	repo := testRepo(t)
	for _, dir := range []string{bareRepo(t), filepath.Join(repo, ".git"), filepath.Join(repo, ".git", "hooks")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		prompts, _ := promptSet(t, "a-review")
		bus := NewBus()
		drain(bus)
		_, err := New(t.Context(), baseConfig(t, dir, prompts, []string{"a-review"}, "/bin/true"), bus)
		bus.Close()
		if err == nil || !strings.Contains(err.Error(), "is a git directory") {
			t.Errorf("New in %s = %v, want it refused", dir, err)
		}
	}
}
