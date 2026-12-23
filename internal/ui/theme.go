// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/rivo/uniseg"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
)

// Palette: Catppuccin Mocha on dark terminals, Latte on light ones. Every
// color that can sit behind text ships as an adaptive pair, and the pairs are
// pinned by test: body, secondary, de-emphasized, and status text clears
// 4.5:1 (WCAG 2.2 AA SC 1.4.3) and instrument strokes clear 3:1 (SC 1.4.11)
// against the base they are drawn on. Borders are decorative chrome carrying
// no information, so they alone are exempt.
var (
	cText  = adaptive("#4c4f69", "#cdd6f4")
	cDim   = adaptive("#6a6d82", "#9399b2")
	cFaint = adaptive("#6b6d7b", "#84889f")
	// cTrack draws the unlit remainder of every meter and the chart's
	// baseline, so it sits between the 3:1 non-text floor and the 4.5:1 text
	// floor on purpose: a step visible enough to read as a stroke, faint
	// enough to read as empty. The light tone is not the 3.00:1 the palette
	// floor lands on exactly, because a stroke with no margin above the floor
	// is one rounding step from failing it.
	cTrack    = adaptive("#7f8391", "#6c7086")
	cBorder   = adaptive("#acb0be", "#45475a")
	cRed      = adaptive("#d20f39", "#f38ba8")
	cGreen    = adaptive("#327d22", "#a6e3a1")
	cYellow   = adaptive("#996214", "#f9e2af")
	cPeach    = adaptive("#bc4a08", "#fab387")
	cBlue     = adaptive("#1d64ef", "#89b4fa")
	cCyan     = adaptive("#0376a3", "#89dceb")
	cTeal     = adaptive("#137a80", "#94e2d5")
	cMagenta  = adaptive("#8839ef", "#cba6f7")
	cPink     = adaptive("#a2528c", "#f5c2e7")
	cLavender = adaptive("#5767c2", "#b4befe")
	// cMark is the path-arrow in assets/mark.svg. Dark is that ink as drawn
	// (#0e96a8). Light is the same hue pulled darker until it clears 4.5:1
	// on Latte. Distinct from cTeal, which stays the Catppuccin instrument
	// tone used in the heat ramp and the agent rotation.
	cMark = adaptive("#0b7988", "#0e96a8")
)

// adaptive pairs a Latte tone for light backgrounds with its Mocha
// counterpart, resolved per terminal at render time.
func adaptive(light, dark string) lipgloss.AdaptiveColor {
	return lipgloss.AdaptiveColor{Light: light, Dark: dark}
}

var (
	// Panel names are chrome: live values inside the title stay independently
	// colored, and the label itself stays dim so it never competes with them.
	styleTitle = lipgloss.NewStyle().Bold(true).Foreground(cDim)
	styleDim   = lipgloss.NewStyle().Foreground(cDim)
	styleFaint = lipgloss.NewStyle().Foreground(cFaint)
	styleTrack = lipgloss.NewStyle().Foreground(cTrack)
	styleValue = lipgloss.NewStyle().Bold(true).Foreground(cText)
	styleOK    = lipgloss.NewStyle().Foreground(cGreen)
	styleWarn  = lipgloss.NewStyle().Foreground(cYellow)
	styleBad   = lipgloss.NewStyle().Foreground(cRed)
	styleInfo  = lipgloss.NewStyle().Foreground(cCyan)
	// Magenta is for diff hunk headers, which already read as "meta" in a
	// unified diff. It is not a chrome accent: keys, titles, and status
	// use the dim/value/info styles the launcher already uses.
	styleMagic = lipgloss.NewStyle().Foreground(cMagenta)
	// Reasoning is real output, but it is not the answer: lavender keeps it
	// legible while visibly subordinate to the text the agent actually wrote,
	// and the italic is what marks it as the agent thinking out loud in every
	// view, so both decisions live here and nowhere else.
	styleThink = lipgloss.NewStyle().Foreground(cLavender).Italic(true)
	// A merge conflict is the one tally a run cannot resolve on its own, and
	// it is the only label in the review tally without a status token of its
	// own: none of the four status styles means "a branch needs a hand".
	styleConflict = lipgloss.NewStyle().Foreground(cPeach)
)

// agentHues is the fixed rotation for per-agent color. One concept, one hue:
// an agent keeps its color in its lane, its review rows, and its feed lines.
var agentHues = []lipgloss.AdaptiveColor{cBlue, cPeach, cTeal, cMagenta, cPink, cYellow, cCyan, cLavender, cGreen}

// brandHues give the agents whose vendor has a recognizable color that color,
// so a lane is identifiable before its name is read. Each is the brand hue
// pulled toward its background until it clears the same 4.5:1 text floor as
// every other token here: a brand is a hint, never a reason to ship
// unreadable text. Agents whose vendor has no such color, or whose color
// would be another one of these, keep the rotation.
var brandHues = map[string]lipgloss.AdaptiveColor{
	"claude": adaptive("#a8471f", "#e08a63"), // Anthropic terracotta
	"codex":  adaptive("#0a6b53", "#3fcfa6"), // OpenAI green
	"gemini": adaptive("#1a56c4", "#7aa9ff"), // Google blue
	"qwen":   adaptive("#5b21b6", "#c4a7fb"), // Qwen violet
	"grok":   adaptive("#3a3a3a", "#e4e4e7"), // xAI monochrome
}

// brandHueOrder fixes the slot index for each brand hue in hueColors so
// hot-path rendering indexes pre-resolved styles directly without hashing
// AdaptiveColor values per cell.
var brandHueOrder = [...]string{"claude", "codex", "gemini", "qwen", "grok"}

const (
	hueSlotDim       uint8 = 0
	hueSlotAgentBase uint8 = 1
	hueSlotBrandBase uint8 = 10
	hueSlotCount     uint8 = 15
)

var hueColors = func() (t [hueSlotCount]lipgloss.AdaptiveColor) {
	t[hueSlotDim] = cDim
	for i, c := range agentHues {
		t[int(hueSlotAgentBase)+i] = c
	}
	for i, name := range brandHueOrder {
		t[int(hueSlotBrandBase)+i] = brandHues[name]
	}
	return t
}()

// brandHueSlot returns the fixed slot index for a vendor's brand hue.
func brandHueSlot(label string) (uint8, bool) {
	tool, _, _ := strings.Cut(label, ":")
	tool, _, _ = strings.Cut(tool, "@")
	// Folded the way agent names fold elsewhere (NFC, lowercase, NFC via
	// fuzzy.FoldKey): a label built by hand as "CLAUDE" or decomposed
	// must hit the same brand row as the folded "claude" ParseSpecs
	// produces, not fall through to the rotation hue.
	if i := slices.Index(brandHueOrder[:], fuzzy.FoldKey(tool)); i >= 0 {
		return hueSlotBrandBase + uint8(i), true
	}
	return 0, false
}

type hueSlotPair struct {
	label string
	slot  uint8
}

// hueMap assigns one stable color per agent label, in first-seen order. A run
// names a handful of agents, so a scan finds one without hashing its label for
// every cell drawn.
type hueMap struct {
	pairs []hueSlotPair
}

func (h *hueMap) find(label string) (uint8, bool) {
	for _, p := range h.pairs {
		if p.label == label {
			return p.slot, true
		}
	}
	return 0, false
}

func (h *hueMap) slot(label string) uint8 {
	if label == "" {
		return hueSlotDim
	}
	if s, ok := h.find(label); ok {
		return s
	}
	// One agent, one hue: labels arrive from agent output and the command
	// line in whatever normalization form typed them, so the composed and
	// decomposed spellings of one name key the same entry instead of
	// taking two hues for one agent.
	label = fuzzy.NFC(label)
	if s, ok := h.find(label); ok {
		return s
	}
	// The vendor color goes to the first agent of that vendor. A second one
	// (two models of the same CLI) takes the rotation instead: telling two
	// lanes apart matters more than showing the brand twice.
	slot, ok := brandHueSlot(label)
	if !ok || slices.ContainsFunc(h.pairs, func(p hueSlotPair) bool { return p.slot == slot }) {
		slot = hueSlotAgentBase + uint8(len(h.pairs)%len(agentHues))
	}
	h.pairs = append(h.pairs, hueSlotPair{label: label, slot: slot})
	return slot
}

// paint draws the label in its own color.
func (h *hueMap) paint(label string) string {
	return paletteNow().hues[h.slot(label)].render(label)
}

// homeLabel is dirLabel's home-prefix shortening, with the home directory
// resolved once per process: a frame draws dirLabel every frame, and
// os.UserHomeDir plus the NFC normalization of a frame-constant home were
// recomputed for every frame. The key is the raw home string, so an
// environment change resolves again; the NFC form is the value the
// comparison needs, stored beside it.
var homeLabel atomic.Pointer[homeResolved]

type homeResolved struct {
	raw  string
	norm string
	ok   bool
}

func homeNormalized() homeResolved {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return homeResolved{}
	}
	if t := homeLabel.Load(); t != nil && t.raw == home {
		return *t
	}
	r := homeResolved{raw: home, norm: fuzzy.NFC(home), ok: true}
	homeLabel.Store(&r)
	return r
}

// dirLabel is a directory as a person recognizes it: the home prefix as "~",
// and long paths cut from the left, since the tail is what identifies a tree.
//
// The path is sanitized here, before it is shortened or measured: the last
// component is the reviewed repository's to name, and cutting from the left
// keeps exactly that component, so a name holding an escape sequence or a
// control character would land on the screen intact. Every pane title that
// shows a directory goes through here, which is why it is cleaned here rather
// than at each caller.
func dirLabel(dir string, w int) string {
	if dir == "" || w <= 0 {
		return ""
	}
	dir = normalize.Sanitize(dir)
	if home := homeNormalized(); home.ok {
		// Compare in NFC: the home path the OS reports and the directory a
		// run was given can spell one name in different normalization forms
		// (a macOS volume answers NFD, a config or shell NFC), and a byte
		// prefix test would then leave the home expanded in full where the
		// short "~" form belongs. Only the comparison is normalized; the
		// remainder is cut from the normalized form, as before.
		ndir := fuzzy.NFC(dir)
		if ndir == home.norm {
			dir = "~"
		} else if rest, ok := strings.CutPrefix(ndir, home.norm+string(os.PathSeparator)); ok {
			dir = "~" + string(os.PathSeparator) + rest
		}
	}
	if visibleASCII(dir) {
		if len(dir) <= w {
			return dir
		}
		if w == 1 {
			return "…"
		}
		return "…" + dir[len(dir)-(w-1):]
	}
	if uniseg.StringWidth(dir) <= w {
		return dir
	}
	if w == 1 {
		return "…"
	}
	// One forward pass collecting cluster byte offsets and widths, then a
	// single slice for the fitting tail: re-measuring the whole remainder
	// after dropping each leading cluster was O(n^2) in path cells, paid
	// every frame the header draws the directory.
	var starts []int
	var widths []int
	total := 0
	rest := dir
	for len(rest) > 0 {
		_, next, width, _ := uniseg.FirstGraphemeClusterInString(rest, -1)
		starts = append(starts, len(dir)-len(rest))
		widths = append(widths, width)
		total += width
		rest = next
	}
	for excess := total - (w - 1); excess > 0 && len(starts) > 0; {
		excess -= widths[0]
		starts, widths = starts[1:], widths[1:]
	}
	if len(starts) == 0 {
		return "…"
	}
	return "…" + dir[starts[0]:]
}

// reviewShort is a review as the screens name it: the -review suffix is noise
// repeated on every cell, lane, and feed line.
func reviewShort(name string) string {
	return strings.TrimSuffix(name, "-review")
}

// itoa renders a counter. strconv.Itoa is the stdlib form: same digits,
// negative included, no formatter walk.
func itoa(n int) string { return strconv.Itoa(n) }

type paletteStyle int

const (
	paletteTitle paletteStyle = iota
	paletteDim
	paletteFaint
	paletteTrack
	paletteValue
	paletteOK
	paletteWarn
	paletteBad
	paletteInfo
	paletteMagic
	paletteThink
	paletteConflict
	paletteStyleCount
)

var paletteStyles = [paletteStyleCount]lipgloss.Style{
	paletteTitle:    styleTitle,
	paletteDim:      styleDim,
	paletteFaint:    styleFaint,
	paletteTrack:    styleTrack,
	paletteValue:    styleValue,
	paletteOK:       styleOK,
	paletteWarn:     styleWarn,
	paletteBad:      styleBad,
	paletteInfo:     styleInfo,
	paletteMagic:    styleMagic,
	paletteThink:    styleThink,
	paletteConflict: styleConflict,
}

type profileKey struct {
	prof termenv.Profile
	dark bool
}

// palette is everything a frame draws with, rendered once for a color profile
// and a background. A frame copies these strings: asking lipgloss for each
// would resolve and convert a color for every cell.
type palette struct {
	key      profileKey
	text     [paletteStyleCount]styledEntry
	hues     [hueSlotCount]styledEntry
	mark     styledEntry
	heat     [len(heatSteps)]styledEntry
	boldHeat [len(heatSteps)]styledEntry
	chart    chartGlyphs
	frame    frameParts
	wordmark string
}

var currentPalette atomic.Pointer[palette]

// paletteNow is the palette for the profile in force. --no-color changes that
// profile, so nothing rendered before it is drawn after it. Two goroutines
// that both find it missing build equal ones.
func paletteNow() *palette {
	r := lipgloss.DefaultRenderer()
	key := profileKey{prof: r.ColorProfile(), dark: r.HasDarkBackground()}
	if p := currentPalette.Load(); p != nil && p.key == key {
		return p
	}
	p := &palette{key: key, mark: colorEntry(cMark), frame: newFrameParts()}
	for i, st := range paletteStyles {
		p.text[i] = newStyledEntry(st)
	}
	for i, c := range hueColors {
		p.hues[i] = colorEntry(c)
	}
	for i, c := range heatSteps {
		p.heat[i] = colorEntry(c)
		p.boldHeat[i] = newStyledEntry(lipgloss.NewStyle().Bold(true).Foreground(c))
		for lit, pattern := range brailleSuffix {
			p.chart[i][lit] = p.heat[i].render(string(rune(0x2800 + pattern)))
		}
	}
	p.chart[len(heatSteps)] = p.chart[0] // the unlit baseline is the track, the ramp's cold end
	p.wordmark = lipgloss.NewStyle().Bold(true).Foreground(cMark).Render("GAUNTLET")
	currentPalette.Store(p)
	return p
}

// styledEntry is a style beside the escapes its text is drawn between. The
// styles here set only foreground, bold, or italic, which lipgloss renders as
// open+text+reset on a single line, so a frame concatenates instead of
// resolving the color, splitting, and measuring per call.
type styledEntry struct {
	st     lipgloss.Style
	format plainFormat
}

// plainFormat is read out of one rendered probe. ok is false when lipgloss
// wraps text some other way, and the writers then ask it for every string.
type plainFormat struct {
	open, reset string
	ok          bool
}

func newStyledEntry(st lipgloss.Style) styledEntry {
	const reset = "\x1b[0m"
	probe := st.Render("x")
	if probe == "x" { // a profile without color
		return styledEntry{st: st, format: plainFormat{ok: true}}
	}
	open, ok := strings.CutSuffix(probe, "x"+reset)
	if !ok {
		return styledEntry{st: st}
	}
	return styledEntry{st: st, format: plainFormat{open: open, reset: reset, ok: true}}
}

func colorEntry(c lipgloss.TerminalColor) styledEntry {
	return newStyledEntry(lipgloss.NewStyle().Foreground(c))
}

func hasTabOrNewline(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= '\r' && (c == '\t' || c == '\n' || c == '\r') {
			return true
		}
	}
	return false
}

// render draws s, leaving a tab or a line break to lipgloss.
func (e *styledEntry) render(s string) string {
	if e.format.ok && !hasTabOrNewline(s) {
		return e.format.open + s + e.format.reset
	}
	return e.st.Render(s)
}

// write writes its parts as one run, drawn as render draws it.
func (e *styledEntry) write(b *strings.Builder, parts ...string) {
	if !e.format.ok || slices.ContainsFunc(parts, hasTabOrNewline) {
		b.WriteString(e.st.Render(strings.Join(parts, "")))
		return
	}
	b.WriteString(e.format.open)
	for _, s := range parts {
		b.WriteString(s)
	}
	b.WriteString(e.format.reset)
}

// writePlain is write for text the caller knows holds no tab or line break: a
// constant, or a string that passed visibleASCII.
func (e *styledEntry) writePlain(b *strings.Builder, s string) {
	if !e.format.ok {
		b.WriteString(e.st.Render(s))
		return
	}
	b.WriteString(e.format.open)
	b.WriteString(s)
	b.WriteString(e.format.reset)
}

// writeBytes is writePlain for a figure formatted into a buffer.
func (e *styledEntry) writeBytes(b *strings.Builder, s []byte) {
	if !e.format.ok {
		b.WriteString(e.st.Render(string(s)))
		return
	}
	b.WriteString(e.format.open)
	b.Write(s)
	b.WriteString(e.format.reset)
}

// writeColumn writes s cut and padded to w cells.
func (e *styledEntry) writeColumn(b *strings.Builder, s string, w int) {
	if visibleASCII(s) && len(s) <= w {
		e.writePlain(b, s)
		writeSpaces(b, w-len(s))
		return
	}
	s = trim(s, w)
	e.write(b, s)
	writeSpaces(b, w-cellWidthUpTo(s, w))
}

func renderPalette(i paletteStyle, s string) string {
	return paletteNow().text[i].render(s)
}

// frameParts is one panel frame's worth of glyphs: a NormalBorder in the
// border tone.
type frameParts struct {
	left, right            string
	topStart, topEnd       string
	bottomStart, bottomEnd string
	// edgeOpen and reset wrap a run of horizontal cells in the border's color
	// once instead of once per cell. Under a profile that draws no color at
	// all both are empty and the run is the bare glyphs.
	edgeOpen, reset string
}

func newFrameParts() frameParts {
	border := colorEntry(cBorder)
	side := border.render("\u2502")
	return frameParts{
		left:        side + " ",
		right:       " " + side,
		topStart:    border.render("\u250c"),
		topEnd:      border.render("\u2510"),
		bottomStart: border.render("\u2514"),
		bottomEnd:   border.render("\u2518"),
		edgeOpen:    border.format.open,
		reset:       border.format.reset,
	}
}

// frameEdge is a run of n horizontal border cells between two corners. The
// library draws this row a rune at a time, measuring each one as it goes; a
// border cell is one cell wide and one glyph long whatever the profile under
// it, so the run is one copy and one wrap.
func frameEdge(t *frameParts, n int) string {
	if n <= 0 {
		return ""
	}
	return t.edgeOpen + edgeRun.of(n) + t.reset
}

// glyphRun is a prebuilt run of one glyph. A frame draws the same few runs over
// and over, so a run is a slice of it, and only one past its end is built.
type glyphRun struct{ glyph, run string }

func newGlyphRun(glyph string, n int) glyphRun {
	return glyphRun{glyph: glyph, run: strings.Repeat(glyph, n)}
}

// of is n glyphs. A negative count is no run at all: a pane width past its
// chrome (w-4 at a tiny pane) reaches here as one, and a repeat would panic.
func (r glyphRun) of(n int) string {
	switch {
	case n <= 0:
		return ""
	case n <= len(r.run)/len(r.glyph):
		return r.run[:n*len(r.glyph)]
	}
	return strings.Repeat(r.glyph, n)
}

var (
	edgeRun  = newGlyphRun("\u2500", 512)
	spaceRun = newGlyphRun(" ", 512)
)

func spaces(n int) string { return spaceRun.of(n) }

func writeSpaces(b *strings.Builder, n int) {
	if n > 0 {
		b.WriteString(spaces(n))
	}
}

// endRow pads a row by gap cells and closes it, line break included.
func (f *frameParts) endRow(out *strings.Builder, gap int) {
	writeSpaces(out, gap)
	out.WriteString(f.right)
	out.WriteByte('\n')
}

func writeBlankFrameRows(out *strings.Builder, f *frameParts, innerW, n int) {
	for range n {
		out.WriteString(f.left)
		f.endRow(out, innerW)
	}
}

// panel wraps content in a titled instrument frame, forcing exact inner
// dimensions.
//
// The frame is drawn here rather than by lipgloss's border, and the body never
// reaches lipgloss at all. A border over a block this package has already cut
// to an exact width re-measures every one of its rows to find the width it
// was told, and a profile of a busy dashboard put two thirds of a frame's CPU
// there, at ten frames a second for the life of a run. What is drawn is the
// frame lipgloss was drawing: a corner, that width of horizontal, a corner,
// and then a left glyph, the padding, the row, the padding, and a right glyph
// on every line, each piece in the border's own escape sequence.
// TestPanelEqualsLipglossFrame holds that against the library's own border,
// as drawn; the horizontal edge is the one place the two differ in bytes for
// the same picture, and TestFrameTableMatchesTheBorderItReplaces holds the
// glyph table and edge separately.
func panel(title, content string, innerW, innerH int) string {
	f := &paletteNow().frame
	rows := paddedLines(content, innerW, innerH)
	for i, row := range rows {
		rows[i] = f.left + row + f.right
	}
	// The edge spans the two padding spaces inside the verticals and the
	// content, which is innerW+2 cells wide with a corner at each end.
	edge := frameEdge(f, max(innerW+2, 1))
	// The title is held to the frame's own width and left at whatever length
	// it is: a panel's title is the text and nothing else, and the two
	// pickers' panes read it as such. The dashboard, where a short title has to
	// come out the width of the rows under it, fills it out on the way past.
	return clipEllipsis(renderPalette(paletteTitle, title), innerW+panelBorderColumns) +
		"\n" + f.topStart + edge + f.topEnd + "\n" +
		strings.Join(rows, "\n") + "\n" +
		f.bottomStart + edge + f.bottomEnd
}

// writeClippedFrameRow writes a styled row cut or padded to innerW cells. Tabs
// and trailing CRs are normalized as paddedLines does.
func writeClippedFrameRow(out *strings.Builder, f *frameParts, ln string, innerW int) {
	ln = strings.TrimRight(strings.ReplaceAll(ln, "\t", spaces(tabCells)), "\r")
	out.WriteString(f.left)
	w := cellWidthUpTo(ln, innerW)
	if w <= innerW {
		out.WriteString(ln)
	} else {
		w = writeClipNarrowW(out, ln, innerW)
	}
	f.endRow(out, innerW-w)
}

// tabCells is how wide a tab is once a row is drawn. lipgloss expands tabs to
// four spaces before a style measures anything, and a row carrying one that
// reached the border intact would be a cell short of the frame it sits in.
const tabCells = 4

// paddedLines forces content to exactly innerW columns and innerH rows. The
// first two rewrites are the ones lipgloss applies to a style it renders, and
// they have to stay ahead of the measurement: a \r\n left in a row ends it a
// cell early, and a tab is one byte that would be counted as one cell where
// the renderer draws four.
func paddedLines(content string, innerW, innerH int) []string {
	// Both rewrites copy the whole block even when nothing matches, and a
	// panel's content carries neither a tab nor a CRLF on the frame path
	// (every builder under it writes bare \n lines), so the copy is paid
	// only for a block that actually carries one.
	if strings.Contains(content, "\r\n") {
		content = strings.ReplaceAll(content, "\r\n", "\n")
	}
	if strings.Contains(content, "\t") {
		content = strings.ReplaceAll(content, "\t", strings.Repeat(" ", tabCells))
	}
	lines := strings.Split(content, "\n")
	innerH = max(innerH, 0)
	if len(lines) > innerH {
		lines = lines[:innerH]
	}
	for i, ln := range lines {
		ln = strings.TrimRight(ln, "\r")
		// One measurement per line, stopped at the budget: a line past
		// innerW is cut below whatever it measures, so counting it whole
		// paid the grapheme walk for a number nothing reads. A frame
		// measures every row of every panel twice over when the width is
		// asked for once here and again inside clip.
		w := cellWidthUpTo(ln, innerW)
		switch {
		case innerW <= 0:
			ln, w = "", 0
		case w > innerW:
			// A cut lands on a cluster boundary, so it can come up short of
			// innerW (two 2-cell glyphs do not fit in 5). clipNarrowW hands
			// back the kept width the cut already counted, so the result
			// is padded from that count, not a second walk over it.
			ln, w = clipNarrowW(ln, innerW)
		}
		lines[i] = ln + spaces(innerW-w)
	}
	if n := innerH - len(lines); n > 0 {
		blank := spaces(innerW)
		for range n {
			lines = append(lines, blank)
		}
	}
	return lines
}

// heatSteps is the ramp as an indexed table, cold to hot, so a hot loop can
// name the color it drew a cell in by index instead of asking lipgloss for a
// value on every cell of every frame.
var heatSteps = [...]lipgloss.AdaptiveColor{cTrack, cTeal, cCyan, cGreen, cYellow, cRed}

// heatBands are the ramp's cut points: the cold end covers everything up to
// and including the first, and each later entry opens the step above it. One
// fewer entry than heatSteps has colors; the assertion keeps a color added to
// one table and not the other a build failure rather than a ramp whose last
// step never renders.
var heatBands = [...]float64{0.02, 0.25, 0.5, 0.72, 0.88}

var _ = [1]struct{}{}[len(heatBands)-len(heatSteps)+1]

// heatIndex maps 0..1 intensity onto the ramp, cold to hot. Reserved for
// magnitude and health; never used decoratively. The cold end stops at the
// track tone, not a near-background one: every dot it renders is an
// instrument stroke and must clear 3:1 (SC 1.4.11).
func heatIndex(f float64) int {
	if !(f > heatBands[0]) {
		return 0
	}
	for i := 1; i < len(heatBands); i++ {
		if f < heatBands[i] {
			return i
		}
	}
	return len(heatSteps) - 1
}

// chartGlyphs is every braille cell the chart can draw, once per color it
// draws one in: the heat ramp's steps in table order, and the dim track an
// unlit baseline is stroked with. Indexed by step, not by color: lipgloss's
// colors are interface values, and a map keyed on one would hash a string per
// lookup and allocate the interface twice.
type chartGlyphs [len(heatSteps) + 1][len(brailleSuffix)]string

// wordmark is the name in the path-arrow teal of assets/mark.svg, one hue.
func wordmark() string { return paletteNow().wordmark }
