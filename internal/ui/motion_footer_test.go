// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"
)

// The motion stop is named on the screen that moves at widths of 120 columns
// and over (footerKeys gates the segment on m.w >= 120), not only in the help
// overlay a reader on a turning screen has to open first (SC 2.2.2). The
// label says what a press does in the current state: still while motion runs,
// motion again once the session override holds it. Under
// GAUNTLET_NO_ANIMATION the label stays "still": a press cannot turn motion
// back on there.
func TestFooterNamesTheMotionStop(t *testing.T) {
	m := newModel(demoConfig())
	m.w, m.h, m.ready = 140, 30, true
	defer func() { motionStillOverride.Store(false) }()
	motionStillOverride.Store(false)
	footer := lastLine(stripANSI(m.renderFooter()))
	if !strings.Contains(footer, "m:still") {
		t.Fatalf("the footer never names the motion stop:\n%s", footer)
	}
	motionStillOverride.Store(true)
	footer = lastLine(stripANSI(m.renderFooter()))
	if !strings.Contains(footer, "m:motion") {
		t.Fatalf("a still screen's footer does not say m turns motion back on:\n%s", footer)
	}
	// Below the 120-column gate the segment is not named and no reading
	// loses its place to it, whatever room the legend would have had.
	// GAUNTLET_TUI is the screen-reader opt-out (see TestNoTUIFollowsTheBooleanRule).
	motionStillOverride.Store(false)
	m.w = 80
	m.haveLines = true
	m.ins, m.del = 120, 30
	footer = lastLine(stripANSI(m.renderFooter()))
	if strings.Contains(footer, "m:still") {
		t.Fatalf("a narrow footer bought the motion hint with a reading:\n%s", footer)
	}
	if !strings.Contains(footer, "+120/-30 lines") {
		t.Fatalf("a narrow footer lost the diff:\n%s", footer)
	}
}
