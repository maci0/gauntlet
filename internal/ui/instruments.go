// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"strconv"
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
	if h == 1 {
		var row strings.Builder
		writeChart1(&row, vals, w)
		return row.String()
	}
	glyphs := chartGlyphTable()
	cellBytes := max(len(glyphs[0][1]), 1)
	var b strings.Builder
	b.Grow(h*(w*cellBytes+1) - 1)
	var dotsBuf [256]int
	var stepsBuf [256]uint8
	dots, steps := prepareChartCols(vals, w, h, dotsBuf[:], stepsBuf[:])
	dotH := h * 4
	for cy := range h {
		if cy > 0 {
			b.WriteByte('\n')
		}
		writeChartRow(&b, glyphs, dots, steps, w, dotH-(cy+1)*4, cy == h-1)
	}
	return b.String()
}

func prepareChartCols(vals []float64, w, h int, dotsBuf []int, stepsBuf []uint8) ([]int, []uint8) {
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
	var dots []int
	var steps []uint8
	if w <= len(dotsBuf) {
		dots = dotsBuf[:w]
		steps = stepsBuf[:w]
		clear(dots)
		clear(steps)
	} else {
		dots = make([]int, w)
		steps = make([]uint8, w)
	}
	off := w - len(vs)
	dotHInt := h * 4
	dotH := float64(dotHInt)
	for cx := off; cx < w; cx++ {
		v := vs[cx-off]
		if !(v > 0) || v > peak {
			continue
		}
		frac := v / peak
		steps[cx] = uint8(heatIndex(frac))
		lvl := frac * dotH
		if lvl >= dotH {
			dots[cx] = dotHInt
			continue
		}
		if lvl > 0 {
			bandBottom := (int(lvl) / 4) * 4
			rem := float64(bandBottom+4) - lvl
			var lit int
			switch {
			case rem > 3.0:
				lit = 0
			case rem > 2.0:
				lit = 1
			case rem > 1.0:
				lit = 2
			case rem > 0.0:
				lit = 3
			default:
				lit = 4
			}
			dots[cx] = bandBottom + lit
		}
	}
	return dots, steps
}

func writeChartRow(out *strings.Builder, glyphs *[len(heatSteps) + 1][5]string, dots []int, steps []uint8, w, rowBottom int, isBottom bool) {
	dots = dots[:w]
	steps = steps[:w]
	var buf [512]byte
	pos := 0
	if isBottom {
		empty := glyphs[len(heatSteps)][1]
		for cx, d := range dots {
			var g string
			lit := d - rowBottom
			if lit <= 0 {
				g = empty
			} else {
				if lit > 4 {
					lit = 4
				}
				g = glyphs[steps[cx]][lit]
			}
			if pos+len(g) > len(buf) {
				if pos > 0 {
					out.Write(buf[:pos])
					pos = 0
				}
				if len(g) > len(buf) {
					out.WriteString(g)
					continue
				}
			}
			if len(g) == 3 {
				buf[pos] = g[0]
				buf[pos+1] = g[1]
				buf[pos+2] = g[2]
				pos += 3
			} else {
				pos += copy(buf[pos:], g)
			}
		}
		if pos > 0 {
			out.Write(buf[:pos])
		}
		return
	}
	for cx, d := range dots {
		lit := d - rowBottom
		if lit <= 0 {
			if pos == len(buf) {
				out.Write(buf[:pos])
				pos = 0
			}
			buf[pos] = ' '
			pos++
			continue
		}
		if lit > 4 {
			lit = 4
		}
		g := glyphs[steps[cx]][lit]
		if pos+len(g) > len(buf) {
			if pos > 0 {
				out.Write(buf[:pos])
				pos = 0
			}
			if len(g) > len(buf) {
				out.WriteString(g)
				continue
			}
		}
		if len(g) == 3 {
			buf[pos] = g[0]
			buf[pos+1] = g[1]
			buf[pos+2] = g[2]
			pos += 3
		} else {
			pos += copy(buf[pos:], g)
		}
	}
	if pos > 0 {
		out.Write(buf[:pos])
	}
}

// writeChartPanelRows writes up to min(innerH, maxRows) framed activity chart
// rows directly into out, each terminated by '\n', avoiding intermediate row
// strings and slice allocations on every dashboard frame.
func writeChartPanelRows(out *strings.Builder, f *frameParts, vals []float64, innerW, innerH, maxRows int) int {
	if innerH < 0 {
		innerH = 0
	}
	limit := min(innerH, maxRows)
	if limit <= 0 {
		return 0
	}
	if innerW <= 0 {
		for range limit {
			writeFrameRow(out, f, "", 0)
			out.WriteByte('\n')
		}
		return limit
	}
	glyphs := chartGlyphTable()
	var dotsBuf [256]int
	var stepsBuf [256]uint8
	dots, steps := prepareChartCols(vals, innerW, innerH, dotsBuf[:], stepsBuf[:])
	dotH := innerH * 4
	for cy := range limit {
		out.WriteString(f.left)
		writeChartRow(out, glyphs, dots, steps, innerW, dotH-(cy+1)*4, cy == innerH-1)
		out.WriteString(f.right)
		out.WriteByte('\n')
	}
	return limit
}

// writeChart1 writes a single-row sparkline directly into b without allocating
// an intermediate string.
func writeChart1(b *strings.Builder, vals []float64, w int) {
	writeChart1Limit(b, vals, w, w)
}

// writeChart1Limit writes up to min(w, maxCols) columns of a w-column
// single-row sparkline directly into b, keeping the same window and peak
// scaling as writeChart1(b, vals, w).
func writeChart1Limit(b *strings.Builder, vals []float64, w, maxCols int) {
	limit := min(w, maxCols)
	if limit <= 0 {
		return
	}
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
	glyphs := chartGlyphTable()
	cellBytes := max(len(glyphs[0][1]), 1)
	b.Grow(limit * cellBytes)
	empty := glyphs[len(heatSteps)][1]
	pad := min(off, limit)
	var buf [512]byte
	pos := 0
	for range pad {
		if pos+len(empty) > len(buf) {
			if pos > 0 {
				b.Write(buf[:pos])
				pos = 0
			}
			if len(empty) > len(buf) {
				b.WriteString(empty)
				continue
			}
		}
		if len(empty) == 3 {
			buf[pos] = empty[0]
			buf[pos+1] = empty[1]
			buf[pos+2] = empty[2]
			pos += 3
		} else {
			pos += copy(buf[pos:], empty)
		}
	}
	for cx := pad; cx < limit; cx++ {
		v := vs[cx-off]
		var g string
		if !(v > 0) || v > peak {
			g = empty
		} else {
			frac := v / peak
			var lit int
			if frac >= 1.0 {
				lit = 4
			} else {
				rem := 4.0 - frac*4.0
				switch {
				case rem > 3.0:
					lit = 0
				case rem > 2.0:
					lit = 1
				case rem > 1.0:
					lit = 2
				case rem > 0.0:
					lit = 3
				default:
					lit = 4
				}
			}
			if lit <= 0 {
				g = empty
			} else {
				g = glyphs[heatIndex(frac)][lit]
			}
		}
		if pos+len(g) > len(buf) {
			if pos > 0 {
				b.Write(buf[:pos])
				pos = 0
			}
			if len(g) > len(buf) {
				b.WriteString(g)
				continue
			}
		}
		if len(g) == 3 {
			buf[pos] = g[0]
			buf[pos+1] = g[1]
			buf[pos+2] = g[2]
			pos += 3
		} else {
			pos += copy(buf[pos:], g)
		}
	}
	if pos > 0 {
		b.Write(buf[:pos])
	}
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

func writeMeterEntry(b *strings.Builder, pal *[paletteStyleCount]plainFormat, frac float64, w int, on *styledEntry) {
	if w < 3 {
		w = 3
	}
	frac = clamp01(frac)
	filled := int(frac*float64(w) + 0.5)
	filled = max(0, min(filled, w))
	if filled == 0 {
		writePalettePlain(b, pal, paletteTrack, meterTrackRun(w))
		return
	}
	if filled == w {
		writeStyledEntryPlain(b, on, meterFillRun(w))
		return
	}
	writeStyledEntryPlain(b, on, meterFillRun(filled))
	writePalettePlain(b, pal, paletteTrack, meterTrackRun(w-filled))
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
	g, c := statusGlyphAdaptive(s)
	return g, c
}

// statusGlyphPalette returns the glyph and its pre-resolved paletteStyle slot
// so hot-path grid cells index the frame's palette array without map lookups.
func statusGlyphPalette(s runner.Status) (string, paletteStyle) {
	switch s {
	case statusPending:
		return "·", paletteFaint
	case statusRunning:
		return "▸", paletteInfo
	case statusDisabled:
		return "⊘", paletteDim
	case statusPaused:
		return "‖", paletteWarn
	case statusUnscheduled:
		return "○", paletteDim
	case runner.StatusOK:
		return "✓", paletteOK
	case runner.StatusFail:
		return "✗", paletteBad
	case runner.StatusTimeout:
		return "⧖", paletteWarn
	case runner.StatusConflict:
		return "⑂", paletteConflict
	case runner.StatusSkipped:
		return "–", paletteDim
	case runner.StatusInterrupted:
		return "␘", paletteWarn
	default:
		return "?", paletteWarn
	}
}

// statusGlyphAdaptive returns the glyph and concrete AdaptiveColor without
// boxing into lipgloss.TerminalColor.
func statusGlyphAdaptive(s runner.Status) (string, lipgloss.AdaptiveColor) {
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

// appendRate appends fmtRate(v) to dst using strconv.AppendFloat so callers
// formatting into a stack buffer avoid fmt.Sprintf allocations.
func appendRate(dst []byte, v float64) []byte {
	switch {
	case math.IsNaN(v) || math.IsInf(v, 0) || v <= 0:
		return append(dst, "n/a"...)
	case v >= 999_950_000:
		// Past here the k figure needs seven digits before the point
		// (a replayed 1<<40-token report over the half-second rate
		// window reads 2199023255.6k): scale on so the figure stays
		// dashboard-width instead of pushing its column out.
		dst = strconv.AppendFloat(dst, v/1e9, 'f', 1, 64)
		return append(dst, 'G')
	case v >= 999_950:
		dst = strconv.AppendFloat(dst, v/1e6, 'f', 1, 64)
		return append(dst, 'M')
	case v >= 999.5:
		dst = strconv.AppendFloat(dst, v/1000, 'f', 1, 64)
		return append(dst, 'k')
	case v >= 100:
		return strconv.AppendFloat(dst, v, 'f', 0, 64)
	case v < 0.05:
		return append(dst, "<0.1"...)
	default:
		return strconv.AppendFloat(dst, v, 'f', 1, 64)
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
	case v < 0.05:
		return "<0.1"
	}
	var buf [32]byte
	return string(appendRate(buf[:0], v))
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
