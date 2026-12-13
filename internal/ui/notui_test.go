// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import "testing"

// GAUNTLET_TUI is the screen-reader opt-out for the alt-screen interfaces:
// any value but the off spellings refuses painting (SC 1.3.1, 4.1.3); the
// off spellings defer to painting, like the motion variables.
func TestNoTUIFollowsTheBooleanRule(t *testing.T) {
	for _, on := range []string{"1", "true", "yes"} {
		t.Setenv(envNoTUI, on)
		if !NoTUI() {
			t.Fatalf("%s=%q: NoTUI is false, want the alt screen refused", envNoTUI, on)
		}
	}
	for _, off := range []string{"", "0", "false", "no", "off", " OFF "} {
		t.Setenv(envNoTUI, off)
		if NoTUI() {
			t.Fatalf("%s=%q: NoTUI is true, want painting allowed", envNoTUI, off)
		}
	}
}
