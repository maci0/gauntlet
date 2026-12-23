// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

// The non-looping modes: printing a prompt, planning a loop, and turning flags
// (or an agent's triage) into the list of reviews to schedule.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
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
	// Probed as a run would, since the prompt names the tools this machine
	// has.
	//
	// Document strips what a hostile *-review.md could plant to drive the
	// terminal (OSC 52, cursor addressing) and keeps line breaks. A run
	// sends the text without that pass.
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

// paddedNames right-pads each name to one column past the widest.
func paddedNames(names []string) []string {
	col := report.ReviewNameColumn(names)
	padded := make([]string, len(names))
	for i, n := range names {
		padded[i] = report.PadCells(n, col)
	}
	return padded
}

// dryRun prints the planned schedule. It starts no review, but --suggest has
// already run by now, and may have cost tokens.
func dryRun(out io.Writer, pal report.Palette, runs []*dirRun, agents []agent.Spec, opts *options) error {
	var w bytes.Buffer
	for _, d := range runs {
		if len(runs) > 1 {
			fmt.Fprintf(&w, "\n%s\n", pal.Bold(normalize.Sanitize(d.dir)))
		}
		names := slices.Clone(d.reviews)
		capped := opts.maxReviews > 0 && opts.maxReviews < len(d.reviews)
		// Outside stack mode the capped pass is a seeded draw, so the list
		// below is the pool it draws from.
		heading := ": planned schedule for one loop"
		if capped && !opts.stackedPRs {
			heading = ": full schedule (one loop draws a capped subset)"
		}
		fmt.Fprintln(&w, pal.Bold("Dry run")+pal.Dim(heading))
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
			// The copies are the plan: a part with no files is skipped at
			// run time.
			if ncopies := d.split[n]; ncopies > 1 {
				suffix = fmt.Sprintf(" (%d copies, split)", ncopies)
			}
			fmt.Fprintf(&w, "  %s%s%s\n", padded[i], origin, suffix)
		}
		fmt.Fprintln(&w)
		repeats := len(d.reviews) - len(uniq(d.reviews))
		extra := ""
		if repeats > 0 {
			extra = fmt.Sprintf(" (%d extra from repeats)", repeats)
		}
		if capped {
			fmt.Fprintf(&w, "Reviews per loop: %d of %d%s, capped by --max-reviews\n",
				opts.maxReviews, len(d.reviews), extra)
		} else {
			fmt.Fprintf(&w, "Reviews per loop: %d%s\n", len(d.reviews), extra)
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
	fmt.Fprintf(&w, "Agents: %s  |  timeout: %s  |  mode: %s%s\n",
		strings.Join(agent.Labels(agents), ", "), humanize.Duration(opts.timeout), mode, yolo)
	if !opts.yolo && opts.fixLimits != prompt.DefaultFixLimits() {
		fmt.Fprintf(&w, "Fix limits: %s per review, %s per fix in one file\n",
			limitText(opts.fixLimits.Fixes, "issue", "issues"), limitText(opts.fixLimits.Lines, "line", "lines"))
	}
	limit := "unlimited"
	if opts.maxLoops > 0 {
		limit = fmt.Sprint(opts.maxLoops)
	}
	fmt.Fprintf(&w, "Loop limit: %s\n", limit)
	if opts.runtime > 0 {
		fmt.Fprintf(&w, "Runtime budget: %s\n", humanize.Duration(opts.runtime))
	}
	if opts.tokenBudget > 0 {
		fmt.Fprintf(&w, "Token budget: %s\n", humanize.Plural(opts.tokenBudget, "token", "tokens"))
	}
	if opts.usageLimit > 0 {
		fmt.Fprintf(&w, "Usage limit: %g%% of the provider's window\n", opts.usageLimit)
	}
	// Lanes merge and push each review themselves, and the agent's commit step
	// waits for the loop to drain; a landing branch has no commit step.
	if opts.jobsTarget != "" {
		fmt.Fprintf(&w, "Reviews land on: %s\n", opts.jobsTarget)
	}
	if opts.push && opts.jobs > 1 {
		fmt.Fprintln(&w, "After each merged review: push")
	}
	if opts.commit && opts.jobsTarget == "" {
		action, when := "commit", "review"
		if opts.push {
			action = "commit+push"
		}
		if opts.jobs > 1 {
			when = "loop"
		}
		fmt.Fprintf(&w, "After each %s: %s step (agent writes the message, no AI attribution)\n", when, action)
	}
	if opts.mergeInto != "" {
		fmt.Fprintf(&w, "After each loop: merge into %s\n", opts.mergeInto)
	}
	_, err := out.Write(w.Bytes())
	return err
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
// The suggest steps, one agent launch per directory, run together, so
// several trees do not wait for one timeout after another. Their output is
// printed in directory order, and one confirmation covers them all.
//
// now stamps their log lines: the run's clock, so a replay drives the whole
// transcript from one handle.
func planReviews(ctx context.Context, runs []*dirRun, opts *options, agents []agent.Spec,
	out io.Writer, pal report.Palette, now func() time.Time,
	after ...runner.TimerFn) error {
	// after is the timer paired with now, for the suggest launch's timeout.
	// Without one, a real timer.
	var suggestAfter runner.TimerFn
	if len(after) > 0 {
		suggestAfter = after[0]
	}

	suggesting := opts.suggest
	pools := make([][]string, len(runs))
	// Kept for the confirmation and the schedule: computed twice, the two
	// disagreed about what --exclude had removed.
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
		// named is the reviews from the command line, already filtered, for
		// the confirmation and the schedule alike.
		named []string
		spec  agent.Spec
		err   error
	}
	results := make([]suggestion, len(runs))
	tags := make([]string, len(runs))
	for i, d := range runs {
		if len(runs) > 1 {
			tags[i] = normalize.Sanitize(humanize.ShortestTail(d.dir, opts.resolvedDirs))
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
		// Tag and message come from the reviewed tree or an agent that read
		// it, and go straight to the terminal.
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
				// Without a seed, the shuffle derives from the clock the log
				// prints.
				Now: now, After: suggestAfter,
				Log: func(f string, a ...any) { logf(tags[i], f, a...) },
			})
			results[i] = suggestion{picked: picked, spec: spec, err: err}
		})
	}
	wg.Wait()

	total := 0
	for i, d := range runs {
		r := &results[i]
		// The exclusions are the ones the schedule below applies.
		var namedErr error
		r.named, namedErr = namedIn(d, opts, excludes[i])
		// An empty suggestion does not empty the schedule while named
		// reviews remain.
		namedOnly := errors.Is(r.err, runner.ErrNoSuggestion) && len(r.named) > 0
		if r.err != nil && !namedOnly {
			if errors.Is(r.err, context.Canceled) {
				return r.err
			}
			// The file-signal suggester is no agent: it launched nothing, so
			// its failure is the usage error of any empty schedule, not exit
			// 1 for a failed agent.
			if opts.suggestAgent != nil && opts.suggestAgent.Tool == evidence.AgentName {
				return fmt.Errorf("%s: %w", d.dir, r.err)
			}
			return fmt.Errorf("%w: %s: %w", errAgentFailed, d.dir, r.err)
		}
		where := ""
		if tags[i] != "" {
			where = " in " + tags[i]
		}
		beside := "and"
		if namedOnly {
			beside = "only"
			fmt.Fprintf(out, "\nNothing suggested%s: %s\n", where,
				normalize.Sanitize(strings.TrimPrefix(r.err.Error(), runner.ErrNoSuggestion.Error()+": ")))
		} else {
			fmt.Fprintf(out, "\n%s suggests %d of %d reviews%s:\n",
				r.spec.Label(), len(r.picked), len(pools[i]), where)
		}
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
			runner.AddSaturating(&total, max(1, p.Weight))
		}
		// A bad --reviews is reported before consent is asked for, not after it
		// is given.
		if namedErr != nil {
			return namedErr
		}
		if len(r.named) > 0 {
			fmt.Fprintf(out, "  %s\n", pal.Dim(fmt.Sprintf(
				"%s %s, named on the command line", beside, weighted(r.named))))
			runner.AddSaturating(&total, len(r.named))
		}
	}
	if !opts.list && !opts.dryRun {
		if !confirm(ctx, out, opts, total) {
			if err := ctx.Err(); err != nil {
				return err
			}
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
		// Naming a review that was also suggested adds to its weight.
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

// namedIn expands the reviews named on the command line, minus the
// exclusions; without --reviews, none.
//
// An explicit empty --reviews is refused here, naming the flag, so it cannot
// expand to every review.
func namedIn(d *dirRun, opts *options, excluded map[string]bool) ([]string, error) {
	if !opts.reviewsSet {
		return nil, nil
	}
	if strings.TrimSpace(opts.reviews) == "" {
		return nil, errors.New("--reviews is empty: name at least one review or set, " +
			"or drop the flag to run every review")
	}
	names, err := d.set.Expand(opts.reviews, "--reviews", false)
	if err != nil {
		return nil, err
	}
	return filterExcluded(names, excluded), nil
}

// weighted names a schedule the way a person reads it: one entry per review,
// with the repeats that give it weight spelled out.
func weighted(names []string) string {
	counts := make(map[string]int, len(names))
	for _, n := range names {
		counts[n]++
	}
	parts := uniq(names)
	for i, n := range parts {
		if counts[n] > 1 {
			parts[i] = fmt.Sprintf("%s (x%d)", n, counts[n])
		}
	}
	return strings.Join(parts, ", ")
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
	kept, err := namedIn(d, opts, excluded)
	if err != nil {
		return nil, err
	}
	if !opts.reviewsSet {
		kept = filterExcluded(d.set.Names(), excluded)
	}
	if len(kept) == 0 {
		return nil, errors.New("no reviews remain after filtering")
	}
	return kept, nil
}

// stdin is the one buffered view of os.Stdin: a second bufio.Reader would
// find what the first read ahead gone, as piped answers show at once.
// stdinMu serializes its readers, confirm and confirmCommit.
var (
	stdin   = bufio.NewReader(os.Stdin)
	stdinMu sync.Mutex
)

// ask prints question, whose [Y/n] or [y/N] says what an empty answer means,
// and reports whether the answer accepts it. JSON output is a record per line,
// so the question ends its line there: held back, it would show up only once
// it had been answered.
func ask(ctx context.Context, out io.Writer, in *bufio.Reader, opts *options, question string, defaultYes bool) bool {
	if opts.wantsJSON() {
		question += "\n"
	}
	fmt.Fprint(out, question)
	yes, ok := answeredYes(ctx, in, defaultYes)
	if !ok {
		fmt.Fprintln(out)
	}
	return yes
}

// answeredYes reads one line from in and reports whether it accepts the
// prompt; an empty one means defaultYes. Nothing read, or ctx ending first,
// is no answer. A terminal read outlives ctx, so its goroutine ends with the
// process. Only the shared reader needs stdinMu, taken here so that no
// caller can forget it.
func answeredYes(ctx context.Context, in *bufio.Reader, defaultYes bool) (yes, ok bool) {
	answer := make(chan string, 1)
	go func() {
		defer close(answer)
		if in == stdin {
			stdinMu.Lock()
			defer stdinMu.Unlock()
		}
		if line, err := in.ReadString('\n'); err == nil || line != "" {
			answer <- line
		}
	}()
	var line string
	select {
	case line, ok = <-answer:
	case <-ctx.Done():
	}
	if !ok {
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

func confirm(ctx context.Context, out io.Writer, opts *options, n int) bool {
	if opts.yes || opts.yolo {
		fmt.Fprintln(out, "Proceeding without confirmation.")
		return true
	}
	// /dev/null is a character device, so a run under cron would prompt,
	// read EOF, and abort if that were the test.
	if !stdinIsTerminal() {
		fmt.Fprintln(out, "stdin is not a terminal: proceeding without confirmation.")
		return true
	}
	return ask(ctx, out, stdin, opts, fmt.Sprintf("\nRun %s? [Y/n] ", humanize.Plural(n, "review", "reviews")), true)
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
