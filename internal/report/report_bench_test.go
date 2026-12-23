// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bytes"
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
// concatenation) still paid the memo lookup and timed near the same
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
	r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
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
// pay: each timed line carries a fresh dir/review key, minted under
// StopTimer and past prefixMemoMax ahead of the probe's, so the memo misses
// and the prefix is built (Base, Sanitize, Pal.Dim) under the timer. The byte
// count below proves every timed line was formatted, so a handle that stopped
// building (or served a stale prefix) fails here instead of timing the hot
// path as a speed-up. The probe pins one cold line's exact bytes before the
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
	r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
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
		ev, want := coldLine(i + prefixMemoMax + 1)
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

// paintCase is one output line and the bytes it is painted as.
type paintCase struct {
	kind normalize.Kind
	want []byte
}

const paintText = "an ordinary agent output line"

// benchPaint times painting each case into the reporter's reused line buffer.
// The bytes are compared on every pass, so a branch that stopped writing, or
// gained a wrap, fails here instead of timing as a change in speed.
func benchPaint(b *testing.B, color bool, cases ...paintCase) {
	r := &Reporter{Pal: Palette{On: color}}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for _, c := range cases {
			r.outBuf.Reset()
			r.writePainted(c.kind, paintText)
			if !bytes.Equal(r.outBuf.Bytes(), c.want) {
				b.Fatalf("painted line = %q, want %q", r.outBuf.String(), c.want)
			}
		}
	}
}

func BenchmarkPaintPlainNoColor(b *testing.B) {
	benchPaint(b, false, paintCase{normalize.Plain, []byte(paintText)})
}

// BenchmarkPaintPaintedColorOn times one colored line, which the no-color
// figure above never reaches.
func BenchmarkPaintPaintedColorOn(b *testing.B) {
	benchPaint(b, true, paintCase{normalize.DiffAdd, []byte("\x1b[32m" + paintText + "\x1b[0m")})
}

// BenchmarkPaintBranchesColorOn times the other colored kinds, one line each
// per iteration.
func BenchmarkPaintBranchesColorOn(b *testing.B) {
	benchPaint(b, true,
		paintCase{normalize.DiffDel, []byte("\x1b[31m" + paintText + "\x1b[0m")},
		paintCase{normalize.DiffMeta, []byte("\x1b[1m" + paintText + "\x1b[0m")},
		paintCase{normalize.Thinking, []byte("\x1b[2;3m" + paintText + "\x1b[0m")},
		paintCase{normalize.Error, []byte("\x1b[31m!" + paintText + "\x1b[0m")})
}

// BenchmarkPaintErrorNoColor times the one kind that changes with color off:
// an error gains its "!".
func BenchmarkPaintErrorNoColor(b *testing.B) {
	benchPaint(b, false, paintCase{normalize.Error, []byte("!" + paintText)})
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
