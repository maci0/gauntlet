// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"math"
	"testing"
)

// A width near MinInt must leave the text whole: w-Cells(s) wraps positive
// there, and the padding would be sized by that wrap.
func TestPadCellsExtremeWidthsLeaveTextWhole(t *testing.T) {
	for _, w := range []int{math.MinInt, math.MinInt + 1, -1, 0, 1} {
		if got := PadCells("x", w); got != "x" {
			t.Errorf("PadCells(%q, %d) = %q, want unchanged", "x", w, got)
		}
		if got := PadCellsLeft("x", w); got != "x" {
			t.Errorf("PadCellsLeft(%q, %d) = %q, want unchanged", "x", w, got)
		}
	}
	if got := PadCells("x", 3); got != "x  " {
		t.Errorf("PadCells(%q, 3) = %q, want %q", "x", got, "x  ")
	}
	if got := PadCellsLeft("x", 3); got != "  x" {
		t.Errorf("PadCellsLeft(%q, 3) = %q, want %q", "x", got, "  x")
	}
}
