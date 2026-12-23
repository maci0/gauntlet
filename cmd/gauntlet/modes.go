// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

// The non-looping modes: printing a prompt, planning a loop, and turning flags
// (or an agent's triage) into the list of reviews to schedule.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/evidence"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/maci0/gauntlet/internal/report"
	"github.com/maci0/gauntlet/internal/runner"
)

// resolveReview looks up name (or name+"-review") in set. When absent, ok is
// false and hint holds a fuzzy " (did you mean ...?)" suffix if one is close.
func resolveReview(set prompt.Set, name string) (rev prompt.Review, hint string, ok bool) {
	if rev, ok = set.Get(name); ok {
		return rev, "", true
	}
	if rev, ok = set.Get(name + "-review"); ok {
		return rev, "", true
	}
	names := set.Names()
	candidates := make([]string, 0, len(names)*2)
	candidates = append(candidates, names...)
	for _, n := range names {
		if stem, cut := strings.CutSuffix(n, "-review"); cut {
			candidates = append(candidates, stem)
		}
	}
	return prompt.Review{}, closestHint(name, candidates), false
}

// cmdShowPrompt prints the prompt as composed for an agent, through
// normalize.Document (see the display comment in the body).
func cmdShowPrompt(out io.Writer, set prompt.Set, opts *options) int {
	rev, hint, ok := resolveReview(set, opts.showPrompt)
	if !ok {
		return failExit("usage", fmt.Sprintf("unknown review in --show-prompt: %s%s (Reviews: %s)",
			opts.showPrompt, hint, strings.Join(set.Names(), ", ")))
	}
	name := rev.Name
	body, err := rev.Body()
	if err != nil {
		return failExit("failed", fmt.Sprintf("cannot read prompt for %s: %v", name, err))
	}
	// Probe the same way a run would: part of the prompt is the tools this
	// machine has.
	//
	// The terminal gets normalize.Document(body), not the composed bytes:
	// a hostile *-review.md can plant an escape sequence (OSC 52, cursor
	// addressing) that fires on inspection. Document strips what can
	// drive or spoof the terminal and keeps line breaks; a run composes
	// the same body without Document.
	if _, err := fmt.Fprintln(out, normalize.Document(
		prompt.Compose(body, opts.timeout, name, opts.yolo, opts.fixLimits, toolsFor(name), opts.paths, opts.appendInstruction))); err != nil {
		return failExit("failed", fmt.Sprintf("cannot write the prompt: %v", err))
	}
	return exitOK
}

// toolsFor reports which of a review's helper binaries this machine has,
// probing the PATH fresh: --show-prompt composes one prompt, so it does not
// share the runner's startup-wide probe.
func toolsFor(review string) prompt.Tools {
	names := agent.ToolsFor(review)
	have, missing := agent.SplitTools(names, agent.ResolveMany(agent.ToolBins(names)))
	return prompt.Tools{Have: have, Missing: missing}
}

// paddedNames right-pads each name to one column past the widest, measuring
// each name once rather than again inside PadCells.
func paddedNames(names []string) []string {
	widths := make([]int, len(names))
	col := 0
	for i, n := range names {
		widths[i] = report.Cells(n)
		col = max(col, widths[i])
	}
	padded := make([]string, len(names))
	for i, n := range names {
		padded[i] = n
		if gap := col + 1 - widths[i]; gap > 0 {
			padded[i] = n + strings.Repeat(" ", gap)
		}
	}
	return padded
}

// dryRun prints the planned schedule. It starts no review, but --suggest has
// already run by the time the mode is reached, so a dry run can still cost
// tokens.
func dryRun(out io.Writer, pal report.Palette, runs []*dirRun, agents []agent.Spec, opts *options) error {
	w := report.ErrWriter{Out: out}
	for _, d := range runs {
		if len(runs) > 1 {
			w.Printf("\n%s\n", pal.Bold(d.dir))
		}
		names := append([]string(nil), d.reviews...)
		capped := opts.maxReviews > 0 && opts.maxReviews < len(d.reviews)
		// Outside stack mode the capped pass is a seeded draw, so the
		// list below is the full schedule pool, not the loop's pass.
		// Say so instead of calling it the one-loop schedule.
		heading := ": planned schedule for one loop"
		if capped && !opts.stackedPRs {
			heading = ": full schedule (one loop draws a capped subset)"
		}
		w.Println(pal.Bold("Dry run") + pal.Dim(heading))
		if opts.stackedPRs {
			// Stack mode never shuffles, so the capped pass is knowable here:
			// the first N of the configured order.
			if capped {
				names = names[:opts.maxReviews]
			}
		} else {
			fuzzy.Sort(names)
		}
		padded := paddedNames(names)
		for i, n := range names {
			rev, _ := d.set.Get(n)
			origin := ""
			if rev.IsProject() {
				origin = " [project]"
			}
			suffix := ""
			// A split review runs as N copies at once, not one pass:
			// name the copies here, or the schedule reads as a single
			// run the real loop never does. A part with no files is
			// skipped at run time, so the copies are the plan, not a
			// promise that every part runs.
			if ncopies := d.split[n]; ncopies > 1 {
				suffix = fmt.Sprintf(" (%d copies, split)", ncopies)
			}
			w.Printf("  %s%s%s\n", padded[i], origin, suffix)
		}
		w.Println()
		// Repeat count inline: uniq builds a deduped copy just to count
		// it, allocating on every dry-run directory. One map pass over
		// d.reviews gives the same count with no slice built.
		seen := make(map[string]bool, len(d.reviews))
		repeats := 0
		for _, n := range d.reviews {
			if seen[n] {
				repeats++
			} else {
				seen[n] = true
			}
		}
		extra := ""
		if repeats > 0 {
			extra = fmt.Sprintf(" (%d extra from repeats)", repeats)
		}
		if capped {
			w.Printf("Reviews per loop: %d of %d%s, capped by --max-reviews\n",
				opts.maxReviews, len(d.reviews), extra)
		} else {
			w.Printf("Reviews per loop: %d%s\n", len(d.reviews), extra)
		}
	}
	mode := "sequential, in place"
	if opts.stackedPRs {
		mode = "sequential, one worktree, linear PR stack"
		if opts.maxLoops != 1 {
			mode = "sequential, new worktree per loop, linear PR stacks"
		}
	} else if opts.jobs > 1 {
		mode = fmt.Sprintf("%d lanes, worktree-isolated and merged back", opts.jobs)
	}
	yolo := ""
	if opts.yolo {
		yolo = "  |  YOLO"
	}
	w.Printf("Agents: %s  |  timeout: %s  |  mode: %s%s\n",
		strings.Join(agent.Labels(agents), ", "), humanize.Duration(opts.timeout), mode, yolo)
	if !opts.yolo && opts.fixLimits != prompt.DefaultFixLimits() {
		w.Printf("Fix limits: %s per review, %s per fix in one file\n",
			limitText(opts.fixLimits.Fixes, "issue", "issues"), limitText(opts.fixLimits.Lines, "line", "lines"))
	}
	limit := "unlimited"
	if opts.maxLoops > 0 {
		limit = fmt.Sprint(opts.maxLoops)
	}
	w.Printf("Loop limit: %s\n", limit)
	if opts.runtime > 0 {
		w.Printf("Runtime budget: %s\n", humanize.Duration(opts.runtime))
	}
	if opts.tokenBudget > 0 {
		w.Printf("Token budget: %s\n", humanize.Plural(opts.tokenBudget, "token", "tokens"))
	}
	if opts.usageLimit > 0 {
		w.Printf("Usage limit: %g%% of the provider's window\n", opts.usageLimit)
	}
	// Lanes merge and push each review themselves, and the agent's commit step
	// waits for the loop to drain; a landing branch has no commit step.
	if opts.jobsTarget != "" {
		w.Printf("Reviews land on: %s\n", opts.jobsTarget)
	}
	if opts.push && opts.jobs > 1 {
		w.Println("After each merged review: push")
	}
	if opts.commit && opts.jobsTarget == "" {
		action, when := "commit", "review"
		if opts.push {
			action = "commit+push"
		}
		if opts.jobs > 1 {
			when = "loop"
		}
		w.Printf("After each %s: %s step (agent writes the message, no AI attribution)\n", when, action)
	}
	if opts.mergeInto != "" {
		w.Printf("After each loop: merge into %s\n", opts.mergeInto)
	}
	return w.Err
}

// limitText names a limit whose zero means none.
func limitText(n int, one, many string) string {
	if n == 0 {
		return "unlimited " + many
	}
	return humanize.Plural(n, one, many)
}

var (
	errAborted     = errors.New("aborted")
	errAgentFailed = errors.New("agent failed")
)

// planReviews fills in every directory's scheduled reviews.
//
// The suggest step is one agent launch per directory, each with its own
// timeout, so they run together: several trees would otherwise mean one
// half-hour wait after another before the first review starts. Their output
// is collected and printed in directory order, and one confirmation covers
// the lot.
//
// now stamps the suggest step's log lines. It is a parameter rather than a
// wall-clock read inside the closure so a caller replaying a run drives the
// whole transcript from one handle; production passes the run's clock, the
// same one the runner measures against, because these lines are live progress
// and a frozen stamp would be a lie.
func planReviews(ctx context.Context, runs []*dirRun, opts *options, agents []agent.Spec,
	out io.Writer, pal report.Palette, now func() time.Time,
	after ...runner.TimerFn) error {
	// after is the run bus's timer, paired with now: the suggest launch
	// timeout fires on it, so a replay's timeout is simulated elapsed time,
	// not host speed. Variadic so existing test callers that pass only a
	// clock keep compiling and get a real timer, as before.
	var suggestAfter runner.TimerFn
	if len(after) > 0 {
		suggestAfter = after[0]
	}

	suggesting := opts.suggest
	pools := make([][]string, len(runs))
	// Expanded once per directory and kept. What the confirmation shows and
	// what the schedule ends up holding have to be filtered by the same set:
	// working it out twice is how they came to disagree, with the preview
	// naming reviews --exclude had already removed.
	excludes := make([]map[string]bool, len(runs))
	for i, d := range runs {
		excluded, err := excludedIn(d, opts)
		if err != nil {
			return err
		}
		excludes[i] = excluded
		if !suggesting {
			reviews, err := scheduleFor(d, opts, excluded)
			if err != nil {
				return err
			}
			d.reviews = reviews
			continue
		}
		pools[i] = filterExcluded(d.set.Names(), excluded)
		if len(pools[i]) == 0 {
			return fmt.Errorf("%s: no reviews remain after filtering", d.dir)
		}
	}
	if !suggesting {
		return nil
	}

	type suggestion struct {
		picked []prompt.Suggestion
		// named is the reviews the person put on the command line, already
		// filtered. It is what both the confirmation and the schedule are built
		// from, so the two cannot disagree.
		named []string
		spec  agent.Spec
		err   error
	}
	results := make([]suggestion, len(runs))
	// The sanitized directory tag is one string per directory, reused by
	// every suggest log line that directory's goroutine prints and by the
	// confirmation header below: sanitizing the base name per log line
	// recomputed a value that never changes for the run.
	tags := make([]string, len(runs))
	for i, d := range runs {
		if len(runs) > 1 {
			tags[i] = normalize.Sanitize(filepath.Base(d.dir))
		}
	}
	var logMu sync.Mutex
	logf := func(tag, format string, a ...any) {
		logMu.Lock()
		defer logMu.Unlock()
		where := ""
		if tag != "" {
			where = " [" + tag + "]"
		}
		// The directory tag and the message share one sanitize: both name the
		// reviewed tree or an agent that read it, and both go straight to a
		// terminal from here rather than through a reporter that would do it.
		fmt.Fprintf(out, "[%s]%s %s\n", humanize.Clock(now()), where,
			normalize.Sanitize(fmt.Sprintf(format, a...)))
	}

	var wg sync.WaitGroup
	for i, d := range runs {
		wg.Go(func() {
			picked, spec, err := runner.Suggest(ctx, runner.SuggestConfig{
				NoSandbox: opts.noSandbox, SandboxWrite: opts.sandboxWrite,
				// scanDir, not dir: a stacked run's suggestion signals come
				// from the fetched base snapshot, never the checkout under review.
				Dir: d.scanDir(), Set: d.set, Pool: pools[i], Agents: agents, Only: opts.suggestAgent,
				Bin: opts.bin, Timeout: opts.suggestTimeout, Seed: opts.seed,
				TokenBudget: opts.tokenBudget, RunTokens: opts.runTokens, Stream: opts.stream,
				// The same clock the log lines are stamped from, so a
				// caller with no run seed derives the shuffle from the
				// clock it is already printing.
				Now: now, After: suggestAfter,
				Log: func(f string, a ...any) { logf(tags[i], f, a...) },
			})
			results[i] = suggestion{picked: picked, spec: spec, err: err}
		})
	}
	wg.Wait()

	total := 0
	for i, d := range runs {
		r := results[i]
		if r.err != nil {
			if errors.Is(r.err, context.Canceled) {
				return r.err
			}
			// Reviews named on the command line are scheduled beside the
			// suggestion, so an empty suggestion alone cannot empty the
			// schedule: the named ones still run, and saying so beats
			// failing over an empty pick the operator never asked to rely on.
			if named, nerr := namedIn(d, opts, excludes[i]); errors.Is(r.err, runner.ErrNoSuggestion) && nerr == nil && len(named) > 0 {
				r.named = named
				results[i] = r
				continue
			}
			// "agent failed" is a claim about an agent, and the built-in
			// file-signal suggester is not one: it launched nothing and spent
			// nothing, so naming it as the failed party reports a launch that
			// never happened, and exit 1 for what is a tree the signal read
			// found nothing in. Only an agent step wraps errAgentFailed, which
			// main maps to exitFail; the file-signal step falls through to the
			// usage error every other empty schedule gets.
			if opts.suggestAgent != nil && opts.suggestAgent.Tool == evidence.AgentName {
				return fmt.Errorf("%s: %w", d.dir, r.err)
			}
			return fmt.Errorf("%w: %s: %w", errAgentFailed, d.dir, r.err)
		}
		where := ""
		if tags[i] != "" {
			where = " in " + tags[i]
		}
		fmt.Fprintf(out, "\n%s suggests %d of %d reviews%s:\n",
			r.spec.Label(), len(r.picked), len(pools[i]), where)
		names := make([]string, len(r.picked))
		for i, p := range r.picked {
			names[i] = p.Name
		}
		padded := paddedNames(names)
		for i, p := range r.picked {
			reason := p.Reason
			if reason == "" {
				reason = "(no reason given)"
			}
			if p.Weight > 1 {
				reason = fmt.Sprintf("(x%d) %s", p.Weight, reason)
			}
			fmt.Fprintf(out, "  %s %s\n", padded[i], pal.Dim(reason))
			addSummarySaturating(&total, max(1, p.Weight))
		}
		// The same exclusions the schedule below applies, and the error is
		// raised rather than swallowed: a bad --reviews is worth reporting
		// before consent is asked for, not after it is given.
		named, err := namedIn(d, opts, excludes[i])
		if err != nil {
			return err
		}
		r.named = named
		results[i] = r
		if len(r.named) > 0 {
			fmt.Fprintf(out, "  %s\n", pal.Dim(fmt.Sprintf(
				"and %s, named on the command line", weighted(r.named))))
			addSummarySaturating(&total, len(r.named))
		}
	}
	if !opts.list && !opts.dryRun {
		if !confirm(out, opts, total) {
			fmt.Fprintln(out, "Aborted.")
			return errAborted
		}
	}
	for i, d := range runs {
		var scheduled []string
		for _, p := range results[i].picked {
			for range max(1, p.Weight) {
				scheduled = append(scheduled, p.Name)
			}
		}
		// What the person named rides along with what the agent picked, and
		// manual repeats add to its suggested weight: naming one is how you
		// ask the scheduler for more of it.
		scheduled = append(scheduled, results[i].named...)
		if len(scheduled) == 0 {
			return fmt.Errorf("%s: the suggest step picked no reviews", d.dir)
		}
		d.reviews = scheduled
	}
	return nil
}

func filterExcluded(names []string, excluded map[string]bool) []string {
	out := make([]string, 0, len(names))
	for _, n := range names {
		if !excluded[n] {
			out = append(out, n)
		}
	}
	return out
}

// namedIn expands the reviews a person named on the command line, minus the
// exclusions. Empty when --reviews was not given: then the suggestion stands
// on its own.
func namedIn(d *dirRun, opts *options, excluded map[string]bool) ([]string, error) {
	if err := refuseEmptyReviews(opts); err != nil {
		return nil, err
	}
	if !opts.reviewsSet {
		return nil, nil
	}
	names, err := d.set.Expand(opts.reviews, "--reviews", false)
	if err != nil {
		return nil, err
	}
	return filterExcluded(names, excluded), nil
}

// refuseEmptyReviews reports the one --reviews value that is a flag asking for
// nothing. Parsing keeps an empty --reviews explicit on purpose so it cannot
// expand to every review, and the run is where it is caught: by then the flag
// is the only thing that can say so, and "no reviews remain after filtering"
// names a filter that never ran.
func refuseEmptyReviews(opts *options) error {
	if !opts.reviewsSet || strings.TrimSpace(opts.reviews) != "" {
		return nil
	}
	return errors.New("--reviews is empty: name at least one review or set, " +
		"or drop the flag to run every review")
}

// weighted names a schedule the way a person reads it: one entry per review,
// with the repeats that give it weight spelled out.
func weighted(names []string) string {
	counts := make(map[string]int, len(names))
	order := make([]string, 0, len(names))
	for _, n := range names {
		if counts[n] == 0 {
			order = append(order, n)
		}
		counts[n]++
	}
	// One pass over the joined text: most schedules name each review
	// once, so every part is the bare name and the parts slice fed to
	// Join was pure overhead. The weighted spelling is built only
	// where a repeat actually occurs.
	var b strings.Builder
	for i, n := range order {
		if i > 0 {
			b.WriteString(", ")
		}
		if counts[n] > 1 {
			fmt.Fprintf(&b, "%s (x%d)", n, counts[n])
			continue
		}
		b.WriteString(n)
	}
	return b.String()
}

// excludedIn expands --exclude against one directory's discovered set.
func excludedIn(d *dirRun, opts *options) (map[string]bool, error) {
	excluded := map[string]bool{}
	if opts.exclude == "" {
		return excluded, nil
	}
	names, err := d.set.Expand(opts.exclude, "--exclude", true)
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		excluded[n] = true
	}
	return excluded, nil
}

// scheduleFor turns --reviews (or its absence) into one directory's list.
func scheduleFor(d *dirRun, opts *options, excluded map[string]bool) ([]string, error) {
	if err := refuseEmptyReviews(opts); err != nil {
		return nil, err
	}
	var scheduled []string
	if opts.reviewsSet {
		names, err := d.set.Expand(opts.reviews, "--reviews", false)
		if err != nil {
			return nil, err
		}
		scheduled = names
	} else {
		scheduled = d.set.Names()
	}
	kept := filterExcluded(scheduled, excluded)
	if len(kept) == 0 {
		return nil, errors.New("no reviews remain after filtering")
	}
	return kept, nil
}

// stdin is the one buffered view of os.Stdin for the whole process. A second
// bufio.Reader over the same file reads ahead and drops what it buffered, so
// a later prompt in the run would answer from EOF. Piped answers hit this
// first: bufio takes every line the pipe holds in its first read.
//
// stdinMu serializes the two callers that share the reader (confirm and
// confirmCommit, both reached from the command line): bufio.Reader is not
// safe for concurrent use, and its read-ahead makes an unsynchronized pair
// of reads lose or garble an answer rather than merely race a counter.
var (
	stdin   = bufio.NewReader(os.Stdin)
	stdinMu sync.Mutex
)

// answeredYes reads one line from in and reports whether it accepts the
// prompt. defaultYes is what an empty answer means, and is set by the
// [Y/n] or [y/N] the prompt prints. The shared stdin reader is taken under
// stdinMu here, at the one read site, so no caller can forget it; a caller's
// own reader (a test's, stack_preflight's) is a different reader, never the
// shared one, so it needs no lock.
func answeredYes(in *bufio.Reader, defaultYes bool) (bool, bool) {
	if in == stdin {
		stdinMu.Lock()
		defer stdinMu.Unlock()
	}
	line, err := in.ReadString('\n')
	if err != nil && line == "" {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "":
		return defaultYes, true
	case "y", "yes":
		return true, true
	}
	return false, true
}

func confirm(out io.Writer, opts *options, n int) bool {
	if opts.yes || opts.yolo {
		fmt.Fprintln(out, "Proceeding without confirmation.")
		return true
	}
	// A real terminal check, not a character-device one: /dev/null is a
	// character device, and a run under cron would otherwise prompt, read
	// EOF, and abort.
	if !stdinIsTerminal() {
		fmt.Fprintln(out, "stdin is not a terminal: proceeding without confirmation.")
		return true
	}
	fmt.Fprintf(out, "\nRun these %d reviews? [Y/n] ", n)
	yes, ok := answeredYes(stdin, true)
	if !ok {
		fmt.Fprintln(out)
	}
	return yes
}

// splitIn resolves each --split name to the reviews it names here, the
// "-review" suffix optional as in --reviews; a set splits each of its
// reviews. A review two entries name keeps the larger count.
func splitIn(d *dirRun, opts *options) (map[string]int, error) {
	if len(opts.split) == 0 {
		return nil, nil
	}
	out := make(map[string]int, len(opts.split))
	for name, n := range opts.split {
		names, err := d.set.Expand(name, "--split", false)
		if err != nil {
			return nil, err
		}
		for _, r := range names {
			out[r] = max(out[r], n)
		}
	}
	return out, nil
}
