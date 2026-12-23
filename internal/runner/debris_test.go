// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// debris are states a review can leave its checkout in. Each reached the next
// review's commit or the user's checkout, or cost the review its own work.
var debris = map[string]struct {
	body string
	want Status
	kept bool // on a branch for a human
}{
	"a read-only directory of a failed review": {"mkdir -p ro; echo left > ro/left; chmod a-w ro; exit 3", StatusFail, false},
	"files its own ignore file hid":            {"echo '*.o' > .gitignore; echo left > left.o; exit 3", StatusFail, false},
	"no .git of a failed review":               {"echo left > left; rm .git; exit 3", StatusFail, false},
	"no .git":                                  {"echo a > a.txt; echo b > b.txt; rm .git", StatusOK, false},
	"no .git, then a commit":                   {"echo a > a.txt; echo b > b.txt; rm .git; git add -A; git commit -qm own; true", StatusOK, false},
	"a lock":                                   {`echo a > a.txt; echo b > b.txt; : > "$(git rev-parse --git-dir)/index.lock"`, StatusOK, false},
	"a rebase":                                 {"echo c > feature.txt; git add -A; git commit -qm own; git rebase -q feature; echo a > a.txt; echo b > b.txt", StatusFail, true},
	"a path git cannot add":                    {"echo a > a.txt; echo b > b.txt; git init -q nested", StatusFail, true},
	"a repository with a commit":               {"echo a > a.txt; echo b > b.txt; git init -q nested; git -C nested -c user.name=t -c user.email=t@example.com commit -q --allow-empty -m own", StatusFail, true},
}

func TestDebrisOfAReviewStaysItsOwn(t *testing.T) {
	// The first launch leaves the debris, the next in the same checkout is an
	// obedient review, and what runs on the other lane does nothing.
	script := func(body string) string {
		return `
at=$(dirname "$0")
if mkdir "$at/first" 2>/dev/null; then
	pwd > "$at/dir"
` + body + `
	echo 'RESULT: changed=2'
elif [ "$(cat "$at/dir")" = "$PWD" ]; then
	echo c > c.txt
	echo 'RESULT: changed=1'
fi`
	}
	setUp := func(t *testing.T, repo string) (check func(r *Runner, want Status, kept bool, status string, landed ...string)) {
		t.Helper()
		checkUser := userBranches(t, repo)
		if err := os.WriteFile(filepath.Join(repo, "user.txt"), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		start := gitOut(t, repo, "rev-parse", "main")
		return func(r *Runner, want Status, kept bool, status string, landed ...string) {
			t.Helper()
			files, wantFiles, wantFails := []string{}, []string{"a.txt", "b.txt", "c.txt"}, 0
			if want == StatusFail {
				wantFiles, wantFails = wantFiles[2:], 1
			}
			if c := r.Stats().Counts(); c.Fail != wantFails || c.OK != c.Total()-wantFails {
				t.Errorf("counts = %+v, want %d failed: %+v", c, wantFails, r.Stats().Failures())
			}
			for _, tip := range landed {
				files = append(files, strings.Fields(gitOut(t, repo, "diff", "--name-only", start, tip))...)
			}
			slices.Sort(files)
			if files = slices.Compact(files); !slices.Equal(files, wantFiles) {
				t.Errorf("the run landed %q, want %q", files, wantFiles)
			}
			if kept {
				assertKeptForAHuman(t, repo)
			}
			if got := gitOut(t, repo, "symbolic-ref", "HEAD") + " " + gitOut(t, repo, "status", "--porcelain", "--ignored"); got != "refs/heads/main "+status {
				t.Errorf("the user's checkout is %q", got)
			}
			checkUser()
		}
	}
	// What git could not commit stays in a directory of its own, and only that.
	checkAside := func(t *testing.T, repo, body string) {
		t.Helper()
		kept, _ := filepath.Glob(filepath.Join(repo, ".gauntlet", "worktrees", "*-kept-*"))
		want := 0
		if strings.Contains(body, "nested") {
			want = 1
		}
		if len(kept) != want {
			t.Errorf("set aside %q, want %d", kept, want)
		}
		for _, dir := range kept {
			if _, err := os.Stat(filepath.Join(dir, "nested", ".git")); err != nil {
				t.Error(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}
		_ = os.Remove(filepath.Join(repo, ".gauntlet", "worktrees")) // fails when a checkout is left
		_ = os.Remove(filepath.Join(repo, ".gauntlet"))
	}
	for name, tc := range debris {
		t.Run("lane, "+name, func(t *testing.T) {
			repo := testRepo(t)
			check := setUp(t, repo)
			set, _ := promptSet(t, "a-review", "b-review", "c-review", "d-review")
			cfg := baseConfig(t, repo, set, set.Names(), fakeAgent(t, t.TempDir(), "claude", script(tc.body)))
			cfg.Jobs, cfg.NoSandbox = 2, true
			r := runQuiet(t, cfg)
			checkAside(t, repo, tc.body)
			check(r, tc.want, tc.kept, "?? user.txt", "main")
			if _, err := os.Lstat(filepath.Join(repo, ".gauntlet")); !os.IsNotExist(err) {
				t.Errorf(".gauntlet is left behind: %v", err)
			}
		})
		t.Run("stacked, "+name, func(t *testing.T) {
			repo, _ := stackRepo(t)
			fakeGH(t)
			// A stacked run starts with no untracked file, so the user's is ignored.
			ignore := filepath.Join(t.TempDir(), "ignore")
			if err := os.WriteFile(ignore, []byte("user.txt\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitOut(t, repo, "config", "core.excludesFile", ignore)
			check := setUp(t, repo)
			cfg := stackConfig(t, repo, []string{"a-review", "b-review"}, script(tc.body))
			cfg.NoSandbox = true
			r := runQuiet(t, cfg)
			checkAside(t, repo, tc.body)
			check(r, tc.want, tc.kept, "!! user.txt",
				strings.Fields(gitOut(t, repo, "for-each-ref", "--format=%(refname)", "refs/heads/review/"))...)
		})
	}
}
