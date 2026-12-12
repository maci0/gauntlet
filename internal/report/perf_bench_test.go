// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"strings"
	"testing"
)

var benchCellsSink int

// Each benchmark probes its result once before the timer: a function that
// stopped doing the measured work (Cells returning a length, TrimCells or
// WrapIndent returning its input) would otherwise be timed as a speed-up
// instead of failing the bench. The probe is not the guard on its own:
// benchSink/benchCellsSink are package-level and overwritten every
// iteration, so without a per-iteration read the compiler may keep one
// call and delete the rest as dead stores, timing a fraction of the
// unit as a speed-up (see BenchmarkParse in streamjson). Each loop
// therefore reads its sink back and checks the seeded result every
// iteration; the check is a plain compare charged to the loop.

func BenchmarkCellsNonASCII(b *testing.B) {
	s := "café-review décris le correctif 日本語のレビュー名ですこれは説明です"
	// Double-width CJK glyphs make the column count exceed the rune
	// count; a byte or rune count would not. Exact widths are pinned by
	// the fuzz seeds in cells_test.go, so only the class is probed here.
	want := Cells(s)
	if want <= len([]rune(s)) || want >= len(s) {
		b.Fatalf("Cells(%q) = %d, want between its %d runes and %d bytes (double-width glyphs widen, multi-byte glyphs narrow)", s, want, len([]rune(s)), len(s))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchCellsSink = Cells(s)
		if benchCellsSink != want {
			b.Fatalf("Cells(%q) = %d in the timed loop, want %d", s, benchCellsSink, want)
		}
	}
}

func BenchmarkTrimCellsNonASCII(b *testing.B) {
	s := "café-review décris le correctif 日本語のレビュー名ですこれは説明ですこれは長い説明です"
	// The golden cut pins where the walk stops: the class checks below
	// (suffix, width, shortened) also pass a walk that ellipsized after
	// its first few clusters, while the per-iteration compare against
	// this value passes for any stable wrong cut. Only the exact 30-column
	// cut fails that early return, so a truncated walk reads as a
	// failure here rather than as the speed-up it would otherwise be.
	const want = "café-review décris le correct…"
	if got := TrimCells(s, 30); got != want || got == s || !strings.HasSuffix(got, "…") || Cells(got) > 30 {
		b.Fatalf("TrimCells(%q, 30) = %q, want the golden cut %q (an ellipsized cut within 30 columns, shorter than the input)", s, got, want)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = TrimCells(s, 30)
		if benchSink != want {
			b.Fatalf("TrimCells(%q, 30) = %q in the timed loop, want %q", s, benchSink, want)
		}
	}
}

func BenchmarkWrapIndentNonASCII(b *testing.B) {
	s := "café-review, 日本語レビュー, emoji-review, plain-review, another-review"
	want := WrapIndent(s, 40, 4)
	if want == s || !strings.Contains(want, "\n    ") {
		b.Fatalf("WrapIndent(%q, 40, 4) = %q, want a wrapped list under a hanging indent", s, want)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = WrapIndent(s, 40, 4)
		if benchSink != want {
			b.Fatalf("WrapIndent(%q, 40, 4) = %q in the timed loop, want %q", s, benchSink, want)
		}
	}
}
