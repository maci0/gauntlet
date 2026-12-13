// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"
)

// GAUNTLET_TUI refuses --tui with the variable named, before the terminal
// gate: the plain path is the screen-reader path (SC 1.3.1).
func TestTUINeedsNoTUIRefusal(t *testing.T) {
	t.Setenv("GAUNTLET_TUI", "1")
	_, err := parseFlags([]string{"--tui"})
	if err == nil {
		t.Fatal("parseFlags with GAUNTLET_TUI=1 and --tui should be refused")
	}
	if !strings.Contains(err.Error(), "GAUNTLET_TUI") {
		t.Fatalf("the refusal should name GAUNTLET_TUI, got %q", err.Error())
	}
}
