// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/journal"

	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
	"github.com/rivo/uniseg"
)

// captureStderr swaps os.Stderr for a pipe, runs f, and returns what was
// written.
func captureStderr(t *testing.T, f func() int) string {
	t.Helper()
	code, out := captureFD(t, &os.Stderr, f)
	if code != exitUsage {
		t.Errorf("usage error should exit %d, got %d", exitUsage, code)
	}
	return out
}

func TestLogFilePermissions(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output.log")
			prefix := ""
			if existing {
				prefix = "previous output\n"
				if err := os.WriteFile(path, []byte(prefix), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, 0o666); err != nil {
					t.Fatal(err)
				}
			}
			got := captureStdout(t, func() {
				if code := run([]string{"version", "--log", path}); code != exitOK {
					t.Errorf("exit = %d, want %d", code, exitOK)
				}
			})
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Errorf("permissions = %o, want 600", info.Mode().Perm())
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if want := prefix + "gauntlet " + version + " (" + buildModeOf() + ")\n"; string(data) != want || prefix+got != want {
				t.Errorf("log = %q, stdout = %q, want %q", data, got, want)
			}
		})
	}
}

func TestVersionReportsOutputFailure(t *testing.T) {
	for _, arg := range []string{"version", "--version", "-V"} {
		t.Run(arg, func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			out, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			original := os.Stdout
			os.Stdout = out
			defer func() { os.Stdout = original }()
			code, diagnostic := captureStderrFor(t, func() int {
				return run([]string{arg})
			})
			if code != exitFail || !strings.Contains(diagnostic, "cannot write the version:") {
				t.Fatalf("exit %d, stderr %q", code, diagnostic)
			}
		})
	}
}

// Help on a broken stdout must not exit 0.
func TestHelpReportsOutputFailure(t *testing.T) {
	for _, argv := range [][]string{{"--help"}, {"help"}, {"--json", "--help"}} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			t.Setenv("GAUNTLET_HOME", t.TempDir())
			out, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			original := os.Stdout
			os.Stdout = out
			defer func() { os.Stdout = original }()
			code, diagnostic := captureStderrFor(t, func() int { return run(argv) })
			if code != exitFail || !strings.Contains(diagnostic, "cannot write the help screen:") {
				t.Fatalf("exit %d, stderr %q", code, diagnostic)
			}
		})
	}
}

// schema takes its optional command word like show takes its run id:
// flags may sit either side of it.
func TestSchemaFlagsAfterCommandWord(t *testing.T) {
	for _, argv := range [][]string{
		{"schema", "doctor", "--json"},
		{"schema", "--json", "doctor"},
		{"--json", "schema", "doctor"},
		{"schema", "doctor", "--output", "json"},
		{"schema", "--", "doctor"},
	} {
		opts, err := parseFlags(argv)
		if err != nil {
			t.Errorf("parseFlags(%q) = %v, want success", argv, err)
			continue
		}
		if len(opts.schemaArgs) != 1 || opts.schemaArgs[0] != "doctor" {
			t.Errorf("parseFlags(%q) schemaArgs = %q, want [doctor]", argv, opts.schemaArgs)
		}
	}
	for _, argv := range [][]string{
		{"schema", "doctor", "extra"},
		{"schema", "doctor", "extra", "--json"},
	} {
		if _, err := parseFlags(argv); err == nil {
			t.Errorf("parseFlags(%q) succeeded, want a refused second word", argv)
		}
	}
}

// show with -- takes the word after it as the run id.
func TestShowDashDashRunId(t *testing.T) {
	opts, err := parseFlags([]string{"show", "--", "some-run"})
	if err != nil {
		t.Fatal(err)
	}
	if opts.showRun != "some-run" {
		t.Fatalf("showRun = %q, want some-run", opts.showRun)
	}
}

func TestParseErrorReportedOnce(t *testing.T) {
	got := captureStderr(t, func() int { return run([]string{"--bogus-flag"}) })
	if n := strings.Count(got, "unknown flag"); n != 1 {
		t.Errorf("parse error printed %d times, want exactly once:\n%s", n, got)
	}
	if strings.Contains(got, "USAGE") || !strings.Contains(got, "gauntlet --help") {
		t.Errorf("a bad flag should point at --help, not print the screen:\n%.200s", got)
	}
}

// A "did you mean" a user acts on has to be a flag the command would then
// accept, and close enough to the miss to read as a typo of it. A hint at
// another subcommand's flag costs a second invocation to learn what the first
// message already knew.
func TestFlagSuggestionsStayInsideTheCommand(t *testing.T) {
	for _, tt := range []struct {
		argv []string
		want string
	}{
		{[]string{"runs", "--limt"}, "--limit"},
		{[]string{"runs", "--restor"}, "--restore"},
		{[]string{"doctor", "--bin2"}, "--bin"},
		{[]string{"update", "--chek"}, "--check"},
		{[]string{"--keep-run", "5"}, "--keep-runs"},
		{[]string{"--stacked-pr"}, "--stacked-prs"},
		// --limit is a `runs` flag, so `doctor` and `runs --nope` have no
		// near miss of their own to offer and get none.
		{[]string{"doctor", "--limt"}, ""},
		{[]string{"runs", "--nope"}, ""},
		{[]string{"show", "--limt"}, ""},
	} {
		got, _ := captureParseStderr(t, tt.argv)
		msg, _, _ := strings.Cut(got, "\n")
		if tt.want == "" {
			if strings.Contains(msg, "did you mean") {
				t.Errorf("%v: no near miss, but the message hints anyway: %q", tt.argv, msg)
			}
			continue
		}
		if want := "did you mean " + tt.want + "?)"; !strings.Contains(msg, want) {
			t.Errorf("%v: message %q does not carry %q", tt.argv, msg, want)
		}
	}
}

// `show` peels its run id off either side of the flags, so the question of
// whether one was given is only answerable after they parse. Deciding it
// first would answer a mistyped flag with "needs a run id".
func TestShowReportsTheFlagBeforeTheMissingRunID(t *testing.T) {
	for _, tt := range []struct {
		argv []string
		want string
	}{
		{[]string{"show", "--limt"}, "unknown flag: --limt"},
		{[]string{"show", "--nope"}, "unknown flag: --nope"},
		{[]string{"show", "--limit", "3"}, "--limit requires 'gauntlet runs'"},
		{[]string{"show", "--jobs", "2"}, "does not apply to 'gauntlet show'"},
		{[]string{"show"}, "show needs a run id"},
		{[]string{"show", "--no-color"}, "show needs a run id"},
	} {
		got, reported := captureParseStderr(t, tt.argv)
		if !reported {
			t.Errorf("%v: error not marked as already reported", tt.argv)
			continue
		}
		if msg, _, _ := strings.Cut(got, "\n"); !strings.Contains(msg, tt.want) {
			t.Errorf("%v: message %q does not carry %q", tt.argv, msg, tt.want)
		}
	}
}

// A subcommand is only one when it is the first word. The leftovers the
// default run then sees are almost always that word, and naming it as a stray
// argument points at the wrong end of the line.
func TestStraySubcommandSaysWhereItBelongs(t *testing.T) {
	// --limit is not global, so the command word is left where a flag ended
	// the search. The message names the order.
	got, reported := captureParseStderr(t, []string{"--limit", "3", "update"})
	if !reported {
		t.Fatal("error not marked as already reported")
	}
	msg, _, _ := strings.Cut(got, "\n")
	if !strings.Contains(msg, "flags go after") {
		t.Fatalf("message %q does not name the order", msg)
	}
	// --json is global, so the word after it is the command.
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	for _, argv := range [][]string{{"--json", "runs"}, {"--json", "doctor"}} {
		opts, err := parseFlags(argv)
		if err != nil {
			t.Errorf("%v: %v", argv, err)
			continue
		}
		if opts.command != argv[1] || !opts.wantsJSON() {
			t.Errorf("%v: command %q json %v", argv, opts.command, opts.wantsJSON())
		}
	}
	// A word that is not a command is an unknown command, not a leftover
	// argument: the global flag already gave the parser a place to read it.
	_, err := parseFlags([]string{"--json", "bogus"})
	if err == nil || !strings.Contains(err.Error(), "unknown command") ||
		strings.Contains(err.Error(), "flags go after") {
		t.Fatalf("message for a non-command word is %v", err)
	}
}

// A run id may be requested by a flag, and a subcommand that takes no run id
// has to say so, so the two forms cannot disagree.
func TestShowStillExitsZeroForHelpAndVersion(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	// The exit code is the claim, so it is what the test reads: parseFlags
	// hands back a non-nil options on nearly every path, so a shape check
	// there would pass for a run that exits 2.
	for _, argv := range [][]string{{"show", "--help"}, {"show", "-V"}, {"show", "--version"}} {
		var code int
		out := captureStdout(t, func() { code = run(argv) })
		if code != exitOK {
			t.Errorf("%v: exit %d, want %d", argv, code, exitOK)
		}
		if out == "" {
			t.Errorf("%v: printed nothing to stdout", argv)
		}
	}
}

// captureParseStderr swaps os.Stderr for a pipe, runs parseFlags, and returns
// what was written plus whether the error came back marked as reported.
//
// The read side drains while parseFlags runs, for the same reason as
// captureFD: a pipe's buffer shrinks to one page once the per-user page limit
// is reached, and a message naming long paths can be larger than that.
// Reading only after parseFlags returns then blocks its write until the timeout.
func captureParseStderr(t *testing.T, argv []string) (string, bool) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var buf strings.Builder
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(&buf, r)
		done <- err
	}()
	orig := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = orig }()
	_, perr := parseFlags(argv)
	os.Stderr = orig
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_, ok := errors.AsType[parseError](perr)
	return buf.String(), ok
}

// Every rejection from parsing reports itself the same way: the message, then
// one line pointing at --help, and never the screen, which is long enough to
// scroll the message off the terminal. An unknown command or a rejected value
// must not read differently from a mistyped flag.
func TestUsageErrorsCarryTheMessageAndThePointer(t *testing.T) {
	for _, argv := range [][]string{
		{"bogus"},                      // unknown command
		{"show"},                       // missing run id
		{"--limit", "0"},               // value validation
		{"--once", "--max-loops", "2"}, // flag conflict
	} {
		got, reported := captureParseStderr(t, argv)
		if !reported {
			t.Errorf("%v: error not marked as already reported", argv)
			continue
		}
		if strings.Contains(got, "USAGE") {
			t.Errorf("%v: a usage error printed the help screen:\n%.200s", argv, got)
		}
		lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
		want := "Run 'gauntlet --help' for usage."
		if argv[0] == "show" {
			want = "Run 'gauntlet show --help' for usage."
		}
		if len(lines) != 2 || lines[1] != want {
			t.Errorf("%v: want the message, then %q:\n%.200s", argv, want, got)
		}
	}
}

// The end-to-end path through run keeps the same shape and the exit code.
func TestUnknownCommandReportsLikeABadFlag(t *testing.T) {
	got := captureStderr(t, func() int { return run([]string{"bogus"}) })
	if n := strings.Count(got, "unknown command"); n != 1 {
		t.Errorf("unknown command printed %d times, want exactly once:\n%s", n, got)
	}
	if strings.Contains(got, "USAGE") || !strings.Contains(got, "gauntlet --help") {
		t.Errorf("an unknown command should point at --help, not print the screen:\n%.200s", got)
	}
}

// A row is laid out in terminal columns, so the cut has to stay inside a
// column budget for text that is not one column per rune.
func TestTrimCellsStaysInsideItsColumnBudget(t *testing.T) {
	for _, s := range []string{
		strings.Repeat("héllo wörld ", 20), // multibyte, one column each
		strings.Repeat("日本語のテキスト ", 20),    // two columns each
		strings.Repeat("aé日 ", 20),         // mixed
	} {
		limit := report.Cells(s)
		for w := 0; w < limit+4; w++ {
			got := report.TrimCells(s, w)
			if !utf8.ValidString(got) {
				t.Fatalf("report.TrimCells(%d) split a rune: %q", w, got)
			}
			if report.Cells(got) > w {
				t.Fatalf("report.TrimCells(%d) returned %d columns: %q", w, report.Cells(got), got)
			}
		}
		if got := report.TrimCells(s, limit); got != s {
			t.Errorf("input already inside the budget must pass through unchanged")
		}
	}
}

// PadCells fills to a column count, which is what keeps a listing's second
// column in one place regardless of what the first one holds.
func TestPadCellsFillsToColumns(t *testing.T) {
	for _, s := range []string{"abc", "héllo", "日本語", "aé日"} {
		if got := report.Cells(report.PadCells(s, 12)); got != 12 {
			t.Errorf("report.PadCells(%q, 12) occupies %d columns, want 12", s, got)
		}
	}
	if got := report.PadCells("日本語", 2); got != "日本語" {
		t.Errorf("a value wider than the column must not be cut by padding: %q", got)
	}
}

// A reload is a handover, not a restart: a resumed directory keeps the
// schedule the run already resolved, so --suggest does not ask an agent (and
// the user) a second time and a launcher-composed run does not reopen the
// launcher.
func TestResumedDirectoriesKeepTheirSchedule(t *testing.T) {
	carried := &dirRun{dir: "/a"}
	fresh := &dirRun{dir: "/b"}
	prior := handoff{Dirs: map[string]dirHandoff{"/a": {Reviews: []string{"sec-review"}}}}

	got := needPlanning([]*dirRun{carried, fresh}, prior, true)
	if len(got) != 1 || got[0] != fresh {
		t.Fatalf("planning was asked for %v, want only the directory with no schedule", got)
	}
	if len(carried.reviews) != 1 || carried.reviews[0] != "sec-review" {
		t.Fatalf("the carried schedule was lost: %v", carried.reviews)
	}

	// A fresh process ignores whatever state happens to be lying around.
	carried.reviews = nil
	if got := needPlanning([]*dirRun{carried, fresh}, prior, false); len(got) != 2 {
		t.Fatalf("a run that is not resuming must plan every directory, got %v", got)
	}
}

// A failed re-exec ends the run for good, so the handoff file it just wrote
// must not sit in the state dir forever.
func TestFailedReloadRemovesHandoffState(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	runID := "test-run"
	resetExit()
	setExitJSON()
	t.Cleanup(resetExit)
	_, stderr := captureStderrFor(t, func() int {
		doReload(filepath.Join(t.TempDir(), "missing-binary"),
			runID, time.Now(), 0, nil, handoff{}, 7, []string{"--once"}, io.Discard, nil)
		writeExitEnvelope(exitFail)
		return 0
	})
	if msg, _ := errorEnvelope(t, stderr)["message"].(string); !strings.HasPrefix(msg, "Reload failed: ") {
		t.Errorf("the error object says %q, want the failed reload", msg)
	}
	if _, err := os.Stat(filepath.Join(gauntlethome.StateDir(), runID+".json")); !os.IsNotExist(err) {
		t.Fatalf("handoff state survived a failed reload: %v", err)
	}
}

// --list and --show-prompt only read prompts. A machine with no agent CLI
// must still be able to inspect the bundled set; doctor is how you find out
// the box is empty.
func TestListAndShowPromptWorkWithoutAgentCLIs(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is required for this test")
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	t.Setenv("GAUNTLET_STATE", "")
	dir := t.TempDir()

	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	origOut, origErr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = origOut, origErr }()
	os.Stdout, os.Stderr = devnull, devnull
	list := run([]string{"--list", "--dir", dir})
	show := run([]string{"--show-prompt", "sec-review", "--dir", dir})
	if list != exitOK {
		t.Errorf("--list without agents exited %d, want %d", list, exitOK)
	}
	if show != exitOK {
		t.Errorf("--show-prompt without agents exited %d, want %d", show, exitOK)
	}
}

func TestListMultipleDirectories(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	t.Setenv("GAUNTLET_STATE", "")
	dir1 := t.TempDir()
	dir2 := t.TempDir()

	out := captureStdout(t, func() {
		code := run([]string{"--list", "--dirs", dir1 + "," + dir2})
		if code != exitOK {
			t.Errorf("--list --dirs exited %d, want %d", code, exitOK)
		}
	})

	if !strings.Contains(out, dir1) || !strings.Contains(out, dir2) {
		t.Errorf("--list output should include headers for both directories:\n%s", out)
	}
	if n := strings.Count(out, "Available reviews ("); n != 2 {
		t.Errorf("expected 2 listings of Available reviews, got %d:\n%s", n, out)
	}
}

func TestShowPromptDiscoversInSecondDirectory(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	t.Setenv("GAUNTLET_STATE", "")
	dir1 := t.TempDir()
	dir2 := t.TempDir()

	customPrompt := "# Custom Dir2 Review\nReviewing dir2 specifics.\n"
	promptFile := filepath.Join(dir2, "dir2-review.md")
	if err := os.WriteFile(promptFile, []byte(customPrompt), 0o644); err != nil {
		t.Fatal(err)
	}

	out := captureStdout(t, func() {
		code := run([]string{"--show-prompt", "dir2", "--dirs", dir1 + "," + dir2})
		if code != exitOK {
			t.Errorf("--show-prompt exited %d, want %d", code, exitOK)
		}
	})

	if !strings.Contains(out, "Reviewing dir2 specifics") {
		t.Errorf("--show-prompt should find prompt in dir2:\n%s", out)
	}
}

// A journal that exists but holds no events is a run interrupted before its
// first event reached the disk. Replaying it printed nothing at all, and an
// empty stdout reads as a successful replay of a run that did nothing. Both
// modes fail with the note on stderr, so stdout stays the replay and only
// the replay, and a script sees the same exit in either format.
func TestShowSaysWhenARunRecordedNoEvents(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	id := "20260825T090000Z-0001"
	// Opened and never closed: the journal exists and holds no events, which
	// is the state a run killed before its first event leaves behind.
	if _, err := journal.Open(id, time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	var out string
	_, errs := captureStderrFor(t, func() int {
		out = captureStdout(t, func() {
			if code := cmdShow(io.Discard, id, false); code != exitFail {
				t.Errorf("an empty journal should fail, exit = %d, want %d", code, exitFail)
			}
		})
		return 0
	})
	if out != "" {
		t.Errorf("stdout carries the replay and nothing else, got:\n%s", out)
	}
	if !strings.Contains(errs, "recorded no events") {
		t.Errorf("stderr note = %q, want it to say the run recorded no events", errs)
	}
	resetExit()
	_, errs = captureStderrFor(t, func() int {
		if code := cmdShow(io.Discard, id, true); code != exitFail {
			t.Errorf("an empty journal in JSON should fail, exit = %d, want %d", code, exitFail)
		}
		return 0
	})
	if !strings.Contains(errs, "recorded no events") {
		t.Errorf("stderr note = %q, want it to say the run recorded no events", errs)
	}
}

// A run id that names nothing is a bad argument (exit 2), while a journal
// that exists but cannot be read is a general failure (exit 1). Scripts use
// the difference to tell "I typed the wrong id" from "gauntlet broke".
func TestShowExitCodes(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	got := captureStderr(t, func() int { return cmdShow(io.Discard, "no-such-run", false) })
	if !strings.Contains(got, "see: gauntlet runs") {
		t.Errorf("unknown run id should point at gauntlet runs:\n%s", got)
	}

	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	dir := filepath.Join(home, "runs", "2026-08-25")
	if err := os.MkdirAll(filepath.Join(dir, "unreadable.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	// A directory where the journal belongs passes findRun's stat but cannot
	// be read as JSONL, whatever user the suite runs as.
	if code := cmdShow(io.Discard, "unreadable", false); code != exitFail {
		t.Errorf("unreadable journal should exit %d, got %d", exitFail, code)
	}
}

// A pruned journal is not missing. `gauntlet runs` shows its id only under the
// quarantine note, so the sentence "no journal for run X" followed by "see:
// gauntlet runs" sends the reader to a listing that does not hold it. The
// message has to name the command that brings the run back.
func TestShowNamesTheRestoreCommandForAPrunedRun(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	start := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	// Two runs, so the prune has something to keep and something to take.
	pruned, kept := "20260825T090000Z-0001", "20260825T100000Z-0002"
	for i, id := range []string{pruned, kept} {
		j, err := journal.Open(id, start.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		// Close writes the index row the listing, and so the prune, reads.
		code := 0
		if err := j.Close(journal.Summary{Version: "test", Start: start, End: start, ExitCode: &code}); err != nil {
			t.Fatal(err)
		}
	}
	if res, err := journal.Prune(1); err != nil || res.Moved != 1 {
		t.Fatalf("Prune(1) = %+v, %v; want 1 moved, nil", res, err)
	}

	got := captureStderr(t, func() int { return cmdShow(io.Discard, pruned, false) })
	if !strings.Contains(got, "gauntlet runs --restore "+pruned) {
		t.Errorf("a pruned run should name the restore command:\n%s", got)
	}
}

var ansiEscapeRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

// The columns must line up with the header whatever the cells hold: a run id
// is a 16-character stamp, a dash, and the pid in unpadded hex, so it is
// 20 characters for the pid in the first entry below and 22 for the second,
// and a fixed width would line the header up on one and shove every column
// after RUN sideways on the other. The FAILED column has to survive color as
// well: escapes inside a width verb count as width.
func TestRunsColumnsLineUp(t *testing.T) {
	strip := func(s string) string { return ansiEscapeRe.ReplaceAllString(s, "") }
	entries := []journal.Summary{
		{RunID: "20260102T030405Z-1f4", Dirs: []string{"/src/a"}},
		{
			RunID: "20260102T030406Z-1f400", Dirs: []string{"/src/b"},
			Tokens: 1_234_567_890, Ins: 1234567, Del: 7654321, LinesMeasured: true,
			Failed: 12, Skipped: 3, Conflicts: 1, Other: 1,
		},
	}
	cols := newRunsColumns(entries)
	lines := append([]string{strip(cols.header())}, strip(cols.row(0, report.Palette{On: true})), strip(cols.row(1, report.Palette{On: true})))
	for i, line := range lines {
		if line != strings.TrimRight(line, " ") {
			t.Errorf("line %d has trailing padding: %q", i, line)
		}
	}
	// Every cell of a row sits inside its own column's span, which is what a
	// fixed width broke: the long run id pushed the whole row two columns right.
	span := func(line string, at, width int) string {
		if at+width > len(line) {
			return strings.TrimRight(line[at:], " ")
		}
		return strings.TrimRight(line[at:at+width], " ")
	}
	for row := range entries {
		at := 0
		for c, col := range cols {
			if got, want := span(lines[0], at, col.w), col.headField(); got != strings.TrimRight(want, " ") {
				t.Errorf("header %d (%s) renders as %q, want %q", c, col.head, got, want)
			}
			want := strip(col.field(row, report.Palette{}))
			if got := span(lines[row+1], at, col.w); got != strings.TrimRight(want, " ") {
				t.Errorf("row %d column %d (%s) renders as %q, want %q:\n%s\n%s",
					row, c, col.head, got, want, lines[0], lines[row+1])
			}
			at += col.w + len(runsGap)
		}
	}
	// Color is added outside the padding, so stripping it gives the plain cell.
	col := cols[5]
	if col.head != "FAILED" {
		t.Fatalf("column 5 is %q, want FAILED", col.head)
	}
	if got, want := strip(col.field(1, report.Palette{On: true})), col.field(1, report.Palette{}); got != want {
		t.Errorf("colored FAILED cell renders as %q, want %q", got, want)
	}
	// 12 failed, 1 conflict, 1 unrecognized. The 3 skipped are not failures.
	if got := strings.TrimSpace(col.field(1, report.Palette{})); got != "14" {
		t.Errorf("FAILED cell = %q, want 14", got)
	}
}

// The DIRS cell holds directory names out of the reviewed tree, so it is the
// one column whose text is not this program's. It has to line up like the rest,
// which means the width is measured in terminal cells: a byte count made a
// checkout under a CJK name pad the column to three times its content while
// fmt padded by runes, and the header walked away from its cells.
func TestRunsColumnsLineUpOnWideDirectoryNames(t *testing.T) {
	entries := []journal.Summary{
		{RunID: "20260102T030405Z-1f4", Dirs: []string{"/src/a"}},
		{RunID: "20260102T030406Z-1f400", Dirs: []string{"/src/日本語のテキスト"}},
		{RunID: "20260102T030407Z-1f4000", Dirs: []string{"/src/éclair"}},
	}
	cols := newRunsColumns(entries)
	lines := []string{cols.header()}
	for row := range entries {
		lines = append(lines, cols.row(row, report.Palette{}))
	}
	for i, line := range lines {
		if !utf8.ValidString(line) {
			t.Fatalf("line %d is not valid UTF-8: %q", i, line)
		}
	}
	// Column starts are the only invariant that matters here, so they are
	// walked in cells the way a terminal would.
	for c, col := range cols {
		at := 0
		for _, before := range cols[:c] {
			at += before.w + len(runsGap)
		}
		if at == 0 {
			continue
		}
		for i, line := range lines {
			got := atCells(line, at, col.w)
			if want := strings.TrimRight(col.headField(), " "); i == 0 {
				if got != want {
					t.Errorf("column %d (%s) header renders as %q, want %q:\n%s", c, col.head, got, want, line)
				}
				continue
			}
			if want := strings.TrimRight(col.field(i-1, report.Palette{}), " "); got != want {
				t.Errorf("row %d column %d (%s) renders as %q, want %q:\n%s", i-1, c, col.head, got, want, line)
			}
		}
	}
}

// atCells returns the w cells of line starting at cell offset at, trailing
// padding trimmed. The rows are built from a palette with color off, so the
// line holds no escape.
func atCells(line string, at, w int) string {
	var b strings.Builder
	pos, used := 0, 0
	for pos < len(line) {
		cluster, _, cw, _ := uniseg.FirstGraphemeClusterInString(line[pos:], -1)
		if used >= at && used < at+w {
			b.WriteString(cluster)
		}
		used += cw
		pos += len(cluster)
	}
	return strings.TrimRight(b.String(), " ")
}

// doctor's "exits 1 if no agent is usable" contract covers --bin overrides:
// an override that names nothing runnable must not count as a working agent.
func TestBinRunnable(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "agent")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	noexec := filepath.Join(dir, "noexec")
	if err := os.WriteFile(noexec, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want bool
	}{
		{exe, true},
		{noexec, false},
		{dir, false},
		{filepath.Join(dir, "missing"), false},
		{"", false},
	} {
		if got := binRunnable(c.path); got != c.want {
			t.Errorf("binRunnable(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// Pinning every agent to an override that names nothing runnable is the empty
// box again: doctor must say so and exit 1, not report a working setup
// because an override was present.
func TestDoctorBrokenOverridesExitLikeAnEmptyBox(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	bin := filepath.Join(t.TempDir(), "missing")
	overrides := make(map[string]string)
	for _, a := range agent.AllNames() {
		overrides[a] = bin
	}
	var out strings.Builder
	if code := doctor(&out, report.Palette{}, overrides, 100); code != 1 {
		t.Errorf("only broken --bin overrides should exit 1, got %d:\n%s", code, out.String())
	}
}

// exitCode maps a run onto the codes docs/CLI.md promises to scripts. The
// contract test pins that the documented set does not drift; this one pins
// which outcome produces which number, including the two easy to get
// backwards: an interruption is not a failure (it says nothing about the
// reviews), and a failed commit step is (the fixes are sitting uncommitted).
func TestExitCodeMapsTheDocumentedCodes(t *testing.T) {
	run := func(status runner.Status) *dirRun {
		d := &dirRun{dir: "/repo", stats: &runner.Stats{}}
		d.stats.Add(runner.Result{Review: "r-review", Status: status})
		return d
	}

	t.Run("nothing failed", func(t *testing.T) {
		for _, runs := range [][]*dirRun{
			nil,
			{&dirRun{dir: "/repo"}}, // no stats yet: not a failure
			{run(runner.StatusOK)},
			{run(runner.StatusInterrupted)},
			{run(runner.StatusSkipped)}, // the agent said the review does not apply
			{run(runner.StatusOK), run(runner.StatusInterrupted)},
		} {
			if got := exitCode(false, runs); got != exitOK {
				t.Errorf("exitCode(%d results) = %d, want %d", len(runs), got, exitOK)
			}
		}
	})

	t.Run("any review failure fails the run", func(t *testing.T) {
		for _, status := range []runner.Status{
			runner.StatusFail, runner.StatusTimeout, runner.StatusConflict,
		} {
			if got := exitCode(false, []*dirRun{run(status)}); got != exitFail {
				t.Errorf("%s should exit %d, got %d", status, exitFail, got)
			}
		}
	})

	t.Run("a failed commit step fails the run on its own", func(t *testing.T) {
		d := &dirRun{dir: "/repo", stats: &runner.Stats{}}
		d.stats.Add(runner.Result{Review: "r-review", Status: runner.StatusOK})
		d.stats.Seed(nil, 2, 1) // two commit steps ran, one failed
		if got := exitCode(false, []*dirRun{d}); got != exitFail {
			t.Errorf("commit step failure should exit %d, got %d", exitFail, got)
		}
	})

	t.Run("an interrupted run reports the interrupt", func(t *testing.T) {
		if got := exitCode(true, []*dirRun{run(runner.StatusOK)}); got != 130 {
			t.Errorf("an interrupted run should exit 130, got %d", got)
		}
	})
}

// A dashboard run that reached its end and one stopped on a keypress both
// leave the run context cancelled, so the exit code cannot read the context
// alone: the whole --tui surface would exit 130, and a successful run would
// be journaled as an interrupted one.
func TestWasInterruptedTellsFinishedRunsFromStoppedOnes(t *testing.T) {
	for _, c := range []struct {
		name      string
		cancelled bool
		closing   bool
		ended     bool
		want      bool
	}{
		{"plain run, nothing cancelled", false, false, false, false},
		{"plain run, interrupted", true, false, false, true},
		{"dashboard closed after the run ended", false, true, true, false},
		{"dashboard closed while reviews ran", false, true, false, true},
		{"dashboard closed after a signal stopped the run", true, true, true, true},
	} {
		if got := wasInterrupted(c.cancelled, c.closing, c.ended); got != c.want {
			t.Errorf("%s: wasInterrupted = %t, want %t", c.name, got, c.want)
		}
	}
}

// A run that dies while the runners are being built must still close its
// journal: the quiet close flushes what New logged before it failed, and a
// run that never started writes no index row. The first directory logs its
// untracked-file notice before the second one fails construction, so the
// notice sitting in the journal file is the proof the flush happened.
func TestFailedRunConstructionStillClosesTheJournal(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required for this test")
	}
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)

	// A stub agent satisfies the PATH check; nothing is ever spawned because
	// construction fails on the second directory first.
	bin := t.TempDir()
	stub := filepath.Join(bin, "claude")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	good := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = good
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	git("init", "-q", "-b", "main")
	git("config", "user.email", "test@example.invalid")
	git("config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(good, "main.go"),
		[]byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-qm", "init")
	// Untracked files are what make New log to the bus before it succeeds.
	if err := os.WriteFile(filepath.Join(good, "notes.txt"),
		[]byte("not tracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	bad := t.TempDir() // not a git repository: --jobs > 1 refuses it

	stderr := captureStderr(t, func() int {
		return run([]string{"--dirs", good + "," + bad, "--jobs", "2", "--agents", "claude"})
	})
	if !strings.Contains(stderr, "needs a git repository") {
		t.Errorf("the non-git directory should be named as the failure:\n%s", stderr)
	}

	matches, err := filepath.Glob(filepath.Join(home, "runs", "*", "*.jsonl"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected exactly one journal file under %s (err=%v): %v", home, err, matches)
	}
	data, err := os.ReadFile(matches[0])
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "untracked") {
		t.Errorf("the event logged before construction failed was not flushed:\n%s", data)
	}
	if _, err := os.Stat(filepath.Join(home, "index.jsonl")); !os.IsNotExist(err) {
		t.Errorf("a run that never started must not get an index row (stat err=%v)", err)
	}
}

// runUnattended replaces stdin with a pipe. A confirmation then sees no
// terminal, and the test cannot block on a prompt.
func runUnattended(t *testing.T, argv []string) (code int, stdout, stderr string) {
	t.Helper()
	captureFD(t, &os.Stdin, func() int {
		code, stdout, stderr = runBoth(t, argv)
		return 0
	})
	return code, stdout, stderr
}

func stubClaude(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
	}
}

// A path that contains "--yes" used to be read as the stacked confirmation
// refusal. The sentinel is the only confirmation, so this failure stays usage.
func TestStackPathContainingYesStaysUsage(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	stubClaude(t)
	dir := filepath.Join(t.TempDir(), "tree--yes")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	code, _, errOut := runBoth(t, []string{"--json", "--stacked-prs", "--agents", "claude", "--dirs", dir})
	if code != exitUsage {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	env := errorEnvelope(t, errOut)
	msg, _ := env["message"].(string)
	if env["kind"] != "usage" || !strings.Contains(msg, "--yes") || !strings.Contains(msg, "at least one commit") {
		t.Fatalf("envelope %#v\n%s", env, errOut)
	}
}

// The unattended stacked refusal is confirmation_required, with the sentence
// the sentinel carries, not whatever other error happened to mention --yes.
func TestUnattendedStackRefusalIsConfirmationRequired(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	stubClaude(t)
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.email", "test@example.invalid")
	gitIn(t, dir, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	gitIn(t, dir, "remote", "add", "origin", "https://example.invalid/repo.git")
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, errOut := runUnattended(t, []string{"--json", "--stacked-prs", "--agents", "claude", "--dirs", dir})
	if code != exitUsage {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, errOut)
	}
	env := errorEnvelope(t, errOut)
	msg, _ := env["message"].(string)
	if env["kind"] != "confirmation_required" || msg != errStackConfirm.Error() || env["hint"] != "Pass --yes or --yolo." {
		t.Fatalf("envelope %#v\n%s", env, errOut)
	}
	if !strings.Contains(stdout, "UNCOMMITTED FILES") || !strings.Contains(errOut, errStackConfirm.Error()) {
		t.Fatalf("the refusal prose is missing\nstdout:\n%s\nstderr:\n%s", stdout, errOut)
	}
	status := exec.Command("git", "status", "--porcelain")
	status.Dir = dir
	if got, err := status.Output(); err != nil || string(got) != "?? notes.txt\n" {
		t.Errorf("git status after the refusal: %q, %v, want the user's file alone", got, err)
	}
}

// --jobs > 1 on a dirty tracked tree asks before it commits. With no terminal
// and no --yes, the envelope is confirmation_required and the tree stays dirty.
func TestUnattendedDirtyTreeRefusalIsConfirmationRequired(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is required")
	}
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	stubClaude(t)
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	gitIn(t, dir, "config", "user.email", "test@example.invalid")
	gitIn(t, dir, "config", "user.name", "test")
	tracked := filepath.Join(dir, "main.go")
	if err := os.WriteFile(tracked, []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-qm", "init")
	if err := os.WriteFile(tracked, []byte("package main\n\nfunc main() { println(1) }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, stdout, errOut := runUnattended(t, []string{
		"--json", "--jobs", "2", "--agents", "claude", "--reviews", "cli-review", "--dirs", dir,
	})
	if code != exitUsage {
		t.Fatalf("exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, errOut)
	}
	env := errorEnvelope(t, errOut)
	msg, _ := env["message"].(string)
	if env["kind"] != "confirmation_required" || !strings.Contains(msg, "needs a clean working tree") || env["hint"] != "Pass --yes or --yolo." {
		t.Fatalf("envelope %#v\n%s", env, errOut)
	}
	if !strings.Contains(errOut, "needs a clean working tree") {
		t.Fatalf("the prose refusal is missing:\n%s", errOut)
	}
	if !strings.Contains(stdout, "uncommitted changes") {
		t.Fatalf("the commit offer did not run:\n%s", stdout)
	}
}

// The commit --yes agreed to is a commit step, and one that fails is exit 1
// like any other: 2 told a script that its command line was wrong.
func TestFailedCommitBeforeTheRunIsNoUsageError(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	stubClaude(t) // it commits nothing
	dir, _ := gitRepo(t, "package main\n")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, stdout, errOut := runUnattended(t, []string{
		"--json", "--jobs", "2", "--agents", "claude", "--reviews", "cli-review", "--yes", "--dirs", dir,
	})
	env := errorEnvelope(t, errOut)
	msg, _ := env["message"].(string)
	if code != exitFail || env["kind"] != "failed" || !strings.Contains(msg, "still uncommitted after the commit step") {
		t.Errorf("exit %d, envelope %#v, want %d and the commit step's error\nstdout:\n%s\nstderr:\n%s", code, env, exitFail, stdout, errOut)
	}
}

// A run refused before it starts does not enter the history.
func TestRefusedRunLeavesNoHistory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	stubClaude(t)
	dir, _ := gitRepo(t, "package main\n")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := runUnattended(t, []string{
		"--json", "--once", "--jobs", "2", "--agents", "claude", "--reviews", "cli-review", "--dirs", dir,
	})
	if env := errorEnvelope(t, errOut); code != exitUsage || env["kind"] != "confirmation_required" {
		t.Fatalf("exit %d, envelope %#v, want %d and confirmation_required", code, env, exitUsage)
	}
	if left, err := filepath.Glob(filepath.Join(home, "runs", "*", "*")); err != nil || len(left) > 0 {
		t.Errorf("the refused run left %q, %v", left, err)
	}
	if rows, err := journal.Recent(1); err != nil || len(rows) > 0 {
		t.Errorf("the history lists %+v, %v, want no run", rows, err)
	}
}

// The flag package spells a bad boolean "for -json:" and a bad value "for
// flag -jobs:"; both have to come back in the spelling the help screen uses.
// An unknown name keeps the dashes the reader typed, so a combined short
// miss never turns into an invented long spelling and a long miss keeps both
// of its dashes.
func TestFlagErrorSpellingMatchesTheHelpScreen(t *testing.T) {
	for _, tt := range []struct {
		argv []string
		want string
	}{
		{[]string{"--json=banana", "version"}, `invalid boolean value "banana" for --json: want true or false`},
		{[]string{"--jobs=banana", "--list"}, `invalid value "banana" for flag --jobs: want a whole number`},
		{[]string{"-qV"}, "unknown flag: -qV (switches do not combine: write -q -V)"},
		{[]string{"-unknownlong"}, "unknown flag: -unknownlong"},
		{[]string{"runs", "--limt", "5"}, "unknown flag: --limt (did you mean --limit?)"},
	} {
		got, _ := captureParseStderr(t, tt.argv)
		if msg, _, _ := strings.Cut(got, "\n"); msg != tt.want {
			t.Errorf("%v: message %q, want %q", tt.argv, msg, tt.want)
		}
	}
}
