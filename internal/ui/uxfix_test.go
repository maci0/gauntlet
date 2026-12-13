// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maci0/gauntlet/internal/runner"
)

// A controls editor submission the runner refuses leaves the editor with
// the typed value intact, so the fix is an edit to what is on screen, not a
// retype from memory.
func TestControlsRejectedInputStaysForCorrection(t *testing.T) {
	m := newModel(Config{
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{Agents: []runner.ControlRow{{ID: "agent"}}}
		}),
		Control: func(_ string, c runner.ControlCommand) error {
			if c.Value == "bogus" {
				return errors.New("bad value")
			}
			return nil
		},
	})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "2")
	controlMenu(t, m, "agent-limit")
	controlPress(m, "ctrl+u")
	controlPress(m, "bogus")
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	controlApply(t, m, cmd)
	if m.controls.input == nil || m.controls.value != "bogus" {
		t.Fatalf("a refused value lost the editor: open=%v value=%q feedback=%q", m.controls.input != nil, m.controls.value, m.controls.feedback)
	}
	if !strings.Contains(m.controls.feedback, "bad value") {
		t.Fatalf("a refused value does not say why: %q", m.controls.feedback)
	}
}

// Pressing an inert run-pane row (stacked owns it, or its switch is off)
// says why on the status line instead of answering nothing.
func TestPickerInertOptionPressSaysWhy(t *testing.T) {
	p := demoPicker()
	p.focus = paneOptions
	p.cursor[paneOptions] = optSuggestAgent
	press(p, " ")
	status := stripANSI(p.renderStatus())
	if !strings.Contains(status, "suggest is off") {
		t.Fatalf("pressing a disabled option answered nothing: %q", status)
	}
}

// The launcher has no moving glyph behind it, so an m press changed
// nothing on screen and read as a dead key: the status line now names the
// result, and a second press names the way back. The toggle itself is
// pinned in TestPickerCursorWordAndMotionStop; this pins the answer.
func TestPickerMotionPressNamesItsResult(t *testing.T) {
	t.Setenv(envNoAnimation, "")
	t.Setenv(envNoMotion, "")
	t.Setenv(envReducedMotion, "")
	defer func() { motionStillOverride.Store(false) }()
	motionStillOverride.Store(false)
	p := demoPicker()
	p.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	press(p, "m")
	if got := stripANSI(p.renderStatus()); !strings.Contains(got, "motion still (m toggles it)") {
		t.Fatalf("m on the launcher answered nothing: %q", got)
	}
	press(p, "m")
	if got := stripANSI(p.renderStatus()); !strings.Contains(got, "motion on (m toggles it)") {
		t.Fatalf("a second m on the launcher answered nothing: %q", got)
	}
	press(p, "j")
	if got := stripANSI(p.renderStatus()); strings.Contains(got, "motion on") {
		t.Fatalf("the motion answer outlived its press: %q", got)
	}
}

// a on the run pane holds switches, not a selection to take or clear, so
// the press says so and names where a does work instead of answering
// nothing.
func TestPickerAllNoneOnRunPaneSaysWhy(t *testing.T) {
	p := demoPicker()
	p.focus = paneOptions
	before := p.argv()
	press(p, "a")
	status := stripANSI(p.renderStatus())
	if !strings.Contains(status, "a: not switches (reviews/agents)") {
		t.Fatalf("a on the run pane answered nothing: %q", status)
	}
	after := p.argv()
	if len(before) != len(after) {
		t.Fatalf("a on the run pane changed the run: %v -> %v", before, after)
	}
	for i := range before {
		if before[i] != after[i] {
			t.Fatalf("a on the run pane changed the run: %v -> %v", before, after)
		}
	}
	p.w, p.h = 40, 14
	if got := stripANSI(p.renderNarrow()); !strings.Contains(got, "a: not switches (reviews/agents)") {
		t.Fatalf("the narrow fallback dropped the a answer: %q", got)
	}
}
