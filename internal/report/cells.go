// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"strings"

	"github.com/rivo/uniseg"
)

// Cells is how many terminal columns s occupies.
//
// Neither bytes nor runes answer that. A CJK glyph is two columns wide and a
// combining mark is none, so a column budget counted either way lets a review
// name from the reviewed tree push everything after it out of line. The
// dashboard already measures this way; these listings are the same text on
// the same terminal, and were the last place still counting something else.
func Cells(s string) int {
	// Printable ASCII is one column per byte under uniseg's table, so it
	// skips the grapheme walk; a control byte (width 0 there) or any
	// non-ASCII byte falls back to the full measurement.
	if allPrintableASCII(s) {
		return len(s)
	}
	return uniseg.StringWidth(s)
}

// PadCells right-pads s to w terminal columns. fmt's %-*s pads to a rune
// count, which is the same number only for text that happens to be narrow.
func PadCells(s string, w int) string {
	// Compare before subtracting: w-Cells(s) wraps positive for a w near
	// MinInt and a non-empty s, and strings.Repeat would then panic.
	if n := Cells(s); w > n {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// PadCellsLeft left-pads s to w terminal columns, the %*s side. fmt's
// right-aligning verb has the same rune-count limit PadCells exists to avoid.
func PadCellsLeft(s string, w int) string {
	if n := Cells(s); w > n {
		return strings.Repeat(" ", w-n) + s
	}
	return s
}

// ReviewNameColumn is the width the per-review listings give a review name,
// one column wider than the widest of them. Measured in Cells for the reason
// Cells exists: every one of these names can come from a reviewed repository
// and be written in any script, and a column budget counted in bytes or runes
// is short by exactly the double-width glyphs in the longest name, which puts
// the whole rest of the line one column-group left of the header.
func ReviewNameColumn(names []string) int {
	w := 0
	for _, n := range names {
		w = max(w, Cells(n))
	}
	// Saturate: Cells is bounded by len(s), so w+1 cannot wrap for a
	// real string; the ceiling keeps a hand-built maximum from wrapping
	// to a negative column.
	if w == int(^uint(0)>>1) {
		return w
	}
	return w + 1
}

// TrimCells cuts s to at most w terminal columns, ellipsis included, between
// grapheme clusters so a cut never lands inside one.
func TrimCells(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if w == 1 {
		if Cells(s) <= 1 {
			return s
		}
		return "…"
	}
	// Text within w columns is whole. Length is the cheapest exact
	// measure here: Cells(s) is at most len(s), so len(s) <= w proves
	// the fit without the byte scan or a grapheme walk. Only longer
	// text takes the measurement below.
	if len(s) <= w {
		// Still must not exceed w in columns: Cells(s) <= len(s)
		// can be strict (multi-byte), but never greater, so a
		// byte-length fit is a column fit. Return s unchanged.
		return s
	}
	// Printable ASCII is one column per byte (see Cells), so the cut is a
	// byte slice: the grapheme walk below would segment every byte only
	// to keep w-1 of them. Only the first w+1 bytes decide it: printable
	// there already puts w+1 columns on the walk, past w, with the cut
	// at w-1, whatever follows. A non-printable byte inside them falls
	// through to the walk, which can still keep the text whole (a
	// zero-width tail past w columns of bytes).
	printablePrefix := true
	for i := 0; i < w+1 && i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			printablePrefix = false
			break
		}
	}
	if printablePrefix {
		return strings.TrimRight(s[:w-1], " ") + "…"
	}
	// One pass settles both questions: walk clusters accumulating width
	// until the cut; reaching the end within w means the text fits whole.
	// Measuring first (Cells) then walking again doubled the segmentation
	// cost on every long non-ASCII line.
	// cut is where the text ends if it needs the ellipsis: the last cluster
	// boundary within w-1 columns. Text of exactly w columns stays whole.
	used, cut := 0, -1
	rest := s
	for len(rest) > 0 {
		_, tail, cw, _ := uniseg.FirstGraphemeClusterInString(rest, -1)
		if cut < 0 && used+cw > w-1 {
			cut = len(s) - len(rest)
		}
		used += cw
		if used > w {
			return strings.TrimRight(s[:cut], " ") + "…"
		}
		rest = tail
	}
	return s
}

// allPrintableASCII reports whether every byte of s is printable ASCII
// (0x20 through 0x7e), the class Cells measures without the grapheme walk
// and in which each byte is its own cluster of width one.
func allPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c >= 0x7f {
			return false
		}
	}
	return true
}

// WrapIndent wraps a comma-separated list under a hanging indent. Columns
// count terminal Cells, the same measurement Cells gives every other column
// here, so a name from the reviewed tree that is not narrow does not push the
// rest of its line out of place.
func WrapIndent(s string, width, indent int) string {
	// indent is untrusted width arithmetic: a negative indent makes
	// width-indent exceed width (and a sufficiently negative one wraps the
	// subtraction itself), so the room test must refuse it before it
	// subtracts, or a caller passing a derived indent wraps text it meant
	// to leave whole. The width side wraps too (MinInt minus a positive
	// indent goes positive), so width is refused below the floor first
	// and the remaining subtraction stays in range.
	if indent < 0 || width < 20 || indent > width-20 {
		return s
	}
	// The hanging indent is built on the first wrap, not per wrapped
	// line and not when nothing wraps.
	const nlSpaces = "\n                                " // '\n' + 32 spaces
	nlIndent := ""
	var b strings.Builder
	// width-indent >= 20 is guaranteed above; estimate wraps conservatively so
	// the builder allocates once in the common case.
	b.Grow(len(s) + (len(s)/(width-indent)+1)*indent)
	col := indent
	first := true
	for word := range strings.SplitSeq(s, " ") {
		n := Cells(word)
		if !first {
			if col+n+1 > width {
				if nlIndent == "" {
					if indent < len(nlSpaces) {
						nlIndent = nlSpaces[:1+indent]
					} else {
						nlIndent = "\n" + strings.Repeat(" ", indent)
					}
				}
				b.WriteString(nlIndent)
				col = indent
			} else {
				b.WriteByte(' ')
				col++
			}
		}
		b.WriteString(word)
		col += n
		first = false
	}
	return b.String()
}
