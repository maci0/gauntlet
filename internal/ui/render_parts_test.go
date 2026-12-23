// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
)

// The dashboard streams every panel into one builder. These read a single part
// of it as a string, for the tests that look at that part alone.

// panelStyle is the library's own border, padding included: the reference the
// panel tests measure the hand-drawn frame against.
var panelStyle = lipgloss.NewStyle().
	Border(lipgloss.NormalBorder()).
	BorderForeground(cBorder).
	Padding(0, 1)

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
		writeSparkline(&row, paletteNow(), vals, w, w)
		return row.String()
	}
	glyphs := chartGlyphTable()
	var b strings.Builder
	b.Grow(h * (w*max(len(glyphs[0][1]), 1) + 1))
	var dotsBuf [256]int
	var stepsBuf [256]uint8
	dots, steps := prepareChartCols(vals, w, h, dotsBuf[:], stepsBuf[:])
	dotH := h * 4
	for cy := range h {
		if cy > 0 {
			b.WriteByte('\n')
		}
		writeChartRow(&b, glyphs, dots, steps, dotH-(cy+1)*4, cy == h-1)
	}
	return b.String()
}

// tailCols is the reference window the chart is measured against: exactly w
// columns carrying the last w values, zero padded on the left, plus their peak,
// floored at 1 so an all-zero series still renders. A sample that is not finite
// or is negative carries as zero and raises no peak: a rate cannot be negative,
// and left in its column an infinite one would draw a full bar at the live edge.
func tailCols(vals []float64, w int) (cols []float64, peak float64) {
	if w <= 0 {
		return nil, 1
	}
	vs := vals[max(len(vals)-w, 0):]
	cols = make([]float64, w)
	for i, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			continue
		}
		cols[w-len(vs)+i] = v
		peak = max(peak, v)
	}
	if peak <= 0 {
		peak = 1
	}
	return cols, peak
}

func fmtRate(v float64) string { return string(appendRate(nil, v)) }

func padBlock(content string, innerW, innerH int) string {
	return strings.Join(paddedLines(content, innerW, innerH), "\n")
}

// fg is the entry that draws in one color.
func fg(c lipgloss.TerminalColor) *styledEntry {
	e := colorEntry(c)
	return &e
}

// heatColor is the color the ramp gives an intensity.
func heatColor(f float64) lipgloss.TerminalColor { return heatSteps[heatIndex(f)] }

// get is the color the label draws in.
func (h *hueMap) get(label string) lipgloss.AdaptiveColor { return hueColors[h.slot(label)] }

func chartGlyphTable() *chartGlyphs { return &paletteNow().chart }

func laneStats(m *model, l *laneState, hue lipgloss.AdaptiveColor, w int, still bool) (string, int, bool) {
	var b strings.Builder
	outW, dropped := m.writeLaneStats(&b, paletteNow(), l, fg(hue), w, still)
	return b.String(), outW, dropped
}

func thinkGlyph(now, last time.Time) string {
	return thinkGlyphStill(now, last, motionStillNow())
}

func (m *model) renderHeader() string {
	var out strings.Builder
	m.writeHeader(&out, paletteNow())
	return out.String()
}

func titleText(write func(*strings.Builder, *palette, int) int, w int) string {
	var b strings.Builder
	write(&b, paletteNow(), w)
	return b.String()
}

func (m *model) activityTitle() string   { return titleText(m.writeActivityTitle, m.w) }
func (m *model) lanesTitle(w int) string { return titleText(m.writeLanesTitle, w) }
func (m *model) gridTitle(w int) string  { return titleText(m.writeGridTitle, w) }
func (m *model) feedTitle(w int) string  { return titleText(m.writeFeedTitle, w) }

// panelRows is one panel's content without its frame or the fill below it.
func panelRows(write func(*strings.Builder, *palette, int, int), w, h int) string {
	bare := *paletteNow()
	bare.frame = frameParts{}
	var out strings.Builder
	write(&out, &bare, w, h)
	return strings.TrimRight(out.String(), " \n")
}

func (m *model) renderLanes(w, h int) string { return panelRows(m.writeLaneRows, w, h) }
func (m *model) renderGrid(w, h int) string  { return panelRows(m.writeGridRows, w, h) }
func (m *model) renderFeed(w, h int) string  { return panelRows(m.writeFeedRows, w, h) }

func (m *model) renderFooter() string {
	var out strings.Builder
	m.writeFooter(&out, paletteNow())
	return out.String()
}
