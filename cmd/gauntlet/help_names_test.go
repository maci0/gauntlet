// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/journal"
	"github.com/maci0/gauntlet/internal/report"
)

// Reading a help row's flag names is what documentedFlags does with them, for
// TestHelpMatchesTheRealFlags, and nothing else does, so the accessor lives
// with its one caller.
func (f flagDoc) names() []string {
	out := []string{f.Long}
	if f.Short != "" {
		out = append(out, f.Short)
	}
	return out
}

// TestRunsColumnsMatchPadReference pins the Builder column joins and
// the measured-width fast path in field to the PadCells forms they
// replaced: header and rows must equal a join of PadCells/PadCellsLeft
// cells, trimmed at the line end, byte for byte. The span tests in
// runs_test.go compare field against itself, so a join that kept the
// last column's padding (or dropped the gap before an empty last
// cell) passes them; this reference build catches both. It also pins
// the FAILED colour gate and the other-width fall-back.
func TestRunsColumnsMatchPadReference(t *testing.T) {
	entries := []journal.Summary{
		{RunID: "20260102T030405Z-1f4", Dirs: []string{"/src/a", "/src/x"}, Failed: 0},
		{RunID: "20260102T030406Z-1f400", Dirs: []string{"/src/b"}, Failed: 3, Tokens: 1234567, Ins: 10, Del: 2, LinesMeasured: true},
		{RunID: "r3", Failed: -1},
	}
	cols := newRunsColumns(entries)
	pal := report.Palette{On: true}
	pad := func(c runsColumn, s string) string {
		if c.right {
			return report.PadCellsLeft(s, c.w)
		}
		return report.PadCells(s, c.w)
	}
	var hdr []string
	for _, c := range cols {
		hdr = append(hdr, pad(c, c.head))
	}
	if got, want := cols.header(), strings.TrimRight(strings.Join(hdr, runsGap), " "); got != want {
		t.Errorf("header = %q, want PadCells reference %q", got, want)
	}
	for r := range entries {
		var cells []string
		for _, c := range cols {
			p := pad(c, c.cells[r])
			if c.failed && strings.TrimSpace(p) != "0" {
				p = pal.Red(p)
			}
			cells = append(cells, p)
		}
		want := strings.TrimRight(strings.Join(cells, runsGap), " ")
		if got := cols.row(r, pal); got != want {
			t.Errorf("row %d = %q, want PadCells reference %q", r, got, want)
		}
	}
	failed := cols[5]
	if failed.head != "FAILED" {
		t.Fatalf("column 5 is %q, want FAILED", failed.head)
	}
	// Other widths fall back to PadCells verbatim, colour gate included.
	if got, want := failed.field(1, failed.w+3, report.Palette{}), report.PadCellsLeft(failed.cells[1], failed.w+3); got != want {
		t.Errorf("fall-back field = %q, want %q", got, want)
	}
}
