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
