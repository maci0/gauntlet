// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"os"
	"testing"
)

// TestMain keeps the user's own git configuration out of the tests. With
// commit signing on, every fixture commit asked their key agent for a
// signature, and one that waits for a person holds the suite for as long.
func TestMain(m *testing.M) {
	os.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	os.Exit(m.Run())
}
