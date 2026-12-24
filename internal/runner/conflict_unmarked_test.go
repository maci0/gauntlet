// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"path/filepath"
	"testing"
)

// A file that is binary, or that one side deleted, conflicts without a marker.
// Leaving it alone resolves nothing: the review's side would be dropped with
// its branch. Writing or removing it does.
func TestParallelModeNeedsAnAnswerToAConflictWithoutMarkers(t *testing.T) {
	const cannot, take = `echo "RESOLVE: I could not tell which side was right"`, `printf 'ab\000' > logo.bin; echo "RESOLVE: done"`
	for _, tc := range []struct {
		name, second, resolve string
		conflicts             int
	}{
		{"binary, left alone", `printf 'b\000' > logo.bin`, cannot, 1},
		{"binary, written", `printf 'b\000' > logo.bin`, take, 0},
		{"binary, kept as the prompt says", `printf 'b\000' > logo.bin`, `touch logo.bin; echo "RESOLVE: done"`, 0},
		{"deleted, left alone", "rm logo.bin", cannot, 1},
		{"deleted, written", "rm logo.bin", take, 0},
		{"deleted, removed", "rm logo.bin", `rm logo.bin; echo "RESOLVE: done"`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := testRepo(t)
			if err := os.WriteFile(filepath.Join(repo, "logo.bin"), []byte("x\x00"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitOut(t, repo, "add", "-A")
			gitOut(t, repo, "commit", "-qm", "add the logo")
			set, _ := promptSet(t, "a-review", "b-review")
			ran := filepath.Join(t.TempDir(), "conflicts")
			t.Setenv("GAUNTLET_TEST_CONFLICTS", ran)
			bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*) echo ran >> "$GAUNTLET_TEST_CONFLICTS"; `+tc.resolve+` ;;
*a-review*) printf 'a\000' > logo.bin; echo "RESULT: changed=1" ;;
*) `+tc.second+`; echo "RESULT: changed=1" ;;
esac`)
			cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
			cfg.Jobs = 2
			cfg.ResolveConflicts = true

			r := runQuiet(t, cfg)

			if _, err := os.Stat(ran); err != nil {
				t.Fatal("no conflict to resolve: the test proved nothing")
			}
			if c := r.Stats().Counts(); c.Conflict != tc.conflicts || c.OK != 2-tc.conflicts {
				t.Errorf("counts = %+v, want %d conflicts", c, tc.conflicts)
			}
			if kept := gitOut(t, repo, "branch", "--list", "gauntlet/*"); (kept != "") != (tc.conflicts > 0) {
				t.Errorf("review branches left = %q, with %d conflicts", kept, tc.conflicts)
			}
		})
	}
}

// What the merge added without a conflict is not the resolver's work: a symlink
// there, which the marker scan refuses to open, kept every resolution out. A
// file the resolver put in a directory of its own did too.
func TestParallelModeResolvesAConflictBesideASymlink(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	ran := filepath.Join(t.TempDir(), "conflicts")
	t.Setenv("GAUNTLET_TEST_CONFLICTS", ran)
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*)
	echo ran >> "$GAUNTLET_TEST_CONFLICTS"
	mkdir -p both
	printf 'package both\n' > both/both.go
	printf 'package main\n' > main.go
	echo "RESOLVE: done" ;;
*a-review*)
	printf 'package a\n' > main.go
	ln -s main.go a.link
	echo "RESULT: changed=1" ;;
*)
	printf 'package b\n' > main.go
	ln -s main.go b.link
	echo "RESULT: changed=1" ;;
esac`)
	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.ResolveConflicts = true

	r, events := runRecorded(t, cfg)

	if _, err := os.Stat(ran); err != nil {
		t.Fatal("no conflict to resolve: the test proved nothing")
	}
	if c := r.Stats().Counts(); c.OK != 2 {
		t.Errorf("counts = %+v, want both reviews landed:\n%s", c, logText(events))
	}
	for _, name := range []string{"a.link", "b.link", "both/both.go"} {
		gitOut(t, repo, "cat-file", "-e", "HEAD:"+name)
	}
}

// A resolver that resets the merge, against its instructions, leaves nothing to
// commit. That is no resolution: the review's branch was deleted as landed.
func TestParallelModeKeepsTheBranchOfAnUndoneMerge(t *testing.T) {
	const more = "echo $$ > $$.txt"
	for _, tc := range []struct{ name, besides, undo string }{
		{"the conflict alone", ":", "git checkout -qf"},
		{"with what git merged", more, "git reset -q --hard"},
		{"then an answer", more, "git reset -q --hard; echo both > main.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := testRepo(t)
			set, _ := promptSet(t, "a-review", "b-review")
			bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*) `+tc.undo+`; echo "RESOLVE: done" ;;
*) echo $$ > main.go; `+tc.besides+`; echo "RESULT: changed=1" ;;
esac`)
			cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
			cfg.Jobs = 2
			cfg.ResolveConflicts = true

			r, events := runRecorded(t, cfg)

			if c := r.Stats().Counts(); c.Conflict != 1 || c.OK != 1 {
				t.Errorf("counts = %+v, want one conflict:\n%s", c, logText(events))
			}
			if kept := gitOut(t, repo, "branch", "--list", "gauntlet/*"); kept == "" {
				t.Error("the branch of the review that did not land is gone")
			}
		})
	}
}
