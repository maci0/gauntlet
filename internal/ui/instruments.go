// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/maci0/gauntlet/internal/runner"
)

// brailleBits maps (sub-row, sub-column) inside a braille cell to its Unicode
// bit: dot1..8 = 0x01,0x02,0x04,0x08,0x10,0x20,0x40,0x80.
var brailleBits = [4][2]byte{
	{0x01, 0x08},
	{0x02, 0x10},
	{0x04, 0x20},
	{0x40, 0x80},
}

// brailleSuffix is the glyph pattern for a cell whose last n sub-rows are lit,
// for n from 0 to 4. A value fills a cell from the baseline up, so the lit
// sub-rows are always the bottommost ones and that count is the whole of what
// a cell's pattern depends on: five patterns, not the 256 a bitwise index over
// all eight dots would allow.
var brailleSuffix = func() (t [5]int) {
	for n := 1; n < len(t); n++ {
		for sr := 4 - n; sr < 4; sr++ {
			t[n] |= int(brailleBits[sr][0]) | int(brailleBits[sr][1])
		}
	}
	return t
}()

// dot is one rendered chart cell: the step of the ramp it was drawn in and the
// glyph that step produces. A cell holding no step is the one thing that means
// "not drawn yet".
type dot struct {
	step  int
	glyph string
}

// chart renders a series as a braille dot matrix. Every cell is a 2x4 dot
// grid, and every pattern it draws sets both columns (brailleSuffix), so
// the extra resolution is vertical: a w by h chart draws w columns by h*4
// dot rows. Values fill upward from the baseline and hug the right edge
// like a scope trace, so the newest value is the rightmost column.
//
// An empty series still draws its grid: absence of signal is information.
func chart(vals []float64, w, h int) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	// The tail window tailCols materializes, taken inline: the column
	// loop below reads off+index directly instead of calling tailWindow's
	// closure once per column (chart runs per lane plus the activity
	// strip every frame). Zero padding and cleanSample are verbatim:
	// cx < off is the closure's 0, and cleanSample(0) is 0.
	vs := vals
	if len(vs) > w {
		vs = vs[len(vs)-w:]
	}
	peak := 0.0
	for _, v := range vs {
		if v > peak && !math.IsInf(v, 0) {
			peak = v
		}
	}
	if peak <= 0 {
		peak = 1
	}
	off := w - len(vs)
	dotH := h * 4
	// One lookup of the glyph table for the whole chart, not one per cell.
	glyphs := chartGlyphTable()

	// A braille cell is eight dots, so a rendered glyph for one is fixed once
	// the color is known. The table is a local array rather than a map: chart
	// runs once per lane plus once for the activity strip on every frame, and
	// a map keyed by the formatted color would allocate and hash a string for
	// each of its cells.
	// A data cell's step repeats below the first lit cell of its column, and
	// the baseline is drawn only in the last row, so one slot per lit count
	// is shared state: a cold column (step 0) serving the baseline slot
	// (step len(heatSteps)) overwrites a glyph the previous column may
	// still need. One slot per step instead, keyed by the same pair the
	// glyph table is indexed by, so a hit needs no step check at all.
	var cache [len(heatSteps) + 1][len(brailleSuffix)]dot
	rows := make([]strings.Builder, h)
	// The column's fraction, level, and drawn step are the same for every row
	// of that column, so the walk is column by column and derives them once.
	// The activity strip is the frame's widest chart, and asking for them per
	// cell asked h times for the same division and the same ramp step.
	for cx := range w {
		sample := 0.0
		if cx >= off {
			sample = cleanSample(vs[cx-off])
		}
		frac := clamp01(sample / peak)
		level := frac * float64(dotH)
		// step is the index of the color a data cell of this column is drawn
		// in: the heat ramp's for data, the track for the unlit baseline.
		step := heatIndex(frac)
		// rowBase is dotH-cy*4, stepped down by four per row as the row
		// descends, so the inner loop carries it instead of recomputing the
		// descent. Set beside lit, before any continue, so an unlit cell
		// cannot strand it.
		rowBase := dotH
		for cy := range h {
			// Sub-row sr lights when dotH-(cy*4+sr) <= level, that is when
			// sr >= dotH-cy*4-level, so the lit run is the sub-rows from
			// that bound to the cell's last.
			lit := 4 - clampi(int(math.Ceil(float64(rowBase)-level)), 0, 4)
			rowBase -= 4
			pattern := brailleSuffix[lit]
			cellStep := step
			if pattern == 0 {
				if cy != h-1 {
					rows[cy].WriteByte(' ')
					continue
				}
				// Unlit baseline grid: dim, several times fainter than data,
				// but still a readable stroke (3:1), not near-invisible.
				pattern, lit = brailleSuffix[1], 1
				cellStep = len(heatSteps)
			}
			d := &cache[cellStep][lit]
			if d.glyph == "" {
				// Keyed by step and lit count, so an empty glyph is the
				// only miss: every pattern the table holds renders to a
				// non-empty string.
				*d = dot{step: cellStep, glyph: glyphs[cellStep][pattern]}
			}
			rows[cy].WriteString(d.glyph)
		}
	}
	out := make([]string, h)
	for i := range rows {
		out[i] = rows[i].String()
	}
	return strings.Join(out, "\n")
}

// cleanSample folds one series value to its drawn form: non-finite and
// negative samples carry as zero (see tailCols); anything else is itself.
func cleanSample(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}

// tailCols returns exactly w columns carrying the last w values, zero padded on
// the left, plus their peak (floored at 1 so an all-zero series still renders).
// A non-finite sample is carried as zero: it raises no peak, and left in the
// column it scaled to a full-height bar through clamp01 (+Inf/peak is +Inf,
// which clamps to full), putting an unmeasurable spike at the live edge where
// the eye reads it as the run's peak. A negative sample is carried as zero
// for the same reason at the other end: a rate cannot be negative, and a
// column below the baseline would draw as an empty the chart's own baseline
// already states.
//
// tailCols is the materialized form tests pin (window, peak, cleaning);
// chart reads the same window allocation-free through tailWindow: a lane
// draws a sparkline per frame, and a fresh w-float slice plus its zeroing
// per lane per frame is an allocation the ring's own storage covers.
// One pass finds the peak over the window; colAt maps a column index back
// into vals, zero padding left and cleaning per sample.
func tailCols(vals []float64, w int) ([]float64, float64) {
	colAt, peak := tailWindow(vals, w)
	if w <= 0 {
		return nil, 1
	}
	cols := make([]float64, w)
	for cx := range w {
		cols[cx] = colAt(cx)
	}
	return cols, peak
}

// tailWindow is tailCols without the slice: the last w values of vals as a
// column accessor (left zero-padded, samples cleaned) plus their peak,
// floored at 1 so an all-zero series still renders.
func tailWindow(vals []float64, w int) (colAt func(int) float64, peak float64) {
	if w <= 0 {
		return func(int) float64 { return 0 }, 1
	}
	vs := vals
	if len(vs) > w {
		vs = vs[len(vs)-w:]
	}
	peak = 0.0
	for _, v := range vs {
		// v > peak is false for NaN; +Inf must raise no peak either, so
		// the specials fold out here as cleanSample folds them from a
		// column.
		if v > peak && !math.IsInf(v, 0) {
			peak = v
		}
	}
	if peak <= 0 {
		peak = 1
	}
	off := w - len(vs)
	return func(cx int) float64 {
		if cx < off {
			return 0
		}
		return cleanSample(vs[cx-off])
	}, peak
}

// meter renders a quantized segment bar with its unlit remainder visible. The
// distance to full is as important as the current level, so the empty track is
// always drawn.
func meter(frac float64, w int, on lipgloss.TerminalColor) string {
	if w < 3 {
		w = 3
	}
	frac = clamp01(frac)
	filled := int(frac*float64(w) + 0.5)
	filled = max(0, min(filled, w))
	// The runs are pre-rendered per width below: a lane draws this ten times
	// a second and the filled count changes only as the fraction crosses a
	// cell, so the repeat-and-render per frame was rebuilding two strings
	// whose bytes are fixed once the color is known.
	if filled == 0 {
		return renderPalette(paletteTrack, meterTrackRun(w))
	}
	if filled == w {
		return styled(on, meterFillRun(w))
	}
	return styled(on, meterFillRun(filled)) + renderPalette(paletteTrack, meterTrackRun(w-filled))
}

// meterFillRun and meterTrackRun are the two segment runs a meter draws,
// rendered once per run length the meters use. Widths are fixed by the lane
// tiers (3..12) and the budget meter (10), and a request past the table
// falls back to the repeat it replaces.
func meterFillRun(n int) string {
	if n <= 0 {
		return ""
	}
	if n < len(meterFillRuns) {
		return meterFillRuns[n]
	}
	return strings.Repeat("▰", n)
}

func meterTrackRun(n int) string {
	if n <= 0 {
		return ""
	}
	if n < len(meterTrackRuns) {
		return meterTrackRuns[n]
	}
	return strings.Repeat("▱", n)
}

var meterFillRuns = func() (t [13]string) {
	for i := range t {
		t[i] = strings.Repeat("▰", i)
	}
	return t
}()

var meterTrackRuns = func() (t [13]string) {
	for i := range t {
		t[i] = strings.Repeat("▱", i)
	}
	return t
}()

// statusGlyph is the review grid's cell: one column, one meaning.
func statusGlyph(s runner.Status) (string, lipgloss.TerminalColor) {
	switch s {
	case statusPending:
		// Pending is real state, not chrome: the glyph reads at text
		// contrast, matching its faint-but-legible name in the cell.
		return "·", cFaint
	case statusRunning:
		return "▸", cCyan
	case statusDisabled:
		return "⊘", cDim
	case statusPaused:
		return "‖", cYellow
	case statusUnscheduled:
		return "○", cDim
	case runner.StatusOK:
		return "✓", cGreen
	case runner.StatusFail:
		return "✗", cRed
	case runner.StatusTimeout:
		return "⧖", cYellow
	case runner.StatusConflict:
		return "⑂", cPeach
	case runner.StatusSkipped:
		return "–", cDim
	case runner.StatusInterrupted:
		return "␘", cYellow
	default:
		// An unrecognized status (a reload handoff from a newer binary) or an
		// empty one is not pending: it counts in the tally's `other`, and a
		// pending glyph here would read as not-yet-run. Yellow, like
		// interrupted: this build cannot affirm the outcome, so the run
		// failed on it.
		return "?", cYellow
	}
}

// fmtRate formats a tokens-per-second figure compactly. The .0f branch is
// bounded below 999.5 -- not 1000 -- so a figure that rounds to 1000 there
// prints as "1.0k" instead of a unitless "1000" beside the "1.5k" figures
// past the threshold; and a positive figure under 0.05 prints "<0.1"
// rather than "0.0", which reads as a measured zero. The activity marker
// reads itself the same way: zero is a measurement, and a rate too small
// to print at one decimal is not one.
func fmtRate(v float64) string {
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0) || v <= 0:
		return "n/a"
	case v >= 999_950_000:
		// Past here the k figure needs seven digits before the point
		// (a replayed 1<<40-token report over the half-second rate
		// window reads 2199023255.6k): scale on so the figure stays
		// dashboard-width instead of pushing its column out.
		return fmt.Sprintf("%.1fG", v/1e9)
	case v >= 999_950:
		return fmt.Sprintf("%.1fM", v/1e6)
	case v >= 999.5:
		return fmt.Sprintf("%.1fk", v/1000)
	case v >= 100:
		return fmt.Sprintf("%.0f", v)
	case v < 0.05:
		return "<0.1"
	default:
		return fmt.Sprintf("%.1f", v)
	}
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}
