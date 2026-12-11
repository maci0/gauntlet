// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"io"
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
func benchHandle(b *testing.B, alternate bool) {
	var out strings.Builder
	r := &Reporter{Out: &out, MultiDir: true}
	evA := runner.Event{Kind: runner.EvOutput, Dir: "/repo/a", Review: "sec-review", Text: "an ordinary agent output line", LineKind: normalize.Plain}
	evB := runner.Event{Kind: runner.EvOutput, Dir: "/repo/b", Review: "doc-review", Text: "another ordinary agent output line", LineKind: normalize.Plain}
	r.handle(evA)
	r.handle(evB)
	if got := out.String(); !strings.Contains(got, "an ordinary agent output line") || !strings.Contains(got, "another ordinary agent output line") {
		b.Fatalf("seeded handles wrote %q, want both lines", got)
	}
	r.Out = io.Discard
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r.handle(evA)
		if alternate {
			r.handle(evB)
		}
	}
}

func BenchmarkHandleOutputSingle(b *testing.B) { benchHandle(b, false) }

func BenchmarkHandleOutputAlternate(b *testing.B) { benchHandle(b, true) }

var benchSink string

func BenchmarkPaintPlainNoColor(b *testing.B) {
	r := &Reporter{}
	const text = "an ordinary agent output line"
	if got := r.paint(normalize.Plain, text); got != text {
		b.Fatalf("paint(Plain, %q) = %q, want the text unchanged with color off", text, got)
	}
	b.ReportAllocs()
	for range b.N {
		benchSink = r.paint(normalize.Plain, text)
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
	for range b.N {
		benchSink = r.paint(normalize.DiffAdd, text)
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
	for range b.N {
		benchSink = r.paint(normalize.Error, text)
	}
}

func BenchmarkTimestamped(b *testing.B) {
	r := &Reporter{}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	const msg = "a log line that needs stamping"
	probe := r.timestamped(at, msg)
	if !strings.HasPrefix(probe, "[03:04:05") || !strings.HasSuffix(probe, msg+"\n") {
		b.Fatalf("timestamped probe = %q, want the clocked stamp around %q", probe, msg)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = r.timestamped(at, msg)
	}
}
