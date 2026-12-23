// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/report"
)

const (
	// semcodeExpiringBudget is already expired when buildSemcodeIndex creates
	// the per-directory context, so the deadline verdict needs no wall-clock
	// race against the stub reaching `sleep`: a 200ms budget flipped on a
	// loaded host whose first exec alone took 0.53s (see semcodeExitingBudget),
	// failing an unchanged build for starting slowly rather than for
	// misreporting a timeout.
	semcodeExpiringBudget = time.Nanosecond
	// semcodeExitingBudget is the deadline for a stub that exits at once. A
	// freshly written script's first exec took 0.53s on a macOS host whose
	// endpoint scanner inspects new executables, so a short deadline expires
	// before the stub reaches its exit.
	semcodeExitingBudget = time.Minute
)

// semcodeIndex builds with a fake indexer of the given shell body under the
// given deadline and returns its exit code with everything it wrote to stderr.
func semcodeIndex(t *testing.T, body string, budget time.Duration) (int, string) {
	t.Helper()
	bindir := t.TempDir()
	fake := filepath.Join(bindir, "semcode-index")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))

	restore := semcodeIndexTimeout
	semcodeIndexTimeout = budget
	t.Cleanup(func() { semcodeIndexTimeout = restore })

	errFile, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()
	realErr := os.Stderr
	os.Stderr = errFile
	defer func() { os.Stderr = realErr }()

	var out bytes.Buffer
	code := buildSemcodeIndex(t.Context(), &out, []*dirRun{{dir: t.TempDir()}})
	if err := errFile.Sync(); err != nil {
		t.Fatal(err)
	}
	said, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(said)
}

// A build that runs out its budget has to say so. The deadline is read before
// the context is cancelled, so the report survives the cancel that follows
// every run; reading it afterwards would report context.Canceled and every
// expired build would look like a plain nonzero exit.
func TestSemcodeIndexTimeoutIsReported(t *testing.T) {
	code, said := semcodeIndex(t, "sleep 30", semcodeExpiringBudget)
	if code != exitFail {
		t.Fatalf("timed-out index build returned %d, want %d", code, exitFail)
	}
	if !strings.Contains(said, "timed out after") {
		t.Fatalf("timed-out index build did not report the timeout:\n%s", said)
	}
}

// A build that exits on its own is not a timeout, and the two reports must not
// be confused.
func TestSemcodeIndexNonzeroExitIsNotATimeout(t *testing.T) {
	code, said := semcodeIndex(t, "exit 3", semcodeExitingBudget)
	if code != exitFail {
		t.Fatalf("failed index build returned %d, want %d", code, exitFail)
	}
	if strings.Contains(said, "timed out") {
		t.Fatalf("a nonzero exit was reported as a timeout:\n%s", said)
	}
	if !strings.Contains(said, "exit code 3") {
		t.Fatalf("a nonzero exit did not report its status:\n%s", said)
	}
}

// terminalStream is what a child wrote to one of the terminal handles while a
// capture was in place.
type terminalStream struct{ stdout, stderr string }

// captureTerminal runs f with both terminal handles pointed at temporary
// files, so a child that writes to them can be inspected afterwards. It
// returns the child's exit code alongside what it wrote; assertions belong to
// the caller, because a failure inside f would unwind past the reads.
func captureTerminal(t *testing.T, f func() int) (code int, got terminalStream) {
	t.Helper()
	dir := t.TempDir()
	outFile, err := os.CreateTemp(dir, "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer outFile.Close()
	errFile, err := os.CreateTemp(dir, "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer errFile.Close()

	realOut, realErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	code = f()
	os.Stdout, os.Stderr = realOut, realErr

	for _, file := range []*os.File{outFile, errFile} {
		if err := file.Sync(); err != nil {
			t.Fatal(err)
		}
	}
	out, err := os.ReadFile(outFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	errOut, err := os.ReadFile(errFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, terminalStream{stdout: string(out), stderr: string(errOut)}
}

// The indexer reports the files it walked, and a reviewed repository names
// them. Its output is the one child stream that reaches the operator's
// terminal, so both handles have to carry the same Display filter every other
// child output does: a file name carrying an escape sequence or a bidi
// override must not be able to drive the terminal, and the surrounding text
// must still arrive.
func TestRunIndexerSanitizesHostileFileNames(t *testing.T) {
	bindir := t.TempDir()
	fake := filepath.Join(bindir, "semcode-index")
	body := "printf '\\033[2J\\033[31mindexed\\033[0m %s\\n' \"$(ls)\"\n" +
		"printf 'failed %s\\n' \"$(ls)\" >&2\n"
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}

	// The child names the files it walked, so the hostile name has to be in
	// the tree it is pointed at: the payload arrives through the filesystem,
	// exactly as a hostile repository would deliver it.
	dir := t.TempDir()
	hostile := "a\u202eb.go"
	if err := os.WriteFile(filepath.Join(dir, hostile), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var err error
	_, got := captureTerminal(t, func() int {
		err = runIndexer(t.Context(), os.Stdout, fake, []string{"-s", "."}, dir)
		return exitOK
	})
	if err != nil {
		t.Fatalf("runIndexer: %v (stdout %q, stderr %q)", err, got.stdout, got.stderr)
	}
	if !strings.Contains(got.stdout, "indexed a") {
		t.Fatalf("sanitizing dropped the indexer's own output: %q", got.stdout)
	}
	if !strings.Contains(got.stderr, "failed a") {
		t.Fatalf("sanitizing dropped the indexer's own error output: %q", got.stderr)
	}
	for _, stream := range []string{got.stdout, got.stderr} {
		if strings.ContainsRune(stream, 0x1b) {
			t.Fatalf("an escape sequence reached the terminal: %q", stream)
		}
		if strings.ContainsRune(stream, 0x202e) {
			t.Fatalf("a bidi override reached the terminal: %q", stream)
		}
	}
}

// An indexer that never ran has no exit code to report, only a reason.
func TestSemcodeIndexThatCannotStartSaysWhy(t *testing.T) {
	bindir := t.TempDir()
	writeScript(t, filepath.Join(bindir, "semcode-index"), "echo no interpreter line")
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))

	code, got := captureTerminal(t, func() int {
		return buildSemcodeIndex(t.Context(), io.Discard, []*dirRun{{dir: t.TempDir()}})
	})
	if code != exitFail || !strings.Contains(got.stderr, "exec format error") {
		t.Errorf("exit %d, stderr %q; want %d and the reason", code, got.stderr, exitFail)
	}
}

// A directory under review is named by whoever made it, so its name must not
// drive the terminal of a run that only announces it.
func TestAnnouncedDirectoryNamesAreSanitized(t *testing.T) {
	bindir := t.TempDir()
	writeScript(t, filepath.Join(bindir, "semcode-index"), "#!/bin/sh\nexit 0")
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir := filepath.Join(t.TempDir(), "a\x1b[2J\u202eb")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if code := buildSemcodeIndex(t.Context(), &out, []*dirRun{{dir: dir}}); code != exitOK {
		t.Fatalf("exit code %d, want %d", code, exitOK)
	}
	commitFirst(t.Context(), dir, []agent.Spec{{Tool: "claude"}}, &options{jobs: 2}, &out,
		report.Palette{}, time.Now, nil, nil)
	if n := strings.Count(out.String(), "/a"); n != 2 {
		t.Errorf("the directory was named %d times, want 2: %q", n, out.String())
	}
	if strings.ContainsAny(out.String(), "\x1b\u202e") {
		t.Errorf("a control sequence in a directory name reached the terminal: %q", out.String())
	}
}

// The run's stream is what --log keeps a copy of and what --json turns into
// records, so the indexer's lines belong on it and not on the process's own
// stdout, where they would break both.
func TestSemcodeIndexOutputFollowsTheRunStream(t *testing.T) {
	bindir := t.TempDir()
	writeScript(t, filepath.Join(bindir, "semcode-index"), "#!/bin/sh\necho 'indexed 3 files'")
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var out bytes.Buffer
	code, got := captureTerminal(t, func() int {
		return buildSemcodeIndex(t.Context(), &out, []*dirRun{{dir: t.TempDir()}})
	})
	if code != exitOK {
		t.Fatalf("exit code %d, want %d: %s", code, exitOK, got.stderr)
	}
	if !strings.Contains(out.String(), "indexed 3 files\n") {
		t.Errorf("the run stream lacks the indexer's line: %q", out.String())
	}
	if got.stdout != "" {
		t.Errorf("the indexer wrote past the run stream: %q", got.stdout)
	}
}

// git exports GIT_DIR to a hook, and the indexer runs git. Left in place it
// would index the repository the hook belongs to instead of the one it is
// sent to.
func TestSemcodeIndexReadsTheDirectoryItIsSentTo(t *testing.T) {
	bindir := t.TempDir()
	writeScript(t, filepath.Join(bindir, "semcode-index"), "#!/bin/sh\necho \"GIT_DIR=$GIT_DIR.\"")
	t.Setenv("PATH", bindir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), ".git"))

	var out bytes.Buffer
	if code := buildSemcodeIndex(t.Context(), &out, []*dirRun{{dir: t.TempDir()}}); code != exitOK {
		t.Fatalf("exit code %d, want %d", code, exitOK)
	}
	if !strings.Contains(out.String(), "GIT_DIR=.\n") {
		t.Errorf("the indexer inherited GIT_DIR: %q", out.String())
	}
}
