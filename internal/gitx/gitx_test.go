// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

func TestBranchSlug(t *testing.T) {
	cases := map[string]string{
		"sec-review": "sec-review",
		"A B/c.d":    "A-B-c-d",
		"--xx--":     "xx",
		"***":        "review", // an all-mangled name must still be a valid ref
		"":           "review",
		// A review the reviewed repository names in its own script keeps that
		// script. Erased, "日本語-review" and "тест-review" both slugged to
		// "review" and took the same lane branch, the same worktree
		// directory, and the same merge scratch directory, so one review's
		// work was checked out under another review's name. These are the
		// names that collided; they must stay apart.
		"unicodeéé":   "unicodeéé",
		"日本語-review":  "日本語-review",
		"тест-review": "тест-review",
		"مراجعة":      "مراجعة",
		// Punctuation git refuses is still replaced, in a name that is
		// otherwise non-ASCII, or the name would be mangled differently from
		// the ASCII case for no reason.
		"日本語. review": "日本語--review",
		// The same name composed and decomposed is one review, so it is one
		// ref: a macOS filesystem hands out the second spelling.
		"café-review": "café-review",
	}
	for in, want := range cases {
		if got := BranchSlug(in); got != want {
			t.Errorf("BranchSlug(%q) = %q, want %q", in, got, want)
		}
	}
	if a, b := BranchSlug("日本語-review"), BranchSlug("한국어-review"); a == b {
		t.Errorf("two non-Latin review names collided on ref fragment %q", a)
	}
}

func countOf(r *Repo, path string) int {
	n, _ := r.countLines(path, nil)
	return n
}

func TestCountLines(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	cases := map[string]struct {
		body string
		want int
	}{
		"trailing newline":  {"one\ntwo\n", 2},
		"partial last line": {"one\ntwo", 2},
		"empty":             {"", 0},
		"single line":       {"only", 1},
		"binary is refused": {"text\x00more\n", 0},
	}
	for name, c := range cases {
		r := &Repo{Dir: dir}
		path := write(strings.NewReplacer(" ", "_").Replace(name)+".txt", c.body)
		if got := countOf(r, path); got != c.want {
			t.Errorf("%s: countLines = %d, want %d", name, got, c.want)
		}
		// And again from the cache: the same file must count the same.
		if got := countOf(r, path); got != c.want {
			t.Errorf("%s: cached read = %d, want %d", name, got, c.want)
		}
	}

	t.Run("symlink is not followed", func(t *testing.T) {
		target := filepath.Join(dir, "target.txt")
		if err := os.WriteFile(target, []byte("one\ntwo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("cannot plant a symlink at %s: %v", link, err)
		}
		if got := countOf(&Repo{Dir: dir}, link); got != 1 {
			t.Errorf("a symlink counted %d lines, want the 1 git stores for it", got)
		}
	})
}

// newRepo makes a git repository with one commit and opens a handle on it.
func newRepo(t *testing.T) *Repo {
	t.Helper()
	if !Available() {
		t.Skip("git is required for gitx tests")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	// Repo-local identity, not -c on the first commit: tests commit again
	// later, and those commits must not fall back to the machine's global
	// identity, or fail where there is none.
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "test")
	run("commit", "-qm", "init")

	r := Open(dir)
	if !r.HasBaseline() {
		t.Fatal("a committed repo should have a baseline")
	}
	return r
}

func TestSampleCountsUntrackedAndSkipsOwnArtifacts(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	newFile := filepath.Join(r.Dir, "new.go")
	if err := os.WriteFile(newFile, []byte("a\nb\nc\nd\ne\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, ok := r.Sample(ctx, nil)
	if !ok || st.Ins != 5 || st.Del != 0 {
		t.Fatalf("untracked lines should count as insertions, got %+v ok=%v", st, ok)
	}

	real, err := filepath.EvalSymlinks(newFile)
	if err != nil {
		t.Fatal(err)
	}
	// No Invalidate: the debounce would still be inside its window, so this
	// asserts that a sample taken under a different own-artifact set is
	// measured rather than answered from the cache the first call filled.
	st, ok = r.Sample(ctx, map[string]bool{real: true})
	if !ok || st.Ins != 0 {
		t.Fatalf("the runner's own artifacts must not count, got %+v ok=%v", st, ok)
	}
	// And the other direction: the set that does not own the file gets its
	// five lines back, still inside the debounce window.
	st, ok = r.Sample(ctx, nil)
	if !ok || st.Ins != 5 {
		t.Fatalf("a caller with a different artifact set must be remeasured, got %+v ok=%v", st, ok)
	}
	// The same set twice is the case the debounce exists for: the second call
	// is served from the cache, so the value is the first one's.
	st, ok = r.Sample(ctx, nil)
	if !ok || st.Ins != 5 {
		t.Fatalf("the cached sample must serve a caller holding the same set, got %+v ok=%v", st, ok)
	}
}

// TestConcurrentSampleMatchesSequentialSample pins the fork-join in Sample:
// its two git queries run on two goroutines under one WaitGroup while the
// caller holds the repo lock. Sequential samples on this fixed tree are the
// reference; every concurrent result must equal one of them byte for byte,
// so a dropped or doubled query, or a race that hands one caller another
// caller's set, fails instead of passing as a plausible count. Invalidate
// before each batch forces the measured path: the debounce would otherwise
// serve the cached value and the goroutines would never run.
func TestConcurrentSampleMatchesSequentialSample(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	for name, body := range map[string]string{
		"a.go": "a\nb\nc\n",
		"b.go": "x\ny\n",
		"c.go": "one\ntwo\nthree\nfour\nfive\n",
	} {
		if err := os.WriteFile(filepath.Join(r.Dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, ok := r.Sample(ctx, nil)
	if !ok || want.Ins != 10 || want.Del != 0 {
		t.Fatalf("sequential sample = %+v ok=%v, want 10 insertions", want, ok)
	}

	const callers = 8
	for batch := range 3 {
		r.Invalidate()
		results := make(chan Stats, callers)
		var wg sync.WaitGroup
		for range callers {
			wg.Go(func() {
				st, ok := r.Sample(ctx, nil)
				if !ok {
					results <- Stats{Ins: -1, Del: -1}
					return
				}
				results <- st
			})
		}
		wg.Wait()
		close(results)
		sum := 0
		for st := range results {
			sum++
			if st != want {
				t.Errorf("batch %d concurrent sample = %+v, want the sequential %+v", batch, st, want)
			}
		}
		if sum != callers {
			t.Fatalf("batch %d collected %d samples, want %d", batch, sum, callers)
		}
	}
}

func TestSampleNegativeElapsedBypassesCache(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	st, ok := r.Sample(ctx, nil)
	if !ok {
		t.Fatal("sample failed")
	}
	if st.Ins != 0 {
		t.Fatalf("sample of an empty tree = %+v, want no insertions", st)
	}
	r.mu.Lock()
	r.lastAt = time.Now().Add(time.Hour) // clock stepped backwards into the past
	r.mu.Unlock()

	newFile := filepath.Join(r.Dir, "fresh.go")
	if err := os.WriteFile(newFile, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st2, ok2 := r.Sample(ctx, nil)
	if !ok2 || st2.Ins != 1 {
		t.Fatalf("negative elapsed should bypass cache and remeasure the one new file, got %+v", st2)
	}
}

// TestSampleCacheIsolatesArtifactSetMutation pins the copy. The run shares one
// own-artifact map with every directory's runner and adds each directory's lock
// file to it, so a sample cached under the map as it stood must not be
// answered from a set that has since grown.
func TestSampleCacheIsolatesArtifactSetMutation(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	stamp := time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)
	now := stamp
	r.Now = func() time.Time { return now }

	lock := filepath.Join(r.Dir, ".gauntlet.lock")
	if err := os.WriteFile(lock, []byte("run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	own := map[string]bool{}
	if st, ok := r.Sample(ctx, own); !ok || st.Ins != 1 {
		t.Fatalf("the lock file counts while nothing owns it, got %+v ok=%v", st, ok)
	}
	// The run claims the lock file after the sample was cached.
	own[lock] = true
	now = stamp.Add(minSampleInterval)
	st, ok := r.Sample(ctx, own)
	if !ok || st.Ins != 0 {
		t.Fatalf("a set that grew past the cached one must be remeasured, got %+v ok=%v", st, ok)
	}
}

// TestSampleDebounceUsesInjectedClock pins the seam: a run whose clock is
// frozen keeps serving the cached sample, and moving that clock past the
// debounce interval is what lets a fresh walk through. With wall time here
// instead, the interval is whatever the machine felt like and a replayed run
// attributes lines to whichever review crossed it.
func TestSampleDebounceUsesInjectedClock(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	now := stamp
	r.Now = func() time.Time { return now }

	st, ok := r.Sample(ctx, nil)
	if !ok {
		t.Fatal("sample failed")
	}
	newFile := filepath.Join(r.Dir, "later.go")
	if err := os.WriteFile(newFile, []byte("x\ny\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if st2, _ := r.Sample(ctx, nil); st2 != st {
		t.Fatalf("a frozen clock must hold the cached sample, got %+v want %+v", st2, st)
	}
	if err := os.Remove(newFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newFile, []byte("x\ny\nz\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now = stamp.Add(minSampleInterval)
	if st3, _ := r.Sample(ctx, nil); st3.Ins <= st.Ins {
		t.Fatalf("past the interval the sample must measure fresh, got %+v want > %+v", st3, st)
	}
}

func TestSampleNeedsABaseline(t *testing.T) {
	if !Available() {
		t.Skip("git is required for gitx tests")
	}
	r := Open(t.TempDir()) // not a repository
	if r.HasBaseline() {
		t.Fatal("an unversioned directory has no baseline")
	}
	if _, ok := r.Sample(context.Background(), nil); ok {
		t.Fatal("sampling without a baseline must report unavailable")
	}
}

// A failed baseline probe is a fact about a moment, not about the tree: git
// missing from PATH when the handle is first asked must not pin the handle to
// "not measurable" for the rest of the run.
func TestBaselineProbeRetriesAfterFailure(t *testing.T) {
	if !Available() {
		t.Skip("git is required for gitx tests")
	}
	r := newRepo(t)

	// Same repository, a handle whose first probe cannot run: the memo has
	// to survive the failure without having spent its one attempt. A PATH
	// holding one empty directory resolves no git; the empty PATH does not,
	// because AbsPATH substitutes a default for it.
	later := Open(r.Dir)
	realPath := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	if later.HasBaseline() {
		t.Fatal("a PATH with no git in it cannot produce a baseline")
	}
	t.Setenv("PATH", realPath)
	if !later.HasBaseline() {
		t.Fatal("a handle whose first probe failed must retry, not report no baseline forever")
	}
	if later.baselineSHA() != r.baselineSHA() {
		t.Fatalf("retried baseline %q, want the committed %q", later.baselineSHA(), r.baselineSHA())
	}
}

// Sampling repeats every interval for the life of a loop, so an unchanged
// file must answer from the cache (same count) and an edited one must not
// (size and mtime no longer match, so the entry is recomputed).
func TestCountLinesCachedRecountsChangedFiles(t *testing.T) {
	r := Open(t.TempDir())
	p := filepath.Join(r.Dir, "notes.txt")
	if err := os.WriteFile(p, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := countOf(r, p); n != 2 {
		t.Fatalf("first count = %d, want 2", n)
	}
	if n := countOf(r, p); n != 2 {
		t.Fatalf("cached count = %d, want 2", n)
	}
	if err := os.WriteFile(p, []byte("a\nb\nc\nd\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := countOf(r, p); n != 4 {
		t.Fatalf("count after edit = %d, want 4 (stale cache entry?)", n)
	}
	if n := countOf(r, filepath.Join(r.Dir, "absent.txt")); n != 0 {
		t.Fatalf("missing file counted %d lines", n)
	}
}

// Filling past the cap used to wipe the table, so a later sample re-read
// every file that was already in the working set. New paths past the cap
// are left uncached; entries already there stay.
func TestCountLinesCachedKeepsWorkingSetAtCap(t *testing.T) {
	old := getLineCountCacheMax()
	setLineCountCacheMax(4)
	t.Cleanup(func() { setLineCountCacheMax(old) })

	r := Open(t.TempDir())
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(r.Dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	hot := write("hot.txt", "one\n")
	if n := countOf(r, hot); n != 1 {
		t.Fatalf("hot count = %d, want 1", n)
	}
	for i := range 8 {
		p := write(fmt.Sprintf("n%d.txt", i), "x\n")
		if n := countOf(r, p); n != 1 {
			t.Fatalf("%s count = %d, want 1", p, n)
		}
	}
	if _, ok := r.lineCounts[hot]; !ok {
		t.Fatal("a file counted before the cap was dropped from the table")
	}
	if n := len(r.lineCounts); n > getLineCountCacheMax() {
		t.Fatalf("cache grew to %d, cap is %d", n, getLineCountCacheMax())
	}

	// An already-cached file that changes still updates in place, even
	// when the table is full.
	if err := os.WriteFile(hot, []byte("one\ntwo\nthree\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := countOf(r, hot); n != 3 {
		t.Fatalf("count after edit at cap = %d, want 3", n)
	}
	if e, ok := r.lineCounts[hot]; !ok || e.lines != 3 {
		t.Fatalf("updated entry missing or stale: ok=%v %+v", ok, e)
	}
}

// A vanished file must free its slot: otherwise a long loop that creates
// then commits files fills the table with dead keys and every later
// untracked file is re-read on every sample.
func TestCountLinesCachedDropsVanishedFiles(t *testing.T) {
	r := Open(t.TempDir())
	p := filepath.Join(r.Dir, "notes.txt")
	if err := os.WriteFile(p, []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := countOf(r, p); n != 2 {
		t.Fatalf("first count = %d, want 2", n)
	}
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if n := countOf(r, p); n != 0 {
		t.Fatalf("removed file counted %d lines", n)
	}
	if _, ok := r.lineCounts[p]; ok {
		t.Fatal("a vanished file must not keep its cache slot")
	}
}

func TestSamplePrunesLineCountsSoNewFilesFit(t *testing.T) {
	old := getLineCountCacheMax()
	setLineCountCacheMax(2)
	t.Cleanup(func() { setLineCountCacheMax(old) })

	r := newRepo(t)
	ctx := context.Background()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(r.Dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	a, b := write("a.txt", "one\n"), write("b.txt", "two\n")
	if _, ok := r.Sample(ctx, nil); !ok {
		t.Fatal("sample should succeed")
	}
	if _, ok := r.lineCounts[a]; !ok {
		t.Fatal("a.txt should be cached")
	}
	if _, ok := r.lineCounts[b]; !ok {
		t.Fatal("b.txt should be cached")
	}

	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(b); err != nil {
		t.Fatal(err)
	}
	c, d := write("c.txt", "three\n"), write("d.txt", "four\n")
	r.Invalidate()
	if _, ok := r.Sample(ctx, nil); !ok {
		t.Fatal("sample after replace should succeed")
	}
	if _, ok := r.lineCounts[a]; ok {
		t.Fatal("removed a.txt must not occupy a slot")
	}
	if _, ok := r.lineCounts[b]; ok {
		t.Fatal("removed b.txt must not occupy a slot")
	}
	if _, ok := r.lineCounts[c]; !ok {
		t.Fatal("c.txt should be cached after prune")
	}
	if _, ok := r.lineCounts[d]; !ok {
		t.Fatal("d.txt should be cached after prune")
	}
	if n := len(r.lineCounts); n > getLineCountCacheMax() {
		t.Fatalf("cache grew to %d, cap is %d", n, getLineCountCacheMax())
	}
}

func TestDirtyPathsHonorsOwnArtifacts(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(r.Dir, "main.go"),
		[]byte("package main\n\nfunc main() { /* changed */ }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(r.Dir, ".gauntlet-lockfile-check")
	if err := os.WriteFile(artifact, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(artifact)
	if err != nil {
		t.Fatal(err)
	}

	dirty, err := r.DirtyPaths(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 2 {
		t.Fatalf("want both changes, got %v", dirty)
	}

	dirty, err = r.DirtyPaths(ctx, map[string]bool{real: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(dirty) != 1 || dirty[0] != "main.go" {
		t.Fatalf("own artifact should be excluded by real path, got %v", dirty)
	}
}

// A name can hold any byte but NUL and a slash, and the arrow git draws
// between the two names of a rename.
func TestDirtyPathsKeepsEveryByteOfAName(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "status.renames", "copies")
	put(t, "a file long enough for a rename to be recognized\n", r.Dir, "a -> b.txt")
	put(t, "a source is only looked for among the files that changed\n", r.Dir, "source")
	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "add")
	gitIn(t, r.Dir, "mv", "a -> b.txt", "c -> \"d\".txt")
	put(t, "a source is only looked for among the files that changed\n", r.Dir, "copy")
	put(t, "a source is only looked for among the files that changed\nmore\n", r.Dir, "source")
	gitIn(t, r.Dir, "add", "-A")
	if got := gitOut(t, r.Dir, "status", "--porcelain"); !strings.Contains(got, "C  source -> copy") {
		t.Fatalf("git reports no copy to parse: %q", got)
	}
	want := []string{"c -> \"d\".txt", "copy", "source"}
	for _, name := range []string{
		"e -> f", "caf\u00e9.md", "line\nbreak", "tab\there", "quo\"te", `back\slash`,
		" leading", "trailing ", "return\r", "-dash", "nbsp\u00a0",
	} {
		put(t, "x\n", r.Dir, name)
		want = append(want, name)
	}
	got, err := r.DirtyPaths(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("DirtyPaths = %q, want %q", got, want)
	}
}

func TestStatusReportsUntrackedFilesWhateverTheConfigSays(t *testing.T) {
	r := newRepo(t)
	gitIn(t, r.Dir, "config", "status.showUntrackedFiles", "no")
	put(t, "x\n", r.Dir, "new.go")
	ch, err := r.Status(context.Background(), nil)
	if err != nil || !slices.Equal(ch.Untracked, []string{"new.go"}) {
		t.Fatalf("Status = %+v, %v; want new.go untracked", ch, err)
	}
}

// A run started below the root of the working tree owns the files it writes
// there and the lock at the root, and git names every path from the root.
func TestSubdirectoryLaunchOwnsItsArtifacts(t *testing.T) {
	ctx := context.Background()
	top := newRepo(t).Dir
	gitIn(t, top, "config", "diff.relative", "true")
	dir := filepath.Join(top, "odd [ab]*?\\", "sub")
	// Git names an untracked directory instead of the files in it.
	put(t, "x\n", dir, "tracked.go")
	gitIn(t, dir, "add", "tracked.go")
	gitIn(t, dir, "commit", "-qm", "sub")
	put(t, "x\n", dir, "report.log")
	r := Open(dir)
	if err := r.ExcludeOwnArtifacts(ctx); err != nil {
		t.Fatal(err)
	}
	snap, err := r.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	put(t, "held\n", top, LockName)
	put(t, "x\n", dir, worktreeRoot, "lane", "file")
	own := map[string]bool{RealPath(filepath.Join(dir, "report.log")): true}
	if got, err := r.DirtyPaths(ctx, own); err != nil || len(got) > 0 {
		t.Fatalf("DirtyPaths = %q, %v; want none", got, err)
	}
	put(t, "x\n", dir, "work.go")
	if got, err := r.DirtyPaths(ctx, own); err != nil || !slices.Equal(got, []string{"odd [ab]*?\\/sub/work.go"}) {
		t.Fatalf("DirtyPaths = %q, %v; want work.go alone", got, err)
	}
	// What the review left elsewhere in the tree is its work too.
	outside := filepath.Join(top, "outside.go")
	put(t, "x\ny\n", outside)
	put(t, "package main\n\nfunc main() {}\n\n// more\n", top, "main.go")
	if st, ok := r.Sample(ctx, own); !ok || st.Ins != 5 {
		t.Fatalf("Sample = %+v, %v; want 5 insertions", st, ok)
	}
	if err := r.Restore(ctx, snap); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("Restore kept a file the attempt created outside the launch directory")
	}
	if _, err := os.Stat(filepath.Join(top, LockName)); err != nil {
		t.Fatalf("Restore deleted the run lock: %v", err)
	}
}

// An untracked symlink is one inserted line, not a sample nobody can take.
func TestSampleCountsAnUntrackedSymlink(t *testing.T) {
	r := newRepo(t)
	if err := os.Symlink("main.go", filepath.Join(r.Dir, "link.go")); err != nil {
		t.Fatal(err)
	}
	if st, ok := r.Sample(context.Background(), nil); !ok || st.Ins != 1 {
		t.Fatalf("Sample = %+v, %v; want 1 insertion", st, ok)
	}
}

// An entry that only looks present does not count as one: git reads one
// pattern per line and knows no trailing comment, so a commented-out entry, a
// longer pattern containing one, and one with a remark behind it are not the
// entry. Reading the file for substrings took both for it and
// wrote nothing, and no later run makes a different answer, so the scratch
// directory stayed untracked in the reviewed tree for good.
func TestExcludeOwnArtifactsAddsEntriesALookalikeDoesNotCover(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	exclude := filepath.Join(r.Dir, ".git", "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exclude,
		[]byte("# /.gauntlet/worktrees/\n/.gauntlet/worktrees-old/\n/.gauntlet/worktrees/ # mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := r.ExcludeOwnArtifacts(ctx); err != nil {
		t.Fatal(err)
	}

	body, err := os.ReadFile(exclude)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), "\n/"+worktreeRoot+"/\n"); n != 1 {
		t.Fatalf("the entry was written %d times:\n%s", n, body)
	}
	// And it took effect: the scratch root is ignored now.
	probe := worktreeRoot + "/probe"
	if ignored := r.CheckIgnore(ctx, []string{probe}); !ignored[probe] {
		t.Fatalf("%s is still untracked work in the reviewed tree", probe)
	}
}

// gauntlet's own scratch never belongs in a project's git status, and the
// exclusion is written once however often a run asks for it.
func TestExcludeOwnArtifactsIsIdempotent(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	r.ExcludeOwnArtifacts(ctx)
	r.ExcludeOwnArtifacts(ctx)

	body, err := os.ReadFile(filepath.Join(r.Dir, ".git", "info", "exclude"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"/" + worktreeRoot + "/", "/" + LockName} {
		if n := strings.Count(string(body), entry); n != 1 {
			t.Fatalf("%q written %d times:\n%s", entry, n, body)
		}
	}

	// And git agrees: a lock file in the tree is ignored, not untracked work.
	if err := os.WriteFile(filepath.Join(r.Dir, LockName), []byte("held\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ignored := r.CheckIgnore(ctx, []string{LockName}); !ignored[LockName] {
		t.Fatal("the run lock must be ignored by the repository it runs in")
	}
}

// Two writers reach the exclusion at once: --dirs builds a Repo per directory,
// two of those can be two checkouts of one repository sharing a single
// .git/info/exclude, and a second gauntlet on the same clone is a separate
// process. Deciding what is missing and appending it is one read-modify-write,
// so without a lock across it both writers read the file before either writes,
// both decide the same entries are missing, and the exclusion lands twice.
//
// Many writers against a freshly-removed exclude widen the read-to-append
// window enough that the collision is not left to scheduling luck, so this
// asserts the invariant rather than one lucky interleaving.
func TestExcludeOwnArtifactsWritesOnceUnderConcurrentWriters(t *testing.T) {
	r := newRepo(t)
	exclude := filepath.Join(r.Dir, ".git", "info", "exclude")

	const writers = 8
	for round := range 3 {
		if err := os.Remove(exclude); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make([]error, writers)
		start := make(chan struct{})
		for i := range writers {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				// A separate Repo object per writer, as --dirs builds one per
				// directory: nothing but the file on disk is shared.
				errs[i] = Open(r.Dir).ExcludeOwnArtifacts(context.Background())
			}(i)
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("round %d writer %d: %v", round, i, err)
			}
		}

		body, err := os.ReadFile(exclude)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		for _, entry := range []string{"/" + worktreeRoot + "/", "/" + LockName} {
			if n := strings.Count(string(body), entry); n != 1 {
				t.Fatalf("round %d: %q written %d times:\n%s", round, entry, n, body)
			}
		}
	}
}

// CheckIgnore must report exactly the paths git's exclude rules match. Exit 1
// (none ignored) is a normal answer, not an error, and outside a repository
// nothing counts as ignored.
func TestCheckIgnoreReportsOnlyIgnoredPaths(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	if err := os.WriteFile(filepath.Join(r.Dir, ".gitignore"),
		[]byte("ignored.md\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "kept.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := r.CheckIgnore(ctx, []string{"kept.md", "ignored.md", ".gitignore"})
	if !got["ignored.md"] {
		t.Fatalf("an excluded path was not reported: %v", got)
	}
	for _, keep := range []string{"kept.md", ".gitignore"} {
		if got[keep] {
			t.Fatalf("%s is not ignored but was reported: %v", keep, got)
		}
	}

	// Outside a repository the answer is "nothing is ignored", never a crash.
	outside := Open(t.TempDir())
	if out := outside.CheckIgnore(ctx, []string{"ignored.md"}); len(out) != 0 {
		t.Fatalf("a non-repo must ignore nothing, got %v", out)
	}
}

// A failing git command must carry git's own stderr diagnostic, not just an
// exit status: the cause is otherwise invisible to whoever reads the log.
func TestRunCarriesGitStderr(t *testing.T) {
	if !Available() {
		t.Skip("git is required for gitx tests")
	}
	r := Open(t.TempDir()) // deliberately not a repository
	_, err := r.run(context.Background(), 10*time.Second, "rev-parse", "HEAD")
	if err == nil {
		t.Fatal("rev-parse HEAD outside a repository must fail")
	}
	if !strings.Contains(err.Error(), "not a git repository") {
		t.Fatalf("error should quote git's stderr, got: %v", err)
	}
}

// installHook writes a pre-commit hook and returns its directory. The hook is
// armed through a trailing -c because safeConfig pins core.hooksPath to
// /dev/null first, and the last -c wins. The child pid lands in a file so the
// test can verify (and clean up) what the hook left behind.
func installHook(t *testing.T, r *Repo, body string) string {
	t.Helper()
	hooks := filepath.Join(r.Dir, "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" + body
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return hooks
}

// hookChildPID waits for the hook to record its background child.
func hookChildPID(t *testing.T, r *Repo) int {
	t.Helper()
	pidfile := filepath.Join(r.Dir, "hooks", "child.pid")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		b, err := os.ReadFile(pidfile)
		if err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the hook never recorded its child")
	return 0
}

// processAlive probes one pid with a zero signal: nil or EPERM means something
// is still there, ESRCH means it is gone. kill(pid, 0) works on every POSIX
// target this project ships for; a /proc walk would make this probe answer
// "gone" unconditionally on macOS, where the assertion below could never fire.
// The killed group's parents died in the same sweep, so a dead pid is reaped
// by init rather than lingering as an unreapable zombie holding the probe
// green.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// The deadline kill must take down the whole process group, not just the git
// pid: a helper git spawns that outlives it must be reaped too, or every
// timed-out call leaks an orphan still holding the output pipes. This is the
// same rule runProc and runIndexer enforce on their own children.
//
// The kill is triggered by canceling the caller's context rather than by a
// short fixed timeout, for the same reason the indexer's twin test waits on
// its fixture: runIn derives its deadline context from the caller's, so both
// paths fire the identical group-kill Cancel, but a timeout short enough to
// keep the test quick also loses a race the test is not about. On macOS the
// first exec of a freshly written hook script pays a one-time security check,
// and under a loaded suite a one-second deadline landed before the hook had
// backgrounded anything: no grandchild, no pid file, and a failure that
// reads as the hook never running.
func TestRunDeadlineKillsTheProcessGroup(t *testing.T) {
	r := newRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// The production grace is 10s, longer than the bound below, so a grandchild
	// that kept the pipes would fail this test while WaitDelay was still
	// doing its job. Shrink it, as TestRunBoundedWhenGrandchildHoldsOutput
	// does. The bound stays well above the shortened grace.
	oldGrace := getWaitGrace()
	setWaitGrace(200 * time.Millisecond)
	defer func() { setWaitGrace(oldGrace) }()

	// The hook blocks on its background sleeper, so git is alive when the
	// cancel fires and the group kill has something to reach.
	hooks := installHook(t, r,
		"sleep 60 &\necho $! > \"$GAUNTLET_HOOK_PIDFILE\"\nwait\n")
	t.Setenv("GAUNTLET_HOOK_PIDFILE", filepath.Join(hooks, "child.pid"))

	done := make(chan error, 1)
	go func() {
		_, err := r.run(ctx, time.Minute,
			"-c", "core.hooksPath="+hooks,
			"commit", "--allow-empty", "-m", "hooked")
		done <- err
	}()

	// Only once the grandchild exists is there anything for the kill to miss.
	pid := hookChildPID(t, r)
	canceled := time.Now()
	cancel()

	select {
	case err := <-done:
		// From the cancel, the run must come back promptly: a grandchild
		// holding the output pipes is bounded by WaitDelay, not by its own
		// sleep. This is what the old start-to-finish bound really checked.
		// The ceiling tracks the shrunk grace, not a fixed wall budget: a
		// loaded CI machine can stretch a fixed 5s past the bound on an
		// unchanged build, while a grace grown to the ceiling would pass
		// a regression here and be caught only by the production pin in
		// exec.go's default. The group-kill itself is counted below by
		// the grandchild's death, which no scheduler stretch can fake.
		if elapsed := time.Since(canceled); elapsed > 25*getWaitGrace() {
			t.Fatalf("the kill took %s to land on the whole group (grace %s)", elapsed, getWaitGrace())
		}
		if err == nil {
			t.Fatal("a killed commit must report failure")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the canceled commit never returned")
	}
	deadline := time.Now().Add(10 * time.Second)
	for processAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if processAlive(pid) {
		t.Errorf("grandchild %d survived the group kill", pid)
	}
	syscall.Kill(pid, syscall.SIGKILL) // belt and braces; nothing outlives the test
}

// Go reports a working directory that is gone as the program being gone.
func TestGitInADirectoryThatIsGoneSaysSo(t *testing.T) {
	r := newRepo(t)
	if err := os.RemoveAll(r.Dir); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Tip(t.Context(), "HEAD"); err == nil || !strings.HasSuffix(err.Error(), "the directory "+r.Dir+" is gone") {
		t.Errorf("Tip = %v, want the directory named", err)
	}
}

// A lock that a killed git leaves in the checkout has the user's next command
// refuse.
func TestACanceledGitTakesItsLockAway(t *testing.T) {
	r := newRepo(t)
	in, hold, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	defer hold.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	lock := filepath.Join(r.Dir, ".git", "index.lock")
	go func() {
		defer cancel()
		for start := time.Now(); gone(lock) && time.Since(start) < 30*time.Second; {
			time.Sleep(time.Millisecond)
		}
	}()
	// It takes the lock, and then waits for names.
	if _, err := r.runIn(ctx, in, time.Minute, "update-index", "--stdin"); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want a cancel", err)
	}
	if !gone(lock) {
		t.Error("index.lock is still there")
	}
}

// A grandchild that outlived a successful git call would hold the inherited
// output pipes open, and Run waits for EOF on them: without WaitDelay one
// lingering child parks this call, and with it the caller's mutexes, long
// past any bound. ErrWaitDelay is the bounded answer.
func TestRunBoundedWhenGrandchildHoldsOutput(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	// This hook exits successfully while its background sleeper lives on,
	// holding stdout and stderr for far longer than the grace period.
	hooks := installHook(t, r,
		"sleep 30 &\necho $! > \"$GAUNTLET_HOOK_PIDFILE\"\nexit 0\n")
	t.Setenv("GAUNTLET_HOOK_PIDFILE", filepath.Join(hooks, "child.pid"))

	oldGrace := getWaitGrace()
	setWaitGrace(200 * time.Millisecond)
	defer func() { setWaitGrace(oldGrace) }()

	start := time.Now()
	_, err := r.run(ctx, 30*time.Second,
		"-c", "core.hooksPath="+hooks,
		"commit", "--allow-empty", "-m", "hooked")
	// The ceiling tracks the shrunk grace: the hook exits at once, so the
	// only wait left is the grace itself. A fixed wall budget (8s) fails
	// an unchanged build on a loaded machine and would pass a grace
	// grown toward it; ErrWaitDelay below is the counting signal that
	// the pipe bound, not the sleeper, ended the run.
	if elapsed := time.Since(start); elapsed > 40*getWaitGrace() {
		t.Fatalf("run took %s (grace %s); a grandchild holding the pipes must not set the bound", elapsed, getWaitGrace())
	}
	if !errors.Is(err, exec.ErrWaitDelay) {
		t.Fatalf("want exec.ErrWaitDelay, got %v", err)
	}
	pid := hookChildPID(t, r)
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })
}

// A checkout that failed before git cut its branch left none to report.
func TestAddWorktreeNamesNoBranchItDidNotCut(t *testing.T) {
	r := newRepo(t)
	_, err := r.AddWorktree(context.Background(), "a-review", "t1", strings.Repeat("ab", 20))
	if err == nil || strings.Contains(err.Error(), "left a branch") {
		t.Fatalf("AddWorktree of an unknown commit = %v, want git's own reason alone", err)
	}
}

// AddWorktree must converge when a rerun hits its own leftovers: a hot reload
// continues the same run id while loop numbering restarts, so tags recur. A
// branch still at base is provably empty and may be rebuilt; a branch holding
// commits (what a kept conflict looks like) must stop the run, not be destroyed.
func TestAddWorktreeConvergesOnLeftoverBranch(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	wt, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.AddWorktree(ctx, "sec-review", "run-l1-00", base)
	if err != nil {
		t.Fatalf("a second identical add must succeed: %v", err)
	}
	if again.Branch != wt.Branch || again.Dir != wt.Dir {
		t.Fatalf("rerun should rebuild the same worktree: %+v vs %+v", again, wt)
	}
	if err := again.Remove(ctx); err != nil {
		t.Fatal(err)
	}

	tree := gitOut(t, r.Dir, "rev-parse", "HEAD^{tree}")
	commit := gitOut(t, r.Dir, "commit-tree", tree, "-p", base, "-m", "conflicted work")
	kept := "gauntlet/run-l2-00/sec-review"
	gitIn(t, r.Dir, "branch", kept, commit)

	if _, err := r.AddWorktree(ctx, "sec-review", "run-l2-00", base); err == nil {
		t.Fatal("an add over a branch with real work must fail")
	} else if !strings.Contains(err.Error(), "already exists at") {
		t.Fatalf("leftover-work error = %v, want it to name both tips", err)
	}
	if got := gitOut(t, r.Dir, "rev-parse", kept); got != commit {
		t.Fatalf("the kept branch was modified: %s != %s", got, commit)
	}
}

func TestAdoptStackWorktreeFollowsSymlinkedRepo(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	link := filepath.Join(parent, "repo")
	if err := os.Symlink(r.Dir, link); err != nil {
		t.Fatal(err)
	}
	linked := Open(link)
	branch := StackLoopProvisionalBranch(base, 1, 0, "sec-review")
	if _, err := linked.AddStackWorktree(ctx, branch, "run", base); err != nil {
		t.Fatal(err)
	}
	got, err := linked.AdoptStackWorktree(ctx, "run")
	if err != nil {
		t.Fatalf("adopting through the symlink: %v", err)
	}
	if got == nil {
		t.Fatal("symlink checkout was not adopted")
	}
}

// Git on macOS prints and records the composed spelling of a path whose
// directory has the decomposed one. This git does it anywhere.
func TestGitMayComposeTheAccentsOfAPath(t *testing.T) {
	ctx := t.Context()
	r := Open(filepath.Join(t.TempDir(), "cafe\u0301"))
	shIn(t, filepath.Dir(r.Dir), "git init -q -b main '"+r.Dir+"'; cd '"+r.Dir+
		"'; git config user.name t; git config user.email t@example.invalid; echo x > x; git add x; git commit -qm x")
	base := gitOut(t, r.Dir, "rev-parse", "HEAD")
	if _, err := r.AddStackWorktree(ctx, StackLoopProvisionalBranch(base, 1, 0, "sec-review"), "run", base); err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fakeGit(t, `case " $* " in *" list "*) "`+git+`" "$@" | sed "$(printf 's/e\314\201/\303\251/g')"; exit ;; esac`)
	if w, err := r.AdoptStackWorktree(ctx, "run"); w == nil || err != nil {
		t.Errorf("AdoptStackWorktree = %v, %v", w, err)
	}

	log := filepath.Join(r.Dir, "run.log")
	if own, _ := newOwnArtifactChecker(map[string]bool{log: true}).isOwn(norm.NFC.String(log)); !own {
		t.Error("a file of the run is taken for the user's")
	}
}

func TestAddStackWorktreeConvergesOnLeftoverBranch(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	branch := StackLoopProvisionalBranch(base, 1, 0, "sec-review")
	wt, err := r.AddStackWorktree(ctx, branch, "run", base)
	if err != nil {
		t.Fatal(err)
	}
	again, err := r.AddStackWorktree(ctx, branch, "run", base)
	if err != nil {
		t.Fatalf("a second identical add must succeed: %v", err)
	}
	if again.Branch != wt.Branch || again.Dir != wt.Dir {
		t.Fatalf("rerun should rebuild the same stack worktree: %+v vs %+v", again, wt)
	}
	if err := again.Remove(ctx); err != nil {
		t.Fatal(err)
	}

	tree := gitOut(t, r.Dir, "rev-parse", "HEAD^{tree}")
	commit := gitOut(t, r.Dir, "commit-tree", tree, "-p", base, "-m", "unpublished work")
	gitIn(t, r.Dir, "branch", "-f", branch, commit)

	if _, err := r.AddStackWorktree(ctx, branch, "run", base); err == nil {
		t.Fatal("an add over a branch with real work must fail")
	} else if !strings.Contains(err.Error(), "already exists at") {
		t.Fatalf("leftover-work error = %v, want the same wording AddWorktree uses", err)
	}
	if got := gitOut(t, r.Dir, "rev-parse", branch); got != commit {
		t.Fatalf("the kept branch was modified: %s != %s", got, commit)
	}
}

// Reviews add and remove their checkouts at the same time, and git validates
// every registered worktree while doing either: without serialization one
// removal reads another's half-deleted metadata and fails, stranding a branch
// in the reviewed repo.
func TestConcurrentWorktreesDoNotCollide(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	const n = 6
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			wt, err := r.AddWorktree(ctx, fmt.Sprintf("review-%d", i), "run", base)
			if err != nil {
				errs <- err
				return
			}
			errs <- wt.Remove(ctx)
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent worktree lifecycle: %v", err)
		}
	}

	out, err := exec.Command("git", "-C", r.Dir, "branch", "--list", "gauntlet/*").Output()
	if err != nil {
		t.Fatal(err)
	}
	// Remove leaves branches alone by design; what matters is that each one
	// exists exactly once and no checkout survives.
	if list, err := exec.Command("git", "-C", r.Dir, "worktree", "list").Output(); err != nil {
		t.Fatal(err)
	} else if strings.Count(string(list), "\n") != 1 {
		t.Errorf("checkouts survived:\n%s", list)
	}

	branches := strings.Fields(string(out))
	if len(branches) != n {
		t.Fatalf("branches count = %d, want %d: %q", len(branches), n, string(out))
	}
	for i := range n {
		wantBranch := fmt.Sprintf("gauntlet/run/review-%d", i)
		if !slices.Contains(branches, wantBranch) {
			t.Errorf("missing branch %s in:\n%s", wantBranch, string(out))
		}
	}
}

// The tree scan asks git what belongs to the project, so an unfiltered listing
// must be exactly that: tracked files plus untracked ones git does not ignore.
func TestListFilesMatchingFollowsWhatTheRepoIgnores(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	write := func(name, body string) {
		t.Helper()
		full := filepath.Join(r.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gitignore", "build/\n")
	write("build/artifact.o", "x")
	write("untracked.py", "x")

	files, err := r.ListFilesMatching(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f] = true
	}
	if !got["main.go"] || !got["untracked.py"] {
		t.Fatalf("ListFilesMatching missed the project's own files: %v", files)
	}
	if got["build/artifact.o"] {
		t.Fatalf("ListFilesMatching returned an ignored build artifact: %v", files)
	}
}

// A glob with no slash is matched against the basename, so "*-review.md"
// finds nested prompts without listing the rest of the tree.
func TestListFilesMatchingRestrictsToGlob(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	write := func(name, body string) {
		t.Helper()
		full := filepath.Join(r.Dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("top-review.md", "x")
	write("sub/nested-review.md", "x")
	write("other.go", "x")

	files, err := r.ListFilesMatching(ctx, "*-review.md")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, f := range files {
		got[f] = true
	}
	if !got["top-review.md"] || !got["sub/nested-review.md"] {
		t.Fatalf("glob missed a prompt: %v", files)
	}
	if got["other.go"] || got["main.go"] {
		t.Fatalf("glob leaked a non-matching path: %v", files)
	}
}

func TestListFilesAtMostStopsAfterN(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	for _, name := range []string{"a.go", "b.go", "c.go"} {
		if err := os.WriteFile(filepath.Join(r.Dir, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := r.ListFilesAtMost(ctx, 2, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("want 2 paths, got %d: %v", len(files), files)
	}
	for _, limit := range []int{0, 2} {
		files, err = r.ListFilesAtMost(ctx, limit, func(path string) bool { return path == "a.go" })
		if err != nil || len(files) < 2 || files[0] != "b.go" || files[1] != "c.go" {
			t.Errorf("limit %d without a.go = %q, %v, want b.go and c.go first", limit, files, err)
		}
	}
}

func TestListFilesNamesAConflictedFileOnce(t *testing.T) {
	r := landingRepo(t)
	_ = exec.Command("git", "-C", r.Dir, "merge", "-q", "clash").Run()
	for _, limit := range []int{0, 10} {
		files, err := r.ListFilesAtMost(t.Context(), limit, nil)
		if want := []string{"main.go", "ours.txt"}; err != nil || !slices.Equal(files, want) {
			t.Errorf("limit %d: files = %q, %v, want %q", limit, files, err, want)
		}
	}
}

func TestSplitNULAtMostDropsEmptyAndCaps(t *testing.T) {
	got := splitNULAtMost([]byte("a\x00\x00b\x00c"), 2, nil)
	if !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %q", got)
	}
	if got := splitNULAtMost(nil, 3, nil); len(got) != 0 {
		t.Fatalf("empty input: %q", got)
	}
	if got := splitNULAtMost([]byte("only"), 5, nil); !slices.Equal(got, []string{"only"}) {
		t.Fatalf("unterminated record: %q", got)
	}
}

// FuzzSplitNUL ensures that git -z NUL-delimited record parsing (splitNUL and
// splitNULAtMost) is memory-safe, never panics on arbitrary byte slices or
// limit bounds, never returns empty strings or paths containing NULs, and
// guarantees that splitNULAtMost returns the exact prefix of splitNUL.
func FuzzSplitNUL(f *testing.F) {
	seeds := []struct {
		data []byte
		n    int
	}{
		{[]byte(""), 0},
		{[]byte(""), 5},
		{[]byte("\x00"), 1},
		{[]byte("\x00\x00"), 2},
		{[]byte("file1.go\x00file2.go\x00"), 2},
		{[]byte("file1.go\x00file2.go\x00"), 1},
		{[]byte("a\x00\x00b\x00c"), 2},
		{[]byte("only"), 5},
		{[]byte(" leading and trailing \x00 middle \x00"), 10},
		{[]byte("\x00leading\x00trailing"), 2},
		{[]byte("a\x00b\x00c\x00d\x00e"), -1},
		{[]byte("a\x00b\x00c\x00d\x00e"), 0},
		{[]byte("a\x00b\x00c\x00d\x00e"), 3},
		{[]byte("a\x00b\x00c\x00d\x00e"), 100},
	}
	for _, s := range seeds {
		f.Add(s.data, s.n)
	}

	f.Fuzz(func(t *testing.T, data []byte, n int) {
		all := splitNUL(data)
		for _, p := range all {
			if p == "" {
				t.Fatalf("splitNUL returned an empty path: %q", all)
			}
			if strings.ContainsRune(p, 0) {
				t.Fatalf("splitNUL path %q contains NUL", p)
			}
		}

		capped := splitNULAtMost(data, n, nil)
		if n <= 0 {
			if capped != nil {
				t.Fatalf("splitNULAtMost with n=%d returned non-nil %q", n, capped)
			}
			return
		}

		if len(capped) > n {
			t.Fatalf("splitNULAtMost returned %d items, exceeding cap %d", len(capped), n)
		}
		for _, p := range capped {
			if p == "" {
				t.Fatalf("splitNULAtMost returned an empty path: %q", capped)
			}
			if strings.ContainsRune(p, 0) {
				t.Fatalf("splitNULAtMost path %q contains NUL", p)
			}
		}

		expectedCount := min(n, len(all))
		if len(capped) != expectedCount {
			t.Fatalf("splitNULAtMost count mismatch: got %d, want %d (all=%d, n=%d)",
				len(capped), expectedCount, len(all), n)
		}
		if !slices.Equal(capped, all[:expectedCount]) {
			t.Fatalf("splitNULAtMost differs from splitNUL prefix: got %q, want %q",
				capped, all[:expectedCount])
		}
	})
}

// git's -z output is raw bytes on purpose, and a file name may legitimately
// begin or end with a space. Trimming the records would hand every caller a
// name that no longer matches the file: a stacked PR body naming a path the
// commit did not touch, and a tree listing whose signals key on the wrong
// name.
func TestNULOutputKeepsSpacesInNames(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	const spaced = " leading and trailing "
	if err := os.WriteFile(filepath.Join(r.Dir, spaced), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	files, err := r.ListFilesMatching(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, spaced) {
		t.Fatalf("ListFiles renamed the file: %q", files)
	}

	gitIn(t, r.Dir, "add", "-A")
	gitIn(t, r.Dir, "commit", "-qm", "add a file with spaces around its name")

	changed, err := r.ChangedFiles(ctx, r.Dir, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(changed, spaced) {
		t.Fatalf("ChangedFiles renamed the file: %q", changed)
	}
	if since, err := r.ChangedSince(ctx, time.Now().Add(-90*24*time.Hour)); err != nil {
		t.Fatal(err)
	} else if !slices.Contains(since, spaced) {
		t.Fatalf("ChangedSince renamed the file: %q", since)
	}
}

func TestDiffStat(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()

	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(r.Dir, "sample.txt")
	if err := os.WriteFile(path, []byte("line1\nline2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "sample.txt")
	gitIn(t, r.Dir, "commit", "-qm", "add sample.txt")

	ins, del, ok := r.DiffStat(ctx, r.Dir, base, "HEAD")
	if !ok || ins != 2 || del != 0 {
		t.Fatalf("DiffStat = +%d/-%d ok=%v, want +2/-0 ok=true", ins, del, ok)
	}

	// Modify line 2 and add line 3: 2 additions, 1 deletion
	if err := os.WriteFile(path, []byte("line1\nchanged\nline3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, r.Dir, "add", "sample.txt")
	gitIn(t, r.Dir, "commit", "-qm", "modify sample.txt")

	ins, del, ok = r.DiffStat(ctx, r.Dir, "HEAD~1", "HEAD")
	if !ok || ins != 2 || del != 1 {
		t.Fatalf("DiffStat = +%d/-%d ok=%v, want +2/-1 ok=true", ins, del, ok)
	}

	// Non-existent ref should return ok=false
	ins, del, ok = r.DiffStat(ctx, r.Dir, "nonexistent-ref", "HEAD")
	if ok || ins != 0 || del != 0 {
		t.Fatalf("DiffStat on invalid ref = +%d/-%d ok=%v, want ok=false", ins, del, ok)
	}
}

func TestChangedSinceNamesRecentWork(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	changed, err := r.ChangedSince(ctx, time.Now().Add(-90*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(changed, "main.go") {
		t.Fatalf("the only commit's file is missing from %v", changed)
	}
	// A window wide enough to cover the whole history still reports it, so a
	// caller reading "no churn" knows it means no commits, not a parse slip.
	old, err := r.ChangedSince(ctx, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(old) == 0 {
		t.Fatal("a window covering the whole history reported no files")
	}
}

// TestChangedSinceRespectsTheInjectedClock pins what the absolute cutoff is
// for: a run that replays under a frozen clock must read the same churn it
// read the first time. With a relative window git resolves "90 days ago"
// against its own wall clock, so the same seed on a later day reads a
// different window over the same tree.
func TestChangedSinceRespectsTheInjectedClock(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	commit := commitTime(t, r)

	// A cutoff before the commit is inside the window, so the commit's file
	// is named; a cutoff after it is outside, so nothing is. Both answers come
	// from the instant passed in, not from when the test happens to run.
	inside, err := r.ChangedSince(ctx, commit.Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(inside, "main.go") {
		t.Fatalf("a cutoff before the only commit missed it: %v", inside)
	}
	outside, err := r.ChangedSince(ctx, commit.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(outside) != 0 {
		t.Fatalf("a cutoff after the only commit reported %v", outside)
	}
}

// commitTime is the committer date of HEAD, which is what --since compares
// against.
// A fractional cutoff keeps the documented boundary: git timestamps
// carry whole seconds and git truncates a fractional --since to the
// second, so without the ceiling in ChangedSince a cutoff half a second
// after the only commit still matched it (the formatted since named the
// commit's own second). Half a second before it matches, half after
// does not.
func TestChangedSinceFractionalCutoff(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	commit := commitTime(t, r)

	inside, err := r.ChangedSince(ctx, commit.Add(-500*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(inside, "main.go") {
		t.Fatalf("a cutoff half a second before the commit missed it: %v", inside)
	}
	outside, err := r.ChangedSince(ctx, commit.Add(500*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if len(outside) != 0 {
		t.Fatalf("a cutoff half a second after the commit reported %v", outside)
	}
}

func commitTime(t *testing.T, r *Repo) time.Time {
	t.Helper()
	out, err := r.run(context.Background(), gitQuick, "log", "-1", "--format=%cI")
	if err != nil {
		t.Fatal(err)
	}
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("unparseable commit date %q: %v", out, err)
	}
	return at
}

func TestExecGitCapsOutput(t *testing.T) {
	r := newRepo(t)
	old := getGitOutputMax()
	setGitOutputMax(1)
	t.Cleanup(func() { setGitOutputMax(old) })
	_, err := r.run(context.Background(), gitQuick, "rev-parse", "HEAD")
	if err == nil {
		t.Fatal("git output over the cap succeeded")
	}
	if !strings.Contains(err.Error(), "exceeded") {
		t.Fatalf("got %v, want an exceeded-size error", err)
	}
}

func TestCurrentBranchDistinguishesDetachedFromFailure(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	name, err := r.CurrentBranch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if name != "main" {
		t.Fatalf("CurrentBranch = %q, want main", name)
	}

	cmd := exec.Command("git", "checkout", "--quiet", "--detach", "HEAD")
	cmd.Dir = r.Dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("detach: %v: %s", err, out)
	}
	name, err = r.CurrentBranch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if name != "" {
		t.Fatalf("detached HEAD reported as %q", name)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.CurrentBranch(canceled); err == nil {
		t.Fatal("CurrentBranch on a canceled context must fail, not look detached")
	}
}

func TestRemoteURLPreservesGitFailures(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	if _, err := r.RemoteURL(ctx, "origin"); err == nil {
		t.Fatal("a missing remote must fail")
	} else if !strings.Contains(err.Error(), "no Git remote origin") {
		t.Fatalf("missing remote: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.RemoteURL(canceled, "origin"); err == nil {
		t.Fatal("RemoteURL on a canceled context must fail")
	} else if strings.Contains(err.Error(), "no Git remote origin") {
		t.Fatalf("a git failure was reported as a missing remote: %v", err)
	}
}

func TestRemotePushURLDoesNotFallBackOnGitFailure(t *testing.T) {
	r := newRepo(t)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.RemotePushURL(canceled, "origin")
	if err == nil {
		t.Fatal("RemotePushURL on a canceled context must fail, not fall back")
	}
	if !strings.Contains(err.Error(), "push URL") {
		t.Fatalf("fell back to the fetch URL instead of reporting the push-url failure: %v", err)
	}
}

func TestStackBranchNaming(t *testing.T) {
	// The prefix is what recovery recomputes before the review runs, so it
	// must depend on nothing a run learns later; the provisional name extends
	// it with the base tip so unrelated stacks cannot collide; the final name
	// extends it with a topic cut from the commit subject.
	prefix := StackLoopPrefix(1, 2, "sec-bolide")
	if prefix != "review/03-sec-bolide" {
		t.Fatalf("prefix = %q", prefix)
	}
	prov := StackLoopProvisionalBranch("a3f2c19deadbeef", 1, 2, "sec-bolide")
	if prov != "review/03-sec-bolide-wip-a3f2c1" {
		t.Fatalf("provisional = %q", prov)
	}
	final := StackLoopFinalBranch(1, 2, "sec-bolide", "fix(input)!: validate the request body")
	if final != "review/03-sec-bolide-validate-the-request-body" {
		t.Fatalf("final = %q", final)
	}
	if !strings.HasPrefix(prov, prefix+"-") || !strings.HasPrefix(final, prefix+"-") {
		t.Fatalf("published names must extend the recovery prefix: %q %q", prov, final)
	}

	// Later stacked passes insert the loop number so they cannot recover as
	// an earlier pass's layer; pass 1 stays on the historical form.
	if got := StackLoopPrefix(2, 0, "sec-bolide"); got != "review/02-01-sec-bolide" {
		t.Fatalf("loop-2 prefix = %q", got)
	}
	provLoop2 := StackLoopProvisionalBranch("a3f2c19deadbeef", 2, 0, "sec-bolide")
	if provLoop2 != "review/02-01-sec-bolide-wip-a3f2c1" {
		t.Fatalf("loop-2 provisional = %q", provLoop2)
	}
	finalLoop2 := StackLoopFinalBranch(2, 0, "sec-bolide", "fix(input)!: validate the request body")
	if finalLoop2 != "review/02-01-sec-bolide-validate-the-request-body" {
		t.Fatalf("loop-2 final = %q", finalLoop2)
	}

	// A subject with no usable topic leaves the layer on its provisional name.
	if got := StackLoopFinalBranch(1, 0, "sec-review", "☃ ☃ ☃"); got != "" {
		t.Fatalf("unusable subject produced %q", got)
	}

	// Whatever the subject holds, the name must satisfy check-ref-format:
	// hostile subjects become refs, and an invalid one would stop the stack.
	r := newRepo(t)
	ctx := context.Background()
	for _, subject := range []string{
		"fix: a..b //c ~^:? *[\\ @{ .lock",
		"feat(scope): -- leading -and-trailing- ",
		"chore: " + strings.Repeat("wordy-", 40),
		"not a conventional subject at all: with a colon later",
	} {
		name := StackLoopFinalBranch(1, 0, "sec-review", subject)
		if name == "" {
			continue
		}
		if err := r.ValidateBranchName(ctx, name); err != nil {
			t.Fatalf("subject %q made invalid ref %q: %v", subject, name, err)
		}
	}

	// The topic budget cuts at a word boundary, never mid-word or on a dash.
	long := TopicSlug("chore: alpha bravo charlie delta echo foxtrot golf hotel india")
	if strings.HasSuffix(long, "-") || len(long) > 40 {
		t.Fatalf("topic slug %q breaches its budget or ends on a dash", long)
	}
	if TopicSlug("fix: guard the nil map write") != "guard-the-nil-map-write" {
		t.Fatalf("topic slug = %q", TopicSlug("fix: guard the nil map write"))
	}
}

// FuzzTopicSlug drives commit-subject distillation and branch-slug generation
// with arbitrary untrusted strings. The output forms git branch refs and worktree
// directories, so it must never panic, must satisfy length bounds, must produce
// valid ref characters, and must never generate leading/trailing hyphens or
// consecutive hyphens.
func FuzzTopicSlug(f *testing.F) {
	seeds := []string{
		"fix: guard the nil map write",
		"feat(scope)!: breaking change description",
		"chore: alpha bravo charlie delta echo foxtrot golf hotel india",
		"fix: a..b //c ~^:? *[\\ @{ .lock",
		"chore: " + strings.Repeat("wordy-", 20),
		"not a conventional subject at all: with a colon later",
		"feat: --leading and -trailing- ",
		"☃ ☃ ☃",
		"",
		"-",
		"--",
		"a",
		"123",
		"fix: 123-456",
		"refactor(core): update /path/to/file",
		"\x00\x1f\t\n",
		// A subject in the reviewed repository's own script, and one in a
		// conventional-commit head that is itself non-Latin. Both were
		// reduced to an empty topic by the ASCII-only class, so a stacked
		// layer never shed its provisional "-wip-" name.
		"fix: 検索の速度を上げます",
		"修正: 検索処理を追加",
		"исправить: ускорить поиск",
		"إصلاح: تسريع البحث",
		"café: résumé parsing",
		"fix: café naïve", // NFD, as a macOS filesystem hands it out
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, subject string) {
		topic := TopicSlug(subject)
		if again := TopicSlug(subject); again != topic {
			t.Fatalf("TopicSlug(%q) is not deterministic: %q vs %q", subject, topic, again)
		}
		if len(topic) > topicSlugMax {
			t.Fatalf("TopicSlug(%q) exceeded topicSlugMax (%d): len=%d %q", subject, topicSlugMax, len(topic), topic)
		}
		if strings.HasPrefix(topic, "-") || strings.HasSuffix(topic, "-") {
			t.Fatalf("TopicSlug(%q) has leading or trailing hyphen: %q", subject, topic)
		}
		if strings.Contains(topic, "--") {
			t.Fatalf("TopicSlug(%q) has consecutive hyphens: %q", subject, topic)
		}
		for _, r := range topic {
			// A letter or a digit in any script, or a hyphen. Not [a-z0-9]:
			// a subject the repository writes in Japanese or Russian is not
			// prose the tool refuses to name a branch after.
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-') {
				t.Fatalf("TopicSlug(%q) contains invalid character %q: %q", subject, r, topic)
			}
		}
		if topic != "" {
			if second := TopicSlug(topic); second != topic {
				t.Fatalf("TopicSlug is not idempotent on %q: got %q, then %q", subject, topic, second)
			}
			branch := StackLoopFinalBranch(1, 0, "sec-review", subject)
			if branch == "" {
				t.Fatalf("non-empty topic %q produced empty StackLoopFinalBranch for %q", topic, subject)
			}
			if strings.Contains(branch, "..") || strings.Contains(branch, "@{") ||
				strings.Contains(branch, "//") || strings.HasSuffix(branch, "/") ||
				strings.HasSuffix(branch, ".lock") || strings.HasSuffix(branch, ".") {
				t.Fatalf("StackLoopFinalBranch(1, %q) produced invalid ref name %q", subject, branch)
			}
		}

		bSlug := BranchSlug(subject)
		if again := BranchSlug(subject); again != bSlug {
			t.Fatalf("BranchSlug(%q) is not deterministic: %q vs %q", subject, bSlug, again)
		}
		if bSlug == "" {
			t.Fatalf("BranchSlug(%q) returned empty string", subject)
		}
		if strings.HasPrefix(bSlug, "-") || strings.HasSuffix(bSlug, "-") {
			t.Fatalf("BranchSlug(%q) has leading or trailing hyphen: %q", subject, bSlug)
		}
		for _, r := range bSlug {
			if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_') {
				t.Fatalf("BranchSlug(%q) contains invalid character %q: %q", subject, r, bSlug)
			}
		}
	})
}

func TestBranchesExcludeGauntletNamespaces(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	gitIn(t, r.Dir, "branch", "feature/keep-me")
	gitIn(t, r.Dir, "branch", "gauntlet/run-l1-00/sec-review")
	gitIn(t, r.Dir, "branch", "review/01-sec-review-some-topic")
	names, err := r.Branches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(names, "feature/keep-me") {
		t.Fatalf("user branch missing from %v", names)
	}
	for _, name := range names {
		if strings.HasPrefix(name, "gauntlet/") || strings.HasPrefix(name, "review/") {
			t.Fatalf("gauntlet-owned branch %s offered as a merge target", name)
		}
	}
}

// A refname is a byte string: check-ref-format forbids only ASCII space and
// control characters, so a no-break space is legal inside one. Trimming it as
// Unicode whitespace renames the ref, and every reader below is an identity
// comparison, so the fix is to trim the line terminator git wrote and nothing
// else.
func TestBranchNamesKeepNonASCIISpaces(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	// The names differ only by the trailing space rune, so a trim that
	// treats it as whitespace collapses them onto one branch.
	const spaced = "release "
	const inner = "café notes"
	gitIn(t, r.Dir, "branch", spaced)
	gitIn(t, r.Dir, "branch", inner)

	names, err := r.Branches(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{spaced, inner} {
		if !slices.Contains(names, want) {
			t.Fatalf("branch %q missing from %q", want, names)
		}
	}
	for _, want := range []string{spaced, inner} {
		if trimmed := strings.TrimSpace(want); trimmed != want && slices.Contains(names, trimmed) {
			t.Fatalf("refname %q was read as its trimmed form %q", want, trimmed)
		}
	}

	local, err := r.LocalBranchesWithPrefix(ctx, spaced)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(local, spaced) {
		t.Fatalf("prefix listing dropped the spaced branch: %q", local)
	}
}

// ls-remote separates the object id from the ref with a tab, and a ref may
// hold a space that strings.Fields would split on, taking a published layer
// out of a recovery pass that could then not find it.
func TestRemoteBranchPrefixKeepsNonASCIISpaces(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	const name = "review/01-sec-review- wip"
	gitIn(t, r.Dir, "branch", name)

	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "--bare", "-q", remote).CombinedOutput(); err != nil {
		t.Fatalf("init bare remote: %v: %s", err, out)
	}
	gitIn(t, r.Dir, "remote", "add", "origin", remote)
	gitIn(t, r.Dir, "push", "-q", "origin", name)

	tips, err := r.RemoteBranchesWithPrefix(ctx, "origin", "review/01-sec-review")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tips[name]; !ok {
		t.Fatalf("published layer %q missing from %q", name, tips)
	}
}

// A sweep that trims a refname collapses the names it listed onto one, so git
// is handed the same ref twice and the branch it did list is left behind.
func TestDeleteMergedBranchesMatchingKeepsNonASCIISpaces(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	gitIn(t, r.Dir, "branch", "gauntlet/run-lane-0 ")
	gitIn(t, r.Dir, "branch", "gauntlet/run-lane-0")

	if n, err := r.DeleteMergedBranchesMatching(ctx, "gauntlet/run-lane-0*"); err != nil || n != 2 {
		t.Fatalf("deleted %d branches, %v; want 2", n, err)
	}
	branches := gitOut(t, r.Dir, "branch", "--list", "--format=%(refname:short)")
	if strings.Contains(branches, "gauntlet/") {
		t.Fatalf("a branch the pattern listed survived the sweep:\n%s", branches)
	}
}

func TestBranchListingByPrefixAndRename(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	base, err := r.Tip(ctx, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	// The prefix must not match a longer review stem that merely starts the
	// same way: 01-sec-review and 01-sec-review-extra are different reviews.
	gitIn(t, r.Dir, "branch", "review/01-sec-review-wip-abc123")
	gitIn(t, r.Dir, "branch", "review/01-sec-review")
	gitIn(t, r.Dir, "branch", "review/01-sec-reviewer-topic")
	names, err := r.LocalBranchesWithPrefix(ctx, "review/01-sec-review")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"review/01-sec-review", "review/01-sec-review-wip-abc123"}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("local prefix listing = %v, want %v", names, want)
	}

	remote := t.TempDir()
	if out, err := exec.Command("git", "init", "--bare", "-q", remote).CombinedOutput(); err != nil {
		t.Fatalf("init bare remote: %v: %s", err, out)
	}
	gitIn(t, r.Dir, "remote", "add", "origin", remote)
	gitIn(t, r.Dir, "push", "-q", "origin",
		"review/01-sec-review-wip-abc123", "review/01-sec-reviewer-topic")
	tips, err := r.RemoteBranchesWithPrefix(ctx, "origin", "review/01-sec-review")
	if err != nil {
		t.Fatal(err)
	}
	if len(tips) != 1 || tips["review/01-sec-review-wip-abc123"] != base {
		t.Fatalf("remote prefix listing = %v", tips)
	}

	if err := r.RenameBranch(ctx, "review/01-sec-review-wip-abc123", "review/01-sec-review-final"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Tip(ctx, "refs/heads/review/01-sec-review-final"); err != nil {
		t.Fatalf("renamed branch missing: %v", err)
	}
	// Renaming to the same name is a no-op.
	if err := r.RenameBranch(ctx, "review/01-sec-review-final", "review/01-sec-review-final"); err != nil {
		t.Fatalf("renaming to the same name must succeed: %v", err)
	}
	// -m refuses to overwrite: a same-named branch holding work survives.
	if err := r.RenameBranch(ctx, "review/01-sec-review-final", "review/01-sec-reviewer-topic"); err == nil {
		t.Fatal("rename over an existing branch must fail")
	}
	// A repeat of a rename that already landed converges: from is gone, to is
	// there, and that is the state the first call produced.
	if err := r.RenameBranch(ctx, "review/01-sec-review-wip-abc123", "review/01-sec-review-final"); err != nil {
		t.Fatalf("a second rename of the same pair must succeed: %v", err)
	}
	tip, err := r.Tip(ctx, "refs/heads/review/01-sec-review-final")
	if err != nil || tip != base {
		t.Fatalf("repeat rename moved the branch: tip %q, err %v", tip, err)
	}
	// A rename whose target does not exist either way has not happened.
	if err := r.RenameBranch(ctx, "review/01-sec-review-wip-abc123", "review/01-sec-review-missing"); err == nil {
		t.Fatal("renaming a branch that does not exist must fail")
	}
}

func TestRealPath(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real_file.txt")
	if err := os.WriteFile(target, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Temp dirs on macOS live under /var, a symlink to /private/var.
	// RealPath resolves existing symlinks, so compare the canonical path.
	canonical, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := RealPath(target); got != canonical {
		t.Fatalf("RealPath(%q) = %q, want %q", target, got, canonical)
	}

	link := filepath.Join(dir, "link_to_file")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("cannot plant a symlink at %s: %v", link, err)
	}
	if got := RealPath(link); got != canonical {
		t.Fatalf("RealPath(symlink %q) = %q, want %q", link, got, canonical)
	}

	// Non-existent path returns absolute path
	missing := filepath.Join(dir, "missing.txt")
	if got := RealPath(missing); got != missing {
		t.Fatalf("RealPath(missing %q) = %q, want %q", missing, got, missing)
	}
}

// TestParseCountAndAddLinesSaturatingBoundaries pins the two counts in
// stats.go the shortstat tests reach only through a whole line: parseCount
// at its plausible bound, where the reference test cannot help because its
// oracle calls parseCount itself, and addLinesSaturating, which Sample
// folds over every untracked file. A bound off by one admits a figure the
// journal would then record, a plain sum wraps negative, and a negative
// addend that folded rather than no-opping would subtract lines that were
// never deleted.
func TestParseCountAndAddLinesSaturatingBoundaries(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
	}{
		{"", 0},
		{"0", 0},
		{"00012", 12},
		{strconv.FormatUint(maxPlausibleCount, 10), int(maxPlausibleCount)},
		{strconv.FormatUint(maxPlausibleCount-1, 10), int(maxPlausibleCount) - 1},
		{strconv.FormatUint(maxPlausibleCount+1, 10), 0},
		{"18446744073709551615", 0}, // MaxUint64: past the bound, refused on the way up
		{"18446744073709551616", 0}, // past MaxUint64: the digit loop refuses without wrapping
		{"99999999999999999999999999", 0},
		{"12x", 0},
		{"x12", 0},
	} {
		if got := parseCount([]byte(tc.in)); got != tc.want {
			t.Errorf("parseCount(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct {
		a, b, want int
	}{
		{0, 0, 0},
		{5, 3, 8},
		{5, -1, 5},
		{5, 0, 5},
		{-5, 3, 3},
		{maxIntForTest(), 1, maxIntForTest()},
		{maxIntForTest() - 3, 3, maxIntForTest()},
		{maxIntForTest() - 3, 4, maxIntForTest()},
	} {
		if got := addLinesSaturating(tc.a, tc.b); got != tc.want {
			t.Errorf("addLinesSaturating(%d, %d) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func maxIntForTest() int { return int(^uint(0) >> 1) }

func TestParseShortstatRefusesAnImpossibleCount(t *testing.T) {
	cases := []struct {
		name    string
		out     string
		wantIns int
		wantDel int
	}{
		{name: "empty", out: ""},
		{name: "no files changed", out: " 0 files changed"},
		{name: "ordinary", out: " 3 files changed, 12 insertions(+), 4 deletions(-)", wantIns: 12, wantDel: 4},
		{name: "singular", out: " 1 file changed, 1 insertion(+), 1 deletion(-)", wantIns: 1, wantDel: 1},
		// Atoi hands back the clamped maximum beside its range error, and a
		// clamped maximum is added to the untracked files' counts before the
		// journal is written, so it has to be refused here instead.
		{name: "past the int range", out: " 1 file changed, 99999999999999999999 insertions(+), 2 deletions(-)", wantDel: 2},
		{name: "past the plausible range", out: " 1 file changed, 9999999999999 insertions(+), 2 deletions(-)", wantDel: 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := parseShortstat([]byte(tc.out))
			if st.Ins < 0 || st.Del < 0 {
				t.Fatalf("parseShortstat(%q) = %+v, want no negative count", tc.out, st)
			}
			if st.Ins != tc.wantIns || st.Del != tc.wantDel {
				t.Fatalf("parseShortstat(%q) = %+v, want %d insertions and %d deletions", tc.out, st, tc.wantIns, tc.wantDel)
			}
		})
	}

	if st := parseShortstat([]byte(" 3 files changed, 12 insertions(+), 4 deletions(-)")); st.Ins != 12 || st.Del != 4 {
		t.Fatalf("ordinary shortstat = %+v, want 12 insertions and 4 deletions", st)
	}
	if st := parseShortstat([]byte(" 1 file changed, 99999999999999999999 insertions(+), 2 deletions(-)")); st.Ins != 0 || st.Del != 2 {
		t.Fatalf("out-of-range shortstat = %+v, want 0 insertions and 2 deletions", st)
	}
}
