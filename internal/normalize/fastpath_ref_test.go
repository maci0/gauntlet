// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// TestClipFastPathMatchesGraphemeReference pins the printable-ASCII fast
// paths in clipRunes/cutWindow, stripControl, and Sanitize to the scalar
// walks they shortcut: Clip and Sanitize output is exact text, so a
// fast-path miss that cuts, keeps, or strips a byte the scalar
// segmentation/rebuild would not must fail here rather than only in a
// spot case. The Clip reference segments the repaired whole string and
// keeps whole clusters whose code-point count fits max; the stripControl
// reference is the rune-by-rune rebuild the fast path returns unchanged
// for printable ASCII; the Sanitize reference is the same rebuild with
// a tab collapsed to one space, its pinned contract.
func TestClipFastPathMatchesGraphemeReference(t *testing.T) {
	refClip := func(s string, max int) string {
		if max <= 0 {
			return ""
		}
		s = Repair(s)
		if utf8.RuneCountInString(s) <= max {
			return s
		}
		n := 0
		clusters := uniseg.NewGraphemes(s)
		for clusters.Next() {
			c := clusters.Str()
			if n+utf8.RuneCountInString(c) > max {
				break
			}
			n += utf8.RuneCountInString(c)
		}
		return s[:byteLenOfRunes(s, n)]
	}
	scalarStrip := func(s string) string {
		var b strings.Builder
		b.Grow(len(s))
		for _, r := range s {
			switch {
			case r == '\t':
				b.WriteString("    ")
			case isControl(r):
			default:
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	// Sanitize's scalar rebuild: stripControl's walk with a tab as one
	// space. Ranging repairs each invalid byte to U+FFFD, as Sanitize does.
	scalarSanitize := func(s string) string {
		var b strings.Builder
		b.Grow(len(s))
		for _, r := range s {
			switch {
			case r == '\t':
				b.WriteByte(' ')
			case isControl(r):
			default:
				b.WriteRune(r)
			}
		}
		return b.String()
	}
	inputs := []string{
		"",
		"a",
		"ab",
		"abc",
		"abcd",
		"abcdef",
		"hello world, this is a long plain ascii line",
		"tilde ~ and DEL \x7f control \x01 lines stay scalar until repaired here",
		"tab\tseparated\tvalues\tpast\tthe\tcap\tline",
		"héllo wörld, café résumé naïve façade",
		"abe\u0301xyz",
		"ab🇵🇱xyz",
		"ab👍🏽xyz",
		"ab👩\u200d💻xyz",
		"e\u0301\u0302x",
		"a\xffb\xffcdefghij",
		"\xff\xfe ok fine here",
		// Byte-long but rune-short: the cut must repair on the
		// not-more path, never return the raw invalid bytes whole.
		"é\xffé",
		"ééé",
		"éé\xff",
		"日本語テキストですこれは長い行です",
		strings.Repeat("x", 64),
		strings.Repeat("ab", 40),
		// Short batches and hostile bytes at the first/last position:
		// the fast path must not keep a tab, control, or invalid byte
		// the scalar rebuild would rewrite, wherever it sits.
		"\t",
		"\tx",
		"x\t",
		"\x01x",
		"x\x7f",
		"\xffx",
		"x\xff",
		"safe\u202ecodename\ttab",
	}
	for _, in := range inputs {
		for _, max := range []int{0, 1, 2, 3, 4, 5, 7, 8, 16, 63, 64, 100} {
			if got, want := Clip(in, max), refClip(in, max); got != want {
				t.Errorf("Clip(%q, %d) = %q, grapheme reference %q", in, max, got, want)
			}
			// Truncate off the same reference: a cut at max>1 carries
			// the mark, a fit (including a byte-long but rune-short
			// input) returns the repaired whole, and max<=1 is a no-op.
			wantTrunc := Repair(in)
			if max > 1 && utf8.RuneCountInString(Repair(in)) > max {
				wantTrunc = refClip(in, max) + "…"
			}
			if max > 1 && utf8.RuneCountInString(Repair(in)) <= max {
				wantTrunc = Repair(in)
			}
			if got := Truncate(in, max); got != wantTrunc {
				t.Errorf("Truncate(%q, %d) = %q, reference %q", in, max, got, wantTrunc)
			}
		}
	}
	for _, in := range inputs {
		if got, want := stripControl(in), scalarStrip(in); got != want {
			t.Errorf("stripControl(%q) = %q, scalar reference %q", in, got, want)
		}
		if got, want := Sanitize(in), scalarSanitize(in); got != want {
			t.Errorf("Sanitize(%q) = %q, scalar reference %q", in, got, want)
		}
	}
}

func byteLenOfRunes(s string, n int) int {
	if n <= 0 {
		return 0
	}
	c := 0
	for i := range s {
		if c == n {
			return i
		}
		c++
	}
	return len(s)
}
