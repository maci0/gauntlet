// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Cutting styled text to a column budget. theme.go holds the dashboard
// palette (Catppuccin pairs and agent hues); this file holds the styled
// measurement (lipgloss.Width) and cuts, because a frame that does not fit
// its pane is a geometry problem and not a color one. Unstyled cell cutting
// is trim in view.go, which measures with uniseg.StringWidth and needs no
// escape handling.

package ui

import (
	"strings"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// clip truncates a styled string to w visible columns, keeping escapes
// intact. Widths are terminal cells, not runes: a CJK glyph is two columns
// and a combining mark is zero, and a cut never lands inside a grapheme
// cluster.
func clip(s string, w int) string {
	if out, done := fitGuard(s, w); done {
		return out
	}
	return clipNarrow(s, w)
}

// fitGuard is clip's opening guard, shared by its three forms: "" for a
// non-positive budget, s itself when it already fits w.
func fitGuard(s string, w int) (string, bool) {
	if w <= 0 {
		return "", true
	}
	if cellWidthUpTo(s, w) <= w {
		return s, true
	}
	return "", false
}

// visibleASCII reports whether s is printable ASCII: one cell per byte, no
// tab, escape, or control for a style render or a clip to reinterpret. A
// caller that knows a row's width arithmetically can skip measuring it
// only under this guard; anything else is measured, as clip does.
func visibleASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// clipEllipsis is clip with the cut announced: the last cell becomes the
// marker, so styled text too wide for its pane reads as cut rather than as a
// word that happens to end there. trim does the same for unstyled names; a
// panel title and a status line carry color, so this is the form they use.
func clipEllipsis(s string, w int) string {
	if out, done := fitGuard(s, w); done {
		return out
	}
	if w == 1 {
		return "…"
	}
	return clip(s, w-1) + "…"
}

// clipWords is clipEllipsis ending on a word boundary: whole words plus the
// marker, never a word cut in half. A reason clipped mid-word names a state
// that does not exist; a marker alone, when no word fits, invents none.
func clipWords(s string, w int) string {
	if out, done := fitGuard(s, w); done {
		return out
	}
	if w == 1 {
		return "…"
	}
	words := strings.Fields(s)
	out := ""
	// Carried width of out: re-measuring it per word re-walked every prefix.
	outW := 0
	for _, word := range words {
		wordW := cellWidth(word)
		if out == "" {
			if wordW+1 > w {
				return "…"
			}
			out, outW = word, wordW
			continue
		}
		if outW+1+wordW+1 > w {
			break
		}
		out += " " + word
		outW += 1 + wordW
	}
	if out == "" {
		return "…"
	}
	return clip(out, w-1) + "…"
}

// clipNarrow is clip for a string already known to be wider than w, so it skips
// the width measurement clip starts with. A cut never lands inside a grapheme
// cluster, and a styled run left open by the cut is closed so the reset cannot
// leak into whatever is drawn next. Plain text carries no run to close, so it
// is returned as it stands: a reset appended to a string that never turned a
// style on is an escape nobody can see, and one per clipped line is a write
// spent on nothing.
func clipNarrow(s string, w int) string {
	out, _ := clipNarrowW(s, w)
	return out
}

// clipNarrowW is clipNarrow beside the visible width of what it kept, so a
// caller that pads the cut need not re-measure the same bytes a second walk.
func clipNarrowW(s string, w int) (string, int) {
	var b strings.Builder
	b.Grow(len(s))
	visible := writeClipNarrowW(&b, s, w)
	return b.String(), visible
}

// writeClipNarrowW writes s clipped to at most w visible columns directly into
// out, closing any open ANSI style on a cut, and returns the visible width
// written.
func writeClipNarrowW(out *strings.Builder, s string, w int) int {
	if w <= 0 {
		return 0
	}
	visible := 0
	styled := false
	walkTokens(s, func(tok string) bool {
		if tok[0] == 0x1b {
			out.WriteString(tok)
			styled = true
			return true
		}
		// A token opening on printable ASCII is walkTokens' ASCII run:
		// one cell per byte, so its width is its length and needs no
		// grapheme measurement. The check comes first, verbatim: the
		// width it replaces was reassigned for exactly these tokens.
		var cw int
		if tok[0] >= 0x20 && tok[0] <= 0x7e {
			cw = len(tok)
		} else {
			cw = cellWidth(tok)
		}
		if visible+cw > w {
			// A token past the budget is one cluster (or one ASCII run)
			// that does not fit whole: keep the fitting part of it,
			// byte-cut at the cell budget for ASCII, the path rows
			// actually take, rather than dropping the run's fitting
			// prefix with the run.
			if strings.IndexByte(tok, 0x1b) < 0 && visibleASCII(tok) {
				if keep := w - visible; keep > 0 {
					out.WriteString(tok[:keep])
					visible += keep
				}
			}
			if styled {
				out.WriteString("\x1b[0m")
			}
			return false
		}
		visible += cw
		out.WriteString(tok)
		return true
	})
	return visible
}

// escapeEnd returns the end of the ANSI escape sequence starting at i:
// CSI runs to its final byte, OSC to BEL or ESC, a lone escape plus one
// rune otherwise.
func escapeEnd(s string, i int) int {
	j := i + 1
	if j >= len(s) {
		return j
	}
	switch s[j] {
	case '[': // CSI sequence
		j++
		for j < len(s) {
			r, size := utf8.DecodeRuneInString(s[j:])
			j += size
			if r >= '@' && r <= '~' {
				break
			}
		}
	case ']': // OSC sequence
		j++
		for j < len(s) {
			r, size := utf8.DecodeRuneInString(s[j:])
			if r == 0x07 || r == 0x1b {
				if r == 0x07 {
					j += size
				}
				break
			}
			j += size
		}
	default:
		_, size := utf8.DecodeRuneInString(s[j:])
		j += size
	}
	return j
}

// walkTokens calls fn on each atomic unit of column math in s: each ANSI
// escape sequence is one zero-width unit, and everything between them is
// split into grapheme clusters, so a wide glyph or an emoji sequence moves
// as one piece. Stopping when fn returns false is the point: clipNarrow and
// trim consume tokens one at a time until their budget runs out, and
// collecting the whole list first allocated it for text the cut threw away.
//
// A run of printable ASCII between escapes is one token of one cell per
// byte, so it is handed over whole: a styled ASCII row is hundreds of
// clusters when it is one run, and segmenting each byte re-walked the
// grapheme state machine per byte per frame. Callers that measure a token
// with uniseg.StringWidth treat the run the same either way, one cell per
// byte, and treat a cut at its end the same: a token past the budget is
// dropped whole, exactly as its last byte would have been.
func walkTokens(s string, fn func(string) bool) {
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			j := escapeEnd(s, i)
			if !fn(s[i:j]) {
				return
			}
			i = j
			continue
		}
		if s[i] >= 0x20 && s[i] <= 0x7e {
			j := i + 1
			for j < len(s) && s[j] >= 0x20 && s[j] <= 0x7e {
				j++
			}
			if !fn(s[i:j]) {
				return
			}
			i = j
			continue
		}
		// Fast-path known 1-cell dashboard glyphs when followed by ASCII, EOF,
		// or another non-combining dashboard glyph (no combining mark or ZWJ
		// can extend the cluster).
		if n, ok := narrowAt(s, i); ok && nextIsSimpleBoundary(s, i+n) {
			if !fn(s[i : i+n]) {
				return
			}
			i += n
			continue
		}
		if ((s[i] == 0xc2 && i+1 < len(s) && s[i+1] == 0xb7) ||
			(s[i] == 0xc3 && i+1 < len(s) && s[i+1] == 0x97)) && nextIsSimpleBoundary(s, i+2) {
			if !fn(s[i : i+2]) {
				return
			}
			i += 2
			continue
		}
		cluster, rest, _, _ := uniseg.FirstGraphemeClusterInString(s[i:], -1)
		if !fn(cluster) {
			return
		}
		i = len(s) - len(rest)
	}
}

// nextIsSimpleBoundary reports whether position j in s cannot extend a
// preceding narrow dashboard glyph's grapheme cluster: EOF, any ASCII byte,
// or the start of another known non-combining dashboard glyph.
func nextIsSimpleBoundary(s string, j int) bool {
	if j >= len(s) || s[j] < 0x80 {
		return true
	}
	if _, ok := narrowAt(s, j); ok {
		return true
	}
	return (s[j] == 0xc2 && j+1 < len(s) && s[j+1] == 0xb7) ||
		(s[j] == 0xc3 && j+1 < len(s) && s[j+1] == 0x97)
}
