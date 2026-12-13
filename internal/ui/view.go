// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Everything the dashboard puts on screen: the view, its panels, and the
// helpers that size and clip them. The state it draws and the loop that
// fills it live in ui.go; the two halves share one model type.

package ui

import (
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/rivo/uniseg"

	"github.com/maci0/gauntlet/internal/envx"
	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

// minDashboardW and minDashboardH are the smallest terminal the full
// dashboard holds, stated once: View guards on them and the small-terminal
// fallback names them, so the size the screen asks for and the size it
// accepts cannot drift apart.
const (
	minDashboardW = 60
	minDashboardH = 22
)

func (m *model) View() string {
	if !m.ready {
		// Bubble Tea paints the first frame before the window size arrives, and
		// a blank alternate screen is a screen with nothing on it. The
		// launcher names the wait the same way.
		return "\n  gauntlet is starting…"
	}
	if m.help {
		return m.renderHelp()
	}
	if m.controls != nil && m.controls.open {
		return m.renderControls()
	}
	// Four titled panels cost twelve rows of chrome around their content,
	// the header and footer one each, and the sections never shrink below
	// two activity, one agent, one grid, and three feed rows: twenty-one is
	// the smallest terminal the full view can actually hold. The guard takes
	// one row more than that, and below it the fallback answers what matters
	// instead of a frame with its bottom open.
	if m.w < minDashboardW || m.h < minDashboardH {
		return m.renderMinimal()
	}

	inner := m.w - 4 // panel border and padding
	actH, laneH, gridH, feedH := m.sectionHeights()

	// The five blocks are stacked and left-aligned, and every one of them is
	// exactly m.w cells wide: the header is spread to the pane, and a panel is
	// a frame around an inner width of pane-4. So the join is a concatenation
	// and nothing has to be measured to know how wide the frame is.
	// lipgloss.JoinVertical measured all five blocks to find the width it had
	// been handed and then every row of them again to pad to it, and a profile
	// of a busy frame put a third of its CPU there.
	key := currentProfileKey()
	pal := paletteTableFor(key)
	hues := hueTableFor(key)

	content := max(m.h-1, 1)
	var out strings.Builder
	out.Grow(max(m.h, 1) * (m.w + 128))
	m.writeHeader(&out, &pal)
	out.WriteByte('\n')
	rowsWritten := 1

	// One frame table and one edge for the whole frame: every block below
	// is inner wide, so the table lookup and the edge run were rebuilt
	// four times a frame for the same bytes.
	f := frameTable()
	edge := frameEdge(f, max(inner+2, 1))
	titlePF := pal[paletteTitle]
	writeTitle := func(writeBody func(*strings.Builder) int, fallback func() string) {
		if rowsWritten >= content {
			return
		}
		if titlePF.ok {
			out.WriteString(titlePF.open)
			tw := writeBody(&out)
			out.WriteString(titlePF.reset)
			if gap := m.w - tw; gap > 0 {
				out.WriteString(spaces(gap))
			}
			out.WriteByte('\n')
			rowsWritten++
			return
		}
		titleRow := panelTitleRow(fallback(), inner)
		out.WriteString(titleRow)
		if gap := m.w - cellWidth(titleRow); gap > 0 {
			out.WriteString(spaces(gap))
		}
		out.WriteByte('\n')
		rowsWritten++
	}
	writeTopEdge := func() {
		if rowsWritten < content {
			out.WriteString(f.topStart)
			out.WriteString(edge)
			out.WriteString(f.topEnd)
			out.WriteByte('\n')
			rowsWritten++
		}
	}
	writeBotEdge := func() {
		if rowsWritten < content {
			out.WriteString(f.bottomStart)
			out.WriteString(edge)
			out.WriteString(f.bottomEnd)
			out.WriteByte('\n')
			rowsWritten++
		}
	}

	// Activity panel: streamed straight into out with no intermediate row slice.
	writeTitle(
		func(b *strings.Builder) int { return m.writeActivityTitle(b, key, &pal) },
		m.activityTitle,
	)
	writeTopEdge()
	if rowsWritten < content {
		rowsWritten += writeChartPanelRows(&out, f, m.activity, inner, actH, content-rowsWritten)
	}
	writeBotEdge()

	// Agents (lanes) panel.
	writeTitle(
		func(b *strings.Builder) int { return m.writeLanesTitle(b, &pal, inner) },
		func() string { return m.lanesTitle(inner) },
	)
	writeTopEdge()
	if rowsWritten < content {
		rowsWritten += m.writeLanesPanelRows(&out, f, hues, &pal, inner, laneH, content-rowsWritten)
	}
	writeBotEdge()

	// Reviews grid panel.
	writeTitle(
		func(b *strings.Builder) int { return m.writeGridTitle(b, &pal, inner) },
		func() string { return m.gridTitle(inner) },
	)
	writeTopEdge()
	if rowsWritten < content {
		rowsWritten += m.writeGridPanelRows(&out, f, hues, &pal, inner, gridH, content-rowsWritten)
	}
	writeBotEdge()

	// Feed panel.
	writeTitle(
		func(b *strings.Builder) int { return m.writeFeedTitle(b, &pal, inner) },
		func() string { return m.feedTitle(inner) },
	)
	writeTopEdge()
	if rowsWritten < content {
		rowsWritten += m.writeFeedPanelRows(&out, f, hues, &pal, inner, feedH, content-rowsWritten)
	}
	writeBotEdge()

	// The frame is exactly h rows: the footer owns the last one, and content
	// is padded or cut to fit above it. Letting the body decide the height is
	// how a footer ends up wrapped onto the last content line.
	for rowsWritten < content {
		out.WriteByte('\n')
		rowsWritten++
	}
	m.writeFooter(&out, hues, &pal)
	return out.String()
}

// sectionHeights splits the frame into exact inner heights. Fixed chrome is
// the header, four panel titles, four box borders, and the footer.
func (m *model) sectionHeights() (act, lanes, grid, feed int) {
	chrome := 1 + 4*3 + 1
	free := max(m.h-chrome, 8)
	lanes = clampi(len(m.laneOrd), 1, 8)
	act = clampi(free/5, 3, 8)
	cols := max(m.gridCols(), 1)
	gridRows := (len(m.order) + cols - 1) / cols
	// The grid asks for the rows the reviews fill, and no more when they fit:
	// a panel with room for every name draws no "+N more" cell, and reserving
	// one anyway spends a row the feed could have used. The spare slot is
	// needed only once the budget below is smaller than those rows. Without
	// it the panel is one cell short of the names it holds, and the run's
	// last review goes missing with the count that said so left off the pane.
	grid = clampi(gridRows, 1, max(free-act-lanes-3, 1))
	if len(m.order) > cols*grid {
		grid = clampi(grid+1, 1, max(free-act-lanes-3, 1))
	}
	feed = free - act - lanes - grid
	if feed < 3 {
		take := 3 - feed
		act = max(act-take, 2)
		feed = 3
	}
	// Whatever the four floors still overdraw comes out of the lanes: their
	// panel announces hidden agents, so fewer rows never hides one silently.
	// Without this the overflow runs the feed panel off the pane and leaves
	// its border open.
	if over := act + lanes + grid + feed - free; over > 0 {
		lanes = max(lanes-over, 1)
	}
	return act, lanes, grid, feed
}

// sortedOrder is the review order alphabetically, rebuilt only when a review
// is scheduled. The grid shows it every frame; sorting there would spend the
// frame budget re-deriving a constant. The order is collation, not byte
// order: a project review named in a non-Latin script belongs beside the
// others in the grid, not in a block after every ASCII name.
func (m *model) sortedOrder() []string {
	if m.orderDirty {
		m.sorted = append(m.sorted[:0], m.order...)
		fuzzy.Sort(m.sorted)
		m.orderDirty = false
	}
	return m.sorted
}

func (m *model) gridCols() int {
	cell := m.reviewCellWidth()
	return max((m.w-4)/cell, 1)
}

// reviewCellWidth is the width of one review cell: glyph, space, name, and the
// finish count once any review has one. The longest name is measured in
// terminal cells, not bytes or runes, so a non-ASCII name budgets the space it
// will actually occupy. Names are fixed for the life of a run, so each is
// segmented once. The finish count widens every cell alike: the largest count
// is tracked on the model as reviews finish, so the scan below reads the
// longest name once and never re-reads every review to find it each frame.
// m.maxRuns changes only in EvReviewEnd (ui.go increments r.runs there), which
// keeps it fresh wherever reviewCellWidth is read.
func (m *model) reviewCellWidth() int {
	// cellMax holds the widest measured name, so a frame after the first
	// pays no scan over m.order (called twice per frame: sectionHeights
	// via gridCols and renderGrid). Names never change, so a cached entry
	// may only widen it; a name added between calls is measured below.
	longest := max(m.cellMax, 8)
	// Names only append to order, so everything below cellMeasured is
	// already in cellWidths and only the tail can be new. Resuming there
	// gives the same widths as re-checking each cached name, without a
	// map lookup per name per frame.
	for _, n := range m.order[min(m.cellMeasured, len(m.order)):] {
		if _, ok := m.cellWidths[n]; ok {
			continue
		}
		short := reviewShort(n)
		var w int
		if visibleASCII(short) {
			w = len(short)
		} else {
			w = uniseg.StringWidth(short)
		}
		if m.cellWidths == nil {
			m.cellWidths = map[string]int{}
		}
		m.cellWidths[n] = w
		longest = max(longest, w)
	}
	m.cellMeasured = len(m.order)
	m.cellMax = longest
	// The finish count after the name, " ×N", widens every cell alike so the
	// columns stay aligned and no name is cut to make room for it.
	most := m.maxRuns
	if most > 0 {
		// itoa's digits are fmt.Sprint's for a non-negative count, and
		// most > 0 here: len without the formatter per frame.
		longest += len(itoa(most)) + 2 // " ×" then the digits
	}
	return min(longest+4, 26)
}

func (m *model) renderHeader() string {
	pal := paletteTableFor(currentProfileKey())
	var out strings.Builder
	out.Grow(max(m.w+128, 192))
	m.writeHeader(&out, &pal)
	return out.String()
}

func (m *model) writeHeader(out *strings.Builder, pal *[paletteStyleCount]plainFormat) {
	elapsed := m.now.Sub(m.cfg.Started)
	var modeBuf [24]byte
	var modeBytes []byte
	modeStr := "sequential"
	if m.cfg.StackedPRs {
		modeStr = "stacked PRs"
	} else if len(m.cfg.Dirs) > 1 {
		modeStr = "per-directory workers"
	} else if jobs, known := m.controls.workerCount(); known {
		switch {
		case jobs == 1:
			if len(m.controls.snapshot.Workers) != 0 || m.cfg.Jobs > 1 {
				modeStr = "1 worker"
			}
		default:
			modeBytes = append(strconv.AppendInt(modeBuf[:0], int64(jobs), 10), " workers"...)
		}
	} else if m.cfg.Jobs > 1 {
		modeBytes = append(strconv.AppendInt(modeBuf[:0], int64(m.cfg.Jobs), 10), "×lane"...)
	}

	var loopBuf [24]byte
	loopBytes := strconv.AppendInt(append(loopBuf[:0], "loop "...), int64(m.loop), 10)
	var durBuf [32]byte
	durBytes := humanize.AppendDuration(durBuf[:0], elapsed)
	stateTxt, stateStyle := m.stateLabel()
	rightW := len(loopBytes) + 2 + len(durBytes) + 2 + cellWidth(stateTxt)

	wm := wordmark()
	leftW := cellWidth(wm)
	if m.w-leftW-rightW < 1 {
		out.WriteString(clip(wm, m.w))
		return
	}

	// The right side is orientation: the loop, the elapsed time, and the run
	// state. Dim chrome yields to it piece by piece, so a narrow terminal
	// loses the version or the run id before it loses where the run stands.
	out.WriteString(wm)

	verW := 1 + cellWidth(m.cfg.Version)
	if headerPieceFits(m.w, leftW, verW, rightW) {
		out.WriteString("  ")
		writePalettePartsWith(out, pal, paletteDim, "v", m.cfg.Version)
		leftW += 2 + verW
	}
	runIDW := cellWidth(m.cfg.RunID)
	if headerPieceFits(m.w, leftW, runIDW, rightW) {
		out.WriteString("  ")
		writePaletteWith(out, pal, paletteDim, m.cfg.RunID)
		leftW += 2 + runIDW
	}
	var modeW int
	if modeBytes != nil {
		// "N workers" is pure ASCII; "N×lane" has one 2-byte '×' (1 cell).
		modeW = len(modeBytes)
		if len(modeBytes) >= 6 && modeBytes[len(modeBytes)-5] == 0x97 { // '×'
			modeW--
		}
	} else {
		modeW = len(modeStr)
	}
	if headerPieceFits(m.w, leftW, modeW, rightW) {
		out.WriteString("  ")
		if modeBytes != nil {
			writePaletteBytesWith(out, pal, paletteInfo, modeBytes)
		} else {
			writePaletteWith(out, pal, paletteInfo, modeStr)
		}
		leftW += 2 + modeW
	}

	// The tree being reviewed, as a path rather than a basename: several
	// checkouts of one project share a basename, and a run is not the same run
	// in each of them. It takes the room the rest of the header leaves, and no
	// more: when there is none, it goes rather than pushing the state off the
	// line.
	if len(m.cfg.Dirs) == 1 {
		room := m.w - leftW - rightW - 4
		if room >= 4 {
			piece := dirLabel(m.cfg.Dirs[0], room)
			out.WriteString("  ")
			writePaletteWith(out, pal, paletteDim, piece)
			leftW += 2 + cellWidthUpTo(piece, room)
		}
	} else {
		var dirBuf [24]byte
		dirBytes := append(strconv.AppendInt(dirBuf[:0], int64(len(m.cfg.Dirs)), 10), " dirs"...)
		if headerPieceFits(m.w, leftW, len(dirBytes), rightW) {
			out.WriteString("  ")
			writePaletteBytesWith(out, pal, paletteDim, dirBytes)
			leftW += 2 + len(dirBytes)
		}
	}

	if gap := m.w - leftW - rightW; gap > 0 {
		out.WriteString(spaces(gap))
	}
	writePaletteBytesWith(out, pal, paletteDim, loopBytes)
	out.WriteString("  ")
	writePaletteBytesWith(out, pal, paletteValue, durBytes)
	out.WriteString("  ")
	writePaletteWith(out, pal, stateStyle, stateTxt)
}

// stateLabel names the run's phase for the header and the small-terminal
// fallback, so both views tell the run's state the same way.
func (m *model) stateLabel() (string, paletteStyle) {
	switch {
	case m.rerunArmed:
		// A finished run is the ordinary case: the same command, again. A run
		// that is still going stops on the way there, and the header says so
		// before y is pressed.
		if m.done {
			return "● RUN THIS AGAIN?", paletteWarn
		}
		return "● STOP AND RUN AGAIN?", paletteWarn
	case m.quitArmed:
		// "again" is the word the state was missing: the key that set it is
		// the one that has to be pressed a second time, which the launcher's
		// own armed line says in as many words.
		return "● q AGAIN TO STOP", paletteBad
	case m.deadMsg != "":
		// A press with no handler (r on a run that cannot rerun): the
		// answer lives on the header for one keystroke, next to the
		// state it changes nothing about.
		return "● " + m.deadMsg, paletteWarn
	case m.done:
		return "● DONE", paletteDim
	case m.finishing:
		return "● FINISHING", paletteWarn
	case m.reloading:
		return "● RELOADING", paletteInfo
	case m.paused:
		return "‖ FEED PAUSED", paletteWarn
	case len(m.cfg.Dirs) < 2 && m.controls.globalPaused():
		return "‖ RUN PAUSED", paletteWarn
	default:
		return "● RUNNING", paletteOK
	}
}

// logKind classifies runner narration for the feed filter. Failures and the
// "how to land it" hint after a conflict have to survive the narrowed feed, or
// the lines a reader narrowed the feed to see disappear.
func logKind(text string) normalize.Kind {
	switch {
	case strings.HasPrefix(text, "MERGE CONFLICT"),
		strings.HasPrefix(text, "MERGE FAILED"),
		strings.HasPrefix(text, "FAILED"),
		strings.HasPrefix(text, "TIMEOUT"),
		strings.HasPrefix(text, "OVER BUDGET"),
		strings.HasPrefix(text, "LOST OUTPUT"),
		strings.HasPrefix(text, "STACK STOPPED"),
		strings.HasPrefix(text, "Cannot "),
		strings.HasPrefix(text, "Not merging"),
		strings.HasPrefix(text, "Interrupted"),
		strings.HasPrefix(text, "Warning:"),
		strings.HasPrefix(text, "Conflict step"),
		strings.HasPrefix(text, "To land it"),
		// The commit and push steps carry their verdict mid-line
		// ("commit+push step FAILED (codex), exit 1"; a pushed review
		// names its own review, "Push after <review>-review failed"),
		// so the prefix arms above never see them.
		strings.Contains(text, "FAILED"),
		strings.Contains(text, " failed"),
		// Budget and usage gates stop the run from starting more
		// reviews: "Runtime budget exhausted, finishing up", "Usage
		// probe failed, ignoring the usage limit", "Usage at … at or
		// past the … limit". Each names a reason the run ends early,
		// which is what a narrowed feed exists to keep.
		strings.Contains(text, " budget exhausted"),
		strings.HasPrefix(text, "Usage probe failed"),
		strings.HasPrefix(text, "Usage at "),
		// A conflict or upstream merge that could not land is kept
		// with its branch named, so a human can land it by hand.
		strings.HasPrefix(text, "Keeping the "),
		strings.HasSuffix(text, " failed"):
		return normalize.Error
	}
	return normalize.Plain
}

func (m *model) activityTitle() string {
	key := currentProfileKey()
	pal := paletteTableFor(key)
	var b strings.Builder
	b.Grow(96)
	m.writeActivityTitle(&b, key, &pal)
	return b.String()
}

func (m *model) writeActivityTitle(b *strings.Builder, key profileKey, pal *[paletteStyleCount]plainFormat) int {
	// The current-value marker at the live edge is the eye anchor. A rate of
	// zero is a measurement; no samples yet is not, and the two must not look
	// the same. A run that has printed and then gone quiet has the former, so
	// the marker has to stop saying n/a the moment the first line lands: a
	// silent chart under a run that is visibly working is the one reading
	// that cannot be reconciled with the feed beside it, and n/a is a claim
	// that nothing was ever measured.
	var valBuf [40]byte
	marker := append(valBuf[:0], "◆ "...)
	valStart := len(marker)
	cur := 0.0
	if m.outputSeen {
		if len(m.activity) > 0 {
			cur = m.activity[len(m.activity)-1]
			if cur <= 0 {
				marker = append(marker, '0')
			} else {
				marker = appendRate(marker, cur)
			}
		} else {
			// Output has arrived and the sampler has not filled a slot yet:
			// the run a frame old, or one whose first second held no line.
			// Zero is the honest reading for both, and the empty chart below
			// already says no history has been drawn.
			marker = append(marker, '0')
		}
	} else {
		marker = append(marker, "n/a"...)
	}
	// The live-edge marker is text, so a resting or idle chart shows it dim
	// but legible; only a real measurement rides the heat ramp. Any active rate
	// clears the 4.5:1 text floor (WCAG 1.4.3), starting at teal rather than
	// the unlit track tone.
	var fg lipgloss.TerminalColor = cDim
	if cur > 0 {
		fg = heatColor(clamp01(cur / activityRateFull))
		if fg == cTrack {
			fg = cTeal
		}
	}
	b.WriteString("ACTIVITY ")
	writePaletteWith(b, pal, paletteDim, "agent lines/s")
	b.WriteString("  ")
	writePlainBoldBytes(b, key, fg, marker)
	// "ACTIVITY " (9) + "agent lines/s" (13) + "  " (2) + "◆ " (2 cells) + ASCII value
	return 9 + 13 + 2 + 2 + (len(marker) - valStart)
}

// lanesTitle names the limit the lane meters are drawn against.
//
// A meter's unlit remainder says a lane has most of its budget left, and the
// elapsed column beside it says how long it has been running, but the limit
// itself is stated nowhere else: the same timeout is what produces the timeout
// glyph in the grid and the timeout count in the tally, so a review that looks
// a third full is a reading only the reader can place against a number they
// cannot see (SC 1.1.1). A run with no timeout draws no meter, so it gets no
// segment either, and a panel that names a limit nothing is measured against
// is a claim the screen cannot back.
func (m *model) lanesTitle(w int) string {
	if m.cfg.Timeout <= 0 {
		return "AGENTS"
	}
	pal := paletteTableFor(currentProfileKey())
	var b strings.Builder
	b.Grow(64)
	m.writeLanesTitle(&b, &pal, w)
	return b.String()
}

func (m *model) writeLanesTitle(b *strings.Builder, pal *[paletteStyleCount]plainFormat, w int) int {
	if m.cfg.Timeout <= 0 {
		b.WriteString("AGENTS")
		return len("AGENTS")
	}
	var durBuf [40]byte
	seg := humanize.AppendDuration(append(durBuf[:0], "timeout "...), m.cfg.Timeout)
	if len("AGENTS")+2+len(seg) <= w {
		b.WriteString("AGENTS  ")
		writePaletteBytesWith(b, pal, paletteDim, seg)
		return len("AGENTS") + 2 + len(seg)
	}
	if len("AGENTS")+3 <= w {
		b.WriteString("AGENTS  ")
		writePaletteWith(b, pal, paletteFaint, "…")
		return len("AGENTS") + 3
	}
	b.WriteString("AGENTS")
	return len("AGENTS")
}

func laneColumns(w, dirs int) (nameW, revW, meterW, elapsedW, statsW int) {
	nameW = 16
	if dirs > 1 {
		nameW = 24
	}
	revW = 20
	meterW = 12
	elapsedW, statsW = 7, 52
	if w < 90 {
		revW = 14
		meterW = 8
		if dirs == 1 {
			nameW = 12
		}
	}
	if w < 74 {
		// The narrowest tier gives the fixed columns room for the counters,
		// which are what the panel is read for. The meter is the first thing
		// to lose width: it reads from its own length, so a shorter one is
		// still a correct meter, just a smaller one.
		nameW, revW, meterW, elapsedW, statsW = 10, 12, 6, 5, 0
	}
	return nameW, revW, meterW, elapsedW, statsW
}

func (m *model) writeLaneBody(out *strings.Builder, l *laneState, cleanLabel string, hueEntry *styledEntry, pal *[paletteStyleCount]plainFormat, nameW, revW, meterW, elapsedW, prefixW, statW, statCol, w int, timeoutSecs float64, still bool, durBuf, doneBuf []byte) int {
	if l.labelASCII && len(cleanLabel) <= nameW {
		writeStyledEntryPlain(out, hueEntry, cleanLabel)
		if gap := nameW - len(cleanLabel); gap > 0 {
			out.WriteString(spaces(gap))
		}
	} else {
		trimmedLabel := trim(cleanLabel, nameW)
		labelW := cellWidthUpTo(trimmedLabel, nameW)
		writeStyledEntry(out, hueEntry, trimmedLabel)
		if gap := nameW - labelW; gap > 0 {
			out.WriteString(spaces(gap))
		}
	}
	out.WriteByte(' ')

	if l.review != "" {
		// Elapsed since the lane started is read twice below (the meter
		// fraction and the elapsed column) and is the same duration
		// both times: m.now is fixed for the frame.
		elapsed := m.now.Sub(l.start)
		frac := 0.0
		if m.cfg.Timeout > 0 {
			frac = elapsed.Seconds() / timeoutSecs
		}
		name := reviewShort(l.review)
		if l.attempt > 1 {
			// A retry looks like a restart otherwise: same review, same
			// lane, clock back to zero.
			name = name + " ↻" + itoa(l.attempt)
		}
		if visibleASCII(name) && len(name) <= revW {
			writePalettePlain(out, pal, paletteValue, name)
			if gap := revW - len(name); gap > 0 {
				out.WriteString(spaces(gap))
			}
		} else {
			trimmedRev := trim(name, revW)
			revTextW := cellWidthUpTo(trimmedRev, revW)
			writePaletteWith(out, pal, paletteValue, trimmedRev)
			if gap := revW - revTextW; gap > 0 {
				out.WriteString(spaces(gap))
			}
		}
		out.WriteByte(' ')
		writeMeterEntry(out, pal, frac, meterW, hueEntry)
		out.WriteByte(' ')
		durBytes := humanize.AppendDuration(durBuf[:0], elapsed)
		if len(durBytes) <= elapsedW {
			writePaletteBytesPlain(out, pal, paletteDim, durBytes)
			if gap := elapsedW - len(durBytes); gap > 0 {
				out.WriteString(spaces(gap))
			}
		} else {
			dur := trim(string(durBytes), elapsedW)
			durW := cellWidthUpTo(dur, elapsedW)
			writePaletteWith(out, pal, paletteDim, dur)
			if gap := elapsedW - durW; gap > 0 {
				out.WriteString(spaces(gap))
			}
		}
	} else {
		writePalettePlain(out, pal, paletteDim, "idle")
		if gap := revW - 4; gap > 0 {
			out.WriteString(spaces(gap))
		}
		out.WriteByte(' ')
		writePalettePlain(out, pal, paletteTrack, meterTrackRun(meterW))
		out.WriteByte(' ')
		out.WriteString(spaces(elapsedW))
	}
	out.WriteString("  ")

	rowW := prefixW
	doneBytes := strconv.AppendInt(doneBuf[:0], int64(l.done), 10)
	if len(doneBytes)+len(" done") <= statW {
		statLineW, dropped := writeLaneStats(out, m, l, hueEntry, pal, statW, still, doneBytes)
		if gap := statCol - statLineW; gap > 0 {
			out.WriteString(spaces(gap))
		}
		rowW += max(statLineW, statCol)
		if !dropped {
			if sparkW := statW - statCol; sparkW > 4 {
				rem := w - rowW
				if rem >= 2 {
					out.WriteString("  ")
					rowW += 2
					rem -= 2
					if cols := min(sparkW, rem); cols > 0 {
						writeChart1Limit(out, l.lines, sparkW, cols)
						rowW += cols
					}
				} else if rem == 1 {
					out.WriteByte(' ')
					rowW++
				}
			}
		}
	}
	return rowW
}

// writeLanesPanelRows writes up to min(innerH, maxRows) framed lane rows
// directly into out, each terminated by '\n', avoiding intermediate row
// strings and slice allocations on every dashboard frame.
func (m *model) writeLanesPanelRows(out *strings.Builder, f *frameParts, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat, innerW, innerH, maxRows int) int {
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
	nameW, revW, meterW, elapsedW, statsW := laneColumns(innerW, len(m.cfg.Dirs))
	// A lane that does not fit is announced, not dropped: an agent missing
	// from the panel reads as one that is not running.
	//
	// The marker occupies one of the innerH rows, so what stays hidden is
	// everything past the rows actually drawn -- renderGrid does the same
	// arithmetic for its own "+N more" cell and says so.
	maxLaneRows := innerH
	if len(m.laneOrd) > maxLaneRows {
		maxLaneRows = innerH - 1
	}
	hiddenLanes := max(len(m.laneOrd)-maxLaneRows, 0)
	// The timeout seconds are frame-constant (cfg never mutates): hoisted
	// verbatim so each busy lane pays one division, not one per lane.
	timeoutSecs := m.cfg.Timeout.Seconds()
	// The still answer is frame-constant too (environment plus session
	// override, read once per frame): thinkGlyph would re-read three env
	// vars per lane that carries a reasoning share.
	still := motionStillNow()
	prefixW := nameW + 1 + (revW + 1 + max(meterW, 3) + 1 + elapsedW) + 2
	statW := innerW - prefixW - 2
	statCol := min(statsW, max(statW, 0))
	var durBuf [32]byte
	var doneBuf [32]byte
	var scratch strings.Builder
	written := 0
	for _, label := range m.laneOrd {
		if written >= maxLaneRows || written >= limit {
			break
		}
		l := m.lanes[label]
		hueEntry := &hues.hues[m.hues.slot(label)]
		cleanLabel := l.label
		if l.labelRaw != label {
			cleanLabel = normalize.Sanitize(label)
			l.label, l.labelRaw, l.labelASCII = cleanLabel, label, visibleASCII(cleanLabel)
		}
		if prefixW <= innerW && !hasTabOrNewline(l.review) {
			out.WriteString(f.left)
			rowW := m.writeLaneBody(out, l, cleanLabel, hueEntry, pal, nameW, revW, meterW, elapsedW, prefixW, statW, statCol, innerW, timeoutSecs, still, durBuf[:0], doneBuf[:0])
			if gap := innerW - rowW; gap > 0 {
				out.WriteString(spaces(gap))
			}
			out.WriteString(f.right)
			out.WriteByte('\n')
		} else {
			scratch.Reset()
			m.writeLaneBody(&scratch, l, cleanLabel, hueEntry, pal, nameW, revW, meterW, elapsedW, prefixW, statW, statCol, max(innerW, prefixW), timeoutSecs, still, durBuf[:0], doneBuf[:0])
			writeClippedFrameRow(out, f, scratch.String(), innerW)
		}
		written++
	}
	if hiddenLanes > 0 && written < limit {
		moreBytes := append(strconv.AppendInt(append(doneBuf[:0], '+'), int64(hiddenLanes), 10), " more agents"...)
		out.WriteString(f.left)
		if len(moreBytes) <= innerW {
			writePaletteBytesPlain(out, pal, paletteFaint, moreBytes)
			if gap := innerW - len(moreBytes); gap > 0 {
				out.WriteString(spaces(gap))
			}
		} else {
			writePaletteBytesPlain(out, pal, paletteFaint, moreBytes[:innerW])
		}
		out.WriteString(f.right)
		out.WriteByte('\n')
		written++
	}
	if rem := limit - written; rem > 0 {
		blankPad := spaces(innerW)
		for range rem {
			writeFrameRow(out, f, blankPad, 0)
			out.WriteByte('\n')
		}
	}
	return limit
}

// renderLanes draws one row per agent: what it is doing, how long it has been
// doing it, and its recent output rate. Columns are fixed so the eye learns
// where each number lives.
func (m *model) renderLanes(w, h int) string {
	if h <= 0 {
		return ""
	}
	key := currentProfileKey()
	pal := paletteTableFor(key)
	hues := hueTableFor(key)
	nameW, revW, meterW, elapsedW, statsW := laneColumns(w, len(m.cfg.Dirs))
	maxLaneRows := h
	if len(m.laneOrd) > maxLaneRows {
		maxLaneRows = h - 1
	}
	hiddenLanes := max(len(m.laneOrd)-maxLaneRows, 0)
	timeoutSecs := m.cfg.Timeout.Seconds()
	still := motionStillNow()
	prefixW := nameW + 1 + (revW + 1 + max(meterW, 3) + 1 + elapsedW) + 2
	statW := w - prefixW - 2
	statCol := min(statsW, max(statW, 0))
	var out strings.Builder
	out.Grow(min(len(m.laneOrd)+1, h) * (max(w, 64) + 128))
	var durBuf [32]byte
	var doneBuf [32]byte
	var scratch strings.Builder
	written := 0
	for _, label := range m.laneOrd {
		if written >= maxLaneRows {
			break
		}
		if written > 0 {
			out.WriteByte('\n')
		}
		l := m.lanes[label]
		hueEntry := &hues.hues[m.hues.slot(label)]
		cleanLabel := l.label
		if l.labelRaw != label {
			cleanLabel = normalize.Sanitize(label)
			l.label, l.labelRaw, l.labelASCII = cleanLabel, label, visibleASCII(cleanLabel)
		}
		if w > 0 {
			if prefixW <= w {
				m.writeLaneBody(&out, l, cleanLabel, hueEntry, &pal, nameW, revW, meterW, elapsedW, prefixW, statW, statCol, w, timeoutSecs, still, durBuf[:0], doneBuf[:0])
			} else {
				scratch.Reset()
				m.writeLaneBody(&scratch, l, cleanLabel, hueEntry, &pal, nameW, revW, meterW, elapsedW, prefixW, statW, statCol, prefixW, timeoutSecs, still, durBuf[:0], doneBuf[:0])
				writeClipNarrowW(&out, scratch.String(), w)
			}
		}
		written++
	}
	if hiddenLanes > 0 {
		if written > 0 {
			out.WriteByte('\n')
		}
		if w > 0 {
			moreBytes := append(strconv.AppendInt(append(doneBuf[:0], '+'), int64(hiddenLanes), 10), " more agents"...)
			if len(moreBytes) > w {
				moreBytes = moreBytes[:w]
			}
			writePaletteBytesPlain(&out, &pal, paletteFaint, moreBytes)
		}
	}
	return out.String()
}

// laneStats is one lane's counters, most important first: what finished, what
// broke, what it cost, then the measured rate, then the reasoning share. A
// segment that does not fit is left out whole, and dropped says so, because a
// count cut to a few digits is a false reading rather than a missing one.
func laneStats(m *model, l *laneState, hue lipgloss.AdaptiveColor, w int, still bool) (string, int, bool) {
	key := currentProfileKey()
	pal := paletteTableFor(key)
	var b strings.Builder
	b.Grow(160)
	var doneBuf [24]byte
	hueEntry := adaptiveStyledEntryFor(key, hue)
	outW, dropped := writeLaneStats(&b, m, l, &hueEntry, &pal, w, still, strconv.AppendInt(doneBuf[:0], int64(l.done), 10))
	return b.String(), outW, dropped
}

func writeLaneStats(b *strings.Builder, m *model, l *laneState, hueEntry *styledEntry, pal *[paletteStyleCount]plainFormat, w int, still bool, doneBytes []byte) (int, bool) {
	failStyle := paletteDim
	if l.failed > 0 {
		failStyle = paletteBad
	}
	writePaletteBytesPlain(b, pal, paletteValue, doneBytes)
	writePalettePlain(b, pal, paletteDim, " done")
	outW := len(doneBytes) + len(" done")

	var numBuf [40]byte
	failBytes := strconv.AppendInt(numBuf[:0], int64(l.failed), 10)
	failW := len(failBytes) + len(" fail")
	if outW+2+failW > w {
		return outW, true
	}
	b.WriteString("  ")
	writePaletteBytesPlain(b, pal, failStyle, failBytes)
	writePalettePlain(b, pal, paletteDim, " fail")
	outW += 2 + failW

	// A count is shown once one was reported, by the finished reviews or by
	// the running one. An agent that reports only at the end of a turn has
	// reported nothing until then, and a zero read mid-run is taken for a
	// measurement of nothing.
	if l.tokens > 0 || l.liveReported {
		tokBytes := humanize.AppendCount(numBuf[:0], boundedToken(l.tokens, l.liveTokens))
		segW := len(tokBytes) + len(" tok")
		if outW+2+segW > w {
			return outW, true
		}
		b.WriteString("  ")
		writePaletteBytesPlain(b, pal, paletteDim, tokBytes)
		writePalettePlain(b, pal, paletteDim, " tok")
		outW += 2 + segW
	}
	if l.tokenRate > 0 {
		rb := append(appendRate(numBuf[:0], l.tokenRate), "/s"...)
		segW := len(rb)
		if outW+2+segW > w {
			return outW, true
		}
		b.WriteString("  ")
		writeStyledEntryBytesPlain(b, hueEntry, rb)
		outW += 2 + segW
	}
	// The sparkline drawn past these counters is the lane's output rate as a
	// shape. The figure here is the same reading in text, so the trace is not
	// the only way to take it (SC 1.1.1). It sits below the token rate because
	// it is the one of the two the counters can be read without, and above
	// the reasoning share, which is a share of a total rather than a rate.
	if l.lineRate > 0 {
		lb := append(appendRate(numBuf[:0], l.lineRate), " lines/s"...)
		segW := len(lb)
		if outW+2+segW > w {
			return outW, true
		}
		b.WriteString("  ")
		writePaletteBytesPlain(b, pal, paletteDim, lb)
		outW += 2 + segW
	}
	// Reasoning: the share of output the model spent before writing anything,
	// and a marker while it is still spending it. It is drawn subordinate to
	// the counters, so it is the first one a narrow pane gives up.
	if t := boundedToken(l.thinkTokens, l.liveThinking); t > 0 {
		glyph := thinkGlyphStill(m.now, l.lastThinkAt, still)
		tb := append(numBuf[:0], glyph...)
		tb = append(tb, ' ')
		cntStart := len(tb)
		tb = humanize.AppendCount(tb, t)
		segW := 1 + 1 + (len(tb) - cntStart) // 1-cell glyph + space + ASCII count
		if outW+2+segW > w {
			return outW, true
		}
		b.WriteString("  ")
		writePaletteBytesPlain(b, pal, paletteThink, tb)
		outW += 2 + segW
	}
	return outW, false
}

// thinkingStill is how long after the last growth in reasoning the glyph stops
// turning, and thinkingFrame is how fast it turns while it does. Long enough
// that a pause between tokens does not stop it, short enough that a finished
// thought does.
const (
	thinkingStill = 3 * time.Second
	// 500ms (at most 2 glyph changes a second, one full turn every 2s)
	// stays well under the 3-flashes-a-second seizure floor (SC 2.3.1)
	// and reads as turning without strobing; 200ms turned at 5fps.
	thinkingFrame = 500 * time.Millisecond
)

// motionStill is the frame a frozen reasoning glyph holds: mid-turn, from the
// same set the animation uses, so "thinking now" stays readable without
// anything moving.
const motionStill = "◐"

// thinkingFrames is thinkGlyph's turning set, fixed: building the slice
// literal per call allocated it on every glyph draw.
var thinkingFrames = []string{"◐", "◓", "◑", "◒"}

// feedMarkError is the one-cell character prefixed to an error feed line and
// the word the help overlay names it by. It was styled "!" inline at one call
// site and spelled as a bare "!" in the overlay, so a rename of one left the
// other saying a mark the screen no longer draws (SC 1.4.1: the error state
// is carried by this glyph plus its hue, and the glyph in words is what a
// reader who cannot rely on hue alone reads).
const feedMarkError = "!"

// The names the motion accommodation is read from, in the order they are
// consulted. Project-specific first: it is the one a user of this tool sets
// deliberately, and an explicit false there has to be able to overrule a
// REDUCED_MOTION inherited from a desktop session. The same order gives
// NO_MOTION its explicit false over REDUCED_MOTION.
const (
	envNoAnimation   = "GAUNTLET_NO_ANIMATION"
	envNoMotion      = "NO_MOTION"
	envReducedMotion = "REDUCED_MOTION"
)

// motionOff reports whether the run asked for a still screen. Terminals have
// no prefers-reduced-motion, so the accommodation is GAUNTLET_NO_ANIMATION,
// NO_MOTION, or REDUCED_MOTION: anything but empty, "0", "false", "no", or
// "off" (case and surrounding space ignored, per envx.On below) freezes the
// dashboard's one animated glyph, whose cycling otherwise starts
// on its own and outlives three seconds of reasoning (WCAG 2.2.2: such motion
// must be stoppable). The m key in ui.go toggles a session override on top, so
// a keyboard user who meets the moving screen can stop it from the screen
// that is moving (SC 2.2.2 Pause, Stop, Hide). The variables are read on
// every call, not once at startup: redrawEvery re-reads them each tick, so
// one exported after launch still takes effect on the next tick.
//
// The values that mean off come from envx, the same reader the color-force
// variables go through: the list is stated once in docs/CLI.md, and a second
// copy here is one that answers differently the moment one of them is edited.
// motionEnvs is the read order motionOff consults, fixed for the process
// life: building the slice per call allocated it on every tick lookup.
var motionEnvs = [3]string{envNoAnimation, envNoMotion, envReducedMotion}

// envNoTUI is the opt-out for the alternate-screen interfaces. A screen
// reader reads a terminal linearly: a repainted alt-screen grid is a stream
// of re-announced fragments, not a document the reader can move through, so
// the caller refuses the dashboard and the picker when it is set and names
// the plain path instead (SC 1.3.1, 4.1.3). It follows the motion variables'
// rule: anything but empty, "0", "false", "no", or "off" turns painting off.
const envNoTUI = "GAUNTLET_TUI"

// NoTUI reports whether the operator asked for no alternate-screen painting.
func NoTUI() bool {
	return envx.On(os.Getenv(envNoTUI))
}

func motionOff() bool {
	// Resolve is the documented precedence: the first non-blank name
	// decides, so an explicit false in GAUNTLET_NO_ANIMATION outranks an
	// ambient REDUCED_MOTION, and an explicit false in NO_MOTION outranks
	// REDUCED_MOTION. A blank value states nothing and defers, as an unset
	// variable in a template does.
	var values [len(motionEnvs)]string
	for i, env := range motionEnvs {
		values[i], _ = os.LookupEnv(env)
	}
	on, _ := envx.Resolve(values[:]...)
	return on
}

// motionHelpLine is the help overlay's one line on the motion accommodation.
// The dashboard repaints itself ten times a second and one glyph turns while
// an agent is reasoning. The overlay is the one place a reader on a moving
// screen looks for the way to stop it, and a variable named nowhere on that
// screen is a barrier they cannot find (SC 2.2.2 Pause, Stop, Hide; SC 2.3.3).
// It says which state the run is in, so a reader who already set it is
// answered rather than told to set it again. The m key is named first: it
// stops the motion from the screen that is moving, which is the one route a
// reader who met the motion without exporting anything can take.
func motionHelpLine() string {
	if still := motionStillNow(); still {
		return renderPalette(paletteDim, "  motion: still (m toggles it; the screen stops repainting)")
	}
	return renderPalette(paletteDim, "  motion: m toggles a still screen; GAUNTLET_NO_ANIMATION=1 also stops the repainting ten times a second")
}

// motionStillOverride is the m key's session answer: it only ever holds
// true, so the still answer reads motionOff() || override and a later
// environment change is never masked by a stale session answer. Atomic:
// bubbletea runs Update (the m key, which writes it) and View (which
// reads it) as separate goroutines' work, and two dashboard models can
// share the process, so a plain bool raced between the key handler and
// the renderer.
var motionStillOverride atomic.Bool

// motionStillNow is motionOff with the session override applied, read by
// the glyph and by redrawEvery alike.
func motionStillNow() bool {
	return motionOff() || motionStillOverride.Load()
}

// toggleMotionStill sets the session override and reports the new state.
// It only ever turns motion off: turning it back on is the environment's
// answer again, and a second press clears the override rather than forcing
// motion on a run whose shell asked for a still screen.
func toggleMotionStill() bool {
	if motionStillNow() {
		motionStillOverride.Store(false)
		return motionOff()
	}
	motionStillOverride.Store(true)
	return true
}

// thinkGlyph animates only while reasoning is actively growing: a still glyph
// means the agent thought earlier, a turning one means it is thinking now.
// Under any of the variables motionOff reads, the turning glyph holds one
// frame instead, so the state it carries survives the freeze.
func thinkGlyph(now, last time.Time) string {
	return thinkGlyphStill(now, last, motionStillNow())
}

// thinkGlyphStill is thinkGlyph with the frame-constant still answer as a
// parameter, so a frame drawing one glyph per lane reads the environment
// (three LookupEnv calls) once, not once per lane. The answer is m.now's
// frame's, which renderLanes holds verbatim.
func thinkGlyphStill(now, last time.Time, still bool) string {
	if last.IsZero() || now.IsZero() || now.Before(last) || now.Sub(last) > thinkingStill {
		return "◌"
	}
	if still {
		return motionStill
	}
	// UnixNano is negative before 1970, and Go's remainder keeps the
	// dividend's sign, so a pre-epoch now would index frames at -1 and panic.
	// It also wraps outside 1678-2262 onto an in-range instant's count,
	// so a clock there (a stepped wall clock, a test double) would turn
	// at the wrapped instant's phase, a full cycle out of step with the
	// instants around it. Fold seconds and the in-second remainder
	// separately instead: both stay in range at every representable
	// time, and the sum of their frame counts is the frame index the
	// unwrapped nanosecond count gives wherever UnixNano is exact.
	n := len(thinkingFrames)
	frame := int64(thinkingFrame)
	i := (now.Unix()%int64(n)*int64(time.Second) + int64(now.Nanosecond())) / frame % int64(n)
	if i < 0 {
		i += int64(n)
	}
	return thinkingFrames[i]
}

// otherCount is how many reviews ended in a status this build does not name.
// The tally is keyed by the raw status string, so a status a newer binary
// invented (a run continued across a hot reload) sits in a key nothing reads
// and the row reads as a clean sweep of fewer reviews than ran. An empty
// status never reaches the tally (apply skips it), so it is not one here.
func (m *model) otherCount() int {
	n := 0
	for status, c := range m.counts {
		if c <= 0 {
			continue
		}
		switch runner.Status(status) {
		case runner.StatusOK, runner.StatusFail, runner.StatusTimeout,
			runner.StatusSkipped, runner.StatusInterrupted, runner.StatusConflict:
		default:
			n += c
		}
	}
	return n
}

func (m *model) gridTitle(w int) string {
	pal := paletteTableFor(currentProfileKey())
	var b strings.Builder
	b.Grow(192)
	m.writeGridTitle(&b, &pal, w)
	return b.String()
}

func (m *model) writeGridTitle(b *strings.Builder, pal *[paletteStyleCount]plainFormat, w int) int {
	b.WriteString("REVIEWS")
	dw := len("REVIEWS")
	c := m.counts
	var numBuf [24]byte
	writeSeg := func(labelStyle paletteStyle, label string, count int) bool {
		num := strconv.AppendInt(numBuf[:0], int64(count), 10)
		sw := len(label) + 1 + len(num)
		if dw+2+sw > w {
			if dw+3 <= w {
				b.WriteString("  ")
				writePaletteWith(b, pal, paletteFaint, "…")
				dw += 3
			}
			return false
		}
		b.WriteString("  ")
		writePaletteWith(b, pal, labelStyle, label)
		b.WriteByte(' ')
		writePaletteBytesWith(b, pal, paletteValue, num)
		dw += 2 + sw
		return true
	}
	if !writeSeg(paletteOK, "pass", c["ok"]) ||
		!writeSeg(paletteBad, "fail", c["fail"]) ||
		!writeSeg(paletteWarn, "timeout", c["timeout"]) ||
		!writeSeg(paletteConflict, "conflict", c["conflict"]) ||
		!writeSeg(paletteDim, "skip", c["skipped"]) {
		return dw
	}
	// Interrupted cells carry the ␘ glyph; once any exist, the tally says how
	// many, the way the summary's own conditional rows do.
	if n := c["interrupted"]; n > 0 {
		if !writeSeg(paletteWarn, "interrupted", n) {
			return dw
		}
	}
	// Likewise an outcome the tally cannot name: a row that hid a review
	// would report a run shorter than the one that happened.
	if n := m.otherCount(); n > 0 {
		writeSeg(paletteDim, "other", n)
	}
	return dw
}

// fitTitle lays a panel title's segments on one row, dropping whole ones from
// the right and marking what went. A title cut mid-word ("3 lin…") names a
// reading that does not exist, and the panels a narrow terminal squeezes are
// the ones carrying the most state, so the least important segment goes before
// any word is broken. The first segment always stays: it is the panel's name.
func fitTitle(segs []string, w int) string {
	var b strings.Builder
	b.Grow(len(segs[0]))
	b.WriteString(segs[0])
	dw := cellWidth(segs[0])
	for _, s := range segs[1:] {
		sw := cellWidth(s)
		if dw+2+sw > w {
			if dw+3 <= w {
				b.WriteString("  ")
				b.WriteString(renderPalette(paletteFaint, "…"))
			}
			return b.String()
		}
		b.WriteString("  ")
		b.WriteString(s)
		dw += 2 + sw
	}
	return b.String()
}

func (m *model) writeGridCell(out *strings.Builder, name string, cellW int, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat, countBuf []byte) int {
	r := m.reviews[name]
	status := r.gridStatus()
	glyph, colStyle := statusGlyphPalette(status)
	var countBytes []byte
	countW := 0
	if r.runs > 0 {
		// " ×" + itoa(runs) is fmt.Sprintf(" ×%d", runs) for a
		// positive count, and its cell width is its rune count
		// ("×" is one cell beside another one-cell run): both
		// counts are arithmetic, with no formatter and no
		// RuneCount walk per cell per frame.
		countBytes = strconv.AppendInt(append(countBuf[:0], " ×"...), int64(r.runs), 10)
		// " ×" is 3 bytes / 2 cells; trailing digits are 1 byte / 1 cell each.
		countW = len(countBytes) - 1
	}
	// reviewCellWidth already measured this name into cellWidths:
	// when that width fits the budget, trim would only re-measure
	// and return the name whole. The budget can still be short of
	// it once the finish count widens: reviewCellWidth folded
	// only the longest count into cellW, so each cell gives up
	// the difference between its own count and that one.
	shortName := reviewShort(name)
	short := shortName
	nameW, cached := m.cellWidths[name]
	if !cached || nameW > cellW-3-countW {
		short = trim(shortName, cellW-3-countW)
		nameW = cellWidth(short)
	}
	writePalettePlain(out, pal, colStyle, glyph)
	out.WriteByte(' ')
	switch status {
	case statusRunning:
		writeStyledEntry(out, &hues.hues[m.hues.slot(r.agentLbl)], short)
	case statusPending:
		// Faint alone is a low-contrast dim (SC 1.4.3): pending cells
		// read in the dim token, which clears 4.5:1 on the base, and the
		// glyph already carries the state, so no new text is needed.
		writePaletteWith(out, pal, paletteDim, short)
	default:
		writePaletteWith(out, pal, colStyle, short)
	}
	if countBytes != nil {
		writePaletteBytesPlain(out, pal, paletteFaint, countBytes)
	}
	visW := 2 + nameW + countW
	if gap := cellW - visW; gap > 0 {
		out.WriteString(spaces(gap))
		return cellW
	}
	return visW
}

func writeGridMoreCell(out *strings.Builder, hidden, cellW int, pal *[paletteStyleCount]plainFormat, buf []byte) int {
	moreBytes := append(strconv.AppendInt(append(buf[:0], '+'), int64(hidden), 10), " more"...)
	maxW := cellW - 2
	if maxW <= 0 {
		if cellW > 0 {
			out.WriteString(spaces(cellW))
			return cellW
		}
		return 0
	}
	if len(moreBytes) <= maxW {
		writePaletteBytesPlain(out, pal, paletteFaint, moreBytes)
		if gap := cellW - len(moreBytes); gap > 0 {
			out.WriteString(spaces(gap))
			return cellW
		}
		return len(moreBytes)
	}
	trimmed := trim(string(moreBytes), maxW)
	tw := cellWidthUpTo(trimmed, maxW)
	writePaletteWith(out, pal, paletteFaint, trimmed)
	if gap := cellW - tw; gap > 0 {
		out.WriteString(spaces(gap))
		return cellW
	}
	return tw
}

// writeGridPanelRows writes up to min(innerH, maxRows) framed review-grid rows
// directly into out, each terminated by '\n', avoiding intermediate row
// strings and slice allocations on every dashboard frame.
func (m *model) writeGridPanelRows(out *strings.Builder, f *frameParts, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat, innerW, innerH, maxRows int) int {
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
	cellW := m.reviewCellWidth()
	cols := max(innerW/cellW, 1)
	names := m.sortedOrder()
	capacity, hidden := cols*innerH, 0
	if extra := len(names) - capacity; extra > 0 {
		// One slot goes to the marker itself, so what stays hidden is
		// everything beyond the capacity-1 cells drawn.
		names = names[:capacity-1]
		hidden = extra + 1
	}

	var countBuf [24]byte
	written := 0
	if cols*cellW <= innerW {
		inRow := 0
		rowW := 0
		for _, name := range names {
			if inRow == 0 {
				if written >= limit {
					break
				}
				out.WriteString(f.left)
			}
			rowW += m.writeGridCell(out, name, cellW, hues, pal, countBuf[:0])
			inRow++
			if inRow == cols {
				if gap := innerW - rowW; gap > 0 {
					out.WriteString(spaces(gap))
				}
				out.WriteString(f.right)
				out.WriteByte('\n')
				written++
				inRow = 0
				rowW = 0
			}
		}
		if hidden > 0 && (inRow > 0 || written < limit) {
			if inRow == 0 {
				out.WriteString(f.left)
			}
			rowW += writeGridMoreCell(out, hidden, cellW, pal, countBuf[:0])
			inRow++
			if inRow == cols {
				if gap := innerW - rowW; gap > 0 {
					out.WriteString(spaces(gap))
				}
				out.WriteString(f.right)
				out.WriteByte('\n')
				written++
				inRow = 0
				rowW = 0
			}
		}
		if inRow > 0 {
			if gap := innerW - rowW; gap > 0 {
				out.WriteString(spaces(gap))
			}
			out.WriteString(f.right)
			out.WriteByte('\n')
			written++
		}
	} else {
		var scratch strings.Builder
		for _, name := range names {
			if written >= limit {
				break
			}
			scratch.Reset()
			m.writeGridCell(&scratch, name, cellW, hues, pal, countBuf[:0])
			writeClippedFrameRow(out, f, scratch.String(), innerW)
			written++
		}
		if hidden > 0 && written < limit {
			scratch.Reset()
			writeGridMoreCell(&scratch, hidden, cellW, pal, countBuf[:0])
			writeClippedFrameRow(out, f, scratch.String(), innerW)
			written++
		}
	}
	if rem := limit - written; rem > 0 {
		blankPad := spaces(innerW)
		for range rem {
			writeFrameRow(out, f, blankPad, 0)
			out.WriteByte('\n')
		}
	}
	return limit
}

// renderGrid draws every scheduled review as one cell: glyph plus short name,
// colored by status, so the whole set is legible at a glance. A pane too small
// for the whole set announces how many cells it dropped: a review missing
// without a word reads as one that was never scheduled.
func (m *model) renderGrid(w, h int) string {
	if h <= 0 {
		return ""
	}
	key := currentProfileKey()
	pal := paletteTableFor(key)
	hues := hueTableFor(key)
	cellW := m.reviewCellWidth()
	cols := max(w/cellW, 1)
	names := m.sortedOrder()
	capacity, hidden := cols*h, 0
	if extra := len(names) - capacity; extra > 0 {
		names = names[:capacity-1]
		hidden = extra + 1
	}
	var out strings.Builder
	pf := pal[paletteDim]
	escPerCell := 2*(len(pf.open)+len(pf.reset)) + 4
	out.Grow(h * (cols*(cellW+escPerCell) + 1))
	var countBuf [24]byte
	inRow := 0
	rowsWritten := 0
	for _, name := range names {
		if inRow == 0 && rowsWritten > 0 {
			out.WriteByte('\n')
		}
		m.writeGridCell(&out, name, cellW, hues, &pal, countBuf[:0])
		inRow++
		if inRow == cols {
			inRow = 0
			rowsWritten++
		}
	}
	if hidden > 0 {
		if inRow == 0 && rowsWritten > 0 {
			out.WriteByte('\n')
		}
		writeGridMoreCell(&out, hidden, cellW, &pal, countBuf[:0])
	}
	return out.String()
}

// visibleFeed is the feed as the current filter leaves it. The filter never
// drops a line from the model: widening it brings the history back. The view
// is rebuilt when the feed or the filter changes, not each frame: at ten
// frames a second the scan would re-read every retained line for the same
// answer.
func (m *model) visibleFeed() []feedLine {
	var feed []feedLine
	// A view shorter than the feed it was taken from is stale: lines arrived
	// that this filter drops, so the cache holds none of them. The filter
	// marking them "widen" is a claim about what the panel shows, and a
	// narrowed feed whose kept lines are all gone must say so rather than
	// report matches next to the lines that do not match.
	if m.filter == feedAll && m.feedLane == 0 {
		feed = m.feed
	} else if !m.feedDirty && m.feedViewSeen == len(m.feed) && len(m.feedView) <= len(m.feed) {
		feed = m.feedView
	} else if !m.feedDirty && m.feedViewSeen <= len(m.feed) && len(m.feedView) <= len(m.feed) {
		// Filter and retained lines unchanged since the cache was built
		// except for appended lines (pushFeed extends in place, so this
		// only covers feeds assigned directly): scan just the tail.
		src := m.feed
		dst := m.feedView
		if m.feedLane == 0 {
			for i := m.feedViewSeen; i < len(src); i++ {
				if isSignalKind(src[i].kind) {
					dst = append(dst, src[i])
				}
			}
		} else {
			for i := m.feedViewSeen; i < len(src); i++ {
				if m.keepFeedLinePtr(&src[i]) {
					dst = append(dst, src[i])
				}
			}
		}
		m.feedView = dst
		m.feedViewSeen = len(m.feed)
		feed = dst
	} else {
		var dst []feedLine
		if cap(m.feedViewBuf) > 0 {
			dst = m.feedViewBuf[:0]
		} else {
			dst = m.feedView[:0]
		}
		src := m.feed
		if m.feedLane == 0 {
			for i := range src {
				if isSignalKind(src[i].kind) {
					dst = append(dst, src[i])
				}
			}
		} else {
			for i := range src {
				if m.keepFeedLinePtr(&src[i]) {
					dst = append(dst, src[i])
				}
			}
		}
		m.feedView = dst
		m.feedDirty = false
		m.feedViewSeen = len(m.feed)
		feed = dst
	}
	if maxBack := len(feed) - 1; m.scroll > maxBack {
		m.scroll = max(maxBack, 0)
	}
	return feed
}

// feedViewLen is the filtered feed's length without rebuilding the view:
// the count feedTitle reports. Under feedAll the view is the feed itself;
// otherwise the cached feedView, rebuilt only when feedDirty says the
// filter or the feed changed under it.
func (m *model) feedViewLen() int {
	if m.filter == feedAll && m.feedLane == 0 {
		return len(m.feed)
	}
	if m.feedDirty {
		_ = m.visibleFeed()
	}
	return len(m.feedView)
}

func (m *model) feedLaneLabel() string {
	label := "lane " + itoa(m.feedLane)
	if len(m.cfg.Dirs) > 1 && m.feedDir != "" {
		label += " @" + normalize.Display(m.directoryTag(m.feedDir))
	}
	return label
}

// feedTitle keeps the reader oriented while scrolled back or narrowed:
// nothing else on screen distinguishes reading history from pausing at the
// live edge, or a quiet feed from a filtered one. w is the row the title has to
// fit in, so a narrow pane drops a whole reading rather than cutting one.
func (m *model) feedTitle(w int) string {
	pal := paletteTableFor(currentProfileKey())
	var b strings.Builder
	b.Grow(128)
	m.writeFeedTitle(&b, &pal, w)
	return b.String()
}

func (m *model) writeFeedTitle(b *strings.Builder, pal *[paletteStyleCount]plainFormat, w int) int {
	b.WriteString("FEED")
	dw := len("FEED")
	trySegBytes := func(style paletteStyle, s []byte, sw int) bool {
		if dw+2+sw > w {
			if dw+3 <= w {
				b.WriteString("  ")
				writePaletteWith(b, pal, paletteFaint, "…")
				dw += 3
			}
			return false
		}
		b.WriteString("  ")
		writePaletteBytesWith(b, pal, style, s)
		dw += 2 + sw
		return true
	}
	trySegStr := func(style paletteStyle, s string, sw int) bool {
		if dw+2+sw > w {
			if dw+3 <= w {
				b.WriteString("  ")
				writePaletteWith(b, pal, paletteFaint, "…")
				dw += 3
			}
			return false
		}
		b.WriteString("  ")
		writePaletteWith(b, pal, style, s)
		dw += 2 + sw
		return true
	}

	if m.feedLane != 0 {
		s := m.feedLaneLabel() + " (esc clears)"
		if !trySegStr(paletteInfo, s, cellWidth(s)) {
			return dw
		}
	}
	if m.paused {
		if !trySegStr(paletteWarn, "paused", len("paused")) {
			return dw
		}
	}
	var segBuf [80]byte
	if l := m.filter.label(); l != "" {
		// The label names what is shown and not how much was taken away, so a
		// feed that looks short reads as a quiet run. The count is the lines
		// the filter is holding back, which is the reading the empty state
		// below can only give once nothing at all survived. It is a length
		// subtraction off the cached view, not a rebuild: visibleFeed
		// already holds the filtered lines while feedDirty is clear.
		if hidden := len(m.feed) - m.feedViewLen(); hidden > 0 {
			sb := append(segBuf[:0], l...)
			sb = append(sb, ", "...)
			sb = strconv.AppendInt(sb, int64(hidden), 10)
			sb = append(sb, " hidden"...)
			if !trySegBytes(paletteInfo, sb, len(sb)) {
				return dw
			}
		} else if !trySegStr(paletteInfo, l, len(l)) {
			return dw
		}
	}
	if n := len(m.conflicts); n > 0 {
		// The count alone leaves the reader to guess where the branch names
		// are, and a kept branch is work only they can do. The pointer is in
		// the same segment as the count so a narrow pane that has to drop it
		// drops the whole reading rather than half of it.
		sb := append(strconv.AppendInt(segBuf[:0], int64(n), 10), " unmerged, ? lists them"...)
		if !trySegBytes(paletteWarn, sb, len(sb)) {
			return dw
		}
	}
	if m.scroll > 0 {
		// The unmerged count names the key that lists its branches, and the
		// footer that offers the way back to live is fitted to the terminal
		// and drops it first. A title that reports the scrollback without
		// saying how to leave it is a state the reader has to guess the way
		// out of, which is the one reading this panel is read for.
		sb := append(strconv.AppendInt(segBuf[:0], int64(m.scroll), 10), " lines back, esc to live"...)
		trySegBytes(paletteDim, sb, len(sb))
	}
	return dw
}

func (m *model) emptyFeedMessage() string {
	if m.feedLane != 0 {
		return "no matching output for " + m.feedLaneLabel() + " (esc clears)"
	}
	if len(m.feed) > 0 {
		// A run that has ended will print nothing more, so "yet" would
		// promise arrivals next to a DONE header; widening still works
		// on the history that is retained.
		if m.done {
			return "nothing matches this filter (f to widen it)"
		}
		return "nothing matches this filter yet (f to widen it)"
	}
	// Once the run is over nothing can arrive, so a feed still calling
	// itself waiting promises output that will never come, next to a
	// header reading DONE. A run that ended without a line (nothing was
	// ever launched, every agent refused to start) has to say so here:
	// this panel is where a reader looks for what happened.
	if m.done {
		return "no agent output this run"
	}
	return "waiting for agent output…"
}

func (m *model) writeFeedPrefix(out *strings.Builder, l *feedLine, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat) {
	if l.review != "" {
		shortName := reviewShort(l.review)
		hue := &hues.hues[m.hues.slot(l.agent)]
		if visibleASCII(shortName) && len(shortName) <= 16 {
			writeStyledEntryPaddedPlain(out, hue, shortName, 16-len(shortName))
		} else {
			short := trim(shortName, 16)
			sw := cellWidthUpTo(short, 16)
			writeStyledEntryPadded(out, hue, short, 16-sw)
		}
		writePalettePlain(out, pal, paletteFaint, " │ ")
	}
	// Error lines carry no marker in their text, so one cell says what
	// hue alone would (SC 1.4.1).
	if l.kind == normalize.Error {
		writePalettePlain(out, pal, paletteBad, feedMarkError)
	}
}

func (m *model) writeFeedLineASCII(out *strings.Builder, l *feedLine, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat, w, prefixW, markW int, repBuf []byte) int {
	m.writeFeedPrefix(out, l, hues, pal)
	rem := w - prefixW - markW
	textLen := len(l.text)
	var repBytes []byte
	if l.repeat > 1 {
		repBytes = strconv.AppendInt(repBuf[:0], int64(l.repeat), 10)
		textLen += 4 + len(repBytes) // " (x" + rep + ")"
	}
	if textLen <= rem {
		if l.repeat > 1 {
			writeKindRepeatBytesWith(out, pal, l.kind, l.text, repBytes)
		} else {
			writePalettePlain(out, pal, kindPalette(l.kind), l.text)
		}
		return prefixW + markW + textLen
	}
	if rem > 0 {
		if len(l.text) >= rem {
			writePalettePlain(out, pal, kindPalette(l.kind), l.text[:rem])
		} else {
			writeKindRepeatClippedWith(out, pal, l.kind, l.text, repBytes, rem)
		}
		return w
	}
	return prefixW + markW
}

func (m *model) writeFeedLineFull(out *strings.Builder, l *feedLine, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat, repBuf []byte) {
	m.writeFeedPrefix(out, l, hues, pal)
	if l.repeat > 1 {
		repBytes := strconv.AppendInt(repBuf[:0], int64(l.repeat), 10)
		writeKindRepeatBytesWith(out, pal, l.kind, l.text, repBytes)
	} else {
		writePaletteWith(out, pal, kindPalette(l.kind), l.text)
	}
}

// writeFeedPanelRows writes up to min(innerH, maxRows) framed feed rows
// directly into out, each terminated by '\n', avoiding intermediate row
// strings and slice allocations on every dashboard frame.
func (m *model) writeFeedPanelRows(out *strings.Builder, f *frameParts, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat, innerW, innerH, maxRows int) int {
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
	feed := m.visibleFeed()
	if len(feed) == 0 {
		msg := m.emptyFeedMessage()
		if visibleASCII(msg) && len(msg) <= innerW {
			out.WriteString(f.left)
			writePaletteWith(out, pal, paletteFaint, msg)
			if gap := innerW - len(msg); gap > 0 {
				out.WriteString(spaces(gap))
			}
			out.WriteString(f.right)
			out.WriteByte('\n')
		} else {
			writeClippedFrameRow(out, f, renderPalette(paletteFaint, msg), innerW)
		}
		if rem := limit - 1; rem > 0 {
			blankPad := spaces(innerW)
			for range rem {
				writeFrameRow(out, f, blankPad, 0)
				out.WriteByte('\n')
			}
		}
		return limit
	}

	end := clampi(len(feed)-m.scroll, 1, len(feed))
	start := max(end-innerH, 0)
	visible := feed[start:end]

	var repBuf [24]byte
	var scratch strings.Builder
	written := 0
	for i := 0; i < len(visible) && written < limit; i++ {
		l := &visible[i]
		prefixW := 0
		if l.review != "" {
			// trim holds the name to sixteen cells and pad fills it there,
			// so the prefix column is sixteen cells whatever the name held.
			prefixW = 16 + 3 // name column plus " │ "
		}
		markW := 0
		if l.kind == normalize.Error {
			markW = 1
		}
		if visibleASCII(l.text) && (l.review == "" || !hasTabOrNewline(l.review)) && prefixW+markW <= innerW {
			out.WriteString(f.left)
			visW := m.writeFeedLineASCII(out, l, hues, pal, innerW, prefixW, markW, repBuf[:0])
			if gap := innerW - visW; gap > 0 {
				out.WriteString(spaces(gap))
			}
			out.WriteString(f.right)
			out.WriteByte('\n')
			written++
			continue
		}
		scratch.Reset()
		m.writeFeedLineFull(&scratch, l, hues, pal, repBuf[:0])
		row := scratch.String()
		if strings.IndexByte(row, '\n') >= 0 {
			for part := range strings.SplitSeq(row, "\n") {
				if written >= limit {
					break
				}
				writeClippedFrameRow(out, f, part, innerW)
				written++
			}
		} else {
			writeClippedFrameRow(out, f, row, innerW)
			written++
		}
	}
	if rem := limit - written; rem > 0 {
		blankPad := spaces(innerW)
		for range rem {
			writeFrameRow(out, f, blankPad, 0)
			out.WriteByte('\n')
		}
	}
	return limit
}

func (m *model) renderFeed(w, h int) string {
	key := currentProfileKey()
	pal := paletteTableFor(key)
	hues := hueTableFor(key)
	feed := m.visibleFeed()
	if len(feed) == 0 {
		return renderPalette(paletteFaint, m.emptyFeedMessage())
	}
	end := clampi(len(feed)-m.scroll, 1, len(feed))
	start := max(end-h, 0)
	visible := feed[start:end]

	var out strings.Builder
	out.Grow(len(visible) * (max(w, 64) + 64))
	var repBuf [24]byte
	var scratch strings.Builder
	for i := range visible {
		if i > 0 {
			out.WriteByte('\n')
		}
		l := &visible[i]
		prefixW := 0
		if l.review != "" {
			prefixW = 16 + 3
		}
		markW := 0
		if l.kind == normalize.Error {
			markW = 1
		}
		if w > 0 && visibleASCII(l.text) && prefixW+markW <= w {
			m.writeFeedLineASCII(&out, l, hues, &pal, w, prefixW, markW, repBuf[:0])
			continue
		}
		if w <= 0 {
			continue
		}
		scratch.Reset()
		m.writeFeedLineFull(&scratch, l, hues, &pal, repBuf[:0])
		row := scratch.String()
		if cellWidthUpTo(row, w) <= w {
			out.WriteString(row)
		} else {
			writeClipNarrowW(&out, row, w)
		}
	}
	return out.String()
}

func kindPalette(k normalize.Kind) paletteStyle {
	switch k {
	case normalize.DiffAdd:
		return paletteOK
	case normalize.DiffDel:
		return paletteBad
	case normalize.DiffMeta:
		return paletteMagic
	case normalize.Thinking:
		return paletteThink
	case normalize.Error:
		return paletteBad
	case normalize.Result:
		return paletteValue
	case normalize.Tool:
		return paletteInfo
	case normalize.Progress:
		return paletteFaint
	default:
		return paletteDim
	}
}

func writeKindRepeatBytesWith(b *strings.Builder, pal *[paletteStyleCount]plainFormat, k normalize.Kind, s string, repBytes []byte) {
	p := kindPalette(k)
	if f := pal[p]; f.ok && !hasTabOrNewline(s) {
		b.WriteString(f.open)
		b.WriteString(s)
		b.WriteString(" (x")
		b.Write(repBytes)
		b.WriteByte(')')
		b.WriteString(f.reset)
		return
	}
	b.WriteString(paletteStyleOf(p).Render(s + " (x" + string(repBytes) + ")"))
}

func writeKindRepeatClippedWith(b *strings.Builder, pal *[paletteStyleCount]plainFormat, k normalize.Kind, s string, repBytes []byte, maxBytes int) {
	var sufBuf [32]byte
	suf := append(sufBuf[:0], " (x"...)
	suf = append(suf, repBytes...)
	suf = append(suf, ')')
	keep := min(maxBytes-len(s), len(suf))
	p := kindPalette(k)
	if f := pal[p]; f.ok && !hasTabOrNewline(s) {
		b.WriteString(f.open)
		b.WriteString(s)
		if keep > 0 {
			b.Write(suf[:keep])
		}
		b.WriteString(f.reset)
		return
	}
	if keep > 0 {
		b.WriteString(paletteStyleOf(p).Render(s + string(suf[:keep])))
		return
	}
	b.WriteString(paletteStyleOf(p).Render(s))
}

// renderFooter lays the key legend against the run's readings.
//
// The legend is placed first and holds its ground: the keys that keep a reader
// oriented (quit, help, pause) outlast the ones only the data hungry need, and
// they are the only place on the screen that names the keys at all. The
// readings take what is left, a whole segment at a time, and a line that could
// not hold even the first says so rather than going blank: a tally that
// disappears reads as a zero. The full pause semantics live in help; here one
// word.
func (m *model) renderFooter() string {
	key := currentProfileKey()
	pal := paletteTableFor(key)
	if m.w < 12 {
		legend, legendW := m.footerLegend(m.w)
		room := m.w - legendW
		if legendW > 0 {
			room -= 2
		}
		readings, readingsW := fitRightW(m.footerReadings(), room)
		return spreadW(legend, legendW, readings, readingsW, m.w)
	}
	var out strings.Builder
	out.Grow(max(m.w+128, 192))
	m.writeFooter(&out, hueTableFor(key), &pal)
	return out.String()
}

type footerSegKind uint8

const (
	footerSegDiff footerSegKind = iota + 1
	footerSegTok
	footerSegThink
	footerSegLiveRate
	footerSegAvgRate
	footerSegBudget
)

func (m *model) writeFooter(out *strings.Builder, hues *hueStyleTable, pal *[paletteStyleCount]plainFormat) {
	if m.w < 12 {
		out.WriteString(m.renderFooter())
		return
	}
	legendW := m.writeFooterLegend(out, pal, m.w)
	room := m.w - legendW
	if legendW > 0 {
		room -= 2
	}

	var kinds [5]footerSegKind
	var widths [5]int
	nSegs := 0

	var diffBuf [48]byte
	var diffBytes []byte
	if m.haveLines {
		b := append(diffBuf[:0], '+')
		b = strconv.AppendInt(b, int64(m.ins), 10)
		b = append(b, "/-"...)
		b = strconv.AppendInt(b, int64(m.del), 10)
		b = append(b, " lines"...)
		diffBytes = b
		kinds[nSegs] = footerSegDiff
		widths[nSegs] = len(diffBytes)
		nSegs++
	}

	var tokBuf [32]byte
	var tokBytes []byte
	var thinkBuf [32]byte
	var thinkBytes []byte
	var rateBuf [48]byte
	var rateBytes []byte
	if m.tokens > 0 || m.liveRate > 0 {
		tokBytes = humanize.AppendCount(tokBuf[:0], m.tokens)
		kinds[nSegs] = footerSegTok
		widths[nSegs] = len(tokBytes) + len(" tok")
		nSegs++
		if m.thinking > 0 && m.tokens > 0 {
			pct := humanize.Share(m.thinking, m.tokens)
			tb := append(thinkBuf[:0], "◌ "...)
			numStart := len(tb)
			tb = strconv.AppendInt(tb, int64(pct), 10)
			tb = append(tb, "% think"...)
			thinkBytes = tb
			kinds[nSegs] = footerSegThink
			// "◌ " is 2 cells; the remainder is ASCII.
			widths[nSegs] = 2 + (len(tb) - numStart)
			nSegs++
		}
		switch {
		case m.liveRate > 0:
			rateBytes = appendRate(rateBuf[:0], m.liveRate)
			kinds[nSegs] = footerSegLiveRate
			widths[nSegs] = len(rateBytes) + len(" tok/s live")
			nSegs++
		case m.agentTime >= time.Second && m.timedTokens > 0:
			rb := append(rateBuf[:0], '~')
			rb = appendRate(rb, float64(m.timedTokens)/m.agentTime.Seconds())
			rb = append(rb, " tok/s avg"...)
			rateBytes = rb
			kinds[nSegs] = footerSegAvgRate
			widths[nSegs] = len(rateBytes)
			nSegs++
		}
	}

	var budgetFrac float64
	var budgetOver bool
	var pctBuf [40]byte
	var pctBytes []byte
	if m.cfg.Budget > 0 {
		budgetFrac = m.now.Sub(m.cfg.Started).Seconds() / m.cfg.Budget.Seconds()
		pctNum := int64(clamp01(budgetFrac)*100 + 0.5)
		if budgetFrac >= 1 {
			budgetOver = true
			pctNum = int64(min(budgetFrac, 1e15)*100 + 0.5)
		}
		pb := strconv.AppendInt(pctBuf[:0], pctNum, 10)
		if budgetOver {
			pb = append(pb, "% over"...)
		} else {
			pb = append(pb, '%')
		}
		pctBytes = pb
		kinds[nSegs] = footerSegBudget
		widths[nSegs] = 10 + len(" budget ") + len(pctBytes)
		nSegs++
	}

	if nSegs == 0 || room <= 0 {
		if gap := m.w - legendW; gap >= 1 {
			out.WriteString(spaces(gap))
		}
		return
	}
	if widths[0] > room {
		if gap := m.w - legendW - 1; gap >= 1 {
			out.WriteString(spaces(gap))
			writePaletteWith(out, pal, paletteFaint, "…")
		}
		return
	}

	keep := 1
	readingsW := widths[0]
	dropped := false
	for i := 1; i < nSegs; i++ {
		if readingsW+2+widths[i] > room {
			dropped = true
			break
		}
		readingsW += 2 + widths[i]
		keep++
	}
	ellipsis := dropped && readingsW+3 <= room
	if ellipsis {
		readingsW += 3
	}
	gap := m.w - legendW - readingsW
	if gap < 1 {
		return
	}
	out.WriteString(spaces(gap))
	for i := range keep {
		if i > 0 {
			out.WriteString("  ")
		}
		switch kinds[i] {
		case footerSegDiff:
			writePaletteBytesWith(out, pal, paletteDim, diffBytes)
		case footerSegTok:
			writePaletteBytesWith(out, pal, paletteValue, tokBytes)
			writePalettePlain(out, pal, paletteDim, " tok")
		case footerSegThink:
			writePaletteBytesWith(out, pal, paletteThink, thinkBytes)
		case footerSegLiveRate:
			writePaletteBytesWith(out, pal, paletteValue, rateBytes)
			writePalettePlain(out, pal, paletteDim, " tok/s live")
		case footerSegAvgRate:
			writePaletteBytesWith(out, pal, paletteDim, rateBytes)
		case footerSegBudget:
			writeMeterEntry(out, pal, budgetFrac, 10, &hues.heat[heatIndex(budgetFrac)])
			writePalettePlain(out, pal, paletteDim, " budget ")
			if budgetOver {
				writePaletteBytesWith(out, pal, paletteWarn, pctBytes)
			} else {
				writePaletteBytesWith(out, pal, paletteValue, pctBytes)
			}
		}
	}
	if ellipsis {
		out.WriteString("  ")
		writePalettePlain(out, pal, paletteFaint, "…")
	}
}

// footerLegend is the key legend as whole segments fitted to avail columns. The
// first segment always survives: without it a reader has no way to leave.
//
// The running width is carried rather than re-measured, the way renderMinimal
// fits its own hint: lipgloss.Width walks the text grapheme by grapheme, and
// measuring the accumulated legend on every step re-walked it once per key.
func (m *model) footerLegend(avail int) (string, int) {
	pal := paletteTableFor(currentProfileKey())
	var b strings.Builder
	b.Grow(max(min(avail*3, 384), 64))
	w := m.writeFooterLegend(&b, &pal, avail)
	return b.String(), w
}

func (m *model) writeFooterLegend(b *strings.Builder, pal *[paletteStyleCount]plainFormat, avail int) int {
	var keyBuf [12]keyHint
	w := 0
	for _, k := range m.appendFooterKeys(keyBuf[:0], true) {
		segW := cellWidth(k.k) + 1 + cellWidth(k.v)
		if w > 0 && w+2+segW > avail {
			break
		}
		if w > 0 {
			b.WriteString("  ")
			w += 2
		}
		writePaletteWith(b, pal, paletteValue, k.k)
		writePalettePartsWith(b, pal, paletteDim, ":", k.v)
		w += segW
	}
	return w
}

// fitRight lays the reading segments into room, dropping whole ones from the
// right end. Whatever did not fit is marked, so a figure that fell off the
// line is visibly absent rather than reading as a run that measured nothing.
func fitRight(segs []string, room int) string {
	s, _ := fitRightW(segs, room)
	return s
}

// fitRightW is fitRight beside its laid width (the "…" marker's cell
// included), so renderFooter's spread spends no second walk on the same
// number.
func fitRightW(segs []string, room int) (string, int) {
	if len(segs) == 0 || room <= 0 {
		return "", 0
	}
	w := cellWidth(segs[0])
	if w > room {
		s := renderPalette(paletteFaint, "…")
		return s, cellWidth(s)
	}
	if len(segs) == 1 {
		return segs[0], w
	}
	var b strings.Builder
	b.Grow(len(segs[0]) * len(segs))
	b.WriteString(segs[0])
	dropped := false
	for _, s := range segs[1:] {
		sw := cellWidth(s)
		if w+2+sw > room {
			dropped = true
			break
		}
		b.WriteString("  ")
		b.WriteString(s)
		w += 2 + sw
	}
	// The marker needs a column of its own: a run with a budget meter that did
	// not fit says so rather than letting the line end as if the budget were
	// the last thing it had to report.
	if dropped && w+3 <= room {
		b.WriteString("  ")
		writePalette(&b, paletteFaint, "…")
		w += 3
	}
	return b.String(), w
}

// footerReadings is the run's own tally, most important first: the diff, the
// tokens, the reasoning share, the rate, then how far through the budget the
// run is.
func (m *model) footerReadings() []string {
	var segs []string
	if m.haveLines {
		segs = append(segs, renderPalette(paletteDim, "+"+itoa(m.ins)+"/-"+itoa(m.del)+" lines"))
	}
	if m.tokens > 0 || m.liveRate > 0 {
		segs = append(segs, renderPalette(paletteValue, humanize.Count(m.tokens))+renderPalette(paletteDim, " tok"))
		if m.thinking > 0 && m.tokens > 0 {
			pct := humanize.Share(m.thinking, m.tokens)
			segs = append(segs, renderPalette(paletteThink, "◌ "+itoa(pct)+"% think"))
		}
		switch {
		case m.liveRate > 0:
			// Measured from what the agents report as they stream.
			segs = append(segs, renderPalette(paletteValue, fmtRate(m.liveRate))+renderPalette(paletteDim, " tok/s live"))
		case m.agentTime >= time.Second && m.timedTokens > 0:
			// The numerator is the timed share alone, as in runner's
			// rates: tokens from ends with no usable elapsed never
			// contributed to these seconds, so counting them would
			// inflate the average with work no time was measured for.
			segs = append(segs, renderPalette(paletteDim, "~"+fmtRate(float64(m.timedTokens)/m.agentTime.Seconds())+" tok/s avg"))
		}
	}
	if m.cfg.Budget > 0 {
		frac := m.now.Sub(m.cfg.Started).Seconds() / m.cfg.Budget.Seconds()
		// The bar says how much of the budget is gone, the figure says how
		// much, in the unit a reader plans against. A bar is a shape and a
		// hue, which is a reading only some of them can take (SC 1.1.1), and
		// past the ceiling the bar has nothing left to say: the run says so
		// in words instead. The figure is clamped with the bar, so a clock
		// that stepped back does not print a negative the bar does not show.
		// The figure saturates with the bar: a float past int range converts
		// to MinInt64 in Go, not to a ceiling, so an over-budget figure
		// computed from a tiny budget and a long elapsed span would print
		// that sentinel as a percent.
		// clamp01, not min/max: max(NaN, 0) is NaN, and int(NaN*100) is
		// MinInt, so a NaN fraction (a zero Started against a zero now is
		// 0/0 in seconds) would print that sentinel beside a meter that
		// correctly read empty. clamp01 maps NaN to 0 with the bar.
		// Round to nearest (+0.5 before the truncating cast), as meter does
		// and as fmtRate does for the figures beside it: truncating reads
		// 99.97% as "99%" beside a full bar and 159.98% as "159% over".
		// The figure is held in int64, not int: int(min(frac, 1e15)*100+0.5)
		// is 1e17, past the int32 range a 32-bit build would convert to its
		// MinInt sentinel, so the over-budget figure is formatted from the
		// int64 saturation the comment above promises on every word size.
		pctNum := int64(clamp01(frac)*100 + 0.5)
		if frac >= 1 {
			pctNum = int64(min(frac, 1e15)*100 + 0.5)
		}
		pctText := strconv.FormatInt(pctNum, 10)
		pct := renderPalette(paletteValue, pctText+"%")
		if frac >= 1 {
			pct = renderPalette(paletteWarn, pctText+"% over")
		}
		segs = append(segs, meter(frac, 10, heatColor(frac))+renderPalette(paletteDim, " budget ")+pct)
	}
	return segs
}

// renderMinimal is the small-terminal fallback. It keeps what answers "is it
// done, did anything break": the run state, elapsed time, the full tally, and
// the keys, because a fallback that hides how to quit is its own dead end.
// Every row clips to the pane: a narrow terminal wraps what it cannot hold,
// and a wrapped fallback is a taller broken screen, not a smaller one.
func (m *model) renderMinimal() string {
	c := m.counts
	var tally strings.Builder
	tally.WriteString("pass " + itoa(c["ok"]) + "  fail " + itoa(c["fail"]) + "  timeout " + itoa(c["timeout"]))
	for _, s := range []string{"skipped", "conflict", "interrupted"} {
		if n := c[s]; n > 0 {
			tally.WriteString("  " + s + " " + itoa(n))
		}
	}
	if n := m.otherCount(); n > 0 {
		tally.WriteString("  other " + itoa(n))
	}
	stateTxt, stateStyle := m.stateLabel()
	// The keys degrade the way the launcher's footer does: whole segments
	// drop from the right rather than clipping mid-word, and the ones that
	// keep a reader oriented (quit, help, pause) come first. Only keys this
	// view can show the effect of are listed: scroll acts on a feed the
	// fallback does not draw, so advertising it would name a dead key.
	var hint strings.Builder
	hintW := 0
	for _, k := range m.footerKeys(false) {
		seg := k.k + " " + k.v
		segW := uniseg.StringWidth(seg)
		if hintW > 0 && hintW+2+segW > m.w {
			break
		}
		if hintW > 0 {
			hint.WriteString("  ")
			hintW += 2
		}
		hint.WriteString(seg)
		hintW += segW
	}
	rows := []string{
		m.minimalHeader(stateTxt, stateStyle),
		tally.String(),
	}
	// A branch left for a human is work that has to be done, and the fallback
	// is what a reader in a small terminal is looking at, so the branches
	// come before the running work. It names the review and the branch to
	// merge, in the order a person acts in them, and the count comes first
	// for the same reason the feed title leads with it: it is what says
	// there is anything to do at all. The full list and the key that shows it
	// are a panel this screen does not draw, so nothing else on it says so.
	if len(m.conflicts) > 0 {
		rows = append(rows, renderPalette(paletteWarn, "unmerged: "+itoa(m.conflictTotal())+", "+m.conflictNames()))
	}
	var active []string
	for _, label := range m.laneOrd {
		if l := m.lanes[label]; l != nil && l.review != "" {
			// Same lane label and same reason as the lane row above: the base
			// of a directory the reviewed repository named.
			active = append(active, normalize.Sanitize(label)+": "+reviewShort(l.review))
		}
	}
	if len(active) > 0 {
		// The row is clipped to the terminal either way, and a clip cuts the
		// last name in half with nothing to say how many lanes are behind it.
		// The panel and the grid both count what they left out, so the
		// fallback counts too: an agent missing from the only row that names
		// the running work reads as an agent that is not running it.
		shown := active
		if len(shown) > activeSummaryMax {
			shown = shown[:activeSummaryMax]
		}
		line := "running: " + strings.Join(shown, ", ")
		if n := len(active) - len(shown); n > 0 {
			line += " (+" + itoa(n) + " more)"
		}
		rows = append(rows, renderPalette(paletteInfo, line))
	}
	rows = append(rows,
		// A fallback that only says it is the fallback leaves the reader at a
		// screen with no next action. Resizing is the next action, and it is
		// immediate: the model takes a new window size and draws the panels on
		// the next frame, so the fallback names the size that brings them back.
		renderPalette(paletteDim, "dashboard needs "+itoa(minDashboardW)+"×"+itoa(minDashboardH)+"; resize for the panels"),
		renderPalette(paletteDim, hint.String()),
	)
	if m.h > 0 && len(rows) > m.h {
		// The key line is the last row and is the one that stays: a terminal
		// three rows tall trimmed from the bottom is a tally and no way to
		// leave, which is the dead end the fallback exists to avoid.
		//
		// What stays above it is the outcome, not the top of the list. The
		// header is the first row, the tally the second, and trimming from
		// the top kept the header and dropped the tally: a terminal two rows
		// tall then showed the state and the keys with no reading of whether
		// anything broke, which is the question the fallback exists to answer.
		// The resize hint and the running-work rows are what a short terminal
		// gives up first; the tally is the last of them to go.
		keep := rows[:2]
		rest := rows[2 : len(rows)-1]
		room := max(m.h-2, 0)
		if room < len(rest) {
			rest = rest[len(rest)-room:]
		}
		rows = append(append(keep, rest...), rows[len(rows)-1])
		if len(rows) > m.h {
			rows = rows[len(rows)-m.h:]
		}
	}
	for i, r := range rows {
		rows[i] = clipEllipsis(r, m.w)
	}
	return strings.Join(rows, "\n")
}

// activeSummaryMax is how many running lanes the small-terminal fallback's one
// row names before it counts the rest, the way conflictNames counts the
// branches its row could not hold.
const activeSummaryMax = 3

// minimalHeader is the fallback's first row, laid from the left inward: the
// run state and the clock are what the fallback exists to report, so they are
// the last pieces standing at any width and the version and the loop number
// are what a narrow terminal gives up first. A row cut at the right instead
// took the state with it ("‖ FEED…"), which is the one reading the reader
// came for.
func (m *model) minimalHeader(stateTxt string, stateStyle paletteStyle) string {
	tail := []string{
		renderPalette(paletteDim, humanize.Duration(m.now.Sub(m.cfg.Started))),
		renderPalette(stateStyle, stateTxt),
	}
	lead := []string{
		renderPalette(paletteDim, "gauntlet "+m.cfg.Version),
		renderPalette(paletteDim, "loop "+itoa(m.loop)),
	}
	for i := range lead {
		row := strings.Join(append(append([]string{}, lead[i:]...), tail...), "  ")
		if cellWidth(row) <= m.w {
			return row
		}
	}
	if row := strings.Join(tail, "  "); cellWidth(row) <= m.w {
		return row
	}
	// The clock and the state together are wider than the pane. The state is
	// the reading the fallback exists for, so the clock is what goes: a row
	// cut at the right took it with the tally ("● RU…") and left the reader
	// with the one thing they came for spelled out to nothing.
	return clipEllipsis(tail[1], m.w)
}

func (m *model) renderHelp() string {
	return renderHelpPage(m.helpLines(), m.helpScroll, m.w, m.h)
}

func (m *model) helpLines() []string {
	// Close keys first: while this overlay is up, q, esc, ?, and ctrl+c close
	// it, they do not stop the run. Listing quit first is how a reader kills a
	// run they opened help to understand, and leaving ctrl+c off the same line
	// is how a reader reads "ctrl+c stops the run" below, presses it, and
	// watches the help close instead. The entries after it are the dashboard's
	// own keys, so the overlay says which screen they describe.
	lines := []string{
		renderPalette(paletteTitle, "gauntlet dashboard"),
		// h closes the overlay here and toggles it from the dashboard below, so
		// it belongs in the close line too: a key that works and that the one
		// line saying how to leave this screen leaves out is a key a reader
		// cannot find (WCAG 3.3.2). The launcher's overlay is this same page
		// with h dropped, because there h folds a set instead.
		renderPalette(paletteDim, "q  esc  ?  h  ctrl+c  close this help"),
		renderPalette(paletteDim, "  The keys below are what they do with the dashboard showing."),
		"",
	}
	qLine := "  q           stop the run, killing what is running (press twice; esc cancels)"
	if m.done {
		qLine = "  q, esc, enter close (the run has finished)"
	} else if m.finishing {
		qLine = "  q, esc      stop now (a finish is already draining)"
	}
	lines = append(lines, qLine)
	// ctrl+c is bound in every state, so it is documented in every state.
	// What it does is not the same in each: it asks for the graceful quit
	// while the run is live, it closes outright while a finish is draining,
	// and it closes outright when the run had nothing to finish into. The
	// name has to be the one press that works in each (WCAG 3.3.2: a
	// control's documented name has to be the control), so the closing states
	// do not document a two-press quit.
	switch {
	case m.done:
		// Already covered by the close line above.
	case m.finishing:
		lines = append(lines, "  ctrl+c      quit now (a finish is already draining)")
	case m.cfg.OnFinish != nil:
		lines = append(lines, "  s, ctrl+c   finish: no new reviews, then commit, publish or merge, and exit")
	default:
		// Nothing to drain into, so ctrl+c is the only key that stops the
		// run outright. Naming it here is what keeps it from being a secret.
		lines = append(lines, "  ctrl+c      stop the run now, killing what is running")
	}
	// The pause key dies with the run: nothing arrives to collect any more,
	// and the footer stops advertising it in the same state. A page still
	// describing it names a key that does nothing, which is the one a
	// keyboard user cannot tell from a key that is missing.
	if !m.done {
		// The line says what the key does from where the reader is, the way the
		// footer legend does. While the feed is held, pressing space lets it
		// run again, and a page that still says "pause" describes a state the
		// reader is not in: the one line they open the overlay for is the one
		// that misreports the state they opened it in.
		space := "  space       pause the feed (output collects; reviews keep running)"
		if m.paused {
			space = "  space       resume the feed (go back to the live edge)"
		}
		lines = append(lines, space)
	}
	lines = append(lines,
		"  esc         cancel quit confirmation, or reset paused/scrolled feed to live",
		"  j / k       scroll the feed (or pgup / pgdn)",
		"  g / G       jump to oldest / newest (home / end)",
		"  f           narrow the feed to results, errors, and diffs, and back",
	)
	if m.cfg.Controls != nil {
		lines = append(lines, "  c           open live controls")
	}
	if m.feedLane != 0 {
		lines = append(lines, "  esc         clear the lane filter once the feed is live")
	}
	// The key exists only when a rerun can be started. Naming it otherwise
	// describes a control the reader can press and see nothing happen.
	if m.cfg.OnRerun != nil {
		lines = append(lines,
			"  r           run this same command again (y confirms; a run still going stops first; n or esc stays)")
	}
	// The motion key dies with the run the way the pause key does: a finished
	// run's glyph is already resting, so naming m there describes a press
	// that visibly does nothing. While the run could still move, the line
	// names the stop the motion line below it states.
	if !m.done {
		lines = append(lines, "  m           hold the reasoning glyph still, and back again")
	}
	lines = append(lines,
		"  ?, h        toggle this help",
		motionHelpLine(),
		renderPalette(paletteDim, "  Feed mark: "+feedMarkError+" an error the agent reported. Every other line kind names itself in its own text."),
		"",
		renderPalette(paletteDim, "  Review glyphs: · pending  ▸ running  ✓ ok  ✗ fail  ⧖ timeout  ⑂ merge conflict  – skipped  ␘ interrupted  ? other"),
	)
	if m.cfg.Controls != nil {
		lines = append(lines, "  Scheduling glyphs: ⊘ disabled  ‖ paused  ○ unscheduled")
	}
	// The grid is the run's roster, and a cell is one column wide: a review
	// whose name is longer than that is drawn with a cut, and the feed trims
	// the same name to sixteen columns on every line. The overlay is the one
	// place on this screen with the width for the whole name, it is reachable
	// by keyboard from wherever the reader is, and it says the outcome in
	// words beside the glyph, so neither the name nor the status is carried by
	// a cell the reader has to measure.
	lines = append(lines, m.reviewLines()...)
	// The unmerged branches go at the end of the page, not the top: the
	// overlay has a fixed height, and a list of run data in front of the key
	// bindings pushes the keys the page exists to document below the fold once
	// a run has conflicted enough branches.
	if len(m.conflicts) > 0 {
		lines = append(lines, "", renderPalette(paletteWarn, "Unmerged branches (kept for you to merge):"))
		for _, c := range m.conflicts {
			lines = append(lines, "  "+c)
		}
		if m.conflictsDropped > 0 {
			lines = append(lines, renderPalette(paletteDim,
				"  and "+itoa(m.conflictsDropped)+" older one(s); every conflict is in the run summary and the journal"))
		}
	}
	return lines
}

// reviewLines is the run's roster as the help overlay spells it out: every
// scheduled review under its full name, with the glyph the grid draws and the
// status it stands for. The grid cell is one column, so a name longer than
// that only exists on screen cut, and this page is where it is whole.
func (m *model) reviewLines() []string {
	names := m.sortedOrder()
	if len(names) == 0 {
		return nil
	}
	lines := []string{"", renderPalette(paletteTitle, "Reviews")}
	for _, name := range names {
		r := m.reviews[name]
		glyph, col := statusGlyph(r.gridStatus())
		state := string(r.status)
		if r.schedule != "" {
			state = string(r.schedule)
			if r.status != statusPending {
				state += " (" + string(r.status) + ")"
			}
		}
		lines = append(lines, "  "+styled(col, glyph)+" "+reviewShort(name)+
			"  "+renderPalette(paletteDim, state))
	}
	return lines
}

// conflictSummaryMax is how many unmerged branches the small-terminal
// fallback's one line names before it counts the rest instead.
const conflictSummaryMax = 3

// footerKeys is the key legend for the full footer and the small-terminal
// fallback. Labels follow the current state so a paused feed says resume, a
// finished run says close, and a dead action (finish after the run ended) is
// not advertised. scrollable is false on the fallback, which has no feed.
func (m *model) footerKeys(scrollable bool) []keyHint {
	return m.appendFooterKeys(nil, scrollable)
}

func (m *model) appendFooterKeys(keys []keyHint, scrollable bool) []keyHint {
	if m.rerunArmed {
		return append(keys, keyHint{"y", "run again"}, keyHint{"n", "cancel"})
	}
	if m.quitArmed {
		return append(keys,
			keyHint{"q", "stop now"}, keyHint{"esc", "cancel"}, keyHint{"?", "help"},
		)
	}
	q := "quit"
	switch {
	case m.done:
		q = "close"
	case m.finishing:
		q = "stop now"
	}
	keys = append(keys, keyHint{"q", q}, keyHint{"?", "help"})
	if m.cfg.Controls != nil {
		keys = append(keys, keyHint{"c", "controls"})
	}
	// Pausing holds a feed, and the fallback draws none: the key there would
	// flip the state label to a feed the reader cannot see. A feed that is
	// already paused still says so, and that is the state label's work.
	if !m.done && scrollable {
		space := "pause"
		if m.paused {
			space = "resume"
		}
		keys = append(keys, keyHint{"space", space})
	}
	if scrollable {
		keys = append(keys, keyHint{"j/k", "scroll"})
	}
	// A paused or scrolled feed is named in the header, which the fallback
	// draws too, so the way back to live is named there as well: a state the
	// screen reports and nothing on it can clear is a dead end the reader has
	// to guess out of.
	if m.paused || m.scroll > 0 {
		keys = append(keys, keyHint{"esc", "live"})
	}
	if m.feedLane != 0 && scrollable && !m.paused && m.scroll == 0 {
		keys = append(keys, keyHint{"esc", "all lanes"})
	}
	if !m.done && !m.finishing && m.cfg.OnFinish != nil {
		keys = append(keys, keyHint{"s", "finish"})
	}
	if m.cfg.OnRerun != nil {
		keys = append(keys, keyHint{"r", "again"})
	}
	// The motion stop is named on the screen that moves, not only in the
	// help overlay a reader on a turning screen has to open first: a key
	// that exists but is named nowhere reachable without leaving the moving
	// screen is not a stop a reader can find in time (SC 2.2.2). It dies
	// with the run the way the pause key does: a finished run's glyph rests
	// already, so naming m there describes a press that does nothing. The
	// label flips only for the session override: under GAUNTLET_NO_ANIMATION
	// a press cannot turn motion back on, so "motion" there would name an
	// action the key cannot take, the way pause/resume names only what
	// space actually does in each state. m sits last, after filter, and
	// only where the line has room for it beside the readings: the legend
	// holds its ground and the readings take what is left, so an m segment
	// fitted unconditionally on a narrow line costs a reading its place.
	// Below that width the help overlay still names m, which is the route
	// that screen already had; at ordinary widths the stop is named on the
	// screen that moves. The fallback (scrollable=false) names it too:
	// its repaint still moves ten times a second.
	still := "still"
	// motionOff is three env reads; the label only matters when the m
	// segment is actually appended below, and only against a held
	// override. Both gates verbatim.
	if !m.done && motionStillOverride.Load() && !motionOff() {
		still = "motion"
	}
	if scrollable {
		f := "filter"
		if m.filter == feedSignal {
			f = "widen"
		}
		keys = append(keys, keyHint{"f", f})
	}
	if !m.done && scrollable && m.w >= 120 {
		keys = append(keys, keyHint{"m", still})
	}
	if !m.done && !scrollable {
		// The fallback repaints ten times a second (the elapsed clock and
		// meters move) even though no glyph turns, so the stop must be
		// named there too: a key that exists but is named nowhere below
		// 120 columns is a stop a reader on a moving screen cannot find
		// (SC 2.2.2). It sits last, so a narrow line drops it first.
		keys = append(keys, keyHint{"m", still})
	}
	return keys
}

// clipBlock fits lines into a w by h pane the way the small-terminal fallback
// does: each row clips to the width, extra rows are dropped from the bottom.
func clipBlock(lines []string, w, h int) string {
	if h > 0 && len(lines) > h {
		lines = lines[:h]
	}
	if w > 0 {
		for i, ln := range lines {
			lines[i] = clipEllipsis(ln, w)
		}
	}
	return strings.Join(lines, "\n")
}

// helpRowsCache memoizes helpRows's wrap: the overlay re-wraps its whole
// page every frame (10fps) and on every scroll keypress, though the lines
// and width only change when one of them does. Keyed by (width, the joined
// lines) — the join is the identity of the input, and a hit returns the
// cached rows without re-joining or re-wrapping. The mutex serializes
// builders and drops, as the other per-profile tables do: SetMonochrome
// clears it under the same lock, so a colored wrap cannot be re-stored
// after the profile change returns. One entry suffices: both overlays
// (dashboard, picker) have one page each, and the two never interleave
// within a frame.
var (
	helpRowsMu    sync.Mutex
	helpRowsCache *helpRowsEntry
)

type helpRowsEntry struct {
	w    int
	join string
	rows []string
}

func helpRows(lines []string, w int) []string {
	join := strings.Join(lines, "\n")
	helpRowsMu.Lock()
	defer helpRowsMu.Unlock()
	if c := helpRowsCache; c != nil && c.w == w && c.join == join {
		return c.rows
	}
	rows := strings.Split(lipgloss.NewStyle().Width(max(w, 1)).Render(join), "\n")
	helpRowsCache = &helpRowsEntry{w: w, join: join, rows: rows}
	return rows
}

// helpLegendKeys are the segments of the overlay's own key row, in the order
// they survive a narrowing pane. g and G are named beside home/end because
// scrollHelp binds them here too: while the overlay is up they move it, the
// way they move the feed below it. m is named last: it is the one overlay
// key that acts on the dashboard behind it, and a row too narrow for it
// drops it whole rather than leaving the segments above cut. The last segment
// names what the press does in the current state, the way footerKeys names it
// on the dashboard: m still while motion runs, m motion once the screen is
// held still and a press turns it back on.
var helpLegendKeys = []string{"q/esc close", "j/k scroll", "pgup/pgdn, space/b", "home/end, g/G", "m still"}

// helpMotionSegStill names the motion segment from both
// frame/episode-constant answers as parameters, so a caller that already
// resolved them (the legend builders below) pays no second env read for
// the same answer.
func helpMotionSegStill(held, off bool) string {
	if held && !off {
		return "m motion"
	}
	return "m still"
}

// helpLegend is the overlay's own key row, as whole segments a narrow pane
// drops from the right. The first survives always: a reader with no way to
// close the overlay is stuck in it.
//
// Every key scrollHelp binds to is named here, and the row is segmented
// rather than one fixed string: a pane narrower than a fixed string was cut
// mid-name ("j/k scrol"), naming a key that does not exist, and space was
// left out entirely even though it pages down. A key that works, is
// unmentioned, and reads as broken is the one a keyboard user cannot tell from
// a missing one (WCAG 3.3.2). Fitting whole segments fixes both: what does
// not fit is a key that was never claimed, not half of one that was, and
// fitSegments marks what it dropped.
//
// pos is where the reader is in the help, empty when the whole page fits and
// there is nothing to be lost by. It is a segment like the key names and sits
// after them, so a pane too narrow for the whole row is the pane that drops
// it first: a key the reader has to press outranks knowing which page they
// are on.
func helpLegend(w int, pos string) string {
	return helpLegendMotion(w, pos, true)
}

// helpLegendMotion is helpLegend for an overlay whose screen may not carry
// the motion key. The dashboard's does, and names it; the launcher's has no
// moving glyph and its m press changes nothing, so naming m there advertises
// a key that reads as broken (WCAG 3.3.2).
func helpLegendMotion(w int, pos string, motion bool) string {
	segs := append([]string{}, helpLegendKeys[:len(helpLegendKeys)-1]...)
	if motion {
		// Held and off are read once here (motionOff is three env reads).
		segs = append(segs, helpMotionSegStill(motionStillOverride.Load(), motionOff()))
	}
	if pos != "" {
		segs = append(segs, renderPalette(paletteFaint, pos))
	}
	return renderPalette(paletteDim, clipEllipsis(fitSegments(segs, "  ", w), w))
}

// helpPosition names the reader's place in a help page taller than the pane.
// Without it the last page and the first look alike, and a reader paging down
// has no way to know they have reached the end short of pressing the key once
// more and seeing nothing move (WCAG 2.4.5: the reader has to know where they
// are).
func helpPosition(start, rows, viewport int) string {
	if rows <= viewport {
		return ""
	}
	page := start/viewport + 1
	pages := (rows + viewport - 1) / viewport
	return "page " + itoa(page) + "/" + itoa(pages)
}

// renderHelpPage draws the overlay from its scroll position over a wrapped
// copy of the help text, the visible page ending at the bottom edge, padded
// so the frame stays one block. The last row is the overlay's own key legend:
// closing and scrolling stay named whatever the pane shows, so a reader on
// page one always knows how to reach the rest (WCAG 2.1.1: help content the
// pane cuts must stay reachable by keyboard).
func renderHelpPage(lines []string, scroll, w, h int) string {
	return renderHelpPageMotion(lines, scroll, w, h, true)
}

// renderHelpPageMotion is renderHelpPage for an overlay whose screen may not
// carry the motion key, so its legend promises only the keys it binds.
func renderHelpPageMotion(lines []string, scroll, w, h int, motion bool) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	rows := helpRows(lines, w)
	viewport := max(h-1, 1)
	start := clampi(scroll, 0, max(len(rows)-viewport, 0))
	// One allocation for the page plus its legend row: appending the fills
	// and the legend to a copy of the slice regrew it row by row.
	out := make([]string, 0, viewport+1)
	out = append(out, rows[start:min(len(rows), start+viewport)]...)
	for len(out) < viewport {
		out = append(out, "")
	}
	out = append(out, helpLegendMotion(w, helpPosition(start, len(rows), viewport), motion))
	return clipBlock(out, w, h)
}

// scrollHelp moves the overlay's scroll position for one keypress, bounded so
// the last help row can sit at the bottom edge. Arrows and paging keys reuse
// the dashboard's feed bindings, so help answers the keys its own legend
// already names; other keys leave the overlay untouched, and closing it
// resets the position.
func scrollHelp(scroll int, key string, lines []string, w, h int) int {
	viewport := max(h-1, 1)
	bound := max(len(helpRows(lines, w))-viewport, 0)
	scroll = clampi(scroll, 0, bound)
	switch key {
	case "up", "k":
		scroll--
	case "down", "j":
		scroll++
	case "home", "g":
		scroll = 0
	case "end", "G":
		scroll = bound
	case "pgup", "pageup", "b":
		scroll -= max(viewport-1, 1)
	case "pgdown", "pagedown", " ", "space":
		scroll += max(viewport-1, 1)
	}
	return clampi(scroll, 0, bound)
}

// headerPieceFits reports whether one more piece of dim header chrome
// still fits on a line of w cells: leftW is the joined left side's width
// and pieceW the candidate's, both carried by the caller, so checking a
// piece joins and measures nothing but the piece.
func headerPieceFits(w, leftW, pieceW, rightW int) bool {
	return leftW+2+pieceW+rightW+2 <= w
}

// brailleAt reports whether s[i:] opens a braille patterns rune
// (U+2800..U+28FF, bytes E2 A0..A3 80..BF), and its byte length. Every
// such rune is one cell wide, so a chart row of them is one cell per
// rune with no grapheme walk; any other E2 rune falls back.
func brailleAt(s string, i int) (int, bool) {
	if i+2 >= len(s) || s[i] != 0xe2 || s[i+1] < 0xa0 || s[i+1] > 0xa3 || s[i+2] < 0x80 || s[i+2] > 0xbf {
		return 0, false
	}
	return 3, true
}

// narrowAt reports whether s[i:] opens one of the narrow three-byte
// glyphs the frame draws (box edges, blocks, arrows, status marks), and
// its byte length. Each is one cell wide under lipgloss.Width, so a
// panel line is one cell per rune with no grapheme walk. The pairs are
// exact second/third bytes: neighboring code points include
// zero-width glyphs (U+200B, U+200D) that must fall back unchanged.
func narrowAt(s string, i int) (int, bool) {
	if n, ok := brailleAt(s, i); ok {
		return n, true
	}
	if i+2 >= len(s) || s[i] != 0xe2 {
		return 0, false
	}
	switch s[i+1] {
	case 0x80:
		if s[i+2] == 0x93 || s[i+2] == 0x94 || s[i+2] == 0x96 || s[i+2] == 0xa6 {
			return 3, true
		}
	case 0x86:
		if (s[i+2] >= 0x90 && s[i+2] <= 0x93) || s[i+2] == 0xbb {
			return 3, true
		}
	case 0x8a:
		if s[i+2] == 0x98 {
			return 3, true
		}
	case 0x8f:
		if s[i+2] == 0x8e {
			return 3, true
		}
	case 0x90:
		if s[i+2] == 0x98 {
			return 3, true
		}
	case 0x91:
		if s[i+2] == 0x82 {
			return 3, true
		}
	case 0x94:
		if s[i+2] >= 0x80 && s[i+2] <= 0xbf {
			return 3, true
		}
	case 0x96:
		if s[i+2] == 0xb0 || s[i+2] == 0xb1 || s[i+2] == 0xb8 || s[i+2] == 0xbe {
			return 3, true
		}
	case 0x97:
		if s[i+2] == 0x86 || s[i+2] == 0x8b || s[i+2] == 0x8c || s[i+2] == 0x8f || (s[i+2] >= 0x90 && s[i+2] <= 0x93) {
			return 3, true
		}
	case 0x9a:
		if s[i+2] == 0xa0 {
			return 3, true
		}
	case 0x9c:
		if s[i+2] == 0x93 || s[i+2] == 0x97 {
			return 3, true
		}
	case 0x9d:
		if s[i+2] == 0xaf {
			return 3, true
		}
	case 0xa7:
		if s[i+2] == 0x96 {
			return 3, true
		}
	}
	return 0, false
}

// cellWidth is lipgloss.Width with a byte-wise fast path: a string whose
// only non-printable bytes open ANSI escapes and whose remaining bytes
// are printable ASCII is one cell per byte outside the escapes, so the
// width is a byte scan with no grapheme walk. Braille chart cells take
// the same scan: one cell per rune, three bytes each. Anything else
// (tab, control, other non-ASCII) falls back to lipgloss.Width
// unchanged, so wide and combining clusters keep their measured
// widths. The frame measures styled ASCII rows (headers, titles,
// counters) and chart rows several times per frame; the walk
// lipgloss.Width pays there is pure overhead.

func cellWidth(s string) int {
	w := 0
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == 0x1b:
			i = escapeEnd(s, i)
		case c >= 0x20 && c <= 0x7e:
			w++
			i++
		case c == 0xc2:
			if i+1 < len(s) && s[i+1] == 0xb7 { // '·'
				w++
				i += 2
				continue
			}
			return lipgloss.Width(s)
		case c == 0xc3:
			if i+1 < len(s) && s[i+1] == 0x97 { // '×'
				w++
				i += 2
				continue
			}
			return lipgloss.Width(s)
		case c == 0xe2:
			if n, ok := narrowAt(s, i); ok {
				w++
				i += n
				continue
			}
			return lipgloss.Width(s)
		default:
			return lipgloss.Width(s)
		}
	}
	return w
}

// cellWidthUpTo is cellWidth for a caller that only needs to know whether
// s fits w columns and, if it does, its width: it stops the byte scan once
// the count passes w and answers w+1, the same over-budget answer a cut
// test reads it for. A string that fits is counted whole, exactly as
// cellWidth counts it, escapes included. The fallback past the budget
// differs from cellWidth's in one way only: a non-ASCII string already
// counted past w by its plain ASCII bytes is over budget whatever its
// wide glyphs measure, so it answers w+1 without the grapheme walk. A
// non-ASCII string still within budget at its first non-ASCII byte falls
// back to lipgloss.Width unchanged, braille chart cells excepted: they
// are one cell per rune on cellWidth's own fast path, so they count
// here too and an over-budget chart row answers w+1 with no walk.
func cellWidthUpTo(s string, w int) int {
	n := 0
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == 0x1b:
			i = escapeEnd(s, i)
		case c >= 0x20 && c <= 0x7e:
			n++
			i++
			if n > w {
				return w + 1
			}
		case c == 0xc2 && n <= w:
			if i+1 < len(s) && s[i+1] == 0xb7 { // '·'
				n++
				i += 2
				if n > w {
					return w + 1
				}
				continue
			}
			return lipgloss.Width(s)
		case c == 0xc3 && n <= w:
			if i+1 < len(s) && s[i+1] == 0x97 { // '×'
				n++
				i += 2
				if n > w {
					return w + 1
				}
				continue
			}
			return lipgloss.Width(s)
		case c == 0xe2 && n <= w:
			if nb, ok := narrowAt(s, i); ok {
				n++
				i += nb
				if n > w {
					return w + 1
				}
				continue
			}
			return lipgloss.Width(s)
		default:
			if n > w {
				return w + 1
			}
			return lipgloss.Width(s)
		}
	}
	return n
}

// spread lays left and right on one row, w columns wide.
func spread(left, right string, w int) string {
	return spreadW(left, cellWidth(left), right, cellWidth(right), w)
}

// spreadW is spread for callers that already hold both widths: the gap is
// arithmetic either way, and re-measuring paid a walk per side.
func spreadW(left string, leftW int, right string, rightW int, w int) string {
	gap := w - leftW - rightW
	if gap < 1 {
		return clip(left, w)
	}
	return left + spaces(gap) + right
}

func pad(s string, w int) string {
	if gap := w - cellWidth(s); gap > 0 {
		return s + spaces(gap)
	}
	return s
}

// trim cuts s to at most w terminal cells, ellipsis included, cutting
// between grapheme clusters: names come from the reviewed repository and
// are neither always ASCII nor single-width. It is clip without the styling.
func trim(s string, w int) string {
	if w <= 0 {
		return ""
	}
	// cellWidthUpTo counts printable ASCII and braille cells in a byte
	// scan and stops past w, where uniseg.StringWidth walked the grapheme
	// state machine for every byte of a name that fits — the common case
	// per lane, feed prefix, and grid cell per frame. Past its fast path
	// it falls back to lipgloss.Width unchanged, so the answer and the
	// cut below are the cellWidthUpTo contract's, not a second measure.
	if cellWidthUpTo(s, w) <= w {
		return s
	}
	if w == 1 {
		return "…"
	}
	var b strings.Builder
	visible := 0
	walkTokens(s, func(tok string) bool {
		// opening byte printable ASCII: walkTokens' run, one byte per cell.
		// The check comes first, verbatim: the width it replaces was
		// reassigned for exactly these tokens.
		var cw int
		if tok[0] >= 0x20 && tok[0] <= 0x7e {
			cw = len(tok)
		} else {
			cw = uniseg.StringWidth(tok)
		}
		if visible+cw > w-1 { // the cut reserves one cell for the ellipsis
			// The fitting prefix of an over-long ASCII run is kept, the
			// same bytes the per-byte walk kept before runs were tokens.
			if visibleASCII(tok) {
				if keep := w - 1 - visible; keep > 0 {
					b.WriteString(tok[:keep])
				}
			}
			return false
		}
		visible += cw
		b.WriteString(tok)
		return true
	})
	return b.String() + "…"
}

func clampi(v, lo, hi int) int {
	return min(max(v, lo), hi)
}

// conflictTotal is every branch the run left for a human, the bounded list
// and what it dropped. The sum saturates at MaxInt rather than wrapping
// negative: conflictsDropped is a plain counter a long run increments per
// dropped entry, and a wrapped total would read as no conflicts at all
// beside the branches conflictNames still names.
func (m *model) conflictTotal() int {
	n := len(m.conflicts)
	if m.conflictsDropped > 0 {
		if n > math.MaxInt-m.conflictsDropped {
			return math.MaxInt
		}
		n += m.conflictsDropped
	}
	return n
}

// conflictNames is the newest branches, one per review, as a person would
// read them: which review left work behind and which branch carries it. The
// feed title counts the branches and the help overlay lists them all; a
// reader in a small terminal gets the newest conflictSummaryMax entries
// (conflicts is appended newest-last), which is the pair they need to go
// and merge one.
func (m *model) conflictNames() string {
	shown := m.conflicts
	if len(shown) > conflictSummaryMax {
		shown = shown[len(shown)-conflictSummaryMax:]
	}
	out := make([]string, 0, len(shown))
	for _, c := range shown {
		review, branch, ok := strings.Cut(c, " (")
		if !ok {
			out = append(out, c)
			continue
		}
		out = append(out, reviewShort(review)+" ("+strings.TrimSuffix(branch, ")")+")")
	}
	line := strings.Join(out, ", ")
	if m.conflictsDropped > 0 {
		line = itoa(m.conflictsDropped) + " older, " + line
	}
	return line
}
