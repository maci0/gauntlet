// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Stopping on a provider usage limit. A subscription's rolling window (the
// five-hour one, for Claude) is not something the runner can observe: the
// figure lives in the provider's API response headers, and none of the agent
// CLIs expose it to a headless launch. So the operator supplies the probe and
// the runner supplies the timing -- it asks between reviews, never mid-review.

package runner

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/runx"
)

// usageProbeTimeout caps one probe. Reading a percentage is a fast call (a
// cached file, one HTTP request); a probe that hangs must not hold up the
// review that is waiting on the answer, and failing open is the safe default.
const usageProbeTimeout = 10 * time.Second

// usageProbeWait is how long Wait may outlive the deadline kill before it
// gives up on an unreapable child, the same insurance runProc's drainGrace
// carries. Shorter than the probe timeout: the kill already went out.
const usageProbeWait = 5 * time.Second

// checkUsageLimit asks the configured probe how much of the provider's usage
// window is gone. At or above the limit it requests a graceful stop:
// running reviews finish, then configured commit, push, publication, and
// merge steps complete before exit. No new review starts.
// It uses the same mechanism as an operator's finish request rather than
// introducing a second kind of stop.
//
// Called before each attempt a run starts, including a retry relaunch and an
// agent-pool fallback, and never on the way out, so the cost is one
// short-lived process per started attempt: not per line of agent output, and
// not one wasted per lane when there is nothing left to stop.
func (r *Runner) checkUsageLimit(ctx context.Context) {
	if len(r.cfg.UsageCmd) == 0 || r.cfg.UsageLimit <= 0 ||
		math.IsNaN(r.cfg.UsageLimit) || math.IsInf(r.cfg.UsageLimit, 0) {
		return
	}
	// Already quitting: the answer cannot change the outcome, and a probe per
	// remaining loop would keep spawning processes on the way out.
	if r.finish.Load() || r.soft.Load() || ctx.Err() != nil {
		return
	}
	// One probe at a time: every lane asks before starting an attempt, so
	// without this a --jobs run spawns one probe process per lane, all
	// reading the same window. Serializing on this package-level lock
	// (the probe is bounded by usageProbeTimeout, so a waiter waits at
	// most that long) lets a lane that queued behind a tripping probe
	// re-check finish/soft below and spawn no second probe.
	usageProbeMu.Lock()
	defer usageProbeMu.Unlock()
	if r.finish.Load() || r.soft.Load() || ctx.Err() != nil {
		return
	}
	pct, err := probeUsage(ctx, r.cfg.UsageCmd)
	if err != nil {
		// Fail open, and say so once per run rather than once per review: a
		// broken probe must not quietly end a run early, and must not bury
		// the agents' own output either.
		if !r.usageProbeFailed.Swap(true) {
			r.log("Usage probe failed, ignoring the usage limit for this run: %v", err)
		}
		return
	}
	if pct < r.cfg.UsageLimit {
		return
	}
	if !r.finish.Swap(true) {
		r.wakeAgentPool()
		r.log("Usage at %.1f%% of the provider's window, at or past the %.1f%% limit: "+
			"finishing the review in flight and starting no more", pct, r.cfg.UsageLimit)
	}
}

// probeUsage runs the operator's command and reads a percentage off its
// stdout. The contract is one number, because that is the one thing every
// source of this figure can be reduced to with the tools already on the
// machine; a trailing percent sign is tolerated since that is how the number
// is usually printed.
//
// argv elements are passed to exec directly, so no shell parses the command
// and nothing in it is expanded. The reviewed repository is not the working
// directory: this is the operator's command, not the agent's, and it has no
// business being resolved against untrusted content.
func probeUsage(ctx context.Context, argv []string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, usageProbeTimeout)
	defer cancel()
	bin := argv[0]
	if p := runx.LookPath(bin); p != "" {
		bin = p
	}
	cmd := exec.CommandContext(ctx, bin, argv[1:]...)
	cmd.Dir = os.TempDir()
	cmd.Env = runx.EnvIn(cmd.Dir)
	cmd.Stdin = nil
	// Own process group and an explicit group kill, like every other
	// subprocess here: a probe that forks must not outlive its own timeout.
	limit := usageProbeLimit()
	out, errOut := runx.Bound(cmd, int(limit), usageProbeWait)
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	if err := runx.Outcome(ctx, cmd.Run()); err != nil {
		if detail := strings.TrimSpace(errOut.String()); detail != "" {
			return 0, fmt.Errorf("%w: %s", err, runx.FirstLine(detail))
		}
		return 0, err
	}
	if out.Capped() || errOut.Capped() {
		return 0, fmt.Errorf("probe printed more than %d bytes", limit)
	}
	return parseUsagePercent(out.String())
}

// usageProbeMaxBytes is plenty for a percentage and a line or two of
// narration. Atomic so a test can shrink it while lanes probe
// concurrently without racing the read in probeUsage; production
// always sees 4 KiB.
var usageProbeMaxBytes atomic.Int64

// usageProbeMu serializes probeUsage across lanes; see checkUsageLimit.
var usageProbeMu sync.Mutex

func usageProbeLimit() int64 {
	if n := usageProbeMaxBytes.Load(); n > 0 {
		// probeUsage hands this to runx.Bound as an int, where Writer
		// reads a non-positive limit as unlimited: a value past MaxInt
		// would wrap negative on a 32-bit build and drop the cap the
		// probe exists to keep. Hold it at MaxInt, the largest cap the
		// int conversion still reads as positive.
		if n > int64(math.MaxInt) {
			return math.MaxInt
		}
		return n
	}
	return 4 << 10
}

// parseUsagePercent reads the probe's answer. Anything that is not a single
// number in range is an error rather than a guess: a probe whose output drifts
// (an added label, an error written to stdout, an empty reply from a failed
// lookup) must not be read as "plenty of headroom left" and let a run keep
// spending, nor as 100% and end it.
func parseUsagePercent(s string) (float64, error) {
	field := strings.TrimSpace(s)
	// A probe built from `jq` or `printf` may end up printing more than one
	// line; the figure is the last non-empty one, which is what a pipeline
	// that echoes progress first would produce.
	if i := strings.LastIndexByte(strings.TrimRight(field, "\n"), '\n'); i >= 0 {
		field = strings.TrimSpace(field[i+1:])
	}
	// The percent sign is written after a space in half the locales, and
	// fr_FR writes a narrow no-break space there, which TrimSpace (ASCII
	// spaces only) does not drop. Arabic locales write it as U+066A
	// ARABIC PERCENT SIGN instead, so both spellings come off.
	field = strings.TrimSpace(strings.TrimRightFunc(field, unicode.IsSpace))
	field = strings.TrimSpace(strings.TrimSuffix(field, "%"))
	field = strings.TrimSpace(strings.TrimSuffix(field, "٪"))
	if field == "" {
		return 0, errors.New("probe printed no percentage")
	}
	pct, err := parseLocaleFloat(field)
	if err != nil {
		return 0, fmt.Errorf("probe printed %q, want a percentage", runx.FirstLine(field))
	}
	// Before the range check, because a range check cannot catch these.
	// ParseFloat accepts "NaN" and the infinities as valid floats, and every
	// comparison against NaN is false: `pct < 0 || pct > 100` waves NaN
	// through, and so does the caller's `pct < limit`, so a probe printing
	// "NaN" would read as "at or past the limit" and end the run on its very
	// first check. None of the three is a measurement.
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0, fmt.Errorf("probe printed %q, want a percentage", runx.FirstLine(field))
	}
	if pct < 0 || pct > 100 {
		return 0, fmt.Errorf("probe printed %g, outside 0-100", pct)
	}
	return pct, nil
}

// parseLocaleFloat reads a number a probe wrote in its own locale. The probe is
// the operator's own command and runs with the ambient environment, so its
// answer carries the host's number formatting, not the C one: de_DE and fr_FR
// write the decimal point as a comma and group with a period or a no-break
// space ("85,5", "1.234,5", "1 234,5"), ar_EG writes Arabic-Indic digits with
// U+066B as the decimal separator ("٨٥٫٥"), and hi_IN writes Devanagari
// digits ("८५.५"). strconv.ParseFloat reads the C form only and refuses all
// of these, so on such a host every probe failed to parse, the limit was
// reported as ignored, and the run went on to spend the very window
// --usage-limit exists to stop.
//
// Only the separators and digit glyphs are rewritten, and only for a field
// that is a single decimal number in one of those forms: the digits either
// side of the decimal separator are read, and every other mark has to sit
// between three-digit groups. "1,2,3" and "1,23" are therefore left to
// ParseFloat and fail as they did before, so a probe's error message cannot
// become a figure, and a field already in the C form parses to the value it
// always did.
func parseLocaleFloat(field string) (float64, error) {
	body, sign, exponent, ok := localeNumberParts(field)
	if !ok {
		// Every plain decimal shape already passed localeNumberParts, so
		// what lands here holds a letter ParseFloat would otherwise read
		// as a Go literal form a probe never prints as a percentage: hex
		// floats ("0x1p-1" is 0.5) and digit-grouping underscores ("1_0"
		// is 10). NaN and the infinities land here too, and the caller
		// rejects them by name either way; a syntax error is the same
		// refusal, without handing ParseFloat the field at all.
		return 0, strconv.ErrSyntax
	}
	body = asciiDigits(body)
	// Whichever of the marks comes last among '.', ',', and the Arabic
	// decimal separator is the decimal one: "1.234,5" is one and a bit,
	// "1,234.5" is a thousand and a bit. A grouping space is never the
	// decimal separator in any locale that writes one, so a lone space
	// stays grouping-only and "85 5" is rejected rather than read as
	// 85.5 with the fraction length the space happened to leave behind;
	// with a real decimal mark present the grouped whole part is still
	// validated, so "1 234,5" reads as 1234.5 and the range check refuses
	// it. With only one decimal mark present it is the separator in every
	// locale that writes one, so "85,5" and "85.5" both read as
	// eighty-five and a half. The caller's range check bounds the rest:
	// "1.500" read as 1.5 rather than 1500 is not a figure a run can act
	// on, and a 1500% window is not one either.
	whole, frac, mark := splitDecimal(body)
	if !mark {
		// No decimal separator: every mark in the whole part has to be a
		// grouping one, so "1 234" is a number and "1 23" is not.
		if !grouped(whole) {
			return strconv.ParseFloat(field, 64)
		}
		return strconv.ParseFloat(sign+stripGrouping(whole)+exponent, 64)
	}
	// A grouping mark inside the fraction is a thousands separator in no
	// locale: the digits after the decimal point are written as they are.
	// A decimal mark inside the fraction is likewise not a separator a
	// second time over ("1,2,3"), so any remaining mark of either kind
	// refuses the field through ParseFloat rather than reading a fraction
	// the last mark happened to leave behind.
	if strings.ContainsFunc(frac, isGroupMark) || !grouped(whole) {
		return strconv.ParseFloat(field, 64)
	}
	return strconv.ParseFloat(sign+stripGrouping(whole)+"."+stripGrouping(frac)+exponent, 64)
}

// splitDecimal cuts body at the last decimal mark a locale writes in it
// ('.', ',', U+066B), and reports whether there was one. Grouping spaces
// (plain, no-break, narrow, thin) never cut here: they separate digit
// groups in the whole part only. Each side is validated by the caller.
func splitDecimal(body string) (whole, frac string, found bool) {
	// A decimal mark is several bytes for U+066B, so the marks are walked
	// as runes rather than as bytes.
	last, size := -1, 0
	for i, r := range body {
		if isDecimalMark(r) {
			last, size = i, utf8.RuneLen(r)
		}
	}
	if last < 0 {
		return body, "", false
	}
	return body[:last], body[last+size:], true
}

// isDecimalMark reports whether r is a mark a locale writes between the
// whole and fraction parts: '.', ',', or U+066B. Grouping spaces are not:
// no locale writes "85 5" for eighty-five and a half.
func isDecimalMark(r rune) bool {
	return r == '.' || r == ',' || r == 0x066b
}

// grouped reports whether every mark in s sits between three-digit groups,
// which is how a locale writes them: "1,234,567" and "1 234 567" are numbers,
// "1,23" is text that happens to contain a comma. The group before the first
// mark is one to three digits and every group after a mark is exactly three,
// so a mark at the edges of s ("001,.5", ",001.5") and a long group
// ("1,2345,6" read whole-part-first, "1234,567.8") refuse the field rather
// than grouping digits a locale never groups that way: "0,0000,5" read as
// 0.5% before this check looked past the first three digits after a mark.
// Digits may be in any locale's Nd set here in principle; parseLocaleFloat
// rewrites body to ASCII first (see asciiDigits), so the check itself stays
// byte-simple: a group's byte length is its digit count.
func grouped(s string) bool {
	first := true
	for {
		i := strings.IndexFunc(s, isGroupMark)
		if i < 0 {
			// No mark left: the trailing group after a mark is exactly
			// three digits, and a markless s is a plain digit run of any
			// length ("00085" whole part included).
			return first || len(s) == 3
		}
		if first {
			if i < 1 || i > 3 {
				return false
			}
			first = false
		} else if i != 3 {
			return false
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		s = s[i+w:]
	}
}

// asciiDigits rewrites every non-ASCII Unicode Nd digit in body to its
// ASCII value, so "٨٥" (Arabic-Indic), "۸۵" (Extended Arabic-Indic,
// used by fa), and "८५" (Devanagari) all read as "85" for ParseFloat.
// ASCII digits pass through as the same bytes, so the C form is untouched.
// localeNumberParts has already admitted only Nd runes and group marks,
// so what reaches here is a digit or a separator; anything else is left
// standing for ParseFloat to refuse.
func asciiDigits(body string) string {
	// Pure ASCII is already rewritten; a copy would be thrown away by the
	// ParseFloat in the no-mark branch anyway.
	ascii := true
	for i := 0; i < len(body); i++ {
		if body[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return body
	}
	var b strings.Builder
	b.Grow(len(body))
	for _, r := range body {
		if unicode.IsDigit(r) && r >= 0x80 {
			b.WriteByte(byte('0' + digitOffset(r)))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// digitOffset is r's offset from its block's zero. Unicode Nd digits come
// in runs of ten in codepoint order (Arabic-Indic U+0660-U+0669, Extended
// Arabic-Indic U+06F0-U+06F9, Devanagari U+0966-U+096F, fullwidth
// U+FF10-U+FF19), so walking down while the rune below is still Nd lands on
// the zero. Walking down alone is not enough where two runs sit back to
// back (mathematical digits follow another decimal block): the walk then
// overshoots into the earlier run and reports offsets past 9, and
// asciiDigits would write ':' or ';' for a digit. Take the offset modulo
// the ten-run, so a digit in the second run reads by its value within
// its own run.
func digitOffset(r rune) int {
	zero := r
	for unicode.IsDigit(zero - 1) {
		zero--
	}
	return int(r-zero) % 10
}

// localeNumberParts splits a signed decimal number whose digits may be grouped
// with ".", "," or a no-break space into its sign, digit body, and exponent.
// false means field is not such a number and the caller must not touch it.
//
// The exponent comes off first: "1,5E3" is 1.5e3, and the comma there is the
// decimal separator rather than a grouping mark, so the caller has to be
// looking at the mantissa alone when it decides which mark that is.
func localeNumberParts(field string) (body, sign, exponent string, ok bool) {
	if field == "" {
		return "", "", "", false
	}
	switch field[0] {
	case '+', '-':
		sign, field = field[:1], field[1:]
	}
	if i := strings.LastIndexAny(field, "eE"); i >= 0 {
		field, exponent = field[:i], field[i:]
	}
	if field == "" {
		return "", "", "", false
	}
	for _, r := range field {
		if !unicode.IsDigit(r) && !isGroupMark(r) {
			return "", "", "", false
		}
	}
	return field, sign, exponent, true
}

// stripGrouping drops the thousands separators a locale writes and keeps the
// digits, so what is left is the form ParseFloat reads.
func stripGrouping(s string) string {
	return strings.Map(func(r rune) rune {
		if isGroupMark(r) {
			return -1
		}
		return r
	}, s)
}

// isGroupMark reports whether r is a mark a locale puts between digit groups
// or between the whole and the fraction: ".", ",", and the no-break space fr
// and ru group with, the narrow no-break space that separates "85" from "%" in
// "85 %", the thin space a few locales use, and U+066B ARABIC DECIMAL
// SEPARATOR ("٨٥٫٥") with U+066C ARABIC THOUSANDS SEPARATOR beside it.
func isGroupMark(r rune) bool {
	return r == '.' || r == ',' || r == ' ' || r == 0x00a0 || r == 0x202f || r == 0x2009 || r == 0x066b || r == 0x066c
}
