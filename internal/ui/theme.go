// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"maps"
	"os"
	"strconv"
	"strings"
	"sync"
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

	// panelStyle is the frame panel used to draw and no longer does: it is the
	// library's own border, padding included, and it is kept as the oracle
	// the panel tests (TestPanelEqualsLipglossFrame and kin) measure the
	// hand-drawn frame against. Nothing renders with it.
	panelStyle = lipgloss.NewStyle().
			Border(lipgloss.NormalBorder()).
			BorderForeground(cBorder).
			Padding(0, 1)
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

var brandHueSlots = map[string]uint8{
	"claude": hueSlotBrandBase + 0,
	"codex":  hueSlotBrandBase + 1,
	"gemini": hueSlotBrandBase + 2,
	"qwen":   hueSlotBrandBase + 3,
	"grok":   hueSlotBrandBase + 4,
}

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
	s, ok := brandHueSlots[fuzzy.FoldKey(tool)]
	return s, ok
}

type hueSlotPair struct {
	label string
	slot  uint8
}

// hueMap assigns one stable color per agent label, in first-seen order.
type hueMap struct {
	mu     sync.RWMutex
	order  []string
	byName map[string]lipgloss.AdaptiveColor
	bySlot map[string]uint8
	taken  map[lipgloss.AdaptiveColor]bool
	snap   atomic.Pointer[[]hueSlotPair]
}

func newHueMap() *hueMap {
	return &hueMap{
		byName: map[string]lipgloss.AdaptiveColor{},
		bySlot: map[string]uint8{},
	}
}

func (h *hueMap) slot(label string) uint8 {
	if label == "" {
		return hueSlotDim
	}
	// One agent, one hue: labels arrive from agent output and the command
	// line in whatever normalization form typed them, so the composed and
	// decomposed spellings of one name key the same entry instead of
	// taking two hues for one agent. An immutable snapshot slice lets the
	// hot render path resolve small agent sets lock-free without hashing.
	if pairs := h.snap.Load(); pairs != nil {
		if len(*pairs) <= 16 {
			for _, p := range *pairs {
				if p.label == label {
					return p.slot
				}
			}
		} else {
			h.mu.RLock()
			s, ok := h.bySlot[label]
			h.mu.RUnlock()
			if ok {
				return s
			}
		}
	}
	if !fuzzy.IsASCII(label) {
		label = fuzzy.NFC(label)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byName == nil {
		h.byName = map[string]lipgloss.AdaptiveColor{}
	}
	if h.bySlot == nil {
		h.bySlot = map[string]uint8{}
	}
	if s, ok := h.bySlot[label]; ok {
		return s
	}
	// The vendor color goes to the first agent of that vendor. A second one
	// (two models of the same CLI) takes the rotation instead: telling two
	// lanes apart matters more than showing the brand twice.
	slot, ok := brandHueSlot(label)
	var c lipgloss.AdaptiveColor
	if ok {
		c = hueColors[slot]
	}
	if !ok || h.taken[c] {
		slot = hueSlotAgentBase + uint8(len(h.order)%len(agentHues))
		c = hueColors[slot]
	}
	if h.taken == nil {
		h.taken = map[lipgloss.AdaptiveColor]bool{}
	}
	h.taken[c] = true
	h.order = append(h.order, label)
	h.byName[label] = c
	h.bySlot[label] = slot
	var next []hueSlotPair
	if prev := h.snap.Load(); prev != nil {
		next = make([]hueSlotPair, len(*prev)+1)
		copy(next, *prev)
		next[len(*prev)] = hueSlotPair{label: label, slot: slot}
	} else {
		next = []hueSlotPair{{label: label, slot: slot}}
	}
	h.snap.Store(&next)
	return slot
}

func (h *hueMap) get(label string) lipgloss.AdaptiveColor {
	return hueColors[h.slot(label)]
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

// plainFormat is one style's escape open and close, for a style that only
// sets foreground, bold, or italic: lipgloss.Render then emits exactly
// open+text+reset for a single line (empty text included), so the frame
// concatenates instead of re-resolving the color, splitting, and measuring
// per call. ok is false for any other style, and callers fall back to
// Render: the derivation renders one probe string and verifies the shape,
// so a library change that wraps differently stays correct.
type plainFormat struct {
	open, reset string
	ok          bool
}

// itoa renders a counter. strconv.Itoa is the stdlib form: same digits,
// negative included, no formatter walk.
func itoa(n int) string { return strconv.Itoa(n) }

func plainOf(st lipgloss.Style) plainFormat {
	if st.GetBackground() != (lipgloss.NoColor{}) || st.GetWidth() != 0 || st.GetHeight() != 0 ||
		st.GetUnderline() || st.GetStrikethrough() || st.GetReverse() || st.GetBlink() || st.GetFaint() ||
		st.GetInline() || st.GetMaxWidth() != 0 || st.GetMaxHeight() != 0 || st.GetTransform() != nil {
		return plainFormat{}
	}
	if t, r, b, l := st.GetPadding(); t != 0 || r != 0 || b != 0 || l != 0 {
		return plainFormat{}
	}
	if t, r, b, l := st.GetMargin(); t != 0 || r != 0 || b != 0 || l != 0 {
		return plainFormat{}
	}
	if _, top, right, bottom, left := st.GetBorder(); top || right || bottom || left {
		return plainFormat{}
	}
	probe := st.Render("x")
	if probe == "x" {
		// Ascii profile: Render is the identity, so the format is empty
		// on both ends and concatenation returns the text unchanged.
		return plainFormat{ok: true}
	}
	reset := "\x1b[0m"
	open, tail, found := strings.Cut(probe, reset)
	if !found || tail != "" || !strings.HasSuffix(open, "x") {
		return plainFormat{}
	}
	return plainFormat{open: strings.TrimSuffix(open, "x"), reset: reset, ok: true}
}

// renderPlainBold is renderPlain for a bold style created per call from fg:
// the dashboard's activity marker builds one every frame, and building a
// Style re-resolves the color against the profile each time. The plainFormat
// cache is keyed by (fg, profile, dark, bold=true) directly, so no Style is
// built on a hit; a miss derives the format from a Style built once there and
// caches it. Byte-identical to
// renderPlain(lipgloss.NewStyle().Bold(true).Foreground(fg), s): plainOf
// resolves the same probe, and the fast path is open+s+reset when f.ok.
// Dropped by SetMonochrome with the other per-profile tables.
func plainFormatBoldFor(key colorKey) plainFormat {
	if t := plainFormats.Load(); t != nil {
		if f, ok := (*t)[key]; ok {
			return f
		}
	}
	plainFormatsMu.Lock()
	t := plainFormats.Load()
	if t != nil {
		if f, ok := (*t)[key]; ok {
			plainFormatsMu.Unlock()
			return f
		}
	}
	st := lipgloss.NewStyle().Bold(true).Foreground(key.c)
	f := plainOf(st)
	next := make(map[colorKey]plainFormat, lenMap(t)+1)
	if t != nil {
		maps.Copy(next, *t)
	}
	next[key] = f
	plainFormats.Store(&next)
	plainFormatsMu.Unlock()
	return f
}

// writePlainBoldBytes writes renderPlainBold(fg, string(s)) directly into b
// without allocating an intermediate string when s carries no control whitespace.
func writePlainBoldBytes(b *strings.Builder, key profileKey, fg lipgloss.TerminalColor, s []byte) {
	f := plainFormatBoldFor(colorKey{c: fg, prof: key.prof, dark: key.dark, bold: true})
	if f.ok && !bytesHasControlWS(s) {
		b.WriteString(f.open)
		b.Write(s)
		b.WriteString(f.reset)
		return
	}
	b.WriteString(lipgloss.NewStyle().Bold(true).Foreground(fg).Render(string(s)))
}

func lenMap[K comparable, V any](p *map[K]V) int {
	if p == nil {
		return 0
	}
	return len(*p)
}

// renderPlain renders s in st's format when st is a plain style: text with
// a tab, newline, or carriage return goes through Render, which rewrites
// those (tab expansion, per-line wrapping) in ways concatenation must not
// paper over. A plain style under Ascii has empty open and reset, so the
// fast path is the identity Render itself returns.
func renderPlain(st lipgloss.Style, s string) string {
	// Only styles this package built from a color (and bold, for the
	// activity marker) reach here; palette styles render through
	// renderPalette, whose format is keyed by the style itself. The key
	// carries the bold and italic bits plainOf allows, so a bold style
	// never takes a plain foreground's format.
	f := plainFormatOf(styleBits{st: st})
	if f.ok && !hasTabOrNewline(s) {
		return f.open + s + f.reset
	}
	return st.Render(s)
}

// plainFormats caches one plainFormat per color, keyed by color profile
// and background with it: those two are what a format's escapes are
// resolved against (an adaptive color picks its light or dark tone by
// background), so a cache keyed on the color alone would serve TrueColor
// escapes under Ascii, or a dark tone on a light terminal, after a change
// the cache was not told about. Published as immutable snapshots so readers
// are lock-free; SetMonochrome drops the table with the other per-profile ones.
var plainFormats atomic.Pointer[map[colorKey]plainFormat]
var plainFormatsMu sync.Mutex

type colorKey struct {
	c    lipgloss.TerminalColor
	prof termenv.Profile
	dark bool
	bold bool
	ital bool
}

type styleBits struct{ st lipgloss.Style }

func plainFormatOf(b styleBits) plainFormat {
	key := colorKey{c: b.st.GetForeground(), prof: lipgloss.DefaultRenderer().ColorProfile(),
		dark: lipgloss.DefaultRenderer().HasDarkBackground(),
		bold: b.st.GetBold(), ital: b.st.GetItalic()}
	if t := plainFormats.Load(); t != nil {
		if f, ok := (*t)[key]; ok {
			return f
		}
	}
	plainFormatsMu.Lock()
	t := plainFormats.Load()
	if t != nil {
		if f, ok := (*t)[key]; ok {
			plainFormatsMu.Unlock()
			return f
		}
	}
	f := plainOf(b.st)
	next := make(map[colorKey]plainFormat, lenMap(t)+1)
	if t != nil {
		maps.Copy(next, *t)
	}
	next[key] = f
	plainFormats.Store(&next)
	plainFormatsMu.Unlock()
	return f
}

// paletteFormats is the plainFormat of each fixed style above, resolved
// against the profile and background in force. Resolved lazily per pair
// rather than at init: the profile is only settled when the renderer is,
// and an init-time table would freeze the detection-time escapes for the
// life of the process. Published as immutable snapshots so hot-path reads
// are lock-free; a style whose format cannot be derived (ok false) renders
// through lipgloss every time, as before.
var paletteFormats atomic.Pointer[map[profileKey][paletteStyleCount]plainFormat]
var paletteFormatsMu sync.Mutex

type profileKey struct {
	prof termenv.Profile
	dark bool
}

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

func paletteStyleOf(i paletteStyle) lipgloss.Style {
	switch i {
	case paletteTitle:
		return styleTitle
	case paletteDim:
		return styleDim
	case paletteFaint:
		return styleFaint
	case paletteTrack:
		return styleTrack
	case paletteValue:
		return styleValue
	case paletteOK:
		return styleOK
	case paletteWarn:
		return styleWarn
	case paletteBad:
		return styleBad
	case paletteInfo:
		return styleInfo
	case paletteMagic:
		return styleMagic
	case paletteThink:
		return styleThink
	default:
		return styleConflict
	}
}

type paletteLastEntry struct {
	key profileKey
	fs  [paletteStyleCount]plainFormat
}

var paletteLast atomic.Pointer[paletteLastEntry]

func hasTabOrNewline(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= '\r' && (c == '\t' || c == '\n' || c == '\r') {
			return true
		}
	}
	return false
}

func currentProfileKey() profileKey {
	r := lipgloss.DefaultRenderer()
	return profileKey{prof: r.ColorProfile(), dark: r.HasDarkBackground()}
}

func paletteTableFor(key profileKey) [paletteStyleCount]plainFormat {
	if last := paletteLast.Load(); last != nil && last.key == key {
		return last.fs
	}
	if t := paletteFormats.Load(); t != nil {
		if fs, ok := (*t)[key]; ok {
			paletteLast.Store(&paletteLastEntry{key: key, fs: fs})
			return fs
		}
	}
	paletteFormatsMu.Lock()
	t := paletteFormats.Load()
	if t != nil {
		if fs, ok := (*t)[key]; ok {
			paletteLast.Store(&paletteLastEntry{key: key, fs: fs})
			paletteFormatsMu.Unlock()
			return fs
		}
	}
	var fs [paletteStyleCount]plainFormat
	for j := range paletteStyleCount {
		fs[j] = plainOf(paletteStyleOf(j))
	}
	next := make(map[profileKey][paletteStyleCount]plainFormat, lenMap(t)+1)
	if t != nil {
		maps.Copy(next, *t)
	}
	next[key] = fs
	paletteFormats.Store(&next)
	paletteLast.Store(&paletteLastEntry{key: key, fs: fs})
	paletteFormatsMu.Unlock()
	return fs
}

func paletteFormat(i paletteStyle) plainFormat {
	return paletteTableFor(currentProfileKey())[i]
}

func renderPalette(i paletteStyle, s string) string {
	if f := paletteFormat(i); f.ok && !hasTabOrNewline(s) {
		return f.open + s + f.reset
	}
	return paletteStyleOf(i).Render(s)
}

// writePalette writes renderPalette(i, s) directly into b without allocating
// an intermediate concatenated string on the common single-line path.
func writePalette(b *strings.Builder, i paletteStyle, s string) {
	if f := paletteFormat(i); f.ok && !hasTabOrNewline(s) {
		b.WriteString(f.open)
		b.WriteString(s)
		b.WriteString(f.reset)
		return
	}
	b.WriteString(paletteStyleOf(i).Render(s))
}

func writePaletteWith(b *strings.Builder, pal *[paletteStyleCount]plainFormat, i paletteStyle, s string) {
	if f := pal[i]; f.ok && !hasTabOrNewline(s) {
		if f.open != "" {
			b.WriteString(f.open)
		}
		b.WriteString(s)
		if f.reset != "" {
			b.WriteString(f.reset)
		}
		return
	}
	b.WriteString(paletteStyleOf(i).Render(s))
}

// writePalettePlain writes s using pal[i] when the caller already guarantees
// s carries no tab, newline, or carriage return (constants or visibleASCII).
func writePalettePlain(b *strings.Builder, pal *[paletteStyleCount]plainFormat, i paletteStyle, s string) {
	if f := pal[i]; f.ok {
		if f.open != "" {
			b.WriteString(f.open)
		}
		b.WriteString(s)
		if f.reset != "" {
			b.WriteString(f.reset)
		}
		return
	}
	b.WriteString(paletteStyleOf(i).Render(s))
}

func writePaletteBytesWith(b *strings.Builder, pal *[paletteStyleCount]plainFormat, i paletteStyle, s []byte) {
	if f := pal[i]; f.ok && !bytesHasControlWS(s) {
		if f.open != "" {
			b.WriteString(f.open)
		}
		b.Write(s)
		if f.reset != "" {
			b.WriteString(f.reset)
		}
		return
	}
	b.WriteString(paletteStyleOf(i).Render(string(s)))
}

func writePaletteBytesPlain(b *strings.Builder, pal *[paletteStyleCount]plainFormat, i paletteStyle, s []byte) {
	if f := pal[i]; f.ok {
		if f.open != "" {
			b.WriteString(f.open)
		}
		b.Write(s)
		if f.reset != "" {
			b.WriteString(f.reset)
		}
		return
	}
	b.WriteString(paletteStyleOf(i).Render(string(s)))
}

func writePalettePartsWith(b *strings.Builder, pal *[paletteStyleCount]plainFormat, i paletteStyle, a, c string) {
	if f := pal[i]; f.ok && !hasTabOrNewline(a) && !hasTabOrNewline(c) {
		if f.open != "" {
			b.WriteString(f.open)
		}
		b.WriteString(a)
		b.WriteString(c)
		if f.reset != "" {
			b.WriteString(f.reset)
		}
		return
	}
	b.WriteString(paletteStyleOf(i).Render(a + c))
}

func bytesHasControlWS(s []byte) bool {
	for _, c := range s {
		if c <= '\r' && (c == '\t' || c == '\n' || c == '\r') {
			return true
		}
	}
	return false
}

// styledStyles caches one entry per color: the Style built from it and the
// plainFormat profile renders it under, resolved beside it. The dashboard
// calls styled per grid cell, lane prefix, and feed prefix on every frame;
// published as immutable snapshots so hot-path reads are lock-free. The
// format is stored with the profile it was resolved under and re-resolved
// when that changes, so a format built under TrueColor is never served under
// Ascii. Dropped by SetMonochrome with the other per-profile tables, as before.
type styledEntry struct {
	st     lipgloss.Style
	format plainFormat
	prof   termenv.Profile
	dark   bool
}

var styledStyles atomic.Pointer[map[lipgloss.TerminalColor]styledEntry]
var styledStylesMu sync.Mutex

// adaptiveStyles mirrors styledStyles keyed by concrete AdaptiveColor so
// callers holding an AdaptiveColor avoid interface boxing on every cell.
// adaptiveLast caches the active profile's immutable snapshot so hot-path
// callers that already resolved profileKey read without re-querying
// lipgloss.DefaultRenderer.
type adaptiveSnapshot struct {
	key profileKey
	m   map[lipgloss.AdaptiveColor]styledEntry
}

var adaptiveStyles atomic.Pointer[map[lipgloss.AdaptiveColor]styledEntry]
var adaptiveLast atomic.Pointer[adaptiveSnapshot]
var adaptiveStylesMu sync.Mutex

func adaptiveStyledEntryFor(key profileKey, c lipgloss.AdaptiveColor) styledEntry {
	if snap := adaptiveLast.Load(); snap != nil && snap.key == key {
		if e, ok := snap.m[c]; ok && e.prof == key.prof && e.dark == key.dark {
			return e
		}
	}
	if t := adaptiveStyles.Load(); t != nil {
		if e, ok := (*t)[c]; ok && e.prof == key.prof && e.dark == key.dark {
			adaptiveLast.Store(&adaptiveSnapshot{key: key, m: *t})
			return e
		}
	}
	adaptiveStylesMu.Lock()
	t := adaptiveStyles.Load()
	var e styledEntry
	var ok bool
	if t != nil {
		e, ok = (*t)[c]
	}
	if !ok || e.prof != key.prof || e.dark != key.dark {
		if !ok {
			e.st = lipgloss.NewStyle().Foreground(c)
		}
		e.format = plainOf(e.st)
		e.prof, e.dark = key.prof, key.dark
		next := make(map[lipgloss.AdaptiveColor]styledEntry, lenMap(t)+1)
		if t != nil {
			maps.Copy(next, *t)
		}
		next[c] = e
		adaptiveStyles.Store(&next)
		adaptiveLast.Store(&adaptiveSnapshot{key: key, m: next})
	} else if t != nil {
		adaptiveLast.Store(&adaptiveSnapshot{key: key, m: *t})
	}
	adaptiveStylesMu.Unlock()
	return e
}

// hueStyleTable holds every agent hue and heat-ramp styledEntry pre-resolved
// for one (profile, dark) pair so hot-path dashboard rendering indexes a
// fixed array instead of hashing AdaptiveColor values in a map per cell.
// Dropped by SetMonochrome with the other per-profile tables.
type hueStyleTable struct {
	key  profileKey
	hues [hueSlotCount]styledEntry
	heat [len(heatSteps)]styledEntry
}

var hueStyleTables atomic.Pointer[map[profileKey]*hueStyleTable]
var hueStyleLast atomic.Pointer[hueStyleTable]
var hueStyleTablesMu sync.Mutex

func hueTableFor(key profileKey) *hueStyleTable {
	if last := hueStyleLast.Load(); last != nil && last.key == key {
		return last
	}
	if t := hueStyleTables.Load(); t != nil {
		if tbl, ok := (*t)[key]; ok {
			hueStyleLast.Store(tbl)
			return tbl
		}
	}
	hueStyleTablesMu.Lock()
	t := hueStyleTables.Load()
	if t != nil {
		if tbl, ok := (*t)[key]; ok {
			hueStyleLast.Store(tbl)
			hueStyleTablesMu.Unlock()
			return tbl
		}
	}
	tbl := &hueStyleTable{key: key}
	for i, c := range hueColors {
		st := lipgloss.NewStyle().Foreground(c)
		tbl.hues[i] = styledEntry{
			st:     st,
			format: plainOf(st),
			prof:   key.prof,
			dark:   key.dark,
		}
	}
	for i, c := range heatAdaptiveSteps {
		st := lipgloss.NewStyle().Foreground(c)
		tbl.heat[i] = styledEntry{
			st:     st,
			format: plainOf(st),
			prof:   key.prof,
			dark:   key.dark,
		}
	}
	next := make(map[profileKey]*hueStyleTable, lenMap(t)+1)
	if t != nil {
		maps.Copy(next, *t)
	}
	next[key] = tbl
	hueStyleTables.Store(&next)
	hueStyleLast.Store(tbl)
	hueStyleTablesMu.Unlock()
	return tbl
}

func writeStyledEntry(b *strings.Builder, e *styledEntry, s string) {
	if e.format.ok && !hasTabOrNewline(s) {
		if e.format.open != "" {
			b.WriteString(e.format.open)
		}
		b.WriteString(s)
		if e.format.reset != "" {
			b.WriteString(e.format.reset)
		}
		return
	}
	b.WriteString(e.st.Render(s))
}

func writeStyledEntryPlain(b *strings.Builder, e *styledEntry, s string) {
	if e.format.ok {
		if e.format.open != "" {
			b.WriteString(e.format.open)
		}
		b.WriteString(s)
		if e.format.reset != "" {
			b.WriteString(e.format.reset)
		}
		return
	}
	b.WriteString(e.st.Render(s))
}

func writeStyledEntryBytesPlain(b *strings.Builder, e *styledEntry, s []byte) {
	if e.format.ok {
		if e.format.open != "" {
			b.WriteString(e.format.open)
		}
		b.Write(s)
		if e.format.reset != "" {
			b.WriteString(e.format.reset)
		}
		return
	}
	b.WriteString(e.st.Render(string(s)))
}

func writeStyledEntryPadded(b *strings.Builder, e *styledEntry, s string, padN int) {
	if e.format.ok && !hasTabOrNewline(s) {
		if e.format.open != "" {
			b.WriteString(e.format.open)
		}
		b.WriteString(s)
		if padN > 0 {
			b.WriteString(spaces(padN))
		}
		if e.format.reset != "" {
			b.WriteString(e.format.reset)
		}
		return
	}
	if padN > 0 {
		s += spaces(padN)
	}
	b.WriteString(e.st.Render(s))
}

func writeStyledEntryPaddedPlain(b *strings.Builder, e *styledEntry, s string, padN int) {
	if e.format.ok {
		if e.format.open != "" {
			b.WriteString(e.format.open)
		}
		b.WriteString(s)
		if padN > 0 {
			b.WriteString(spaces(padN))
		}
		if e.format.reset != "" {
			b.WriteString(e.format.reset)
		}
		return
	}
	if padN > 0 {
		s += spaces(padN)
	}
	b.WriteString(e.st.Render(s))
}

func styled(c lipgloss.TerminalColor, s string) string {
	r := lipgloss.DefaultRenderer()
	key := profileKey{prof: r.ColorProfile(), dark: r.HasDarkBackground()}
	if t := styledStyles.Load(); t != nil {
		if e, ok := (*t)[c]; ok && e.prof == key.prof && e.dark == key.dark {
			if e.format.ok && !hasTabOrNewline(s) {
				return e.format.open + s + e.format.reset
			}
			return e.st.Render(s)
		}
	}
	styledStylesMu.Lock()
	t := styledStyles.Load()
	var e styledEntry
	var ok bool
	if t != nil {
		e, ok = (*t)[c]
	}
	if !ok || e.prof != key.prof || e.dark != key.dark {
		if !ok {
			e.st = lipgloss.NewStyle().Foreground(c)
		}
		e.format = plainOf(e.st)
		e.prof, e.dark = key.prof, key.dark
		next := make(map[lipgloss.TerminalColor]styledEntry, lenMap(t)+1)
		if t != nil {
			maps.Copy(next, *t)
		}
		next[c] = e
		styledStyles.Store(&next)
	}
	styledStylesMu.Unlock()
	if e.format.ok && !hasTabOrNewline(s) {
		return e.format.open + s + e.format.reset
	}
	return e.st.Render(s)
}

// The frame's own glyphs. They are constants -- a NormalBorder in the border
// tone -- and every one of them is the same escape sequence on every frame of
// every run, so a frame costs one copy per piece rather than a style
// resolution. They are built on first use and dropped whenever the profile
// under them changes, which is what SetMonochrome does: a frame drawn in
// color and reused under --no-color would leave a border the flag asked to be
// rid of.
var frameGlyphs atomic.Pointer[frameParts]
var frameGlyphsMu sync.Mutex

// frameParts is one panel frame's worth of glyphs.
type frameParts struct {
	side                   string
	pad                    string
	left, right            string
	topStart, topEnd       string
	bottomStart, bottomEnd string
	// edgeOpen and reset wrap a run of horizontal cells in the border's color
	// once instead of once per cell. Under a profile that draws no color at
	// all both are empty and the run is the bare glyphs.
	edgeOpen, reset string
}

// frameTable is the glyph table for the profile in force, built on first use.
// Lipgloss detects the terminal's profile once and caches it, so for every run
// but the one that changed it, this returns the same table.
func frameTable() *frameParts {
	if t := frameGlyphs.Load(); t != nil {
		return t
	}
	// Serialize builders: an unsynchronized build-and-Store raced, with the
	// last Store winning while an earlier builder returned its own table, so
	// two tables for one profile lived at once.
	frameGlyphsMu.Lock()
	defer frameGlyphsMu.Unlock()
	if t := frameGlyphs.Load(); t != nil {
		return t
	}
	side := styled(cBorder, "\u2502")
	t := &frameParts{
		side:        side,
		pad:         " ",
		left:        side + " ",
		right:       " " + side,
		topStart:    styled(cBorder, "\u250c"),
		topEnd:      styled(cBorder, "\u2510"),
		bottomStart: styled(cBorder, "\u2514"),
		bottomEnd:   styled(cBorder, "\u2518"),
	}
	// One horizontal cell is its open sequence, the glyph, and its reset; a
	// run of them is that open sequence, the glyphs, and one reset. The
	// rendered cell ends in the reset the style closes with, so the open
	// sequence is everything before the last one, and a profile that renders
	// no color at all leaves both empty -- which is why the table is built per
	// profile rather than once at init.
	const reset = "\x1b[0m"
	cell := styled(cBorder, "\u2500")
	if open, tail, ok := strings.Cut(cell, reset); ok && strings.HasSuffix(open, "\u2500") {
		t.edgeOpen = strings.TrimSuffix(open, "\u2500")
		t.reset = tail
	}
	frameGlyphs.Store(t)
	return t
}

// frameEdge is a run of n horizontal border cells between two corners. The
// library draws this row a rune at a time, measuring each one as it goes; a
// border cell is one cell wide and one glyph long whatever the profile under
// it, so the run is one copy and one wrap.
func frameEdge(t *frameParts, n int) string {
	if n <= 0 {
		return ""
	}
	if n < len(edgeRuns) {
		return t.edgeOpen + edgeRuns[n] + t.reset
	}
	return t.edgeOpen + strings.Repeat("\u2500", n) + t.reset
}

// edgeRuns and spaceRuns are the runs frameEdge and the padding below draw
// again and again: a panel edge is the pane width every frame and a padding
// gap is a handful of spaces, so both were rebuilt by strings.Repeat per
// call. A run past the table falls back to the repeat it replaces.
var edgeRuns = func() (t []string) {
	for n := range 512 {
		t = append(t, strings.Repeat("\u2500", n))
	}
	return t
}()

var spaceRuns = func() (t []string) {
	for n := range 513 {
		t = append(t, strings.Repeat(" ", n))
	}
	return t
}()

// spaces is n spaces: the table above for the short runs a frame pads and
// spreads, the repeat past it. A negative count is no run at all, like
// frameEdge above: a pane width past its chrome (w-4 at a tiny pane) reaches
// here as a negative innerW, and the repeat would panic on it.
func spaces(n int) string {
	if n <= 0 {
		return ""
	}
	if n < len(spaceRuns) {
		return spaceRuns[n]
	}
	return strings.Repeat(" ", n)
}

// frameRow is one row inside a frame: a left glyph, the padding, the content,
// the padding, a right glyph.
func frameRow(t *frameParts, row string) string {
	return t.left + row + t.right
}

// writeFrameRow writes one framed row with optional trailing padding directly
// into out without allocating an intermediate row string.
func writeFrameRow(out *strings.Builder, t *frameParts, row string, gap int) {
	out.WriteString(t.left)
	out.WriteString(row)
	if gap > 0 {
		out.WriteString(spaces(gap))
	}
	out.WriteString(t.right)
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
	f := frameTable()
	rows := panelLines(f, content, innerW, innerH)
	// The edge spans the two padding spaces inside the verticals and the
	// content, which is innerW+2 cells wide with a corner at each end.
	edge := frameEdge(f, max(innerW+2, 1))
	// The title is held to the frame's own width and left at whatever length
	// it is: a panel's title is the text and nothing else, and the two
	// pickers' panes read it as such. The dashboard, where a short title has to
	// come out the width of the rows under it, fills it out on the way past.
	return panelTitleRow(title, innerW) +
		"\n" + f.topStart + edge + f.topEnd + "\n" +
		strings.Join(rows, "\n") + "\n" +
		f.bottomStart + edge + f.bottomEnd
}

// panelLines is panel's body rows below the title edge: padBlock's rows,
// framed. View builds the same rows to widen the title to the pane, so the
// body is never split out of a joined panel string only to be re-joined.
func panelLines(f *frameParts, content string, innerW, innerH int) []string {
	rows := paddedLines(content, innerW, innerH)
	for i, row := range rows {
		rows[i] = frameRow(f, row)
	}
	return rows
}

// writeClippedFrameRow writes a single styled row framed by f and padded or
// clipped to innerW cells, followed by '\n'. Tabs and trailing CRs are
// normalized as padBlock does.
func writeClippedFrameRow(out *strings.Builder, f *frameParts, ln string, innerW int) {
	if innerW <= 0 {
		writeFrameRow(out, f, "", 0)
		out.WriteByte('\n')
		return
	}
	if strings.IndexByte(ln, '\t') >= 0 {
		ln = strings.ReplaceAll(ln, "\t", spaces(tabCells))
	}
	if strings.IndexByte(ln, '\r') >= 0 {
		ln = strings.TrimRight(ln, "\r")
	}
	w := cellWidthUpTo(ln, innerW)
	if w <= innerW {
		writeFrameRow(out, f, ln, innerW-w)
		out.WriteByte('\n')
		return
	}
	out.WriteString(f.left)
	kept := writeClipNarrowW(out, ln, innerW)
	if gap := innerW - kept; gap > 0 {
		out.WriteString(spaces(gap))
	}
	out.WriteString(f.right)
	out.WriteByte('\n')
}

// panelTitleRow is panel's title row, built straight from the title.
func panelTitleRow(title string, innerW int) string {
	return clipEllipsis(renderPalette(paletteTitle, title), innerW+panelBorderColumns)
}

// tabCells is how wide a tab is once a row is drawn. lipgloss expands tabs to
// four spaces before a style measures anything, and a row carrying one that
// reached the border intact would be a cell short of the frame it sits in.
const tabCells = 4

// padBlock forces content to exactly innerW columns and innerH rows. The
// first two rewrites are the ones lipgloss applies to a style it renders, and
// they have to stay ahead of the measurement: a \r\n left in a row ends it a
// cell early, and a tab is one byte that would be counted as one cell where
// the renderer draws four.
func padBlock(content string, innerW, innerH int) string {
	return strings.Join(paddedLines(content, innerW, innerH), "\n")
}

// paddedLines is padBlock's rows before the join, split the same way: by
// hand rather than by strings.Split on the joined copy, so a panel pays the
// split-and-join round trip once instead of twice.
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
	if innerH < 0 {
		innerH = 0
	}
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
		if gap := innerW - w; gap > 0 {
			ln += spaces(gap)
		}
		lines[i] = ln
	}
	// One blank row value fills every missing row: spaces(innerW) reads the
	// prebuilt table, so the fill was never an allocation, only a lookup
	// repeated per row.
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
var heatSteps = [...]lipgloss.TerminalColor{cTrack, cTeal, cCyan, cGreen, cYellow, cRed}
var heatAdaptiveSteps = [...]lipgloss.AdaptiveColor{cTrack, cTeal, cCyan, cGreen, cYellow, cRed}

// heatBands are the ramp's cut points: the cold end covers everything up to
// and including the first, and each later entry opens the step above it. One
// fewer entry than heatSteps has colors; the assertion keeps a color added to
// one table and not the other a build failure rather than a ramp whose last
// step never renders.
var heatBands = [...]float64{0.02, 0.25, 0.5, 0.72, 0.88}

var _ = [1]struct{}{}[len(heatBands)-len(heatSteps)+1]

// heatIndex is the heatSteps index of the step intensity f falls in.
func heatIndex(f float64) int {
	switch {
	case !(f > heatBands[0]):
		return 0
	case f < heatBands[1]:
		return 1
	case f < heatBands[2]:
		return 2
	case f < heatBands[3]:
		return 3
	case f < heatBands[4]:
		return 4
	default:
		return len(heatSteps) - 1
	}
}

// heatColor maps 0..1 intensity onto a cold to hot ramp. Reserved for
// magnitude and health; never used decoratively. The cold end stops at the
// track tone, not a near-background one: every dot it renders is an
// instrument stroke and must clear 3:1 (SC 1.4.11).
func heatColor(f float64) lipgloss.TerminalColor {
	return heatSteps[heatIndex(f)]
}

// chartGlyphs is every braille cell the chart can draw, rendered once per
// color it draws one in: the heat ramp's steps in table order, and the dim
// track an unlit baseline is stroked with. A chart is drawn once per lane plus
// once for the activity strip on every one of the dashboard's ten frames a
// second, so a cell that asked lipgloss for its escape sequence would re-parse
// the color and re-convert it against the terminal profile for each of the few
// hundred cells a frame holds. Indexed by step, not by color: lipgloss's
// colors are interface values, and a map keyed on one would hash a string per
// lookup and allocate the interface twice.
//
// The table is dropped whenever the profile under it changes, which is what
// SetMonochrome does: a table rendered in color and reused after --no-color
// would leave a dashboard with color the operator asked to be rid of.
var chartGlyphs atomic.Pointer[[len(heatSteps) + 1][len(brailleSuffix)]string]
var chartGlyphsMu sync.Mutex

// chartGlyphTable is the glyph table for the profile in force, built on first
// use. Lipgloss detects the terminal's profile once and caches it, so for
// every run but the one that changed it, this returns the same table.
func chartGlyphTable() *[len(heatSteps) + 1][len(brailleSuffix)]string {
	if t := chartGlyphs.Load(); t != nil {
		return t
	}
	// Serialize builders, as frameTable does: two concurrent builds Store
	// over each other and hand out two tables for one profile.
	chartGlyphsMu.Lock()
	defer chartGlyphsMu.Unlock()
	if t := chartGlyphs.Load(); t != nil {
		return t
	}
	var t [len(heatSteps) + 1][len(brailleSuffix)]string
	for i, c := range heatSteps {
		for lit, pattern := range brailleSuffix {
			t[i][lit] = styled(c, string(rune(0x2800+pattern)))
		}
	}
	t[len(heatSteps)] = t[0] // the unlit baseline is the track, the ramp's cold end
	chartGlyphs.Store(&t)
	return &t
}

// wordmarkGlyphs caches the rendered wordmark per color profile: it is drawn
// once per frame on each screen, and building a Style re-resolves the color
// against the profile each time. Published as immutable snapshots so hot-path
// reads are lock-free; SetMonochrome drops the whole table with the others.
var wordmarkGlyphs atomic.Pointer[map[termenv.Profile]string]
var wordmarkGlyphsMu sync.Mutex

// wordmark is the name in the path-arrow teal of assets/mark.svg, one hue.
func wordmark() string {
	prof := lipgloss.DefaultRenderer().ColorProfile()
	if t := wordmarkGlyphs.Load(); t != nil {
		if g, ok := (*t)[prof]; ok {
			return g
		}
	}
	wordmarkGlyphsMu.Lock()
	t := wordmarkGlyphs.Load()
	if t != nil {
		if g, ok := (*t)[prof]; ok {
			wordmarkGlyphsMu.Unlock()
			return g
		}
	}
	g := lipgloss.NewStyle().Bold(true).Foreground(cMark).Render("GAUNTLET")
	next := make(map[termenv.Profile]string, lenMap(t)+1)
	if t != nil {
		maps.Copy(next, *t)
	}
	next[prof] = g
	wordmarkGlyphs.Store(&next)
	wordmarkGlyphsMu.Unlock()
	return g
}
