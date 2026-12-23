// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"strings"
	"testing"
	"time"
)

// The over-budget figure saturates in int64, not int: the saturated
// percent is 1e17, past the int32 range a 32-bit build converts to its
// MinInt sentinel, so formatting it from int printed that sentinel on
// such a build beside a full bar. The figure itself is unchanged.
func TestBudgetPercentSaturatesInInt64(t *testing.T) {
	m := newModel(demoConfig())
	m.w = 200
	m.cfg.Budget = time.Nanosecond
	m.now = m.cfg.Started.Add(time.Duration(math.MaxInt64 / 2))
	footer := stripANSI(m.renderFooter())
	if !strings.Contains(footer, "budget 100000000000000000% over") {
		t.Errorf("saturated budget figure = %q, want 100000000000000000%% over", footer)
	}
}

// threeFifths is w*3/5 without the overflow: w*3 wraps for a width past
// MaxInt/3, which a WindowSizeMsg can carry, and the wrapped negative
// clamped the tree pane to its floor.
func TestThreeFifths(t *testing.T) {
	for _, tc := range []struct{ w, want int }{
		{0, 0}, {1, 0}, {4, 2}, {5, 3}, {50, 30}, {71, 42}, {100, 60},
	} {
		if got := threeFifths(tc.w); got != tc.want {
			t.Errorf("threeFifths(%d) = %d, want %d", tc.w, got, tc.want)
		}
	}
	q, r := math.MaxInt/5, math.MaxInt%5
	if got, want := threeFifths(math.MaxInt), q*3+r*3/5; got != want {
		t.Errorf("threeFifths(MaxInt) = %d, want %d", got, want)
	}
}

// A run is its glyph repeated, on either side of the prebuilt length, and a
// negative one is no run, not a panic: strings.Repeat panics on a negative count.
func TestGlyphRunRepeatsItsGlyph(t *testing.T) {
	for _, r := range []glyphRun{meterFill, meterTrack, edgeRun, spaceRun} {
		built := len(r.run) / len(r.glyph)
		for _, n := range []int{-1, 0, 1, built, built + 1} {
			if got, want := r.of(n), strings.Repeat(r.glyph, max(n, 0)); got != want {
				t.Errorf("%d of %q = %q, want %q", n, r.glyph, got, want)
			}
		}
	}
}
