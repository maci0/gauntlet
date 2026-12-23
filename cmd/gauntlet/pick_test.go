// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/term"
)

// The launcher draws on the alt screen and reads keys from stdin, so a pick
// without a terminal on both streams is refused before any tree is touched.
// This is the same gate --tui applies and TestTUINeedsBothTerminals pins
// there: a dashboard launched anyway quits on its first tick with nothing
// said, and the refusal is the only thing standing between the two.
func TestPickNeedsBothTerminals(t *testing.T) {
	// The test binary's stdout is a pipe under `go test`, so the gate trips
	// whether or not the developer's own terminal is attached.
	if term.IsTerminal(int(os.Stdout.Fd())) && stdinIsTerminal() {
		t.Skip("both streams are terminals here, so the refusal cannot be reached")
	}
	got := captureStderr(t, func() int { return run([]string{"pick"}) })
	if !strings.Contains(got, "pick needs a terminal on stdin and stdout") {
		t.Fatalf("the refusal should name both streams, got %q", got)
	}
}

// The launcher composes one run for one tree. A --dirs naming several is a
// usage error, because cmdPick refuses it rather than narrowing the list to
// the first tree, which would run a different set of trees than the ones
// named. The message names the count.
func TestPickRefusesSeveralDirectories(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()
	code := 0
	got := captureStderr(t, func() int {
		code = run([]string{"pick", "--dirs", first + "," + second})
		return code
	})
	if code != exitUsage {
		t.Fatalf("pick with two directories = exit %d, want %d (%s)", code, exitUsage, got)
	}
	if !strings.Contains(got, "pick reviews one directory") {
		t.Fatalf("the refusal should say what pick composes, got %q", got)
	}
}

// --log and --no-color work on every command, and for pick the output is the
// composed run's: a log that held only the launched command line, beside a
// colored run, is what leaving them behind gave.
func TestPickHandsItsLogAndColorToTheRun(t *testing.T) {
	log := filepath.Join(t.TempDir(), "run.log")
	picked, err := parseFlags([]string{"pick", "-C", ".", "--log", log, "--no-color"})
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{"-C", ".", "--once"}, everyCommandFlags(picked)...)
	composed, err := parseFlags(argv)
	if err != nil {
		t.Fatalf("%q: %v", argv, err)
	}
	if composed.logFile != picked.logFile || !composed.noColor {
		t.Errorf("%q logs to %q with noColor %v, want %q and true", argv, composed.logFile, composed.noColor, picked.logFile)
	}

	if picked, err = parseFlags([]string{"pick", "-C", "."}); err != nil {
		t.Fatal(err)
	}
	if got := everyCommandFlags(picked); len(got) != 0 {
		t.Errorf("a plain pick adds %q", got)
	}
}

func TestTreeStateUntrackedDoesNotCountAsDirty(t *testing.T) {
	dir, _ := gitRepo(t, "package main\n")

	ctx := context.Background()
	if branch, _, dirty, err := treeState(ctx, dir); err != nil {
		t.Fatalf("treeState on a clean repo: %v", err)
	} else if dirty {
		t.Fatal("a clean tree must not look dirty to the launcher")
	} else if branch != "main" {
		t.Fatalf("branch = %q, want %q", branch, "main")
	}

	if err := os.WriteFile(filepath.Join(dir, "scratch.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, dirty, err := treeState(ctx, dir); err != nil {
		t.Fatalf("treeState with an untracked file: %v", err)
	} else if dirty {
		t.Fatal("an untracked file must not block --jobs in the launcher")
	}

	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, dirty, err := treeState(ctx, dir); err != nil {
		t.Fatalf("treeState with an uncommitted edit: %v", err)
	} else if !dirty {
		t.Fatal("an uncommitted tracked edit must still block --jobs in the launcher")
	}
}

func TestTreeStateTargetsAndNonRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git is required: a skipped gate reads as a passed launcher state check")
	}
	ctx := context.Background()

	// Non-git directory returns empty branch and no dirty flag: there is no
	// git state to read, which is a state rather than a failure.
	nonGit := t.TempDir()
	if b, targets, dirty, err := treeState(ctx, nonGit); err != nil {
		t.Fatalf("treeState on non-git dir returned an error: %v", err)
	} else if b != "" || len(targets) != 0 || dirty {
		t.Fatalf("treeState on non-git dir: got (%q, %v, %v), want (\"\", nil, false)", b, targets, dirty)
	}

	dir, run := gitRepo(t, "package main\n")
	run("branch", "feature-1")
	run("branch", "feature-2")

	branch, targets, dirty, err := treeState(ctx, dir)
	if err != nil {
		t.Fatalf("treeState on a clean repo: %v", err)
	}
	if branch != "main" || dirty {
		t.Fatalf("treeState on clean repo: got (%q, %v, %v), want branch main, dirty false", branch, targets, dirty)
	}
	slices.Sort(targets)
	wantTargets := []string{"feature-1", "feature-2"}
	if !slices.Equal(targets, wantTargets) {
		t.Fatalf("targets = %v, want %v", targets, wantTargets)
	}
}
