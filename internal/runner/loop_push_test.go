// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/prompt"
)

// What --push does after a review merges: publish it, say so on the bus, and
// keep going when the push itself fails. The push is a step of its own with
// its own failure mode, and the line it publishes is the only record the
// operator has that the work left the machine, so all three halves are pinned
// here rather than left to the run smoke tests.

// A review that merges under --push reaches the remote and says so. A review
// that merges and never announces the push reads as unpublished work sitting
// in a branch, which is what an operator goes looking for by hand.
func TestMergedReviewPushesAndSaysSo(t *testing.T) {
	origin := t.TempDir()
	runGit(t, origin, "init", "-q", "-b", "main")
	runGit(t, origin, "config", "user.email", "test@example.invalid")
	runGit(t, origin, "config", "user.name", "test")
	runGit(t, origin, "config", "receive.denyCurrentBranch", "ignore")
	writeIn(t, origin, "main.go", "package main\n")
	runGit(t, origin, "add", "-A")
	runGit(t, origin, "commit", "-qm", "init")

	dir := t.TempDir()
	runGit(t, dir, "clone", origin, ".")
	runGit(t, dir, "config", "user.email", "test@example.invalid")
	runGit(t, dir, "config", "user.name", "test")

	repo := gitx.Open(dir)
	if err := repo.Push(t.Context()); err != nil {
		t.Fatalf("seeding the remote: %v", err)
	}
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "adding the guard"
cat > guard.go <<'EOF'
package main

func guard() {}
EOF
echo "RESULT: changed=1"`)
	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.Push, cfg.Jobs = true, 2

	r, events := runRecorded(t, cfg)
	assertMerged(t, events, gitx.LaneBranch("test-l1-lane0-00", "a-review"))
	if !sawLog(events, "Pushed a-review") {
		t.Fatalf("a merged review under --push did not report the push:\n%s", logText(events))
	}
	if r.Stats().CommitFails() != 0 {
		t.Fatalf("counts: %+v, want no failed step", r.Stats().Counts())
	}
	// The remote holds the work. The subject is the runner's, written from
	// the files the review touched rather than taken from the agent.
	if body := runGit(t, origin, "log", "-1", "--format=%B"); !strings.Contains(body, "guard.go") {
		t.Fatalf("the review merged but never reached the remote:\n%s", body)
	}
	if _, found, err := repo.RemoteBranchTip(t.Context(), "origin", "main"); err != nil || !found {
		t.Fatalf("the remote has no main after --push: %v", err)
	}
}

// A push that fails is counted and the run carries on: the work is already
// committed and merged, so refusing to publish it would leave the operator
// with a review they asked for sitting in a local branch. The line has to name
// the failure, because the next push (or the commit step) is what carries
// this commit, and an operator who read "Merged a-review" and nothing else
// has no reason to go looking for it.
func TestFailedPushAfterAMergeIsCountedAndReported(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
cat > guard.go <<'EOF'
package main

func guard() {}
EOF
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	// A repository with no remote at all: git push fails outright, which is
	// what a revoked credential, a deleted remote, or an offline machine
	// looks like from here.
	cfg.Push, cfg.Jobs = true, 2

	r, events := runRecorded(t, cfg)
	assertMerged(t, events, gitx.LaneBranch("test-l1-lane0-00", "a-review"))
	if !sawLog(events, "Push after a-review failed") {
		t.Fatalf("a push that failed after the merge was not reported:\n%s", logText(events))
	}
	if r.Stats().CommitFails() != 1 {
		t.Fatalf("counts: %+v, want the failed push counted", r.Stats().Counts())
	}
	// The review still counts as landed: it merged, and losing that would
	// report a success as a failure.
	if c := r.Stats().Counts(); c.OK != 1 {
		t.Fatalf("counts: %+v, want the merged review to count as ok", c)
	}
	// The work is still here, which is the whole point of not treating this
	// as fatal.
	if body := runGit(t, dir, "log", "-1", "--format=%s"); !strings.Contains(body, "guard.go") {
		t.Fatalf("a failed push lost the commit:\n%s", body)
	}
}

// --push off is the default and has to stay quiet: a run nobody asked to
// publish must not announce a push it never made, and must not fail one it
// never attempted. testRepo has no remote, so a push here would fail loudly.
func TestNoPushIsAttemptedWithoutTheFlag(t *testing.T) {
	dir := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
cat > guard.go <<'EOF'
package main

func guard() {}
EOF
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
	cfg.Jobs = 2
	r, events := runRecorded(t, cfg)

	assertMerged(t, events, gitx.LaneBranch("test-l1-lane0-00", "a-review"))
	if got := logText(events); strings.Contains(got, "Pushed ") || strings.Contains(got, "Push after ") {
		t.Fatalf("a run without --push reported a push:\n%s", got)
	}
	if r.Stats().CommitFails() != 0 {
		t.Fatalf("counts: %+v, want no failed step", r.Stats().Counts())
	}
}

// logText joins the run's log lines, for a failure that has to show what the
// run did say rather than only what it did not.
func logText(events []Event) string {
	var out []string
	for _, ev := range events {
		if ev.Kind == EvLog {
			out = append(out, ev.Text)
		}
	}
	return strings.Join(out, "\n")
}

func writeIn(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestJobsTargetSurvivesLaunchBranchSwitch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		target string
		push   bool
		stay   bool
		loops  int
	}{
		{name: "HEAD", target: "HEAD", push: true, loops: 2},
		{name: "main", target: "main", loops: 2},
		{name: "stay_on_main", target: "main", push: true, stay: true, loops: 2},
		{name: "switch_after_last_landing", target: "HEAD", push: true, loops: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			git := func(dir string, args ...string) string {
				t.Helper()
				return strings.TrimRight(runGit(t, dir, args...), "\r\n")
			}
			dir := testRepo(t)
			initial := git(dir, "rev-parse", "refs/heads/main")
			origin, upstream := t.TempDir(), t.TempDir()
			for _, remote := range []string{origin, upstream} {
				git(remote, "init", "--bare", "-q")
			}
			git(dir, "remote", "add", "origin", origin)
			git(dir, "remote", "add", "upstream", upstream)
			git(dir, "push", "-u", "upstream", "main:release")
			git(dir, "branch", "side")
			git(dir, "push", "-u", "origin", "side")
			git(dir, "tag", "main")
			if tc.target == "main" && !tc.stay {
				git(dir, "switch", "-c", "launch")
			}

			set, _ := promptSet(t, "a-review")
			bin := fakeAgent(t, t.TempDir(), "claude", `
if [ -f first.txt ]; then
    echo second > second.txt
else
    echo first > first.txt
fi
echo "RESULT: changed=1"`)
			cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
			cfg.Jobs, cfg.MaxLoops, cfg.JobsTarget, cfg.Push = 2, tc.loops, tc.target, tc.push
			before := git(dir, "branch", "--show-current")
			bus := NewBus()
			t.Cleanup(bus.Close)
			events := bus.Subscribe(256)
			var r *Runner
			var sideMu sync.Mutex
			var sideTip, sideStatus string
			// dirtyLaunch rewrites the launch tree's index and working
			// copy; callers hold sideMu, so concurrent lane probes and
			// the stay setup below cannot race the tree.
			dirtyLaunch := func() string {
				writeIn(t, dir, "operator.txt", "staged\n")
				git(dir, "add", "operator.txt")
				writeIn(t, dir, "operator.txt", "working copy\n")
				return git(dir, "status", "--porcelain")
			}
			if tc.stay {
				sideMu.Lock()
				sideStatus = dirtyLaunch()
				sideMu.Unlock()
			}
			cfg.OnProgress = func() {
				// OnProgress runs on lane goroutines (settle) and on the loop
				// closer (closeLoop under endMu), concurrently. Serialize the
				// whole probe so its read-check-switch-write of sideTip and
				// sideStatus is atomic, and so two lanes cannot both switch
				// the launch branch after the first landing.
				sideMu.Lock()
				defer sideMu.Unlock()
				if r.Loops() != 1 || sideTip != "" {
					return
				}
				if got := git(dir, "branch", "--show-current"); got != before {
					t.Errorf("launch branch after first merge = %q, want %q", got, before)
				}
				if got := git(dir, "rev-parse", "HEAD"); got != initial {
					t.Errorf("pinned merge moved launch HEAD to %s, want %s", got, initial)
				}
				if tc.push {
					parked := git(dir, "rev-parse", "refs/gauntlet/jobs-target/main")
					if got := git(upstream, "rev-parse", "refs/heads/release"); got != parked {
						t.Errorf("upstream after first landing = %q, want parked tip %q", got, parked)
					}
				}
				if got := git(dir, "ls-files", "first.txt"); got != "" {
					t.Errorf("first merge changed launch index: %q", got)
				}
				if _, err := os.Stat(filepath.Join(dir, "first.txt")); !os.IsNotExist(err) {
					t.Errorf("first merge touched launch files: %v", err)
				}
				if tc.stay {
					return
				}
				git(dir, "switch", "side")
				writeIn(t, dir, "operator.txt", "committed\n")
				git(dir, "add", "operator.txt")
				git(dir, "commit", "-qm", "operator change")
				sideTip = git(dir, "rev-parse", "HEAD")
				sideStatus = dirtyLaunch()
			}
			var err error
			r, err = New(t.Context(), cfg, bus)
			if err != nil {
				t.Fatal(err)
			}
			r.Run(t.Context())
			bus.Close()
			var recorded []Event
			for ev := range events {
				recorded = append(recorded, ev)
			}

			if r.Loops() != tc.loops || r.Stats().Counts().OK != tc.loops || r.Stats().CommitFails() != 0 {
				t.Fatalf("want %d successful reviews and loops:\n%s", tc.loops, logText(recorded))
			}
			if text := logText(recorded); strings.Contains(text, "Cannot ") {
				t.Errorf("the run reported a failure:\n%s", text)
			}
			landedRef, wantBranch, wantHead := "refs/heads/main", "side", sideTip
			if tc.stay {
				landedRef, wantBranch, wantHead = "refs/gauntlet/jobs-target/main", "main", initial
			} else if got := git(dir, "for-each-ref", "--format=%(refname)", "refs/gauntlet/jobs-target/main"); got != "" {
				t.Errorf("landing left a parked ref after attaching: %q", got)
			}
			if got := git(dir, "rev-list", "--count", initial+".."+landedRef); got != strconv.Itoa(tc.loops) {
				t.Fatalf("%s advanced by %s commits, want %d", landedRef, got, tc.loops)
			}
			for _, name := range []string{"first.txt", "second.txt"}[:tc.loops] {
				git(dir, "cat-file", "-e", landedRef+":"+name)
				if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
					t.Errorf("merge touched launch file %s: %v", name, err)
				}
			}
			if got := git(dir, "branch", "--show-current"); got != wantBranch {
				t.Errorf("launch branch = %q, want %q", got, wantBranch)
			}
			if got := git(dir, "rev-parse", "HEAD"); got != wantHead {
				t.Errorf("launch HEAD = %q, want %q", got, wantHead)
			}
			if got := git(dir, "status", "--porcelain"); got != sideStatus {
				t.Errorf("launch status = %q, want %q", got, sideStatus)
			}
			if got := git(dir, "show", ":operator.txt"); got != "staged" {
				t.Errorf("launch index content = %q", got)
			}
			if got, err := os.ReadFile(filepath.Join(dir, "operator.txt")); err != nil || string(got) != "working copy\n" {
				t.Errorf("launch working file = %q, %v", got, err)
			}
			wantRelease := initial
			if tc.push {
				wantRelease = git(dir, "rev-parse", landedRef)
			}
			if got := git(upstream, "rev-parse", "refs/heads/release"); got != wantRelease {
				t.Errorf("upstream release = %q, want %q", got, wantRelease)
			}
			if got := git(origin, "for-each-ref", "--format=%(objectname) %(refname)", "refs/heads"); got != initial+" refs/heads/side" {
				t.Errorf("origin refs changed: %q", got)
			}
		})
	}
}

// A remote that moved during a --jobs run rejected every push after a
// landing: the commit step's yolo recovery (rebase, strip, push again) only
// runs once the lanes drain, which overlapping loops can put off for the
// whole run. Under --yolo the push after a landing recovers the same way;
// without it the divergence is reported and the local history is untouched,
// as at the commit step.
func TestPushAfterALandingRecoversADivergentRemoteOnlyUnderYolo(t *testing.T) {
	for _, yolo := range []bool{true, false} {
		t.Run("yolo="+strconv.FormatBool(yolo), func(t *testing.T) {
			origin, dir := pushFixture(t)
			repo := gitx.Open(dir)
			if err := repo.Push(t.Context()); err != nil {
				t.Fatalf("seeding the remote: %v", err)
			}
			// Somebody lands a commit on the remote after the run cloned it.
			writeIn(t, origin, "upstream.go", "package upstream\n")
			runGit(t, origin, "add", "-A")
			runGit(t, origin, "commit", "-qm", "upstream moved")

			set, _ := promptSet(t, "a-review")
			bin := fakeAgent(t, t.TempDir(), "claude", `
cat > guard.go <<'EOF'
package main

func guard() {}
EOF
echo "RESULT: changed=1"`)
			cfg := baseConfig(t, dir, set, []string{"a-review"}, bin)
			cfg.Push, cfg.Jobs, cfg.Yolo = true, 2, yolo

			_, events := runRecorded(t, cfg)
			assertMerged(t, events, gitx.LaneBranch("test-l1-lane0-00", "a-review"))
			remoteLog := runGit(t, origin, "log", "--format=%s")
			if !yolo {
				if !sawLog(events, "Push after a-review failed") {
					t.Fatalf("a divergent push without --yolo was not reported:\n%s", logText(events))
				}
				if strings.Contains(runGit(t, dir, "log", "--format=%s"), "upstream moved") {
					t.Fatal("without --yolo the local branch was rebased onto the remote")
				}
				return
			}
			if !sawLog(events, "Pushed a-review") {
				t.Fatalf("a divergent push under --yolo did not recover:\n%s", logText(events))
			}
			if !strings.Contains(remoteLog, "upstream moved") || !strings.Contains(remoteLog, "guard.go") {
				t.Fatalf("the remote lacks the upstream commit or the review:\n%s", remoteLog)
			}
		})
	}
}

// First concurrent callers of one split pass must each get their own part of
// one shared cut: parts disjoint, covering every dealt file once, and byte
// equal to the single-threaded cut of the same listing.
func TestSplitScopeConcurrentFirstArriversShareOneCut(t *testing.T) {
	repo := testRepo(t)
	for _, d := range []string{"qalpha", "qbravo", "qcharlie", "qdelta"} {
		if err := os.MkdirAll(filepath.Join(repo, d), 0o755); err != nil {
			t.Fatal(err)
		}
		for f := range 5 {
			if err := os.WriteFile(filepath.Join(repo, d, fmt.Sprintf("f%d.go", f)), []byte("package x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	gitOut(t, repo, "add", "-A")
	gitOut(t, repo, "commit", "-qm", "tree")
	set, _ := promptSet(t, "sec-review")
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, "claude")
	cfg.Jobs = 4
	r, err := New(context.Background(), cfg, NewBus())
	if err != nil {
		t.Fatal(err)
	}
	wt := &gitx.Worktree{Dir: repo}
	const parts = 4
	for round := range 3 {
		r.splits = nil
		scopes := make([][]string, parts)
		errs := make([]error, parts)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for part := 1; part <= parts; part++ {
			wg.Go(func() {
				<-start
				q := laneItem{review: "sec-review", loop: 1, part: part, parts: parts}
				scopes[part-1], errs[part-1] = r.splitScope(context.Background(), wt, q, 0)
			})
		}
		close(start)
		wg.Wait()
		var listing []string
		for line := range strings.SplitSeq(gitOut(t, repo, "ls-files"), "\n") {
			if line != "" {
				listing = append(listing, line)
			}
		}
		want, _ := splitShards(listing, parts)
		for part := 1; part <= parts; part++ {
			if errs[part-1] != nil {
				t.Fatalf("round %d part %d: %v", round, part, errs[part-1])
			}
			got, w := scopes[part-1], want[part-1]
			if len(got) != len(w) {
				t.Fatalf("round %d part %d = %v, want %v", round, part, got, w)
			}
			for i := range w {
				if got[i] != w[i] {
					t.Errorf("round %d part %d = %v, want %v", round, part, got, w)
					break
				}
			}
		}
		for _, f := range listing {
			hits := 0
			for _, s := range scopes {
				if covers(s, f) {
					hits++
				}
			}
			if hits != 1 {
				t.Fatalf("round %d: %s in %d scopes, want 1: %v", round, f, hits, scopes)
			}
		}
	}
}

// Keyed draws and agent picks must be the same values when many lanes draw
// at once as when one goroutine draws sequentially: the seeded replay
// contract.
func TestConcurrentKeyedDrawsMatchSequential(t *testing.T) {
	reviews := []string{"aa-review", "ab-review", "ac-review", "ad-review"}
	agents := []agent.Spec{{Tool: "claude"}, {Tool: "codex"}, {Tool: "gemini"}}
	build := func() *Runner {
		t.Helper()
		r, err := New(context.Background(), seedConfig(t, reviews, agents, 99), NewBus())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	seq := build()
	wantPicks := make([]agent.Spec, len(reviews))
	wantDraws := make([]int, len(reviews))
	for i, name := range reviews {
		wantPicks[i] = seq.pickAgent(name, nil)
		wantDraws[i] = drawIndex(seq.seed, "agent\x00"+name, len(agents))
	}
	distinct := map[agent.Spec]bool{}
	for _, p := range wantPicks {
		distinct[p] = true
	}
	if len(distinct) < 2 {
		t.Fatal("premise broken: sequential picks never leave one agent")
	}
	const lanes = 8
	for round := range 4 {
		r := build()
		gotPicks := make([][]agent.Spec, lanes)
		gotDraws := make([][]int, lanes)
		for lane := range lanes {
			gotPicks[lane] = make([]agent.Spec, len(reviews))
			gotDraws[lane] = make([]int, len(reviews))
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for lane := range lanes {
			wg.Go(func() {
				<-start
				for i, name := range reviews {
					gotPicks[lane][i] = r.pickAgent(name, nil)
					gotDraws[lane][i] = drawIndex(r.seed, "agent\x00"+name, len(agents))
				}
			})
		}
		close(start)
		wg.Wait()
		for lane := range lanes {
			for i := range reviews {
				if gotPicks[lane][i] != wantPicks[i] {
					t.Errorf("round %d lane %d review %s pick = %v, want %v", round, lane, reviews[i], gotPicks[lane][i], wantPicks[i])
				}
				if gotDraws[lane][i] != wantDraws[i] {
					t.Errorf("round %d lane %d review %s draw = %d, want %d", round, lane, reviews[i], gotDraws[lane][i], wantDraws[i])
				}
			}
		}
	}
}

// TestDrawIndexMatchesReferenceDraw pins drawIndex64, which folds the key and
// its NUL once for every try, to an independent
// reference that streams key, NUL, then try digits through FNV-1a exactly
// as the spec states it. Concurrent-vs-sequential equality cannot catch a
// fold that computes a different value on both paths: a seeded replay
// would then reproduce the wrong schedule faithfully. The huge bound
// makes rejection common, so the digit-streaming tries past 0 run here
// too.
func TestDrawIndexMatchesReferenceDraw(t *testing.T) {
	mix := func(x uint64) uint64 {
		x += 0x9e3779b97f4a7c15
		x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
		x = (x ^ x>>27) * 0x94d049bb133111eb
		return x ^ x>>31
	}
	ref := func(seed uint64, key string, n int64) (int64, uint64) {
		if n <= 1 {
			return 0, 0
		}
		ceil := (^uint64(0) / uint64(n)) * uint64(n)
		for try := uint64(0); ; try++ {
			h := uint64(14695981039346656037)
			for i := 0; i < len(key); i++ {
				h ^= uint64(key[i])
				h *= 1099511628211
			}
			h *= 1099511628211
			for _, c := range []byte(strconv.FormatUint(try, 10)) {
				h ^= uint64(c)
				h *= 1099511628211
			}
			if v := mix(seed ^ h); v < ceil {
				return int64(v % uint64(n)), try
			}
		}
	}
	keys := []string{"agent\x00aa-review", "agent\x00ab-review", "a1", "a", "", "backoff\x00retry"}
	ns := []int64{2, 3, 7, 17, 100, 1 << 62, math.MaxInt64 - 25}
	sawRetry := false
	for _, seed := range []uint64{0, 1, 42, 99, ^uint64(0) >> 1} {
		for _, key := range keys {
			for _, n := range ns {
				want, try := ref(seed, key, n)
				if try > 0 {
					sawRetry = true
				}
				if got := drawIndex64(seed, key, n); got != want {
					t.Errorf("drawIndex64(seed=%d, key=%q, n=%d) = %d, reference %d (try %d)", seed, key, n, got, want, try)
				}
			}
		}
	}
	if !sawRetry {
		t.Fatal("premise broken: no case rejected try 0, so the retry digit path never ran")
	}
	for _, key := range keys {
		if got, want := drawIndex(99, key, 7), int(drawIndex64(99, key, 7)); got != want {
			t.Errorf("drawIndex(99, %q, 7) = %d, drawIndex64 = %d", key, got, want)
		}
	}
}

// TestDrawIndexMatchesReferenceDrawMultiDigitTry pins the two-digit try
// counter the grid above never reaches (its deepest rejection is try
// 1): digits past the first are written most-significant first into a
// 20-byte buffer, so a digit-order fault there reads as a different
// try's draw while every one-digit case still matches. The pairs are
// the first found where n = MaxUint64/3 + 1 rejects past try 9; the premise check
// fails loudly if the reference ever stops reaching a multi-digit try.
func TestDrawIndexMatchesReferenceDrawMultiDigitTry(t *testing.T) {
	mix := func(x uint64) uint64 {
		x += 0x9e3779b97f4a7c15
		x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
		x = (x ^ x>>27) * 0x94d049bb133111eb
		return x ^ x>>31
	}
	ref := func(seed uint64, key string, n int64) (int64, uint64) {
		ceil := (^uint64(0) / uint64(n)) * uint64(n)
		for try := uint64(0); ; try++ {
			h := uint64(14695981039346656037)
			for i := 0; i < len(key); i++ {
				h ^= uint64(key[i])
				h *= 1099511628211
			}
			h *= 1099511628211
			for _, c := range []byte(strconv.FormatUint(try, 10)) {
				h ^= uint64(c)
				h *= 1099511628211
			}
			if v := mix(seed ^ h); v < ceil {
				return int64(v % uint64(n)), try
			}
		}
	}
	// n = MaxUint64/3 + 1: two thirds of all words are rejected on each
	// try, so a seed that rejects ten times in a row is found quickly
	// in a linear scan and is stable.
	const n = int64(^uint64(0)/3 + 1)
	for _, tc := range []struct {
		seed uint64
		key  string
	}{
		{41658, "a1"},
		{26293, "a"},
		{67016, "a1"},
	} {
		want, try := ref(tc.seed, tc.key, n)
		if try < 10 {
			t.Fatalf("premise broken: drawIndex64(%d, %q, %d) accepted at try %d, want a multi-digit try", tc.seed, tc.key, n, try)
		}
		if got := drawIndex64(tc.seed, tc.key, n); got != want {
			t.Errorf("drawIndex64(seed=%d, key=%q, n=%d) = %d, reference %d (try %d)", tc.seed, tc.key, n, got, want, try)
		}
	}
}

// TestParseUsagePercentRefusesLooseGrouping pins grouped's contract at the
// percent parser: every mark outside the fraction sits between a one-to-three
// digit first group and three-digit groups after it, so a field whose marks
// sit at an edge or beside a longer group is refused rather than stripped
// into a figure no locale wrote. "0,0000,5" stripped to 0.5 and "0000,001.5"
// and ",001.5" to 1.5 while grouped checked only the first three digits after
// a mark; each is a probe error the limit must ignore, not a percent it acts
// on. The legit groupings beside them keep their values.
func TestParseUsagePercentRefusesLooseGrouping(t *testing.T) {
	for _, in := range []string{"0,0000,5", "0000,001.5", ",001.5", "001,.5"} {
		if got, err := parseUsagePercent(in); err == nil {
			t.Errorf("parseUsagePercent(%q) = %v, want a refusal: the marks do not sit between three-digit groups", in, got)
		}
	}
	for _, tc := range []struct {
		in   string
		want float64
	}{
		{"85,5", 85.5},
		{"0,001.5", 1.5},
		{"1,234", 1.234},
	} {
		got, err := parseUsagePercent(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("parseUsagePercent(%q) = %v, %v, want %v", tc.in, got, err, tc.want)
		}
	}
}

// A split band scope reaches its copy through prompt.PathsNamed, which
// names at most pathsNoteMax entries. splitEntriesMax is the banded-size
// copy of that cap: a band naming more entries than the block carries
// loses its tail silently, and a band naming fewer wastes a copy. The
// two constants are separate literals in separate packages, so either
// can drift alone; pin them equal by counting what PathsNamed actually
// returns for a long legal list, rather than by naming the unexported
// cap.
func TestSplitEntriesCapMatchesPromptScopeCap(t *testing.T) {
	many := make([]string, 0, splitEntriesMax*2)
	for i := range splitEntriesMax * 2 {
		many = append(many, fmt.Sprintf("dir%02d/file.go", i))
	}
	if got := len(prompt.PathsNamed(many)); got != splitEntriesMax {
		t.Fatalf("prompt scope names %d entries, split band cap is %d: the constants have drifted", got, splitEntriesMax)
	}
}
