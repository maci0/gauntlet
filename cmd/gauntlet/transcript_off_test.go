// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

//go:build notoktop

package main

import "testing"

// The shipped definitions name transcript roots; a build without transcript
// reading still runs them, unmeasured. It used to refuse every command.
func TestNotoktopAcceptsShippedDefinitions(t *testing.T) {
	if _, err := parseFlags([]string{"--list"}); err != nil {
		t.Fatalf("a plain --list was refused: %v", err)
	}
}
