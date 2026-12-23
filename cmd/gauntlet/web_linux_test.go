// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// A server started in a terminal runs what the page launches, and a question
// put to that terminal held the run while the page said it was running.
func TestARunFromThePageDoesNotAskTheServersTerminal(t *testing.T) {
	real := os.Stdin
	os.Stdin = openTerminal(t)
	t.Cleanup(func() { os.Stdin = real; setWebTap(nil, nil) })
	if !stdinIsTerminal() {
		t.Fatal("a command line run in a terminal has nobody to ask")
	}
	setWebTap(func(runner.Event) {}, runner.NewPauseGate())
	if stdinIsTerminal() {
		t.Error("a run from the page asks on the server's terminal")
	}
}
