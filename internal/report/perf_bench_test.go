// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import "testing"

var benchCellsSink int

func BenchmarkCellsNonASCII(b *testing.B) {
	s := "café-review décris le correctif 日本語のレビュー名ですこれは説明です"
	for range b.N {
		benchCellsSink = Cells(s)
	}
}

func BenchmarkTrimCellsNonASCII(b *testing.B) {
	s := "café-review décris le correctif 日本語のレビュー名ですこれは説明ですこれは長い説明です"
	b.ResetTimer()
	for range b.N {
		benchSink = TrimCells(s, 30)
	}
}

func BenchmarkWrapIndentNonASCII(b *testing.B) {
	s := "café-review, 日本語レビュー, emoji-review, plain-review, another-review"
	for range b.N {
		benchSink = WrapIndent(s, 40, 4)
	}
}
