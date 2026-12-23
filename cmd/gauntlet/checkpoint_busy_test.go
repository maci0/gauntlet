// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// probeBusy names the first directory that blocks a resume, in the same
// collation the listing beside it uses. Both directories are locked here, so
// the sort chooses which one gets named: byte order reaches "Ärchi" last,
// collation files it under A, where the operator expects it.
func TestProbeBusyNamesFirstBusyByCollation(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	root := t.TempDir()
	zebra := filepath.Join(root, "Zebra")
	archi := filepath.Join(root, "Ärchi")
	for _, d := range []string{zebra, archi} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Skipf("this filesystem rejects %q: %v", d, err)
		}
	}
	cp := checkpoint{Handoff: handoff{RunID: "20261001T015123Z-1a2b", Dirs: map[string]dirHandoff{
		handoffKey(zebra): {}, handoffKey(archi): {},
	}}}
	for _, d := range []string{zebra, archi} {
		lock, err := runner.Acquire(runner.LockPath(d))
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Release()
	}
	got, _, err := probeBusy(checkpointDirs(cp), false)
	if err != nil {
		t.Fatalf("probeBusy: %v", err)
	}
	if got != archi {
		t.Fatalf("probeBusy = %q, want %q (collation files Ärchi under A, before Zebra)", got, archi)
	}
}

// A corrupt handoff can carry math.MaxInt loops per directory; the total
// saturates instead of wrapping negative, which would read as a run that
// finished no loops. The reload count saturates the same way checkpoint.go
// already guards it on the resume path.
func TestHandoffLoopsAndReloadsSaturate(t *testing.T) {
	h := handoff{Dirs: map[string]dirHandoff{
		"a": {Loops: math.MaxInt}, "b": {Loops: math.MaxInt}, "c": {Loops: -5},
	}}
	if got := h.Loops(); got != math.MaxInt {
		t.Fatalf("Loops() = %d, want saturated %d", got, math.MaxInt)
	}
	if got := nextReloads(math.MaxInt); got != math.MaxInt {
		t.Fatalf("nextReloads(MaxInt) = %d, want %d", got, math.MaxInt)
	}
	if got := nextReloads(2); got != 3 {
		t.Fatalf("nextReloads(2) = %d, want 3", got)
	}
}
