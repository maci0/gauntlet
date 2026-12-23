// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"strconv"
	"strings"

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

// prepareChartCols scales the last w values to a chart h rows tall: each
// column's height in dots and its step on the heat ramp. The buffers arrive
// zeroed, and are used when w fits them.
func prepareChartCols(vals []float64, w, h int, dotsBuf []int, stepsBuf []uint8) ([]int, []uint8) {
	vs := vals[max(len(vals)-w, 0):]
	peak := 0.0
	for _, v := range vs {
		if v > peak && !math.IsInf(v, 0) {
			peak = v
		}
	}
	if peak <= 0 {
		peak = 1
	}
	if w > len(dotsBuf) {
		dotsBuf, stepsBuf = make([]int, w), make([]uint8, w)
	}
	dots, steps := dotsBuf[:w], stepsBuf[:w]
	off := w - len(vs)
	for cx := off; cx < w; cx++ {
		v := vs[cx-off]
		if !(v > 0) || v > peak {
			continue
		}
		frac := v / peak
		steps[cx] = uint8(heatIndex(frac))
		dots[cx] = int(frac * float64(h*4))
	}
	return dots, steps
}

// maxGlyph is more bytes than a chart glyph takes: 26 in 24-bit color.
const maxGlyph = 40

// writeChartRow writes one row of the chart, a cell per column. An unlit cell
// is blank, except on the bottom row, where it strokes the baseline.
//
// The chart is most of a frame's cells, so a row is gathered on the stack: a
// builder write for each glyph costs a frame a tenth more.
func writeChartRow(out *strings.Builder, glyphs *chartGlyphs, dots []int, steps []uint8, rowBottom int, isBottom bool) {
	steps = steps[:len(dots)] // one bounds check, not one a cell
	var buf [512]byte
	n := 0
	for cx, d := range dots {
		if n > len(buf)-maxGlyph {
			out.Write(buf[:n])
			n = 0
		}
		lit := d - rowBottom
		if lit <= 0 && !isBottom {
			buf[n] = ' '
			n++
			continue
		}
		g := glyphs[len(heatSteps)][1]
		if lit > 0 {
			g = glyphs[steps[cx]][min(lit, 4)]
		}
		if len(g) == 3 { // without color
			buf[n], buf[n+1], buf[n+2] = g[0], g[1], g[2]
			n += 3
		} else {
			n += copy(buf[n:], g)
		}
	}
	out.Write(buf[:n])
}

// writeActivityRows fills the activity panel with the run's output rate.
func (m *model) writeActivityRows(out *strings.Builder, pal *palette, innerW, innerH int) {
	var dotsBuf [256]int
	var stepsBuf [256]uint8
	dots, steps := prepareChartCols(m.activity, innerW, innerH, dotsBuf[:], stepsBuf[:])
	for cy := range innerH {
		out.WriteString(pal.frame.left)
		writeChartRow(out, &pal.chart, dots, steps, (innerH-1-cy)*4, cy == innerH-1)
		pal.frame.endRow(out, 0)
	}
}

// writeSparkline writes the first cols columns of a one-row chart w columns
// wide, keeping the window and the peak of all w.
func writeSparkline(b *strings.Builder, pal *palette, vals []float64, w, cols int) {
	var dotsBuf [64]int
	var stepsBuf [64]uint8
	dots, steps := prepareChartCols(vals, w, 1, dotsBuf[:], stepsBuf[:])
	writeChartRow(b, &pal.chart, dots[:cols], steps, 0, true)
}

// meter renders a quantized segment bar with its unlit remainder visible. The
// distance to full is as important as the current level, so the empty track is
// always drawn.
func meter(frac float64, w int, on *styledEntry) string {
	var b strings.Builder
	writeMeter(&b, paletteNow(), frac, w, on)
	return b.String()
}

func writeMeter(b *strings.Builder, pal *palette, frac float64, w int, on *styledEntry) {
	w = max(w, 3)
	filled := int(clamp01(frac)*float64(w) + 0.5)
	if filled > 0 {
		on.writePlain(b, meterFill.of(filled))
	}
	if filled < w {
		pal.text[paletteTrack].writePlain(b, meterTrack.of(w-filled))
	}
}

// The two segment runs a meter draws, at the widest meter there is: the lane
// tiers stop at 12 cells and the budget meter at 10.
var (
	meterFill  = newGlyphRun("▰", 12)
	meterTrack = newGlyphRun("▱", 12)
)

// statusGlyph is the review grid's cell: one column, one meaning.
func statusGlyph(s runner.Status) (string, paletteStyle) {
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

// appendRate appends a tokens-per-second figure compactly. The whole-number
// range ends at 999.5, not 1000, so a figure that rounds to 1000 there prints
// as "1.0k" instead of a unitless "1000" beside the "1.5k" figures past it. A
// positive figure under 0.05 prints "<0.1" rather than "0.0", which reads as a
// measured zero.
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

func clamp01(v float64) float64 {
	if math.IsNaN(v) || v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}
