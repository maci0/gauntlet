// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
)

// TestRunIndexerKillsProcessGroup pins the rule runProc states for agents:
// the deadline must take down the whole process tree, not just the direct
// child. The fixture backgrounds a sleeper and records its pid, so without
// the group kill the grandchild outlives the killed parent and answers a
// liveness probe.
//
// The cancel waits for that pid rather than firing on a fixed timeout. A
// timeout short enough to keep the test quick is also short enough to lose a
// race the test is not about: on macOS the first exec of a freshly written
// script pays a one-time security check, and a 300ms deadline landed before
// the shell had backgrounded anything at all. What that produced was not a
// failure of the group kill but an empty temp directory, and the "did it exit
// nonzero" assertion could not tell the difference, since a launch that never
// happened exits nonzero too.
func TestRunIndexerKillsProcessGroup(t *testing.T) {
	// The production grace is the same 10s as the return bound below, so on a
	// host where the grandchild keeps the pipes the timer and WaitDelay tie
	// and the timer wins. Shrink the grace. The bound stays the hang limit
	// above that grace.
	old := indexerWait
	indexerWait = 200 * time.Millisecond

	dir := t.TempDir()

	sleeper := filepath.Join(dir, "sleeper")
	writeScript(t, sleeper, "#!/bin/sh\nsleep 30\n")
	pidFile := filepath.Join(dir, "sleeper.pid")
	tree := filepath.Join(dir, "tree")
	writeScript(t, tree, "#!/bin/sh\n\""+sleeper+"\" &\necho $! > \""+pidFile+"\"\nwait\n")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	exited := make(chan error, 1)
	go func() { exited <- runIndexer(ctx, io.Discard, tree, nil, dir) }()
	// indexerWait is a package var runIndexer reads on its goroutine, so the
	// restore must wait for that goroutine's result on every path, including
	// a failure exit before the receive below: waitForPid's Fatalf and the
	// 10-second select both Goexit, and a deferred restore would then run
	// beside a goroutine still inside Guard. t.Cleanup drains the channel
	// first (after cancel, so a live indexer dies), and the explicit restore
	// after the receive keeps the passing path's restore beside it rather
	// than at test end. The buffered channel means the send itself never
	// blocks the drain; drained records the receive below so the cleanup
	// does not wait for a second result nobody sends.
	drained := false
	t.Cleanup(func() {
		if !drained {
			cancel()
			// Bounded like the select below: a drain that waited without a
			// bound would turn the goroutine's own hang into a suite hang
			// at cleanup, with no test left to name it.
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
			}
		}
		indexerWait = old
	})

	pid := waitForPid(t, pidFile)
	cancel()
	select {
	case err := <-exited:
		drained = true
		if err == nil {
			t.Fatal("the indexer reported success after the cancel killed it")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the indexer outlived its cancel")
	}
	indexerWait = old

	// kill(pid, 0) reports whether anything still answers at that pid, on
	// every POSIX target this project ships for, so no /proc walk is needed.
	// A survivor runs sleep 30 and stays alive far longer than this wait; a
	// killed one disappears within it. Its only possible parent (the killed
	// script) died in the same group kill, so it cannot linger unreaped as a
	// zombie and keep the probe green.
	deadline := time.Now().Add(2 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatal("a grandchild of the killed indexer is still alive")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// waitForPid blocks until the fixture has a grandchild to report. The file is
// truncated before it is written, so an unparseable read is "not yet", not a
// broken fixture; only the wait running out says that.
func waitForPid(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 1 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fixture never recorded a sleeper pid in %s", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// processAlive probes one pid with a zero signal: nil or EPERM means something
// is there, ESRCH means it is gone.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// --keep-runs is the only bound on the state tree, so the value a run parsed
// has to reach the prune: a run that keeps everything leaves a journal per run
// for the life of the install.
func TestWriteSummaryAppliesTheKeepRunsBound(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)

	kept := []string{finishRun(t, base, 0), finishRun(t, base.Add(time.Hour), 0)}
	if _, err := os.Stat(filepath.Join(home, "runs", "2026-01-02", kept[0]+".jsonl")); err != nil {
		t.Errorf("--keep-runs 0 deleted a run: %v", err)
	}
	// A third run with a bound of one drops the two before it and keeps itself.
	recent := finishRun(t, base.Add(2*time.Hour), 1)
	for _, id := range kept {
		if _, err := os.Stat(filepath.Join(home, "runs", "2026-01-02", id+".jsonl")); err == nil {
			t.Errorf("run %s survived a bound of one", id)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "runs", "2026-01-02", recent+".jsonl")); err != nil {
		t.Errorf("the run that just finished is gone: %v", err)
	}
	rows, err := journal.Recent(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].RunID != recent {
		t.Errorf("listing is %v, want only the run just finished", rows)
	}
}

// Lowering the bound is the one way a run destroys history the state tree was
// still holding: the runs the bound moves aside are restorable with
// `gauntlet runs --restore`, and the ones it pushes out of that quarantine are
// unlinked. A run that deleted them without a word would make a year of
// history stop existing, so it says how many are gone.
func TestWriteSummaryReportsTheRunsTheKeepBoundEvicted(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	for i := range 4 {
		finishRun(t, base.Add(time.Duration(i)*time.Hour), 0)
	}
	_, out := captureFD(t, &os.Stderr, func() int {
		finishRun(t, base.Add(4*time.Hour), 1)
		return exitOK
	})
	// The four runs it moved aside, less the one the bound keeps: three
	// journals were unlinked, and the run says so.
	if !strings.Contains(out, "unlinked 3 runs") || !strings.Contains(out, "nothing else holds them") {
		t.Errorf("a run that unlinked three quarantined runs said %q", out)
	}
	held, err := journal.Quarantined()
	if err != nil {
		t.Fatal(err)
	}
	if len(held) != 1 {
		t.Fatalf("quarantine holds %v, want the one run the bound of one covers", held)
	}
	// A later run inside the same bound unlinks the run the bound just left
	// behind, and says that too rather than passing over it.
	_, out = captureFD(t, &os.Stderr, func() int {
		finishRun(t, base.Add(5*time.Hour), 1)
		return exitOK
	})
	if !strings.Contains(out, "unlinked 1 run") {
		t.Errorf("a run that unlinked one quarantined run said %q", out)
	}
}

// finishRun records a run that started and ended around at and keeps the most
// recent keep of them, the shape every --keep-runs case needs before its bound
// applies.
func finishRun(t *testing.T, at time.Time, keep int) string {
	t.Helper()
	id := journal.NewRunID(at)
	j, err := journal.Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	writeSummary(j, nil, at, at.Add(time.Minute), time.Minute, []string{"/project"}, nil, nil, 0, keep)
	return id
}

// seedClosedRun records one finished run carrying summary, returning its id.
func seedClosedRun(t *testing.T, summary journal.Summary) string {
	t.Helper()
	id := journal.NewRunID(summary.Start)
	j, err := journal.Open(id, summary.Start)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(summary); err != nil {
		t.Fatal(err)
	}
	return id
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestWriteSummaryPreservesInterruptedCount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	j, err := journal.Open(journal.NewRunID(start), start)
	if err != nil {
		t.Fatal(err)
	}
	defer j.CloseQuiet()
	stats := &runner.Stats{}
	stats.Add(runner.Result{Status: runner.StatusOK})
	stats.Add(runner.Result{Status: runner.StatusTimeout})
	stats.Add(runner.Result{Status: runner.StatusInterrupted})
	stats.Add(runner.Result{Status: runner.StatusInterrupted})
	writeSummary(j, nil, start, start.Add(time.Minute), time.Minute, []string{"/project"}, nil,
		[]*dirRun{{stats: stats}}, 130, defaultKeepRuns)
	data, err := os.ReadFile(filepath.Join(home, "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["interrupted"]) != "2" || string(fields["reviews"]) != "4" || string(fields["ok"]) != "1" || string(fields["failed"]) != "0" {
		t.Fatalf("unexpected report.Summary counts: %s", data)
	}
	// A deadline is not an agent failure, so it does not ride inside failed.
	// The key is present even at zero: its absence is what an older row uses
	// to say it folded the two together.
	_, folded := fields["timeouts_folded"]
	if string(fields["timeouts"]) != "1" || folded {
		t.Fatalf("a deadline was folded into failed: %s", data)
	}
}

// A replayed journal reaches a terminal through `gauntlet show`. Event text
// records fragments of a possibly hostile tree verbatim (git merge errors,
// file names), and json.Marshal escapes control bytes but passes bidi
// overrides through as raw UTF-8, so the replay must strip them the way every
// other display surface already does.
// STARTED is a local ISO datetime, not US MM-DD without a year: 01-02 is
// 2 January or 1 February depending on who reads it, and two runs a year
// apart on the same calendar day would otherwise look identical.
func TestRunsListsStartAsISOLocal(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	seedClosedRun(t, journal.Summary{
		Start: start, End: start.Add(90 * time.Second),
		Dirs: []string{"/tmp/proj"},
	})
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	// Spelled out rather than rendered by startCell, so the assertion pins
	// the layout instead of agreeing with whatever it prints.
	want := start.In(time.Local).Format("2006-01-02 15:04:05-0700")
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("STARTED should be ISO local %q, got:\n%s", want, buf.String())
	}
}

// A text page is a truncation the rows alone cannot show: the JSON form
// declares total and truncated, so the table names the page it printed and
// the offset that continues it, and an empty page names where it fell.
func TestRunsTextPageNamesTheTruncation(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	for i := range 3 {
		seedClosedRun(t, journal.Summary{
			Start: start.Add(time.Duration(i) * time.Minute),
			End:   start.Add(time.Duration(i)*time.Minute + 30*time.Second),
			Dirs:  []string{"/tmp/proj"},
		})
	}
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 2, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	if want := "Showing 2 of 3 runs (offset 0); 1 more, --offset 2 for the next page"; !strings.Contains(buf.String(), want) {
		t.Fatalf("text page does not name its truncation, want %q in:\n%s", want, buf.String())
	}
	buf.Reset()
	if code := cmdRuns(&buf, report.Palette{}, 2, 2, nil, "", false); code != exitOK {
		t.Fatalf("second page should exit %d, got %d", exitOK, code)
	}
	if strings.Contains(buf.String(), "Showing") {
		t.Fatalf("last page reads as truncated:\n%s", buf.String())
	}
	buf.Reset()
	if code := cmdRuns(&buf, report.Palette{}, 2, 9, nil, "", false); code != exitOK {
		t.Fatalf("page past the end should exit %d, got %d", exitOK, code)
	}
	if want := "No runs in this page (offset 9 of 3 runs)."; !strings.Contains(buf.String(), want) {
		t.Fatalf("empty page does not say where it fell, want %q in:\n%s", want, buf.String())
	}
}

// A journal that can neither be read nor answered for by the index is reported,
// not promised on a next page: a script that pages while truncated is set would
// ask for that page forever.
func TestRunsLastPageIsNotTruncatedByAnUnreadableRun(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := closedRun(t, start)
	broken := journal.NewRunID(start.Add(-time.Minute))
	if err := os.Symlink(id+".jsonl", filepath.Join(journal.Home(), "runs", "2026-01-02", broken+".jsonl")); err != nil {
		t.Fatal(err)
	}
	for _, offset := range []string{"0", "1"} {
		code, out, stderr := runBoth(t, []string{"runs", "--offset", offset})
		if code != exitFail || !strings.Contains(stderr, broken) || strings.Contains(out, "next page") {
			t.Errorf("offset %s: exit %d, want %d, the unreadable run named, and no next page:\n%s%s", offset, code, exitFail, out, stderr)
		}
		_, out, _ = runBoth(t, []string{"runs", "--json", "--offset", offset})
		var doc runsJSON
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Truncated {
			t.Errorf("offset %s: the last page is marked truncated:\n%s", offset, out)
		}
	}
}

// The DIRS column carries a directory name the reviewed repository chose,
// written straight to a terminal. A name holding an escape sequence would
// repaint the row and a BEL would beep, so the listing strips it the way the
// show listing already does for the same journal fields.
func TestRunsSanitizesTheDirectoryColumn(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	seedClosedRun(t, journal.Summary{
		Start: start, End: start.Add(90 * time.Second),
		Dirs: []string{"/tmp/proj\x1b[31mred\x07", "/tmp/other"},
	})
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	got := buf.String()
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("the DIRS column passed an escape or a BEL to the terminal: %q", got)
	}
	// The visible half survives, or the row would name a directory nobody
	// recognizes.
	if !strings.Contains(got, "proj") || !strings.Contains(got, "other") {
		t.Fatalf("sanitizing dropped the directory names:\n%s", got)
	}
}

// A fall-back prints one local wall clock twice, an hour apart. STARTED has to
// say which is which, or the listing cannot order two runs that started inside
// the repeated hour: Europe/Warsaw repeats 02:00-03:00 local on 2026-10-25,
// so 00:30 UTC and 01:30 UTC are both 02:30:00 there.
func TestRunsStartDistinguishesTheRepeatedDSTHour(t *testing.T) {
	warsaw, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Skipf("no zone database for Europe/Warsaw: %v", err)
	}
	first := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)
	second := time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC)
	// The premise: both land in the hour the zone repeats, an hour apart.
	if first.In(warsaw).Hour() != 2 || second.In(warsaw).Hour() != 2 {
		t.Fatalf("2026-10-25 is not a Warsaw fall-back: %s and %s",
			first.In(warsaw), second.In(warsaw))
	}
	if first.Sub(second) != -time.Hour {
		t.Fatalf("the two instants are not an hour apart: %s", second.Sub(first))
	}
	a, b := startCell(first, warsaw), startCell(second, warsaw)
	if a == b {
		t.Fatalf("two runs an hour apart render the same STARTED: %q", a)
	}
	for _, want := range []string{"2026-10-25 02:30:00+0200", "2026-10-25 02:30:00+0100"} {
		if a != want && b != want {
			t.Fatalf("STARTED %q/%q does not carry both offsets of the repeated hour", a, b)
		}
	}
}

// The journal location is a fact about this machine, not a row of the table.
// On stdout it was the last line `gauntlet runs | tail -1` printed, so a
// consumer reading the newest run got a path.
func TestRunsPrintsJournalLocationOnStderr(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	seedClosedRun(t, journal.Summary{Start: start, End: start.Add(time.Second)})
	var table bytes.Buffer
	code, note := captureStderrFor(t, func() int { return cmdRuns(&table, report.Palette{}, 10, 0, nil, "", false) })
	if code != exitOK {
		t.Fatalf("listing exited %d", code)
	}
	want := normalize.RedactHome(filepath.Join(journal.Home(), "runs"))
	if !strings.Contains(note, want) {
		t.Fatalf("stderr should name the journal directory, got %q", note)
	}
	if strings.Contains(table.String(), want) {
		t.Fatalf("the journal path belongs on stderr, not in the table:\n%s", table.String())
	}
}

// The table is buffered and the journal location is not, so with both
// streams on one destination (`2>&1`) the location used to print first.
func TestRunsTextStreamsKeepTheirOrderWhenMerged(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	seedClosedRun(t, journal.Summary{Start: start, End: start.Add(time.Second)})
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	origErr, origOut := os.Stderr, os.Stdout
	os.Stderr, os.Stdout = w, w
	code := cmdRuns(w, report.Palette{}, 10, 0, nil, "", false)
	os.Stderr, os.Stdout = origErr, origOut
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	merged, err := io.ReadAll(r)
	r.Close()
	if err != nil {
		t.Fatal(err)
	}
	if code != exitOK {
		t.Fatalf("listing exited %d", code)
	}
	text := string(merged)
	noteAt := strings.Index(text, "\nJournals: ")
	tableAt := strings.Index(text, "RUN")
	if noteAt < 0 || tableAt < 0 || noteAt < tableAt {
		t.Fatalf("merged streams out of order (table at %d, journals at %d):\n%s", tableAt, noteAt, text)
	}
}

func TestRunsFailsWhenOutputCannotBeWritten(t *testing.T) {
	for _, populated := range []bool{false, true} {
		t.Run(strconv.FormatBool(populated), func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			if populated {
				start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
				seedClosedRun(t, journal.Summary{Start: start, End: start.Add(time.Second)})
			}
			var rendered bytes.Buffer
			if code := cmdRuns(&rendered, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
				t.Fatalf("listing exited %d", code)
			}
			for _, limit := range []int{0, rendered.Len() / 2, rendered.Len() - 1} {
				sink := &failWriter{remaining: limit}
				code, diagnostic := captureStderrFor(t, func() int {
					return cmdRuns(sink, report.Palette{}, 10, 0, nil, "", false)
				})
				if code != exitFail || !strings.Contains(diagnostic, "cannot write the run listing: "+io.ErrClosedPipe.Error()) {
					t.Fatalf("limit %d: exit %d, stderr %q", limit, code, diagnostic)
				}
				if sink.String() != rendered.String()[:limit] {
					t.Fatalf("limit %d: unexpected partial listing %q", limit, sink.String())
				}
			}
		})
	}
}

// failWriter takes at most remaining bytes and then fails with a closed pipe,
// so a test can drive the write-error path and still read what was accepted.
type failWriter struct {
	bytes.Buffer
	remaining int
}

func (w *failWriter) Write(p []byte) (int, error) {
	n := min(len(p), w.remaining)
	w.Buffer.Write(p[:n])
	w.remaining -= n
	if n < len(p) {
		return n, io.ErrClosedPipe
	}
	return n, nil
}

func TestRunsListsMeasuredElapsedWhenTheWallClockJumped(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)
	// NTP stepped the wall clock two hours forward during a 90-minute run.
	// End.Sub(Start) would list 2h30m; the measured elapsed is what Total
	// time printed when the run ended.
	seedClosedRun(t, journal.Summary{
		Start: start, End: start.Add(2*time.Hour + 90*time.Minute),
		Elapsed: (90 * time.Minute).Seconds(),
		Dirs:    []string{"/tmp/proj"},
	})
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	out := buf.String()
	if !strings.Contains(out, "1h30m") {
		t.Fatalf("DURATION should be the measured 1h30m, got:\n%s", out)
	}
	if strings.Contains(out, "2h30m") {
		t.Fatalf("DURATION used the wall-clock span after an NTP step:\n%s", out)
	}
}

func TestRunsListsNAWhenEndPrecedesStart(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 11, 1, 6, 30, 0, 0, time.UTC)
	// An old index row with no elapsed_s, and a wall clock that stepped
	// backward: End.Sub(Start) is negative, so DURATION prints n/a.
	seedClosedRun(t, journal.Summary{
		Start: start, End: start.Add(-time.Hour),
		Dirs: []string{"/tmp/proj"},
	})
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	if !strings.Contains(buf.String(), "n/a") {
		t.Fatalf("DURATION should be n/a when the wall clock stepped back, got:\n%s", buf.String())
	}
	if strings.Contains(buf.String(), "0s") {
		t.Fatalf("DURATION must not invent 0s for a negative wall span:\n%s", buf.String())
	}
}

func TestRunsListsAfterDeletedIndex(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := seedClosedRun(t, journal.Summary{
		Start: start, End: start.Add(90 * time.Second),
		Dirs: []string{"/tmp/proj"},
	})
	if err := os.Remove(filepath.Join(journal.Home(), "index.jsonl")); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing after a deleted index should exit %d, got %d", exitOK, code)
	}
	if !strings.Contains(buf.String(), id) {
		t.Fatalf("listing after a deleted index should still name the run:\n%s", buf.String())
	}
}

func TestShowPreservesExactNumbers(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Date(2026, 8, 26, 12, 0, 0, 0, time.UTC)
	runID := journal.NewRunID(now)
	j, err := journal.Open(runID, now)
	if err != nil {
		t.Fatal(err)
	}
	defer j.CloseQuiet()
	for _, seed := range []uint64{1<<53 + 1, 18446744073709551615} {
		j.Write(struct {
			Kind    string      `json:"ev"`
			Seed    uint64      `json:"seed"`
			Elapsed json.Number `json:"elapsed_s"`
		}{"run_start", seed, json.Number("1.0000000000000001")})
	}
	j.Flush()
	var buf bytes.Buffer
	if code := cmdShow(&buf, runID, false); code != exitOK {
		t.Fatalf("show exited %d", code)
	}
	for _, want := range []string{
		`"seed":9007199254740993`,
		`"seed":18446744073709551615`,
		`"elapsed_s":1.0000000000000001`,
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("show lost %s: %s", want, buf.String())
		}
	}
}

// The replayed line is a copy a reader pastes into an issue or a chat, so the
// account name has to come out of it the way it comes out of the JSON listing.
// The field on disk stays resolved: the run matches its locks and index rows
// against it.
func TestShowShortensTheAccountNameInTheReplayedDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GAUNTLET_HOME", filepath.Join(home, ".gauntlet"))
	runID := "20260826T120000Z-dead"
	dir := filepath.Join(journal.Home(), "runs", "2026-08-26")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"ev":"review_start","ts":"2026-08-26T12:00:00Z","dir":"` +
		filepath.Join(home, "src", "gauntlet") + `","review":"code"}`
	if err := os.WriteFile(filepath.Join(dir, runID+".jsonl"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if code := cmdShow(&buf, runID, false); code != exitOK {
		t.Fatalf("replaying a recorded run should exit %d, got %d", exitOK, code)
	}
	if strings.Contains(buf.String(), home) {
		t.Fatalf("the replay names the account:\n%s", buf.String())
	}
	if want := `"dir":"~/src/gauntlet"`; !strings.Contains(buf.String(), want) {
		t.Fatalf("replay = %q, want it to carry %s", buf.String(), want)
	}
	// The journal keeps it resolved: the run matches its own locks on it.
	raw, err := os.ReadFile(filepath.Join(dir, runID+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), home) {
		t.Fatalf("the replay shortened the field on disk:\n%s", raw)
	}
}

func TestShowSanitizesReplayedEvents(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	runID := "20260826T120000Z-dead"
	dir := filepath.Join(journal.Home(), "runs", "2026-08-26")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Valid JSON escapes: decoding yields a real ESC, BEL, and bidi pair.
	line := `{"ev":"merge\u001b[2J","ts":"2026-08-26T12:00:00Z","status":"conflict",` +
		`"text":"CONFLICT in evil\u001b]0;pwned\u0007.md \u202ebad\u202c.md"}`
	if err := os.WriteFile(filepath.Join(dir, runID+".jsonl"), []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if code := cmdShow(&buf, runID, false); code != exitOK {
		t.Fatalf("replaying a recorded run should exit %d, got %d", exitOK, code)
	}
	out := buf.String()
	for _, bad := range []string{"\x1b", "\x07", "\u202e", "\u202c"} {
		if strings.Contains(out, bad) {
			t.Errorf("replay emitted %q to the terminal: %q", bad, out)
		}
	}
	if !strings.Contains(out, "CONFLICT") || !strings.Contains(out, "evil") {
		t.Errorf("replay lost the readable content: %q", out)
	}
}

func TestShowReportsOutputFailure(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := journal.NewRunID(start)
	j, err := journal.Open(id, start)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "log", "text": "replay output"})
	if err := j.Close(journal.Summary{Start: start, End: start.Add(time.Second)}); err != nil {
		t.Fatal(err)
	}
	var rendered bytes.Buffer
	if code := cmdShow(&rendered, id, false); code != exitOK {
		t.Fatalf("replay exited %d, want %d", code, exitOK)
	}
	if want := "  log           {\"text\":\"replay output\"}\n"; rendered.String() != want {
		t.Fatalf("replay output = %q, want %q", rendered.String(), want)
	}
	out, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	if code := cmdShow(out, id, false); code != exitFail {
		t.Fatalf("failed replay output exited %d, want %d", code, exitFail)
	}
}

func TestShowRendersEventTimeFromOffsetStamp(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	runID := "20261101T063000Z-dead"
	dir := filepath.Join(journal.Home(), "runs", "2026-11-01")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	// 01:30 EST on US fall-back day: the hour happens twice, and only the
	// offset says which. The journal encoder writes time.Time this way;
	// UnmarshalText is the inverse, so the replay must not drop the prefix.
	stamp := time.Date(2026, 11, 1, 1, 30, 0, 0, time.FixedZone("EST", -5*3600))
	line, err := json.Marshal(struct {
		Ev   string    `json:"ev"`
		TS   time.Time `json:"ts"`
		Text string    `json:"text"`
	}{Ev: "log", TS: stamp, Text: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, runID+".jsonl"), append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if code := cmdShow(&buf, runID, false); code != exitOK {
		t.Fatalf("replaying a recorded run should exit %d, got %d", exitOK, code)
	}
	want := humanize.Clock(stamp)
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("replay lost the event time prefix %s: %q", want, buf.String())
	}
}

func TestRunsRendersMissingStartTimeAsNA(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	id := "20260102T150405Z-0001"
	j, err := journal.Open(id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(journal.Summary{
		Dirs: []string{"/tmp/proj"},
	}); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	if strings.Contains(buf.String(), "0001-01-01") {
		t.Fatalf("zero start time should not format as 0001-01-01, got:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "n/a") {
		t.Fatalf("zero start time should format as n/a, got:\n%s", buf.String())
	}
}

func TestShowTimeZero(t *testing.T) {
	if got := showTime(""); got != "" {
		t.Fatalf("showTime(\"\") = %q, want empty", got)
	}
	if got := showTime("0001-01-01T00:00:00Z"); got != "" {
		t.Fatalf("showTime(zero) = %q, want empty", got)
	}
	if got := showTime("invalid-timestamp"); got != "" {
		t.Fatalf("showTime(invalid) = %q, want empty", got)
	}
	stamp := time.Date(2026, 8, 25, 13, 15, 30, 0, time.UTC)
	want := humanize.Clock(stamp)
	if got := showTime(stamp.Format(time.RFC3339)); got != want {
		t.Fatalf("showTime(RFC3339) = %q, want %q", got, want)
	}
}

// A prune moves a run out of the listing; --restore is the only way back, so
// the command has to restore it, name it in the listing, and say which
// argument was wrong when it cannot.
func TestRunsRestoresAPrunedRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	ids := []string{
		journal.NewRunID(base),
		journal.NewRunID(base.Add(time.Hour)),
		journal.NewRunID(base.Add(2 * time.Hour)),
	}
	for i, id := range ids {
		j, err := journal.Open(id, base.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Close(journal.Summary{Start: base, End: base.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := journal.Prune(2); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if code := cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatalf("listing runs should exit %d, got %d", exitOK, code)
	}
	if !strings.Contains(buf.String(), ids[0]) {
		t.Fatalf("the listing does not name the recoverable run %s:\n%s", ids[0], buf.String())
	}
	if !strings.Contains(buf.String(), "gauntlet runs --restore") {
		t.Fatalf("the listing does not say how to restore %s:\n%s", ids[0], buf.String())
	}

	var restored bytes.Buffer
	if code := cmdRuns(&restored, report.Palette{}, 10, 0, nil, ids[0], false); code != exitOK {
		t.Fatalf("restoring %s should exit %d, got %d", ids[0], exitOK, code)
	}
	if !strings.Contains(restored.String(), ids[0]) {
		t.Fatalf("the restore did not name the run: %q", restored.String())
	}
	var after bytes.Buffer
	if code := cmdRuns(&after, report.Palette{}, 10, 0, nil, "", false); code != exitOK {
		t.Fatal("listing after the restore failed")
	}
	if !strings.Contains(after.String(), ids[0]) {
		t.Fatalf("the restored run is not in the listing:\n%s", after.String())
	}
	// A second restore converges: the run is already in the listing and
	// nothing of it is quarantined, so the retry succeeds and names the
	// run. Only a run sitting in both trees is a conflict (see journal's
	// TestRestoreRejectsARunFiledUnderAnotherShard).
	var again bytes.Buffer
	if code := cmdRuns(&again, report.Palette{}, 10, 0, nil, ids[0], false); code != exitOK {
		t.Fatalf("restoring twice: exit %d, want %d", code, exitOK)
	}
	if !strings.Contains(again.String(), ids[0]) {
		t.Fatalf("the second restore did not name the run: %q", again.String())
	}
	code, diagnostic := captureStderrFor(t, func() int {
		return cmdRuns(io.Discard, report.Palette{}, 10, 0, nil, journal.NewRunID(base.Add(9*time.Hour)), false)
	})
	if code != exitUsage || !strings.Contains(diagnostic, "not in the quarantine") {
		t.Fatalf("restoring an unpruned run: exit %d, stderr %q", code, diagnostic)
	}
}

// A run with a checkpoint on disk is unfinished history `gauntlet resume`
// may continue, so restoring its pruned journal into the listing would
// claim it finished while resume is about to re-run its tail. The restore
// refuses until the checkpoint settles; dropping it re-opens the restore.
func TestRunsRefusesToRestoreARunWithACheckpoint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	base := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := journal.NewRunID(base)
	keep := journal.NewRunID(base.Add(time.Hour))
	for i, rid := range []string{id, keep} {
		j, err := journal.Open(rid, base.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Close(journal.Summary{Start: base, End: base.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := journal.Prune(1); err != nil {
		t.Fatal(err)
	}
	path, err := checkpointPath(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, diagnostic := captureStderrFor(t, func() int {
		return cmdRuns(io.Discard, report.Palette{}, 10, 0, nil, id, false)
	})
	if code == exitOK || !strings.Contains(diagnostic, "checkpoint") {
		t.Fatalf("restoring over a live checkpoint: exit %d, stderr %q", code, diagnostic)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := cmdRuns(&out, report.Palette{}, 10, 0, nil, id, false); code != exitOK {
		t.Fatalf("restore after the checkpoint settled: exit %d, want %d", code, exitOK)
	}
}

// An index that has been pruned to nothing is exactly the case where the
// quarantine is the only place the history is, so the recoverable runs are
// named even with no rows to list: the note and journal path print past the
// table's early return.
func TestRunsNamesRecoverableRunsWithAnEmptyListing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	ids := []string{journal.NewRunID(start), journal.NewRunID(start.Add(time.Hour))}
	for i, id := range ids {
		j, err := journal.Open(id, start.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Close(journal.Summary{Start: start, End: start.Add(time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := journal.Prune(1); err != nil {
		t.Fatal(err)
	}
	// Prune keeps the newest run, so emptying the listing takes the survivor
	// with it. That is the state a lost index and a rotated journal leave
	// behind: nothing listed, and everything still on disk.
	for _, gone := range []string{
		filepath.Join(home, "runs", "2026-01-02", ids[1]+".jsonl"),
		filepath.Join(home, "index.jsonl"),
	} {
		if err := os.Remove(gone); err != nil {
			t.Fatal(err)
		}
	}

	var buf bytes.Buffer
	code, diagnostic := captureStderrFor(t, func() int {
		return cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false)
	})
	if code != exitOK {
		t.Fatalf("an empty listing should still exit %d, got %d", exitOK, code)
	}
	if !strings.Contains(buf.String(), "No runs recorded yet") {
		t.Fatalf("the empty listing is not reported:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), ids[0]) || !strings.Contains(buf.String(), "gauntlet runs --restore") {
		t.Fatalf("the recoverable run %s is not named on an empty listing:\n%s", ids[0], buf.String())
	}
	// The listing shortens the journal path when under the user's home.
	if want := normalize.RedactHome(filepath.Join(home, "runs")); !strings.Contains(diagnostic, want) {
		t.Fatalf("the journal path is missing from stderr:\n%s", diagnostic)
	}
}

// A listing is a transcript people paste into an issue or a chat, and the
// account name is in a resolved path under the operator's home. The JSON form
// already shortens every path it prints; the human form printed two of the
// same ones whole, so a pasted listing named the operator where the same
// listing as JSON did not.
func TestRunsTableKeepsTheAccountNameOut(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GAUNTLET_HOME", filepath.Join(home, ".gauntlet"))

	var buf bytes.Buffer
	_, diagnostic := captureStderrFor(t, func() int {
		return cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false)
	})
	for name, out := range map[string]string{
		"stdout": buf.String(),
		"stderr": diagnostic,
	} {
		if strings.Contains(out, home) {
			t.Errorf("%s names the account:\n%s", name, out)
		}
	}
	if !strings.Contains(buf.String(), "No runs recorded yet under ~") {
		t.Errorf("the empty listing lost its state root, or is not shortened:\n%s", buf.String())
	}
}

// `gauntlet runs --json` exists for a script, so the contract is what a parser
// sees: stdout carries one JSON document and nothing else. The table's legend,
// its column layout, and the journal path on stderr are for a person, and the
// path is in the object instead, so a pipe is never split by a note.
func TestRunsJSONIsOneDocumentOnStdout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	j, err := journal.Open(journal.NewRunID(start), start)
	if err != nil {
		t.Fatal(err)
	}
	stats := &runner.Stats{}
	stats.Add(runner.Result{Status: runner.StatusOK})
	stats.Add(runner.Result{Status: runner.StatusOK})
	stats.Add(runner.Result{Status: runner.StatusOK})
	writeSummary(j, nil, start, start.Add(90*time.Second), 90*time.Second, []string{"/tmp/proj"}, nil,
		[]*dirRun{{loops: 2, stats: stats}}, 0, defaultKeepRuns)

	code, got := captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	if code != exitOK {
		t.Fatalf("runs --json exited %d", code)
	}
	var doc struct {
		Home     string            `json:"home"`
		Journals string            `json:"journals"`
		Runs     []journal.Summary `json:"runs"`
		Pruned   []string          `json:"pruned"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	// Both paths are written with the home directory shortened: this document
	// is the one an archive job carries off the machine, and a resolved path
	// under /home/<account> names the operator in every copy.
	wantHome := normalize.RedactHome(home)
	wantJournals := normalize.RedactHome(filepath.Join(home, "runs"))
	if doc.Home != wantHome || doc.Journals != wantJournals {
		t.Errorf("state paths: home %q, journals %q, want %q and %q",
			doc.Home, doc.Journals, wantHome, wantJournals)
	}
	if strings.Contains(doc.Home, os.Getenv("USER")) && os.Getenv("USER") != "" {
		t.Errorf("state paths carry the account name (%q); they should not", doc.Home)
	}
	if len(doc.Runs) != 1 {
		t.Fatalf("got %d runs, want 1:\n%s", len(doc.Runs), got)
	}
	// Counts are numbers, not the table's humanized columns: a consumer sums
	// them, and "n/a" would be a string where the field promises a count.
	if doc.Runs[0].OK != 3 || doc.Runs[0].Reviews != 3 || doc.Runs[0].Loops != 2 {
		t.Errorf("counts did not survive: %+v", doc.Runs[0])
	}
	// The rendered row says whether its timeout count is known. The index
	// row cannot: json drops a false bool, so the two shapes encode the same
	// there and a consumer has nothing else to go on.
	if !strings.Contains(got, `"timeouts_known": true`) {
		t.Errorf("the row does not say its timeout count is known:\n%s", got)
	}
	// The marker lives on the index, where a later listing re-reads it.
	// Putting it in this document would let a consumer write the row back
	// and make every old row claim a split it does not have, so the JSON
	// form says the same fact as timeouts_known and leaves the marker out.
	if strings.Contains(got, "timeouts_folded") {
		t.Errorf("the JSON row carries the index marker:\n%s", got)
	}
	if doc.Pruned == nil {
		t.Error("pruned should be an empty array, not null: a consumer reading it gets no list either way")
	}
	// The table's own text is what a parser would trip over first.
	for _, human := range []string{"RUN ", "STARTED", "FAILED counts failures, timeouts", "No runs recorded"} {
		if strings.Contains(got, human) {
			t.Errorf("stdout carries the human listing (%q):\n%s", human, got)
		}
	}
}

// The JSON document is the copy an archive job, a dashboard, or a script
// carries off the machine, so it must name no OS account the way the journal's
// free text does not. The state root is a fact about the install, not a run, and
// "~" is the spelling the operator recognizes, so shortening it costs a consumer
// nothing. A root that does not sit under the home directory (a GAUNTLET_HOME
// elsewhere, a CI cache) comes out whole: there is no account in it to take out.
func TestRunsJSONKeepsTheAccountNameOut(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GAUNTLET_HOME", "")

	code, got := captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	if code != exitOK {
		t.Fatalf("runs --json exited %d:\n%s", code, got)
	}
	if strings.Contains(got, home) {
		t.Fatalf("the listing names the account:\n%s", got)
	}
	var doc struct {
		Home     string `json:"home"`
		Journals string `json:"journals"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if want := "~/.local/state/gauntlet"; doc.Home != want {
		t.Errorf("home = %q, want %q", doc.Home, want)
	}
	if want := "~/.local/state/gauntlet/runs"; doc.Journals != want {
		t.Errorf("journals = %q, want %q", doc.Journals, want)
	}
}

// A row's own paths are the other half of the account name in that document.
// The index keeps them resolved, because the listing and the history matcher
// resolve a path the person typed against them, but nothing resolves the
// rendered ones: a reviewed tree under the operator's home is /home/<account>/
// in every copy of this JSON that is kept, and the field a consumer reads to
// know which project a run covered is the last place the account should be.
func TestRunsJSONShortensTheRunPathsToo(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "src", "gauntlet")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("GAUNTLET_HOME", filepath.Join(home, ".gauntlet"))
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	seedClosedRun(t, journal.Summary{Start: start, End: start, Dirs: []string{proj}})

	code, got := captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	if code != exitOK {
		t.Fatalf("runs --json exited %d:\n%s", code, got)
	}
	if strings.Contains(got, home) {
		t.Fatalf("a run row names the account:\n%s", got)
	}
	var doc struct {
		Runs []journal.Summary `json:"runs"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if len(doc.Runs) != 1 {
		t.Fatalf("got %d runs, want 1:\n%s", len(doc.Runs), got)
	}
	if want := "~/src/gauntlet"; len(doc.Runs[0].Dirs) != 1 || doc.Runs[0].Dirs[0] != want {
		t.Errorf("dirs = %q, want [%q]", doc.Runs[0].Dirs, want)
	}
	if want := "~/.gauntlet/runs/2026-01-02/" + doc.Runs[0].RunID + ".jsonl"; doc.Runs[0].Path != want {
		t.Errorf("path = %q, want %q", doc.Runs[0].Path, want)
	}
	// The index row keeps the resolved paths: the listing and the history
	// matcher resolve against them, and a shortened row would break both.
	row := journal.Summary{Path: filepath.Join(home, ".gauntlet", "runs", "x.jsonl"), Dirs: []string{proj}}
	if got := redactSummaryPaths([]journal.Summary{row}); got[0].Path == row.Path || got[0].Dirs[0] == row.Dirs[0] {
		t.Errorf("the input row was rewritten in place: %+v", row)
	}
	// A tree outside the home directory holds no account name, so it comes out
	// whole rather than mangled.
	outside := journal.Summary{Path: "/var/cache/gauntlet/runs/x.jsonl", Dirs: []string{"/srv/proj"}}
	if got := redactSummaryPaths([]journal.Summary{outside}); got[0].Path != outside.Path || got[0].Dirs[0] != outside.Dirs[0] {
		t.Errorf("a path outside the home was rewritten: %+v", got[0])
	}
}

// An empty history is an empty list, not a sentence: `gauntlet runs --json` is
// the call a dashboard makes on a machine that has never run a review, and a
// message on that stream is a parse error there.
func TestRunsJSONOnAnEmptyHistoryIsAnEmptyList(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	code, got := captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	if code != exitOK {
		t.Fatalf("an empty history should exit %d, got %d", exitOK, code)
	}
	var doc struct {
		Runs []journal.Summary `json:"runs"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if doc.Runs == nil || len(doc.Runs) != 0 {
		t.Fatalf("runs should be [], got %#v", doc.Runs)
	}
	if !strings.Contains(got, `"runs": []`) {
		t.Errorf("an empty list should serialize as an array:\n%s", got)
	}
}

// A row written before timeouts was its own field counted deadlines inside
// failed. The JSON form has to say that count is unknown and omit the zero,
// rather than hand a consumer a timeouts of 0 beside a failed that already
// holds the deadlines. The index marker stays out of the document: it is what
// a later listing re-reads, and a rendered row written back would make every
// old row claim the split.
func TestRunsJSONOmitsTheTimeoutCountOnAFoldedRow(t *testing.T) {
	folded := journal.Summary{RunID: "20260101T000000Z-abcd", Reviews: 2, OK: 1, Failed: 1, Folded: true}
	got, err := presentSummaries([]journal.Summary{folded}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	if known, _ := obj["timeouts_known"].(bool); known {
		t.Fatalf("a folded row claims its timeout count is known: %s", raw)
	}
	if _, present := obj["timeouts"]; present {
		t.Fatalf("a folded row carries a timeouts count: %s", raw)
	}
	if _, present := obj["timeouts_folded"]; present {
		t.Fatalf("a folded row carries the index marker: %s", raw)
	}
	// Decode with UseNumber: a plain decode reads every JSON number as
	// float64, where a count past 2^53 rounds to a neighbour and this
	// equality would pass for the wrong value (the same trap
	// TestShowPreservesExactNumbers pins on the replay path).
	var numObj map[string]any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&numObj); err != nil {
		t.Fatal(err)
	}
	if numObj["failed"] != json.Number("1") {
		t.Fatalf("failed = %v, want 1: %s", numObj["failed"], raw)
	}
}

// The document answers "is what survived complete", which is the question a
// restore asks: a copied state root arrives with its journals and its
// quarantine and no derived index, and the counts have to come from the tree.
func TestRunsJSONCountsARestoredTreeWithoutItsIndex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	start := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	for i, id := range []string{
		"20260102T150405Z-1", "20260102T160405Z-2",
	} {
		at := start.Add(time.Duration(i) * time.Hour)
		j, err := journal.Open(id, at)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Close(journal.Summary{
			Start: at, End: at.Add(time.Minute), Dirs: []string{"/tmp/proj"},
			Loops: 1, Reviews: 1, OK: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	// One run past the bound, so the archive carries a quarantined journal as
	// well as a listed one.
	if _, err := journal.Prune(1); err != nil {
		t.Fatal(err)
	}
	// The index is derived, and the documented archive leaves it behind.
	if err := os.Remove(filepath.Join(home, "index.jsonl")); err != nil {
		t.Fatal(err)
	}

	code, got := captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	if code != exitOK {
		t.Fatalf("runs --json exited %d on a restored tree", code)
	}
	var doc struct {
		Runs    []journal.Summary `json:"runs"`
		History struct {
			Journals  int `json:"journals"`
			Rows      int `json:"rows"`
			Disagreed int `json:"disagreed"`
			Pruned    int `json:"pruned"`
			Truncated int `json:"truncated"`
			Agents    int `json:"agents"`
			Presets   int `json:"presets"`
		} `json:"history"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if len(doc.Runs) != 1 {
		t.Fatalf("the restored tree lists %d runs, want the one inside the bound:\n%s", len(doc.Runs), got)
	}
	h := doc.History
	// The row the listing rebuilt from the journal counts, and the two copies
	// agree: nothing is missing, so a restore is not reported as a hole.
	if h.Journals != 1 || h.Rows != 1 || h.Disagreed != 0 {
		t.Errorf("history = %+v, want one journal, one row, no disagreement", h)
	}
	if h.Pruned != 1 {
		t.Errorf("history reports %d quarantined runs, want 1:\n%s", h.Pruned, got)
	}
	// Every journal in the archive is whole, which the counts above cannot say:
	// a run cut off mid-line is still a run, and still has its index row.
	if h.Truncated != 0 {
		t.Errorf("history reports %d journals cut mid-line, want none:\n%s", h.Truncated, got)
	}
	// The archive holds no agents.json, so the count is zero. The member is
	// present either way, which is the point: a document that dropped it would
	// leave a restore script comparing two trees on a set the count no longer
	// covers, and the definitions it lost are the one member nothing else
	// reports.
	if h.Agents != 0 {
		t.Errorf("history reports %d agent definitions on a tree with no agents.json, want 0:\n%s", h.Agents, got)
	}
	// Same for presets: the member is present at zero on a tree with no
	// presets directory, so a restore script comparing two trees never
	// reads an absent field as a zero it cannot distinguish from loss.
	if h.Presets != 0 {
		t.Errorf("history reports %d presets on a tree with no presets directory, want 0:\n%s", h.Presets, got)
	}

	// A page past the end never lists a row, but the rebuild still runs:
	// Recent reconstructs missing rows from the journals regardless of the
	// --offset page. Put the index back to missing and ask for that page.
	if err := os.Remove(filepath.Join(home, "index.jsonl")); err != nil {
		t.Fatal(err)
	}
	code, got = captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json", "--offset", "5"})
	})
	if code != exitOK {
		t.Fatalf("offset past the end exited %d on a restored tree", code)
	}
	var empty struct {
		Runs    []journal.Summary `json:"runs"`
		Total   int               `json:"total"`
		History struct {
			Journals  int `json:"journals"`
			Rows      int `json:"rows"`
			Disagreed int `json:"disagreed"`
		} `json:"history"`
	}
	if err := json.Unmarshal([]byte(got), &empty); err != nil {
		t.Fatalf("empty page is not one JSON document: %v\n%s", err, got)
	}
	if len(empty.Runs) != 0 || empty.Total != 1 {
		t.Fatalf("empty page = %d runs, total %d, want 0 and 1:\n%s", len(empty.Runs), empty.Total, got)
	}
	if empty.History.Journals != 1 || empty.History.Rows != 1 || empty.History.Disagreed != 0 {
		t.Errorf("empty page history = %+v, want one journal, one row, no disagreement", empty.History)
	}
	shard := filepath.Join(home, "runs", "2026-01-02")
	entry, err := os.ReadDir(shard)
	if err != nil {
		t.Fatal(err)
	}
	cutJournalTail(t, strings.TrimSuffix(entry[0].Name(), ".jsonl"))

	// The archive job copied the tree with a run still writing, so the copy is
	// short. The run still lists and its row still agrees; the count is the
	// only thing that says its last events are gone.
	_, got = captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if doc.History.Truncated != 1 {
		t.Errorf("history reports %d journals cut mid-line, want 1:\n%s", doc.History.Truncated, got)
	}
}

// A journal cut mid-line lists as a complete, shorter run: the half-line every
// reader drops is the only evidence its tail is gone. `gauntlet runs` is where
// an operator checks a restored tree against what it remembers, so the table
// names the shortfall and the exit code reports it the way it reports a journal
// that could not be read at all. Without it the default form is the one view of
// the history that cannot tell a whole archive from a short one, while
// `--json` and `doctor` both can.
func TestRunsTableReportsAJournalCutMidLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := "20260102T150405Z-1"
	j, err := journal.Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(journal.Summary{
		Start: at, End: at.Add(time.Minute), Dirs: []string{"/tmp/proj"},
		Loops: 1, Reviews: 1, OK: 1,
	}); err != nil {
		t.Fatal(err)
	}

	// An archive job copied the tree with a run still writing it.
	cutJournalTail(t, id)

	var buf bytes.Buffer
	code, _ := captureStderrFor(t, func() int {
		return cmdRuns(&buf, report.Palette{}, 10, 0, nil, "", false)
	})
	// The row is still printed: a listing that names what it missed beats no
	// listing, the same rule the unreadable journal follows.
	if !strings.Contains(buf.String(), id) {
		t.Errorf("the run is missing from the listing:\n%s", buf.String())
	}
	if !strings.Contains(buf.String(), "1 journal ends mid-line") {
		t.Errorf("a journal that ends mid-line is not named:\n%s", buf.String())
	}
	if code != exitFail {
		t.Errorf("a listing that came back short should exit %d, got %d", exitFail, code)
	}
}

// The document already carried the count; it is the exit code that was the
// other half of the answer. A script checking whether the history it just read
// is whole reads the exit code first, and a clean one next to a short archive
// is the silent failure the count alone does not prevent.
func TestRunsJSONFailsOnACutJournal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	id := "20260102T150405Z-1"
	j, err := journal.Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(journal.Summary{Start: at, End: at.Add(time.Minute), Dirs: []string{"/tmp/proj"}}); err != nil {
		t.Fatal(err)
	}
	cutJournalTail(t, id)

	code, got := captureFD(t, &os.Stdout, func() int {
		return run([]string{"runs", "--json"})
	})
	var doc struct {
		History struct {
			Truncated int `json:"truncated"`
		} `json:"history"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("stdout is not one JSON document: %v\n%s", err, got)
	}
	if doc.History.Truncated != 1 {
		t.Errorf("history reports %d journals cut mid-line, want 1:\n%s", doc.History.Truncated, got)
	}
	if code != exitFail {
		t.Errorf("runs --json exited %d on a short archive, want %d", code, exitFail)
	}
}

// --json is an alias of --output json on every command, including a bare
// gauntlet (wantsJSON in flags.go).
func TestJSONSelectsOutputOnEveryCommand(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	for _, argv := range [][]string{{"doctor", "--json"}, {"--json"}, {"version", "-o", "json"}} {
		opts, err := parseFlags(argv)
		if err != nil {
			t.Errorf("%v: %v", argv, err)
			continue
		}
		if !opts.wantsJSON() || opts.output != "json" {
			t.Errorf("%v: output %q, want json", argv, opts.output)
		}
	}
}

func TestShowReplaysAndRedactsControlChanges(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	runID := journal.NewRunID(now)
	j, err := journal.Open(runID, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(runner.Event{Kind: runner.EvLog, Time: now, Control: &runner.ControlChange{
		Action: "agent-pin", Target: "operator@example.com", Value: "claude",
		Boundary: "next dispatch decision",
	}})
	if err := j.CloseQuiet(); err != nil {
		t.Fatal(err)
	}
	for _, asJSON := range []bool{false, true} {
		var out bytes.Buffer
		if code := cmdShow(&out, runID, asJSON); code != exitOK {
			t.Fatalf("show exited %d", code)
		}
		got := out.String()
		if strings.Contains(got, "operator@example.com") || !strings.Contains(got, "agent-pin") ||
			!strings.Contains(got, "next dispatch decision") {
			t.Fatalf("show (JSON %t) = %q", asJSON, got)
		}
	}
}
