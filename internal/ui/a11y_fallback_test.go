// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The small-terminal fallback still repaints ten times a second, so its
// footer must name the motion stop and the key must answer there (SC 2.2.2),
// the way the full dashboard does at width 120 and up.
func TestFallbackNamesAndHonorsMotionStop(t *testing.T) {
	m := newModel(demoConfig())
	m.w, m.h, m.ready = minDashboardW-1, 30, true
	m.done = false
	defer func() { motionStillOverride.Store(false) }()
	motionStillOverride.Store(false)
	footer := stripANSI(m.renderMinimal())
	if !strings.Contains(footer, "m still") {
		t.Fatalf("the fallback never names the motion stop:\n%s", footer)
	}
	updated, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	um := updated.(*model)
	if !motionStillOverride.Load() {
		t.Fatal("m at fallback size did not still the screen")
	}
	_ = um
	footer = stripANSI(um.renderMinimal())
	if !strings.Contains(footer, "m motion") {
		t.Fatalf("a still fallback's footer does not say m turns motion back on:\n%s", footer)
	}
}
