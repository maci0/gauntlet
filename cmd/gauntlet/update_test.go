// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"strings"
	"testing"
)

// A run started with --hot-reload=false watches for no new binary, so it must
// not announce a reload that never comes.
func TestAutoUpdateAnnouncesAReloadOnlyWhenOneFollows(t *testing.T) {
	for _, hotReload := range []bool{true, false} {
		got := installedNotice("v9.9.9", hotReload)
		if !strings.Contains(got, "v9.9.9") || strings.Contains(got, "reloading") != hotReload {
			t.Errorf("hot reload %v: %q", hotReload, got)
		}
	}
}
