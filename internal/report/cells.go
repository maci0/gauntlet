// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// fastRuneWidth returns the terminal cell width (1 or 2) for common
// standalone runes whose uniseg grapheme property is prAny (never combines
// with adjacent runes, never extends, never starts a multi-rune cluster)
// and whose width is constant when uniseg.EastAsianAmbiguousWidth == 1.
// Returns 0 for everything else so the caller falls back to uniseg.
func fastRuneWidth(r rune) int {
	switch {
	case r >= 0x20 && r <= 0x7e:
		return 1
	case r >= 0x00c0 && r <= 0x024f:
		return 1
	case r >= 0x4e00 && r <= 0x9fff:
		return 2
	case (r >= 0x3041 && r <= 0x3096) || (r >= 0x309b && r <= 0x30ff):
		return 2
	case r >= 0x2500 && r <= 0x257f:
		return 1
	case r >= 0x2010 && r <= 0x2027:
		return 1
	case r == '·' || r == '✓' || r == '✗':
		return 1
	}
	return 0
}

// Cells is how many terminal columns s occupies.
//
// Neither bytes nor runes answer that. A CJK glyph is two columns wide and a
// combining mark is none, so a column budget counted either way lets a review
// name from the reviewed tree push everything after it out of line. The
// dashboard already measures this way; these listings are the same text on
// the same terminal, and were the last place still counting something else.
func Cells(s string) int {
	// Printable ASCII (0x20..0x7e) and common standalone non-ASCII runes
	// (fastRuneWidth > 0, when EastAsianAmbiguousWidth == 1) are each their
	// own grapheme cluster when followed by end-of-string, any ASCII byte,
	// or another fast-path rune. A rune followed by any other non-ASCII
	// rune (combining mark, variation selector, ZWJ, etc.) is left to
	// uniseg; state is threaded across consecutive uniseg calls.
	ambig1 := uniseg.EastAsianAmbiguousWidth == 1
	width := 0
	state := -1
	for len(s) > 0 {
		i := 0
		for i < len(s) && s[i] >= 0x20 && s[i] <= 0x7e {
			i++
		}
		var nextR rune
		var nextSz, nextW int
		if i > 0 {
			if i == len(s) {
				return width + i
			}
			if s[i] < 0x80 {
				width += i
				s = s[i:]
				state = -1
			} else {
				if ambig1 {
					r, sz := utf8.DecodeRuneInString(s[i:])
					if w := fastRuneWidth(r); w > 0 {
						nextR, nextSz, nextW = r, sz, w
					}
				}
				if nextW == 0 {
					i--
				}
				if i > 0 {
					width += i
					s = s[i:]
					state = -1
				}
			}
		}
		if ambig1 && s[0] >= 0x80 {
			r, sz, w := nextR, nextSz, nextW
			if w == 0 {
				r, sz = utf8.DecodeRuneInString(s)
				w = fastRuneWidth(r)
			}
			if w > 0 {
				advanced := false
				for {
					if len(s) == sz {
						return width + w
					}
					if s[sz] < 0x80 {
						width += w
						s = s[sz:]
						advanced = true
						break
					}
					nr, nsz := utf8.DecodeRuneInString(s[sz:])
					nw := fastRuneWidth(nr)
					if nw == 0 {
						break
					}
					width += w
					s = s[sz:]
					advanced = true
					r, sz, w = nr, nsz, nw
				}
				if advanced {
					state = -1
					if s[0] >= 0x20 && s[0] <= 0x7e {
						continue
					}
				}
			}
		}
		var w int
		_, s, w, state = uniseg.FirstGraphemeClusterInString(s, state)
		width += w
	}
	return width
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
	// One pass settles both questions: walk clusters accumulating width
	// until the cut; reaching the end within w means the text fits whole.
	// Printable ASCII runs (bounded to w-used+2 bytes so a long ASCII
	// tail is never scanned) skip uniseg, and state is threaded across
	// consecutive uniseg calls.
	// cut is where the text ends if it needs the ellipsis: the last cluster
	// boundary within w-1 columns. Text of exactly w columns stays whole.
	ambig1 := uniseg.EastAsianAmbiguousWidth == 1
	used, cut := 0, -1
	rest := s
	state := -1
	for len(rest) > 0 {
		maxScan := min(len(rest), w-used+2)
		i := 0
		for i < maxScan && rest[i] >= 0x20 && rest[i] <= 0x7e {
			i++
		}
		var nextSz, nextCW int
		if i > 0 {
			if i < len(rest) && rest[i] >= 0x80 {
				if ambig1 {
					r, sz := utf8.DecodeRuneInString(rest[i:])
					if cw := fastRuneWidth(r); cw > 0 {
						nextSz, nextCW = sz, cw
					}
				}
				if nextCW == 0 {
					i--
				}
			}
			if i > 0 {
				if cut < 0 && used+i > w-1 {
					cut = len(s) - len(rest) + (w - 1 - used)
				}
				used += i
				if used > w {
					return strings.TrimRight(s[:cut], " ") + "…"
				}
				rest = rest[i:]
				if len(rest) == 0 {
					return s
				}
				state = -1
			}
		}
		if ambig1 && rest[0] >= 0x80 {
			sz, cw := nextSz, nextCW
			if cw == 0 {
				var r rune
				r, sz = utf8.DecodeRuneInString(rest)
				cw = fastRuneWidth(r)
			}
			if cw > 0 {
				advanced := false
				for {
					nextASCII := len(rest) == sz || rest[sz] < 0x80
					var nr rune
					var nsz, ncw int
					if !nextASCII {
						nr, nsz = utf8.DecodeRuneInString(rest[sz:])
						ncw = fastRuneWidth(nr)
						if ncw == 0 {
							break
						}
					}
					if cut < 0 && used+cw > w-1 {
						cut = len(s) - len(rest)
					}
					used += cw
					if used > w {
						return strings.TrimRight(s[:cut], " ") + "…"
					}
					rest = rest[sz:]
					advanced = true
					if len(rest) == 0 {
						return s
					}
					if nextASCII {
						break
					}
					sz, cw = nsz, ncw
				}
				if advanced {
					state = -1
					if rest[0] >= 0x20 && rest[0] <= 0x7e {
						continue
					}
				}
			}
		}
		var cw int
		var tail string
		_, tail, cw, state = uniseg.FirstGraphemeClusterInString(rest, state)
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
	for rest := s; ; {
		var word string
		sp := strings.IndexByte(rest, ' ')
		if sp >= 0 {
			word = rest[:sp]
		} else {
			word = rest
		}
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
		if sp < 0 {
			break
		}
		rest = rest[sp+1:]
	}
	return b.String()
}
