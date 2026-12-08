// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/maci0/gauntlet/internal/prompt"
	"github.com/rivo/uniseg"
)

// ListReviews prints the available reviews, which are scheduled, and the sets.
func ListReviews(out io.Writer, pal Palette, set prompt.Set, scheduled []string, width int) error {
	weight := map[string]int{}
	for _, r := range scheduled {
		weight[r]++
	}
	w := ErrWriter{Out: out}
	w.Printf("Available reviews (%d):\n", set.Len())
	// The marks below are only as readable as their legend: spell them out
	// once, right where they first appear. WrapIndent indents only its
	// continuation lines, so the first line carries its own.
	w.Println(pal.Dim(strings.Repeat(" ", 4) + WrapIndent(
		"✓ scheduled   ○ available, not selected   xN selected with repeated weight   "+
			"[project] discovered in the reviewed tree", width, 4)))
	nameCol := 0
	markCol := 2
	for _, n := range set.Names() {
		nameCol = max(nameCol, Cells(n))
		// "x10" is three columns where every other mark is two, and PadCells
		// only pads, so a mark wider than its column would push the rest of
		// that row out of line with the rows around it.
		markCol = max(markCol, Cells(ReviewMark(weight[n])))
	}
	nameCol++
	for _, name := range set.Names() {
		rev, _ := set.Get(name)
		mark := ReviewMark(weight[name])
		origin := ""
		if rev.IsProject() {
			origin = "[project]"
		}
		prefix := "  " + PadCells(mark, markCol) + " " + PadCells(name, nameCol) + PadCells(origin, 10) + " "
		desc := rev.Summary()
		if desc == "" {
			desc = "(no description)"
		}
		room := max(width-Cells(prefix), 20)
		w.Println(prefix + pal.Dim(TrimCells(desc, room)))
	}

	w.Println()
	names := prompt.SetNames()
	w.Printf("Sets usable with --reviews/--exclude (%d):\n", len(names))
	setCol := 0
	for _, n := range names {
		setCol = max(setCol, Cells(n))
	}
	setCol++
	for _, name := range names {
		if desc, dynamic := prompt.DynamicSets[name]; dynamic {
			count := set.Len()
			if name == "project" {
				count = len(set.ProjectNames())
			}
			w.Printf("  %s %s (%d)\n", PadCells(name, setCol), desc, count)
			continue
		}
		var present []string
		for _, m := range prompt.Sets[name] {
			if _, ok := set.Get(m); ok {
				present = append(present, strings.TrimSuffix(m, "-review"))
			}
		}
		body := strings.Join(present, ", ")
		if body == "" {
			body = "(no members in this prompt dir)"
		}
		w.Printf("  %s %s\n", PadCells(name, setCol), WrapIndent(body, width, setCol+3))
	}
	return w.Err
}

// ReviewMark is the leading glyph for a review in the listing: how often it
// was scheduled, with the repeat weight spelled out.
func ReviewMark(weight int) string {
	switch {
	case weight > 1:
		return fmt.Sprintf("x%d", weight)
	case weight == 1:
		return "✓"
	default:
		return "○"
	}
}

// Cells is how many terminal columns s occupies.
//
// Neither bytes nor runes answer that. A CJK glyph is two columns wide and a
// combining mark is none, so a column budget counted either way lets a review
// name from the reviewed tree push everything after it out of line. The
// dashboard already measures this way; these listings are the same text on
// the same terminal, and were the last place still counting something else.
func Cells(s string) int { return uniseg.StringWidth(s) }

// PadCells right-pads s to w terminal columns. fmt's %-*s pads to a rune
// count, which is the same number only for text that happens to be narrow.
func PadCells(s string, w int) string {
	if gap := w - Cells(s); gap > 0 {
		return s + strings.Repeat(" ", gap)
	}
	return s
}

// PadCellsLeft left-pads s to w terminal columns, the %*s side. fmt's
// right-aligning verb has the same rune-count limit PadCells exists to avoid.
func PadCellsLeft(s string, w int) string {
	if gap := w - Cells(s); gap > 0 {
		return strings.Repeat(" ", gap) + s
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
	if Cells(s) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	var b strings.Builder
	used := 0
	for len(s) > 0 {
		cluster, rest, _, _ := uniseg.FirstGraphemeClusterInString(s, -1)
		cw := Cells(cluster)
		if used+cw > w-1 { // one column is reserved for the ellipsis
			break
		}
		used += cw
		b.WriteString(cluster)
		s = rest
	}
	return strings.TrimRight(b.String(), " ") + "…"
}

// WrapIndent wraps a comma-separated list under a hanging indent. Columns
// count terminal Cells, the same measurement Cells gives every other column
// here, so a name from the reviewed tree that is not narrow does not push the
// rest of its line out of place.
func WrapIndent(s string, width, indent int) string {
	if width-indent < 20 {
		return s
	}
	var b strings.Builder
	col := indent
	for i, word := range strings.Split(s, " ") {
		n := Cells(word)
		if i > 0 {
			if col+n+1 > width {
				b.WriteString("\n" + strings.Repeat(" ", indent))
				col = indent
			} else {
				b.WriteString(" ")
				col++
			}
		}
		b.WriteString(word)
		col += n
	}
	return b.String()
}
