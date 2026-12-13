// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/maci0/gauntlet/internal/prompt"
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
	markCol := 2
	room := -1
	// One copy for both passes: Names() copies the slice, so calling it
	// twice per listing copied the list twice to read the same names.
	// Each name's width is measured here, beside the maximum, rather than
	// again inside PadCells when its row is padded: one Cells call per
	// name, not two.
	reviewNames := set.Names()
	nameCells, nameCol := measureCol(reviewNames)
	for _, n := range reviewNames {
		// "x10" is three columns where every other mark is two, and PadCells
		// only pads, so a mark wider than its column would push the rest of
		// that row out of line with the rows around it. The mark's width
		// follows its weight alone ("✓"/"○" are one column, "xN" is one plus
		// its digits), so it is counted from the weight instead of built
		// and measured: the same column, with no Sprintf per review.
		if w := weight[n]; w > 1 {
			markCol = max(markCol, reviewMarkCells(w))
		}
	}
	nameCol++
	// Both origin paddings are row-invariant: built once, not per review.
	const originPlain = "           "
	const originProject = "[project]  "
	for i, name := range reviewNames {
		rev, _ := set.Get(name)
		mark := ReviewMark(weight[name])
		origin := originPlain
		if rev.IsProject() {
			origin = originProject
		}
		prefix := "  " + PadCells(mark, markCol) + " " + padCellsWidth(name, nameCol, nameCells[i]) + origin
		desc := rev.Summary()
		if desc == "" {
			desc = "(no description)"
		}
		// room is the same for every row: each padded field fills its
		// column (markCol and nameCol are the maxima over the lists;
		// "[project]" is nine cells in its ten), so the prefix measures
		// the same width whichever review or origin a row carries.
		// Measured once, from the first row, rather than per row.
		if room < 0 {
			// Subtraction only once width clears the prefix plus the
			// floor: a width near MinInt would wrap width-Cells(prefix)
			// positive and hand TrimCells a near-MaxInt room.
			room = 20
			if w := Cells(prefix); width > w+20 {
				room = width - w
			}
		}
		w.Println(prefix + pal.Dim(TrimCells(desc, room)))
	}

	w.Println()
	names := prompt.SetNames()
	w.Printf("Sets usable with --reviews/--exclude (%d):\n", len(names))
	setCells, setCol := measureCol(names)
	setCol++
	for i, name := range names {
		if desc, dynamic := prompt.DynamicSets[name]; dynamic {
			count := set.Len()
			if name == "project" {
				count = len(set.ProjectNames())
			}
			w.Printf("  %s %s (%d)\n", padCellsWidth(name, setCol, setCells[i]), desc, count)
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
		w.Printf("  %s %s\n", padCellsWidth(name, setCol, setCells[i]), WrapIndent(body, width, setCol+3))
	}
	return w.FirstErr()
}

func measureCol(names []string) ([]int, int) {
	cells := make([]int, len(names))
	col := 0
	for i, n := range names {
		cells[i] = Cells(n)
		col = max(col, cells[i])
	}
	return cells, col
}

// padCellsWidth is PadCells with the cell's Cells(s) already taken: the
// caller measured s for the column maximum, so padding reads that width
// instead of measuring s a second time. The comparison, the repeat, and
// the return are PadCells verbatim.
func padCellsWidth(s string, w, cells int) string {
	if w > cells {
		return s + strings.Repeat(" ", w-cells)
	}
	return s
}

// reviewMarkCells is Cells(ReviewMark(weight)) for a weight above one:
// "x" plus the decimal digits, each one column of printable ASCII. The
// caller keeps the one- and zero-weight marks at the listing's floor of
// two, where their single-column width never decides the maximum.
func reviewMarkCells(weight int) int {
	cells := 2 // "x" and the first digit
	for n := weight / 10; n > 0; n /= 10 {
		cells++
	}
	return cells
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
