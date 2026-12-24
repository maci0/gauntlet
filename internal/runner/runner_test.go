// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gitx"
	"github.com/maci0/gauntlet/internal/prompt"
)

// fakeAgent writes an executable that behaves like an agent CLI: it takes the
// prompt as its last argument, prints some output, and edits the tree.
func fakeAgent(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// testRepo makes a git repository with one commit.
func testRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for runner tests")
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
	run("config", "user.email", "test@example.invalid")
	run("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "main.go"),
		[]byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("commit", "-qm", "init")
	return dir
}

// promptSet builds a small review set on disk.
func promptSet(t *testing.T, names ...string) (prompt.Set, string) {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		body := "Your goal is to test " + n + ".\n"
		if err := os.WriteFile(filepath.Join(dir, n+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := Discover(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	return set, dir
}

// Discover is a thin test helper around prompt.Discover.
func Discover(t *testing.T, dir string) (prompt.Set, []string, error) {
	t.Helper()
	return prompt.Discover(context.Background(), dir, dir)
}

// drain subscribes now and discards events in the background, so a test that
// does not inspect the stream still cannot block the runner.
func drain(bus *Bus) {
	ch := bus.Subscribe(256)
	go func() {
		for range ch {
		}
	}()
}

// onFirstEvent subscribes and calls fire when an event of kind kind flows,
// then keeps draining so later publishes never block. Tests interrupt a run
// through this instead of a timed sleep: a sleep races process startup and
// fires before any review began, where the after-effects it claims to judge
// hold vacuously.
func onFirstEvent(bus *Bus, kind Kind, fire func()) {
	events := bus.Subscribe(256)
	go func() {
		fired := false
		defer func() {
			for range events {
			}
		}()
		for ev := range events {
			if !fired && ev.Kind == kind {
				fired = true
				fire()
				continue
			}
		}
	}()
}

// collect drains a bus subscription into a slice until it closes.
func collect(ch <-chan Event, done chan<- []Event) {
	var got []Event
	for ev := range ch {
		got = append(got, ev)
	}
	done <- got
}

func baseConfig(t *testing.T, repo string, set prompt.Set, reviews []string, bin string) Config {
	t.Helper()
	return Config{
		Dir: repo, Set: set, Reviews: reviews,
		Agents:  []agent.Spec{{Tool: "claude"}},
		Bin:     map[string]string{"claude": bin},
		Timeout: 30 * time.Second, Jobs: 1, MaxLoops: 1,
		RunID: "test", Version: "test", Quiet: false,
	}
}

// runQuiet runs cfg to completion with the event stream drained, for tests
// that judge the outcome from the stats alone.
func runQuiet(t *testing.T, cfg Config) *Runner {
	t.Helper()
	bus := NewBus()
	drain(bus)
	return runOn(t, cfg, bus)
}

// runRecorded runs cfg to completion and returns the runner and every event
// it published.
func runRecorded(t *testing.T, cfg Config) (*Runner, []Event) {
	t.Helper()
	bus := NewBus()
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)
	r := runOn(t, cfg, bus)
	return r, <-done
}

// runOn is the shared body of runQuiet and runRecorded.
func runOn(t *testing.T, cfg Config, bus *Bus) *Runner {
	t.Helper()
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(context.Background())
	bus.Close()
	return r
}

func TestRunEndReportsCompletedLoops(t *testing.T) {
	cfg := Config{
		Dir: t.TempDir(), Reviews: []string{"missing-review"},
		Agents: []agent.Spec{{Tool: "claude"}}, Jobs: 1, MaxLoops: 3,
	}
	r, events := runRecorded(t, cfg)
	if r.Loops() != cfg.MaxLoops {
		t.Fatalf("completed loops = %d, want %d", r.Loops(), cfg.MaxLoops)
	}
	if countKind(events, EvRunEnd) != 1 {
		t.Fatalf("run-end events = %d, want 1", countKind(events, EvRunEnd))
	}
	last := events[len(events)-1]
	if last.Kind != EvRunEnd || last.Loop != r.Loops() {
		t.Fatalf("last event = %+v, want run_end with %d loops", last, r.Loops())
	}
}

func TestReviewReceivesAppendedInstruction(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
  *"Focus on I/O."*) echo "RESULT: no-changes" ;;
  *) echo "missing instruction" >&2; exit 1 ;;
esac`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.AppendInstruction = "Focus on I/O."
	r, _ := runRecorded(t, cfg)
	if got := r.Stats().Counts(); got.OK != 1 || got.Failures() != 0 {
		t.Fatalf("counts: %+v", got)
	}
}

func TestSequentialRunEditsTreeAndCountsLines(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review", "doc-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "Reading main.go"
echo "// touched" >> main.go
echo '{"usage":{"output_tokens":1200}}'
echo "RESULT: changed=1"`)

	r, got := runRecorded(t, baseConfig(t, repo, set, []string{"sec-review", "doc-review"}, bin))

	c := r.Stats().Counts()
	if c.OK != 2 || c.Failures() != 0 {
		t.Fatalf("counts: %+v", c)
	}
	body, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(body), "// touched") != 2 {
		t.Fatalf("both reviews should have edited the tree:\n%s", body)
	}
	for _, res := range r.Stats().Results() {
		if !res.HaveLines || res.Ins != 1 {
			t.Errorf("%s: line stats wrong: %+v", res.Review, res)
		}
		if res.Tokens != 1200 {
			t.Errorf("%s: tokens not parsed: %d", res.Review, res.Tokens)
		}
	}
	if countKind(got, EvReviewEnd) != 2 || countKind(got, EvLoopEnd) != 1 {
		t.Fatalf("event stream is missing results: %d ends", countKind(got, EvReviewEnd))
	}
}

func TestFailingAgentIsRetriedOnAnother(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	binDir := t.TempDir()
	bad := fakeAgent(t, binDir, "claude", `echo "boom" >&2; exit 3`)
	good := fakeAgent(t, binDir, "codex", `echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bad)
	cfg.Agents = []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	cfg.Bin = map[string]string{"claude": bad, "codex": good}

	// This test's subject is the retry, which only runs when the failing
	// agent is sampled first. Which one goes first is a seeded choice keyed
	// by review name, so search for a seed that orders it that way: with the
	// clock's default seed the assertions hold either way, and retry would go
	// untested about half the time while the suite stayed green.
	seed := uint64(0)
	for s := uint64(1); s < 1000 && seed == 0; s++ {
		probeCfg := cfg
		probeCfg.Seed = s
		probe, err := New(context.Background(), probeCfg, NewBus())
		if err != nil {
			t.Fatal(err)
		}
		if probe.pickAgent("sec-review", nil).Tool == "claude" {
			seed = s
		}
	}
	if seed == 0 {
		t.Fatal("no seed in 1000 samples the failing agent first")
	}
	cfg.Seed = seed

	r := runQuiet(t, cfg)

	results := r.Stats().Results()
	if len(results) != 1 {
		t.Fatalf("a retry must produce one result, got %d: %+v", len(results), results)
	}
	// Whichever agent was picked first, the review must end up recorded as a
	// success on the working agent: the retry replaces the failed attempt
	// entirely, so neither a failure nor the bad agent may survive.
	if results[0].Status != StatusOK || results[0].Agent.Tool != "codex" {
		t.Fatalf("unexpected outcome: %+v", results[0])
	}
}

func TestTimeoutKillsTheAgent(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo starting; sleep 30`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Timeout = 300 * time.Millisecond

	start := time.Now()
	r := runQuiet(t, cfg)

	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Fatalf("timeout did not kill the agent: took %s", elapsed)
	}
	if got := r.Stats().Counts(); got.Timeout != 1 {
		t.Fatalf("counts: %+v", got)
	}
}

func TestParallelModeRequiresCleanTree(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo ok`)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Jobs = 3

	_, err := New(context.Background(), cfg, NewBus())
	if err == nil || !strings.Contains(err.Error(), "clean working tree") {
		t.Fatalf("want a clean-tree error, got %v", err)
	}
}

func TestParallelModeIsolatesAndMerges(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review")
	// Each review writes its own file, so all three merge cleanly.
	bin := fakeAgent(t, t.TempDir(), "claude", `
name=$(basename "$PWD")
echo "content of $name" > "fix-$name.txt"
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review"}, bin)
	cfg.Jobs = 3

	r, got := runRecorded(t, cfg)

	if c := r.Stats().Counts(); c.OK != 3 {
		t.Fatalf("counts: %+v", c)
	}
	if n := countKind(got, EvMerge); n != 3 {
		t.Fatalf("want three merges, got %d", n)
	}
	// Every review's work reached the main tree, and nothing was left behind.
	entries, err := os.ReadDir(repo)
	if err != nil {
		t.Fatal(err)
	}
	fixes := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "fix-") {
			fixes++
		}
		if e.Name() == ".gauntlet" {
			t.Error("worktree root was not cleaned up")
		}
	}
	if fixes != 3 {
		t.Fatalf("want three merged files, found %d", fixes)
	}
	if out := gitOut(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("tree should be clean after merges:\n%s", out)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
		t.Fatalf("merged branches should be deleted:\n%s", out)
	}
	var loopEnd *Event
	for i := range got {
		if got[i].Kind == EvLoopEnd {
			loopEnd = &got[i]
			break
		}
	}
	if loopEnd == nil || loopEnd.Ins == nil || *loopEnd.Ins == 0 {
		t.Fatalf("EvLoopEnd in parallel mode missing line counts: %+v", loopEnd)
	}
}

func TestParallelModeKeepsConflictingBranches(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	// Both reviews rewrite the same line differently: one merges, one cannot.
	bin := fakeAgent(t, t.TempDir(), "claude", `
printf 'package main\n\nfunc main() { /* %s */ }\n' "$(basename "$PWD")" > main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.ResolveConflicts = false // the branch is the human's to merge

	r, events := runRecorded(t, cfg)

	c := r.Stats().Counts()
	if c.Conflict != 1 || c.OK != 1 {
		t.Fatalf("want one merge and one conflict, got %+v", c)
	}
	if told := outcomes(events); told != c {
		t.Fatalf("events tell %+v, the run counts %+v", told, c)
	}
	// The conflicting work is preserved, not dropped.
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out == "" {
		t.Fatal("the conflicting branch was deleted, losing that review's work")
	}
	// And the tree is left usable, not mid-merge.
	if out := gitOut(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("aborted merge left the tree dirty:\n%s", out)
	}
}

// TestParallelModeResolvesAConflict pins the conflict step: two reviews
// rewrite the same line, and the branch that will not merge is handed to an
// agent, resolved in a scratch checkout, and landed. Nothing is left for a
// human to merge by hand.
func TestParallelModeResolvesAConflict(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	// One script, three jobs: each review rewrites the same line its own way,
	// and the conflict prompt is answered by dropping the marker lines, which
	// keeps both sides.
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*)
	echo ran >> "$GAUNTLET_TEST_CONFLICTS"
	grep -v -e '^<<<<<<<' -e '^=======$' -e '^>>>>>>>' main.go > merged.tmp
	mv merged.tmp main.go
	echo "RESOLVE: done" ;;
*a-review*)
	printf 'package main\n\nfunc main() { a() }\n' > main.go
	echo "RESULT: changed=1" ;;
*)
	printf 'package main\n\nfunc main() { b() }\n' > main.go
	echo "RESULT: changed=1" ;;
esac`)

	ran := filepath.Join(t.TempDir(), "conflicts")
	t.Setenv("GAUNTLET_TEST_CONFLICTS", ran)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.ResolveConflicts = true

	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.OK != 2 || c.Conflict != 0 {
		t.Fatalf("both reviews should have landed, got %+v", c)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatal("no conflict to resolve: the test proved nothing")
	}
	body := readTree(t, repo, "main.go")
	if !strings.Contains(body, "a()") || !strings.Contains(body, "b()") {
		t.Fatalf("the resolution dropped a side:\n%s", body)
	}
	if strings.Contains(body, "<<<<<<<") {
		t.Fatalf("conflict markers reached the tree:\n%s", body)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
		t.Fatalf("a resolved conflict should leave no branch behind:\n%s", out)
	}
	if out := gitOut(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("the tree should be clean after the resolution:\n%s", out)
	}
}

// TestParallelModeKeepsWhatTheAgentDidNotResolve: an agent that leaves the
// markers in place must not have them committed. The branch stays for a human.
func TestParallelModeKeepsWhatTheAgentDidNotResolve(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*)
	echo "RESOLVE: I could not tell which side was right" ;;
*a-review*)
	printf 'package main\n\nfunc main() { a() }\n' > main.go
	echo "RESULT: changed=1" ;;
*)
	printf 'package main\n\nfunc main() { b() }\n' > main.go
	echo "RESULT: changed=1" ;;
esac`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.ResolveConflicts = true

	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.Conflict != 1 || c.OK != 1 {
		t.Fatalf("want one merge and one unresolved conflict, got %+v", c)
	}
	if body := readTree(t, repo, "main.go"); strings.Contains(body, "<<<<<<<") {
		t.Fatalf("an unresolved conflict was committed:\n%s", body)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*-fix/*"); out != "" {
		t.Fatalf("the scratch branch of a failed resolution should be gone:\n%s", out)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out == "" {
		t.Fatal("the unresolved review's branch was deleted, losing its work")
	}
}

// TestParallelModeKeepsARefusedResolution: a resolution the resolver finished
// is a commit nothing else holds, and the merge that would carry it into the
// main tree can still refuse it. Here the resolver is clean and adds a file the
// user's tree already has untracked, which git will not overwrite. The
// resolution branch is then the only copy of that work, so it is kept for a
// human instead of deleted, and the run still reports the review as a conflict
// the review's own branch is kept for.
func TestParallelModeKeepsARefusedResolution(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	// The file the resolution adds, present untracked in the main tree: git
	// refuses a merge that would overwrite it, which is a failure no edit to
	// the conflicted lines can clear.
	shared := filepath.Join(repo, "extra.md")
	if err := os.WriteFile(shared, []byte("the user's own file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in
*"Conflicted files:"*)
	grep -v -e '^<<<<<<<' -e '^=======$' -e '^>>>>>>>' main.go > merged.tmp
	mv merged.tmp main.go
	printf 'added by the resolver\n' > extra.md
	echo "RESOLVE: done" ;;
*a-review*)
	printf 'package main\n\nfunc main() { a() }\n' > main.go
	echo "RESULT: changed=1" ;;
*)
	printf 'package main\n\nfunc main() { b() }\n' > main.go
	echo "RESULT: changed=1" ;;
esac`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.ResolveConflicts = true

	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.Conflict != 1 || c.OK != 1 {
		t.Fatalf("want one merge and one conflict, got %+v", c)
	}
	fix := gitOut(t, repo, "branch", "--list", "gauntlet/*-fix/*")
	if fix == "" {
		t.Fatal("the resolution commit was deleted with its branch, losing the resolver's work")
	}
	// What was kept is a commit the main tree does not have, not an empty
	// scratch branch, and the user's own file is still theirs.
	if n := gitOut(t, repo, "rev-list", "--count", "main.."+fix); n != "1" {
		t.Fatalf("the kept resolution branch adds %s commits to main, want the one the resolver made", n)
	}
	if body := readTree(t, repo, "extra.md"); !strings.Contains(body, "the user's own") {
		t.Fatalf("the merge overwrote the user's untracked file:\n%s", body)
	}
	if body := readTree(t, repo, "main.go"); strings.Contains(body, "<<<<<<<") {
		t.Fatalf("conflict markers reached the tree:\n%s", body)
	}
}

// The summary printed "exit 0" for a review that passed and then did not land.
func TestUnmergedReviewSaysWhy(t *testing.T) {
	repo := testRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "new.md"), []byte("the user's own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _ := promptSet(t, "a-review")
	cfg := baseConfig(t, repo, set, []string{"a-review"},
		fakeAgent(t, t.TempDir(), "claude", "echo theirs > new.md\necho 'RESULT: changed=1'"))
	cfg.Jobs = 2

	r, events := runRecorded(t, cfg)

	failed := r.Stats().Failures()
	if len(failed) != 1 || !strings.Contains(failed[0].Detail, "kept on branch "+failed[0].Branch) || !strings.Contains(failed[0].Detail, "new.md") {
		t.Errorf("failures = %+v, want the branch and the file in the way", failed)
	}
	hint := `from branch "main", run git merge --squash '` + failed[0].Branch
	if !slices.ContainsFunc(events, func(ev Event) bool { return strings.Contains(ev.Text, hint) }) {
		t.Errorf("no log line says %q", hint)
	}
}

// TestParallelModeConflictPromptOmitsControlPaths: git happily carries
// control characters in a filename, and the conflict step names the conflicted
// paths in an agent prompt. A path with an embedded newline could forge
// instruction lines there, so it must never be named; the marker scan still
// sees it, so the resolution stays incomplete and the branch is kept for a
// human, exactly as for a conflict the agent could not finish.
func TestParallelModeConflictPromptOmitsControlPaths(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	// The hostile name needs its newline built from a substitution: a plain
	// "\n" inside the sh string would be literal backslash-n. "a\nb" keeps
	// its interior newline where command substitution strips only trailing
	// ones.
	bin := fakeAgent(t, t.TempDir(), "claude", `
hostile="hostile$(printf 'a\nb')mark.md"
case "$*" in
*"Conflicted files:"*)
	printf '%s\n' "$*" > "$GAUNTLET_TEST_PROMPT"
	grep -v -e '^<<<<<<<' -e '^=======$' -e '^>>>>>>>' main.go > merged.tmp
	mv merged.tmp main.go
	echo "RESOLVE: done" ;;
*a-review*)
	printf 'package main\n\nfunc main() { a() }\n' > main.go
	printf 'hostile a\n' > "$hostile"
	echo "RESULT: changed=1" ;;
*)
	printf 'package main\n\nfunc main() { b() }\n' > main.go
	printf 'hostile b\n' > "$hostile"
	echo "RESULT: changed=1" ;;
esac`)

	promptFile := filepath.Join(t.TempDir(), "conflict-prompt")
	t.Setenv("GAUNTLET_TEST_PROMPT", promptFile)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2
	cfg.ResolveConflicts = true

	r := runQuiet(t, cfg)

	// The hostile file was never resolved, so the resolution is incomplete
	// and the branch is kept for a human.
	if c := r.Stats().Counts(); c.Conflict != 1 || c.OK != 1 {
		t.Fatalf("want one merge and one unresolved conflict, got %+v", c)
	}
	// The agent was told about the clean path and never about the hostile one.
	got, err := os.ReadFile(promptFile)
	if err != nil {
		t.Fatalf("the conflict agent never ran: %v", err)
	}
	if !strings.Contains(string(got), "main.go") {
		t.Fatalf("the conflict prompt dropped the clean path:\n%s", got)
	}
	if strings.Contains(string(got), "hostile") {
		t.Fatalf("a path with an embedded newline was named in the conflict prompt:\n%s", got)
	}
	if body := readTree(t, repo, "main.go"); strings.Contains(body, "<<<<<<<") {
		t.Fatalf("conflict markers reached the tree:\n%s", body)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*-fix/*"); out != "" {
		t.Fatalf("the scratch branch of an incomplete resolution should be gone:\n%s", out)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out == "" {
		t.Fatal("the unresolved review's branch was deleted, losing its work")
	}
}

func TestConflictHintQuotesSafely(t *testing.T) {
	got := conflictHint("gauntlet/01-review", "fix: update $(touch /tmp/evil)")
	want := "git merge --squash 'gauntlet/01-review' && git commit -m 'fix: update $(touch /tmp/evil)'"
	if got != want {
		t.Fatalf("conflictHint = %q, want %q", got, want)
	}

	gotQuotes := conflictHint("branch", "it's \"nested\"")
	wantQuotes := "git merge --squash 'branch' && git commit -m 'it'\\''s \"nested\"'"
	if gotQuotes != wantQuotes {
		t.Fatalf("conflictHint quotes = %q, want %q", gotQuotes, wantQuotes)
	}
}

// TestParallelModeWithNoChangesDeletesTheBranch pins the empty-review path:
// a review that changed nothing leaves no branch behind. Its branch points at
// the base commit, so keeping it would litter the repo with dead refs run
// after run.
func TestParallelModeWithNoChangesDeletesTheBranch(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Jobs = 2

	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.OK != 1 {
		t.Fatalf("counts: %+v", c)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
		t.Fatalf("a review with no changes must leave no branch:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(repo, ".gauntlet")); !os.IsNotExist(err) {
		t.Error("worktree root was not cleaned up")
	}
}

// TestFailedCommitDeletesTheBranch pins the commit-failure path: when the
// commit step itself fails, the branch still points at the base (nothing was
// committed), so it is deleted like any other failed review's instead of
// surviving as litter. Only the edits are left, in one plain directory.
func TestFailedCommitDeletesTheBranch(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	// Make every git commit fail without a secret key while leaving `git add`
	// working, which is exactly the shape of a real commit-step failure.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "commit.gpgsign")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Jobs = 2

	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.Fail != 1 {
		t.Fatalf("want one failed review, got %+v", c)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
		t.Fatalf("a failed commit must leave no branch:\n%s", out)
	}
	left, err := filepath.Glob(filepath.Join(repo, ".gauntlet", "worktrees", "*"))
	if err != nil || len(left) != 1 {
		t.Fatalf("left %q (%v), want the directory of the failed review", left, err)
	}
	if _, err := os.Lstat(filepath.Join(left[0], ".git")); !os.IsNotExist(err) {
		t.Errorf("%s is still a checkout: %v", left[0], err)
	}
	if data, err := os.ReadFile(filepath.Join(left[0], "main.go")); err != nil || !strings.Contains(string(data), "// touched") {
		t.Errorf("the edit is gone: %q, %v", data, err)
	}
	// The agent only ever touched its own checkout, so the main tree is clean.
	if out := gitOut(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("tree left dirty:\n%s", out)
	}
}

// The commit step hands the dirty tree to an agent instead of committing
// itself, so the fakes tell the two invocations apart by the prompt: only the
// commit step's prompt calls the agent a git commit assistant. The prompt is
// not always the first argument, so the match runs over every argument.
const commitStepMarker = "commit assistant"

// TestCommitStepRunsAfterADirtyReview pins the happy path of --commit in
// sequential mode: a review that edits the tree is followed by exactly one
// commit-step launch, recorded in the run's counters and on an EvCommit event.
func TestCommitStepRunsAfterADirtyReview(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	agentDir := t.TempDir()
	bin := fakeAgent(t, agentDir, "claude", `
case "$*" in *"`+commitStepMarker+`"*)
  echo "COMMIT: done" > "$(dirname "$0")/commit-step-ran"
  git add -A
  git commit -qm "work"
  exit 0;;
esac
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit = true

	r, got := runRecorded(t, cfg)

	c := r.Stats().Counts()
	if c.OK != 1 {
		t.Fatalf("review itself must succeed: %+v", c)
	}
	if r.Stats().CommitRuns() != 1 || r.Stats().CommitFails() != 0 {
		t.Fatalf("commit step not run once: runs=%d fails=%d",
			r.Stats().CommitRuns(), r.Stats().CommitFails())
	}
	var commits []Event
	for _, ev := range got {
		if ev.Kind == EvCommit {
			commits = append(commits, ev)
		}
	}
	if len(commits) != 1 || commits[0].Status != StatusOK {
		t.Fatalf("want one successful commit event, got %+v", commits)
	}
	// The commit agent answered as the commit assistant, not by falling
	// through the review branch again.
	if _, err := os.Stat(filepath.Join(agentDir, "commit-step-ran")); err != nil {
		t.Fatalf("the commit step never ran its own branch: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(body), "// touched"); n != 1 {
		t.Fatalf("the commit step ran the review branch %d extra times:\n%s", n-1, body)
	}
	if out := gitOut(t, repo, "status", "--porcelain"); out != "" {
		t.Fatalf("tracked work left uncommitted after --commit:\n%s", out)
	}
}

// A commit step whose agent plants Cursor-style AI trailers must land
// without them: the runner strips them from the new HEAD before pushing.
func TestCommitStepStripsAITrailers(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in *"`+commitStepMarker+`"*)
  git add -A
  git commit -qm "work

Co-Authored-By: Cursor <cursoragent@cursor.com>"
  exit 0;;
esac
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit = true

	r := runQuiet(t, cfg)

	if r.Stats().CommitRuns() != 1 || r.Stats().CommitFails() != 0 {
		t.Fatalf("commit step not run once cleanly: runs=%d fails=%d",
			r.Stats().CommitRuns(), r.Stats().CommitFails())
	}
	body := gitOut(t, repo, "log", "-1", "--format=%B")
	for _, banned := range []string{"cursoragent", "Co-Authored-By"} {
		if strings.Contains(body, banned) {
			t.Fatalf("%q reached the history:\n%s", banned, body)
		}
	}
	if !strings.Contains(body, "work") {
		t.Fatalf("subject lost during the strip:\n%s", body)
	}
}

// TestCommitStepSkipsACleanTree pins the early return: a review that changed
// nothing must not spend a commit launch on an empty tree.
func TestCommitStepSkipsACleanTree(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit = true

	r := runQuiet(t, cfg)

	if r.Stats().CommitRuns() != 0 {
		t.Fatalf("clean tree still launched a commit step: %+v", r.Stats().Counts())
	}
}

// TestFailedCommitStepIsCountedAsAFailure pins that a failing commit step is
// visible as one: it is the difference between "reviews fixed things" and
// "the fixes are sitting uncommitted in the tree".
func TestFailedCommitStepIsCountedAsAFailure(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in *"`+commitStepMarker+`"*) echo "boom" >&2; exit 7;; esac
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit = true

	r, got := runRecorded(t, cfg)

	if r.Stats().CommitRuns() != 1 || r.Stats().CommitFails() != 1 {
		t.Fatalf("failed step must be one run and one failure: runs=%d fails=%d",
			r.Stats().CommitRuns(), r.Stats().CommitFails())
	}
	for _, ev := range got {
		if ev.Kind != EvCommit {
			continue
		}
		if ev.Status != StatusFail {
			t.Fatalf("commit event reported %v, want fail", ev.Status)
		}
		return
	}
	t.Fatal("no commit event published")
}

// An agent that exits happily without committing is a failure, not a
// success: --commit's contract is that the tracked work landed, not that
// the assistant said it did. The --jobs dirty-tree offer already asked
// git; the in-loop step must too.
func TestCommitStepReportsWhatGitSees(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
case "$*" in *"`+commitStepMarker+`"*) echo "committed everything, honest"; exit 0;; esac
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Commit = true

	r, got := runRecorded(t, cfg)

	if r.Stats().CommitRuns() != 1 || r.Stats().CommitFails() != 1 {
		t.Fatalf("a tree still dirty after the commit step must be one run and one failure: runs=%d fails=%d",
			r.Stats().CommitRuns(), r.Stats().CommitFails())
	}
	for _, ev := range got {
		if ev.Kind != EvCommit {
			continue
		}
		if ev.Status != StatusFail {
			t.Fatalf("commit event reported %v, want fail", ev.Status)
		}
		if out := gitOut(t, repo, "status", "--porcelain"); !strings.Contains(out, "main.go") {
			t.Fatalf("the uncommitted edit must still be in the tree:\n%s", out)
		}
		return
	}
	t.Fatal("no commit event published")
}

func TestCancelStopsTheRun(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `sleep 10`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review"}, bin)
	cfg.MaxLoops = 0 // would otherwise loop forever

	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel only once a review is genuinely in flight: cancelling from a
	// timer could land before any review started, where "it stopped the run"
	// holds for the wrong reason.
	onFirstEvent(bus, EvReviewStart, cancel)
	start := time.Now()
	r.Run(ctx)
	bus.Close()

	if elapsed := time.Since(start); elapsed > 20*time.Second {
		t.Fatalf("cancel did not stop the run: took %s", elapsed)
	}
	if c := r.Stats().Counts(); c.Interrupted == 0 {
		t.Fatalf("interrupted review not recorded: %+v", c)
	}
}

func TestRequestStopFinishesInFlightWork(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	// The agent has to still be working when the stop request lands, or the
	// test passes without ever exercising a stop during a review.
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "working"; sleep 2; echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.MaxLoops = 0

	bus := NewBus()
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	onFirstEvent(bus, EvReviewStart, r.RequestStop)
	r.Run(context.Background())
	bus.Close()

	if !r.soft.Load() {
		t.Fatal("stop was not recorded")
	}
	// A soft stop never kills an agent, so nothing may be interrupted.
	if c := r.Stats().Counts(); c.Interrupted != 0 {
		t.Fatalf("soft stop killed a review: %+v", c)
	}
	// The in-flight agent ran to its own end and was recorded as done.
	res := r.Stats().Results()
	if len(res) != 1 || res[0].Status != StatusOK {
		t.Fatalf("in-flight work did not finish: %+v", res)
	}
	if pending := r.pendingQueue(); len(pending) != 0 {
		t.Fatalf("finished loop still has pending work: %v", pending)
	}
	if loops := r.Loops(); loops != 1 {
		t.Fatalf("completed loop would replay after reload: got %d finished loops, want 1", loops)
	}
}

func TestLockReleasePreservesWaitingDescriptor(t *testing.T) {
	path := LockPath(t.TempDir())
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Release)
	waiting, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waiting.Close() })
	first.Release()
	if err := syscall.Flock(int(waiting.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("waiting descriptor cannot acquire the released lock: %v", err)
	}
	third, err := Acquire(path)
	if third != nil {
		third.Release()
	}
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("acquire while the waiting descriptor holds the lock: %v, want ErrLocked", err)
	}
}

func TestLockKeepsTwoRunsApart(t *testing.T) {
	dir := t.TempDir()
	path := LockPath(dir)
	first, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(path); err == nil {
		t.Fatal("second acquire should fail")
	}
	first.Release()
	second, err := Acquire(path)
	if err != nil {
		t.Fatalf("lock not released: %v", err)
	}
	second.Note("running")
	second.Release()
	if data, err := os.ReadFile(path); err != nil || len(data) != 0 {
		t.Fatalf("released lock file: %q, %v; want an empty persistent file", data, err)
	}
}

// Go's fork+exec only closes extra descriptors that have close-on-exec set.
// Without it every agent and git child inherits the lock, and a killed parent
// leaves the directory locked for as long as those children live.
func TestLockFdIsCloseOnExec(t *testing.T) {
	dir := t.TempDir()
	path := LockPath(dir)
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	if lock.fd < 3 {
		t.Fatalf("lock fd %d overlaps stdin/stdout/stderr", lock.fd)
	}
	cmd := exec.Command("/bin/sh", "-c", fmt.Sprintf("test -e /dev/fd/%d", lock.fd))
	if err := cmd.Run(); err == nil {
		t.Fatal("lock fd was inherited by a child process")
	}
}

// A hot reload releases the locks before the exec, and when that exec fails
// the deferred release runs again on the same locks. The second Release must
// be a no-op: closing an already-closed descriptor can hit a recycled fd.
func TestLockReleaseIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	path := LockPath(dir)
	lock, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	lock.Release()
	lock.Release() // must not panic, double-close, or touch another fd
	if _, err := Acquire(path); err != nil {
		t.Fatalf("lock not released: %v", err)
	}
}

// The note tells the next gauntlet what it is waiting for: it survives being
// rewritten shorter, and hostile bytes in it never reach the terminal.
func TestLockNoteReachesTheRunTurnedAway(t *testing.T) {
	dir := t.TempDir()
	path := LockPath(dir)
	held, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	held.Note("running a-review with claude, and a long tail of other work")
	held.Note("idle\x1b[31m\x07")
	_, err = Acquire(path)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second acquire: %v, want ErrLocked", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "idle") {
		t.Fatalf("the note is missing from %q", msg)
	}
	if strings.Contains(msg, "a-review") {
		t.Fatalf("the previous, longer note was left behind: %q", msg)
	}
	if strings.ContainsAny(msg, "\x1b\x07") {
		t.Fatalf("control bytes reached the message: %q", msg)
	}

	nfdNote := norm.NFD.String("running café-review")
	held.Note(nfdNote)
	_, err = Acquire(path)
	if !strings.Contains(err.Error(), "running café-review") {
		t.Fatalf("NFC note missing from %q", err.Error())
	}
	if nfdNote != "running café-review" && strings.Contains(err.Error(), nfdNote) {
		t.Fatalf("note remained in NFD form: %q", err.Error())
	}
}

// The lock file sits in the reviewed tree, so a note can end mid-character
// (a truncated write, an agent rewriting it). The fragment must not reach the
// message as a replacement character.
func TestLockNoteWithATrailingFragment(t *testing.T) {
	dir := t.TempDir()
	path := LockPath(dir)
	held, err := Acquire(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()

	if err := os.WriteFile(path, []byte("running café revi\xe2\x82"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The flock is what the descriptor holds, not the file contents, so the
	// rewritten file is still read as the holder's note.
	msg := readNote(held.fd)
	if !strings.Contains(msg, "running café revi") {
		t.Fatalf("note lost: %q", msg)
	}
	if strings.ContainsRune(msg, '�') {
		t.Fatalf("a partial rune decoded to U+FFFD: %q", msg)
	}
}

// Note is written from the event consumer while Release runs on the process
// that owns the lock. Overlapping them must not Pwrite a descriptor that
// Release has already closed, which is a recycled-fd bug under the detector.
func TestLockNoteAndReleaseDoNotRace(t *testing.T) {
	dir := t.TempDir()
	lock, err := Acquire(LockPath(dir))
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	var notes atomic.Int64
	// Release waits for a rendezvous, not a 1ms sleep: on a loaded host
	// the sleep can fire before any Note runs, and the test then passes
	// (race detector sees no overlap) having exercised nothing it
	// claims. The overlap is real only once at least one Note is in
	// flight when Release contends for mu.
	noteInFlight := make(chan struct{})
	var noteOnce sync.Once
	for range 8 {
		wg.Go(func() {
			for range 50 {
				noteOnce.Do(func() { close(noteInFlight) })
				notes.Add(1)
				lock.Note("running a-review")
			}
		})
	}
	wg.Go(func() {
		<-noteInFlight
		lock.Release()
	})
	wg.Wait()
	lock.Release()
	if notes.Load() == 0 {
		t.Fatal("no Note ran: the release overlapped nothing")
	}
	if lock.fd != -1 {
		t.Fatalf("lock fd = %d after Release, want -1 (released)", lock.fd)
	}
	data, err := os.ReadFile(LockPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) != 0 {
		t.Fatalf("lock file = %q after Release, want empty (note cleared)", data)
	}
	// Re-acquire must succeed: Release dropped the flock and freed the
	// registry slot, so a successor is not refused by a stale holder.
	again, err := Acquire(LockPath(dir))
	if err != nil {
		t.Fatalf("re-acquire after Release failed: %v", err)
	}
	again.Release()
}

// A review whose agent dies once is rerun on the same agent after a wait, and
// only falls through to another agent once the retries are spent.
func TestFailedReviewIsRetriedOnTheSameAgent(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	marker := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo x >> `+marker+`
attempts=$(wc -l < `+marker+`)
if [ "$attempts" -lt 3 ]; then
	echo "overloaded_error" >&2
	exit 1
fi
echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Retries = 2
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r, got := runRecorded(t, cfg)

	if c := r.Stats().Counts(); c.OK != 1 || c.Failures() != 0 {
		t.Fatalf("the third attempt succeeded, so the review did: %+v", c)
	}
	body, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(body), "x"); lines != 3 {
		t.Fatalf("agent ran %d times, want 3 (first try plus two retries)", lines)
	}
	if n := countKind(got, EvReviewEnd); n != 1 {
		t.Fatalf("%d review_end events, want one: a retried review ends once", n)
	}
}

// When BuildCmd fails for the first agent in a multi-agent pool, the runner
// falls back to another agent rather than aborting the review.
func TestBuildCmdFailureFallsBackToNextAgent(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	// Register a custom agent with an unresolvable environment variable so BuildCmd fails.
	t.Cleanup(func() { agent.Unregister("bad-agent") })
	if err := agent.Register("bad-agent", agent.Custom{
		Argv: []string{"$GAUNTLET_UNRESOLVABLE_NONEXISTENT_VAR/bad", "{prompt}"},
	}); err != nil {
		t.Fatal(err)
	}

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Agents = []agent.Spec{{Tool: "bad-agent"}, {Tool: "claude"}}

	r, got := runRecorded(t, cfg)
	if c := r.Stats().Counts(); c.OK != 1 || c.Failures() != 0 {
		t.Fatalf("review failed instead of falling back: %+v", c)
	}
	if n := countKind(got, EvReviewEnd); n != 1 {
		t.Fatalf("saw %d review_end events, want 1", n)
	}
}

// Every launch is journaled with the fingerprint of the prompt text it was
// composed from, so a run's output stays attributable to exact words after
// the prompt file has changed or disappeared.
func TestReviewEventsCarryThePromptFingerprint(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review", "doc-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	_, got := runRecorded(t, baseConfig(t, repo, set, []string{"sec-review", "doc-review"}, bin))

	want := make(map[string]string)
	for _, name := range []string{"sec-review", "doc-review"} {
		rev, ok := set.Get(name)
		if !ok {
			t.Fatalf("%s not discovered", name)
		}
		body, err := rev.Body()
		if err != nil {
			t.Fatal(err)
		}
		want[name] = prompt.Fingerprint(body)
	}
	starts := 0
	for _, ev := range got {
		if ev.Kind != EvReviewStart && ev.Kind != EvReviewEnd {
			continue
		}
		if ev.PromptSHA != want[ev.Review] {
			t.Errorf("%s for %s: prompt_sha256 = %q, want the body's fingerprint",
				ev.Kind, ev.Review, ev.PromptSHA)
		}
		if ev.Kind == EvReviewStart {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("saw %d review_start events, want one per review", starts)
	}
}

func TestRetryStopsAtRuntimeBudget(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	for _, tc := range []struct {
		name          string
		retries       int
		duringBackoff bool
	}{
		{name: "same agent", retries: 1},
		{name: "fallback"},
		{name: "during backoff", retries: 1, duringBackoff: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Unix(100, 0)
			bus := NewBus()
			defer bus.Close()
			events := bus.Subscribe(16)
			calls := 0
			bus.SetClock(func() time.Time {
				calls++
				if tc.duringBackoff && calls == 1 {
					return start
				}
				return start.Add(time.Second)
			})
			r := &Runner{
				cfg: Config{
					Runtime: time.Second,
					Retries: tc.retries,
					Agents:  []agent.Spec{{Tool: "claude"}, {Tool: "codex"}},
				},
				bus: bus,
				st:  &Stats{Start: start},
			}
			if _, retried := r.retry(context.Background(), "sec-review", "", false, 1, noLane, nil,
				gitx.Snapshot{}, nil, agentLease{id: "claude", spec: r.cfg.Agents[0]}, 1, 0); retried {
				t.Fatal("retried after the runtime budget expired")
			}
			// Two claims, not one. A budget already spent must be refused
			// silently: a log line there would tell the operator a retry
			// started and never did. The backoff case is the opposite -- the
			// attempt was announced before the budget was re-checked -- so it
			// has to produce that line, or the loop below proves nothing by
			// finding nothing.
			var logs []string
			for len(events) > 0 {
				logs = append(logs, (<-events).Text)
			}
			if tc.duringBackoff {
				if len(logs) == 0 {
					t.Fatal("the backoff was not announced, so the budget check that follows it is untested")
				}
				for _, text := range logs {
					if !strings.HasPrefix(text, "Retrying ") {
						t.Fatalf("retry published %q after the budget expired", text)
					}
				}
			} else if len(logs) != 0 {
				t.Fatalf("an exhausted budget published %q before it was noticed", logs)
			}
		})
	}
}

func TestRetryWithoutSnapshotDoesNotRepeatWrites(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	for _, fallback := range []bool{false, true} {
		t.Run(fmt.Sprintf("fallback=%t", fallback), func(t *testing.T) {
			dir := t.TempDir()
			set, _ := promptSet(t, "sec-review")
			bin := fakeAgent(t, t.TempDir(), "writer", `echo applied >> changes.txt
exit 1`)
			cfg := baseConfig(t, dir, set, []string{"sec-review"}, bin)
			if fallback {
				cfg.Agents = []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
				cfg.Bin["codex"] = bin
			} else {
				cfg.Retries = 2
			}

			r, events := runRecorded(t, cfg)
			if got, err := os.ReadFile(filepath.Join(dir, "changes.txt")); err != nil || string(got) != "applied\n" {
				t.Fatalf("failed attempt's writes were repeated: %q (%v)", got, err)
			}
			if c := r.Stats().Counts(); c.Failures() != 1 || c.OK != 0 {
				t.Fatalf("counts: %+v", c)
			}
			if n := countKind(events, EvReviewStart); n != 1 {
				t.Fatalf("started %d attempts without a snapshot, want 1", n)
			}
			if n := countKind(events, EvReviewEnd); n != 1 {
				t.Fatalf("recorded %d review endings, want 1", n)
			}
		})
	}
}

// The pause between two attempts is the run's only wait on the review path,
// and its length is a pure function of the seed, so the wait itself is the
// last thing standing between a run and a replay that spends simulated time.
// The backoff is an hour here, so a run that reached for a real timer would
// hang rather than report: finishing at all is the assertion, and the waits
// it asked for are the seeded ones.
func TestRetryBackoffWaitsOnTheBusClock(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Hour, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "writer", `exit 1`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Retries = 2
	cfg.Seed = 7

	bus := NewBus()
	drain(bus)
	var waits []time.Duration
	bus.SetSleep(func(ctx context.Context, d time.Duration) bool {
		if ctx.Err() != nil {
			return false
		}
		waits = append(waits, d)
		return true
	})
	r := runOn(t, cfg, bus)

	if c := r.Stats().Counts(); c.Failures() != 1 {
		t.Fatalf("counts: %+v, want the review to fail after its retries", c)
	}
	want := []time.Duration{r.backoff("sec-review", 0), r.backoff("sec-review", 1)}
	if len(waits) != len(want) {
		t.Fatalf("waited %d times (%v), want %d", len(waits), waits, len(want))
	}
	for i, d := range waits {
		if d != want[i] {
			t.Errorf("wait %d = %s, want the seeded backoff %s", i, d, want[i])
		}
	}
}

// A review killed while it waits to retry is interrupted, not failed. The
// cancel is what ended the review, so recording the attempt's own failure
// would count an operator quit as a review the repository did not pass.
func TestReviewCanceledDuringRetryBackoffIsInterrupted(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Hour, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", "exit 1")

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Retries = 1

	bus := NewBus()
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)
	// A second subscriber watches for the backoff, so the cancel lands inside
	// it rather than racing the drain above.
	backoff := bus.Subscribe(16)
	inBackoff := make(chan struct{})
	go func() {
		for ev := range backoff {
			if ev.Kind == EvLog && strings.HasPrefix(ev.Text, "Retrying ") {
				close(inBackoff)
				return
			}
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r, err := New(ctx, cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	go func() { <-inBackoff; cancel() }()
	r.Run(ctx)
	bus.Close()
	<-done

	select {
	case <-inBackoff:
	default:
		t.Fatal("the review never reached its retry backoff")
	}
	c := r.Stats().Counts()
	if c.Interrupted != 1 || c.Fail != 0 {
		t.Fatalf("a review canceled mid-retry recorded %+v, want one interrupted", c)
	}
}

// Retries are bounded: with none configured, one failure is one failure.
func TestRetriesOffMeansOneAttempt(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	marker := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", "echo x >> "+marker+"\nexit 1")

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.Failures() != 1 {
		t.Fatalf("counts: %+v", c)
	}
	body, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(body), "x"); lines != 1 {
		t.Fatalf("agent ran %d times, want 1", lines)
	}
}

// Each review_start and review_end in a --jobs > 1 run names its review branch,
// so a replay can identify the checkout's work even when lane events interleave.
func TestReviewEventsCarryTheLaneBranch(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.Jobs = 2

	_, got := runRecorded(t, cfg)

	starts := 0
	for _, ev := range got {
		if ev.Kind != EvReviewStart && ev.Kind != EvReviewEnd {
			continue
		}
		if !strings.HasPrefix(ev.Branch, "gauntlet/") {
			t.Errorf("%s for %s: branch = %q, want a gauntlet/... lane branch",
				ev.Kind, ev.Review, ev.Branch)
		}
		if ev.Kind == EvReviewStart {
			starts++
		}
	}
	if starts != 2 {
		t.Fatalf("saw %d review_start events, want one per review", starts)
	}
}

// A retried isolated review must start from the same commit the first attempt
// did: the failed attempt's half-applied fixes are reset out of the worktree,
// so the retry converges to what one successful attempt would have produced.
func TestRetriedWorktreeReviewStartsFromBase(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	counter := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo x >> `+counter+`
attempts=$(wc -l < `+counter+`)
if [ "$attempts" -ge 2 ]; then
	if [ -e scratch.go ]; then
		echo "the failed attempt left scratch.go behind" >&2
		exit 4
	fi
	echo "package fixed" > fixed.go
	echo "RESULT: no-changes"
	exit 0
fi
echo "package broken" > scratch.go
exit 1`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Jobs = 2
	cfg.Retries = 2
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.OK != 1 || c.Failures() != 0 {
		t.Fatalf("the retry must succeed against a restored worktree: %+v", c)
	}
	body, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(body), "x"); lines != 2 {
		t.Fatalf("agent ran %d times, want 2 (first try plus one retry)", lines)
	}

	// The landed work is exactly what the successful attempt wrote.
	fixed, err := exec.Command("git", "-C", repo, "show", "HEAD:fixed.go").Output()
	if err != nil {
		t.Fatalf("the retry's own change never landed: %v", err)
	}
	if string(fixed) != "package fixed\n" {
		t.Fatalf("fixed.go holds %q", fixed)
	}
	if err := exec.Command("git", "-C", repo, "cat-file", "-e", "HEAD:scratch.go").Run(); err == nil {
		t.Fatal("the failed attempt's scratch.go was committed")
	}
}

// An in-place retry must start from the same files the first attempt saw:
// the failed attempt's edits and scratch are restored away, and uncommitted
// files that were already in the tree survive.
func TestRetriedInPlaceReviewStartsFromSnapshot(t *testing.T) {
	repo := testRepo(t)
	wip := filepath.Join(repo, "wip.go")
	if err := os.WriteFile(wip, []byte("package wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _ := promptSet(t, "sec-review")
	counter := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo x >> `+counter+`
attempts=$(wc -l < `+counter+`)
if [ "$attempts" -ge 2 ]; then
	if [ -e scratch.go ]; then
		echo "the failed attempt left scratch.go behind" >&2
		exit 4
	fi
	if grep -q broken main.go; then
		echo "the failed attempt's edit to main.go is still there" >&2
		exit 5
	fi
	if [ ! -e wip.go ]; then
		echo "the user's wip.go was lost" >&2
		exit 6
	fi
	echo "package fixed" > fixed.go
	echo "RESULT: no-changes"
	exit 0
fi
echo "package broken" >> main.go
echo "package scratch" > scratch.go
exit 1`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Retries = 2
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.OK != 1 || c.Failures() != 0 {
		t.Fatalf("the retry must succeed against a restored tree: %+v", c)
	}
	body, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(body), "x"); lines != 2 {
		t.Fatalf("agent ran %d times, want 2 (first try plus one retry)", lines)
	}
	if _, err := os.Stat(filepath.Join(repo, "scratch.go")); err == nil {
		t.Fatal("the failed attempt's scratch.go is still in the tree")
	}
	main, err := os.ReadFile(filepath.Join(repo, "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(main), "broken") {
		t.Fatalf("main.go still holds the failed attempt's edit:\n%s", main)
	}
	if got, err := os.ReadFile(wip); err != nil || string(got) != "package wip\n" {
		t.Fatalf("wip.go = %q (%v)", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(repo, "fixed.go")); err != nil || string(got) != "package fixed\n" {
		t.Fatalf("the retry's own change never landed: %q (%v)", got, err)
	}
}

// --continue-sessions resumes a successful review's session for the next
// review, but a retry of a failed attempt starts a new session: continuing
// the failed conversation would replay its side effects on a restored tree.
func TestContinueSessionsDoesNotResumeAFailedAttempt(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review")
	logPath := filepath.Join(t.TempDir(), "continue")
	counter := filepath.Join(t.TempDir(), "attempts")
	bin := fakeAgent(t, t.TempDir(), "claude", `
c=0
prompt=""
for a in "$@"; do
	[ "$a" = "-c" ] && c=1
	prompt=$a
done
echo "c=$c" >> `+logPath+`
# a-review is first and always succeeds; b-review fails once then succeeds.
case "$prompt" in
*"Your goal is to test b-review"*)
	echo x >> `+counter+`
	attempts=$(wc -l < `+counter+`)
	if [ "$attempts" -lt 2 ]; then
		exit 1
	fi
	;;
esac
echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review"}, bin)
	cfg.ContinueSessions = true
	cfg.Retries = 2
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })
	// ResumeQueue pins the order: schedule() shuffles otherwise, and the
	// assertion is that b-review's first try resumes a-review's session.
	cfg.ResumeQueue = []string{"a-review", "b-review"}
	r := runQuiet(t, cfg)

	if c := r.Stats().Counts(); c.OK != 2 || c.Failures() != 0 {
		t.Fatalf("counts: %+v", c)
	}
	got, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(got)), "\n")
	if len(lines) != 3 {
		t.Fatalf("launches = %d, want 3 (a-review, b-review, b-review retry):\n%s", len(lines), got)
	}
	if lines[0] != "c=0" {
		t.Fatalf("first review resumed a session: %s", lines[0])
	}
	if lines[1] != "c=1" {
		t.Fatalf("second review did not resume the successful session: %s", lines[1])
	}
	if lines[2] != "c=0" {
		t.Fatalf("retry resumed the failed session: %s", lines[2])
	}
}

// --merge-into moves each loop's commits onto another branch without ever
// checking that branch out in the tree the reviews are running in.
func TestMergeIntoLandsTheWorkOnAnotherBranch(t *testing.T) {
	repo := testRepo(t)
	gitRun(t, repo, "branch", "main-line")
	gitRun(t, repo, "checkout", "-q", "-b", "work")
	set, _ := promptSet(t, "sec-review")
	// A fake that commits its own work, which is what the commit step asks a
	// real agent to do.
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
git add -A
git -c user.name=t -c user.email=t@e commit -qm "review work" >/dev/null 2>&1
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Commit, cfg.MergeInto = true, "main-line"
	_, got := runRecorded(t, cfg)

	if branch := gitOut(t, repo, "rev-parse", "--abbrev-ref", "HEAD"); branch != "work" {
		t.Fatalf("the tree is on %q, want the branch the reviews ran on", branch)
	}
	if !strings.Contains(gitOut(t, repo, "log", "--oneline", "main-line"), "review work") {
		t.Fatalf("main-line did not take the work:\n%s",
			gitOut(t, repo, "log", "--oneline", "--all"))
	}
	assertMerged(t, got, "main-line")
	if _, err := os.Lstat(filepath.Join(repo, ".gauntlet")); !os.IsNotExist(err) {
		t.Errorf("the scratch directory of the merge is left behind: %v", err)
	}
}

// A mistyped branch used to show only once a whole loop was paid for.
func TestMergeIntoRefusesAnUnknownBranchAtStart(t *testing.T) {
	set, _ := promptSet(t, "sec-review")
	cfg := baseConfig(t, testRepo(t), set, []string{"sec-review"}, fakeAgent(t, t.TempDir(), "claude", "exit 1"))
	cfg.Commit, cfg.MergeInto = true, "mian"
	if _, err := New(t.Context(), cfg, NewBus()); err == nil || !strings.Contains(err.Error(), `--merge-into: cannot read local branch "mian"`) {
		t.Errorf("New = %v", err)
	}
}

// Untracked files do not block --merge-into. The merge is a scratch checkout
// of committed work, so a local notes.txt was never going to be in it, and
// --jobs allows untracked files for the same reason. Treating them as dirty
// would skip the merge and drop a loop's committed work.
func TestMergeIntoIgnoresUntrackedFiles(t *testing.T) {
	repo := testRepo(t)
	gitRun(t, repo, "branch", "main-line")
	gitRun(t, repo, "checkout", "-q", "-b", "work")
	if err := os.WriteFile(filepath.Join(repo, "notes.txt"), []byte("local"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
git add main.go
git -c user.name=t -c user.email=t@e commit -qm "review work" >/dev/null 2>&1
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.MergeInto = "main-line"
	_, got := runRecorded(t, cfg)

	if !strings.Contains(gitOut(t, repo, "log", "--oneline", "main-line"), "review work") {
		t.Fatalf("main-line did not take the work:\n%s",
			gitOut(t, repo, "log", "--oneline", "--all"))
	}
	assertMerged(t, got, "main-line")
	if _, err := os.Stat(filepath.Join(repo, "notes.txt")); err != nil {
		t.Fatalf("the untracked file should still be in the original tree: %v", err)
	}
}

// The merge is refused rather than faked when the work is still uncommitted:
// merging then would report moving what it did not move.
func TestMergeIntoRefusesADirtyTree(t *testing.T) {
	repo := testRepo(t)
	gitRun(t, repo, "branch", "main-line")
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.MergeInto = "main-line"
	r, got := runRecorded(t, cfg)

	if n := countKind(got, EvMerge); n != 0 {
		t.Fatalf("%d merge events, want none: the tree was dirty", n)
	}
	// One review, one refusal: a count that double-counted or reported the
	// refusal under another heading would still clear a "!= 0" check.
	if got := r.Stats().CommitFails(); got != 1 {
		t.Fatalf("CommitFails = %d, want exactly 1: a refused merge must be counted once", got)
	}
	if tip := gitOut(t, repo, "rev-parse", "main-line"); tip != gitOut(t, repo, "rev-parse", "HEAD") {
		t.Fatal("nothing was committed, so main-line must not have moved")
	}
}

// --merge-into needs a branch to merge from. A detached HEAD has none, so
// the work cannot land on the target; counting that as success would report
// a merge that never happened.
func TestMergeIntoRefusesDetachedHEAD(t *testing.T) {
	repo := testRepo(t)
	gitRun(t, repo, "branch", "main-line")
	before := gitOut(t, repo, "rev-parse", "main-line")
	gitRun(t, repo, "checkout", "-q", "--detach")
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
git add -A
git commit -qm "review work" >/dev/null 2>&1
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Commit, cfg.MergeInto = true, "main-line"
	r, got := runRecorded(t, cfg)

	if n := countKind(got, EvMerge); n != 0 {
		t.Fatalf("%d merge events, want none: there is no branch to merge from", n)
	}
	// One review, one refusal: a count that double-counted or reported the
	// refusal under another heading would still clear a "!= 0" check.
	if got := r.Stats().CommitFails(); got != 1 {
		t.Fatalf("CommitFails = %d, want exactly 1: a refused merge must be counted once", got)
	}
	if gitOut(t, repo, "rev-parse", "main-line") != before {
		t.Fatal("main-line must not have moved: the work is on a detached commit")
	}
}

// A merge that cannot prove the tree is clean must not report success: the
// work that is still uncommitted would stay behind, and the event would say
// it moved.
func TestMergeIntoRefusesWhenStatusCannotBeRead(t *testing.T) {
	repo := testRepo(t)
	gitRun(t, repo, "branch", "main-line")
	before := gitOut(t, repo, "rev-parse", "main-line")

	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is required for runner tests")
	}
	wrapDir := t.TempDir()
	script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do
  if [ "$a" = "status" ]; then
    echo "broken status" >&2
    exit 128
  fi
done
exec %q "$@"
`, realGit)
	if err := os.WriteFile(filepath.Join(wrapDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wrapDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
git add -A
git commit -qm "review work" >/dev/null 2>&1
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.MergeInto = "main-line"
	r, got := runRecorded(t, cfg)

	if n := countKind(got, EvMerge); n != 0 {
		t.Fatalf("%d merge events, want none: git status could not be read", n)
	}
	// One review, one refusal: a count that double-counted or reported the
	// refusal under another heading would still clear a "!= 0" check.
	if got := r.Stats().CommitFails(); got != 1 {
		t.Fatalf("CommitFails = %d, want exactly 1: a refused merge must be counted once", got)
	}
	if gitOut(t, repo, "rev-parse", "main-line") != before {
		t.Fatal("main-line must not have moved: cleanliness could not be verified")
	}
}

// A graceful quit stops starting reviews, lets the ones running finish, and
// still commits what this loop produced: there is no successor to do it, so
// dropping the commit step would leave the work uncommitted on disk.
func TestRequestFinishDrainsAndCommits(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review", "d-review")
	// Each review edits and commits, like the commit step would.
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "// touched" >> main.go
git add -A
git -c user.name=t -c user.email=t@e commit -qm "review work" >/dev/null 2>&1
echo "RESULT: changed=1"
sleep 0.2`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review", "d-review"}, bin)
	cfg.Commit, cfg.MaxLoops = true, 0 // loop forever until asked to stop
	bus := NewBus()
	events := bus.Subscribe(512)
	done := make(chan []Event, 1)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	// Ask for the graceful quit once a review is in flight; a timer could
	// fire before any review started and the drain assertions would hold on
	// an empty run.
	onFirstEvent(bus, EvReviewStart, r.RequestFinish)
	r.Run(context.Background())
	bus.Close()
	got := <-done

	started := countKind(got, EvReviewStart)
	ended := countKind(got, EvReviewEnd)
	if started == 0 {
		t.Fatal("nothing ran at all")
	}
	if started != ended {
		t.Fatalf("%d reviews started but %d ended: a graceful quit must drain", started, ended)
	}
	if started == len(cfg.Reviews) {
		t.Fatalf("all %d reviews ran: the quit did not stop the queue", started)
	}
	if n := countKind(got, EvLoopEnd); n == 0 {
		t.Fatal("the loop that was draining never reported its end")
	}
	if pending := r.pendingQueue(); len(pending) != 0 {
		t.Fatalf("%v is still queued: a graceful quit has no successor to hand it to", pending)
	}
}

// Untracked files are not what --jobs objects to: a review works from a
// commit, so a file git never heard of is not work it would miss, and it
// cannot collide with a merge that does not create that path. Refusing to run
// over someone's scratch script is a dead end, since the commit step stages
// tracked files only and would leave it there forever.
func TestUntrackedFilesDoNotBlockWorktreeMode(t *testing.T) {
	repo := testRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "pollbench.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)
	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Jobs = 2

	bus := NewBus()
	drain(bus)
	defer bus.Close()
	if _, err := New(context.Background(), cfg, bus); err != nil {
		t.Fatalf("an untracked file blocked worktree mode: %v", err)
	}

	// A tracked modification still does, because that work would be invisible.
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), cfg, bus); !errors.Is(err, ErrDirtyTree) {
		t.Fatalf("uncommitted tracked work must still block --jobs, got %v", err)
	}
}

func TestCommitStepTimeout(t *testing.T) {
	for _, tt := range []struct {
		name    string
		timeout time.Duration
		want    time.Duration
	}{
		{"unlimited", 0, commitTimeout},
		{"shorter", time.Minute, time.Minute},
		{"equal", commitTimeout, commitTimeout},
		{"longer", time.Hour, commitTimeout},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := testRepo(t)
			if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			bin := fakeAgent(t, t.TempDir(), "agy", `printf '%s\n' "$@" > commit-args
exit 1`)
			cfg := baseConfig(t, repo, prompt.Set{}, []string{"a-review"}, bin)
			cfg.Agents = []agent.Spec{{Tool: "agy"}}
			cfg.Bin = map[string]string{"agy": bin}
			cfg.Timeout = tt.timeout
			bus := NewBus()
			defer bus.Close()
			r, err := New(t.Context(), cfg, bus)
			if err != nil {
				t.Fatal(err)
			}
			r.runCommitStep(t.Context())
			args, err := os.ReadFile(filepath.Join(repo, "commit-args"))
			if err != nil {
				t.Fatal(err)
			}
			if want := "--print-timeout\n" + tt.want.String() + "\n"; !strings.Contains(string(args), want) {
				t.Fatalf("commit command missing timeout %s: %s", tt.want, args)
			}
		})
	}
}

// The offer gauntlet makes when --jobs meets a dirty tree: hand it to an
// agent, and report whether the tree actually ended up clean, since the agent
// saying so is not the same as git saying so.
func TestCommitNowReportsWhatGitSees(t *testing.T) {
	repo := testRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	committer := fakeAgent(t, t.TempDir(), "claude", `
git add -A
git -c user.name=t -c user.email=t@e commit -qm "work" >/dev/null 2>&1`)

	err := CommitNow(context.Background(), CommitOpts{
		Dir: repo, Agent: agent.Spec{Tool: "claude"},
		Bin: map[string]string{"claude": committer}, Timeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("the tree was committed, so this should succeed: %v", err)
	}

	// An agent that exits happily without committing is a failure, not a
	// success: the run that follows needs the tracked work committed, not the
	// claim that it is.
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	liar := fakeAgent(t, t.TempDir(), "claude", `echo "committed everything, honest"`)
	err = CommitNow(context.Background(), CommitOpts{
		Dir: repo, Agent: agent.Spec{Tool: "claude"},
		Bin: map[string]string{"claude": liar}, Timeout: 30 * time.Second,
	})
	if err == nil {
		t.Fatal("a tree still dirty after the commit step must be reported as such")
	}
}

// A commit step that fails says why. The agent states the reason on its last
// line and nowhere else, and the returned error is what reaches the caller's
// exit status, so an error carrying only an exit number leaves the operator
// with nothing to act on.
func TestCommitNowFailureNamesWhyTheAgentStopped(t *testing.T) {
	repo := testRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "new.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A caller with no Out (a redirect, or the TUI, which routes through the
	// bus) must still get the reason.
	quota := fakeAgent(t, t.TempDir(), "claude", `echo "usage limit reached, try again later" >&2; exit 1`)
	err := CommitNow(context.Background(), CommitOpts{
		Dir: repo, Agent: agent.Spec{Tool: "claude"},
		Bin: map[string]string{"claude": quota}, Timeout: 30 * time.Second,
	})
	if err == nil {
		t.Fatal("a commit step that exited 1 must fail")
	}
	if !strings.Contains(err.Error(), "usage limit reached") {
		t.Fatalf("error %q does not carry the agent's own reason", err)
	}
}

// What a run writes into a project's history is the project's, not this
// tool's. No commit subject, author, or merge message a run writes may name
// this tool, the review pass, or the automation behind it. This test is the
// guard: it fails if a run writes a subject like "X-review: automated
// review fixes", an author crediting the tool, or a merge node naming the
// run that produced it.
func TestRunLeavesNoTraceOfItselfInTheHistory(t *testing.T) {
	repo := testRepo(t)
	before := gitOut(t, repo, "rev-parse", "HEAD")
	set, _ := promptSet(t, "sec-review", "doc-review", "perf-review")
	// Each review touches its own file, so all three land, and prints the
	// subject the protocol asks for.
	bin := fakeAgent(t, t.TempDir(), "claude", `
name=$(echo "$*" | grep -o '[a-z]*-review' | head -1)
echo "package x" > "${name}.go"
echo "PATH: ${name}.go: new"
echo "SUBJECT: feat(${name}): add the ${name} helper"
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"sec-review", "doc-review", "perf-review"}, bin)
	cfg.Jobs = 3
	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(context.Background())
	bus.Close()

	log := gitOut(t, repo, "log", "--format=%an <%ae>%n%B", before+"..HEAD")
	if log == "" {
		t.Fatal("nothing landed, so this proves nothing")
	}
	for _, banned := range []string{
		"gauntlet", "automated review fixes", "from gauntlet run", "Merge ",
		"apply review findings",
	} {
		if strings.Contains(log, banned) {
			t.Fatalf("%q reached the project's history:\n%s", banned, log)
		}
	}
	// The repository's own identity signs the commits, the same as a commit
	// typed by hand.
	for line := range strings.SplitSeq(gitOut(t, repo, "log", "--format=%an <%ae>", before+"..HEAD"), "\n") {
		if line != "test <test@example.invalid>" {
			t.Fatalf("commit authored by %q, want the repository's configured identity", line)
		}
	}
	// And the subjects are the reviews' own, in conventional form.
	subjects := gitOut(t, repo, "log", "--format=%s", before+"..HEAD")
	for _, want := range []string{"feat(sec-review)", "feat(doc-review)", "feat(perf-review)"} {
		if !strings.Contains(subjects, want) {
			t.Fatalf("missing %q in:\n%s", want, subjects)
		}
	}
	// One commit per review, and no merge nodes at all.
	if n := len(strings.Split(strings.TrimSpace(subjects), "\n")); n != 3 {
		t.Fatalf("%d commits for 3 reviews:\n%s", n, subjects)
	}
	if merges := gitOut(t, repo, "log", "--merges", "--format=%h", before+"..HEAD"); merges != "" {
		t.Fatalf("merge commits reached the history: %s", merges)
	}
}

// A review that skips SUBJECT: still has to leave a commit that names the
// files it touched, not a placeholder about the review itself.
func TestCommitWithoutSubjectNamesTheFiles(t *testing.T) {
	repo := testRepo(t)
	before := gitOut(t, repo, "rev-parse", "HEAD")
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "package x" > helper.go
echo "PATH: helper.go: new"
echo "RESULT: changed=1"`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.Jobs = 2
	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(context.Background())
	bus.Close()

	subjects := gitOut(t, repo, "log", "--format=%s", before+"..HEAD")
	if !strings.Contains(subjects, "helper.go") {
		t.Fatalf("subject does not name the file:\n%s", subjects)
	}
	if strings.Contains(subjects, "apply review findings") || strings.Contains(subjects, "sec-review") {
		t.Fatalf("the review leaked into the subject:\n%s", subjects)
	}
}

// A killed run leaves its lock file behind, note and all. The flock died with
// it, so the note describes nothing: taking the lock clears it rather than
// letting a dead run keep answering for the directory.
func TestAcquireClearsAStaleNote(t *testing.T) {
	dir := t.TempDir()
	path := LockPath(dir)
	if err := os.WriteFile(path, []byte("gauntlet dev (pid 1, run old): sec-review (claude)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := Acquire(path)
	if err != nil {
		t.Fatalf("a stale lock file must not block a new run: %v", err)
	}
	defer lock.Release()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(body) != 0 {
		t.Fatalf("the dead run's note survived: %q", body)
	}
}

// outcomes counts the reviews as a reader of events does.
func outcomes(events []Event) Counts {
	var c Counts
	for _, ev := range events {
		switch {
		case ev.Kind == EvReviewEnd:
			c.tally(Result{Status: ev.Status, unstarted: ev.NeverStarted()})
		case ev.NotLanded():
			c.OK--
			c.tally(Result{Status: ev.Status})
		}
	}
	return c
}

func countKind(events []Event, kind Kind) int {
	n := 0
	for _, ev := range events {
		if ev.Kind == kind {
			n++
		}
	}
	return n
}

// gitRun runs one git command in a test repository, failing the test if it
// does not succeed.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// assertMerged checks that a run reported a successful merge of branch onto
// the bus, which is the only record a caller has that the merge step ran.
func assertMerged(t *testing.T, got []Event, branch string) {
	t.Helper()
	for _, ev := range got {
		if ev.Kind == EvMerge && ev.Branch == branch && ev.Status == StatusOK {
			return
		}
	}
	t.Fatalf("the merge of %s was not reported on the bus", branch)
}

// softStopHandsOverTheLoop requests a stop partway through a loop and checks
// the handoff: in-flight agents finish undisturbed, exactly what did not run
// stays pending, and a successor seeded with that queue runs it and counts
// the resumed loop as complete.
func softStopHandsOverTheLoop(t *testing.T, jobs int, agentScript string) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review", "d-review")
	bin := fakeAgent(t, t.TempDir(), "claude", agentScript)

	reviews := []string{"a-review", "b-review", "c-review", "d-review"}
	cfg := baseConfig(t, repo, set, reviews, bin)
	cfg.Jobs = jobs
	cfg.MaxLoops = 1

	bus := NewBus()
	drain(bus)
	first, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	// Stop after the first review has ended, so the handover provably carries
	// at least one finished review; a timer races the agents instead.
	onFirstEvent(bus, EvReviewEnd, first.RequestStop)
	first.Run(context.Background())
	bus.Close()

	done := first.Stats().Counts().Total()
	pending := first.pendingQueue()
	if done == 0 || done == len(reviews) {
		t.Fatalf("test needs a partial loop: %d done", done)
	}
	if len(pending) != len(reviews)-done {
		t.Fatalf("pending %v does not match %d finished reviews", pending, done)
	}
	if loops := first.Loops(); loops != 0 {
		t.Fatalf("partial loop counted as complete: %d", loops)
	}
	// Nothing was killed: a soft stop lets in-flight agents finish.
	if c := first.Stats().Counts(); c.Interrupted != 0 || c.Failures() != 0 {
		t.Fatalf("soft stop disturbed a review: %+v", c)
	}

	// The successor picks up exactly what was left, and finishes the loop.
	bus2 := NewBus()
	drain(bus2)
	cfg2 := cfg
	cfg2.ResumeQueue = pending
	second, err := New(context.Background(), cfg2, bus2)
	if err != nil {
		t.Fatal(err)
	}
	second.Run(context.Background())
	bus2.Close()

	var ran []string
	for _, r := range second.Stats().Results() {
		ran = append(ran, r.Review)
	}
	slices.Sort(ran)
	want := append([]string(nil), pending...)
	slices.Sort(want)
	if strings.Join(ran, ",") != strings.Join(want, ",") {
		t.Fatalf("successor ran %v, want exactly the pending %v", ran, want)
	}
	if second.Loops() != 1 {
		t.Fatalf("the resumed loop should count as complete, got %d", second.Loops())
	}
}

func TestSoftStopHandsOverTheRestOfTheLoop(t *testing.T) {
	softStopHandsOverTheLoop(t, 0, `echo "RESULT: no-changes"; sleep 0.4`)
}

// The parallel twin of TestSoftStopHandsOverTheRestOfTheLoop. With more
// reviews than lanes, whatever never got a lane must still be pending after a
// soft stop: a dispatch loop that empties the queue up front would run the
// whole loop behind the stop and hand the successor nothing.
func TestSoftStopInParallelModeHandsOverTheQueue(t *testing.T) {
	softStopHandsOverTheLoop(t, 2, `echo "RESULT: no-changes"; sleep 1.2`)
}

func TestLiveUsageIsReportedWhileTheAgentRuns(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	// An agent that streams growing cumulative usage, as several CLIs do.
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo 'thinking'
echo '{"usage":{"output_tokens":100}}'
sleep 0.3
echo '{"usage":{"output_tokens":250}}'
sleep 0.3
echo '{"usage":{"output_tokens":900}}'
echo "RESULT: no-changes"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	_, got := runRecorded(t, cfg)

	var usage []int
	var lastEnd int
	for _, ev := range got {
		switch ev.Kind {
		case EvUsage:
			usage = append(usage, ev.Tokens)
		case EvReviewEnd:
			lastEnd = ev.Tokens
		}
	}
	if len(usage) < 3 {
		t.Fatalf("want a usage event per growth step, got %v", usage)
	}
	for i := 1; i < len(usage); i++ {
		if usage[i] <= usage[i-1] {
			t.Fatalf("usage must only grow: %v", usage)
		}
	}
	if usage[len(usage)-1] != 900 || lastEnd != 900 {
		t.Fatalf("final usage %v, review end %d, want 900", usage, lastEnd)
	}
}

// holdAfterCancel is a transcript reader that publishes after the agent is
// gone, once the test unblocks it. It reproduces the race where review_end
// goes out while Run is still in flight and the tick lands on the next
// review sharing that agent lane.
type holdAfterCancel struct {
	cancelled chan struct{}
	release   chan struct{}
}

func (h holdAfterCancel) Run(ctx context.Context, onChange func(output, thinking int)) {
	<-ctx.Done()
	close(h.cancelled)
	<-h.release
	onChange(999, 0)
}

func (holdAfterCancel) Final() (int, int) { return 0, 0 }

func TestTranscriptWatcherJoinsBeforeReviewEnd(t *testing.T) {
	cancelled := make(chan struct{})
	release := make(chan struct{})
	setOpenTranscript(func(string, string, time.Time) transcriptReader {
		return holdAfterCancel{cancelled: cancelled, release: release}
	})
	t.Cleanup(func() { setOpenTranscript(newTranscriptReader) })

	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"`)
	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)

	bus := NewBus()
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	go func() {
		r.Run(context.Background())
		bus.Close()
		close(finished)
	}()

	select {
	case <-cancelled:
	case <-time.After(15 * time.Second):
		t.Fatal("watcher never saw the agent finish")
	}
	select {
	case <-finished:
		t.Fatal("review ended while the watcher was still running")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)

	select {
	case <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("run stuck after the watcher was released")
	}

	var sawTick, sawEnd bool
	for _, ev := range <-done {
		switch ev.Kind {
		case EvUsage:
			if sawEnd {
				t.Fatalf("usage after review_end: %+v", ev)
			}
			if ev.Tokens == 999 {
				sawTick = true
			}
		case EvReviewEnd:
			sawEnd = true
		}
	}
	if !sawTick {
		t.Fatal("watcher tick never published")
	}
	if !sawEnd {
		t.Fatal("missing review_end")
	}
}

func TestNoUsageEventsWhenAgentReportsNone(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "no numbers here"; echo "RESULT: no-changes"`)

	r, got := runRecorded(t, baseConfig(t, repo, set, []string{"a-review"}, bin))

	for _, ev := range got {
		if ev.Kind == EvUsage {
			t.Fatalf("invented usage for an agent that reported none: %+v", ev)
		}
	}
	if got := r.Stats().Results()[0].Tokens; got != 0 {
		t.Fatalf("tokens should stay zero, got %d", got)
	}
}

func TestCancelDuringParallelLeavesNoWorktrees(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review", "b-review", "c-review", "d-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "working"; sleep 10`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review", "d-review"}, bin)
	cfg.Jobs = 3

	bus := NewBus()
	drain(bus)
	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel while worktrees are live: a timer could fire before any review
	// began, where the cleanup contract passes over an untouched repo.
	onFirstEvent(bus, EvReviewStart, cancel)
	r.Run(ctx)
	bus.Close()

	// Interrupting mid-flight must not leave checkouts, branches, or a
	// half-merged tree behind: the next run has to start from a sane repo.
	if entries, err := os.ReadDir(repo); err != nil {
		t.Fatalf("reading the reviewed tree back: %v", err)
	} else {
		for _, e := range entries {
			if e.Name() == ".gauntlet" {
				t.Error("worktree root survived the cancel")
			}
		}
	}
	if out := gitOut(t, repo, "worktree", "list"); strings.Count(out, "\n") != 0 {
		t.Errorf("stray worktrees registered:\n%s", out)
	}
	if out := gitOut(t, repo, "branch", "--list", "gauntlet/*"); out != "" {
		t.Errorf("stray branches left behind:\n%s", out)
	}
	if out := gitOut(t, repo, "status", "--porcelain"); out != "" {
		t.Errorf("tree left dirty:\n%s", out)
	}
}

// testCancelAccounting cancels mid-flight with the given lane count while an
// agent that never finishes runs, then checks every dispatched review is
// accounted for: the lanes that were running are interrupted, and reviews
// still queued behind the semaphore are recorded as interrupted or failed
// per mayFail rather than vanishing from the stats, the summary, and any
// reload handoff.
func testCancelAccounting(t *testing.T, jobs int, mayFail bool) {
	repo := testRepo(t)
	names := []string{"a-review", "b-review", "c-review", "d-review", "e-review"}
	set, _ := promptSet(t, names...)
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "working"; sleep 10`)

	cfg := baseConfig(t, repo, set, names, bin)
	cfg.Jobs = jobs
	cfg.Seed = 1

	bus := NewBus()
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel with lanes busy and a queue behind them; firing from a timer
	// could land before dispatch began and leave nothing to account for.
	onFirstEvent(bus, EvReviewStart, cancel)
	r.Run(ctx)
	bus.Close()

	results := r.Stats().Results()
	got := map[string]Result{}
	for _, res := range results {
		if prev, dup := got[res.Review]; dup {
			t.Fatalf("review %s recorded twice (%s and %s)", res.Review, prev.Status, res.Status)
		}
		got[res.Review] = res
		valid := false
		switch res.Status {
		case StatusInterrupted:
			valid = true
		case StatusFail:
			valid = mayFail
		}
		if !valid {
			statuses := "interrupted"
			if mayFail {
				statuses = "interrupted or fail"
			}
			t.Errorf("review %s recorded as %s after cancel, want %s",
				res.Review, res.Status, statuses)
		}
	}
	for _, name := range names {
		if _, ok := got[name]; !ok {
			t.Errorf("review %s vanished: no result was recorded for it", name)
		}
	}

	started, published := map[string]bool{}, map[string]bool{}
	neverStarted := 0
	for _, ev := range <-done {
		switch ev.Kind {
		case EvReviewStart:
			started[ev.Review] = true
		case EvReviewEnd:
			published[ev.Review] = true
			if want := ev.Status == StatusInterrupted && !started[ev.Review]; ev.NeverStarted() != want {
				t.Errorf("review %s: NeverStarted = %t, want %t", ev.Review, ev.NeverStarted(), want)
			} else if want {
				neverStarted++
			}
		}
	}
	for _, name := range names {
		if !published[name] {
			t.Errorf("review %s has no review_end event: its outcome was never published", name)
		}
	}
	if got := r.Stats().Counts().NotStarted; got != neverStarted || got == 0 {
		t.Errorf("counts say %d reviews never started, the events %d", got, neverStarted)
	}
}

func TestCancelRecordsQueuedReviews(t *testing.T) {
	testCancelAccounting(t, 2, true)
}

// TestCancelRecordsQueuedReviewsSequential pins the same accounting for the
// sequential loop, where a queued review may only ever record as interrupted:
// an interrupt strands every review still queued behind the one that was
// running, and each must survive in the stats, the summary, and any journal
// replay.
func TestCancelRecordsQueuedReviewsSequential(t *testing.T) {
	testCancelAccounting(t, 1, false)
}

// TestFailedWorktreeAddReportsAndKeepsRepo pins two contracts for a lane
// whose checkout cannot be cut. In loaded runs that is usually a cancel
// racing the `git worktree add`; any cause must end the same way: the repo is
// left as it was found, and the review's outcome reaches the event stream
// rather than vanishing from it while the stats still carry it.
func TestFailedWorktreeAddReportsAndKeepsRepo(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "working"; sleep 10`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Jobs = 2
	cfg.Seed = 1

	// Squat on the review branch name for every lane so the review is
	// refused regardless of which lane pulls it from the queue.
	tree := gitOut(t, repo, "rev-parse", "HEAD^{tree}")
	squat := gitOut(t, repo, "commit-tree", tree, "-p", "HEAD", "-m", "squat")
	for i := range cfg.Jobs {
		name := fmt.Sprintf("gauntlet/test-l1-lane%d-00/a-review", i)
		gitOut(t, repo, "branch", name, squat)
	}

	bus := NewBus()
	events := bus.Subscribe(256)
	done := make(chan []Event, 1)
	go collect(events, done)

	r, err := New(context.Background(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(context.Background())
	bus.Close()

	results := r.Stats().Results()
	if len(results) != 1 || results[0].Status != StatusFail || results[0].ExitCode != -1 {
		t.Fatalf("failed add recorded as %+v, want one failed result with exit -1", results)
	}
	// Non-empty Detail passes when the error is the wrong one: a failed add
	// that reported a generic failure (or the lane's log line) instead of
	// naming the squatted branch would leave an operator with nothing to
	// delete. The Detail must name a lane branch the test squatted on.
	if results[0].Detail == "" || !strings.Contains(results[0].Detail, "gauntlet/test-l1-lane") {
		t.Fatalf("failed add Detail = %q, want it to name the squatted lane branch", results[0].Detail)
	}

	var ends []Event
	for _, ev := range <-done {
		if ev.Kind == EvReviewEnd && ev.Review == "a-review" {
			ends = append(ends, ev)
		}
	}
	if len(ends) != 1 || ends[0].Status != StatusFail {
		t.Fatalf("a failed add published %d review_end events (%+v), want exactly one failed",
			len(ends), ends)
	}
	if ends[0].ExitCode == nil || *ends[0].ExitCode != -1 {
		t.Fatalf("failed review_end exit %+v, want -1", ends[0].ExitCode)
	}
	// publishReviewEnd copies Detail into Text, so the journal line must
	// carry the same branch-naming error the stats recorded. Empty-or-not
	// passes if Text is filled from anywhere else.
	if ends[0].Text != results[0].Detail {
		t.Fatalf("failed review_end Text = %q, want the result Detail %q", ends[0].Text, results[0].Detail)
	}

	// Every squatting branch keeps its commit: a failed review must not
	// take out a branch it did not create.
	for i := range cfg.Jobs {
		name := fmt.Sprintf("gauntlet/test-l1-lane%d-00/a-review", i)
		if tip := gitOut(t, repo, "rev-parse", name); tip != squat {
			t.Fatalf("squatting branch %s moved: %s, want %s", name, tip, squat)
		}
	}
	if out := gitOut(t, repo, "worktree", "list"); strings.Count(out, "\n") != 0 {
		t.Errorf("checkouts appeared:\n%s", out)
	}
}

// TestUnstartedReviewsPublishReviewEnd pins the journal contract for a review
// that never launched: unknown name, unreadable prompt, and a command line
// that cannot be built all publish review_end, matching the stats, instead of
// vanishing from the event stream.
func TestUnstartedReviewsPublishReviewEnd(t *testing.T) {
	repo := testRepo(t)
	bin := fakeAgent(t, t.TempDir(), "claude", `echo ok`)

	t.Run("unknown name", func(t *testing.T) {
		set, _ := promptSet(t, "sec-review")
		cfg := baseConfig(t, repo, set, []string{"ghost-review"}, bin)
		r, got := runRecorded(t, cfg)
		assertUnstartedEnd(t, r, got, "ghost-review", StatusFail, "unknown name")
	})

	t.Run("unreadable prompt", func(t *testing.T) {
		set, dir := promptSet(t, "sec-review")
		path := filepath.Join(dir, "sec-review.md")
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
		r, got := runRecorded(t, cfg)
		assertUnstartedEnd(t, r, got, "sec-review", StatusFail, "not a regular file")
	})

	t.Run("unbuildable command", func(t *testing.T) {
		dir := t.TempDir()
		// Past the single-argument exec limit, so BuildCmd refuses before
		// launch instead of failing with E2BIG on every agent.
		big := strings.Repeat("x", 130<<10)
		if err := os.WriteFile(filepath.Join(dir, "sec-review.md"),
			[]byte("Your goal is to test.\n"+big), 0o644); err != nil {
			t.Fatal(err)
		}
		set, _, err := Discover(t, dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
		r, got := runRecorded(t, cfg)
		assertUnstartedEnd(t, r, got, "sec-review", StatusFail, "exec limit")
	})
}

func assertUnstartedEnd(t *testing.T, r *Runner, events []Event, review string, status Status, wantText string) {
	t.Helper()
	results := r.Stats().Results()
	if len(results) != 1 || results[0].Review != review || results[0].Status != status {
		t.Fatalf("stats: %+v, want one %s %s", results, review, status)
	}
	if results[0].ExitCode != -1 {
		t.Fatalf("stats exit %d, want -1", results[0].ExitCode)
	}
	if !strings.Contains(results[0].Detail, wantText) {
		t.Fatalf("stats Detail %q, want substring %q", results[0].Detail, wantText)
	}
	var ends []Event
	for _, ev := range events {
		if ev.Kind == EvReviewEnd && ev.Review == review {
			ends = append(ends, ev)
		}
	}
	if len(ends) != 1 || ends[0].Status != status {
		t.Fatalf("review_end: %+v, want one %s", ends, status)
	}
	if ends[0].ExitCode == nil || *ends[0].ExitCode != -1 {
		t.Fatalf("review_end exit %+v, want -1", ends[0].ExitCode)
	}
	if !strings.Contains(ends[0].Text, wantText) {
		t.Fatalf("review_end Text %q, want substring %q", ends[0].Text, wantText)
	}
}

// readTree reads one file from a checkout.
func readTree(t *testing.T, dir, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// A merged review's line counts ride on the merge event, measured against the
// review's own commit. They must appear exactly when they were measured: the
// journal turns a missing count into "changed nothing", so the event may
// fabricate neither.
func TestMergedEventCarriesTheMeasuredLines(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "one
two
three" > added.txt
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review"}, bin)
	cfg.Jobs = 2

	_, got := runRecorded(t, cfg)

	var merged *Event
	for i := range got {
		if got[i].Kind == EvMerge && got[i].Status == StatusOK {
			merged = &got[i]
		}
	}
	if merged == nil {
		t.Fatal("no successful merge event was published")
	}
	if merged.Ins == nil || merged.Del == nil {
		t.Fatal("a merged review with a measured diff published no line counts")
	}
	if *merged.Ins != 3 || *merged.Del != 0 {
		t.Fatalf("merge event = +%d/-%d, want +3/-0", *merged.Ins, *merged.Del)
	}
}

// A fallback to another agent is the next attempt, not a new sequence. The
// journal has to be able to pair every review_end with the review_start it
// closes, which it cannot when the count restarts at one.
func TestFallbackContinuesTheAttemptSequence(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	dir := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT: no-changes"
exit 1`)
	cfg := baseConfig(t, dir, set, []string{"sec-review"}, bin)
	cfg.Agents = []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	cfg.Bin["codex"] = bin
	cfg.Retries = 0

	_, events := runRecorded(t, cfg)

	var starts, ends []Event
	for _, ev := range events {
		switch ev.Kind {
		case EvReviewStart:
			starts = append(starts, ev)
		case EvReviewEnd:
			ends = append(ends, ev)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("started %d attempts, want 2", len(starts))
	}
	if starts[0].Attempt != 1 || starts[1].Attempt != 2 {
		t.Errorf("attempts = %d, %d, want 1, 2", starts[0].Attempt, starts[1].Attempt)
	}
	if len(ends) != 1 {
		t.Fatalf("recorded %d endings, want 1", len(ends))
	}
	if ends[0].Attempt != starts[1].Attempt {
		t.Errorf("ending carries attempt %d, want the last start's %d",
			ends[0].Attempt, starts[1].Attempt)
	}
}

// docs/RUNS.md tells anyone reading a journal that one review_start is
// published per attempt, the attempt that decides the review publishes the
// review_end naming it, and a superseded attempt has a start with no end. A
// retry on the same agent is that shape, and the fallback above is the other
// one, so the documented rule is pinned here for the same-agent case.
func TestRetriedAttemptPublishesASupersededStart(t *testing.T) {
	oldDelay, oldMax := retryDelays()
	setRetryDelays(time.Millisecond, oldMax)
	t.Cleanup(func() { setRetryDelays(oldDelay, oldMax) })

	dir := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	marker := filepath.Join(t.TempDir(), "failed-once")
	bin := fakeAgent(t, t.TempDir(), "claude", `if [ -e `+marker+` ]; then
	echo "RESULT: no-changes"
	exit 0
fi
touch `+marker+`
exit 1`)
	cfg := baseConfig(t, dir, set, []string{"sec-review"}, bin)
	cfg.Retries = 1

	r, events := runRecorded(t, cfg)

	var starts, ends []Event
	for _, ev := range events {
		switch ev.Kind {
		case EvReviewStart:
			starts = append(starts, ev)
		case EvReviewEnd:
			ends = append(ends, ev)
		}
	}
	if len(starts) != 2 {
		t.Fatalf("started %d attempts, want 2", len(starts))
	}
	if len(ends) != 1 {
		t.Fatalf("recorded %d endings, want 1: a superseded attempt publishes a start only", len(ends))
	}
	if ends[0].Attempt != 2 || starts[0].Attempt != 1 {
		t.Errorf("attempts are %d then %d, want 1 then 2", starts[0].Attempt, ends[0].Attempt)
	}
	if ends[0].PromptSHA == "" || ends[0].PromptSHA != starts[1].PromptSHA {
		t.Errorf("ending carries prompt %q, want the last start's %q", ends[0].PromptSHA, starts[1].PromptSHA)
	}
	if c := r.Stats().Counts(); c.Failures() != 0 {
		t.Errorf("counts after a successful retry: %+v", c)
	}
}

// A run's wall clock bounds how long it may take, not what the provider
// charges: an agent that stalls can spend a whole timeout's tokens in seconds.
// --token-budget is the other bound, and it has to stop the schedule rather
// than only report, so a loop of expensive reviews cannot run away.
func TestTokenBudgetStopsTheSchedule(t *testing.T) {
	for _, tc := range []struct {
		name    string
		budget  int
		started int
	}{
		{name: "unlimited", budget: 0, started: 3},
		{name: "after the first pair", budget: 1500, started: 2},
		{name: "before the first", budget: 500, started: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := testRepo(t)
			set, _ := promptSet(t, "a-review", "b-review", "c-review")
			bin := fakeAgent(t, t.TempDir(), "chatty", `echo "Total tokens: 1000"`)
			cfg := baseConfig(t, dir, set, []string{"a-review", "b-review", "c-review"}, bin)
			cfg.TokenBudget = tc.budget

			r, events := runRecorded(t, cfg)
			if n := countKind(events, EvReviewStart); n != tc.started {
				t.Fatalf("started %d reviews, want %d", n, tc.started)
			}
			if c := r.Stats().Counts(); c.OK != tc.started {
				t.Fatalf("counts: %+v, want %d ok", c, tc.started)
			}
			if tc.budget == 0 {
				return
			}
			// The review that crossed the ceiling still finished, and the
			// merge step still ran: the budget stops what starts next.
			for _, ev := range events {
				if ev.Kind == EvLog && strings.Contains(ev.Text, "Token budget exhausted") {
					return
				}
			}
			t.Fatal("the run did not say the token budget was exhausted")
		})
	}
}

// One process runs one runner per directory, and --token-budget is a ceiling
// on what the run spends, not on what one tree spends. The runners share one
// tally, so the second directory starts nothing once the first has spent it,
// rather than each getting the whole budget.
func TestTokenBudgetIsSharedAcrossDirectories(t *testing.T) {
	set, _ := promptSet(t, "a-review", "b-review")
	bin := fakeAgent(t, t.TempDir(), "chatty", `echo "Total tokens: 1000"`)
	var shared Tokens
	var started []int
	for _, dir := range []string{testRepo(t), testRepo(t)} {
		cfg := baseConfig(t, dir, set, []string{"a-review", "b-review"}, bin)
		cfg.TokenBudget = 1500
		cfg.RunTokens = &shared
		started = append(started, countKind(mustRecord(t, cfg), EvReviewStart))
	}
	// The first directory spends 2000 of 1500 and stops. Read per directory,
	// each would have run both of its reviews: four agent launches under a
	// ceiling that allows two.
	if started[0] != 2 || started[1] != 0 {
		t.Fatalf("started %d and %d reviews, want 2 and 0", started[0], started[1])
	}
	if got := shared.Total(); got != 2000 {
		t.Fatalf("run tally = %d tokens, want 2000", got)
	}
}

// mustRecord runs cfg and returns the events it published.
func mustRecord(t *testing.T, cfg Config) []Event {
	t.Helper()
	_, events := runRecorded(t, cfg)
	return events
}

// The budget stops what starts next, not what already ran: the reviews before
// it committed, so the loop's commit and merge steps still run and their work
// still lands.
func TestTokenBudgetStillCommitsAndMerges(t *testing.T) {
	repo := testRepo(t)
	gitRun(t, repo, "branch", "main-line")
	gitRun(t, repo, "checkout", "-q", "-b", "work")
	set, _ := promptSet(t, "a-review", "b-review", "c-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `
echo "Total tokens: 1000"
echo "// touched" >> main.go
git add -A
git -c user.name=t -c user.email=t@e commit -qm "review work" >/dev/null 2>&1
echo "RESULT: changed=1"`)

	cfg := baseConfig(t, repo, set, []string{"a-review", "b-review", "c-review"}, bin)
	cfg.Commit, cfg.MergeInto = true, "main-line"
	cfg.TokenBudget = 1500
	_, got := runRecorded(t, cfg)

	if n := countKind(got, EvReviewStart); n != 2 {
		t.Fatalf("started %d reviews, want the 2 the budget allowed", n)
	}
	if !strings.Contains(gitOut(t, repo, "log", "--oneline", "main-line"), "review work") {
		t.Fatalf("the merge step did not run after the budget tripped:\n%s",
			gitOut(t, repo, "log", "--oneline", "--all"))
	}
	assertMerged(t, got, "main-line")
}

// A command that would not build is a pure function of the prompt and the
// spec: building it again on the same agent fails the same way, and the wait
// before each try only makes the failure slower. The fallback still runs,
// because a prompt over one CLI's argument limit fits another's.
func TestBuildFailureGoesStraightToTheFallbackAgent(t *testing.T) {
	dir := testRepo(t)
	prompts := t.TempDir()
	body := "Your goal is to test big-review.\n" + strings.Repeat("padding. ", 20000)
	if err := os.WriteFile(filepath.Join(prompts, "big-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _, err := Discover(t, prompts)
	if err != nil {
		t.Fatal(err)
	}
	bin := fakeAgent(t, t.TempDir(), "ok", "echo done")
	cfg := baseConfig(t, dir, set, []string{"big-review"}, bin)
	cfg.Agents = []agent.Spec{{Tool: "claude"}, {Tool: "codex"}}
	cfg.Bin["codex"] = bin
	cfg.Retries = 2

	r, events := runRecorded(t, cfg)
	if n := countKind(events, EvReviewStart); n != 0 {
		t.Fatalf("launched %d attempts for a prompt that does not fit on argv", n)
	}
	var retries []string
	for _, ev := range events {
		if ev.Kind == EvLog && strings.HasPrefix(ev.Text, "Retrying ") {
			retries = append(retries, ev.Text)
		}
	}
	if len(retries) != 1 || !strings.Contains(retries[0], "with another agent") {
		t.Fatalf("retries: %q, want the fallback and nothing else", retries)
	}
	res := r.Stats().Results()
	if len(res) != 1 || res[0].Status != StatusFail {
		t.Fatalf("results: %+v, want one failure", res)
	}
	if res[0].Detail == "" {
		t.Fatal("the failure carried no detail: the operator cannot see why it could not launch")
	}
}

// A second pass over the same directory is the normal case, not an edge case:
// the user reruns the CLI, the loop comes round again, a reload reexecs. With
// an agent whose edit is itself convergent, the repository after two runs has
// to be the repository after one: no second commit for work that is already
// applied, no branch or lane left behind, and a clean tree.
func TestSecondPassOverTheSameDirectoryChangesNothing(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	// The agent adds the line only when it is missing, so what differs between
	// the two passes is the runner's own work, not the agent's.
	bin := fakeAgent(t, t.TempDir(), "claude", `
grep -q marker main.go || echo '// marker' >> main.go
echo "RESULT: $(git diff --stat | tail -1)"`)

	git := func(t *testing.T, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	state := func(t *testing.T) (head, status, diff string) {
		t.Helper()
		return git(t, "rev-parse", "HEAD"),
			git(t, "status", "--porcelain"),
			git(t, "diff")
	}

	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	if r := runQuiet(t, cfg); r.Stats().Counts().OK != 1 {
		t.Fatalf("first pass did not succeed: %+v", r.Stats().Counts())
	}
	firstHead, firstStatus, firstDiff := state(t)

	if r := runQuiet(t, cfg); r.Stats().Counts().OK != 1 {
		t.Fatalf("second pass did not succeed: %+v", r.Stats().Counts())
	}
	secondHead, secondStatus, secondDiff := state(t)
	if secondStatus != firstStatus {
		t.Errorf("second pass changed the working tree:\nfirst:\n%s\nsecond:\n%s",
			firstStatus, secondStatus)
	}
	if secondDiff != firstDiff {
		t.Errorf("second pass applied the review again:\nfirst:\n%s\nsecond:\n%s",
			firstDiff, secondDiff)
	}
	if secondHead != firstHead {
		t.Errorf("a no-op review committed again: %s then %s", firstHead, secondHead)
	}
	if refs := git(t, "for-each-ref", "--format=%(refname)",
		"refs/heads/gauntlet", "refs/heads/review"); refs != "" {
		t.Errorf("a lane or review branch survived the run:\n%s", refs)
	}
}

// A claimer that panics listing or cutting still releases the copies waiting on
// its cut, whose context may never end, and forgets the cut. The panic is not
// swallowed. A nil worktree makes the listing panic.
func TestSplitScopePanicReleasesTheWaitingCopies(t *testing.T) {
	r := &Runner{bus: NewBus(), st: &Stats{}}
	q := laneItem{review: "sec-review", loop: 1, part: 1, parts: 2}
	cut, claimed := r.claimCut(q.splitKey())
	if !claimed {
		t.Fatal("premise broken: the first copy did not claim the cut")
	}
	waiter := make(chan error, 1)
	go func() {
		second := q
		second.part = 2
		// The cut stays claimed until fillCut below, so this copy waits for it
		// whenever it is scheduled, unless it asks after the cut is forgotten,
		// and then it fails to list a directory that does not exist.
		_, err := r.splitScope(context.Background(), &gitx.Worktree{Dir: "/nonexistent"}, second, 0)
		waiter <- err
	}()
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic was swallowed")
			}
		}()
		r.fillCut(context.Background(), nil, q, 0, cut)
	}()
	select {
	case err := <-waiter:
		if err == nil {
			t.Error("a copy got a scope from a cut that panicked")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting copy never woke")
	}
	if cut.err == nil {
		t.Error("the cut records no error for the copies waiting on it")
	}
	if len(r.splits) != 0 {
		t.Fatalf("a failed cut survived: %v", r.splits)
	}
}
