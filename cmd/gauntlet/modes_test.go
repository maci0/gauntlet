// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
)

// promptPair builds a two-review set like a discovered project would have.
func promptPair(t *testing.T) prompt.Set {
	t.Helper()
	dir := t.TempDir()
	for _, n := range []string{"sec-review", "doc-review"} {
		body := "Your goal is to test " + n + ".\n"
		if err := os.WriteFile(filepath.Join(dir, n+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := prompt.Discover(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

func TestConfirmStackIsolationExplainsExcludedCheckout(t *testing.T) {
	dirty := &runner.StackDirtyError{Dir: "/repo", Remote: "origin", Base: "main",
		Tracked: []string{"changed.go"}, Untracked: []string{"notes.txt"}}

	reader := func(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }
	var out bytes.Buffer
	ok, err := confirmStackIsolationWith(t.Context(), &out, reader("yes\n"), true, &options{}, dirty)
	if err != nil || !ok {
		t.Fatalf("interactive yes = %v, %v", ok, err)
	}
	for _, want := range []string{
		"UNCOMMITTED FILES (2)", "  changed.go\n", "  notes.txt\n",
		"will not be reviewed or included", "STACK BASE",
		"  remote  origin\n", "  branch  main\n",
		"After confirmation, gauntlet fetches this remote branch",
		"isolated worktree",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("confirmation is missing %q:\n%s", want, out.String())
		}
	}

	out.Reset()
	if ok, err := confirmStackIsolationWith(t.Context(), &out, reader("n\n"), true, &options{}, dirty); err != nil || ok {
		t.Fatalf("interactive no = %v, %v", ok, err)
	}
	if ok, err := confirmStackIsolationWith(t.Context(), io.Discard, reader(""), false, &options{}, dirty); !errors.Is(err, errStackConfirm) || ok {
		t.Fatalf("unattended confirmation = %v, %v", ok, err)
	}
	if ok, err := confirmStackIsolationWith(t.Context(), io.Discard, reader(""), false, &options{yes: true}, dirty); err != nil || !ok {
		t.Fatalf("--yes confirmation = %v, %v", ok, err)
	}

	// git takes a format character in a branch name, and the default base is
	// the branch checked out in the reviewed repository.
	out.Reset()
	dirty.Base = "main\u202e"
	if _, err := confirmStackIsolationWith(t.Context(), &out, reader("n\n"), true, &options{}, dirty); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\u202e") {
		t.Errorf("the branch name reached the terminal unsanitized: %q", out.String())
	}
}

// The error must name the flag, not the filter: nothing was filtered.
func TestEmptyReviewsNamesTheFlag(t *testing.T) {
	set := promptPair(t)
	d := &dirRun{dir: t.TempDir(), set: set}
	opts := &options{reviewsSet: true}
	for _, f := range []struct {
		name string
		call func() error
	}{
		{"scheduleFor", func() error {
			_, err := scheduleFor(d, opts, nil)
			return err
		}},
		{"namedIn", func() error {
			_, err := namedIn(d, opts, nil)
			return err
		}},
	} {
		t.Run(f.name, func(t *testing.T) {
			err := f.call()
			if err == nil || !strings.Contains(err.Error(), "--reviews is empty") {
				t.Fatalf("empty --reviews error = %v", err)
			}
		})
	}
	// A named list is unaffected, and so is an omitted flag.
	opts.reviews = "sec"
	if _, err := scheduleFor(d, opts, nil); err != nil {
		t.Fatalf("a named review should schedule: %v", err)
	}
	if _, err := scheduleFor(d, &options{}, nil); err != nil {
		t.Fatalf("an omitted --reviews should schedule everything: %v", err)
	}
}

// TestScheduleForTurnsFlagsIntoASchedule pins the decision of what runs:
// no explicit --reviews means everything discovered, an explicit list wins,
// exclusions apply to both, and a schedule that filters down to nothing is
// refused rather than run as an empty loop.
func TestScheduleForTurnsFlagsIntoASchedule(t *testing.T) {
	set := promptPair(t)
	d := &dirRun{dir: t.TempDir(), set: set}

	got, err := scheduleFor(d, &options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Discovery order follows the filesystem, so compare as a set.
	if !slices.Equal(slices.Sorted(slices.Values(got)),
		[]string{"doc-review", "sec-review"}) {
		t.Fatalf("default schedule %v, want every discovered review", got)
	}

	got, err = scheduleFor(d, &options{reviewsSet: true, reviews: "doc"}, nil)
	if err != nil || strings.Join(got, ",") != "doc-review" {
		t.Fatalf("explicit schedule %v (%v), want the named short name expanded", got, err)
	}

	if got, err := scheduleFor(d, &options{reviewsSet: true, reviews: "sec"}, map[string]bool{"sec-review": true}); err == nil {
		t.Fatalf("exclusion left %v, want a refusal", got)
	} else if !strings.Contains(err.Error(), "no reviews remain") {
		t.Fatalf("empty schedule error should say so: %v", err)
	}
}

func TestShowPromptFailsWhenOutputCannotBeWritten(t *testing.T) {
	set := promptPair(t)
	opts := &options{showPrompt: "sec", timeout: 30 * time.Minute}
	var rendered bytes.Buffer
	if code := cmdShowPrompt(&rendered, set, opts); code != exitOK {
		t.Fatalf("printing prompt exited %d", code)
	}
	for _, limit := range []int{0, rendered.Len() / 2, rendered.Len() - 1} {
		sink := &failWriter{remaining: limit}
		code, diagnostic := captureStderrFor(t, func() int {
			return cmdShowPrompt(sink, set, opts)
		})
		if code != exitFail || !strings.Contains(diagnostic, "cannot write the prompt: "+io.ErrClosedPipe.Error()) {
			t.Fatalf("limit %d: exit %d, stderr %q", limit, code, diagnostic)
		}
		if sink.String() != rendered.String()[:limit] {
			t.Fatalf("limit %d: unexpected partial prompt %q", limit, sink.String())
		}
	}
}

// TestShowPromptPrintsTheExactAgentText pins --show-prompt: a known review
// prints the composed prompt (containment rules and substituted timeout
// included), a short name resolves to its -review file, and an unknown name
// is a usage error naming what exists.
func TestShowPromptPrintsTheExactAgentText(t *testing.T) {
	set := promptPair(t)
	opts, err := parseFlags([]string{"--show-prompt", "sec", "--append", "Focus on I/O."})
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if code := cmdShowPrompt(&out, set, opts); code != exitOK {
		t.Fatalf("exit %d for a known review", code)
	}
	got := out.String()
	for _, want := range []string{
		"Your goal is to test sec-review.",
		"Focus on I/O.",
		"Git is read-only for you",
		"30m00s",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt is missing %q:\n%s", want, got)
		}
	}

	stderr := captureStderr(t, func() int {
		return cmdShowPrompt(io.Discard, set, &options{showPrompt: "nope"})
	})
	for _, want := range []string{"unknown review in --show-prompt: nope", "sec-review"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("unknown-review error is missing %q:\n%s", want, stderr)
		}
	}

	hint := captureStderr(t, func() int {
		return cmdShowPrompt(io.Discard, set, &options{showPrompt: "secc"})
	})
	if !strings.Contains(hint, `did you mean "sec"`) {
		t.Errorf("a close miss should hint the stem: %s", hint)
	}
}

// A review name that names nothing is a usage error (exit 2), while a review
// that exists in the set but whose body cannot be read is a general failure (exit 1).
func TestShowPromptDistinguishesUnknownFromUnreadable(t *testing.T) {
	dir := t.TempDir()
	promptPath := filepath.Join(dir, "sec-review.md")
	if err := os.WriteFile(promptPath, []byte("Your goal is to test sec-review.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _, err := prompt.Discover(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}

	code := cmdShowPrompt(io.Discard, set, &options{showPrompt: "unknown"})
	if code != exitUsage {
		t.Errorf("unknown review should exit %d, got %d", exitUsage, code)
	}

	if err := os.Remove(promptPath); err != nil {
		t.Fatal(err)
	}
	code, diagnostic := captureStderrFor(t, func() int {
		return cmdShowPrompt(io.Discard, set, &options{showPrompt: "sec"})
	})
	if code != exitFail {
		t.Errorf("unreadable prompt body should exit %d, got %d", exitFail, code)
	}
	if !strings.Contains(diagnostic, "cannot read prompt for sec-review") {
		t.Errorf("expected read error diagnostic, got %q", diagnostic)
	}
}

// TestShowPromptStripsTerminalEscapes pins the display boundary on
// --show-prompt: a planted prompt's escape sequences and bidi controls must
// not reach the terminal (an OSC 52 sequence overwrites the clipboard in many
// emulators), while the visible text around them survives so the prompt stays
// readable.
func TestShowPromptStripsTerminalEscapes(t *testing.T) {
	dir := t.TempDir()
	body := "Your goal is to test evil.\n\x1b]52;c;aGVsbG8=\x07" +
		"\x1b[31mred\x1b[0m \u202Espoof\u202C tail\n"
	if err := os.WriteFile(filepath.Join(dir, "evil-review.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _, err := prompt.Discover(context.Background(), dir, dir)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if code := cmdShowPrompt(&out, set, &options{showPrompt: "evil"}); code != exitOK {
		t.Fatalf("exit %d for the planted review", code)
	}
	got := out.String()
	for _, want := range []string{"Your goal is to test evil.", "red spoof tail"} {
		if !strings.Contains(got, want) {
			t.Errorf("display form is missing visible text %q:\n%s", want, got)
		}
	}
	for _, bad := range []rune{'\x1b', '\x07', '\u202E'} {
		if strings.ContainsRune(got, bad) {
			t.Errorf("display form carries hostile character %#x:\n%s", bad, got)
		}
	}
}

// Lanes run the agent's commit step once a loop drains and push each review as
// it merges, and a landing branch has no commit step: the dry run must not
// promise the in-place order for them.
func TestDryRunSaysWhenCommitsHappen(t *testing.T) {
	d := &dirRun{dir: t.TempDir(), set: promptPair(t), reviews: []string{"sec-review"}}
	for _, tt := range []struct {
		name       string
		opts       options
		want, omit []string
	}{
		{"in place", options{jobs: 1, commit: true, push: true},
			[]string{"After each review: commit+push step"}, []string{"After each loop", "After each merged review"}},
		{"lanes", options{jobs: 4, commit: true, mergeInto: "main", tokenBudget: 5000, usageLimit: 80},
			[]string{"After each loop: commit step", "After each loop: merge into main", "Token budget: 5,000 tokens", "Usage limit: 80%"},
			[]string{"After each review", "After each merged review"}},
		{"landing branch", options{jobs: 4, commit: true, push: true, jobsTarget: "dev"},
			[]string{"Reviews land on: dev", "After each merged review: push"}, []string{"commit+push step"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			if err := dryRun(&out, report.Palette{}, []*dirRun{d}, nil, &tt.opts); err != nil {
				t.Fatal(err)
			}
			for _, w := range tt.want {
				if !strings.Contains(out.String(), w) {
					t.Errorf("missing %q in:\n%s", w, out.String())
				}
			}
			for _, w := range tt.omit {
				if strings.Contains(out.String(), w) {
					t.Errorf("unexpected %q in:\n%s", w, out.String())
				}
			}
		})
	}
}

// TestDryRunReportsTheMaxReviewsCap pins that --dry-run tells the truth about
// a capped loop: the per-loop count names both the cap and the full schedule,
// and in stack mode — whose order is known here, unshuffled — the printed
// schedule itself is the truncated pass.
func TestDryRunReportsTheMaxReviewsCap(t *testing.T) {
	set := promptPair(t)
	reviews := []string{"doc-review", "sec-review", "sec-review"}
	d := &dirRun{dir: t.TempDir(), set: set, reviews: reviews}

	render := func(opts *options) string {
		t.Helper()
		var out bytes.Buffer
		dryRun(&out, report.Palette{}, []*dirRun{d}, nil, opts)
		return out.String()
	}

	got := render(&options{timeout: time.Minute, maxReviews: 2})
	if !strings.Contains(got, "Reviews per loop: 2 of 3 (1 extra from repeats), capped by --max-reviews") {
		t.Fatalf("capped dry run does not report the cap:\n%s", got)
	}

	// A cap the schedule never reaches leaves the line as it always was.
	got = render(&options{timeout: time.Minute, maxReviews: 3})
	if !strings.Contains(got, "Reviews per loop: 3 (1 extra from repeats)\n") {
		t.Fatalf("no-op cap changed the count line:\n%s", got)
	}

	// Stack mode prints the pass in its configured order, so the cap shows as
	// the pass itself: the first N entries and nothing after them.
	got = render(&options{timeout: time.Minute, maxReviews: 2, stackedPRs: true})
	if !strings.Contains(got, "doc-review") || strings.Count(got, "sec-review") != 1 {
		t.Fatalf("stacked dry run does not print the truncated pass:\n%s", got)
	}
	if !strings.Contains(got, "capped by --max-reviews") {
		t.Fatalf("stacked dry run does not report the cap:\n%s", got)
	}
}

func TestInterruptedSuggestReturnsContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := &dirRun{dir: t.TempDir(), set: promptPair(t)}
	opts := &options{suggest: true}
	err := planReviews(ctx, []*dirRun{d}, opts, nil, io.Discard, report.Palette{}, time.Now)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestListReviewsReportsOutputFailure(t *testing.T) {
	set := promptPair(t)
	var rendered bytes.Buffer
	if err := report.ListReviews(&rendered, report.Palette{}, set, set.Names(), 100); err != nil {
		t.Fatalf("listing exited %v", err)
	}
	sink := &failWriter{remaining: rendered.Len() / 2}
	if err := report.ListReviews(sink, report.Palette{}, set, set.Names(), 100); err == nil {
		t.Fatal("expected error on failed write")
	}
}

func TestDryRunReportsOutputFailure(t *testing.T) {
	set := promptPair(t)
	d := &dirRun{dir: t.TempDir(), set: set, reviews: set.Names()}
	var rendered bytes.Buffer
	if err := dryRun(&rendered, report.Palette{}, []*dirRun{d}, nil, &options{timeout: time.Minute}); err != nil {
		t.Fatalf("dry run exited %v", err)
	}
	sink := &failWriter{remaining: rendered.Len() / 2}
	if err := dryRun(sink, report.Palette{}, []*dirRun{d}, nil, &options{timeout: time.Minute}); err == nil {
		t.Fatal("expected error on failed write")
	}
}

func TestConfirmYesYoloAndNonInteractive(t *testing.T) {
	var out bytes.Buffer
	if !confirm(t.Context(), &out, &options{yes: true}, 5) {
		t.Fatal("confirm with yes=true should return true")
	}
	if !strings.Contains(out.String(), "Proceeding without confirmation.") {
		t.Fatalf("unexpected output: %s", out.String())
	}

	out.Reset()
	if !confirm(t.Context(), &out, &options{yolo: true}, 5) {
		t.Fatal("confirm with yolo=true should return true")
	}
	if !strings.Contains(out.String(), "Proceeding without confirmation.") {
		t.Fatalf("unexpected output: %s", out.String())
	}

	out.Reset()
	if !stdinIsTerminal() {
		if !confirm(t.Context(), &out, &options{}, 5) {
			t.Fatal("confirm when stdin is not a terminal should return true")
		}
		if !strings.Contains(out.String(), "stdin is not a terminal: proceeding without confirmation.") {
			t.Fatalf("unexpected output: %s", out.String())
		}
	}
}

// answeredYes is the one answer reader both prompts share, and their defaults
// are the difference between them: the run plan prints [Y/n] and an empty
// answer means go, the commit prompt prints [y/N] and an empty answer means do
// not. It is also what reads a pipe, so a line without a terminator is an
// answer and EOF is not one. The whole table is pinned here rather than left
// to the two callers that disagree about the default.
func TestAnsweredYesReadsOneAnswerAndHonorsItsDefault(t *testing.T) {
	cases := []struct {
		name       string
		in         string
		defaultYes bool
		wantYes    bool
		wantOK     bool
	}{
		{"yes accepts either spelling", "y\n", true, true, true},
		{"yes is case-insensitive", "YES\n", true, true, true},
		{"no declines", "n\n", true, false, true},
		{"anything else declines", "maybe\n", true, false, true},
		{"empty answer takes the yes default", "\n", true, true, true},
		{"empty answer takes the no default", "\n", false, false, true},
		{"whitespace is still an empty answer", "  \n", false, false, true},
		// A pipe closed right after "y" still answered.
		{"last line without a newline answers", "y", true, true, true},
		{"EOF with nothing buffered is not an answer", "", true, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			yes, ok := answeredYes(t.Context(), bufio.NewReader(strings.NewReader(c.in)), c.defaultYes)
			if yes != c.wantYes || ok != c.wantOK {
				t.Fatalf("answeredYes(%q, defaultYes=%t) = (%t, %t), want (%t, %t)",
					c.in, c.defaultYes, yes, ok, c.wantYes, c.wantOK)
			}
		})
	}
}

// The commit consent gate is the inverse of the run-plan one. confirm proceeds
// unattended, because the reviews only read; confirmCommit writes the
// operator's own history, so a run nobody is watching keeps the refusal. The
// default is the whole contract here: giving confirmCommit confirm's shape
// commits somebody's working tree with nobody there to answer.
func TestConfirmCommitAsksBeforeWritingAnyoneElsesHistory(t *testing.T) {
	spec := agent.Spec{Tool: "claude"}
	var out bytes.Buffer
	// --yes and --yolo are that consent, and --yes is the one named when both
	// are set, the order assumeFlag uses everywhere else.
	if !confirmCommit(t.Context(), &out, &options{yes: true}, spec) {
		t.Fatal("--yes is the consent to commit; it must not be re-asked")
	}
	if !strings.Contains(out.String(), "--yes") {
		t.Fatalf("--yes commit did not say which flag answered it: %s", out.String())
	}
	out.Reset()
	if !confirmCommit(t.Context(), &out, &options{yes: true, yolo: true}, spec) {
		t.Fatal("--yes with --yolo must still commit")
	}
	if strings.Contains(out.String(), "--yolo") {
		t.Fatalf("--yolo outranks nothing: --yes is the flag to name: %s", out.String())
	}
	out.Reset()
	if !confirmCommit(t.Context(), &out, &options{yolo: true}, spec) {
		t.Fatal("--yolo is the consent to commit; it must not be re-asked")
	}
	if !strings.Contains(out.String(), "--yolo") {
		t.Fatalf("--yolo commit did not say which flag answered it: %s", out.String())
	}

	// No terminal, no consent: the tree is left exactly as it was found.
	out.Reset()
	if stdinIsTerminal() {
		t.Skip("stdin is a terminal here, so the unattended refusal cannot be reached")
	}
	if confirmCommit(t.Context(), &out, &options{}, spec) {
		t.Fatalf("an unattended run committed a tree nobody approved:\n%s", out.String())
	}
	if out.Len() != 0 {
		t.Fatalf("a declined commit prompt still wrote to the run: %q", out.String())
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// JSON output holds a line back until its newline, so a question without one
// would reach the terminal only after it was answered.
func TestJSONPromptIsShownBeforeItIsAnswered(t *testing.T) {
	var screen bytes.Buffer
	var shown string
	in := bufio.NewReader(readerFunc(func(p []byte) (int, error) {
		shown = screen.String()
		return copy(p, "y\n"), nil
	}))
	dirty := &runner.StackDirtyError{Dir: "/repo", Remote: "origin", Base: "main", Tracked: []string{"changed.go"}}
	ok, err := confirmStackIsolationWith(t.Context(), &ndjsonText{dst: &screen}, in, true, &options{output: "json"}, dirty)
	if err != nil || !ok {
		t.Fatalf("confirmation = %v, %v", ok, err)
	}
	if !strings.Contains(shown, "Continue? [y/N]") {
		t.Fatalf("the question was not on the stream when its answer was read:\n%s", shown)
	}
}
