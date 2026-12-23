// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/prompt"
)

// The trailer strip rewrites HEAD, so it may only ever touch a commit the
// commit step itself wrote. The tip read before the step is what proves that,
// and when the read fails there is no proof to go on: an empty `before` sends
// the strip into its "clean HEAD whatever it is" mode, which amends whatever
// commit is at HEAD even though nothing established that this step wrote it.
// The launch still runs and still commits, so the repair is to skip the amend
// rather than to abandon the work.
func TestCommitStepSkipsStripWhenHEADCannotBeRead(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for runner tests")
	}
	// An unborn HEAD is the honest way to make the tip read fail: the
	// repository has no commit yet, so `rev-parse --verify HEAD` does not.
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@example.invalid")
	git("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	bin := fakeAgent(t, t.TempDir(), "claude", `
git add -A
git commit -qm "first commit

Co-Authored-By: Cursor <cursoragent@cursor.com>"
exit 0`)

	cfg := baseConfig(t, repo, prompt.Set{}, []string{"a-review"}, bin)
	cfg.Commit = true

	bus := NewBus()
	defer bus.Close()
	drain(bus)
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.runCommitStep(t.Context())

	body := gitOut(t, repo, "log", "-1", "--format=%B")
	if !strings.Contains(body, "Co-Authored-By") {
		t.Fatalf("the strip ran against a HEAD it could not prove this step wrote:\n%s", body)
	}
	if !strings.Contains(body, "first commit") {
		t.Fatalf("the commit step did not land its work at all:\n%s", body)
	}
}

// commitLaunches are the two ways a commit step runs. Each reports whether the
// step failed; a cancel is no failure.
var commitLaunches = map[string]func(ctx context.Context, t *testing.T, repo, bin string, after TimerFn) bool{
	"in a run": func(ctx context.Context, t *testing.T, repo, bin string, after TimerFn) bool {
		cfg := baseConfig(t, repo, prompt.Set{}, []string{"a-review"}, bin)
		cfg.Commit, cfg.Timeout = true, time.Minute
		bus := NewBus()
		bus.SetAfter(after)
		defer bus.Close()
		drain(bus)
		r, err := New(t.Context(), cfg, bus)
		if err != nil {
			t.Fatal(err)
		}
		r.runCommitStep(ctx)
		return r.Stats().CommitFails() != 0
	},
	"on its own": func(ctx context.Context, t *testing.T, repo, bin string, after TimerFn) bool {
		err := CommitNow(ctx, CommitOpts{Dir: repo, Agent: agent.Spec{Tool: "claude"},
			Bin: map[string]string{"claude": bin}, Timeout: time.Minute, After: after})
		if ctx.Err() != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("CommitNow = %v, want a cancel", err)
		}
		return err != nil && !errors.Is(err, context.Canceled)
	},
}

// A commit that lands before its launch is cut short still goes out with the
// next push, so its attribution is stripped however the launch ended.
func TestCancelledCommitLaunchStillStripsItsCommit(t *testing.T) {
	for name, launch := range commitLaunches {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			committed := filepath.Join(t.TempDir(), "committed")
			t.Setenv("GAUNTLET_TEST_COMMITTED", committed)
			bin := fakeAgent(t, t.TempDir(), "claude", `
git commit -qam "fix: the edit" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"
touch "$GAUNTLET_TEST_COMMITTED"
exec sleep 60`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			go cancelOnFile(ctx, cancel, committed)

			if launch(ctx, t, repo, bin, nil) {
				t.Error("a cancelled step counted as failed")
			}

			body := gitOut(t, repo, "log", "-1", "--format=%B")
			if !strings.Contains(body, "fix: the edit") {
				t.Fatalf("the agent's commit is not at HEAD:\n%s", body)
			}
			if strings.Contains(body, "Co-Authored-By") {
				t.Fatalf("the commit kept its attribution:\n%s", body)
			}
		})
	}
}

// The tip of a branch the agent switched to can be the user's own commit, so it
// is never amended, and work that is not on the branch the step started on is
// not a finished step.
func TestCommitStepFailsWhenTheAgentLeavesTheBranch(t *testing.T) {
	for how, script := range map[string]string{
		"to a branch of the user": `git commit -qam "fix: the edit" && git checkout -q other`,
		"to a new branch":         `git checkout -qb topic && git commit -qam "fix: the edit"`,
		"to a detached HEAD":      `git checkout -q --detach && git commit -qam "fix: the edit"`,
	} {
		for name, launch := range commitLaunches {
			t.Run(name+" "+how, func(t *testing.T) {
				repo := testRepo(t)
				start := gitOut(t, repo, "rev-parse", "--abbrev-ref", "HEAD")
				gitOut(t, repo, "checkout", "-qb", "other")
				if err := os.WriteFile(filepath.Join(repo, "own.go"), []byte("package own\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitOut(t, repo, "add", "own.go")
				gitOut(t, repo, "commit", "-q", "-m",
					"feat: the user's own\n\nCo-Authored-By: Cursor <cursoragent@cursor.com>")
				other := gitOut(t, repo, "rev-parse", "HEAD")
				gitOut(t, repo, "checkout", "-q", start)
				if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package edited\n"), 0o644); err != nil {
					t.Fatal(err)
				}

				if !launch(t.Context(), t, repo, fakeAgent(t, t.TempDir(), "claude", script), nil) {
					t.Error("a step that left the branch did not fail")
				}
				if got := gitOut(t, repo, "rev-parse", "other"); got != other {
					t.Errorf("the user's commit %s was amended to %s", other, got)
				}
			})
		}
	}
}

// A file staged beside a commit with a trailer stays staged and out of that
// commit while the strip amends it, and a step that ran to its end fails over
// the file.
func TestCommitStripTakesNoStagedLeftover(t *testing.T) {
	for _, tc := range []struct {
		ending, last string
		failed       bool
	}{
		{ending: "exit 0", last: "exit 0", failed: true},
		{ending: "timeout", last: "exec sleep 60", failed: true},
		{ending: "cancel", last: "exec sleep 60"},
	} {
		for name, launch := range commitLaunches {
			t.Run(tc.ending+" "+name, func(t *testing.T) {
				repo := testRepo(t)
				if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package edited\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				staged := filepath.Join(t.TempDir(), "staged")
				t.Setenv("GAUNTLET_TEST_STAGED", staged)
				bin := fakeAgent(t, t.TempDir(), "claude", `
git commit -qam "fix: the edit" -m "Co-Authored-By: Cursor <cursoragent@cursor.com>"
echo "package more" > more.go
git add more.go
touch "$GAUNTLET_TEST_STAGED"
`+tc.last)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var after TimerFn
				switch tc.ending {
				case "cancel":
					go cancelOnFile(ctx, cancel, staged)
				case "timeout":
					after = func(d time.Duration) (<-chan time.Time, func()) {
						if d != time.Minute { // a kill grace, not the launch timeout
							return realTimer(d)
						}
						due := make(chan time.Time)
						armed, stop := context.WithCancel(t.Context())
						go cancelOnFile(armed, func() { close(due) }, staged)
						return due, stop
					}
				}

				if got := launch(ctx, t, repo, bin, after); got != tc.failed {
					t.Errorf("failed = %v, want %v", got, tc.failed)
				}
				if got := gitOut(t, repo, "show", "--format=%B", "--name-only", "HEAD"); strings.Join(strings.Fields(got), " ") != "fix: the edit main.go" {
					t.Errorf("HEAD = %q, want the agent's commit of main.go alone, without its trailer", got)
				}
				if got := gitOut(t, repo, "diff", "--cached", "--name-only"); got != "more.go" {
					t.Errorf("staged = %q, want more.go", got)
				}
			})
		}
	}
}

// A branch the commit agent switched to holds its owner's commits, trailers
// included, so the strip leaves its tip alone.
func TestCommitStripLeavesTheTipOfABranchTheAgentSwitchedTo(t *testing.T) {
	for name, launch := range commitLaunches {
		t.Run(name, func(t *testing.T) {
			repo := testRepo(t)
			gitOut(t, repo, "switch", "-q", "-c", "theirs")
			gitOut(t, repo, "commit", "-q", "--allow-empty", "-m", "feat: theirs", "-m", "Generated-by: Cursor")
			theirs := gitOut(t, repo, "rev-parse", "HEAD")
			gitOut(t, repo, "switch", "-q", "-")
			if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			bin := fakeAgent(t, t.TempDir(), "claude", "git switch -q theirs")

			if !launch(t.Context(), t, repo, bin, nil) {
				t.Error("a step that committed nothing did not fail")
			}
			if got := gitOut(t, repo, "rev-parse", "theirs"); got != theirs {
				t.Errorf("the branch moved from %s to %s", theirs, got)
			}
		})
	}
}

// cancelOnFile cancels once path exists, and gives up when ctx ends first.
func cancelOnFile(ctx context.Context, cancel context.CancelFunc, path string) {
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(path); err == nil {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
