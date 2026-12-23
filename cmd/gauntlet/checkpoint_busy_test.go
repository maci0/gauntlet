// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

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

// A run in one directory of a checkout keeps every other run out of the
// checkout: neither a new run nor a resume starts in another directory of it.
// The run it turns away shows up nowhere in git's status.
func TestOneRunPerCheckout(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	stubClaude(t)
	repo, _ := gitRepo(t, "package main\n\nfunc main() {}\n")
	a, b := filepath.Join(repo, "a"), filepath.Join(repo, "b")
	for _, dir := range []string{a, b} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const id = "20261001T015123Z-1a2b"
	if err := saveCheckpoint(checkpoint{
		Handoff: handoff{RunID: id, Dirs: map[string]dirHandoff{handoffKey(b): {}, handoffKey(a): {}}},
		Cwd:     b, Updated: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	args := []string{"--dir", b, "--agents", "claude", "--reviews", "sec-review", "--once", "--no-sandbox", "--hot-reload=false"}

	lock, err := runner.Acquire(runner.LockPath(a))
	if err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runUnattended(t, args); code != exitLocked {
		t.Errorf("a run in %s exited %d while one held %s, want %d:\n%s", b, code, a, exitLocked, stderr)
	}
	if code, _, stderr := runBoth(t, []string{"resume", id}); code != exitLocked {
		t.Errorf("a resume in %s exited %d while a run held %s, want %d:\n%s", b, code, a, exitLocked, stderr)
	}
	lock.Release()

	if code, _, stderr := runUnattended(t, args); code != exitOK {
		t.Fatalf("exit %d with the checkout free:\n%s", code, stderr)
	}
	if status := mustGit(t, repo, "status", "--porcelain"); status != "" {
		t.Errorf("the run left %q in git status", status)
	}
	// An older release began runs in two directories of one checkout. Such a
	// run is not busy with itself.
	if dir, _, err := probeBusy([]string{a, b}, true); dir != "" || err != nil {
		t.Errorf("probeBusy = %q, %v for a run in two directories of a free checkout", dir, err)
	}
}
