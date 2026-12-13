// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"testing"
)

// TestMain points HOME at a scratch directory before any test runs.
//
// The launch path prepares each agent's state directory under HOME
// (sandboxStateDirs, e.g. ~/.claude) with MkdirAll and refuses the launch
// when that fails. Tests that launch a fake agent therefore wrote into the
// operator's real HOME — and failed outright on a machine with a read-only
// or absent HOME — unless the test remembered to setenv. One scratch HOME
// for the package keeps every launch off the real tree; tests that need a
// specific HOME still override it locally.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "gauntlet-runner-home-*")
	if err != nil {
		os.Exit(m.Run())
	}
	os.Setenv("HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}
