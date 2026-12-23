// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/maci0/gauntlet/internal/selfupdate"
)

// resumeFixture is a repository, three reviews, and a stub claude that logs
// which review each launch was for. Its second launch of a run blocks until
// the release file appears, which is the moment a crash would land.
type resumeFixture struct {
	repo, promptDir, log, started, release string
}

func newResumeFixture(t *testing.T) resumeFixture {
	t.Helper()
	repo, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
	f := resumeFixture{repo: repo, promptDir: t.TempDir()}
	gate := t.TempDir()
	f.log = filepath.Join(gate, "launches")
	f.started = filepath.Join(gate, "started")
	f.release = filepath.Join(gate, "release")
	// Released on the way out too: a test that fails before releasing the
	// blocked launch must not leave its stub agent waiting forever. The stub
	// also stops once the gate directory is gone, since TempDir removes it
	// right after this runs and a 50ms poll can miss the release file.
	t.Cleanup(func() { _ = os.WriteFile(f.release, nil, 0o644) })
	for _, name := range []string{"a-review", "b-review", "c-review"} {
		body := "Your goal is to test " + name + ".\n"
		if err := os.WriteFile(filepath.Join(f.promptDir, name+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	stub := `#!/bin/sh
for r in a-review b-review c-review; do
  case "$*" in *"test $r."*) name=$r ;; esac
done
echo "$name" >> '` + f.log + `'
if [ "$(wc -l < '` + f.log + `')" -eq 2 ] && [ ! -e '` + f.release + `' ]; then
  touch '` + f.started + `'
  while [ ! -e '` + f.release + `' ] && [ -d '` + gate + `' ]; do sleep 0.05; done
fi
echo "RESULT: no-changes"
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

func (f resumeFixture) argv() []string {
	return []string{"--dirs", f.repo, "--agents", "claude", "--prompt-dir", f.promptDir,
		"--once", "--no-sandbox", "--quiet"}
}

func (f resumeFixture) launches(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.log)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(data))
}

// waitForCheckpoint polls until the run has a checkpoint with one recorded
// result and two unfinished reviews: the state at the moment the second
// review's agent is running.
func waitForCheckpoint(t *testing.T) checkpoint {
	t.Helper()
	dir, err := checkpointDir()
	if err != nil {
		t.Fatal(err)
	}
	var cp checkpoint
	waitFor(t, "a checkpoint with one result and two unfinished reviews", func() bool {
		paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		if len(paths) != 1 {
			return false
		}
		got, err := readCheckpoint(paths[0])
		if err != nil {
			return false
		}
		for _, dh := range got.Handoff.Dirs {
			if len(dh.Results) == 1 && len(dh.Pending) == 2 {
				cp = got
				return true
			}
		}
		return false
	})
	return cp
}

// cutOff runs argv in f and leaves behind what a kill during the second review
// would have: the checkpoint, and no index row. SIGKILL cannot be sent to an
// in-process run, so the kill is staged: the checkpoint is copied while the
// review blocks, the run is let finish, and the rest is put back or taken away.
// It returns that checkpoint and the reviews the run launched, in order.
func (f resumeFixture) cutOff(t *testing.T, home string, argv []string) (checkpoint, []string) {
	t.Helper()
	firstDone := make(chan int, 1)
	go func() { firstDone <- run(argv) }()
	waitFor(t, "the second review to start", func() bool {
		_, err := os.Stat(f.started)
		return err == nil
	})
	cp := waitForCheckpoint(t)
	cpPath, err := checkpointPath(cp.Handoff.RunID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(cpPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := <-firstDone; code != exitOK {
		t.Fatalf("the first run exited %d", code)
	}
	if _, err := os.Stat(cpPath); !os.IsNotExist(err) {
		t.Fatalf("a run that ended on its own kept its checkpoint (stat err=%v)", err)
	}
	first := f.launches(t)

	// What the kill would have left.
	if err := os.WriteFile(cpPath, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(home, "index.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.log); err != nil {
		t.Fatal(err)
	}
	return cp, first
}

// resumeInProcess resumes the run with its successor in this process, and
// fails the test unless both end well and launch exactly the reviews the run
// had not finished.
func (f resumeFixture) resumeInProcess(t *testing.T, runID string, first []string) {
	t.Helper()
	successor := -1
	reexec = func(_, statePath string, args []string) error {
		t.Setenv("GAUNTLET_STATE", statePath)
		successor = run(args)
		return nil
	}
	t.Cleanup(func() { reexec = selfupdate.Reexec })
	if code := run([]string{"resume", runID}); code != exitOK || successor != exitOK {
		t.Fatalf("resume exited %d, its successor %d", code, successor)
	}
	second := f.launches(t)
	slices.Sort(second)
	unfinished := slices.Clone(first[1:])
	slices.Sort(unfinished)
	if !slices.Equal(second, unfinished) {
		t.Errorf("resume launched %v, want only the unfinished %v (first run launched %v)", second, unfinished, first)
	}
}

// A run killed while its second review runs leaves a checkpoint; `gauntlet
// resume` continues it under the same run id, launches only the two reviews
// it had not finished, and closes the run with one index row for all three.
func TestResumeContinuesARunCutOffMidReview(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	t.Chdir(t.TempDir())
	f := newResumeFixture(t)
	cp, first := f.cutOff(t, home, f.argv())
	f.resumeInProcess(t, cp.Handoff.RunID, first)
	cpPath, err := checkpointPath(cp.Handoff.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cpPath); !os.IsNotExist(err) {
		t.Errorf("the resumed run kept its checkpoint after finishing (stat err=%v)", err)
	}

	rows := indexRows(t, filepath.Join(home, "index.jsonl"))
	if len(rows) != 1 {
		t.Fatalf("want one index row, got %d: %v", len(rows), rows)
	}
	row := rows[0]
	if row["run_id"] != cp.Handoff.RunID {
		t.Errorf("the resumed run wrote its row under %v, not %s", row["run_id"], cp.Handoff.RunID)
	}
	// json.Number, not float64: a plain decode reads every JSON number as a
	// float64, where a count past 2^53 rounds to a neighbour and an equality
	// against the rounded literal passes on the wrong count (the journal's
	// own reader decodes with UseNumber for the same reason).
	if row["reviews"] != json.Number("3") || row["ok"] != json.Number("3") {
		t.Errorf("the row should count all three reviews as done: reviews=%v ok=%v", row["reviews"], row["ok"])
	}
	// The run's own command line, not this process's: a preset and a run the
	// launcher or the web server composed start with a different one.
	if got, want := fmt.Sprint(row["args"]), fmt.Sprint(journaledArgs(f.argv())); got != want {
		t.Errorf("the row records args %s, want %s", got, want)
	}
}

// A run is resumed from wherever the operator happens to be, and its progress
// is filed under the path of each directory as the run knew it.
func TestResumeFindsTheDirectoryAsTheRunNamedIt(t *testing.T) {
	for _, tc := range []struct {
		name string
		// argv is what the run is started with, after moving the fixture's
		// repository or the working directory.
		argv func(t *testing.T, f *resumeFixture) []string
	}{
		{"started in a symlinked directory", func(t *testing.T, f *resumeFixture) []string {
			link := filepath.Join(t.TempDir(), "link")
			if err := os.Symlink(f.repo, link); err != nil {
				t.Fatal(err)
			}
			t.Chdir(link)
			return f.argv()[2:]
		}},
		{"decomposed directory name", func(t *testing.T, f *resumeFixture) []string {
			decomposed := filepath.Join(t.TempDir(), "cafe\u0301")
			if err := os.Rename(f.repo, decomposed); err != nil {
				t.Fatal(err)
			}
			f.repo = decomposed
			return f.argv()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("GAUNTLET_HOME", home)
			f := newResumeFixture(t)
			cp, first := f.cutOff(t, home, tc.argv(t, &f))
			t.Chdir(t.TempDir())
			f.resumeInProcess(t, cp.Handoff.RunID, first)
		})
	}
}

func indexRows(t *testing.T, path string) []map[string]any {
	t.Helper()
	fh, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	var rows []map[string]any
	sc := bufio.NewScanner(fh)
	// A Summary row carries Args and Dirs, so one line can pass the
	// Scanner's 64 KiB token cap; grow it and check Err, or a long row
	// reads back as zero rows and the count assertions below fail on a
	// missing row instead of on the overflow that hid it.
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var row map[string]any
		// UseNumber keeps counts exact: the default float64 decode rounds
		// integers past 2^53, so the assertions on these rows would compare
		// rounded values instead of the counts the index wrote.
		dec := json.NewDecoder(strings.NewReader(sc.Text()))
		dec.UseNumber()
		if err := dec.Decode(&row); err != nil {
			t.Fatalf("index row %q: %v", sc.Text(), err)
		}
		rows = append(rows, row)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("reading index rows: %v", err)
	}
	return rows
}

func TestResumeListsCheckpointsAndRefusesUnknownRuns(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	dir := t.TempDir()

	code, out := captureFD(t, &os.Stdout, func() int { return run([]string{"resume"}) })
	if code != exitOK || !strings.Contains(out, "No interrupted runs") {
		t.Fatalf("an empty listing exited %d:\n%s", code, out)
	}

	cp := checkpoint{
		Handoff: handoff{RunID: "20261001T015123Z-1a2b", Dirs: map[string]dirHandoff{
			handoffKey(dir): {Loops: 1, Pending: []string{"b-review", "c-review"}},
		}},
		Argv: []string{"--once", "-j", "4"}, Cwd: dir, Updated: time.Now(),
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}
	code, out = captureFD(t, &os.Stdout, func() int { return run([]string{"resume"}) })
	for _, want := range []string{"20261001T015123Z-1a2b", "ready", "2 unfinished", "1 loop done",
		"gauntlet --once -j 4", "gauntlet resume <run-id>"} {
		if !strings.Contains(out, want) {
			t.Errorf("listing lacks %q:\n%s", want, out)
		}
	}
	if code != exitOK {
		t.Errorf("listing exited %d", code)
	}

	code, _ = captureFD(t, &os.Stderr, func() int { return run([]string{"resume", "20261001T000000Z-dead"}) })
	if code != exitUsage {
		t.Errorf("resuming a run with no checkpoint exited %d, want %d", code, exitUsage)
	}
	code, _ = captureFD(t, &os.Stderr, func() int { return run([]string{"resume", "../escape"}) })
	if code != exitUsage {
		t.Errorf("resuming a malformed run id exited %d, want %d", code, exitUsage)
	}
}

// The checkpoint is rewritten after every recorded result and finished loop
// (progress requests coalesce into one waiting write), so saving the same run
// again is the normal case rather than an edge case: a loop that reports a
// result and then finishes saves twice, and a run that resumes and crashes
// again saves once more under the same run id. Each save must leave the state
// directory holding the one file the last save wrote. A write that appended,
// or that left the temp it renames from behind, would put a file beside the
// checkpoint on every tick, and `gauntlet resume` lists whatever ends in .json
// there, so the leftovers would read as interrupted runs to resume.
func TestCheckpointSaveIsIdempotentAcrossRepetitions(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	dir := t.TempDir()
	const runID = "20261001T015123Z-1a2b"

	save := func(loops int) {
		t.Helper()
		if err := saveCheckpoint(checkpoint{
			Handoff: handoff{RunID: runID, Dirs: map[string]dirHandoff{
				handoffKey(dir): {Loops: loops, Pending: []string{"b-review"}},
			}},
			Argv: []string{"--once"}, Cwd: dir, PID: os.Getpid(), Updated: time.Now(),
		}); err != nil {
			t.Fatalf("save %d: %v", loops, err)
		}
	}

	// Repeated saves of a run whose handoff has not advanced: what a stalled
	// run's progress ticks do.
	save(1)
	save(1)
	save(1)

	cpDir, err := checkpointDir()
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(cpDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	if len(names) != 1 || names[0] != runID+".json" {
		t.Fatalf("three saves of one checkpoint left %v, want just %s.json", names, runID)
	}

	// The last save wins rather than the first surviving: a checkpoint a
	// resume would act on has to be the newest progress, not a replay of an
	// earlier one.
	save(4)
	got, err := readCheckpoint(filepath.Join(cpDir, runID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Handoff.RunID != runID {
		t.Fatalf("checkpoint records run %q, want %q", got.Handoff.RunID, runID)
	}
	for d, dh := range got.Handoff.Dirs {
		if dh.Loops != 4 || len(dh.Pending) != 1 {
			t.Fatalf("checkpoint records %s at %+v, want 4 loops and one pending", d, dh)
		}
	}

	// dropCheckpoint runs when a run ends, and a run that ends after a
	// reload leaves the path it dropped once already gone. Twice must be one
	// removal, not an error the run's own exit would report.
	if err := dropCheckpoint(runID); err != nil {
		t.Fatalf("first drop: %v", err)
	}
	if err := dropCheckpoint(runID); err != nil {
		t.Fatalf("a second drop of a dropped checkpoint must succeed, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(cpDir, runID+".json")); !os.IsNotExist(err) {
		t.Fatalf("checkpoint still present after both drops: %v", err)
	}
}

// A directory a live gauntlet holds cannot be resumed into: two agents would
// share the tree.
func TestResumeRefusesARunWhoseDirectoryIsLocked(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	dir := t.TempDir()
	cp := checkpoint{
		Handoff: handoff{RunID: "20261001T015123Z-1a2b", Dirs: map[string]dirHandoff{handoffKey(dir): {}}},
		Cwd:     dir, Updated: time.Now(),
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}
	lock, err := runner.Acquire(runner.LockPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()

	reexec = func(string, string, []string) error {
		t.Fatal("a locked directory must not reach the exec")
		return nil
	}
	t.Cleanup(func() { reexec = selfupdate.Reexec })
	code, stderr := captureFD(t, &os.Stderr, func() int { return run([]string{"resume", "20261001T015123Z-1a2b"}) })
	if code != exitLocked || !strings.Contains(stderr, "a gauntlet is running in") {
		t.Fatalf("exit %d, want %d:\n%s", code, exitLocked, stderr)
	}
	code, _, errOut := runBoth(t, []string{"resume", "--json", "20261001T015123Z-1a2b"})
	if code != exitLocked {
		t.Fatalf("json resume exit %d, want %d\n%s", code, exitLocked, errOut)
	}
	env := errorEnvelope(t, errOut)
	msg, _ := env["message"].(string)
	if env["kind"] != "locked" || !strings.Contains(msg, "a gauntlet is running in") {
		t.Fatalf("envelope %#v\n%s", env, errOut)
	}
}

// A resumed run can be killed before it records anything. The next resume
// must see that one more process ran: lane branches are named after that
// count, and a name the killed process already committed under is refused.
func TestResumeRecordsItsGenerationBeforeTheFirstResult(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	t.Chdir(t.TempDir())
	f := newResumeFixture(t)

	firstDone := make(chan int, 1)
	go func() { firstDone <- run(f.argv()) }()
	launched := func() bool {
		_, err := os.Stat(f.started)
		return err == nil
	}
	waitFor(t, "the first run's second launch", launched)
	cp := waitForCheckpoint(t)
	cpPath, err := checkpointPath(cp.Handoff.RunID)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(cpPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := <-firstDone; code != exitOK {
		t.Fatalf("the first run exited %d", code)
	}

	// What a kill would have left, with the stub set to block the successor's
	// first launch.
	if err := os.WriteFile(cpPath, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.log, []byte("a-review\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{f.release, f.started} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	reexec = func(_, statePath string, args []string) error {
		t.Setenv("GAUNTLET_STATE", statePath)
		if code := run(args); code != exitOK {
			return fmt.Errorf("the successor exited %d", code)
		}
		return nil
	}
	t.Cleanup(func() { reexec = selfupdate.Reexec })
	resumed := make(chan int, 1)
	go func() { resumed <- run([]string{"resume", cp.Handoff.RunID}) }()
	waitFor(t, "the resumed run's first launch", launched)

	reloads := func() int {
		got, err := readCheckpoint(cpPath)
		if err != nil {
			t.Error(err)
		}
		return got.Handoff.Reloads
	}
	for deadline := time.Now().Add(5 * time.Second); reloads() == cp.Handoff.Reloads && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	got, pending := reloads(), 0
	if now, err := readCheckpoint(cpPath); err == nil {
		for _, dh := range now.Handoff.Dirs {
			pending += len(dh.Pending)
		}
	}
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := <-resumed; code != exitOK {
		t.Errorf("resume exited %d", code)
	}
	if got != cp.Handoff.Reloads+1 {
		t.Errorf("the checkpoint counts %d reloads while the resumed run works, want %d", got, cp.Handoff.Reloads+1)
	}
	if pending != 2 {
		t.Errorf("the checkpoint lists %d unfinished reviews, want 2", pending)
	}
}

// The reply is written before the exec, so a dead stdout refuses the resume.
// The handoff saved for the exec goes with it: the checkpoint is what the next
// attempt starts from.
func TestResumeDropsTheHandoffWhenItsReplyCannotBeWritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	dir := t.TempDir()
	t.Chdir(dir)
	const runID = "20261001T015123Z-1a2b"
	if err := saveCheckpoint(checkpoint{
		Handoff: handoff{RunID: runID, Dirs: map[string]dirHandoff{handoffKey(dir): {}}},
		Argv:    []string{"--once"}, Cwd: dir, Updated: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	reexec = func(string, string, []string) error {
		t.Error("resumed without the reply")
		return nil
	}
	t.Cleanup(func() { reexec = selfupdate.Reexec })

	code, stderr := captureStderrFor(t, func() int {
		return cmdResumeAt(&failWriter{}, report.Palette{}, runID, true)
	})
	if code != exitFail || !strings.Contains(stderr, "cannot resume") {
		t.Fatalf("exit code %d, want %d and a reason:\n%s", code, exitFail, stderr)
	}
	left, err := filepath.Glob(filepath.Join(home, "state", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 {
		t.Errorf("the refused resume left its handoff behind: %v", left)
	}
}

// GAUNTLET_HOME is relative to where the command was typed, and a resume
// continues in the run's directory: the handoff and the successor stay in the
// tree the checkpoint came from.
func TestResumeKeepsARelativeStateRoot(t *testing.T) {
	work := t.TempDir()
	dir, here := filepath.Join(work, "deep", "tree"), filepath.Join(work, "here")
	for _, d := range []string{dir, here} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(here)
	t.Setenv("GAUNTLET_HOME", "../state")
	const runID = "20261001T015123Z-1a2b"
	if err := saveCheckpoint(checkpoint{
		Handoff: handoff{RunID: runID, Dirs: map[string]dirHandoff{handoffKey(dir): {}}},
		Argv:    []string{"--once"}, Cwd: dir, Updated: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	var root, handoffDir string
	reexec = func(_, statePath string, _ []string) error {
		root, _ = gauntlethome.Dir()
		handoffDir = filepath.Dir(filepath.Dir(statePath))
		return nil
	}
	t.Cleanup(func() { reexec = selfupdate.Reexec })
	if code := cmdResumeAt(io.Discard, report.Palette{}, runID, false); code != exitOK {
		t.Fatalf("exit code %d, want %d", code, exitOK)
	}
	if want := filepath.Join(work, "state"); root != want || handoffDir != want {
		t.Errorf("the successor's state root is %s and its handoff in %s, want %s", root, handoffDir, want)
	}
}

// The command a run was started with is printed for a reader to copy or
// check, so an argument with a space or a quote in it stays one argument.
func TestResumePrintsTheCommandQuoted(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	dir := t.TempDir()
	t.Chdir(dir)
	const runID = "20261001T015123Z-1a2b"
	argv := []string{"--append-instruction", "don't stop; go on", "--once"}
	if err := saveCheckpoint(checkpoint{
		Handoff: handoff{RunID: runID, Dirs: map[string]dirHandoff{handoffKey(dir): {}}},
		Argv:    argv, Cwd: dir, Updated: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	reexec = func(string, string, []string) error { return nil }
	t.Cleanup(func() { reexec = selfupdate.Reexec })

	const want = `gauntlet --append-instruction 'don'\''t stop; go on' --once` + "\n"
	var list, one strings.Builder
	if code := listCheckpointsAt(&list, report.Palette{}, false); code != exitOK || !strings.Contains(list.String(), want) {
		t.Errorf("exit code %d, want %d and the command quoted:\n%s", code, exitOK, list.String())
	}
	if code := cmdResumeAt(&one, report.Palette{}, runID, false); code != exitOK || !strings.HasSuffix(one.String(), want) {
		t.Errorf("exit code %d, want %d and the command quoted:\n%s", code, exitOK, one.String())
	}
}

// helperStub is an agent that answers the suggest step, the commit step, and
// two reviews. The second review waits for the release file, so a checkpoint
// of the unfinished run can be read.
func helperStub(t *testing.T, f resumeFixture) {
	t.Helper()
	bin := t.TempDir()
	stub := `#!/bin/sh
case "$*" in
"You are a git commit assistant"*|*" You are a git commit assistant"*)
  git add -u && git commit -qm "chore: save the edit"
  echo '{"usage":{"output_tokens":1000}}' ;;
*"You are triaging automated code reviews"*)
  echo '{"usage":{"output_tokens":120}}'
  echo "RELEVANT: a-review: always"
  echo "RELEVANT: b-review: always" ;;
*"test b-review."*)
  while [ ! -e '` + f.release + `' ] && [ -d '` + filepath.Dir(f.release) + `' ]; do sleep 0.05; done
  echo "RESULT: no-changes" ;;
*)
  echo "RESULT: no-changes" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The suggest step and the commit a dirty --jobs tree is offered spend from
// --token-budget before any review runs, and no review's result records them.
// A checkpoint has to, or a resumed run gets that part of the budget back.
func TestCheckpointCarriesWhatTheHelpersSpent(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	f := newResumeFixture(t)
	helperStub(t, f)
	if err := os.WriteFile(filepath.Join(f.repo, "main.go"), []byte("package main\n\nfunc main() { edited() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	done := make(chan int, 1)
	go func() {
		done <- run(append(f.argv(), "--suggest", "--suggest-agent", "claude", "--jobs", "2", "--yes"))
	}()
	dir, err := checkpointDir()
	if err != nil {
		t.Fatal(err)
	}
	var cp checkpoint
	waitFor(t, "a checkpoint of the unfinished run", func() bool {
		paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		if len(paths) != 1 {
			return false
		}
		cp, err = readCheckpoint(paths[0])
		return err == nil
	})
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != exitOK {
		t.Fatalf("the run exited %d", code)
	}
	if got := cp.Handoff.HelperTokens; got != 1120 {
		t.Errorf("the checkpoint carries %d helper tokens, want 120 from the suggest step and 1000 from the commit", got)
	}
}

// Spend that no carried result accounts for still counts against the budget
// after a reload: a helper's, and what a directory with no loops left spent
// outside its reviews.
func TestReloadCountsSpendOutsideTheResults(t *testing.T) {
	for name, spend := range map[string]func(*handoff, *dirHandoff){
		"nothing":              func(*handoff, *dirHandoff) {},
		"helpers":              func(h *handoff, _ *dirHandoff) { h.HelperTokens = 1000 },
		"a directory now done": func(_ *handoff, finished *dirHandoff) { finished.Controls.Settings.OtherTokens = 1000 },
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			t.Chdir(t.TempDir())
			f := newResumeFixture(t)
			if err := os.WriteFile(f.release, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			other, _ := gitRepo(t, "package main\n")
			reviews := []string{"a-review", "b-review"}
			finished := dirHandoff{Loops: 1, Reviews: reviews}
			h := handoff{RunID: "20261001T015123Z-1a2b", StartedAt: time.Now()}
			spend(&h, &finished)
			h.Dirs = map[string]dirHandoff{
				handoffKey(other):  finished,
				handoffKey(f.repo): {Reviews: reviews, Pending: reviews},
			}
			path, err := saveHandoff(h.RunID, h)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("GAUNTLET_STATE", path)

			code, out, errOut := runUnattended(t, append(f.argv(), "--dirs", other, "--token-budget", "1000"))
			if code != exitOK || !strings.Contains(out, "reload #0, 1 loop carried over") {
				t.Fatalf("the run exited %d\n%s%s", code, out, errOut)
			}
			launched, err := os.ReadFile(f.log)
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			want := 0
			if name == "nothing" {
				want = len(reviews)
			}
			if got := len(strings.Fields(string(launched))); got != want {
				t.Errorf("%d reviews launched, want %d", got, want)
			}
		})
	}
}
