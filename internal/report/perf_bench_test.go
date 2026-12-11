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
// instead of failing the bench.

func BenchmarkCellsNonASCII(b *testing.B) {
	s := "café-review décris le correctif 日本語のレビュー名ですこれは説明です"
	// Double-width CJK glyphs make the column count exceed the rune
	// count; a byte or rune count would not. Exact widths are pinned by
	// the fuzz seeds in cells_test.go, so only the class is probed here.
	if got := Cells(s); got <= len([]rune(s)) || got >= len(s) {
		b.Fatalf("Cells(%q) = %d, want between its %d runes and %d bytes (double-width glyphs widen, multi-byte glyphs narrow)", s, got, len([]rune(s)), len(s))
	}
	b.ReportAllocs()
	for range b.N {
		benchCellsSink = Cells(s)
	}
}

func BenchmarkTrimCellsNonASCII(b *testing.B) {
	s := "café-review décris le correctif 日本語のレビュー名ですこれは説明ですこれは長い説明です"
	if got := TrimCells(s, 30); got == s || !strings.HasSuffix(got, "…") || Cells(got) > 30 {
		b.Fatalf("TrimCells(%q, 30) = %q, want an ellipsized cut within 30 columns, shorter than the input", s, got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		benchSink = TrimCells(s, 30)
	}
}

func BenchmarkWrapIndentNonASCII(b *testing.B) {
	s := "café-review, 日本語レビュー, emoji-review, plain-review, another-review"
	if got := WrapIndent(s, 40, 4); got == s || !strings.Contains(got, "\n    ") {
		b.Fatalf("WrapIndent(%q, 40, 4) = %q, want a wrapped list under a hanging indent", s, got)
	}
	b.ReportAllocs()
	for range b.N {
		benchSink = WrapIndent(s, 40, 4)
	}
}
