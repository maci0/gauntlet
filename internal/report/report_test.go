// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/runner"
)

// TestReporterStampsUntimedLinesFromItsClock pins the one line the Reporter
// timestamps itself: a log event published before the bus could stamp it. The
// stamp comes from the injected clock, the run's own, so a transcript of a
// replayed run reads the same clock end to end.
func TestReporterStampsUntimedLinesFromItsClock(t *testing.T) {
	stamp := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	var out bytes.Buffer
	r := &Reporter{Out: &out, Now: func() time.Time { return stamp }}
	r.handle(runner.Event{Kind: runner.EvLog, Text: "untimed"})
	if got, want := out.String(), "["+humanize.Clock(stamp)+"] untimed\n"; got != want {
		t.Fatalf("untimed line = %q, want %q", got, want)
	}

	// A timed event keeps its own stamp, and a Reporter with no clock still
	// falls back to wall time rather than the zero instant.
	out.Reset()
	r.handle(runner.Event{Kind: runner.EvLog, Text: "timed",
		Time: stamp.Add(time.Minute)})
	if got, want := out.String(), "["+humanize.Clock(stamp.Add(time.Minute))+"] timed\n"; got != want {
		t.Fatalf("timed line = %q, want %q", got, want)
	}
	out.Reset()
	// Exact shape, not HasPrefix+Contains: "["+any garbage+"] wall" would
	// pass the loose form, letting a broken Clock (wrong offset, zero
	// instant 00:00:00+0000, dropped zone) through. The stamp must be a
	// 13-char humanize.Clock value bracketed, then " wall\n", and it must
	// read within a second of time.Now() — the fallback is wall time, so
	// a zero-instant or epoch stamp is the bug this clause guards.
	plain := &Reporter{Out: &out}
	before := time.Now().Add(-time.Second)
	plain.handle(runner.Event{Kind: runner.EvLog, Text: "wall"})
	after := time.Now().Add(time.Second)
	got := out.String()
	clockStr, ok := strings.CutSuffix(strings.TrimPrefix(got, "["), "] wall\n")
	if !ok || len(got) != 21 || got[0] != '[' || got[14] != ']' || len(clockStr) != 13 {
		t.Fatalf("an unconfigured Reporter printed %q, want \"[<13-char Clock>] wall\\n\"", got)
	}
	// The 13-char stamp must be Clock of an instant in [before, after]
	// (Clock drops sub-second part, so enumerate the seconds that window
	// spans): a zero-instant stamp (00:00:00…) or a fixed-offset bug
	// lands outside it.
	wantStamps := map[string]bool{}
	for at := before.Truncate(time.Second); !at.After(after); at = at.Add(time.Second) {
		wantStamps[humanize.Clock(at)] = true
	}
	if !wantStamps[clockStr] {
		t.Fatalf("unconfigured Reporter stamp %q not a wall-clock Clock value in [%v, %v] (got %q)", clockStr, before, after, got)
	}
}

// The plain Reporter's one line kind that its own text does not identify is an
// error the agent reported: a diff carries the sign, a result line says
// RESULT:, reasoning is italic, progress says what it is doing. So the error
// has to be marked in the line itself, and it has to survive a monochrome
// terminal, which is what --no-color and NO_COLOR leave behind and what a
// reader who cannot separate the hues is looking at either way (SC 1.4.1).
// This path is the one a screen reader and a pipe read, so the dashboard's
// mark cannot be the only place it exists.
func TestReporterMarksAgentErrorsWithoutColor(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out}
	for _, ev := range []runner.Event{
		{Kind: runner.EvOutput, Review: "sec-review", Text: "reading main.go", LineKind: normalize.Plain},
		{Kind: runner.EvOutput, Review: "sec-review", Text: "the build failed on line 12", LineKind: normalize.Error},
		{Kind: runner.EvOutput, Review: "sec-review", Text: "+ added a line", LineKind: normalize.DiffAdd},
	} {
		r.handle(ev)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("the Reporter drew %d rows, want 3:\n%s", len(lines), out.String())
	}
	if strings.Contains(lines[0], "!") || strings.Contains(lines[2], "!") {
		t.Fatalf("a line that names itself carries the error mark anyway:\n%s", out.String())
	}
	if !strings.Contains(lines[1], "│ !the build failed on line 12") {
		t.Fatalf("an agent error is not marked, so --no-color leaves it as narration:\n%s", out.String())
	}
	// The mark rides in the line's own style, so with color on it is one red
	// run rather than a colored glyph in front of uncolored text.
	if got := (&Reporter{Pal: Palette{On: true}}).paint(normalize.Error, "boom"); got != "\x1b[31m!boom\x1b[0m" {
		t.Fatalf("the marked error line is %q, want the mark inside the line's own style", got)
	}
}

// TestReporterRendersEveryEventKind pins what a headless run prints per event
// kind: logs get their timestamp, output its lane prefix and repeat marker, a
// merge only the runner's own log line, and a loop end carries its tally.
func TestReporterRendersEveryEventKind(t *testing.T) {
	ins, del := 12, 3
	events := []runner.Event{
		{Kind: runner.EvRunStart, Seed: 7},
		{Kind: runner.EvLog, Dir: "/repo/b", Text: "starting"},
		{Kind: runner.EvOutput, Review: "sec-review", Text: "+new",
			LineKind: normalize.DiffAdd, Repeat: 2},
		{Kind: runner.EvMerge, Review: "ok-review", Branch: "gauntlet/x/ok-review",
			Status: runner.StatusOK},
		{Kind: runner.EvLog, Text: "MERGE CONFLICT: sec-review kept on branch gauntlet/x/sec-review (CONFLICT in main.go)"},
		{Kind: runner.EvMerge, Review: "sec-review", Branch: "gauntlet/x/sec-review",
			Status: runner.StatusConflict, Text: "CONFLICT in main.go"},
		{Kind: runner.EvLoopEnd, Loop: 1, Elapsed: 92, Ins: &ins, Del: &del},
	}
	var out bytes.Buffer
	r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
	for _, ev := range events {
		r.handle(ev)
	}
	got := out.String()
	for _, want := range []string{
		"seed 7, rerun with --seed 7",
		"[b] starting",
		"sec-review │ +new (x2)",
		"MERGE CONFLICT: sec-review kept on branch gauntlet/x/sec-review (CONFLICT in main.go)",
		"=== Loop 1 complete in 1m32s, +12/-3 lines ===",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("report is missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ok-review") {
		t.Errorf("a clean merge was announced:\n%s", got)
	}
	if n := strings.Count(got, "MERGE CONFLICT"); n != 1 {
		t.Errorf("one conflict was announced %d times:\n%s", n, got)
	}

	out.Reset()
	quiet := &Reporter{Out: &out, Quiet: true}
	quiet.handle(runner.Event{Kind: runner.EvOutput, Review: "sec-review", Text: "chatter"})
	if out.Len() != 0 {
		t.Fatalf("quiet mode still printed agent output:\n%s", out.String())
	}
	quiet.handle(runner.Event{Kind: runner.EvLog, Text: "kept"})
	if !strings.Contains(out.String(), "kept") {
		t.Fatalf("quiet mode dropped a log line:\n%s", out.String())
	}

	out.Reset()
	r.handle(runner.Event{Kind: runner.EvLoopEnd, Loop: 2, Elapsed: 45})
	if strings.Contains(out.String(), "lines") {
		t.Fatalf("a loop with unmeasured lines invented a tally:\n%s", out.String())
	}

	// An elapsed the decoder refused is missing, not zero: "0s" reads as a
	// loop that took no time at all, which is a measurement nobody made.
	out.Reset()
	r.handle(runner.Event{Kind: runner.EvLoopEnd, Loop: 3})
	if !strings.Contains(out.String(), "Loop 3 complete in n/a") {
		t.Fatalf("a refused elapsed was rendered as a duration:\n%s", out.String())
	}
}

func TestReporterConsumeDrainsUntilClosed(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out}
	ch := make(chan runner.Event, 3)
	ch <- runner.Event{Kind: runner.EvLog, Text: "first"}
	ch <- runner.Event{Kind: runner.EvLog, Text: "second"}
	ch <- runner.Event{Kind: runner.EvLog, Text: "third"}
	close(ch)

	r.Consume(ch)
	got := out.String()
	for _, want := range []string{"first", "second", "third"} {
		if !strings.Contains(got, want) {
			t.Errorf("Consume missing %q:\n%s", want, got)
		}
	}
}

// main.go shares one Reporter between its Consume goroutine and the Logf
// header lines it writes before the run starts. Under -race, that sharing
// must not touch the writer concurrently: bytes.Buffer is not goroutine-safe,
// so a race here proves the header lines and the event stream can interleave.
func TestReporterIsSafeForConcurrentLogf(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out}
	ch := make(chan runner.Event, 16)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.Consume(ch)
	}()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				r.Logf(time.Time{}, "header")
			}
		})
	}
	for range 8 {
		ch <- runner.Event{Kind: runner.EvLog, Text: "event"}
	}
	close(ch)
	wg.Wait()
	<-done
	if got := strings.Count(out.String(), "header\n"); got != 400 {
		t.Fatalf("header lines = %d, want 400:\n%s", got, out.String())
	}
}

// Concurrent Logf lines must be whole lines, byte-equal to the sequential
// form: the lock's contract is no interleaving inside a line, not only no
// data race. Counting lines alone passes a writer that wedges half of one
// line inside another while keeping the newline count.
func TestReporterConcurrentLogfLinesAreWhole(t *testing.T) {
	stamp := time.Date(2026, 8, 25, 12, 0, 0, 0, time.UTC)
	render := func(n int) string {
		var buf bytes.Buffer
		r := &Reporter{Out: &buf, Now: func() time.Time { return stamp }}
		for range n {
			r.Logf(time.Time{}, "header line with enough bytes to split")
		}
		return buf.String()
	}
	want := render(400)
	var out bytes.Buffer
	r := &Reporter{Out: &out, Now: func() time.Time { return stamp }}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 8 {
		wg.Go(func() {
			<-start
			for range 50 {
				r.Logf(time.Time{}, "header line with enough bytes to split")
			}
		})
	}
	close(start)
	wg.Wait()
	if got := out.String(); got != want {
		t.Fatalf("concurrent lines differ from sequential form:\ngot:\n%q\nwant:\n%q", got, want)
	}
	if got := strings.Count(out.String(), "header line with enough bytes to split\n"); got != 400 {
		t.Fatalf("whole lines = %d, want 400:\n%s", got, out.String())
	}
}

// The prefix is the event's instant, not when the line was printed: a
// buffered log would otherwise shift every timestamp, and a replay would
// disagree with the live run.
func TestReporterLogsTheEventTime(t *testing.T) {
	stamp := time.Date(2026, 11, 1, 1, 30, 0, 0, time.FixedZone("EST", -5*3600))
	var out bytes.Buffer
	r := &Reporter{Out: &out}
	r.handle(runner.Event{Kind: runner.EvLog, Text: "hello", Time: stamp})
	want := "[" + humanize.Clock(stamp) + "]"
	if !strings.Contains(out.String(), want) {
		t.Fatalf("logged %q, want the event time prefix %s", out.String(), want)
	}
}

// The directory tag and the review name are the reviewed repository's to
// choose: a directory can hold an escape sequence, and a project prompt's
// stem can hold one too. Both reach an agent-output line through a write that
// does not go through Logf, the one place that sanitizes, so they are cleaned
// where the line is built.
func TestReporterSanitizesTheOutputPrefix(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
	r.handle(runner.Event{
		Kind:   runner.EvOutput,
		Dir:    "/repo/evil\x1b[31mred\x07",
		Review: "ok-\x1b[2Jreview",
		Text:   "line",
	})
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("the output prefix passed an escape or a BEL to the terminal: %q", got)
	}
	if !strings.Contains(got, "line") {
		t.Fatalf("sanitizing dropped the visible text: %q", got)
	}
	// The same fields on a log line are already covered by Logf; both paths
	// have to answer alike, or the choice of event kind decides what a reader
	// sees.
	out.Reset()
	r.handle(runner.Event{
		Kind: runner.EvLog,
		Dir:  "/repo/evil\x1b[31mred\x07",
		Text: "note",
	})
	if strings.ContainsAny(out.String(), "\x1b\x07") {
		t.Fatalf("the log tag passed an escape or a BEL to the terminal: %q", out.String())
	}
}

// paint is one output line as writePainted styles it, without its prefix.
func (r *Reporter) paint(k normalize.Kind, text string) string {
	r.outBuf.Reset()
	r.writePainted(k, text)
	return r.outBuf.String()
}

// Styling is how a headless run's output lines are told apart once color is
// off: a diff removal, a diff header, and a reasoning line each carry their
// own style even monochrome, and the palette is the only place that choice
// lives. Pinning every branch means a swap (red for bold, green for dim)
// fails here instead of silently recoloring a pasted patch.
func TestReporterPaintsEveryLineKind(t *testing.T) {
	r := &Reporter{Pal: Palette{On: true}}
	cases := []struct {
		kind normalize.Kind
		text string
		want string
	}{
		{normalize.DiffAdd, "+new", "\x1b[32m+new\x1b[0m"},
		{normalize.DiffDel, "-old", "\x1b[31m-old\x1b[0m"},
		{normalize.DiffMeta, "diff --git a/main.go b/main.go",
			"\x1b[1mdiff --git a/main.go b/main.go\x1b[0m"},
		{normalize.Thinking, "working through the parse",
			"\x1b[2;3mworking through the parse\x1b[0m"},
		{normalize.Error, "boom", "\x1b[31m!boom\x1b[0m"},
		{normalize.Plain, "plain line", "plain line"},
	}
	for _, c := range cases {
		if got := r.paint(c.kind, c.text); got != c.want {
			t.Errorf("paint(%v, %q) = %q, want %q", c.kind, c.text, got, c.want)
		}
	}
	// Color off: every kind renders as its bare text, except Error, whose
	// mark must survive monochrome (see TestReporterMarksAgentErrorsWithoutColor).
	plain := &Reporter{Pal: Palette{On: false}}
	for _, c := range cases {
		want := c.text
		if c.kind == normalize.Error {
			want = "!" + c.text
		}
		if got := plain.paint(c.kind, c.text); got != want {
			t.Errorf("paint with color off (%v, %q) = %q, want %q", c.kind, c.text, got, want)
		}
	}
}

// TestSummaryAggregatesAcrossDirectories pins the end-of-run block scripts
// parse: fixed sections, totals merged over directories, the token rate and
// reasoning floor, and a failure list that says why each review failed.
func TestSummaryAggregatesAcrossDirectories(t *testing.T) {
	d1 := Dir{Loops: 1, Stats: &runner.Stats{}}
	d1.Stats.Add(runner.Result{Review: "a-review", Agent: agent.Spec{Tool: "claude"},
		Status: runner.StatusOK, Tokens: 100, Thinking: 25, Elapsed: 4 * time.Second,
		Ins: 5, Del: 2, HaveLines: true, Branch: "gauntlet/stack/a", Base: "main",
		URL: "https://github.com/owner/repo/pull/1"})
	d2 := Dir{Loops: 2, Stats: &runner.Stats{}}
	d2.Stats.Add(runner.Result{Review: "z-review", Agent: agent.Spec{Tool: "codex"},
		Status: runner.StatusFail, ExitCode: 7, Tokens: 300, Elapsed: 2 * time.Second})
	d2.Stats.Seed(nil, 2, 1) // two commit steps ran, one failed

	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d1, d2}, time.Minute)
	got := out.String()
	for _, want := range []string{
		"Directories: 2",
		"Completed loops: 3",
		"Pull requests",
		"  a-review\n",
		"    branch  gauntlet/stack/a\n",
		"    base    main\n",
		"    url     https://github.com/owner/repo/pull/1\n",
		"Total reviews run: 2",
		"Passed: 1",
		"Failed: 1",
		"Total time (wall): 1m00s",
		"Agent time: 6s across 2 reviews (avg 3s, summed wall)",
		"Tokens: 400 reported, ~67 tok/s, 25 reasoning (6%)",
		"Lines changed: +5 -2",
		"Commit steps: 2\n",
		"Other failures: 1 (commit, push, merge, or checkout steps; the log names each)\n",
		"- z-review (codex): exit 7",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Summary is missing %q:\n%s", want, got)
		}
	}
	for _, absent := range []string{"Skipped", "Interrupted", "Merge conflicts"} {
		if strings.Contains(got, absent+": ") {
			t.Errorf("an all-zero tally still advertises %q:\n%s", absent, got)
		}
	}
	d3 := Dir{Loops: 1, Stats: &runner.Stats{}}
	d3.Stats.Add(runner.Result{Review: "ghost-review", Agent: agent.Spec{Tool: "claude"},
		Status: runner.StatusFail, ExitCode: -1, Detail: "never launched: unknown name"})
	d3.Stats.Add(runner.Result{Review: "helm-review", Agent: agent.Spec{Tool: "claude"},
		Status: runner.StatusSkipped, Detail: "no charts in this tree"})
	out.Reset()
	Summary(&out, Palette{}, []Dir{d3}, time.Second)
	if !strings.Contains(out.String(), "- ghost-review (claude): never launched: unknown name") {
		t.Errorf("a review that never launched did not use Detail:\n%s", out.String())
	}
	// A skip is counted and is not a failure, so the failure list leaves it out.
	if !strings.Contains(out.String(), "  Skipped: 1") || strings.Contains(out.String(), "- helm-review") {
		t.Errorf("a skipped review was listed as a failure, or not counted:\n%s", out.String())
	}

	// A push that failed ran no commit step and failed no review, and it still
	// makes the exit code 1, so the summary has to say it happened.
	d4 := Dir{Loops: 1, Stats: &runner.Stats{}}
	d4.Stats.Add(runner.Result{Review: "a-review", Agent: agent.Spec{Tool: "claude"},
		Status: runner.StatusOK, Elapsed: time.Second})
	d4.Stats.Seed(nil, 0, 1)
	out.Reset()
	Summary(&out, Palette{}, []Dir{d4}, time.Second)
	if s := out.String(); !strings.Contains(s, "Other failures: 1 ") || strings.Contains(s, "Commit steps") {
		t.Errorf("a failed push outside every commit step is not summarized as one:\n%s", s)
	}
	if !strings.Contains(out.String(), "across 1 review (avg") {
		t.Errorf("one timed review is not counted in the singular:\n%s", out.String())
	}

	// Per-agent rows merge the directories and sort by label.
	if i, j := strings.Index(got, "claude"), strings.Index(got, "codex"); i < 0 || j < 0 || i > j {
		t.Errorf("per-agent rows missing or out of order:\n%s", got)
	}
	if !strings.Contains(got, "ok=1 fail=0") || !strings.Contains(got, "fail=1") {
		t.Errorf("per-agent tallies wrong:\n%s", got)
	}
}

// A status this build does not name still ran, so the Summary counts it and
// says so. It is listed as a failure: Failed() fails it by default, so the
// list must account for the nonzero exit, as the journal's FAILED column does.
func TestSummaryCountsUnrecognizedOutcomes(t *testing.T) {
	d := Dir{Loops: 1, Stats: &runner.Stats{}}
	d.Stats.Add(runner.Result{Review: "a-review", Agent: agent.Spec{Tool: "claude"},
		Status: runner.StatusOK})
	d.Stats.Seed([]runner.Result{{Review: "b-review", Agent: agent.Spec{Tool: "claude"},
		Status: runner.Status("deferred")}}, 0, 0)
	var out bytes.Buffer
	Summary(&out, Palette{}, []Dir{d}, time.Second)
	got := out.String()
	for _, want := range []string{"Total reviews run: 2", "Unrecognized outcomes: 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("Summary is missing %q:\n%s", want, got)
		}
	}
	if !strings.Contains(got, "Failed reviews") || !strings.Contains(got, "b-review") {
		t.Errorf("an unrecognized status was not listed as a failure:\n%s", got)
	}
}

// ColorEnabled honors NO_COLOR (any value but empty), TERM=dumb, and terminal
// detection, with CLICOLOR_FORCE / FORCE_COLOR turning color back on for a
// pipe. The precedence is the contract: an explicit opt-out beats an opt-in.
func TestColorEnabledPrecedence(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "pipe"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	// The ambient environment must not vote: a CI exporting FORCE_COLOR would
	// otherwise flip these cases. t.Setenv restores the ambient values when
	// the test ends, and cannot be used from a parallel test or subtest, so
	// a future t.Parallel here reads as a misuse instead of silently
	// polluting every other test in the process.
	for _, k := range []string{EnvNoColor, EnvTerm, EnvCLIColorForce, EnvForceColor} {
		t.Setenv(k, "")
	}

	cases := []struct {
		name string
		env  []string
		want bool
	}{
		{"a pipe has no color", nil, false},
		{"CLICOLOR_FORCE turns a pipe into color", []string{"CLICOLOR_FORCE=1"}, true},
		{"FORCE_COLOR does too", []string{"FORCE_COLOR=1"}, true},
		{"a zero value forces nothing", []string{"CLICOLOR_FORCE=0"}, false},
		{"a false value forces nothing", []string{"CLICOLOR_FORCE=false"}, false},
		{"a no value forces nothing", []string{"FORCE_COLOR=no"}, false},
		{"an off value forces nothing", []string{"FORCE_COLOR=off"}, false},
		{"NO_COLOR beats any opt-in", []string{"NO_COLOR=1", "CLICOLOR_FORCE=1"}, false},
		{"NO_COLOR counts at any value", []string{"NO_COLOR=0", "CLICOLOR_FORCE=1"}, false},
		{"an empty NO_COLOR is unset", []string{"NO_COLOR=", "CLICOLOR_FORCE=1"}, true},
		{"a blank NO_COLOR is unset", []string{"NO_COLOR=  ", "CLICOLOR_FORCE=1"}, true},
		{"TERM=dumb beats any opt-in", []string{"TERM=dumb", "CLICOLOR_FORCE=1"}, false},
		{"TERM=DUMB is the same answer", []string{"TERM=DUMB", "CLICOLOR_FORCE=1"}, false},
		{"a padded TERM=dumb is too", []string{"TERM= dumb ", "CLICOLOR_FORCE=1"}, false},
		{"TERM=xterm-256color is not dumb", []string{"TERM=xterm-256color", "CLICOLOR_FORCE=1"}, true},
		{"CLICOLOR_FORCE false outranks FORCE_COLOR", []string{"CLICOLOR_FORCE=0", "FORCE_COLOR=1"}, false},
		{"a blank CLICOLOR_FORCE defers to FORCE_COLOR", []string{"CLICOLOR_FORCE=", "FORCE_COLOR=1"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// A subtest inherits the cleared ambient values above; setting
			// a case's variables here restores on subtest exit, so no case
			// leaks into the next. The parent regains the cleared set for
			// each subsequent subtest.
			for _, kv := range c.env {
				k, v, _ := strings.Cut(kv, "=")
				t.Setenv(k, v)
			}
			if got := ColorEnabled(f); got != c.want {
				t.Errorf("ColorEnabled with %v = %v, want %v", c.env, got, c.want)
			}
		})
	}
}

// A listing is a table, and a table only reads as one if its second column
// starts in the same place on every row. Review names come from the reviewed
// tree, so they are not all one column per character: a CJK name is two
// columns per glyph, and a budget counted in runes or bytes puts its row out
// of line with the rest.
func TestListingColumnsLineUpForWideNames(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"aaaa-review", "café-review", "日本語-review"} {
		body := "Your goal is to test " + n + ".\nSummary: a description\n"
		if err := os.WriteFile(filepath.Join(dir, n+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := prompt.Discover(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}

	// Where the column after the names begins, measured in terminal columns,
	// on every row that has one.
	starts := func(text, marker string) map[int]bool {
		at := map[int]bool{}
		for line := range strings.SplitSeq(text, "\n") {
			if before, _, ok := strings.Cut(line, marker); ok {
				at[Cells(before)] = true
			}
		}
		return at
	}

	var list bytes.Buffer
	ListReviews(&list, Palette{}, set, set.Names(), 100)
	// The legend names [project] too and is not a row of the table.
	rows := ""
	for line := range strings.SplitSeq(list.String(), "\n") {
		if strings.Contains(line, "-review") {
			rows += line + "\n"
		}
	}
	// Every fixture name has to be on a row of its own. Without this a name
	// dropped from the listing leaves the surviving rows aligned and the
	// one-column check still holds.
	for _, n := range []string{"aaaa-review", "café-review", "日本語-review"} {
		if !strings.Contains(rows, n) {
			t.Errorf("%s missing from --list:\n%s", n, rows)
		}
	}
	if got := starts(rows, "[project]"); len(got) != 1 {
		t.Errorf("--list starts its origin column at %v, want one column:\n%s", keysOf(got), rows)
	}
}

func keysOf(m map[int]bool) []int {
	return slices.Sorted(maps.Keys(m))
}

// PadCellsLeft is what right-aligns a number column. The cell it pads can be
// a directory name the reviewed tree chose, and a pad counted in runes is one
// column short for every wide glyph, which is the amount the next column
// drifts. A cell already wider than the column is left alone: cutting it
// would drop a digit from the number the column exists to show.
func TestPadCellsLeftCountsTerminalColumns(t *testing.T) {
	cases := []struct {
		in   string
		w    int
		want string
	}{
		{"42", 4, "  42"},
		{"日本語", 8, "  日本語"}, // six columns, not three runes
		{"too wide", 3, "too wide"},
		{"", 0, ""},
	}
	for _, c := range cases {
		got := PadCellsLeft(c.in, c.w)
		if got != c.want {
			t.Errorf("PadCellsLeft(%q, %d) = %q, want %q", c.in, c.w, got, c.want)
		}
		if c.w > 0 && Cells(got) < c.w && Cells(c.in) < c.w {
			t.Errorf("PadCellsLeft(%q, %d) occupies %d columns, want %d", c.in, c.w, Cells(got), c.w)
		}
	}
}

func TestListReviewsMarksWeightsAndLegend(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"sec-review", "doc-review"} {
		body := "Your goal is to test " + n + ".\n"
		if err := os.WriteFile(dir+"/"+n+".md", []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := prompt.Discover(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	ListReviews(&out, Palette{}, set,
		[]string{"doc-review", "sec-review", "sec-review"}, 100)
	got := out.String()
	for _, want := range []string{
		"Available reviews (2)",
		"xN selected with repeated weight",
		"x2 sec-review",
		"test doc-review.",
		"Sets usable with --reviews/--exclude",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("review list is missing %q:\n%s", want, got)
		}
	}
	// Naming a review twice must not read as available-but-unselected.
	if !strings.Contains(got, "✓  doc-review") {
		t.Errorf("the scheduled review lost its mark:\n%s", got)
	}
	if strings.Contains(got, "○ sec-review") || strings.Contains(got, "○  doc-review") {
		t.Errorf("a scheduled review was left unmarked:\n%s", got)
	}
}

// ReviewMark is the glyph the listing leads a review with. A weight of one
// and a weight above one have to stay apart, or a review named twice reads
// as named once, and anything that was not scheduled, including a negative
// weight, has to read as unscheduled rather than as a check.
func TestReviewMarkNamesTheWeight(t *testing.T) {
	cases := map[int]string{-1: "○", 0: "○", 1: "✓", 2: "x2", 12: "x12"}
	for weight, want := range cases {
		if got := ReviewMark(weight); got != want {
			t.Errorf("ReviewMark(%d) = %q, want %q", weight, got, want)
		}
	}
}

// WrapIndent breaks a comma-separated set listing on a space once the next
// word would pass the width, and the continuation starts at the indent. A
// width that leaves under twenty columns of room returns the line whole,
// because wrapping it there would put one word on every line.
func TestWrapIndentBreaksOnSpacesAndGivesUpWhenNarrow(t *testing.T) {
	got := WrapIndent("alpha, beta, gamma delta epsilon", 20, 0)
	want := "alpha, beta, gamma\ndelta epsilon"
	if got != want {
		t.Errorf("WrapIndent wrapped as %q, want %q", got, want)
	}
	// 語 is two columns, so a byte count of the running column would keep
	// the last word on the first line, one column past the width.
	wide := WrapIndent("aaaaaaaaaaaaaaaa 語 cc", 20, 0)
	if want := "aaaaaaaaaaaaaaaa 語\ncc"; wide != want {
		t.Errorf("WrapIndent wide = %q, want %q", wide, want)
	}
	if got := WrapIndent("alpha beta", 24, 10); got != "alpha beta" {
		t.Errorf("a narrow room wrapped anyway: %q", got)
	}
	// A negative indent is not room: width-indent would count the
	// negation as space that is not there and wrap a line that fits.
	if got := WrapIndent("alpha beta gamma delta epsilon zeta", 24, -10); got != "alpha beta gamma delta epsilon zeta" {
		t.Errorf("a negative indent wrapped anyway: %q", got)
	}
	// A width near MinInt wraps width-indent positive, which read as
	// room and put one word on every line; the width is refused first.
	if got := WrapIndent("alpha beta gamma delta epsilon zeta", -9223372036854775808, 5); got != "alpha beta gamma delta epsilon zeta" {
		t.Errorf("a MinInt width wrapped anyway: %q", got)
	}
}

func TestPaletteColors(t *testing.T) {
	cases := []struct {
		name string
		fn   func(Palette, string) string
		want string
	}{
		{"bold", Palette.Bold, "\x1b[1mtext\x1b[0m"},
		{"dim", Palette.Dim, "\x1b[2mtext\x1b[0m"},
		{"red", Palette.Red, "\x1b[31mtext\x1b[0m"},
		{"green", Palette.Green, "\x1b[32mtext\x1b[0m"},
		{"yellow", Palette.Yellow, "\x1b[33mtext\x1b[0m"},
		{"blue", Palette.Blue, "\x1b[34mtext\x1b[0m"},
	}
	for _, tc := range cases {
		if got := tc.fn(Palette{On: false}, "text"); got != "text" {
			t.Errorf("%s with color off = %q, want plain text", tc.name, got)
		}
		if got := tc.fn(Palette{On: true}, "text"); got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The one-line reason a review did not pass is the only place a run says why.
// Every status that counts as a failure has to name itself here, and the two
// StatusFail cases have to stay apart: an agent that ran and exited 7 and an
// agent that never started are different problems, and "exit 0" on the second
// would report a launch failure as a pass.
func TestFailureDetailNamesEveryFailingStatus(t *testing.T) {
	cases := []struct {
		name   string
		result runner.Result
		want   string
	}{
		{"timeout", runner.Result{Status: runner.StatusTimeout}, "timeout"},
		{"conflict names its branch", runner.Result{Status: runner.StatusConflict, Branch: "gauntlet/x/sec-review"},
			"merge conflict, kept on gauntlet/x/sec-review"},
		{"never launched says why", runner.Result{Status: runner.StatusFail, ExitCode: -1,
			Detail: "never launched: prompt not found"}, "never launched: prompt not found"},
		{"agent exit code", runner.Result{Status: runner.StatusFail, ExitCode: 7}, "exit 7"},
		{"never launched", runner.Result{Status: runner.StatusFail, ExitCode: -1}, "launch failed"},
		{"agent said why", runner.Result{Status: runner.StatusFail, ExitCode: 7, Detail: "the tests fail"}, "the tests fail"},
		{"anything else is its own name", runner.Result{Status: runner.Status("elsewhere")}, "elsewhere"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FailureDetail(c.result); got != c.want {
				t.Fatalf("FailureDetail(%+v) = %q, want %q", c.result, got, c.want)
			}
		})
	}
}

// ErrWriter keeps the first failure and ignores every write after it, so a
// command built line by line reports once. Keeping the last error, or writing
// past a failed one, would lose the cause or double-print after a broken pipe.
func TestErrWriterKeepsFirstErrorAndStopsWriting(t *testing.T) {
	boom := errors.New("boom")
	out := &ErrWriter{Out: errWriterFail{w: io.Discard, err: boom, failAfter: 0}}
	out.Println("first")
	if !errors.Is(out.FirstErr(), boom) {
		t.Fatalf("Err = %v, want the first write failure %v", out.FirstErr(), boom)
	}
	other := errors.New("other")
	out.Out = errWriterFail{w: &bytes.Buffer{}, err: other, failAfter: 0}
	out.Printf("second %s", "line")
	out.Println("third")
	if !errors.Is(out.FirstErr(), boom) {
		t.Fatalf("Err after later writes = %v, want still %v", out.FirstErr(), boom)
	}
	// Success path: text lands and Err stays nil.
	var buf bytes.Buffer
	ok := &ErrWriter{Out: &buf}
	ok.Printf("hello %s\n", "world")
	ok.Println("again")
	if ok.FirstErr() != nil || buf.String() != "hello world\nagain\n" {
		t.Fatalf("ErrWriter success = %q err=%v", buf.String(), ok.FirstErr())
	}
	// FirstErr is the synchronized read: racing it against concurrent
	// writes must not race the field Printf and Println write under mu,
	// and every line must land whole in the (not goroutine-safe)
	// underlying writer. Discarding the results as a pure race probe
	// passed a version that dropped or tore lines under contention, so
	// the bytes are now asserted as well as raced.
	var raceBuf bytes.Buffer
	racer := &ErrWriter{Out: &raceBuf}
	var wg sync.WaitGroup
	for w := range 8 {
		wg.Go(func() {
			for range 100 {
				racer.Println(fmt.Sprintf("writer-%d", w))
				if err := racer.FirstErr(); err != nil {
					t.Errorf("FirstErr during concurrent writes = %v, want nil", err)
					return
				}
			}
		})
	}
	wg.Wait()
	if err := racer.FirstErr(); err != nil {
		t.Fatalf("FirstErr after concurrent writes = %v, want nil", err)
	}
	lines := strings.Split(strings.TrimSuffix(raceBuf.String(), "\n"), "\n")
	if len(lines) != 800 {
		t.Fatalf("concurrent ErrWriter kept %d lines, want 800", len(lines))
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "writer-") {
			t.Fatalf("a line was torn between concurrent writers: %q", l)
		}
	}
}

type errWriterFail struct {
	w         io.Writer
	err       error
	failAfter int
	n         int
}

func (f errWriterFail) Write(p []byte) (int, error) {
	if f.n >= f.failAfter {
		return 0, f.err
	}
	return f.w.Write(p)
}

// ReviewNameColumn is one wider than the widest name in terminal cells, not
// runes or bytes: a wide-script name counted by runes is short by its
// double-width glyphs and every listing row after the names shifts left of
// the header. cmd/gauntlet exercises it through Doctor, but the report
// package's own contract is pinned here so a rune-count regression fails
// where the function lives.
func TestReviewNameColumnCountsCells(t *testing.T) {
	cases := []struct {
		names []string
		want  int
	}{
		{nil, 1},
		{[]string{"a-review"}, 9},
		{[]string{"日本語-review"}, Cells("日本語-review") + 1},
		{[]string{"short", "日本語-review", "mid-review"}, Cells("日本語-review") + 1},
	}
	for _, c := range cases {
		if got := ReviewNameColumn(c.names); got != c.want {
			t.Errorf("ReviewNameColumn(%q) = %d, want %d", c.names, got, c.want)
		}
	}
	// The wide case must differ from the rune count, or this test cannot
	// tell a Cells implementation from a len([]rune) one.
	if got, runes := ReviewNameColumn([]string{"日本語-review"}), len([]rune("日本語-review"))+1; got <= runes {
		t.Fatalf("ReviewNameColumn wide = %d, rune count+1 = %d; premise broken", got, runes)
	}
}

func TestReporterTellsDirectoriesOfOneNameApart(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out, Dirs: []string{"/left/api", "/right/api"}}
	r.handle(runner.Event{Kind: runner.EvLog, Dir: "/left/api", Text: "starting"})
	r.handle(runner.Event{Kind: runner.EvOutput, Dir: "/right/api", Review: "sec-review", Text: "reading"})
	r.handle(runner.Event{Kind: runner.EvReload, Text: "new binary detected"})
	for _, want := range []string{"[left/api] starting", "[right/api] sec-review", "] new binary detected"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report is missing %q:\n%s", want, out.String())
		}
	}
}
