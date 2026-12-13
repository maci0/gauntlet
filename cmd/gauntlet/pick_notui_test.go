// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"
)

// GAUNTLET_TUI refuses the alt-screen launcher before the terminal gate: a
// screen reader cannot navigate its repainted grid, so pick exits naming
// the flags to compose instead (SC 1.3.1).
func TestPickRefusesWhenNoTUISet(t *testing.T) {
	t.Setenv("GAUNTLET_TUI", "1")
	code := 0
	got := captureStderr(t, func() int {
		code = run([]string{"pick"})
		return code
	})
	if code != exitUsage {
		t.Fatalf("pick with GAUNTLET_TUI=1 = exit %d, want %d (%s)", code, exitUsage, got)
	}
	if !strings.Contains(got, "GAUNTLET_TUI") || !strings.Contains(got, "flags") {
		t.Fatalf("the refusal should name GAUNTLET_TUI and the flags path, got %q", got)
	}
}
