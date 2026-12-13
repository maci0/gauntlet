// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// FuzzTrimCells drives TrimCells and PadCells with arbitrary text and
// widths. Both run over strings a reviewed tree chose: a review name, a
// skill description, a directory base name. The listing's columns only line
// up if a cut lands between grapheme clusters, never rises past its width,
// and costs nothing when the text already fits; idempotence is what keeps
// a listing re-rendered at a narrower width from losing a second ellipsis.
func FuzzTrimCells(f *testing.F) {
	seeds := []string{
		"plain ascii summary",
		"café-review décris le correctif",
		"日本語のレビュー名ですこれは説明です",
		"emoji 👩‍💻👨‍👩‍👧‍👦 flags 🇺🇸🇩🇪 done",
		"combining é marks and zwj \u200d stuff",
		"tab\tand\nnewline\x1b[31mred\x07bell",
		"trailing spaces   ",
		"",
		"a",
		"…",
		strings.Repeat("語", 40),
		strings.Repeat("\xff\xfe invalid utf8 ", 4),
	}
	for _, s := range seeds {
		f.Add(s, 20)
		f.Add(s, 1)
		f.Add(s, 0)
		f.Add(s, -3)
	}
	f.Fuzz(func(t *testing.T, s string, width int) {
		// Widths past a plausible terminal are outside the contract the
		// listing establishes; reaching there must merely be safe.
		if width > 4096 {
			width = 4096
		}
		got := TrimCells(s, width)
		if !utf8.ValidString(got) && utf8.ValidString(s) {
			t.Fatalf("TrimCells(%q, %d) = %q, invalid UTF-8 from valid input", s, width, got)
		}
		if width <= 0 {
			if got != "" {
				t.Fatalf("TrimCells(%q, %d) = %q, want empty", s, width, got)
			}
			return
		}
		if Cells(got) > width {
			t.Fatalf("TrimCells(%q, %d) = %q, %d columns past width", s, width, got, Cells(got))
		}
		if Cells(s) <= width {
			if got != s {
				t.Fatalf("TrimCells(%q, %d) kept fitting text changed to %q", s, width, got)
			}
			return
		}
		if width == 1 {
			if got != "…" {
				t.Fatalf("TrimCells(%q, 1) = %q, want the ellipsis alone", s, got)
			}
			return
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("TrimCells(%q, %d) = %q, oversized text lost its ellipsis", s, width, got)
		}
		body := strings.TrimSuffix(got, "…")
		if !strings.HasPrefix(s, body) && !strings.HasPrefix(s, strings.TrimRight(body, " ")) {
			// Trailing spaces are trimmed before the ellipsis, so the
			// kept head may drop them; nothing else may be invented.
			t.Fatalf("TrimCells(%q, %d) = %q, head is not a prefix of the input", s, width, got)
		}
		if again := TrimCells(got, width); again != got {
			t.Fatalf("TrimCells(%q, %d) not idempotent: %q -> %q", s, width, got, again)
		}
	})
}

// FuzzPadCells pins the other half of the listing's column contract: padding
// only ever grows a cell to its column, never shrinks it, and a wider name
// is left whole rather than cut to fit a column someone else sized.
func FuzzPadCells(f *testing.F) {
	seeds := []string{
		"42", "日本語", "café", "too wide for the column", "", "👩‍💻",
		"trailing ", " leading",
	}
	for _, s := range seeds {
		f.Add(s, 8)
		f.Add(s, 0)
		f.Add(s, -2)
	}
	f.Fuzz(func(t *testing.T, s string, width int) {
		if width > 4096 {
			width = 4096
		}
		for _, tc := range []struct {
			name string
			pad  func(string, int) string
			want func(string, int) string
		}{
			{"PadCells", PadCells, func(s string, w int) string {
				return s + strings.Repeat(" ", w-Cells(s))
			}},
			{"PadCellsLeft", PadCellsLeft, func(s string, w int) string {
				return strings.Repeat(" ", w-Cells(s)) + s
			}},
		} {
			got := tc.pad(s, width)
			if width <= Cells(s) {
				if got != s {
					t.Fatalf("%s(%q, %d) = %q, want the cell left whole", tc.name, s, width, got)
				}
				continue
			}
			if Cells(got) != width {
				t.Fatalf("%s(%q, %d) = %q, %d columns, want %d", tc.name, s, width, got, Cells(got), width)
			}
			// Exact shape: PadCells appends trailing spaces and
			// PadCellsLeft prepends leading ones. A loose Trim/Contains
			// check passes when padding lands on both sides.
			if want := tc.want(s, width); got != want {
				t.Fatalf("%s(%q, %d) = %q, want %q", tc.name, s, width, got, want)
			}
		}
	})
}

func TestCellsMatchesUnisegStringWidth(t *testing.T) {
	cases := []string{
		"",
		"a",
		"plain printable ascii 0123456789 ~!@#$%^&*()",
		"e\u0301",
		"cafe\u0301-review",
		"a\u0300\u0301b\u0302",
		"1\ufe0f\u20e3",
		"#\ufe0f\u20e3abc",
		"café-review décris le correctif 日本語のレビュー名ですこれは説明です",
		"日本語",
		"a日b本c語d",
		"emoji 👩‍💻👨‍👩‍👧‍👦 flags 🇺🇸🇩🇪 done",
		"\u0600abc",
		"abc\u0600def",
		"tab\tand\nnewline\r\n\x1b[31mred\x07bell\x7fend\x00",
		"x\x00\u0301y",
		"\xff\xfe invalid utf8 a\xffb",
		"em—dash ellipsis… dot·mul× check✓cross✗ bullet• box│─┌┐└┘",
		"é\u0301日\u0301本\u200d語",
	}
	for _, s := range cases {
		if got, want := Cells(s), uniseg.StringWidth(s); got != want {
			t.Errorf("Cells(%q) = %d, want uniseg.StringWidth = %d", s, got, want)
		}
	}
}

// TestFastRuneWidthMatchesUniseg verifies exhaustively across all Unicode code
// points that every rune accepted by fastRuneWidth is a standalone prAny rune
// with the exact width uniseg assigns it and never joins adjacent clusters.
func TestFastRuneWidthMatchesUniseg(t *testing.T) {
	for r := rune(0); r <= utf8.MaxRune; r++ {
		if !utf8.ValidRune(r) {
			continue
		}
		w := fastRuneWidth(r)
		if w == 0 {
			continue
		}
		rs := string(r)
		// Standalone width and not prPrepend/prCR (must break before 'a').
		if c, rest, gw, _ := uniseg.FirstGraphemeClusterInString(rs+"a", -1); c != rs || rest != "a" || gw != w {
			t.Fatalf("U+%04X: fastRuneWidth=%d, uniseg(%q+\"a\")=(%q,%q,%d)", r, w, rs, c, rest, gw)
		}
		// Not prExtend/prZWJ/prSpacingMark (must break after 'a').
		if c, rest, _, _ := uniseg.FirstGraphemeClusterInString("a"+rs, -1); c != "a" || rest != rs {
			t.Fatalf("U+%04X: joined preceding 'a': (%q,%q)", r, c, rest)
		}
		// Not prRegionalIndicator/prL/prV/prT (must break between two copies).
		if c, rest, _, _ := uniseg.FirstGraphemeClusterInString(rs+rs, -1); c != rs || rest != rs {
			t.Fatalf("U+%04X: joined self: (%q,%q)", r, c, rest)
		}
		// Not prExtendedPictographic (ZWJ + emoji must not glue into one cluster,
		// and VS16 must not alter width).
		if c, rest, gw, _ := uniseg.FirstGraphemeClusterInString(rs+"\u200d\U0001f4bb", -1); c != rs+"\u200d" || rest != "\U0001f4bb" || gw != w {
			t.Fatalf("U+%04X: ZWJ sequence mismatch: (%q,%q,%d), want width %d", r, c, rest, gw, w)
		}
		if _, _, gw, _ := uniseg.FirstGraphemeClusterInString(rs+"\ufe0f", -1); gw != w {
			t.Fatalf("U+%04X: VS16 altered width to %d, want %d", r, gw, w)
		}
		// Not Hangul Jamo L/V/T/LV/LVT (must break after U+1100 Hangul Choseong).
		if c, _, _, _ := uniseg.FirstGraphemeClusterInString("\u1100"+rs, -1); c != "\u1100" {
			t.Fatalf("U+%04X: joined Hangul L: %q", r, c)
		}
	}
}
