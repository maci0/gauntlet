// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maci0/gauntlet/internal/runner"
)

// The launcher help overlay shares the dashboard page, legend included, but
// its motion key press does nothing: no moving glyph sits behind it to hold
// still. Naming that key there advertised a dead key, so its row leaves it
// out. The dashboard behind its own overlay still names the key it binds.
func TestPickHelpLegendOmitsTheMotionKey(t *testing.T) {
	p := demoPicker()
	p.help = true
	legend := lastLine(stripANSI(p.View()))
	if strings.Contains(legend, "still") || strings.Contains(legend, "motion") {
		t.Fatalf("the launcher help legend names the dead motion key: %q", legend)
	}
	for _, want := range []string{"q/esc close", "j/k scroll", "pgup/pgdn"} {
		if !strings.Contains(legend, want) {
			t.Fatalf("the launcher help legend lost %q: %q", want, legend)
		}
	}
	m := newModel(demoConfig())
	m.w, m.h, m.help, m.ready = 100, 30, true, true
	if got := lastLine(stripANSI(m.View())); !strings.Contains(got, "still") {
		t.Fatalf("the dashboard help legend lost the motion key: %q", got)
	}
}

// An agents pane with nothing installed still takes focus. Toggling and
// moving there act on no row, so the legend leaves them off.
func TestPickEmptyAgentsPaneLegendDropsDeadKeys(t *testing.T) {
	p := demoPicker()
	p.cfg.Agents = nil
	p.focus = paneAgents
	legend := stripANSI(p.renderKeys())
	for _, dead := range []string{"space:toggle", "j/k:move", "a:all/none"} {
		if strings.Contains(legend, dead) {
			t.Fatalf("the empty agents pane legend advertises %q: %q", dead, legend)
		}
	}
	for _, live := range []string{"tab:pane", "q:cancel"} {
		if !strings.Contains(legend, live) {
			t.Fatalf("the empty agents pane legend lost %q: %q", live, legend)
		}
	}
}

// While typing, the arrows move the reviews cursor. The narrow fallback
// draws no pane for it, so there they move nothing the reader can see.
func TestPickNarrowTypingArrowsMoveNothing(t *testing.T) {
	p := demoPicker()
	p.w, p.h = 40, 14
	press(p, "/")
	before := p.cursor[paneReviews]
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	if p.cursor[paneReviews] != before {
		t.Fatalf("down at fallback size moved the hidden cursor: %d -> %d", before, p.cursor[paneReviews])
	}
	p.Update(tea.KeyMsg{Type: tea.KeyUp})
	if p.cursor[paneReviews] != before {
		t.Fatalf("up at fallback size moved the hidden cursor: %d", p.cursor[paneReviews])
	}
	p.w, p.h = 100, 30
	p.Update(tea.KeyMsg{Type: tea.KeyDown})
	if p.cursor[paneReviews] == before {
		t.Fatal("down at full size stopped moving the cursor")
	}
}

// Below the full frame size the fallback draws no feed, so pause, scroll and
// filter have nothing on screen to act on. There they answer nothing, so f
// cannot narrow an invisible feed that would surface only on a resize.
func TestFallbackSizeFeedKeysAnswerNothing(t *testing.T) {
	m := newModel(demoConfig())
	m.w, m.h, m.ready = 40, 10, true
	for _, ev := range demoEvents() {
		m.apply(ev)
	}
	before := m.filter
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("f")})
	if m.filter != before {
		t.Fatal("f at fallback size narrowed the feed nobody can see")
	}
	m.Update(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
	if m.paused {
		t.Fatal("space at fallback size paused a feed that is not drawn")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("k")})
	if m.scroll != 0 {
		t.Fatalf("k at fallback size scrolled the invisible feed: %d", m.scroll)
	}
	// Help still opens there: it is a full screen of its own.
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("?")})
	if !m.help {
		t.Fatal("? at fallback size stopped opening help")
	}
}

// A finished run prints nothing more, so its empty filtered feed must not
// promise arrivals with "yet" beside a DONE header. Widening still works.
func TestDoneFilteredEmptyFeedDoesNotPromiseArrivals(t *testing.T) {
	m := newModel(demoConfig())
	m.w, m.h, m.ready = 80, 24, true
	m.apply(runner.Event{Kind: runner.EvOutput, Review: "sec-review", Agent: "claude", Text: "a plain narration line"})
	m.filter = feedSignal
	m.feedDirty = true
	m.Update(doneMsg{})
	got := stripANSI(m.renderFeed(76, 3))
	if strings.Contains(got, "yet") {
		t.Fatalf("a finished run still promises arrivals: %q", got)
	}
	if !strings.Contains(got, "f to widen") {
		t.Fatalf("the empty filtered feed lost its way out: %q", got)
	}
}
