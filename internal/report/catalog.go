// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bufio"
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
	// Written in 64 KB blocks: few writes, and a long listing is never held
	// whole.
	buf := bufio.NewWriterSize(out, 64<<10)
	fmt.Fprintf(buf, "Available reviews (%d):\n", set.Len())
	// The marks below are only as readable as their legend: spell them out
	// once, right where they first appear. WrapIndent indents only its
	// continuation lines, so the first line carries its own.
	fmt.Fprintln(buf, pal.Dim(strings.Repeat(" ", 4)+WrapIndent(
		"✓ scheduled   ○ available, not selected   xN selected with repeated weight   "+
			"[project] discovered in the reviewed tree", width, 4)))
	// "x10" is three columns where every other mark is at most two, and
	// PadCells never cuts, so the widest mark sizes the column.
	markCol := 2
	for _, n := range weight {
		markCol = max(markCol, Cells(ReviewMark(n)))
	}
	reviewNames := set.Names()
	nameCol := ReviewNameColumn(reviewNames)
	const originPlain = "           "
	const originProject = "[project]  "
	// Every row's prefix fills the same columns, so one room serves them all.
	// Compared before subtracting: a width near MinInt would wrap positive.
	room := 20
	if used := 2 + markCol + 1 + nameCol + len(originPlain); width > used+room {
		room = width - used
	}
	for _, name := range reviewNames {
		rev, _ := set.Get(name)
		origin := originPlain
		if rev.IsProject() {
			origin = originProject
		}
		desc := rev.Summary()
		if desc == "" {
			desc = "(no description)"
		}
		fmt.Fprintln(buf, "  "+PadCells(ReviewMark(weight[name]), markCol)+" "+PadCells(name, nameCol)+
			origin+pal.Dim(TrimCells(desc, room)))
	}

	buf.WriteByte('\n')
	names := prompt.SetNames()
	fmt.Fprintf(buf, "Sets usable with --reviews/--exclude (%d):\n", len(names))
	setCol := ReviewNameColumn(names)
	for _, name := range names {
		if desc, dynamic := prompt.DynamicSets[name]; dynamic {
			count := set.Len()
			if name == "project" {
				count = len(set.ProjectNames())
			}
			fmt.Fprintf(buf, "  %s %s (%d)\n", PadCells(name, setCol), desc, count)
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
		fmt.Fprintf(buf, "  %s %s\n", PadCells(name, setCol), WrapIndent(body, width, setCol+3))
	}
	return buf.Flush()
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
