// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/maci0/gauntlet/internal/report"
)

// splitWriter takes a line apart between two destinations, the way an
// io.MultiWriter does: it records the bytes each Write received, so a caller
// whose Write interleaves with another's shows up as a line cut in two.
type splitWriter struct {
	mu   sync.Mutex
	part []string
}

func (s *splitWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.part = append(s.part, string(p))
	return len(p), nil
}

func (s *splitWriter) whole() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.part, "")
}

// report.Serialized (see internal/report) makes one destination safe for
// several goroutines: the Reporter and both signal handlers share it, and
// with --log it tees to two files. Unsynchronized, a signal line lands
// between the halves of an output line; the log file keeps the wreckage.
func TestSerializedKeepsLinesWholeUnderAMultiWriter(t *testing.T) {
	var log bytes.Buffer
	dst := &splitWriter{}
	out := &report.Serialized{W: io.MultiWriter(dst, &log)}

	const writers, lines = 4, 250
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			// A seeded source per writer: the interleave yield must be reproducible run
			// to run, without sharing the unsynchronized generator across goroutines.
			rng := rand.New(rand.NewSource(int64(42 + w)))
			for i := range lines {
				fmt.Fprintf(out, "[w%d] line %d padded to a real length\n", w, i)
				// Yield between the two writes a single Fprintf may make, so
				// the interleave is reachable rather than merely possible.
				if rng.Intn(4) == 0 {
					fmt.Fprintf(out, "[w%d] interleave %d\n", w, i)
				}
			}
		})
	}
	wg.Wait()

	got := dst.whole()
	if len(dst.part) == 0 {
		t.Fatal("no writes reached the destination: the whole-line check below would pass on nothing")
	}
	for _, part := range dst.part {
		if !strings.HasSuffix(part, "\n") {
			t.Fatalf("a write ended mid-line, so a line was split across two writers:\n%q", part)
		}
	}
	if log.String() != got {
		t.Fatalf("the two destinations disagree: log has %d bytes, screen %d", log.Len(), len(got))
	}
}

// TestDirsFanOutRunsEveryDirectoryOnce pins the --dirs fan-out in cmdRun
// (main.go): one goroutine per directory, each running its own runner
// against its own tree. Every directory must run exactly once, and the
// three runs must overlap, so a sequential fallback or a loop that
// repeats one directory and drops another fails here.
func TestDirsFanOutRunsEveryDirectoryOnce(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	t.Setenv("GAUNTLET_HOME", t.TempDir())

	bar := t.TempDir()
	slots := filepath.Join(bar, "slots")
	if err := os.Mkdir(slots, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	stub := "#!/bin/sh\n" +
		"slots=\"" + slots + "\"\n" +
		"mkdir \"$slots/$(basename \"$PWD\")\" 2>/dev/null\n" +
		"i=0\n" +
		"while [ \"$i\" -lt 150 ]; do\n" +
		"\tif [ \"$(ls \"$slots\" | wc -l)\" -ge 3 ]; then echo overlapping > \"" + bar + "/concurrent\"; break; fi\n" +
		"\ti=$((i + 1)); sleep 0.02\n" +
		"done\n" +
		"echo \"$(basename \"$PWD\")\" >> \"" + bar + "/ran.log\"\n" +
		"echo 'RESULT: no-changes'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	promptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(promptDir, "a-review.md"), []byte("Your goal is to test a-review.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	names := []string{"dir-a", "dir-b", "dir-c"}
	var dirs []string
	for _, name := range names {
		repo, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
		renamed := filepath.Join(filepath.Dir(repo), name)
		if err := os.Rename(repo, renamed); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, renamed)
	}

	code, _, errOut := runBoth(t, []string{
		"--dirs", strings.Join(dirs, ","), "--agents", "claude",
		"--prompt-dir", promptDir, "--reviews", "a-review",
		"--once", "--no-sandbox", "--quiet",
	})
	if code != exitOK {
		t.Fatalf("--dirs run exit = %d, want %d\nstderr:\n%s", code, exitOK, errOut)
	}
	data, err := os.ReadFile(filepath.Join(bar, "ran.log"))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Fields(string(data))
	counts := map[string]int{}
	for _, g := range got {
		counts[g]++
	}
	for _, name := range names {
		if counts[name] != 1 {
			t.Fatalf("directory %s ran %d times in %v, want exactly once", name, counts[name], got)
		}
	}
	if len(got) != len(names) {
		t.Fatalf("ran %v, want each of %v exactly once", got, names)
	}
	if _, err := os.Stat(filepath.Join(bar, "concurrent")); err != nil {
		t.Fatalf("the directory runs never overlapped, so the fan-out fell back to one thread: %v", err)
	}
}

// With the dashboard up, report.LogWriters (see internal/report) gives the
// log file its own lock: the file Reporter, both signal handlers, and the
// console stream (which tees through that lock) each write whole lines.
// Creating the --log file records its directory entry before the run writes,
// so a power cut mid-run cannot leave the synced tail in a file no name
// points at; opening a file an earlier run left does not pay that sync again.
// Whether the kernel recorded the entry is not observable from a test, so
// the ask is counted, and a refused record fails the open rather than
// handing back a log whose name the next boot may not find.
func TestOpenLogFileRecordsACreatedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.log")
	var synced []string
	var fail bool
	prev := syncLogDir
	syncLogDir = func(dir string) error {
		synced = append(synced, dir)
		if fail {
			return errors.New("cannot record the directory")
		}
		return nil
	}
	defer func() { syncLogDir = prev }()

	f, err := openLogFile(path)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	if len(synced) != 1 || synced[0] != filepath.Dir(path) {
		t.Fatalf("creating the log synced %v, want its directory once", synced)
	}
	f.Close()

	synced = nil
	f, err = openLogFile(path)
	if err != nil {
		t.Fatalf("reopen log: %v", err)
	}
	if len(synced) != 0 {
		t.Fatalf("opening an existing log synced %v, want no sync", synced)
	}
	f.Close()

	fail = true
	if _, err := openLogFile(filepath.Join(t.TempDir(), "other.log")); err == nil {
		t.Fatal("a log whose creation could not be recorded reported success")
	}
}

func TestLogWritersSerializeEveryWriterToTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.log")
	f, err := openLogFile(path)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	defer f.Close()
	var screen bytes.Buffer
	log, _ := report.LogWriters(&screen, f)
	stdout := io.Writer(&report.Serialized{W: log})

	const writers, perWriter = 3, 200
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			for i := range perWriter {
				fmt.Fprintf(stdout, "[console w%d] line %d padded to a real length\n", w, i)
				// The file reporter and the signal handlers write to the file
				// without passing the console stream at all.
				fmt.Fprintf(log, "[file w%d] line %d padded to a real length\n", w, i)
			}
		})
	}
	wg.Wait()

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(got), "\n"), "\n")
	if len(lines) != writers*perWriter*2 {
		t.Fatalf("log has %d lines, want %d", len(lines), writers*perWriter*2)
	}
	for _, l := range lines {
		if !strings.Contains(l, "padded to a real length") {
			t.Fatalf("a line was split between two writers: %q", l)
		}
	}
}
