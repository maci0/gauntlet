// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
)

// covers reports whether a file falls under one of a shard's entries.
func covers(entries []string, file string) bool {
	return slices.ContainsFunc(entries, func(e string) bool {
		return e == file || strings.HasSuffix(e, "/") && strings.HasPrefix(file, e)
	})
}

// landedCut is the cut a pass's first copy leaves behind.
func landedCut(shards ...[]string) *splitCut {
	cut := &splitCut{done: make(chan struct{}), shards: shards}
	close(cut.done)
	return cut
}

// Every file lands in exactly one shard, no shard names more entries than a
// prompt's scope block carries, the split is the same on every call, and the
// copies share the work evenly.
func TestSplitShardsCoverEveryFileOnce(t *testing.T) {
	var files []string
	for _, top := range []string{"cmd", "internal", "docs"} {
		for sub := range 30 {
			for f := range 4 {
				files = append(files, fmt.Sprintf("%s/p%02d/f%d.go", top, sub, f))
			}
		}
	}
	files = append(files, "README.md", "go.mod")
	for _, n := range []int{2, 3, 7} {
		shards, _ := splitShards(files, n)
		if len(shards) != n {
			t.Fatalf("n=%d: %d shards", n, len(shards))
		}
		for k, s := range shards {
			if len(s) == 0 || len(s) > splitEntriesMax {
				t.Errorf("n=%d: shard %d has %d entries, want 1..%d", n, k, len(s), splitEntriesMax)
			}
			load := 0
			for _, f := range files {
				if covers(s, f) {
					load++
				}
			}
			if load*2*n > len(files)*3 {
				t.Errorf("n=%d: shard %d holds %d of %d files, over half again its share", n, k, load, len(files))
			}
		}
		for _, f := range files {
			hits := 0
			for _, s := range shards {
				if covers(s, f) {
					hits++
				}
			}
			// Source is in exactly one shard; non-code files are in none.
			want := 0
			if strings.HasSuffix(f, ".go") {
				want = 1
			}
			if hits != want {
				t.Fatalf("n=%d: %s is in %d shards", n, f, hits)
			}
		}
		if again, _ := splitShards(files, n); !slices.EqualFunc(shards, again, slices.Equal[[]string]) {
			t.Fatalf("n=%d: the split changed between calls", n)
		}
	}
}

// Fewer files than copies leaves a shard empty: the caller skips that copy
// rather than running it unscoped. A count past the units returns only the
// width past which splitScope reads a part as an empty scope, so a count
// any memory could not hold cannot panic the allocation.
func TestSplitShardsWithFewerFilesThanCopies(t *testing.T) {
	shards, _ := splitShards([]string{"a.go", "b.go"}, 3)
	empty := 0
	for _, s := range shards {
		if len(s) == 0 {
			empty++
		}
	}
	if got := 3 - len(shards) + empty; got != 1 {
		t.Fatalf("want exactly one empty part (materialized or past the width), got %d from %d shards", got, len(shards))
	}
	if shards, _ := splitShards([]string{"a.go", "b.go"}, math.MaxInt); len(shards) != 2 {
		t.Fatalf("huge count: %d shards, want the width 2", len(shards))
	}
}

// A split pass runs as that many copies at once; the logged parts cover every
// file exactly once and each copy's prompt carries its own part.
func TestSplitRunsDisjointScopedCopies(t *testing.T) {
	repo := testRepo(t)
	for _, d := range []string{"qalpha", "qbravo", "qcharlie"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
		for f := range 3 {
			if err := os.WriteFile(filepath.Join(repo, d, fmt.Sprintf("f%d.go", f)), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	set, _ := promptSet(t, "sec-review")
	prompts := t.TempDir()
	bin := fakeAgent(t, t.TempDir(), "claude", `for last; do :; done
printf '%s' "$last" > "`+prompts+`/$$"
echo done`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Jobs, cfg.Split = 3, map[string]int{"sec-review": 3}
	r, events := runRecorded(t, cfg)

	if c := r.Stats().Counts(); c.OK != 3 {
		t.Fatalf("counts %+v, want three copies passed", c)
	}
	entries, err := os.ReadDir(prompts)
	if err != nil || len(entries) != 3 {
		t.Fatalf("%d prompts captured (%v), want 3", len(entries), err)
	}
	var bodies []string
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(prompts, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		bodies = append(bodies, string(body))
	}
	var scopes [][]string
	for _, ev := range events {
		if _, list, ok := strings.Cut(ev.Text, "Split: sec-review part "); ok && ev.Kind == EvLog {
			_, list, _ = strings.Cut(list, ": ")
			scopes = append(scopes, strings.Split(list, ", "))
		}
	}
	if len(scopes) != 3 {
		t.Fatalf("%d split parts logged, want 3", len(scopes))
	}
	for f := range strings.SplitSeq(gitOut(t, repo, "ls-files"), "\n") {
		hits := 0
		for _, s := range scopes {
			if covers(s, f) {
				hits++
			}
		}
		if hits != 1 {
			t.Errorf("%s is in %d copies' scope, want 1: %v", f, hits, scopes)
		}
	}
	for _, s := range scopes {
		if !slices.ContainsFunc(bodies, func(b string) bool { return strings.Contains(b, "`"+s[0]+"`") }) {
			t.Errorf("no prompt carries the scope %v", s)
		}
	}
}

// --split without lanes has nothing to run the copies side by side in.
func TestSplitNeedsLanes(t *testing.T) {
	set, _ := promptSet(t, "sec-review")
	cfg := baseConfig(t, testRepo(t), set, []string{"sec-review"}, "claude")
	cfg.Split = map[string]int{"sec-review": 2}
	if _, err := New(t.Context(), cfg, NewBus()); err == nil {
		t.Fatal("--split with --jobs 1 accepted")
	}
}

// A tree shaped like a real project: a flat test directory too wide to split
// into named children, a deep source tree, and a root of config files. The
// deep tree is still split, every copy gets source to review, and no copy is
// handed only config files.
func TestSplitShardsSpreadSourceNotConfig(t *testing.T) {
	var files []string
	for i := range 300 {
		files = append(files, fmt.Sprintf("tests/test_%03d.py", i))
	}
	for d := range 12 {
		for f := range 25 {
			files = append(files, fmt.Sprintf("src/pkg/m%02d/f%02d.py", d, f))
		}
	}
	files = append(files, ".gitignore", "LICENSE", "README.md", "uv.lock", "pyproject.toml",
		".clang-format", "Makefile", "biome.json", "CHANGELOG.md", "NOTICE",
		"docs/guide.md", ".github/workflows/ci.yml")
	shards, _ := splitShards(files, 10)
	sourceIn := func(s []string) int {
		n := 0
		for _, f := range files {
			if strings.HasSuffix(f, ".py") && covers(s, f) {
				n++
			}
		}
		return n
	}
	for k, s := range shards {
		if len(s) > 0 && sourceIn(s) == 0 {
			t.Errorf("shard %d holds no source, only %v", k, s)
		}
	}
	if slices.ContainsFunc(shards, func(s []string) bool { return slices.Contains(s, "src/") }) {
		t.Errorf("src/ went to one copy whole: %v", shards)
	}
	for _, f := range files {
		hits := 0
		for _, s := range shards {
			if covers(s, f) {
				hits++
			}
		}
		if hits > 1 {
			t.Fatalf("%s is in %d shards", f, hits)
		}
	}
}

// A top level with more directories than the copies can name leaves the rest
// to no copy, and the run says how many files that is: a pass that skipped
// them in silence would read as a review of the whole tree.
func TestSplitReportsFilesNoCopyCovers(t *testing.T) {
	const dirs = 2*splitEntriesMax + 4 // main.go of testRepo is the fifth file over
	repo := testRepo(t)
	for d := range dirs {
		dir := filepath.Join(repo, fmt.Sprintf("d%02d", d))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	bus := NewBus()
	recorded := make(chan []Event, 1)
	go collect(bus.Subscribe(16), recorded)
	r := &Runner{bus: bus, st: &Stats{}}
	covered := 0
	for part := 1; part <= 2; part++ {
		scope, err := r.splitScope(t.Context(), &gitx.Worktree{Dir: repo},
			laneItem{review: "sec-review", loop: 1, part: part, parts: 2}, 1)
		if err != nil {
			t.Fatal(err)
		}
		covered += len(scope)
	}
	if covered != 2*splitEntriesMax {
		t.Fatalf("the copies cover %d directories, want %d", covered, 2*splitEntriesMax)
	}
	var lines []string
	bus.Close()
	for _, ev := range <-recorded {
		if strings.Contains(ev.Text, "to no copy") {
			if ev.Review != "sec-review" || ev.Loop != 1 || ev.Lane != 2 {
				t.Errorf("the line names review %q, loop %d, worker %d: %s", ev.Review, ev.Loop, ev.Lane, ev.Text)
			}
			lines = append(lines, ev.Text)
		}
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "leaves 5 files to no copy") {
		t.Fatalf("lines about uncovered files = %q, want one naming 5 files", lines)
	}
}
