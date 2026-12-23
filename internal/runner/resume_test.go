// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Unfinished has to name the review whose agent is running and never one
// whose result is recorded: the first would be lost on resume, the second
// would run twice. The checkpoint path that consumes it is pinned in
// the checkpoint tests.
func TestUnfinishedCountsTheRunningReviewAndNotTheRecordedOnes(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review")
	gate := t.TempDir()
	started, release := filepath.Join(gate, "started"), filepath.Join(gate, "release")
	// Released on the way out too, so a failing assertion cannot leave the
	// blocked stub agent waiting forever. The stub also stops once the gate
	// directory is gone, since TempDir removes it right after this runs.
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o644) })
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in *b-review*)
  touch '`+started+`'
  while [ ! -e '`+release+`' ] && [ -d '`+gate+`' ]; do sleep 0.05; done ;;
esac
echo "RESULT: no-changes"`)

	all := []string{"a-review", "b-review", "c-review"}
	cfg := baseConfig(t, repo, set, all, bin)
	var progress atomic.Int32
	cfg.OnProgress = func() { progress.Add(1) }

	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		r.Run(context.Background())
		close(done)
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("b-review never started")
		}
		time.Sleep(20 * time.Millisecond)
	}

	unfinished := r.unfinished()
	var recorded []string
	for _, res := range r.Stats().Results() {
		recorded = append(recorded, res.Review)
	}
	if len(unfinished) == 0 || unfinished[0] != "b-review" {
		t.Errorf("the running review must come first in Unfinished, got %v", unfinished)
	}
	for _, name := range recorded {
		if slices.Contains(unfinished, name) {
			t.Errorf("%s has a recorded result and is still listed unfinished: %v", name, unfinished)
		}
	}
	if got := len(unfinished) + len(recorded); got != len(all) {
		t.Errorf("unfinished %v and recorded %v should cover the %d reviews exactly", unfinished, recorded, len(all))
	}

	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	<-done
	bus.Close()

	if left := r.unfinished(); len(left) != 0 {
		t.Errorf("a finished loop left %v unfinished", left)
	}
	// One call per recorded result and one for the finished loop.
	if n := progress.Load(); n != int32(len(all)+1) {
		t.Errorf("OnProgress ran %d times, want %d", n, len(all)+1)
	}
}

// A resumed run keeps its run id, so without a generation in the branch names
// its lanes would collide with the lane branches a killed predecessor left at
// an older base, and the loop would fall back to reviewing in place.
func TestAResumedParallelRunStepsAroundItsPredecessorsBranches(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	// What a killed generation-0 process leaves: lane branches with work on
	// them, at a commit the current HEAD is not.
	gitOut(t, repo, "checkout", "-q", "-b", "dead-lane")
	if err := os.WriteFile(filepath.Join(repo, "half.txt"), []byte("unmerged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, repo, "add", "half.txt")
	gitOut(t, repo, "commit", "-qm", "half done")
	gitOut(t, repo, "checkout", "-q", "main")
	for _, lane := range []string{"lane-0", "lane-1"} {
		gitOut(t, repo, "branch", "gauntlet/test-l1/"+lane, "dead-lane")
	}
	// And a review branch the kill cut off before anything was committed.
	gitOut(t, repo, "branch", "gauntlet/test-l1-lane0-00/a-review", "main")

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.Generation = 1

	r, got := runRecorded(t, cfg)

	if c := r.Stats().Counts(); c.OK != 2 {
		t.Fatalf("counts: %+v", c)
	}
	sawGeneration := false
	for _, ev := range got {
		if strings.Contains(ev.Text, "falling back to sequential") {
			t.Fatalf("the lanes collided with the predecessor's branches: %s", ev.Text)
		}
		if strings.Contains(ev.Branch, "test-g1-l1") {
			sawGeneration = true
		}
	}
	if !sawGeneration {
		t.Error("no review branch carried the generation")
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/test-l1-lane0-00/a-review"); out != "" {
		t.Errorf("the predecessor's empty review branch was kept: %s", out)
	}
	// The predecessor's branches carry work and are left for a person.
	for _, lane := range []string{"lane-0", "lane-1"} {
		if out := gitOut(t, repo, "branch", "--list", "gauntlet/test-l1/"+lane); out == "" {
			t.Errorf("the predecessor's %s branch was deleted", lane)
		}
	}
}

// A split pass run in bands must cover the tree exactly as the one-thread
// listing does: every tracked file in exactly one band scope, every band
// running exactly once, no band on the whole tree. Five bands over four
// directories plus main.go leaves one band empty, which must skip rather
// than run unscoped.
func TestSplitBandsCoverOneThreadListingExactlyOnce(t *testing.T) {
	repo := testRepo(t)
	for _, d := range []string{"bandalpha", "bandbravo", "bandcharlie", "banddelta"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
		for f := range 2 {
			name := fmt.Sprintf("f%d.go", f)
			if err := os.WriteFile(filepath.Join(repo, d, name), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	oneThread := gitOut(t, repo, "ls-files")
	set, _ := promptSet(t, "sec-review")
	prompts := t.TempDir()
	bin := fakeAgent(t, t.TempDir(), "claude", "for last; do :; done\nprintf '%s' \"$last\" > \""+prompts+"/$$\"\necho \"RESULT: no-changes\"")
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Jobs, cfg.Split = 5, map[string]int{"sec-review": 5}
	r, events := runRecorded(t, cfg)
	c := r.Stats().Counts()
	if c.Failures() != 0 || c.Total() != 5 {
		t.Fatalf("counts %+v, want five split copies and none failed", c)
	}
	if c.OK+c.Skipped != 5 {
		t.Fatalf("counts %+v, want every band run or skipped-empty", c)
	}
	entries, err := os.ReadDir(prompts)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != c.OK {
		t.Fatalf("%d prompts, want one per running band (%d): every job once", len(entries), c.OK)
	}
	bodies := make([]string, 0, len(entries))
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(prompts, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(body))
	}
	coversFile := func(scopeEntries []string, file string) bool {
		return slices.ContainsFunc(scopeEntries, func(e string) bool {
			return e == file || strings.HasSuffix(e, "/") && strings.HasPrefix(file, e)
		})
	}
	var scopes [][]string
	for _, ev := range events {
		if ev.Kind != EvLog {
			continue
		}
		if _, list, ok := strings.Cut(ev.Text, "Split: sec-review part "); ok {
			_, list, _ = strings.Cut(list, ": ")
			scopes = append(scopes, strings.Split(list, ", "))
		}
	}
	if len(scopes) != c.OK {
		t.Fatalf("%d scopes logged, want one per running band (%d)", len(scopes), c.OK)
	}
	if len(scopes) < 2 {
		t.Errorf("%d scopes, want banded path in more than one band", len(scopes))
	}
	for _, s := range scopes {
		matched := 0
		for _, b := range bodies {
			own := true
			for _, e := range s {
				if e != "" && !strings.Contains(b, "`"+e+"`") {
					own = false
				}
			}
			if own {
				matched++
			}
		}
		if matched != 1 {
			t.Errorf("scope %v in %d prompts, want exactly one", s, matched)
		}
	}
	for f := range strings.SplitSeq(strings.TrimRight(oneThread, "\n"), "\n") {
		if f == "" {
			continue
		}
		hits := 0
		for _, s := range scopes {
			if coversFile(s, f) {
				hits++
			}
		}
		want := 1
		if !strings.HasSuffix(f, ".go") {
			want = 0
		}
		if hits != want {
			t.Errorf("%s in %d bands, want %d: scopes %v", f, hits, want, scopes)
		}
	}
}

// splitShards with a band count past the listing: the dealing width is
// capped by the unit count, so the result still names n shards (the tail
// empty, read by splitScope as an empty part) without zeroing a load
// slice of n entries. Every file still lands in exactly one shard.
func TestSplitShardsHugeBandCountStillCoversEveryFileOnce(t *testing.T) {
	files := []string{"a/x.go", "a/y.go", "b/z.go", "main.go"}
	for _, n := range []int{100, 100000} {
		shards, _ := splitShards(files, n)
		if len(shards) != n {
			t.Fatalf("n=%d: %d shards, want %d (the tail stays empty, not dropped)", n, len(shards), n)
		}
		for _, f := range files {
			hits := 0
			for _, s := range shards {
				if slices.Contains(s, f) || slices.ContainsFunc(s, func(e string) bool { return strings.HasSuffix(e, "/") && strings.HasPrefix(f, e) }) {
					hits++
				}
			}
			if hits != 1 {
				t.Fatalf("n=%d: %s in %d shards, want exactly one", n, f, hits)
			}
		}
		nonEmpty := 0
		for _, s := range shards {
			if len(s) > 0 {
				nonEmpty++
			}
		}
		if nonEmpty == 0 || nonEmpty > len(files) {
			t.Fatalf("n=%d: %d non-empty shards over %d files, want 1..%d", n, nonEmpty, len(files), len(files))
		}
	}
	if shards, _ := splitShards(nil, 5); len(shards) != 5 {
		t.Fatalf("empty listing: %d shards, want 5 empty", len(shards))
	}
}
