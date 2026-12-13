// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// benchHandle's pre-timer handles seed the memo once; the timed loop then
// times steady-state hits (one dir, or alternating dirs). It proves the
// seeded lines reached the writer, so a handle that stopped writing or
// memoizing the wrong key fails here instead of timing an empty path.
//
// The writer is a counting sink, not io.Discard: Discard's Write is a
// no-op the compiler can see through, so a handle that stopped
// formatting its line (an early return past the memo, a dropped
// concatenation) still paid the memo locks and timed near the same
// figure. A sink that sums the bytes it is handed keeps the formatting
// live: a handle that writes nothing fails the post-loop count, and one
// that writes the wrong prefix or text fails the seeded-output check
// above. The timed loop charges the sink's sum like the shipped
// MultiWriter charges its copies; the formatting under test is the
// string handle builds, which is what the sum forces it to keep.
type countingWriter struct{ n int }

func (w *countingWriter) Write(p []byte) (int, error) {
	w.n += len(p)
	return len(p), nil
}

// WriteString keeps io.WriteString on the string the shipped *os.File
// takes, instead of charging a []byte conversion the shipped path
// never pays.
func (w *countingWriter) WriteString(s string) (int, error) {
	w.n += len(s)
	return len(s), nil
}

func benchHandle(b *testing.B, alternate bool) {
	var out strings.Builder
	r := &Reporter{Out: &out, MultiDir: true}
	evA := runner.Event{Kind: runner.EvOutput, Dir: "/repo/a", Review: "sec-review", Text: "an ordinary agent output line", LineKind: normalize.Plain}
	evB := runner.Event{Kind: runner.EvOutput, Dir: "/repo/b", Review: "doc-review", Text: "another ordinary agent output line", LineKind: normalize.Plain}
	wantA := "[a] sec-review │ an ordinary agent output line\n"
	wantB := "[b] doc-review │ another ordinary agent output line\n"
	r.handle(evA)
	r.handle(evB)
	if got := out.String(); got != wantA+wantB {
		b.Fatalf("seeded handles wrote %q, want %q", got, wantA+wantB)
	}
	sink := &countingWriter{}
	r.Out = sink
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r.handle(evA)
		if alternate {
			r.handle(evB)
		}
	}
	b.StopTimer()
	per := len(wantA)
	if alternate {
		per += len(wantB)
	}
	if sink.n != b.N*per {
		b.Fatalf("timed handle wrote %d bytes over %d iterations, want %d per iteration: a line that stopped being formatted times as a speed-up", sink.n, b.N, per)
	}
}

func BenchmarkHandleOutputSingle(b *testing.B) { benchHandle(b, false) }

func BenchmarkHandleOutputAlternate(b *testing.B) { benchHandle(b, true) }

// BenchmarkHandleOutputCold times the memo build the hot classes never
// pay: each timed line carries a fresh dir/review key, so the last slot
// and both maps miss and the tag and prefix are built (Base, Sanitize,
// Pal.Dim) under the timer. Fresh keys are minted under StopTimer, one
// past memoMaxEntries ahead of the timed line so a build that parked
// its key — or evicted around it — cannot serve the next from a map
// hit: the minted key is absent from both bounded maps and the last
// slot by construction, and the byte count below proves every timed
// line was formatted, so a handle that stopped building (or served a
// stale prefix) fails here instead of timing the hot path as a
// speed-up. The probe pins one cold line's exact bytes before the
// timer, as the hot classes pin theirs.
func BenchmarkHandleOutputCold(b *testing.B) {
	const coldText = "an ordinary agent output line"
	coldLine := func(i int) (runner.Event, string) {
		dir := "/repo/cold" + string(rune('a'+i%26)) + string(rune('0'+(i/26)%10)) + string(rune('0'+(i/260)%10))
		review := "cold-review-" + string(rune('a'+i%26)) + string(rune('0'+(i/26)%10)) + string(rune('0'+(i/260)%10))
		want := "[" + dir[len("/repo/"):] + "] " + review + " │ " + coldText + "\n"
		return runner.Event{Kind: runner.EvOutput, Dir: dir, Review: review, Text: coldText, LineKind: normalize.Plain}, want
	}
	var out strings.Builder
	r := &Reporter{Out: &out, MultiDir: true}
	probeEv, probeWant := coldLine(0)
	r.handle(probeEv)
	if got := out.String(); got != probeWant {
		b.Fatalf("seeded cold handle wrote %q, want %q", got, probeWant)
	}
	sink := &countingWriter{}
	r.Out = sink
	b.ReportAllocs()
	b.ResetTimer()
	wantBytes := 0
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ev, want := coldLine(i + memoMaxEntries + 1)
		wantBytes += len(want)
		b.StartTimer()
		r.handle(ev)
	}
	b.StopTimer()
	if sink.n != wantBytes {
		b.Fatalf("timed cold handle wrote %d bytes over %d iterations, want %d: a line that stopped building its prefix times as a speed-up", sink.n, b.N, wantBytes)
	}
}

var benchSink string

func BenchmarkPaintPlainNoColor(b *testing.B) {
	r := &Reporter{}
	const text = "an ordinary agent output line"
	if got := r.paint(normalize.Plain, text); got != text {
		b.Fatalf("paint(Plain, %q) = %q, want the text unchanged with color off", text, got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = r.paint(normalize.Plain, text)
		// benchSink is package-level and overwritten each iteration,
		// so only the last call is kept live by the store itself; the
		// read here is what stops the compiler deleting the earlier
		// calls as dead stores (see BenchmarkParse in streamjson).
		// For the identity branch the read also proves no wrap crept
		// in: a paint that allocates and copies here still returns
		// text, so the equality alone would pass, but the per-call
		// cost is the regression this figure exists to catch, and
		// deleting the call would read as its removal.
		if benchSink != text {
			b.Fatalf("paint(Plain, %q) = %q in the timed loop, want the text unchanged", text, benchSink)
		}
	}
}

// BenchmarkPaintPaintedColorOn times the colored branch paint settles
// first: without it, a regression that painted every plain line (an
// allocation and a wrap per line) would read clean on the no-color
// identity above, which returns its input untouched.
func BenchmarkPaintPaintedColorOn(b *testing.B) {
	r := &Reporter{Pal: Palette{On: true}}
	const text = "an ordinary agent output line"
	const want = "\x1b[32m" + text + "\x1b[0m"
	if got := r.paint(normalize.DiffAdd, text); got != want {
		b.Fatalf("paint(DiffAdd, %q) colored = %q, want %q", text, got, want)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = r.paint(normalize.DiffAdd, text)
		if benchSink != want {
			b.Fatalf("paint(DiffAdd, %q) = %q in the timed loop, want %q", text, benchSink, want)
		}
	}
}

// BenchmarkPaintBranchesColorOn times the paint branches the figures
// above never reach: DiffDel, DiffMeta, Thinking, and Error colored.
// Each costs the same wrap the DiffAdd figure times, but costed here so
// a regression in one branch still fails its own figure instead of
// passing unseen behind DiffAdd's.
func BenchmarkPaintBranchesColorOn(b *testing.B) {
	r := &Reporter{Pal: Palette{On: true}}
	const text = "an ordinary agent output line"
	cases := []struct {
		kind normalize.Kind
		want string
	}{
		{normalize.DiffDel, "\x1b[31m" + text + "\x1b[0m"},
		{normalize.DiffMeta, "\x1b[1m" + text + "\x1b[0m"},
		{normalize.Thinking, "\x1b[2;3m" + text + "\x1b[0m"},
		{normalize.Error, "\x1b[31m!" + text + "\x1b[0m"},
	}
	for _, c := range cases {
		if got := r.paint(c.kind, text); got != c.want {
			b.Fatalf("paint branch probe = %q, want %q", got, c.want)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for _, c := range cases {
			benchSink = r.paint(c.kind, text)
			if benchSink != c.want {
				b.Fatalf("paint branch = %q in the timed loop, want %q", benchSink, c.want)
			}
		}
	}
}

// BenchmarkPaintErrorNoColor times the one branch color-off paint cannot
// skip: Error gains its "!" mark, so a regression there (a format or a
// second copy per error line) is invisible to the plain identity above.
func BenchmarkPaintErrorNoColor(b *testing.B) {
	r := &Reporter{}
	const text = "an ordinary agent output line"
	const want = "!" + text
	if got := r.paint(normalize.Error, text); got != want {
		b.Fatalf("paint(Error, %q) = %q, want %q", text, got, want)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = r.paint(normalize.Error, text)
		if benchSink != want {
			b.Fatalf("paint(Error, %q) = %q in the timed loop, want %q", text, benchSink, want)
		}
	}
}

// BenchmarkTimestamped times Logf's line builder on the input Logf
// actually passes it: a message carrying a control byte and a tab, so
// Sanitize's slow path (the rebuild) runs inside the timer. A clean
// printable message returns from Sanitize's fast prefix scan and times
// only that scan plus the clock format, so a regression in the rebuild
// (a second scan, a per-rune allocation) would pass unseen while the
// figure claims the stamping cost shipped log lines pay. The exact
// rewritten form is pinned here and per iteration, so a timed loop
// that stopped sanitizing falls below the probe: the probe value
// differs from the raw message by the stripped BEL and the tab folded
// to one space.
func BenchmarkTimestamped(b *testing.B) {
	r := &Reporter{}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const msg = "a log line\tthat needs\x07 stamping"
	const wantSuffix = "a log line that needs stamping\n"
	probe := r.timestamped(at, msg)
	if !strings.HasPrefix(probe, "[03:04:05") || !strings.HasSuffix(probe, wantSuffix) {
		b.Fatalf("timestamped probe = %q, want the clocked stamp around %q (tab folded, BEL stripped)", probe, wantSuffix)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = r.timestamped(at, msg)
		if !strings.HasSuffix(benchSink, wantSuffix) {
			b.Fatalf("timestamped = %q in the timed loop, want suffix %q: the sanitize slow path stopped running", benchSink, wantSuffix)
		}
	}
}
