// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/gauntlethome"
	"github.com/maci0/gauntlet/internal/report"
)

// The root being writable is not the question a run asks: every journal is
// created through MkdirAllPrivateDurable, which refuses to create through a
// component that is not a real directory. A runs/ that arrived as a symlink
// refuses every journal write while a plain create in the root still succeeds.
// A run reports that loss at startup (two Warning lines in main.go) and
// then runs without a journal; doctor has to call such a root unusable, or
// an install that records nothing looks healthy.
func TestDoctorReportsAStateRootWhoseJournalsCannotBeCreated(t *testing.T) {
	state := t.TempDir()
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	// Under a symlinked temporary directory the root is already unjournalable
	// for a reason this test is not about.
	if err := gauntlethome.CheckChain(state); err != nil {
		t.Skipf("the scratch directory's own chain is not creatable: %v", err)
	}
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(state, "runs")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	t.Setenv("GAUNTLET_HOME", state)
	t.Setenv("PATH", t.TempDir())

	var buf strings.Builder
	code := doctor(&buf, report.Palette{}, nil, 80)
	out := buf.String()
	if !strings.Contains(out, "State root unusable") || !strings.Contains(out, "is not a real directory") {
		t.Fatalf("doctor should report a state root whose journals cannot be created:\n%s", out)
	}
	if code != exitFail {
		t.Fatalf("doctor exit code = %d, want %d (exitFail) for a root that cannot journal", code, exitFail)
	}
	// The check reads the chain, it does not create any of it: nothing may be
	// written through the link.
	if entries, err := os.ReadDir(elsewhere); err != nil || len(entries) != 0 {
		t.Fatalf("the check wrote through the symlink: %v entries, %v", entries, err)
	}
}

// The same refusal reached from above: a root whose ancestor is a symlink is
// one no journal directory can be created under, so the chain is walked rather
// than the root stat-ed alone. This is the shape a state root under the system
// temporary directory has on macOS, where /var is a link to private/var, and a
// root there does not exist yet. Stat-and-probe alone (no chain walk) would
// report that missing root as healthy.
func TestStateRootProblemWalksTheChainAboveTheRoot(t *testing.T) {
	base := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(base, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if problem := stateRootProblem(filepath.Join(link, "state")); !strings.Contains(problem, "is not a real directory") {
		t.Fatalf("a state root under a symlinked ancestor reported %q, want the refusal", problem)
	}
	// Reading the chain creates nothing, so the root a fresh install would
	// make is still missing afterwards.
	if entries, err := os.ReadDir(base); err != nil || len(entries) != 0 {
		t.Fatalf("the check created through the symlink: %v entries, %v", entries, err)
	}
}
