// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Everything the launcher puts on screen: its view, its panels, and the
// helpers that size and fold them. The rows it offers and the argv it
// composes live in pick.go, the same split the dashboard makes between
// ui.go and view.go.

package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/maci0/gauntlet/internal/fuzzy"
)

// filterMissedMsg is what a filter that matched nothing says where the
// line has room for a sentence. filterMissedMsgFor builds the near-miss
// form, naming the closest review as prompt.Set.unknownError and the
// agent spec parser already do for a mistyped name.
const filterMissedMsg = "no reviews match this filter (esc clears it)"

// filterMissedMsgFor is filterMissedMsg, naming the nearest review when the
// filter is one typo away from one. Closest returns "" past its edit-distance
// ceiling, which is exactly the case that wants the bare sentence: a filter
// nothing resembles is not a misspelling of any one review.
func filterMissedMsgFor(filter string, known []string) string {
	if c := fuzzy.Closest(filter, known); c != "" {
		return fmt.Sprintf("no reviews match %q (did you mean %q?)  esc clears it", filter, c)
	}
	return filterMissedMsg
}

// minPickerW and minPickerH are the smallest terminal the launcher holds: the
// tree beside two stacked panels, each of them a frame around one row at the
// tightest. View guards on them and the fallback names them, so the size the
// screen asks for and the size it accepts cannot drift apart.
const (
	minPickerW = 50
	minPickerH = 12
)

func (p *picker) View() string {
	if !p.ready {
		return "\n  gauntlet is starting…"
	}
	if p.help {
		return p.renderHelp()
	}
	if p.w < minPickerW || p.h < minPickerH {
		return p.renderNarrow()
	}
	// The run pane is a label and a value per row, and a pane too narrow for
	// both cuts the option's name: "suggest ag" beside "from the pool" reads
	// as two different options. So the right column keeps a floor wide enough
	// for the longest label and a short value, and the tree takes the rest.
	// Below the width where both columns can hold that, the tree keeps the
	// room and the run pane scrolls, as it always has.
	capW := p.w - 28
	if p.w-36 >= 34 {
		capW = p.w - 36
	}
	// Three fifths of the width, computed as w/5*3 + (w%5)*3/5: p.w*3
	// overflows int for a width past MaxInt/3, which a WindowSizeMsg can
	// carry, and the wrapped negative then clamped the tree to the run
	// pane's floor with the right column taking the rest of the screen.
	leftW := clampi(threeFifths(p.w), min(34, capW), capW)
	rightW := p.w - leftW - 1
	runH := p.paneHeight(paneOptions)
	agentH := p.paneHeight(paneAgents)
	reviewH := p.paneHeight(paneReviews)

	right := lipgloss.JoinVertical(lipgloss.Left,
		p.agentPanel(rightW, agentH),
		p.runPanel(rightW, runH),
	)
	return bottomAnchor(strings.Split(strings.Join([]string{
		p.renderHeader(),
		lipgloss.JoinHorizontal(lipgloss.Top, p.reviewPanel(leftW, reviewH), " ", right),
		p.renderCommand(),
		p.renderStatus(),
		p.renderKeys(),
	}, "\n"), "\n"), p.h)
}

// bottomAnchor drops unused rows between the panels and the three lines
// under them (command, status, keys), so the keys sit on the bottom row
// at every terminal size, as the dashboard's footer does.
func bottomAnchor(rows []string, h int) string {
	const floor = 3 // command, status, keys
	if gap := h - len(rows); gap > 0 && len(rows) > floor {
		rows = append(rows[:len(rows)-floor],
			append(make([]string, gap), rows[len(rows)-floor:]...)...)
	}
	return strings.Join(rows, "\n")
}

// renderHeader is the dashboard's header at rest: the same wordmark, version,
// and spread, saying what this run would be rather than what it is doing.
func (p *picker) renderHeader() string {
	left := []string{wordmark()}
	chosen := p.chosen()
	scope := fmt.Sprintf("%d of %d reviews", chosen, len(p.knownReviews))
	switch {
	case p.suggest && chosen > 0:
		scope = fmt.Sprintf("agent-picked, %d also scheduled", chosen)
	case p.suggest:
		scope = "agent-picked reviews"
	case chosen == 0:
		// Nothing picked is not an empty run: it is every review, which is
		// what the composed command says by saying nothing.
		scope = fmt.Sprintf("all %d reviews", len(p.knownReviews))
	}
	agents := "all installed"
	if picked := p.pickedAgents(); len(picked) > 0 {
		agents = fmt.Sprintf("%d of %d agents", len(picked), len(p.cfg.Agents))
	}
	right := strings.Join([]string{
		renderPalette(paletteValue, scope),
		renderPalette(paletteDim, agents),
	}, "  ")
	rightW := cellWidth(right)

	// The right side is what this run would be: the scope changes with every
	// toggle and is the header's reason to exist. Dim chrome yields to it
	// piece by piece, so a narrow terminal loses the version or the title
	// before it loses what the run would cover.
	leftW := cellWidth(left[0])
	for _, piece := range []string{
		renderPalette(paletteDim, "v"+p.cfg.Version),
		renderPalette(paletteInfo, "compose a run"),
	} {
		pieceW := cellWidth(piece)
		if headerPieceFits(p.w, leftW, pieceW, rightW) {
			left = append(left, piece)
			leftW += 2 + pieceW
		}
	}
	// The directory takes what the rest of the header leaves, and none of it
	// when there is none to take.
	room := p.w - leftW - rightW - 4
	if room >= 4 {
		piece := dirLabel(p.cfg.Dir, room)
		left = append(left, renderPalette(paletteDim, piece))
		leftW += 2 + cellWidthUpTo(piece, room)
	}
	return spreadW(strings.Join(left, "  "), leftW, right, rightW, p.w)
}

// renderCommand is the command this screen composes, at rest. It is cut on a
// token boundary rather than at a column: a cut that lands inside a flag
// leaves "--sugge…" on screen, which is not a flag, and a reader cannot tell
// from it whether the composed run carries that option at all. Dropping whole
// arguments keeps every name on the line one the CLI would accept, and the
// marker says the line stops there.
func (p *picker) renderCommand() string {
	const prompt = "$ "
	argv := p.argv()
	// Width past the prompt, minus a column so the marker never fuses with the
	// last argument kept.
	room := p.w - cellWidth(prompt) - 1
	// Widths are cells, not bytes: a directory named with wide glyphs
	// measures wider in bytes than in columns, and counting bytes
	// dropped arguments the line had room for.
	used := cellWidth("gauntlet")
	for i, arg := range argv {
		if used+1+cellWidth(arg) > room {
			kept := renderPalette(paletteDim, prompt) + renderPalette(paletteValue, "gauntlet "+strings.Join(argv[:i], " "))
			// The loop stopped a column short of the width, so the marker
			// fits without the line having to cut the argument it kept.
			return kept + renderPalette(paletteDim, "…")
		}
		used += 1 + cellWidth(arg)
	}
	return clipEllipsis(renderPalette(paletteDim, prompt)+renderPalette(paletteValue, "gauntlet "+strings.Join(argv, " ")), p.w)
}

// filterSummary is the narrow view's filter line: how much of the catalog
// the filter still covers. A miss reuses filterMissedMessage, so the two
// views name the same near miss.
func (p *picker) filterSummary() string {
	n := len(p.visibleReviews())
	// While the reader is still typing, the line is the field they are editing,
	// so it carries the cursor the wide view's filter line does.
	if p.typing {
		tail := fmt.Sprintf("%d of %d", n, len(p.knownReviews))
		if n == 0 {
			tail = "no reviews match"
			if c := fuzzy.Closest(p.filter, p.knownReviews); c != "" {
				tail = "did you mean " + c + "?"
			}
		}
		return fmt.Sprintf("filter: %s▏  (%s)", p.filter, tail)
	}
	if n == 0 {
		return p.filterMissedMessage()
	}
	return fmt.Sprintf("filter %q: %d of %d reviews", p.filter, n, len(p.knownReviews))
}

// filterMissedMessage is filterMissedMsgFor over this run's reviews, so
// every surface that reports a miss names the same near miss.
func (p *picker) filterMissedMessage() string {
	return filterMissedMsgFor(p.filter, p.knownReviews)
}

// blocked reports why the composed run would not start, or "" when it would.
func (p *picker) blocked() string {
	if why := p.blockReason(); why != "" {
		return why
	}
	if p.filterMissed(p.rows()) {
		return p.filterMissedMessage()
	}
	return ""
}

// noAgentsMsg is the one answer to "nothing here can be launched". The block
// reason and the status hint both owe it, and one literal keeps them from
// drifting into two different sentences.
const noAgentsMsg = "no agent CLI is installed: install one (see: gauntlet doctor)"

// blockReason is the part of blocked that is not the reader's own filter: the
// machine cannot run the run, whatever the filter says. It is its own
// predicate so a status line can outrank the filter hint with it while the
// reader is still typing, without also warning about every keystroke of a
// search that has not matched yet.
func (p *picker) blockReason() string {
	// Worktree isolation cuts branches from a commit, so uncommitted edits to
	// tracked files would be invisible to every review: better to say so here
	// than to compose a command that fails on launch. Untracked files do not
	// block --jobs, so they do not block the launcher either. The same goes for
	// an empty agent pool: every run auto-detects its agents, so nothing here
	// can launch at all.
	if len(p.cfg.Agents) == 0 {
		return noAgentsMsg
	}
	if p.cfg.Dirty && p.concurrency().n > 1 && !p.stacked() {
		return "concurrency above 1 needs a clean tree: commit or stash first, or set it back to 1"
	}
	return ""
}

// hint explains the row under the cursor, in the one place that always has
// room for a sentence. A review row explains itself: descriptions are longer
// than any pane column, so the status line is where one is read whole.
func (p *picker) hint() string {
	if p.typing {
		// The line the reader is watching while they type is the one that has
		// to carry the near miss: a filter nothing matched is read mid-word,
		// and a review one edit away is the reason to fix the spelling rather
		// than clear the search and start over.
		if p.filterMissed(p.rows()) {
			if c := fuzzy.Closest(p.filter, p.knownReviews); c != "" {
				return fmt.Sprintf("filter: %s▏  (did you mean %s?)  ⏎ keep it, esc clear it", p.filter, c)
			}
			return "filter: " + p.filter + "▏  (no reviews match)  ⏎ keep it, esc clear it"
		}
		return "filter: " + p.filter + "▏  ⏎ keep it, esc clear it"
	}
	if p.filterMissed(p.rows()) {
		return p.filterMissedMessage()
	}
	switch p.focus {
	case paneOptions:
		o := p.opts[p.cursor[paneOptions]]
		if p.optionDisabled(&o) {
			// One sentence for both the hint and a press on the row
			// (inertReason), so the two cannot drift apart.
			return p.inertReason(&o)
		}
		if o.flag == "--suggest-agent" {
			switch {
			case !p.suggest:
				return "suggest is off; tick suggest in reviews to choose who suggests"
			case p.suggestAgent() == p.cfg.FastSuggest && p.cfg.FastSuggest != "":
				return "gauntlet reads the files for signals instead of asking a model"
			case p.suggestAgent() == "":
				return "use the CLI default: read the files for signals without a model"
			default:
				return fmt.Sprintf("use %s to read the repo and propose reviews", p.suggestAgent())
			}
		}
		if o.flag == "--merge-into" && !p.committing() {
			return "commits are off; turn on commit or push to choose a merge target"
		}
		return o.help
	case paneAgents:
		if len(p.cfg.Agents) == 0 {
			return noAgentsMsg
		}
		return "the pool reviews are drawn from; none picked means auto-detect"
	default:
		switch r := p.rowAt(p.cursor[paneReviews]); r.kind {
		case rowSuggest:
			return "an agent reads the repo and proposes the reviews, before any run"
		case rowGroup:
			// A filter opens every set and keeps it open, so the arrows the
			// hint otherwise names have nothing left to close. Saying they
			// fold here is a promise the tree cannot keep: left on a header
			// only moves the cursor.
			if p.filter != "" {
				return "a filter holds every set open; space takes the whole set"
			}
			return "space takes the whole set, →/← open and close it"
		default:
			if d := p.rowDescription(r); d != "" {
				return d
			}
			return "space takes this review on its own"
		}
	}
}

// rowDescription is what the status line says about the row under the
// cursor. A description already in the pane is shown there in full, so
// repeating it here is where it gets cut short: a line that ends in "the
// caller…" and names what a review is looking for about two thirds of the
// way through. This is the only line with room for a whole sentence, so a
// description narrower than the pane is repeated whole and a wider one is
// trimmed to the screen rather than to the pane.
func (p *picker) rowDescription(r row) string {
	d := strings.TrimSpace(r.review.Desc)
	if d == "" || p.w <= 0 {
		return d
	}
	return clipEllipsis(d, p.w)
}

// renderStatus is the line under the command: what is blocking a launch if
// anything is, otherwise what the cursor is on. Every branch clips with the
// marker rather than a bare cut: the sentences that land here name the fix
// (a command to run, a key to press), and a line that stops mid-word without
// saying so turns "gauntlet doctor" into a command that does not exist.
func (p *picker) renderStatus() string {
	// An armed quit outranks both: until it is answered, the question the
	// reader has is whether the run is about to be thrown away, and this is
	// the only line that answers it. It names the key that asked, because
	// the press that confirms and the one that declines differ with it.
	if p.quitArmed {
		return clipEllipsis(renderPalette(paletteWarn,
			fmt.Sprintf("⚠ %s again to discard the run, %s to keep it", p.quitKey, otherQuitKey(p.quitKey))), p.w)
	}
	if p.enterBlocked {
		// The reader just pressed enter and nothing launched: say so and
		// name the fix, rather than leaving the reason to be found among
		// the cursor-row hints the blocked branch below already shows.
		// blocked() is re-read so a fix applied since the press is never
		// contradicted by a stale refusal; any other key clears
		// enterBlocked in key(), so this only answers the press itself.
		if why := p.blocked(); why != "" {
			return clipEllipsis(renderPalette(paletteWarn,
				fmt.Sprintf("⚠ cannot start yet: %s", why)), p.w)
		}
	}
	if p.boundMsg != "" {
		if p.boundMsg == "motion still (m toggles it)" || p.boundMsg == "motion on (m toggles it)" {
			return clipEllipsis(renderPalette(paletteDim, p.boundMsg), p.w)
		}
		return clipEllipsis(renderPalette(paletteWarn, "⚠ "+p.boundMsg), p.w)
	}
	if p.typing {
		// A reason the run cannot start outranks the filter line: it is what
		// makes enter dead, and it does not stop being true because the reader
		// opened a search. Hiding it behind the filter would let a box with no
		// agent CLI installed read as a working launcher for as long as the
		// search was open.
		if why := p.blockReason(); why != "" {
			return clipEllipsis(renderPalette(paletteWarn, "⚠ "+why), p.w)
		}
		return clipEllipsis(renderPalette(paletteDim, p.hint()), p.w)
	}
	if why := p.blocked(); why != "" {
		return clipEllipsis(renderPalette(paletteWarn, "⚠ "+why), p.w)
	}
	return clipEllipsis(renderPalette(paletteDim, p.hint()), p.w)
}

// otherQuitKey is the key that takes an armed quit back: the one of the two
// that did not ask.
func otherQuitKey(armed string) string {
	if armed == "esc" {
		return "q"
	}
	return "esc"
}

// keyHint is one key and what it does, as the key line shows it.
type keyHint struct{ k, v string }

// renderKeys names the keys, most important first. A key the focused pane
// does not act on is left off rather than advertised as one that does
// nothing. What does not fit is dropped from the right end, after the gap
// between segments has been tightened, because a keyboard user who cannot
// find how to move between rows or leave is stranded. What fits is what is
// shown, never clipped mid-name.
func (p *picker) renderKeys() string {
	arrowAction := "open/close"
	switch p.focus {
	case paneOptions:
		arrowAction = "change"
	case paneAgents:
		arrowAction = "pane"
	case paneReviews:
		// The tree is not one kind of row. A set header has a fold in both
		// directions; a review inside a set has only the left arrow, which
		// folds the set it is in; the suggest row has no arrows at all, and
		// both step to the neighboring pane. Naming all of them
		// "open/close" advertised a fold on a row that cannot make one, and
		// a key that does nothing is the one a keyboard user cannot tell
		// from a key that is broken (WCAG 3.3.2).
		switch p.rowAt(p.cursor[paneReviews]).kind {
		case rowGroup:
		case rowReview:
			arrowAction = arrowFold
		default:
			arrowAction = "pane"
		}
		// A filter holds every set open, so no row of the tree has a fold
		// left to make and the arrows step panes there, the way the hint on
		// a set header already says.
		if p.filter != "" {
			arrowAction = "pane"
		}
	}
	q := "cancel"
	if p.quitArmed {
		q = "discard"
	}
	keys := []keyHint{
		{"⏎", "run"}, {"q", q}, {"j/k", "move"},
		{"?", "help"}, {"tab", "pane"}, {"space", "toggle"}, {"←/→", arrowAction},
		{"/", "filter"},
	}
	// Only the key that armed the ask offers to confirm it, so the legend
	// cannot name two that both discard the run.
	if p.quitArmed && p.quitKey != "q" {
		keys[1] = keyHint{p.quitKey, "discard"}
	}
	// Concurrency is the one key that reaches from any pane, so it earns its
	// place in the legend before the pane's own. It has no effect in stack
	// mode, or on a machine with one cpu, and is dropped then rather than
	// advertised as a key that does nothing.
	if p.concurrencyKeys() {
		keys = append(keys, keyHint{"+/-", "concurrency"})
	}
	if p.quitArmed {
		keys = append(keys, keyHint{otherQuitKey(p.quitKey), "keep"})
	}
	// a fills or empties what the focused pane is showing. The run pane shows
	// switches rather than a selection, so there is nothing there for it to
	// take: the key is left off rather than advertised as one that does
	// nothing. The dashboard's legend drops dead keys the same way. An
	// agents pane with nothing installed is the same shape in the other
	// direction: focus reaches it, its row says what is missing, and
	// neither space nor a can toggle a row that is not there.
	if p.focus != paneOptions && !(p.focus == paneAgents && len(p.cfg.Agents) == 0) {
		keys = append(keys, keyHint{"a", "all/none"})
	}
	if p.focus == paneAgents && len(p.cfg.Agents) == 0 {
		// Space toggles a row of the focused pane, and this pane has none:
		// naming it here advertised a toggle that does nothing, the one key
		// a reader cannot tell from a broken one. Move goes with it, since
		// move() cannot step a list of zero rows either; tab and the arrows
		// still leave the pane, and stay named.
		keys = slices.DeleteFunc(slices.Clone(keys), func(k keyHint) bool {
			return k.k == "space" || k.k == "j/k"
		})
	}
	switch {
	case p.typing:
		// q types into the filter rather than leaving, and enter keeps the
		// filter rather than launching. Advertising the pane keys here is
		// how a reader thinks they cancelled a run they only searched.
		keys = []keyHint{{"⏎", "keep"}, {"esc", "clear"}, {"↑↓", "move"}}
	case p.filter != "" && !p.quitArmed:
		// A live filter keeps the run keys and adds the one that clears it.
		keys = slices.Insert(slices.Clone(keys), 2, keyHint{"esc", "clear"})
	}
	// A pane that offers a to take carries ten segments, which two spaces
	// apart will not fit on a hundred columns. The gap tightens first, then
	// the arrow keys say "fold" rather than "open/close"; a terminal narrower
	// than that drops from the right end.
	//
	// The segments are rendered once: tight only swaps the one action word
	// "open/close" for "fold", so re-rendering every segment per (tight, gap)
	// attempt re-resolved every style escape up to five times for the same
	// bytes. joinSegs takes the pre-rendered pairs.
	openSegs := make([][2]string, len(keys))
	for i, k := range keys {
		openSegs[i] = [2]string{renderPalette(paletteValue, k.k) + renderPalette(paletteDim, ":"+k.v),
			""}
		if k.v == "open/close" {
			openSegs[i][1] = renderPalette(paletteValue, k.k) + renderPalette(paletteDim, ":"+arrowFold)
		}
	}
	for _, tight := range []bool{false, true} {
		for _, gap := range []string{"  ", " "} {
			if line, fits := joinSegs(openSegs, gap, p.w, tight); fits {
				return line
			}
		}
	}
	line, _ := joinSegs(openSegs, " ", p.w, true)
	return line
}

// arrowFold names the arrow keys when the legend is short on columns. fold
// covers both halves of open/close, which is what the keys do to a set.
const arrowFold = "fold"

// joinSegs lays pre-rendered segment pairs separated by gap, stopping
// before the one that would pass w. Each pair is [open, tight]: the segment
// as rendered, and its form with the arrow keys' long action swapped for
// arrowFold ("" when the segment has no such swap, so tight renders it
// verbatim). Rendering once per frame instead of once per (tight, gap)
// attempt is the cut; the bytes are the old joinKeys' either way, since the swap
// only ever replaced that one action word. It reports whether every segment
// fitted; the first is always written, since a lone segment that overflows
// is clipped rather than leaving the line blank.
func joinSegs(pairs [][2]string, gap string, w int, tight bool) (string, bool) {
	segs := make([]string, len(pairs))
	for i, pr := range pairs {
		segs[i] = pr[0]
		if tight && pr[1] != "" {
			segs[i] = pr[1]
		}
	}
	full := strings.Join(segs, gap)
	if cellWidth(full) <= w {
		return full, true
	}
	// The gap is measured in cells, like the segments: a gap wider than its
	// byte length (a middle dot, a wide space) would otherwise push a segment
	// that fits over the line and drop it. Widths are carried as a running
	// total rather than re-measuring each joined prefix: lipgloss.Width walks
	// graphemes, so re-joining and re-measuring on every step was O(n^2) in
	// segments, the same trap footerLegend already avoids.
	gapW := cellWidth(gap)
	prefixW := cellWidth(segs[0])
	for i, seg := range segs {
		if i == 0 {
			continue
		}
		segW := cellWidth(seg)
		if prefixW+gapW+segW > w {
			return strings.Join(segs[:i], gap), false
		}
		prefixW += gapW + segW
	}
	return full, true
}

// paneTitle lays a launcher pane's title from its readings, the way the
// dashboard's panel titles are laid: whole readings drop from the right, and
// what did not fit is marked. panel clips a title to the frame, and a clip
// lands wherever the width runs out, so a title carrying "+3 more" could end
// at "AGENTS  none picked: auto-d" and take the count of hidden rows with it.
// inner is the pane's content width; the title is held to the row it is drawn
// on, which is that width plus the frame.
func paneTitle(segs []string, inner int) string {
	return fitTitle(segs, inner+panelBorderColumns)
}

// panelBorderColumns is what panel's frame costs a title row: the border and
// its padding on both sides. panel measures its titles against the same number,
// so the two cannot drift.
const panelBorderColumns = 4

// fitSegments lays already-formatted segments on one row, dropping whole ones
// from the right rather than cutting the last one: a key line ending in
// "/ fi" names a key that does not exist. It is the small-terminal fallback's
// version of joinSegs, which does the same over the styled legend.
func fitSegments(segs []string, gap string, w int) string {
	// Running width, measured once per segment: re-measuring the accumulated
	// string per step re-walked every prefix (footerLegend's trap).
	out, dropped := segs[0], false
	outW, gapW := cellWidth(out), cellWidth(gap)
	for _, s := range segs[1:] {
		sw := cellWidth(s)
		if outW+gapW+sw > w {
			dropped = true
			break
		}
		out += gap + s
		outW += gapW + sw
	}
	// What did not fit is marked, the way fitRight and fitTitle mark theirs. A
	// key row that silently ends at "? help" reads as the whole set of keys, and
	// help is the one segment a narrow pane is likeliest to lose.
	if dropped && outW+gapW+1 <= w {
		out += gap + "…"
	}
	return out
}

// renderNarrow is the fallback for a terminal too small for the panels: the
// choices still matter, so the command line is what survives. Rows clip to
// the pane for the same reason the dashboard's fallback does: a wrapped
// fallback is a taller broken screen, not a smaller one.
func (p *picker) renderNarrow() string {
	command := renderPalette(paletteValue, "gauntlet "+strings.Join(p.argv(), " "))
	rows := []string{
		wordmark() + renderPalette(paletteDim, "  compose a run"),
		// A fallback that only says it is the fallback leaves the reader on a
		// screen with no way to choose anything. Resizing is the way out, and
		// it is immediate: the panes draw on the next frame, so the fallback
		// names the size that brings them back.
		renderPalette(paletteDim, fmt.Sprintf("launcher needs %d×%d; resize to pick reviews",
			minPickerW, minPickerH)),
		command,
	}
	// Enter is dead while the run is blocked, and the reason is the only
	// thing here that says so: the wide view carries it on the status line,
	// but this view has no status line to carry it. An armed q replaces it:
	// this view has no status line either, so the warning goes here.
	if p.quitArmed {
		rows = append(rows, renderPalette(paletteWarn,
			fmt.Sprintf("⚠ %s again to discard, %s to keep", p.quitKey, otherQuitKey(p.quitKey))))
	} else if why := p.blocked(); why != "" {
		rows = append(rows, renderPalette(paletteWarn, "⚠ "+why))
	} else if p.boundMsg != "" {
		// This view has no status line either, so a bound +/- or a run-pane
		// a press answers here, the way blocked answers enter above. The
		// motion line carries no warning: a successful toggle is not one.
		if p.boundMsg == "motion still (m toggles it)" || p.boundMsg == "motion on (m toggles it)" {
			rows = append(rows, renderPalette(paletteDim, p.boundMsg))
		} else {
			rows = append(rows, renderPalette(paletteWarn, "⚠ "+p.boundMsg))
		}
	}
	// The panes are what show which reviews a filter kept, and this view
	// draws none of them. Without a count, / changes the command and the
	// reader cannot tell whether it matched one review or all of them.
	if p.filter != "" {
		rows = append(rows, renderPalette(paletteInfo, p.filterSummary()))
	}
	// The filter key is named here, and not dropped with the panes: without the
	// panels the composed command is the whole screen, and / is the only key
	// that can still change it. It therefore sits ahead of help, the one
	// segment here a reader can afford to lose: the wide legend keeps it late
	// because the panes are there to make it unnecessary.
	keys := []string{"⏎ run", "/ filter", "q cancel", "? help"}
	if p.quitArmed {
		// The warning above names the two keys that answer it, and the key
		// line has to name them too: the wide legend swaps q for the key that
		// asked and adds the other as "keep", so this line cannot keep
		// saying "q cancel" beside an esc-armed ask. q there declines, it
		// does not discard, and a reader following this line would press it
		// expecting the run to go. The pair sits ahead of the filter keys,
		// so a line too narrow for all of them drops help and the filter
		// before it drops the answer to the question on screen. Typing
		// disarms on every keystroke, so an armed quit is never typing.
		keys = []string{"⏎ run", fmt.Sprintf("%s discard", p.quitKey), fmt.Sprintf("%s keep", otherQuitKey(p.quitKey)), "/ filter", "? help"}
		if p.filter != "" {
			keys = []string{"⏎ run", fmt.Sprintf("%s discard", p.quitKey), fmt.Sprintf("%s keep", otherQuitKey(p.quitKey)), "/ filter", "esc clear", "? help"}
		}
	} else if p.typing {
		// No arrow keys here: this view draws no pane, so the cursor they
		// move is one nothing on screen points at. A key named here that
		// cannot be seen to do anything is a key a keyboard user cannot tell
		// from a broken one (WCAG 3.3.2).
		keys = []string{"⏎ keep", "esc clear"}
	} else if p.filter != "" {
		keys = []string{"⏎ run", "/ filter", "esc clear", "q cancel", "? help"}
	}
	rows = append(rows, renderPalette(paletteDim, fitSegments(keys, "  ", p.w)))
	if p.h > 0 && len(rows) > p.h {
		// A terminal too short for the whole view keeps the command it
		// composes and the keys that act on it. The wordmark and the notice
		// are what go: without the keys there is no way out of this screen,
		// and without the command there is nothing to run. A one-row terminal
		// has room for one of them, and takes the keys, the way the
		// dashboard's fallback does: two rows on one line scroll, and what
		// scrolls away is whatever the terminal felt like keeping.
		keys := rows[len(rows)-1]
		if p.h == 1 {
			rows = []string{keys}
		} else {
			keep := []string{command, keys}
			// The count is what says whether the filter matched, and it is
			// the one row this view has for it. It stays while there is a
			// row to spare, ahead of the wordmark the trim throws away. The
			// prefix already holds it once the trim keeps three rows or more.
			if p.filter != "" && p.h == 3 {
				keep = []string{command, renderPalette(paletteInfo, p.filterSummary()), keys}
			}
			rows = append(rows[:max(p.h-len(keep), 0):len(rows)-1], keep...)
		}
	}
	for i, r := range rows {
		rows[i] = clipEllipsis(r, p.w)
	}
	return strings.Join(rows, "\n")
}

func (p *picker) renderHelp() string {
	return renderHelpPageMotion(p.helpLines(), p.helpScroll, p.w, p.h, false)
}

// qLeave is how leaving is spelled: one press arms, a second throws the run
// away, and the way back is stated on the same line.
const qLeave = "  q, esc       leave without running (press the same key twice; the other one keeps it)"

// escLeave is what esc does at each depth, in the order the key meets them: it
// is the way back, so it has to be said where the way back is being looked for.
// It fits one row on a hundred columns: a key line that wraps reads as two, and
// the key table is a page a reader scrolls through rather than scans.
const escLeave = "  esc          cancel an armed quit, clear the filter, or leave once there is nothing to clear"

func (p *picker) helpLines() []string {
	lines := []string{
		renderPalette(paletteTitle, "compose a run"),
		renderPalette(paletteDim, "q  esc  ?  ctrl+c  close this help"),
		"",
	}
	lines = append(lines, p.focusedLines()...)
	lines = append(lines, "")
	lines = append(lines, p.stateLines()...)
	lines = append(lines,
		"",
		"  tab / shift+tab reviews, agents, and run options",
		"  ↑ / ↓, j / k move within a pane",
		"  m            still the dashboard's reasoning glyph (its repaint runs there, not here)",
		"  pgup / pgdn  move by page",
		"  home / end first / last row in this pane; g / G the same, not while filtering",
		"  space        toggle a review, a set, an agent, or a switch",
		"  ← / →, h / l open or close a set, change a value, or step to the next pane",
		"  a            all or none of what this pane is showing",
		"  /            filter reviews by set, name, or description; enter keeps it, esc clears",
		"  ctrl+u / ctrl+w   clear the filter, or drop the word before the cursor",
		// The editing keys a filter needs are named here with ctrl+u and
		// ctrl+w, which is where a reader looks for them. Backspace was bound
		// and named nowhere: a key that works, is never mentioned, and reads as
		// broken is the one a keyboard user cannot tell from a missing one
		// (WCAG 3.3.2). delete and ctrl+h are the same edit, sent by keyboards
		// and terminals that map them, so one line names all three.
		"  backspace   drop the last character of the filter (delete, ctrl+h do the same)",
		"  enter        run the composed command",
		qLeave,
		escLeave,
		"",
		renderPalette(paletteDim, "  Picking no reviews runs all of them."),
		renderPalette(paletteDim, "  suggest: an agent proposes the reviews; anything ticked is also scheduled. stacked PRs: each changed review opens a PR on the previous one."),
	)
	// The key lines, like the legend, list what this screen can act on: a
	// stack owns the job count, and one cpu leaves nothing to raise it to.
	if p.concurrencyKeys() {
		lines = append(lines, "  + / -        raise or lower concurrency, up to the cpu count")
	}
	if why := p.blocked(); why != "" {
		lines = append(lines, "", renderPalette(paletteWarn, "  "+why))
	}
	return lines
}

func (p *picker) focusedLines() []string {
	selection := func(on bool) string {
		if on {
			return "selected"
		}
		return "not selected"
	}
	var detail string
	switch p.focus {
	case paneReviews:
		r := p.rowAt(p.cursor[paneReviews])
		switch r.kind {
		case rowSuggest:
			detail = "suggest: " + selection(p.suggest)
		case rowGroup:
			state := "collapsed"
			if p.open[r.group] || p.filter != "" {
				state = "expanded"
			}
			g := p.cfg.Groups[r.group]
			detail = fmt.Sprintf("%s: %s; %d of %d selected", g.Name, state, p.groupOn(r.group), len(g.Reviews))
		case rowReview:
			detail = reviewLabel(r.review) + ": " + selection(p.selected[r.review.Name])
			// The description in full, here where it has room. On the status
			// line it is the one line a description competes for, and a
			// description longer than the terminal is cut on a word boundary:
			// the launcher is the screen people use at a default width, so the
			// end of a description is text a reader there can only get here.
			if d := strings.TrimSpace(r.review.Desc); d != "" {
				detail += ": " + d
			}
		}
	case paneAgents:
		if len(p.cfg.Agents) == 0 {
			detail = "no agents installed"
		} else {
			i := p.cursor[paneAgents]
			detail = p.cfg.Agents[i] + ": " + selection(p.agents[i])
		}
	case paneOptions:
		o := p.opts[p.cursor[paneOptions]]
		value := "off"
		switch o.kind {
		case optCount:
			value = fmt.Sprint(o.n)
		case optCycle:
			value = o.values[o.idx]
		case optToggle:
			if o.on {
				value = "on"
			}
		}
		detail = o.label + ": " + value
		if p.optionDisabled(&o) {
			detail += " (disabled)"
		}
	}
	return []string{"Focused control:", "  " + detail, "  " + p.hint()}
}

// stateLines spells the launcher's choices as full sentences, so a value the
// panes clip (a long review name or description, an agent label, the current
// option value) is still readable in text: the help overlay is the keyboard's
// fallback view when the panes cannot hold a string whole. Empty sections are
// left out rather than drawn as empty rows.
func (p *picker) stateLines() []string {
	var lines []string
	if p.suggest {
		who := "any agent"
		if a := p.suggestAgent(); a != "" {
			who = a
		}
		lines = append(lines, "  suggest is on; "+who+" proposes the reviews.")
	} else {
		lines = append(lines, "  suggest is off.")
	}
	for i, g := range p.cfg.Groups {
		if n := p.groupOn(i); n > 0 {
			lines = append(lines, fmt.Sprintf("  %s: %d of %d reviews selected",
				g.Name, n, len(g.Reviews)))
		}
	}
	if len(p.cfg.Agents) > 0 {
		if picked := p.pickedAgents(); len(picked) > 0 {
			lines = append(lines, "  agents: "+strings.Join(picked, ", "))
		} else {
			lines = append(lines, "  agents: auto-detect (all "+fmt.Sprint(len(p.cfg.Agents))+" installed)")
		}
	}
	for _, o := range p.opts {
		switch o.kind {
		case optCount:
			if !p.optionInert(&o) && o.n != 1 {
				lines = append(lines, fmt.Sprintf("  %s: %d of %d cpus",
					o.label, o.n, max(p.cfg.CPUs, 1)))
			}
		case optCycle:
			if o.idx != 0 && !p.optionInert(&o) {
				if o.flag == "--merge-into" && !p.committing() {
					break
				}
				if o.flag == "--suggest-agent" && !p.suggest {
					break
				}
				lines = append(lines, "  "+o.label+": "+o.values[o.idx])
			}
		default:
			if o.on && !p.optionInert(&o) {
				lines = append(lines, "  "+o.label+" is on")
			}
		}
	}
	return lines
}

// window keeps the cursor inside the visible slice of a pane, scrolling only
// when it would otherwise leave.
func (p *picker) window(which pane, n, h int) (from, to int) {
	if h <= 0 || n <= 0 {
		p.scroll[which] = 0
		return 0, 0
	}
	cur := min(p.cursor[which], max(0, n-1))
	top := min(cur, p.scroll[which])
	if cur >= top+h {
		top = cur - h + 1
	}
	top = max(0, min(top, max(0, n-h)))
	p.scroll[which] = top
	return top, min(n, top+h)
}

// paneHidden names what a scrolled pane is not showing, for the pane title.
// One count of what is below the fold cannot describe a pane whose cursor is
// part way down: the rows already scrolled off the top are hidden too, and a
// title reading "+6 more" under a list whose last row is at the cursor says
// there is more below when there is none. The dashboard's feed already
// answers this the same way ("N lines back, esc to live"), and its help
// overlay names a page ("page 2/5"), so this is the app's own pattern rather
// than a new one.
//
// below is the rows past the slice, above the ones before it. Either side
// alone is said in the word for it and both together as a range, so a reader
// never has to work out which end a bare count came from. "" when the pane
// holds everything, which is the title a pane that fits has always had.
func paneHidden(from, to, n int) string {
	above, below := from, n-to
	switch {
	case above == 0 && below == 0:
		return ""
	case above == 0:
		return fmt.Sprintf("+%d more", below)
	case below == 0:
		return fmt.Sprintf("%d above", above)
	default:
		return fmt.Sprintf("%d above, %d more", above, below)
	}
}

// filterMissed reports whether the current filter matches nothing: rows then
// holds only the suggest row, since every surviving match contributes at
// least its group header. View reserves the notice's row from this, and
// reviewPanel renders the notice from it, so the two cannot drift.
func (p *picker) filterMissed(rows []row) bool {
	return p.filter != "" && len(rows) == 1
}

func (p *picker) reviewPanel(w, h int) string {
	inner := w - 4 // the panel border and its padding
	rows := p.rows()
	from, to := p.window(paneReviews, len(rows), h)
	// One name column for the whole pane, so the descriptions line up.
	// The widest label over the visible rows is cached under the same
	// key rows() itself validates (filter, open, and a by-value groups
	// snapshot): a frame that only moves the cursor reuses it instead
	// of re-scanning every label through Sanitize and cellWidth, and a
	// handler that rewrites a review misses rows()'s key, rebuilds the
	// rows, and recomputes the width with them. rows() above has just
	// re-validated p.rowsKey* against the live config, so the cached
	// answer is reused only while that key still matches this frame.
	nameW := 4
	if p.nameWValid && p.nameWFilter == p.filter && rowsOpenEqual(p.nameWOpen, p.open) &&
		groupsEqual(p.nameWGroups, p.cfg.Groups) && p.nameWCount == len(rows) {
		nameW = p.nameW
	} else {
		for _, r := range rows {
			if r.kind == rowReview {
				nameW = max(nameW, cellWidth(reviewLabel(r.review)))
			}
		}
		p.nameW, p.nameWFilter = nameW, p.filter
		p.nameWOpen = append(p.nameWOpen[:0], p.open...)
		p.nameWGroups = p.nameWGroups[:0]
		for _, g := range p.cfg.Groups {
			p.nameWGroups = append(p.nameWGroups, PickGroup{Name: g.Name,
				Reviews: append([]PickReview(nil), g.Reviews...)})
		}
		p.nameWCount = len(rows)
		p.nameWValid = true
	}
	nameW = min(nameW, inner/3)
	lines := make([]string, 0, h)
	for i := from; i < to; i++ {
		r := rows[i]
		cur := p.focus == paneReviews && i == p.cursor[paneReviews]
		switch r.kind {
		case rowSuggest:
			right := ""
			if p.suggest {
				if a := p.suggestAgent(); a != "" {
					right = styled(p.hues.get(a), a)
				} else {
					right = renderPalette(paletteDim, "any agent")
				}
			}
			lines = append(lines, pickLine(cur, inner,
				checkbox(p.suggest)+" "+renderPalette(paletteValue, "suggest")+
					renderPalette(paletteDim, "  an agent picks the reviews"), right))
		case rowGroup:
			g := p.cfg.Groups[r.group]
			// The triangle is the expanded state drawn, and a screen reader
			// reads it as a glyph with no meaning of its own (SC 1.4.1,
			// 4.1.2): the row names the state in words beside the group
			// name, the way the hint line already does once the cursor
			// arrives, so the state is readable from the row itself.
			mark := "▸"
			state := "collapsed"
			if p.open[r.group] || p.filter != "" {
				mark = "▾"
				state = "expanded"
			}
			on := p.groupOn(r.group)
			count := renderPalette(paletteDim, fmt.Sprintf("%d/%d", on, len(g.Reviews)))
			name := renderPalette(paletteValue, g.Name) + renderPalette(paletteDim, " ("+state+")")
			lines = append(lines, pickLine(cur, inner,
				renderPalette(paletteDim, mark)+" "+name,
				count+" "+meter(float64(on)/float64(max(len(g.Reviews), 1)), 6, cMark)))
		case rowReview:
			rev := r.review
			name := reviewLabel(rev)
			box := checkbox(p.selected[rev.Name])
			row := "   " + box + " " + pad(name, nameW)
			// The description is what makes a name mean something. It sits in
			// one column so the eye can run down it, and is the first thing to
			// go when the pane is narrow.
			if room := inner - cellWidth(row) - 3; room > 12 {
				row += " " + renderPalette(paletteFaint, trim(rev.Desc, room))
			}
			lines = append(lines, pickLine(cur, inner, row, ""))
		}
	}
	// A filter that matches nothing hides the whole tree: without a word,
	// silence reads as an empty prompt set rather than a search that missed.
	// The dashboard's feed carries a parallel message for the same reason.
	if p.filterMissed(rows) {
		lines = append(lines, renderPalette(paletteFaint, p.filterMissedMessage()))
	}
	// The title is laid as segments, so a pane too narrow for them all drops
	// whole readings instead of being cut mid-word, and what it dropped is
	// marked. A cut title could end at "none picked: auto-d", and it could
	// lose the "+N more" that says the pane is holding rows back: a review or
	// an agent missing from the list then reads as one that does not exist.
	// The dashboard's panel titles are fitted this way already.
	segs := []string{"REVIEWS"}
	if hidden := paneHidden(from, to, len(rows)); hidden != "" {
		segs = append(segs, renderPalette(paletteDim, hidden))
	}
	switch n := p.chosen(); {
	case p.suggest && n > 0:
		// The header says this same state as "agent-picked, N also scheduled",
		// and it is the header's phrasing: a pane title is the shorter row of
		// the two, so where both describe the state they read alike rather
		// than leaving the reader to work out that "plus N" and "N" are one
		// count told twice.
		segs = append(segs, renderPalette(paletteInfo, fmt.Sprintf("agent-picked, %d also scheduled", n)))
	case p.suggest:
		segs = append(segs, renderPalette(paletteInfo, "chosen by an agent at run time"))
	case n == 0:
		segs = append(segs, fmt.Sprintf("all %d", len(p.knownReviews)))
	default:
		segs = append(segs, fmt.Sprintf("%d of %d", n, len(p.knownReviews)))
	}
	if p.filter != "" {
		segs = append(segs, renderPalette(paletteInfo, "/"+p.filter))
	}
	return panel(paneTitle(segs, inner), strings.Join(lines, "\n"), inner, h)
}

func (p *picker) agentPanel(w, h int) string {
	inner := w - 4
	if len(p.cfg.Agents) == 0 {
		// The pane still takes focus when it has nothing to list, so it must
		// carry the cursor bar like any other pane: a screen with no ❯ leaves
		// the keyboard nowhere to be. The row says what is missing and stops
		// there: a panel is padded to its width, not wrapped, so a second
		// clause naming the fix is cut mid-word ("gauntlet doc") with nothing
		// to mark the cut. The full sentence is on the status line, and in
		// the help and the narrow fallback, all of which have room for it.
		body := renderPalette(paletteBad, "none installed")
		if p.focus == paneAgents {
			body = renderPalette(paletteInfo, "❯ ") + body
		} else {
			body = "  " + body
		}
		return panel("AGENTS", body, inner, h)
	}
	from, to := p.window(paneAgents, len(p.cfg.Agents), h)
	lines := make([]string, 0, h)
	for i := from; i < to; i++ {
		cur := p.focus == paneAgents && i == p.cursor[paneAgents]
		label := p.cfg.Agents[i]
		lines = append(lines, pickLine(cur, inner,
			checkbox(p.agents[i])+" "+styled(p.hues.get(label), label), ""))
	}
	segs := []string{"AGENTS"}
	if hidden := paneHidden(from, to, len(p.cfg.Agents)); hidden != "" {
		segs = append(segs, renderPalette(paletteDim, hidden))
	}
	checked := 0
	for _, on := range p.agents {
		if on {
			checked++
		}
	}
	switch {
	case checked == 0:
		segs = append(segs, renderPalette(paletteDim, "none picked: auto-detect"))
	case checked == len(p.cfg.Agents):
		segs = append(segs, renderPalette(paletteDim, "all picked"))
	default:
		segs = append(segs, renderPalette(paletteDim, fmt.Sprintf("%d of %d picked", checked, len(p.cfg.Agents))))
	}
	return panel(paneTitle(segs, inner), strings.Join(lines, "\n"), inner, h)
}

func (p *picker) runPanel(w, h int) string {
	inner := w - 4
	from, to := p.window(paneOptions, len(p.opts), h)
	lines := make([]string, 0, h)
	for i := from; i < to; i++ {
		o := p.opts[i]
		cur := p.focus == paneOptions && i == p.cursor[paneOptions]
		var left, right string
		inert := p.optionInert(&o)
		note := p.inertNote(&o)
		switch o.kind {
		case optCount:
			left = "  " + o.label
			// Concurrency against the machine, drawn like every other meter:
			// the unlit remainder is the headroom left.
			frac := float64(o.n) / float64(max(p.cfg.CPUs, 1))
			value := renderPalette(paletteValue, fmt.Sprint(o.n)) + renderPalette(paletteDim, fmt.Sprintf("/%d cpu", p.cfg.CPUs))
			right = meter(frac, 8, heatColor(frac)) + " " + value
			if cellWidth(left)+cellWidth(right)+1 > inner-2 {
				right = value
			}
			if inert {
				left, right = inertRow("  "+o.label, note,
					fmt.Sprint(o.n)+fmt.Sprintf("/%d cpu", p.cfg.CPUs))
			}
		case optCycle:
			// A cycle row that cannot apply yet is drawn inert: the suggest
			// agent without suggest, a merge target without commits.
			value := o.values[o.idx]
			applies := !p.optionDisabled(&o)
			chosen := styled(p.hues.get(value), value)
			if o.flag == "--merge-into" {
				chosen = renderPalette(paletteValue, value)
			}
			left = "  " + o.label
			switch {
			case !applies:
				left, right = inertRow("  "+o.label, note, value)
			case o.idx == 0:
				right = renderPalette(paletteDim, value)
			default:
				right = chosen
			}
		default:
			left = checkbox(o.on) + " " + o.label
			if inert {
				mark := "[ ] "
				if o.on {
					mark = "[x] "
				}
				// The marked label is the one reading that keeps its columns,
				// so it goes in where inertRow puts a label and the note
				// takes the value's place beside it.
				left, right = inertRow(mark+o.label, note, "")
			}
		}
		if right != "" {
			// A row too narrow for label and value together keeps the one
			// that fits in half the row and cuts the other with the marker.
			// Cutting both in half left "suggest ag" beside "from the poo",
			// which reads as two options rather than as one row.
			//
			// A row carrying a note is the one exception: the note names a
			// state the value cannot act on until the state changes, so it
			// takes the value's place and the label keeps its columns. Half a
			// label is a name of nothing, and a row cut that way read as
			// "suggest agent …" beside "gauntlet (defaul…", naming neither the
			// option nor the reason it is unavailable.
			bodyW := inner - 2
			lw, rw := cellWidth(left), cellWidth(right)
			if strings.TrimSpace(note) != "" {
				if lw+1 > bodyW {
					left, right = clipEllipsis(left, bodyW), ""
				} else if lw+rw+1 > bodyW {
					// A cut note must end on a word boundary: "(sug…" names
					// a reason that does not exist, and the full reason is
					// one hint line away. Whole words plus the marker, the
					// way the command line is cut; no word fits, and the
					// marker alone stands, as before.
					right = clipWords(right, max(bodyW-lw-1, 1))
				}
			} else if lw+rw+1 > bodyW {
				if lw <= bodyW/2 {
					right = clipEllipsis(right, max(bodyW-lw-1, 1))
				} else {
					right = clipEllipsis(right, max(bodyW/2, 1))
					left = clipEllipsis(left, max(bodyW-cellWidth(right)-1, 1))
				}
			}
		}
		lines = append(lines, pickLine(cur, inner, left, right))
	}
	segs := []string{"RUN"}
	if hidden := paneHidden(from, to, len(p.opts)); hidden != "" {
		segs = append(segs, renderPalette(paletteDim, hidden))
	}
	return panel(paneTitle(segs, inner), strings.Join(lines, "\n"), inner, h)
}

// inertRow lays a run-pane row that cannot apply in the current mode.
//
// The note is why the row is dim, and it is a whole reading in its own right:
// appending it to the label made the label compete with the value for a row
// the right column is already too narrow for, and a row that then had to cut
// both read as "suggest agent …" beside "gauntlet (defaul…", naming neither
// the option nor the reason it is unavailable. So the note takes the value's
// place, whole. Only a row with no note falls back to drawing the value, dim
// like the label, which is what a stacked row's own ceiling produces.
//
// left is the row's label as its own kind already laid it out, so the two
// spaces a count or a cycle row indents by stay on the row that has them.
func inertRow(left, note, value string) (string, string) {
	if note = strings.TrimSpace(note); note != "" {
		return renderPalette(paletteFaint, left), renderPalette(paletteFaint, note)
	}
	return renderPalette(paletteFaint, left), renderPalette(paletteFaint, value)
}

// reviewLabel is a review's name as the pane shows it: the -review suffix is
// noise repeated 50 times, and a prompt the reviewed tree carries overrides
// the bundled one of that name, which is worth knowing before picking it.
func reviewLabel(rev PickReview) string {
	name := reviewShort(rev.Name)
	if rev.Project {
		name += " [project]"
	}
	return name
}

func checkbox(on bool) string {
	if on {
		return renderPalette(paletteOK, "[x]")
	}
	return renderPalette(paletteDim, "[ ]")
}

// pickLine lays one row out: left text, right text, and the cursor bar that
// says which row the keys will act on. The bar is the word "cursor:" plus
// "❯", not colour alone and not a shape a screen reader must guess at: a
// reader that cannot rely on hue or on an unlabelled glyph still hears which
// row the keys act on (SC 1.3.3, 1.4.1). The word costs 9 cells of the row
// (7 for "cursor:" plus the ❯ and its space), so what fits a 2-cell indent
// does not fit under it: the label gives way first, keeping the value
// whole. The panel pads every row to the same width, so a row cut short
// here shows as trailing space, never as a clipped value.
func pickLine(cursor bool, w int, left, right string) string {
	if !cursor {
		body := spread(left, right, max(w-2, 1))
		return "  " + body
	}
	bodyW := max(w-9, 1)
	lw, rw := cellWidth(left), cellWidth(right)
	if lw+rw+1 > bodyW && right != "" {
		if rw <= bodyW && lw > 1 {
			left = clipEllipsis(left, max(bodyW-rw-1, 1))
		} else {
			right = clipEllipsis(right, max(bodyW-lw-1, 1))
		}
	} else if lw > bodyW {
		left = clipEllipsis(left, bodyW)
	}
	body := spread(left, right, bodyW)
	if right == "" {
		body = spread(left, "", bodyW)
	}
	return renderPalette(paletteInfo, "cursor:❯ ") + body
}

// threeFifths is w*3/5 without the intermediate product: splitting
// w into quotient and remainder keeps every step inside int for any
// w, where w*3 wraps for w past MaxInt/3. Exact for w >= 0, which every
// terminal width is.
func threeFifths(w int) int {
	q, r := w/5, w%5
	return q*3 + r*3/5
}
