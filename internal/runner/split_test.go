// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// covers reports whether a file falls under one of a shard's entries.
func covers(entries []string, file string) bool {
	return slices.ContainsFunc(entries, func(e string) bool {
		return e == file || strings.HasSuffix(e, "/") && strings.HasPrefix(file, e)
	})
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
		shards := splitShards(files, n)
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
			if hits != 1 {
				t.Fatalf("n=%d: %s is in %d shards, want 1", n, f, hits)
			}
		}
		if again := splitShards(files, n); !slices.EqualFunc(shards, again, slices.Equal[[]string]) {
			t.Fatalf("n=%d: the split changed between calls", n)
		}
	}
}

// Fewer files than copies leaves a shard empty: the caller skips that copy
// rather than running it unscoped.
func TestSplitShardsWithFewerFilesThanCopies(t *testing.T) {
	empty := 0
	for _, s := range splitShards([]string{"a.go", "b.go"}, 3) {
		if len(s) == 0 {
			empty++
		}
	}
	if empty != 1 {
		t.Fatalf("want exactly one empty shard, got %d", empty)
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
	for _, f := range strings.Split(gitOut(t, repo, "ls-files"), "\n") {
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
