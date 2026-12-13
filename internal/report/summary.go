// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// Totals is what every directory's stats add up to. Collecting it is
// separate from printing it: the block below reads one struct, so a new figure
// is one field here rather than another loop over results.
type Totals struct {
	counts      runner.Counts
	loops       int
	commitRuns  int
	commitFails int
	ins, del    int
	tokens      int
	// timedTokens is the share of tokens from results with positive
	// Elapsed, the same results agentTime sums. The tok/s rate divides
	// this by agentTime, never the run total: untimed tokens have no
	// seconds behind them, and counting them against timed seconds
	// alone inflates the rate past any regression the timed work made.
	// It mirrors Stats.TimedTokens and AgentSummary.TimedTokens.
	//
	// agentTime is not kept beside it from Stats.Totals: Stats folds an
	// empty-status publication result by its Elapsed but skips it
	// before any per-agent row, so a run-level rate over those figures
	// would divide timed tokens by seconds no review ran and print a
	// tok/s for a run of length zero. Both are summed from the
	// per-agent rows below, the only figures that share one unit.
	timedTokens int
	// reviewThinking and reviewTokens are the reasoning share over the
	// per-agent rows, the same set timedTokens sums. The run reasoning
	// note divides by this pair, never by Stats.Totals: Totals folds the
	// empty-status publication tokens and thinking in, so pairing that
	// count with that total printed a percentage over work no per-agent
	// row below it carries.
	reviewThinking int
	reviewTokens   int
	agentTime      time.Duration
	// timed is the count of timed results over the per-agent rows, the
	// same results agentTime sums. It is not taken from Stats.Totals:
	// Totals folds an empty-status publication result there, which no
	// per-agent row carries, so dividing agentTime by that count
	// paired seconds from one set of units with a count from another.
	timed int

	haveLines   bool
	pullRequest []runner.Result
	byAgent     []runner.AgentSummary
	failures    []runner.Result
	// dropped is how many results a directory's per-result detail no longer
	// holds, past the bound in runner.MaxDetailResults. Every count above is
	// exact regardless; only the row lists below are short by this much, and
	// a Summary that quietly printed a short list would read as the whole run.
	dropped int
}

// Dir is one directory's contribution to a run's totals. The composition root
// builds these from its own run state; the summary reads a shape, not the
// CLI's per-directory record, so it needs nothing from a run but what it
// prints. A nil Stats is a directory that contributed no result, and is
// counted as nothing rather than as a zero.
type Dir struct {
	Stats *runner.Stats
	Loops int
}

func collectTotals(dirs []Dir) Totals {
	var t Totals
	merged := map[string]runner.AgentSummary{}
	for _, d := range dirs {
		if d.Stats == nil {
			continue
		}
		t.counts.Add(d.Stats.Counts())
		i, dl, tok, _, _, hl := d.Stats.Totals()
		// Each directory's figures already saturate where they were folded
		// (see runner's bounded totals), so a plain sum here is the one
		// place a run-wide figure could still wrap: saturate likewise.
		// agentTime and the timed-token share are not taken from
		// Stats.Totals here: those fold an empty-status publication
		// result, which no per-agent row carries, so they are summed
		// below from the rows that share one unit.
		t.ins = addSaturating(t.ins, i)
		t.del = addSaturating(t.del, dl)
		t.tokens = addSaturating(t.tokens, tok)
		t.haveLines = t.haveLines || hl
		t.loops = addSaturating(t.loops, d.Loops)
		t.commitRuns = addSaturating(t.commitRuns, d.Stats.CommitRuns())
		t.commitFails = addSaturating(t.commitFails, d.Stats.CommitFails())
		t.dropped = addSaturating(t.dropped, d.Stats.DetailDropped())
		// One copy serves both row lists: Results() sorts and deep-copies
		// FileNotes, and Failures() would sort and copy the same rows a
		// second time. The failure predicate is Status.Failed, the one
		// Failures uses, so filtering the retained copy keeps its rows.
		for _, r := range d.Stats.Results() {
			if r.URL != "" {
				t.pullRequest = append(t.pullRequest, r)
			}
			if r.Status != "" && r.Elapsed > 0 {
				t.timed = addSaturating(t.timed, 1)
			}
			if r.Status.Failed() {
				t.failures = append(t.failures, r)
			}
		}
		for _, a := range d.Stats.ByAgent() {
			cur := merged[a.Label]
			cur.Label = a.Label
			cur.Counts.Add(a.Counts)
			cur.Tokens = addSaturating(cur.Tokens, a.Tokens)
			cur.Thinking = addSaturating(cur.Thinking, a.Thinking)
			cur.Elapsed = addSaturatingDuration(cur.Elapsed, a.Elapsed)
			cur.TimedTokens = addSaturating(cur.TimedTokens, a.TimedTokens)
			// HasTimed must survive the merge: a directory whose timed
			// results reported no tokens has TimedTokens 0 but did time
			// work, and dropping the flag lets TokensPerSec fall back to
			// the untimed total over the timed seconds.
			cur.HasTimed = cur.HasTimed || a.HasTimed
			// The run totals are the sum of the merged rows, not of
			// Stats.Totals: fold counts an empty-status publication
			// result's elapsed and tokens in Totals but skips it
			// before ByAgent, so summing Totals here printed a rate
			// (and an Agent time average) for work no review ran —
			// units the per-agent rows, summed over the same
			// directory set, never carry. Saturate like the merge.
			t.agentTime = addSaturatingDuration(t.agentTime, a.Elapsed)
			t.timedTokens = addSaturating(t.timedTokens, a.TimedTokens)
			t.reviewThinking = addSaturating(t.reviewThinking, a.Thinking)
			t.reviewTokens = addSaturating(t.reviewTokens, a.Tokens)
			merged[a.Label] = cur
		}
	}
	t.byAgent = make([]runner.AgentSummary, 0, len(merged))
	for _, a := range merged {
		t.byAgent = append(t.byAgent, a)
	}
	// A fixed order, not a map range: the same run must summarize the same way
	// every time, whichever order the directories finished in. The failure
	// list is sorted stably for the reason Stats.Failures is: a review that
	// failed in two loops is two rows, and the loops have to stay in run
	// order. Both keys are ordered by the same collation the lists they merged
	// were, so the totals are printed in the order the per-directory rows were.
	// The failure list also breaks a same-name tie on the branch it ran on,
	// as Stats.Failures does: two lanes weighted the same review twice
	// finish in scheduler order, so a name-only stable sort kept whichever
	// lane collected first and swapped their rows between replays. Where a
	// run records no branch the tie falls through to the stable order, which
	// is the order the rows were added in. The pull-request list needs the
	// same tie-break: it is printed in Results order (reviewNameComparator,
	// branch-aware), so re-sorting it branch-blind by name alone here would
	// let the stable sort keep the collection order, which for equal-name
	// rows arriving from different directories is directory order rather
	// than the runner's branch order. Both lists sort with one key.
	byName := fuzzy.Comparator()
	slices.SortFunc(t.byAgent, func(a, b runner.AgentSummary) int {
		return byName(a.Label, b.Label)
	})
	byReview := func(a, b runner.Result) int {
		if c := byName(a.Review, b.Review); c != 0 {
			return c
		}
		return strings.Compare(a.Branch, b.Branch)
	}
	// A single directory's filtered lists inherit Results' order (the same
	// key), so sorting them again only re-proves it: O(n log n) collation
	// comparisons per summary for rows already in final order. Merge only
	// when more than one directory contributed rows.
	if len(dirs) > 1 {
		slices.SortStableFunc(t.failures, byReview)
		slices.SortStableFunc(t.pullRequest, byReview)
	}
	return t
}

// addSaturating folds b into a, holding the sum at the largest int rather
// than letting it wrap into a negative a budget or a rate would read as
// headroom. A negative addend is not a count and changes nothing, the
// reading runner's bounded totals give a figure.
func addSaturating(a, b int) int {
	if b <= 0 {
		return a
	}
	// A negative accumulator (a Counts bucket merged from a handoff, say)
	// is no count either: return the addend, or a+b wraps past the
	// ceiling below and the saturated return hands back MaxInt for a
	// total no input held.
	if a <= 0 {
		return b
	}
	if a > int(^uint(0)>>1)-b {
		return int(^uint(0) >> 1)
	}
	return a + b
}

// failedCount sums the buckets the Failed line names, saturating like
// every other figure collectTotals merges. The line follows the run
// tally's partition: Passed, Failed, Merge conflicts, Unrecognized
// outcomes, with Skipped and Interrupted named on their own rows. A
// timeout is a failed review with its own word, not a second kind of
// failure beside exit and launch, so it folds into Failed; the exit
// code that makes the run nonzero already counts it there. What it
// excludes is what the neighboring rows name, so Failed + Passed +
// Merge conflicts + Unrecognized outcomes sums to the total run.
func failedCount(c runner.Counts) int {
	return addSaturating(addSaturating(0, c.Fail), c.Timeout)
}

// addSaturatingDuration is addSaturating for a summed wall time: agent
// elapsed figures are durations, and their total is bounded the same way.
func addSaturatingDuration(a, b time.Duration) time.Duration {
	if b <= 0 {
		return a
	}
	if a <= 0 {
		return b
	}
	if a > time.Duration(math.MaxInt64)-b {
		return time.Duration(math.MaxInt64)
	}
	return a + b
}

// tokPerSec formats a rate for the summary lines. Empty for no rate (zero,
// negative, NaN, infinite): callers print no rate then. A positive rate
// below one token per second must not round to "~0 tok/s" — %.0f printed
// 0 for 1 token over 3s — so sub-1 rates keep one decimal, and below
// 0.05 they print "<0.1", the dashboard's fmtRate rule. Rates at or over
// 1 keep integer form, as the summary always printed, except the
// 999.5-and-over band: %.0f there rounds to a unitless "1000" beside
// the dashboard's "1.0k" for the same figure, so that band keeps one
// decimal in k. The threshold is 999.5, not 1000, for the dashboard's
// reason: 999.5 is where %.0f first rounds up to 1000.
func tokPerSec(v float64) string {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return ""
	}
	switch {
	case v < 0.05:
		return "<0.1"
	case v < 1:
		return fmt.Sprintf("%.1f", v)
	case v < 999.5:
		return fmt.Sprintf("%.0f", v)
	default:
		return fmt.Sprintf("%.1fk", v/1000)
	}
}

// Summary prints the end-of-run statistics block. It returns the final
// write's error (nil for a strings.Builder destination in tests): a caller
// handing it stdout can fail the run on a broken pipe instead of exiting 0
// with the statistics, including the failed-review list, silently dropped.
// Existing callers that ignore the result keep the old behavior; the
// composition root checks it.
func Summary(out io.Writer, pal Palette, dirs []Dir, wall time.Duration) (err error) {
	t := collectTotals(dirs)
	// Every line below is one Fprintf; a run with many pull requests,
	// agents, or failures pays one Write call (and, on a terminal or
	// pipe, one syscall and formatting pass) per line. Buffer the block
	// and hand the caller one write: bytes are unchanged, and the
	// per-line formatting stays.
	var buf strings.Builder
	buf.Grow(1024)
	dst := out
	out = &buf
	defer func() { _, err = io.WriteString(dst, buf.String()) }()
	fmt.Fprintln(out)
	fmt.Fprintln(out, pal.Bold("=== Review loop stopped ==="))

	if len(dirs) > 1 {
		fmt.Fprintf(out, "%s %d\n", pal.Blue("Directories:"), len(dirs))
	}
	fmt.Fprintf(out, "%s %d\n", pal.Blue("Completed loops:"), t.loops)
	if len(t.pullRequest) > 0 {
		// One field per line: branch names and URLs are reference detail, and
		// cramming them onto one row makes none of the three readable.
		fmt.Fprintln(out, pal.Bold("Pull requests"))
		for _, pr := range t.pullRequest {
			fmt.Fprintf(out, "  %s\n", pr.Review)
			fmt.Fprintf(out, "    branch  %s\n", pr.Branch)
			fmt.Fprintf(out, "    base    %s\n", pr.Base)
			fmt.Fprintf(out, "    url     %s\n", pr.URL)
		}
	}
	fmt.Fprintf(out, "%s %d\n", pal.Blue("Total reviews run:"), t.counts.Total())
	fmt.Fprintf(out, "  Passed: %s\n", pal.Green(fmt.Sprint(t.counts.OK)))
	fmt.Fprintf(out, "  Failed: %s\n", pal.Red(fmt.Sprint(failedCount(t.counts))))
	for _, row := range []struct {
		label string
		n     int
	}{
		{"  Skipped", t.counts.Skipped},
		{"  Interrupted", t.counts.Interrupted},
		{"  Merge conflicts", t.counts.Conflict},
		{"  Unrecognized outcomes", t.counts.Other},
	} {
		if row.n > 0 {
			fmt.Fprintf(out, "%s: %d\n", row.label, row.n)
		}
	}
	if t.dropped > 0 {
		// The counts above are exact; only the row lists (pull requests,
		// failures) are short. Say so rather than let a truncated list read as
		// the whole run.
		fmt.Fprintf(out, "  %s\n", pal.Dim(fmt.Sprintf(
			"note: the per-review detail list holds the most recent %d results; %d earlier ones are counted above but not listed",
			runner.MaxDetailResults, t.dropped)))
	}
	fmt.Fprintf(out, "%s %s\n", pal.Blue("Total time (wall):"), humanize.Duration(wall))
	if t.timed > 0 && t.agentTime > 0 && t.dropped == 0 {
		// Agent time is summed wall time per review, not CPU time: under
		// --jobs lanes overlap, so the sum can exceed Total time and must
		// not be read as the run's duration. Label both as wall time, the
		// one measure that stays comparable only within its own column.
		// The guard is on the summed seconds, not the counts: both
		// figures below exclude empty-status publication results, so a
		// run whose timed seconds all sit on those has no count to
		// average and must print no Agent time line at all. A run past
		// the detail cap drops its oldest results: the count then
		// covers only the retained rows, while agentTime still sums
		// every row — so no average is printed there either.
		fmt.Fprintf(out, "%s %s across %d reviews (avg %s, summed wall)\n", pal.Blue("Agent time:"),
			humanize.Duration(t.agentTime), t.timed,
			humanize.Duration(t.agentTime/time.Duration(t.timed)))
	}
	if t.tokens > 0 {
		rate := ""
		if t.timedTokens > 0 && t.agentTime >= time.Second {
			if txt := tokPerSec(float64(t.timedTokens) / t.agentTime.Seconds()); txt != "" {
				rate = ", ~" + txt + " tok/s"
			}
		}
		note := ""
		if t.reviewThinking > 0 {
			// Only agents that disclose the split contribute here, so this is
			// a floor on reasoning, not a measurement of every agent. The
			// share divides the per-agent rows' thinking by those rows'
			// tokens, the same set the rate above sums: Stats.Totals also
			// folds empty-status publication figures in, and pairing them
			// here printed 950 reasoning (95%) over 100 real tokens.
			pct := humanize.Share(t.reviewThinking, t.reviewTokens)
			note = fmt.Sprintf(", %s reasoning (%d%%)", humanize.Count(t.reviewThinking), pct)
		}
		fmt.Fprintf(out, "%s %s reported%s%s\n", pal.Blue("Tokens:"),
			humanize.Count(t.tokens), rate, note)
	}
	if t.haveLines {
		fmt.Fprintf(out, "%s +%d -%d\n", pal.Blue("Lines changed:"), t.ins, t.del)
	}
	if t.commitRuns > 0 {
		note := ""
		if t.commitFails > 0 {
			note = fmt.Sprintf(", %d failed (changes may be uncommitted)", t.commitFails)
		}
		fmt.Fprintf(out, "%s %d%s\n", pal.Blue("Commit steps:"), t.commitRuns, note)
	}
	if len(t.byAgent) > 1 {
		fmt.Fprintln(out)
		fmt.Fprintln(out, pal.Bold("Per-agent stats"))
		for _, a := range t.byAgent {
			rate := ""
			if txt := tokPerSec(a.TokensPerSec()); txt != "" {
				rate = ", ~" + txt + " tok/s"
			}
			var counts strings.Builder
			for _, part := range []struct {
				key string
				n   int
			}{
				{"skipped", a.Counts.Skipped},
				{"interrupted", a.Counts.Interrupted},
				{"conflict", a.Counts.Conflict},
				{"other", a.Counts.Other},
			} {
				if part.n > 0 {
					counts.WriteString(fmt.Sprintf(" %s=%d", part.key, part.n))
				}
			}
			// The reasoning share rides the same disclosure rule as the run
			// total above: only agents that report a split contribute, so a
			// zero here means undisclosed rather than unthinking.
			reasoning := ""
			if a.Thinking > 0 {
				reasoning = fmt.Sprintf(", %s reasoning (%d%%)", humanize.Count(a.Thinking),
					humanize.Share(a.Thinking, a.Tokens))
			}
			fmt.Fprintf(out, "  %s ok=%d fail=%d timeout=%d%s%s%s\n",
				PadCells(a.Label, 20), a.Counts.OK, a.Counts.Fail, a.Counts.Timeout, counts.String(), rate, reasoning)
		}
	}
	if len(t.failures) > 0 {
		fmt.Fprintln(out)
		fmt.Fprintln(out, pal.Bold("Failed reviews"))
		for _, f := range t.failures {
			fmt.Fprintf(out, "  - %s (%s): %s\n", f.Review, f.Agent.Label(), FailureDetail(f))
		}
	}
	return nil
}

// FailureDetail is the one-line reason a review did not pass: what the agent
// said when it said something, and the outcome's own vocabulary when it did
// not. Every status that counts as a failure has a line here, so none prints
// as an empty parenthesis.
func FailureDetail(f runner.Result) string {
	switch f.Status {
	case runner.StatusTimeout:
		return "timeout"
	case runner.StatusConflict:
		return "merge conflict, kept on " + f.Branch
	case runner.StatusFail:
		if f.Detail != "" {
			return normalize.Sanitize(f.Detail)
		}
		if f.ExitCode >= 0 {
			return fmt.Sprintf("exit %d", f.ExitCode)
		}
		return "launch failed"
	}
	return string(f.Status)
}
