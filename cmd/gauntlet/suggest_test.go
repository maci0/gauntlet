// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
)

// suggestFixture builds a two-review catalog and a fake triage agent whose
// output the tests control.
func suggestFixture(t *testing.T, agentBody string) (*dirRun, *options) {
	t.Helper()
	dir := t.TempDir()
	promptDir := filepath.Join(dir, "prompts")
	if err := os.MkdirAll(promptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"sec-review", "doc-review"} {
		body := "Your goal is to test " + n + ".\n"
		if err := os.WriteFile(filepath.Join(promptDir, n+".md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	set, _, err := prompt.Discover(context.Background(), promptDir, promptDir)
	if err != nil {
		t.Fatal(err)
	}

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "claude")
	script := "#!/bin/sh\n" + agentBody + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	d := &dirRun{dir: dir, set: set}
	opts := &options{
		suggest:        true,
		bin:            map[string]string{"claude": bin},
		suggestTimeout: 30 * time.Second,
		yes:            true, // stdin is not interactive under go test anyway; be explicit
	}
	return d, opts
}

// The suggest step names the directory it read and says which agent chose
// what, and both go straight to a terminal from planReviews rather than
// through a reporter that would sanitize. The directory is the reviewed
// repository's to name, so its base is cleaned before it reaches the screen.
func TestSuggestSanitizesTheDirectoryTag(t *testing.T) {
	// Two runs are what turn a directory into a tag: with one, planReviews
	// prints no name at all and the hostile component never reaches a line.
	first, opts := suggestFixture(t, `echo "RELEVANT: doc-review: docs drifted"`)
	second, _ := suggestFixture(t, `echo "RELEVANT: doc-review: docs drifted"`)
	// The controlled echo fixture checks terminal display. Seatbelt correctly
	// refuses the hostile directory below as a sandbox root on macOS.
	opts.noSandbox = true
	// The last component is the reviewed repository's to name, so move one
	// run's directory under a name carrying an escape sequence and a BEL.
	second.dir = filepath.Join(filepath.Dir(second.dir), "evil\x1b[31mred\x07")
	if err := os.MkdirAll(second.dir, 0o755); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := planReviews(context.Background(), []*dirRun{first, second}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.ContainsAny(got, "\x1b\x07") {
		t.Fatalf("the suggest header passed an escape or a BEL to the terminal: %q", got)
	}
	if !strings.Contains(got, "suggests") {
		t.Fatalf("the suggest header did not print:\n%s", got)
	}
}

// The -r suggest flow must turn one agent's RELEVANT lines into exactly that
// schedule, and report which agent chose it.
func TestSelectReviewsRunsTheSuggestStep(t *testing.T) {
	d, opts := suggestFixture(t, `echo "thinking"; echo "RELEVANT: sec-review: has auth code"`)
	var out bytes.Buffer

	err := planReviews(context.Background(), []*dirRun{d}, opts, []agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.reviews; len(got) != 1 || got[0] != "sec-review" {
		t.Fatalf("schedule %v, want the one suggested review", got)
	}
	if !strings.Contains(out.String(), "suggests 1 of 2") ||
		!strings.Contains(out.String(), "has auth code") {
		t.Fatalf("the choice and its reason were not reported:\n%s", out.String())
	}
}

// A review named beside --suggest is scheduled as well as what the agent
// picks, and one that appears on both lists is scheduled twice: repeats are
// weight, which is how a person says "and lean on this one".
func TestSuggestAddsWhatWasNamed(t *testing.T) {
	d, opts := suggestFixture(t, `echo "RELEVANT: sec-review: has auth code"`)
	opts.reviews, opts.reviewsSet = "sec,doc", true
	var out bytes.Buffer

	if err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	got := d.reviews
	if len(got) != 3 {
		t.Fatalf("schedule %v, want the suggestion plus both named reviews", got)
	}
	sec := 0
	for _, n := range got {
		if n == "sec-review" {
			sec++
		}
	}
	if sec != 2 {
		t.Fatalf("sec-review appears %d times in %v, want twice: suggested and named", sec, got)
	}
	if !strings.Contains(out.String(), "named on the command line") {
		t.Fatalf("the report hides what was named:\n%s", out.String())
	}
}

// TestPaddedNamesAndWeightedMatchReference pins the one-pass name
// formatting in modes.go to the two-pass forms it replaced, on every
// shape the previews render: names are right-padded one column past the
// widest, measured in terminal cells, and a weighted schedule spells
// each distinct name once, with repeats as "(xN)", in first-seen order.
// The dry-run column test and the suggest previews check the rendering
// agrees with itself; this reference catches a gap or a count the
// one-pass form drops or adds.
func TestPaddedNamesAndWeightedMatchReference(t *testing.T) {
	refPadded := func(names []string) []string {
		col := 0
		for _, n := range names {
			col = max(col, report.Cells(n))
		}
		out := make([]string, len(names))
		for i, n := range names {
			out[i] = report.PadCells(n, col+1)
		}
		return out
	}
	refWeighted := func(names []string) string {
		counts := map[string]int{}
		order := []string{}
		for _, n := range names {
			if counts[n] == 0 {
				order = append(order, n)
			}
			counts[n]++
		}
		parts := make([]string, len(order))
		for i, n := range order {
			parts[i] = n
			if counts[n] > 1 {
				parts[i] = n + " (x" + strconv.Itoa(counts[n]) + ")"
			}
		}
		return strings.Join(parts, ", ")
	}
	cases := [][]string{
		nil,
		{},
		{"only-review"},
		{"sec-review", "doc-review"},
		{"a-review", "longer-review-name", "x-review"},
		{"café-review", "日本語-review", "aaaa-review"},
		{"sec-review", "sec-review", "doc-review"},
		{"doc-review", "sec-review", "doc-review", "sec-review", "sec-review"},
		{"", "x-review"},
	}
	for _, names := range cases {
		if got, want := paddedNames(names), refPadded(names); !slices.Equal(got, want) {
			t.Errorf("paddedNames(%q) = %q, want PadCells reference %q", names, got, want)
		}
		if len(names) == 0 {
			continue
		}
		if got, want := weighted(names), refWeighted(names); got != want {
			t.Errorf("weighted(%q) = %q, want %q", names, got, want)
		}
	}
	// Premise: the corpus reaches a repeat in each position, so a
	// first-seen-only or last-seen-only count cannot pass.
	if got := weighted([]string{"sec-review", "doc-review", "sec-review", "doc-review", "sec-review"}); got != "sec-review (x3), doc-review (x2)" {
		t.Fatalf("weighted premise = %q, want repeated names spelled out", got)
	}
	if got := paddedNames([]string{"a-review", "longer-review"}); len(got) != 2 || report.Cells(got[0]) != report.Cells(got[1]) || report.Cells(got[1]) != report.Cells("longer-review")+1 {
		t.Fatalf("paddedNames premise = %q, want one column past the widest", got)
	}
}

func TestSuggestWeightsAddToManualRepeats(t *testing.T) {
	d, opts := suggestFixture(t, `echo "RELEVANT: sec-review: weight=3: critical auth"; echo "RELEVANT: doc-review: weight=0: skip"`)
	opts.reviews, opts.reviewsSet = "sec,doc", true
	var out bytes.Buffer
	if err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.reviews, ","); got != "sec-review,sec-review,sec-review,sec-review,doc-review" {
		t.Fatalf("schedule %s, want three suggested passes plus both manual entries", got)
	}
	if !strings.Contains(out.String(), "(x3) critical auth") || !strings.Contains(out.String(), "suggests 1 of 2") {
		t.Fatalf("the preview hides suggested weights:\n%s", out.String())
	}
}

// An exit code of 0 with unusable output is as much a failure as a nonzero
// exit: running everything by accident is the alternative.
func TestSelectReviewsRefusesAnAgentWithNoSuggestions(t *testing.T) {
	d, opts := suggestFixture(t, `echo "I would run everything"`)
	var out bytes.Buffer

	err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
	if !errors.Is(err, errAgentFailed) {
		t.Fatalf("an agent that picks nothing must fail the triage step, got %v", err)
	}
}

// Exclusions apply to suggested reviews too: an agent cannot talk its way
// around --exclude.
func TestSelectReviewsFiltersSuggestedReviewsThroughExclude(t *testing.T) {
	d, opts := suggestFixture(t, `echo "RELEVANT: sec-review: x"; echo "RELEVANT: doc-review: y"`)
	opts.exclude = "sec"
	var out bytes.Buffer

	err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if got := d.reviews; len(got) != 1 || got[0] != "doc-review" {
		t.Fatalf("excluded suggestion survived: %v", got)
	}
}

// The confirmation is the consent gate, so it has to describe the run that
// will actually happen. --exclude applies to what was named on the command
// line as well as to what the agent picked, and the preview used to be built
// with no exclusions at all: it listed a review the schedule then dropped, and
// counted it in the total the prompt asks about.
func TestSuggestPreviewHidesWhatExcludeRemoves(t *testing.T) {
	d, opts := suggestFixture(t, `echo "RELEVANT: doc-review: y"`)
	opts.reviews, opts.reviewsSet = "sec,doc", true
	opts.exclude = "sec"
	var out bytes.Buffer

	if err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	// The schedule is the control: it has always applied the exclusion, so a
	// test that only read the preview could not tell which half was wrong.
	if got := d.reviews; len(got) != 2 {
		t.Fatalf("schedule %v, want the suggestion plus the one surviving named review", got)
	}
	for _, n := range d.reviews {
		if n == "sec-review" {
			t.Fatalf("excluded review reached the schedule: %v", d.reviews)
		}
	}
	report := out.String()
	if !strings.Contains(report, "doc-review") {
		t.Fatalf("the preview lost what was named:\n%s", report)
	}
	if strings.Contains(report, "sec-review") {
		t.Fatalf("the preview offers an excluded review for confirmation:\n%s", report)
	}
}

// Every directory gets its own triage: their prompt sets differ, so one
// directory's answer is not another's. They run together, because several
// trees would otherwise be one suggest timeout after another.
func TestSuggestRunsForEveryDirectory(t *testing.T) {
	// The fake agent answers with whatever the directory it runs in is named
	// after: proof that each directory was asked on its own. Both agents also
	// register a slot while they work, and report an overlap the moment two
	// slots exist at once, which is proof of concurrency that no wall clock
	// under load can fake or flake.
	bar := t.TempDir()
	body := `
slots="` + bar + `/slots"
mkdir -p "$slots"
mkdir "$slots/$(basename "$PWD")" 2>/dev/null
i=0
while [ "$i" -lt 150 ]; do
	if [ "$(ls "$slots" | wc -l)" -ge 2 ]; then
		echo overlapping > "` + bar + `/concurrent"
		break
	fi
	i=$((i+1))
	sleep 0.02
done
case "$PWD" in
*a) echo "RELEVANT: sec-review: auth code";;
*) echo "RELEVANT: doc-review: docs drifted";;
esac`
	first, opts := suggestFixture(t, body)
	second, _ := suggestFixture(t, body)
	// Both directories share one agent binary and one options set.
	second.dir = renameDir(t, second.dir, "a")

	var out bytes.Buffer
	err := planReviews(context.Background(), []*dirRun{first, second}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	if got := first.reviews; len(got) != 1 || got[0] != "doc-review" {
		t.Fatalf("first directory scheduled %v, want its own answer", got)
	}
	if got := second.reviews; len(got) != 1 || got[0] != "sec-review" {
		t.Fatalf("second directory scheduled %v, want its own answer", got)
	}
	if _, err := os.Stat(filepath.Join(bar, "concurrent")); err != nil {
		t.Fatalf("the two suggest steps never overlapped, so they did not run together: %v", err)
	}
	if !strings.Contains(out.String(), "reviews in ") {
		t.Fatalf("the report does not say which directory each answer belongs to:\n%s", out.String())
	}
}

// TestSuggestFanOutAsksEveryDirectoryOnce pins the threaded suggest step in
// planReviews: one goroutine per directory, each reading its own pools[i]
// and writing only results[i]. Every directory must be asked exactly once,
// its answer must land in its own schedule (prefilled with noise so a missed
// write shows), a shared-index capture that sent every goroutine to the
// last directory fails, and the report stays in directory order.
func TestSuggestFanOutAsksEveryDirectoryOnce(t *testing.T) {
	bar := t.TempDir()
	body := `
slots="` + bar + `/slots"
log="` + bar + `/asked.log"
mkdir -p "$slots"
basename "$PWD" >> "$log"
mkdir "$slots/$(basename "$PWD")" 2>/dev/null
i=0
while [ "$i" -lt 150 ]; do
	if [ "$(ls "$slots" | wc -l)" -ge 3 ]; then
		echo overlapping > "` + bar + `/concurrent"
		break
	fi
	i=$((i+1))
	sleep 0.02
done
case "$(basename "$PWD")" in
dir-a) echo "RELEVANT: sec-review: alpha";;
dir-b) echo "RELEVANT: doc-review: bravo";;
*) echo "RELEVANT: sec-review: charlie";;
esac`
	names := []string{"dir-a", "dir-b", "dir-c"}
	want := map[string]string{"dir-a": "sec-review", "dir-b": "doc-review", "dir-c": "sec-review"}
	reason := map[string]string{"dir-a": "alpha", "dir-b": "bravo", "dir-c": "charlie"}
	var runs []*dirRun
	var opts *options
	for _, name := range names {
		d, o := suggestFixture(t, body)
		if opts == nil {
			opts = o
			opts.noSandbox = true
		}
		d.dir = renameDir(t, d.dir, name)
		d.reviews = []string{"stale-review"}
		runs = append(runs, d)
	}

	var out bytes.Buffer
	if err := planReviews(context.Background(), runs, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	for _, d := range runs {
		name := filepath.Base(d.dir)
		if got := d.reviews; len(got) != 1 || got[0] != want[name] {
			t.Fatalf("%s scheduled %v, want its own answer %q", name, got, want[name])
		}
	}
	asked, err := os.ReadFile(filepath.Join(bar, "asked.log"))
	if err != nil {
		t.Fatal(err)
	}
	gotNames := strings.Fields(string(asked))
	if len(gotNames) != len(names) {
		t.Fatalf("suggest asked %v, want each of %v exactly once", gotNames, names)
	}
	counts := map[string]int{}
	for _, g := range gotNames {
		counts[g]++
	}
	for _, name := range names {
		if counts[name] != 1 {
			t.Fatalf("suggest asked %s %d times in %v, want once", name, counts[name], gotNames)
		}
	}
	if _, err := os.Stat(filepath.Join(bar, "concurrent")); err != nil {
		t.Fatalf("the three suggest steps never overlapped, so the fan-out fell back to one thread: %v", err)
	}
	reportText := out.String()
	ia, ib, ic := strings.Index(reportText, reason["dir-a"]), strings.Index(reportText, reason["dir-b"]), strings.Index(reportText, reason["dir-c"])
	if ia < 0 || ib < 0 || ic < 0 || !(ia < ib && ib < ic) {
		t.Fatalf("report is not in directory order (alpha=%d bravo=%d charlie=%d):\n%s", ia, ib, ic, reportText)
	}
}

// renameDir moves a test directory so its basename is predictable.
func renameDir(t *testing.T, dir, name string) string {
	t.Helper()
	next := filepath.Join(filepath.Dir(dir), name)
	if err := os.Rename(dir, next); err != nil {
		t.Fatal(err)
	}
	return next
}

// --dry-run and --list never run reviews, so they must not prompt for
// confirmation before displaying their output.
func TestSuggestDryRunAndListDoNotAskForConfirmation(t *testing.T) {
	for _, mode := range []string{"dry-run", "list"} {
		t.Run(mode, func(t *testing.T) {
			d, opts := suggestFixture(t, `echo "RELEVANT: sec-review: has auth code"`)
			opts.yes = false
			if mode == "dry-run" {
				opts.dryRun = true
			} else {
				opts.list = true
			}
			var out bytes.Buffer
			err := planReviews(context.Background(), []*dirRun{d}, opts, []agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
			if err != nil {
				t.Fatalf("mode %s failed with: %v", mode, err)
			}
			if strings.Contains(out.String(), "Run these") || strings.Contains(out.String(), "[Y/n]") {
				t.Fatalf("mode %s prompted for confirmation:\n%s", mode, out.String())
			}
			if len(d.reviews) != 1 || d.reviews[0] != "sec-review" {
				t.Fatalf("mode %s scheduled %v, want sec-review", mode, d.reviews)
			}
		})
	}
}

// Built-in repeat weights use the same additive schedule and cap as model
// weights. The fake external agent must never run when the default is local.
func TestBuiltinSuggestWeightsAddToManualRepeats(t *testing.T) {
	d, opts := suggestFixture(t, "exit 99")
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(d.dir, "main.go"), []byte("package main\n// bcrypt database/sql unsafe.Pointer exec.Command\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := parseFlags([]string{"--suggest", "--reviews", "sec,sec", "--exclude", "doc"})
	if err != nil {
		t.Fatal(err)
	}
	opts.suggestAgent, opts.reviews, opts.reviewsSet, opts.exclude = parsed.suggestAgent, parsed.reviews, parsed.reviewsSet, parsed.exclude
	var out bytes.Buffer
	if err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(d.reviews, ","); got != "sec-review,sec-review,sec-review,sec-review,sec-review" {
		t.Fatalf("schedule %s, want three suggested passes plus two manual repeats", got)
	}
	if !strings.Contains(out.String(), "(x3)") || !strings.Contains(out.String(), "gauntlet suggests 1 of 1") {
		t.Fatalf("the preview hides built-in weights:\n%s", out.String())
	}
}

// The built-in file-signal suggester is not an agent: it launches nothing, so
// a tree it finds no signal in is not a failed agent, and saying "agent
// failed" names a launch that never happened. It is an empty schedule, which
// is a usage error like every other one, and the message has to say what to do
// about it.
func TestBuiltinSuggestWithNoSignalIsAUsageErrorNotAFailedAgent(t *testing.T) {
	d, opts := suggestFixture(t, "exit 99")
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	// A tree with no source at all: nothing for the signal reader to match.
	d.dir = t.TempDir()
	opts.suggestAgent = &agent.Spec{Tool: evidence.AgentName}
	var out bytes.Buffer

	err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
	if err == nil {
		t.Fatal("the file-signal suggester picking nothing must be an error, not an empty schedule")
	}
	if errors.Is(err, errAgentFailed) {
		t.Fatalf("a suggester that launched no agent must not be reported as a failed one: %v", err)
	}
	for _, want := range []string{"--reviews", "--suggest-agent"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message does not say what to do (%s): %v", want, err)
		}
	}
}

// With a review named beside it, an empty suggestion does not stop the run. The
// preview still has to say that nothing was suggested and what runs instead.
func TestEmptySuggestionReportsWhatRunsInstead(t *testing.T) {
	d, opts := suggestFixture(t, "exit 99")
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	d.dir = t.TempDir() // no source, so no signal
	opts.suggestAgent = &agent.Spec{Tool: evidence.AgentName}
	opts.reviews, opts.reviewsSet = "sec", true
	var out bytes.Buffer

	if err := planReviews(t.Context(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(d.reviews, []string{"sec-review"}) {
		t.Fatalf("schedule %v, want the named review alone", d.reviews)
	}
	for _, want := range []string{"no review matched anything", "only sec-review, named on the command line"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the preview does not say %q:\n%s", want, out.String())
		}
	}
}

// The lane ceiling the picker offers must stay inside what --jobs
// accepts and inside the CPUs the process may run on. An explicit
// GOMAXPROCS above the affinity count must not raise the offer past
// the mask, and no machine may offer more than maxJobs lanes.
func TestAvailableCPUsRespectsAffinityAndJobsCeiling(t *testing.T) {
	prev := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	runtime.GOMAXPROCS(maxJobs + 10)
	if got := availableCPUs(); got > maxJobs {
		t.Errorf("availableCPUs with GOMAXPROCS above ceiling = %d, want at most --jobs ceiling %d", got, maxJobs)
	}
	if c := runtime.NumCPU(); c > 0 {
		if got := availableCPUs(); got > c {
			t.Errorf("availableCPUs = %d, want at most NumCPU %d (affinity mask)", got, c)
		}
	}
	runtime.GOMAXPROCS(1)
	if got := availableCPUs(); got != 1 {
		t.Errorf("availableCPUs with GOMAXPROCS=1 = %d, want 1", got)
	}
}

// The agent step keeps its own exit code: a real CLI that failed to produce
// suggestions is a run failure (exit 1), not a usage error.
func TestAgentSuggestFailureIsStillAFailedAgent(t *testing.T) {
	d, opts := suggestFixture(t, "exit 1")
	var out bytes.Buffer

	err := planReviews(context.Background(), []*dirRun{d}, opts,
		[]agent.Spec{{Tool: "claude"}}, &out, report.Palette{}, time.Now)
	if !errors.Is(err, errAgentFailed) {
		t.Fatalf("an agent that fails to suggest must stay a failed agent, got %v", err)
	}
}
