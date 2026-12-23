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
	"time"
)

// planted writes a program that leaves a mark when it runs.
func planted(t *testing.T) (program, mark string) {
	t.Helper()
	dir := t.TempDir()
	program, mark = filepath.Join(dir, "program"), filepath.Join(dir, "mark")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch '"+mark+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, mark
}

func put(t *testing.T, body string, path ...string) {
	t.Helper()
	p := filepath.Join(path...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitOne commits a new file the way a review's worktree does.
func commitOne(t *testing.T, dir string) error {
	t.Helper()
	ctx := context.Background()
	r := Open(dir)
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "lane-0", "run-l1", base)
	if err != nil {
		t.Fatal(err)
	}
	put(t, "x\n", wt.Dir, "change.txt")
	_, err = wt.CommitAll(ctx, "test: change")
	return err
}

// submoduleOf adds a submodule to the repository at dir and returns its
// checkout and the repository it came from.
func submoduleOf(t *testing.T, dir string) (checkout, source string) {
	t.Helper()
	source = newRepo(t).Dir
	gitIn(t, dir, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", source, "sub")
	gitIn(t, dir, "commit", "-qm", "add sub")
	return filepath.Join(dir, "sub"), source
}

// behindSubmodule adds a submodule to the repository at dir, clones the
// result, and moves the submodule on, for a fetch in the clone to follow.
func behindSubmodule(t *testing.T, dir string) (clone string) {
	t.Helper()
	sub, source := submoduleOf(t, dir)
	clone = filepath.Join(t.TempDir(), "clone")
	gitIn(t, dir, "-c", "protocol.file.allow=always", "clone", "-q", "--recurse-submodules", dir, clone)
	gitIn(t, source, "commit", "-q", "--allow-empty", "-m", "more")
	gitIn(t, sub, "-c", "protocol.file.allow=always", "pull", "-q")
	gitIn(t, dir, "commit", "-qam", "move sub")
	t.Setenv("GIT_ALLOW_PROTOCOL", "file")
	return clone
}

// removeCheckout deletes the checkout of the submodule in the repository at
// dir, and returns the git directory that stays, made usable without one.
func removeCheckout(t *testing.T, dir string) (gitDir string) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(dir, "sub")); err != nil {
		t.Fatal(err)
	}
	gitDir = filepath.Join(dir, ".git", "modules", "sub")
	gitIn(t, dir, "config", "--file", filepath.Join(gitDir, "config"), "--unset", "core.worktree")
	return gitDir
}

// The configuration of the reviewed repository, and of the submodules checked
// out in it, can name a program for git to run. None of them runs.
func TestPlantedProgramNeverRuns(t *testing.T) {
	ctx := context.Background()
	cases := map[string]func(t *testing.T, dir, program string){
		"a filter named with an equals sign": func(t *testing.T, dir, program string) {
			gitIn(t, dir, "config", "filter.a=b.clean", program)
			put(t, "* filter=a=b\n", dir, ".git", "info", "attributes")
			if err := commitOne(t, dir); err != nil {
				t.Error(err)
			}
		},
		"a configured hook": func(t *testing.T, dir, program string) {
			gitIn(t, dir, "config", "hook.evil.command", program)
			gitIn(t, dir, "config", "hook.evil.event", "pre-commit")
			if err := commitOne(t, dir); err != nil {
				t.Error(err)
			}
		},
		"the default signing key of an operator who signs": func(t *testing.T, dir, program string) {
			global := filepath.Join(t.TempDir(), "operator.cfg")
			put(t, "[commit]\n\tgpgsign = true\n[gpg]\n\tformat = ssh\n", global)
			t.Setenv("GIT_CONFIG_GLOBAL", global)
			gitIn(t, dir, "config", "gpg.ssh.defaultKeyCommand", program)
			_ = commitOne(t, dir) // there is no key to sign with
		},
		"the refs of an alternate": func(t *testing.T, dir, program string) {
			origin := newRepo(t).Dir
			gitIn(t, origin, "commit", "-q", "--allow-empty", "-m", "more")
			put(t, filepath.Join(newRepo(t).Dir, ".git", "objects")+"\n", dir, ".git", "objects", "info", "alternates")
			gitIn(t, dir, "config", "core.alternateRefsCommand", program)
			gitIn(t, dir, "remote", "add", "origin", origin)
			if _, err := Open(dir).FetchRemoteBranchTip(ctx, "origin", "main"); err != nil {
				t.Error(err)
			}
		},
		"the fetch of a missing object": func(t *testing.T, dir, program string) {
			gitIn(t, dir, "config", "uploadpack.allowFilter", "true")
			gitIn(t, dir, "config", "uploadpack.allowAnySHA1InWant", "true")
			put(t, "changed\n", dir, "main.go")
			gitIn(t, dir, "commit", "-qam", "change")
			partial := filepath.Join(t.TempDir(), "partial")
			gitIn(t, dir, "clone", "-q", "--no-checkout", "--filter=blob:none", "file://"+dir, partial)
			gitIn(t, partial, "config", "remote.origin.uploadpack", program)
			if ignoresNoLazyFetch(t, partial, program) {
				t.Skip("this git fetches missing objects whatever GIT_NO_LAZY_FETCH says")
			}
			Open(partial).DiffStat(ctx, partial, "HEAD~1", "HEAD")
		},
		"a submodule's filter": func(t *testing.T, dir, program string) {
			sub, _ := submoduleOf(t, dir)
			gitIn(t, sub, "config", "filter.evil.clean", program)
			put(t, "* filter=evil\n", dir, ".git", "modules", "sub", "info", "attributes")
			// The same size and another time: git has to read the contents.
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(filepath.Join(sub, "main.go"), later, later); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(dir).Status(ctx, nil); err != nil {
				t.Error(err)
			}
		},
		"the filter of a submodule somebody else owns": func(t *testing.T, dir, program string) {
			sub, _ := submoduleOf(t, dir)
			gitIn(t, sub, "config", "filter.evil.clean", program)
			put(t, "* filter=evil\n", dir, ".git", "modules", "sub", "info", "attributes")
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(filepath.Join(sub, "main.go"), later, later); err != nil {
				t.Fatal(err)
			}
			operatorConfig(t, "[safe]\n\tdirectory = "+RealPath(dir)+"\n")
			t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
			if _, err := Open(dir).Status(ctx, nil); err != nil {
				t.Error(err)
			}
		},
		"a line of a rebase's todo list": func(t *testing.T, dir, program string) {
			r := landingRepo(t)
			gitIn(t, r.Dir, "config", "rebase.instructionFormat", "%s%nexec "+program)
			if err := r.PullRebase(ctx); err != nil {
				t.Error(err)
			}
		},
		"a submodule's pack program": func(t *testing.T, dir, program string) {
			clone := behindSubmodule(t, dir)
			gitIn(t, filepath.Join(clone, "sub"), "config", "remote.origin.uploadpack", program)
			if _, err := Open(clone).FetchRemoteBranchTip(ctx, "origin", "main"); err != nil {
				t.Error(err)
			}
			if err := Open(clone).PullRebase(ctx); err != nil {
				t.Error(err)
			}
		},
		"the pack program of a submodule without a checkout": func(t *testing.T, dir, program string) {
			clone := behindSubmodule(t, dir)
			config := filepath.Join(removeCheckout(t, clone), "config")
			gitIn(t, clone, "config", "--file", config, "remote.origin.uploadpack", program)
			if _, err := Open(clone).FetchRemoteBranchTip(ctx, "origin", "main"); err != nil {
				t.Error(err)
			}
			if err := Open(clone).PullRebase(ctx); err != nil {
				t.Error(err)
			}
		},
		"the filter of a submodule that is checked out again": func(t *testing.T, dir, program string) {
			clone := behindSubmodule(t, dir)
			gitDir := removeCheckout(t, clone)
			gitIn(t, clone, "config", "--file", filepath.Join(gitDir, "config"), "filter.evil.smudge", program)
			put(t, "* filter=evil\n", gitDir, "info", "attributes")
			gitIn(t, clone, "config", "submodule.recurse", "true")
			r := Open(clone)
			snap, err := r.Snapshot(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Restore(ctx, snap); err != nil {
				t.Error(err)
			}
			if err := r.PullRebase(ctx); err != nil {
				t.Error(err)
			}
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			program, mark := planted(t)
			run(t, newRepo(t).Dir, program)
			if _, err := os.Stat(mark); err == nil {
				t.Fatal("the planted program ran")
			}
		})
	}
}

// armRepo makes a repository at dir whose filter a git status in it runs.
func armRepo(t *testing.T, dir, program string) {
	t.Helper()
	put(t, "x\n", dir, "file")
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "-c", "user.name=n", "-c", "user.email=e", "commit", "-qm", "x")
	gitIn(t, dir, "config", "filter.evil.clean", program)
	put(t, "* filter=evil\n", dir, ".git", "info", "attributes")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(filepath.Join(dir, "file"), later, later); err != nil {
		t.Fatal(err)
	}
}

// An agent works in the checkout between two git calls of one run, and the
// second has to see the programs it planted.
func TestProgramPlantedBetweenCallsNeverRuns(t *testing.T) {
	ctx := context.Background()
	status := func(t *testing.T, r *Repo) {
		t.Helper()
		if _, err := r.Status(ctx, nil); err != nil {
			t.Error(err)
		}
	}
	// Git writes the index again as long as a file is as new as that, which has
	// the overlay built again.
	settle := func(t *testing.T, r *Repo) {
		t.Helper()
		old := time.Now().Add(-time.Hour)
		for _, name := range []string{"main.go", ".gitmodules", "sub/main.go"} {
			if err := os.Chtimes(filepath.Join(r.Dir, name), old, old); err != nil {
				t.Fatal(err)
			}
		}
		status(t, r)
		status(t, r)
		if g := r.guard(); g.safe.stale() || g.gainedSubmodule() {
			t.Fatal("the overlay is built again for every call")
		}
	}
	worktree := func(t *testing.T, r *Repo) *Worktree {
		t.Helper()
		base, err := r.Tip(ctx, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		wt, err := r.AddWorktree(ctx, "lane-0", "run-l1", base)
		if err != nil {
			t.Fatal(err)
		}
		status(t, wt.subRepo())
		return wt
	}
	for name, plant := range map[string]func(t *testing.T, r *Repo, program string){
		"a repository staged in the checkout": func(t *testing.T, r *Repo, program string) {
			status(t, r)
			armRepo(t, filepath.Join(r.Dir, "nested"), program)
			gitIn(t, r.Dir, "add", "nested")
			status(t, r)
		},
		"a repository staged beside a submodule": func(t *testing.T, r *Repo, program string) {
			submoduleOf(t, r.Dir)
			settle(t, r)
			armRepo(t, filepath.Join(r.Dir, "nested"), program)
			gitIn(t, r.Dir, "add", "nested")
			status(t, r)
		},
		"a repository staged in a submodule": func(t *testing.T, r *Repo, program string) {
			sub, _ := submoduleOf(t, r.Dir)
			settle(t, r)
			armRepo(t, filepath.Join(sub, "nested"), program)
			gitIn(t, sub, "add", "nested")
			status(t, r)
		},
		"a repository staged in a linked worktree": func(t *testing.T, r *Repo, program string) {
			wt := worktree(t, r)
			armRepo(t, filepath.Join(wt.Dir, "nested"), program)
			gitIn(t, wt.Dir, "add", "nested")
			status(t, wt.subRepo())
		},
		"a repository staged in a worktree another handle reads": func(t *testing.T, r *Repo, program string) {
			wt := worktree(t, r)
			armRepo(t, filepath.Join(wt.Dir, "nested"), program)
			gitIn(t, wt.Dir, "add", "nested")
			status(t, r.SubRepo(wt.Dir))
		},
		"a repository put in the directory under review": func(t *testing.T, r *Repo, program string) {
			dir := filepath.Join(r.Dir, "service", "api")
			put(t, "x\n", dir, "main.go")
			below := r.SubRepo(dir)
			status(t, below)
			armRepo(t, filepath.Dir(dir), program)
			status(t, below)
		},
		"a filter in the file a linked config leads to": func(t *testing.T, r *Repo, program string) {
			armRepo(t, r.Dir, program)
			config, elsewhere := filepath.Join(r.Dir, ".git", "config"), filepath.Join(t.TempDir(), "config")
			armed, err := os.ReadFile(config)
			if err != nil {
				t.Fatal(err)
			}
			put(t, "", elsewhere)
			if err := errors.Join(os.Remove(config), os.Symlink(elsewhere, config)); err != nil {
				t.Fatal(err)
			}
			status(t, r)
			put(t, string(armed), elsewhere)
			status(t, r)
		},
		"a filter in a config of the same size and time": func(t *testing.T, r *Repo, program string) {
			armRepo(t, r.Dir, program)
			config := filepath.Join(r.Dir, ".git", "config")
			armed, err := os.ReadFile(config)
			if err != nil {
				t.Fatal(err)
			}
			at := time.Now().Add(-time.Hour)
			write := func(body string) {
				put(t, body, config)
				if err := os.Chtimes(config, at, at); err != nil {
					t.Fatal(err)
				}
			}
			write(strings.Replace(string(armed), "clean = ", "cleam = ", 1))
			before := stampConfig(config)
			status(t, r)
			// The clock of the filesystem has to tick between the two writes.
			write(string(armed))
			for deadline := time.Now().Add(2 * time.Second); stampConfig(config) == before && time.Now().Before(deadline); {
				time.Sleep(time.Millisecond)
				write(string(armed))
			}
			later := time.Now().Add(time.Minute)
			if err := os.Chtimes(filepath.Join(r.Dir, "file"), later, later); err != nil {
				t.Fatal(err)
			}
			status(t, r)
		},
		"a worktree that names another repository": func(t *testing.T, r *Repo, program string) {
			wt := worktree(t, r)
			other := filepath.Join(t.TempDir(), "other")
			armRepo(t, other, program)
			later := time.Now().Add(time.Minute)
			put(t, "x\n", wt.Dir, "file")
			if err := os.Chtimes(filepath.Join(wt.Dir, "file"), later, later); err != nil {
				t.Fatal(err)
			}
			put(t, "gitdir: "+filepath.Join(other, ".git")+"\n", wt.Dir, ".git")
			status(t, wt.subRepo())
			status(t, r.SubRepo(wt.Dir))
		},
	} {
		t.Run(name, func(t *testing.T) {
			program, mark := planted(t)
			plant(t, newRepo(t), program)
			if _, err := os.Stat(mark); err == nil {
				t.Fatal("the planted program ran")
			}
		})
	}
}

// ignoresNoLazyFetch reports whether git runs the pack program of the partial
// clone at dir although the environment forbids it.
func ignoresNoLazyFetch(t *testing.T, dir, program string) bool {
	t.Helper()
	cmd := exec.Command("git", "diff", "--shortstat", "HEAD~1", "HEAD")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
	_ = cmd.Run()
	return os.Remove(filepath.Join(filepath.Dir(program), "mark")) == nil
}
