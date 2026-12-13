// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/maci0/gauntlet/internal/runner"
)

// Reset and removing an agent used to dispatch on the menu's enter, the
// same press that opens every harmless action. Both now ask first: the
// ask names the press that confirms, a stray key declines without
// acting, and enter again dispatches.
func TestControlsDestructiveActionsAskFirst(t *testing.T) {
	for _, tc := range []struct{ name, tab, action string }{
		{"reset", "4", "reset"},
		{"remove agent", "2", "agent-remove"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []runner.ControlCommand
			m := newModel(Config{
				Controls: controlTestRead(func() runner.ControlSnapshot {
					return runner.ControlSnapshot{
						Agents: []runner.ControlRow{{ID: "agent", State: "enabled"}},
					}
				}),
				Control: func(_ string, c runner.ControlCommand) error { got = append(got, c); return nil },
			})
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
			controlApply(t, m, controlPress(m, "c"))
			controlPress(m, tc.tab)
			if cmd := controlMenu(t, m, tc.action); cmd != nil {
				t.Fatal("a destructive action dispatched without asking")
			}
			if len(got) != 0 {
				t.Fatalf("dispatched before confirmation: %+v", got)
			}
			if !strings.Contains(m.controls.feedback, "again to confirm") {
				t.Fatalf("no confirmation ask on the status line: %q", m.controls.feedback)
			}
			controlPress(m, "j")
			if len(got) != 0 || !strings.Contains(m.controls.feedback, "cancelled") {
				t.Fatalf("a stray key did not decline cleanly: got=%+v feedback=%q", got, m.controls.feedback)
			}
			if cmd := controlMenu(t, m, tc.action); cmd != nil {
				t.Fatal("second ask dispatched without enter")
			}
			controlApply(t, m, controlPress(m, "enter"))
			if len(got) != 1 || got[0].Action != tc.action {
				t.Fatalf("confirmation did not dispatch %q: %+v", tc.action, got)
			}
		})
	}
}

// Completion feedback spoke in command slugs ("agent-failure-threshold
// applied") while every menu names the same action in words. The status
// line now uses the menu's words too.
func TestControlsFeedbackUsesMenuWords(t *testing.T) {
	m := newModel(Config{
		Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{Agents: []runner.ControlRow{{ID: "agent"}}}
		}),
		Control: func(_ string, _ runner.ControlCommand) error { return nil },
	})
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
	controlApply(t, m, controlPress(m, "c"))
	controlPress(m, "2")
	controlMenu(t, m, "agent-failure-threshold")
	controlPress(m, "3")
	cmd := controlPress(m, "enter")
	if !strings.Contains(m.controls.feedback, "Applying failure threshold") {
		t.Fatalf("the pending feedback names the slug, not the action: %q", m.controls.feedback)
	}
	controlApply(t, m, cmd)
	if m.controls.feedback != "failure threshold applied" {
		t.Fatalf("completion feedback = %q, want the menu's words", m.controls.feedback)
	}
}

// A shortcut with nothing to act on, or aimed at another tab's row, used
// to answer nothing, indistinguishable from a broken key. Each press now
// says why on the same status line other refusals use.
func TestControlsDeadShortcutsSayWhy(t *testing.T) {
	empty := func() *model {
		m := newModel(Config{Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{}
		})})
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
		controlApply(t, m, controlPress(m, "c"))
		return m
	}
	for _, key := range []string{" ", "enter", "i"} {
		m := empty()
		controlPress(m, key)
		if !strings.Contains(m.controls.feedback, "Select a row first") {
			t.Fatalf("key %q on an empty list: feedback %q", key, m.controls.feedback)
		}
	}
	withRow := func(tab string) *model {
		m := newModel(Config{Controls: controlTestRead(func() runner.ControlSnapshot {
			return runner.ControlSnapshot{
				Reviews:  []runner.ControlRow{{ID: "review"}},
				Agents:   []runner.ControlRow{{ID: "agent"}},
				Settings: []runner.ControlRow{{ID: "max-loops", State: "0"}},
			}
		})})
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
		controlApply(t, m, controlPress(m, "c"))
		controlPress(m, tab)
		return m
	}
	for _, tc := range []struct{ tab, key, want string }{
		{"1", "f", "Workers tab"},
		{"2", "s", "Reviews tab"},
		{"4", "+", "+/-"},
		{"4", "g", "Reviews tab"},
	} {
		m := withRow(tc.tab)
		controlPress(m, tc.key)
		if !strings.Contains(m.controls.feedback, tc.want) {
			t.Fatalf("key %q on tab %s: feedback %q, want %q named", tc.key, tc.tab, m.controls.feedback, tc.want)
		}
	}
	// A set row has no list shortcuts but p: space there says so instead
	// of answering nothing.
	m := withRow("1")
	controlPress(m, "g")
	controlPress(m, " ")
	if !strings.Contains(m.controls.feedback, "Review sets") {
		t.Fatalf("space on a review set: feedback %q", m.controls.feedback)
	}
}

// [/] switch directories, so on a one-directory run they fire
// switchControlDir for a switch that cannot happen and answered nothing,
// indistinguishable from a dead key. Each press now says why on the status
// line, the way the dead shortcuts above do.
func TestControlsDirectoryKeysOnOneDirectorySayWhy(t *testing.T) {
	for _, key := range []string{"[", "]"} {
		m := newModel(Config{
			Dirs: []string{"/one/project"},
			Controls: controlTestRead(func() runner.ControlSnapshot {
				return runner.ControlSnapshot{Reviews: []runner.ControlRow{{ID: "review"}}}
			}),
		})
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 16})
		controlApply(t, m, controlPress(m, "c"))
		controlPress(m, key)
		if !strings.Contains(m.controls.feedback, "one directory") {
			t.Fatalf("key %q on a one-directory run: feedback %q", key, m.controls.feedback)
		}
		if !m.controls.open {
			t.Fatalf("key %q closed the controls it could not switch within", key)
		}
	}
}

// +/- at the concurrency bound answered nothing: the meter was already
// full and the press looked dead. It now says which bound stopped it.
func TestPickConcurrencyAtBoundSaysWhy(t *testing.T) {
	p := demoPicker()
	p.concurrency().n = 8 // this machine's cpu count in the fixture
	press(p, "+")
	if p.concurrency().n != 8 {
		t.Fatal("+ moved concurrency past the cpu count")
	}
	if status := stripANSI(p.renderStatus()); !strings.Contains(status, "already at 8") {
		t.Fatalf("+ at the ceiling answered nothing: %q", status)
	}
	p.concurrency().n = 1
	press(p, "-")
	if status := stripANSI(p.renderStatus()); !strings.Contains(status, "already at 1") {
		t.Fatalf("- at the floor answered nothing: %q", status)
	}
	press(p, "+")
	if p.concurrency().n != 2 || strings.Contains(stripANSI(p.renderStatus()), "already at") {
		t.Fatalf("moving off the bound left the bound message: n=%d status=%q",
			p.concurrency().n, stripANSI(p.renderStatus()))
	}
}
