// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/journal"
)

const (
	childArgvEnv = "TEST_CHILD_ARGV"
	childHomeEnv = "TEST_CHILD_HOME"

	childReloadPoll = 20 * time.Millisecond
)

// TestChildProcess is the body of the processes the tests below start, and
// does nothing in the suite itself. What a signal does to a process can only
// be read from outside it, so childCLI runs this binary again with this test
// selected, and it goes through main with the command line it was handed.
func TestChildProcess(t *testing.T) {
	raw := os.Getenv(childArgvEnv)
	if raw == "" {
		return
	}
	var argv []string
	if err := json.Unmarshal([]byte(raw), &argv); err != nil {
		t.Fatal(err)
	}
	// TestMain gave this process a state root of its own.
	os.Setenv("GAUNTLET_HOME", os.Getenv(childHomeEnv))
	os.Unsetenv(childArgvEnv)
	reloadPoll = childReloadPoll
	os.Args = append([]string{"gauntlet"}, argv...)
	main()
}

// childCLI is a process that runs the CLI with argv under the state root home.
func childCLI(t *testing.T, home string, argv ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(argv)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestChildProcess$")
	cmd.Env = append(os.Environ(), childArgvEnv+"="+string(raw), childHomeEnv+"="+home, "TMPDIR="+t.TempDir())
	// An agent the CLI left behind may still hold its output.
	cmd.WaitDelay = time.Second
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	})
	return cmd
}

// exitWithin waits for a started child and returns its exit code. One that
// does not end is killed and fails the test.
func exitWithin(t *testing.T, cmd *exec.Cmd, what string) int {
	t.Helper()
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		<-done
		t.Fatalf("the process was still running 20s after %s", what)
	}
	return cmd.ProcessState.ExitCode()
}

// A command that only reads files and prints has no reviews to finish, so the
// first signal ends it, with the exit code and the JSON error every other
// interrupted command reports. The journal here is larger than a pipe holds,
// so the replay is blocked on its reader when the signal arrives.
func TestSignalEndsACommandThatOnlyPrints(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	now := time.Now()
	id := journal.NewRunID(now)
	j, err := journal.Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Repeat("x", 1000)
	for range 2048 {
		j.Write(map[string]string{"ts": now.Format(time.RFC3339), "ev": "log", "text": text})
	}
	if err := j.CloseQuiet(); err != nil {
		t.Fatal(err)
	}

	for _, sig := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			cmd := childCLI(t, home, "show", id, "--json")
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(stdout, make([]byte, 1)); err != nil {
				t.Fatalf("the replay never began: %v\n%s", err, stderr.String())
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if code := exitWithin(t, cmd, sig.String()); code != exitInterrupted {
				t.Errorf("exit code %d, want %d", code, exitInterrupted)
			}
			lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
			if last := lines[len(lines)-1]; !strings.Contains(last, `"kind":"interrupted"`) {
				t.Errorf("the last stderr line is not the interrupted error: %q", last)
			}
		})
	}
}

// heldRun is a repository and a stub claude for a run in a child process. The
// first review ends at once. The second records its pid and runs until the
// release file appears.
type heldRun struct {
	repo, promptDir, pid, release string
}

func newHeldRun(t *testing.T) heldRun {
	t.Helper()
	repo, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
	gate := t.TempDir()
	f := heldRun{repo: repo, promptDir: t.TempDir(), pid: filepath.Join(gate, "pid"), release: filepath.Join(gate, "release")}
	for _, name := range []string{"a-review", "b-review"} {
		if err := os.WriteFile(filepath.Join(f.promptDir, name+".md"), []byte("Your goal is to test "+name+".\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	writeScript(t, filepath.Join(bin, "claude"), `#!/bin/sh
if ! mkdir '`+gate+`/first' 2>/dev/null; then
  echo $$ > '`+f.pid+`'
  while [ ! -e '`+f.release+`' ] && [ -d '`+gate+`' ]; do sleep 0.05; done
fi
echo "RESULT: no-changes"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return f
}

func (f heldRun) argv() []string {
	return []string{"--dirs", f.repo, "--agents", "claude", "--prompt-dir", f.promptDir,
		"--once", "--no-sandbox", "--quiet"}
}

// defaultHangup gives the processes a test starts the default SIGHUP whatever
// the suite was started under: they inherit an ignored one but not a handled
// one.
func defaultHangup(t *testing.T) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	t.Cleanup(func() { signal.Stop(hup) })
}

// Every agent runs in a session of its own, so the SIGHUP a closed terminal
// sends reaches the CLI alone. An agent left running after it would go on
// editing the tree with nothing to supervise it. The checkpoint stays: a lost
// terminal is a run `gauntlet resume` continues.
func TestHangupStopsTheAgentsAndKeepsTheCheckpoint(t *testing.T) {
	home := t.TempDir()
	f := newHeldRun(t)
	defaultHangup(t)

	cmd := childCLI(t, home, f.argv()...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := waitForPid(t, f.pid)
	checkpoints := filepath.Join(home, "state", "checkpoints", "*.json")
	waitFor(t, "the first review's checkpoint", func() bool {
		paths, _ := filepath.Glob(checkpoints)
		return len(paths) == 1
	})
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	exitWithin(t, cmd, "SIGHUP")
	waitFor(t, "the agent ending with the process that launched it", func() bool { return !processAlive(pid) })
	if paths, _ := filepath.Glob(checkpoints); len(paths) != 1 {
		t.Errorf("the run cannot be resumed: checkpoints %v", paths)
	}
}

// SIGTERM means stop now. A reload already queued must not turn it into a run
// that goes on in the new binary under the same pid.
func TestTerminateOutranksAQueuedReload(t *testing.T) {
	f := newHeldRun(t)
	cmd := childCLI(t, t.TempDir(), f.argv()...)
	own := ownBinary(t, cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForPid(t, f.pid)
	// What the watcher sees of a new binary at the same path.
	newer := time.Now().Add(time.Hour)
	if err := os.Chtimes(own, newer, newer); err != nil {
		t.Fatal(err)
	}
	// Nothing outside the process shows that the reload is queued. A wait that
	// is too short can hide the fault, not report one.
	time.Sleep(25 * childReloadPoll)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := exitWithin(t, cmd, "SIGTERM"); code != exitInterrupted {
		t.Errorf("exit code %d, want %d\n%s", code, exitInterrupted, out.String())
	}
}

// A run is planned for as long as an index build or a suggest step takes. A
// binary replaced in that time is a new binary like one replaced later.
func TestHotReloadTakesABinaryReplacedBeforeTheFirstReview(t *testing.T) {
	f := newHeldRun(t)
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	gate, bin := t.TempDir(), t.TempDir()
	building, built := filepath.Join(gate, "building"), filepath.Join(gate, "built")
	writeScript(t, filepath.Join(bin, "semcode-index"), `#!/bin/sh
echo $$ > '`+building+`'
while [ ! -e '`+built+`' ] && [ -d '`+gate+`' ]; do sleep 0.05; done
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	// Without --once: the run loops until the reload ends it.
	argv := slices.DeleteFunc(f.argv(), func(arg string) bool { return arg == "--once" })
	cmd := childCLI(t, t.TempDir(), append(argv, "--semcode")...)
	own := ownBinary(t, cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForPid(t, building)
	newer := time.Now().Add(time.Hour)
	if err := os.Chtimes(own, newer, newer); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(built, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	exitWithin(t, cmd, "the binary was replaced")
	if !strings.Contains(out.String(), "Reloading into the new binary") {
		t.Errorf("the run did not reload:\n%s", out.String())
	}
}

// ownBinary gives cmd a copy of its executable that a test may replace.
func ownBinary(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	image, err := os.ReadFile(cmd.Path)
	if err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "gauntlet")
	if err := os.WriteFile(own, image, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd.Path, cmd.Args[0] = own, own
	return own
}

// nohup starts a command with SIGHUP ignored so that it outlives its terminal.
func TestHangupIsIgnoredUnderNohup(t *testing.T) {
	home := t.TempDir()
	f := newHeldRun(t)
	cmd := childCLI(t, home, f.argv()...)
	cmd.Args = append([]string{"sh", "-c", `trap '' HUP; exec "$@"`, "sh", cmd.Path}, cmd.Args[1:]...)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Path = sh
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForPid(t, f.pid)
	if err := cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if code := exitWithin(t, cmd, "its last agent was released"); code != exitOK {
		t.Errorf("exit code %d, want %d", code, exitOK)
	}
}

// A process hands an ignored signal to its children and a handled one it does
// not. An agent that inherits an ignored SIGPIPE runs every shell pipeline
// with it, where a producer whose reader has gone never ends.
func TestAgentsStartWithTheDefaultSIGPIPE(t *testing.T) {
	home := t.TempDir()
	repo, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
	promptDir, bin := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(promptDir, "a-review.md"), []byte("Your goal is to test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	said := filepath.Join(t.TempDir(), "said")
	writeScript(t, filepath.Join(bin, "claude"), `#!/bin/sh
sh -c 'kill -PIPE $$; echo survived' > '`+said+`'
echo "RESULT: no-changes"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	cmd := childCLI(t, home, "--dirs", repo, "--agents", "claude", "--prompt-dir", promptDir,
		"--once", "--no-sandbox", "--quiet")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if code := exitWithin(t, cmd, "it started"); code != exitOK {
		t.Fatalf("exit code %d, want %d\n%s", code, exitOK, out.String())
	}
	got, err := os.ReadFile(said)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("a shell the agent started ignored SIGPIPE: %q", got)
	}
}

// The end summary counts what ran. A stop also ends the reviews behind the one
// it interrupted, which never started.
func TestStoppedRunCountsOnlyWhatRan(t *testing.T) {
	f := newHeldRun(t)
	for _, name := range []string{"c-review", "d-review"} {
		if err := os.WriteFile(filepath.Join(f.promptDir, name+".md"), []byte("Your goal is to test.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cmd := childCLI(t, t.TempDir(), f.argv()...)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitForPid(t, f.pid)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := exitWithin(t, cmd, "SIGTERM"); code != exitInterrupted {
		t.Errorf("exit code %d, want %d", code, exitInterrupted)
	}
	for _, want := range []string{"Total reviews run: 2 (2 not started)\n", "  Passed: 1\n", "  Interrupted: 1\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary lacks %q:\n%s", want, out.String())
		}
	}
}
