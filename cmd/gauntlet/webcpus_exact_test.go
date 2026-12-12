// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"runtime"
	"testing"
)

// The web config's CPU count clamps --jobs in buildWebArgv, so it must be
// the same affinity-capped ceiling the picker offers (availableCPUs),
// not the raw NumCPU a pinned process would overshoot. With GOMAXPROCS=1
// the advertised count and the clamp context must both read 1.
func TestWebConfigCPUsMatchAvailableCPUs(t *testing.T) {
	prev := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	runtime.GOMAXPROCS(1)
	if got := availableCPUs(); got != 1 {
		t.Fatalf("premise: availableCPUs with GOMAXPROCS=1 = %d, want 1", got)
	}
	doc, bctx, _, err := (&webServer{defaultDir: t.TempDir()}).buildWebConfig(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if doc.CPUs != 1 {
		t.Errorf("webConfigDoc.CPUs = %d, want 1 (availableCPUs under GOMAXPROCS=1)", doc.CPUs)
	}
	if bctx.CPUs != 1 {
		t.Errorf("webBuildCtx.CPUs = %d, want 1 (availableCPUs under GOMAXPROCS=1)", bctx.CPUs)
	}
	// And the clamp itself: jobs above the ceiling collapses to it.
	st := webBaseState()
	st.Jobs = 8
	argv, blocked := buildWebArgv(st, bctx)
	if blocked != "" {
		// Dirty/blocked states vary by fixture environment; the jobs
		// clamp is what is pinned here, read from argv below.
		_ = blocked
	}
	for _, a := range argv {
		if a == "--jobs" || a == "-j" {
			t.Errorf("argv carries an explicit jobs flag %v, want clamped to 1 (omitted)", argv)
		}
	}
}
