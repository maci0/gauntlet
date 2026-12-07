// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// busyDir names the first directory that blocks a resume, in the same
// collation the listing beside it uses. Two directories are both locked
// here, so which one gets named is the sort's choice: byte order reaches
// "Ärchi" last, after every ASCII name, while collation files it under A
// where the operator looking at the listing expects it.
func TestBusyDirNamesFirstBusyByCollation(t *testing.T) {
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
	got, err := busyDir(cp)
	if err != nil {
		t.Fatalf("busyDir: %v", err)
	}
	if got != archi {
		t.Fatalf("busyDir = %q, want %q (collation files Ärchi under A, before Zebra)", got, archi)
	}
}
