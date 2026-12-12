// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// activityTitle says n/a until outputSeen (set on EvOutput; see
// activityTitle in view.go), then a measured rate or 0.
func TestActivityMarkerReadsZeroOnceOutputArrives(t *testing.T) {
	m := newModel(demoConfig())
	if got := stripANSI(m.activityTitle()); !strings.Contains(got, "n/a") {
		t.Fatalf("a run that has printed nothing reads %q, want n/a", got)
	}
	for _, ev := range demoEvents() {
		m.apply(ev)
	}
	if got := stripANSI(m.activityTitle()); strings.Contains(got, "n/a") {
		t.Fatalf("a run that printed output still claims no measurement: %q", got)
	}
	// Output with no sample yet (demoEvents()[3] is the first EvOutput):
	// activityTitle reads 0.
	m2 := newModel(demoConfig())
	m2.apply(demoEvents()[3])
	if got := stripANSI(m2.activityTitle()); strings.Contains(got, "n/a") {
		t.Fatalf("output with no sample yet reads %q, want a figure", got)
	}
}

// sectionHeights budgets the grid (view.go) and renderGrid draws the
// "+N more" cell in its last row: without a spare slot, a run whose reviews
// exactly fill the panel drops its last one uncounted.
func TestGridKeepsItsLastReviewForTheMoreCell(t *testing.T) {
	cfg := demoConfig()
	cfg.Reviews = append(cfg.Reviews, "ux-review", "i18n-review")
	m := newModel(cfg)
	m.w, m.h, m.ready = 104, 30, true
	for _, ev := range demoEvents() {
		m.apply(ev)
	}
	m.now = m.cfg.Started.Add(90 * time.Second)
	inner := 100
	cellW := m.reviewCellWidth()
	cols := max(inner/cellW, 1)
	rows := (len(m.order) + cols - 1) / cols
	_, _, gridH, _ := m.sectionHeights()
	if gridH < rows {
		t.Fatalf("the grid is budgeted %d rows for %d reviews, and its last row "+
			"also carries the count of whatever does not fit", gridH, rows)
	}
	full := stripANSI(m.renderGrid(inner, rows))
	// The "+N more" cell's shape, not a bare "+": the panel legitimately
	// carries "+" in tallies (for example "+12 lines"), so a one-character check
	// both false-fails on a tally and, inverted, would pass a mangled count.
	if strings.Contains(full, " more") {
		t.Fatalf("a panel with room for every review announced a count it has none of:\n%s", full)
	}
	for _, name := range m.order {
		if !strings.Contains(full, reviewShort(name)) {
			t.Fatalf("the roster dropped %s:\n%s", name, full)
		}
	}
	// renderGrid drops whole cells as width narrows; any drop must come
	// with the "+N more" cell.
	for w := cellW; w <= inner; w++ {
		drawn := stripANSI(m.renderGrid(w, rows))
		dropped := false
		for _, name := range m.order {
			if !strings.Contains(drawn, reviewShort(name)) {
				dropped = true
			}
		}
		if dropped && !strings.Contains(drawn, " more") {
			t.Fatalf("at %d columns the panel dropped reviews and named none:\n%s", w, drawn)
		}
		if strings.Contains(drawn, " more") && !dropped {
			t.Fatalf("at %d columns the panel announced a count it has none of:\n%s", w, drawn)
		}
	}
}

// Each cell counts how many times its review has finished in this run, so a
// review that ran three loops reads differently from one that ran once. A
// review that has not finished yet carries no count.
func TestGridCellCountsFinishedRuns(t *testing.T) {
	m := newModel(demoConfig())
	done, idle := m.order[0], m.order[1]
	for range 3 {
		m.apply(runner.Event{Kind: runner.EvReviewEnd, Review: done, Status: runner.StatusOK})
	}
	grid := stripANSI(m.renderGrid(200, 4))
	if !strings.Contains(grid, reviewShort(done)+" ×3") {
		t.Fatalf("%s finished three times, the grid does not say so:\n%s", done, grid)
	}
	if strings.Contains(grid, reviewShort(idle)+" ×") {
		t.Fatalf("%s never finished and still carries a count:\n%s", idle, grid)
	}
}

// The count widens the cell rather than cutting the name: the longest name
// still reads whole once a review carries a two-digit count.
func TestGridCountDoesNotCutNames(t *testing.T) {
	m := newModel(demoConfig())
	longest := m.order[0]
	for _, n := range m.order {
		if len(reviewShort(n)) > len(reviewShort(longest)) {
			longest = n
		}
	}
	for range 12 {
		m.apply(runner.Event{Kind: runner.EvReviewEnd, Review: longest, Status: runner.StatusOK})
	}
	if grid := stripANSI(m.renderGrid(200, 4)); !strings.Contains(grid, reviewShort(longest)+" ×12") {
		t.Fatalf("the longest name lost characters to its count:\n%s", grid)
	}
}

// A panel with no rows draws nothing rather than slicing names at
// capacity-1 = -1.
func TestGridZeroHeightDrawsNothing(t *testing.T) {
	m := newModel(demoConfig())
	for _, h := range []int{0, -1} {
		if got := m.renderGrid(100, h); got != "" {
			t.Fatalf("renderGrid(100, %d) = %q, want empty", h, got)
		}
	}
}
