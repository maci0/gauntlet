// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// A reload execs its predecessor away before any Close can report a
// journal failure, so the quiet close hands the error to the successor,
// which seeds its own journal with it: the successor's Close names the
// whole run's loss instead of reading as complete.
func TestSeededErrorSurvivesAcrossReload(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	pred, err := Open("reload-loss-run", now)
	if err != nil {
		t.Fatal(err)
	}
	if err := pred.f.Close(); err != nil {
		t.Fatal(err)
	}
	for range 4096 {
		pred.Write(map[string]string{"ev": "log", "text": "a line long enough to fill the buffer"})
	}
	pred.Flush()
	lost := pred.CloseQuiet()
	if lost == nil {
		t.Fatal("a quiet close after write failures reported no error to hand over")
	}
	if !strings.Contains(lost.Error(), "further events were not recorded") {
		t.Fatalf("the handed-over error should carry the dropped count, got %v", lost)
	}

	succ, err := Open("reload-loss-run", now)
	if err != nil {
		t.Fatal(err)
	}
	succ.SeedError(lost, 0)
	if closeErr := succ.Close(Summary{Version: "test", Start: now, End: now}); closeErr == nil ||
		!strings.Contains(closeErr.Error(), lost.Error()) {
		t.Fatalf("the successor's Close should report the predecessor's loss, got %v", closeErr)
	}
}

// A seeded loss is a floor, not an overwrite: a second seeded failure
// does not replace the first recorded cause, as Write and Flush keep it.
func TestSeedErrorKeepsFirstFailure(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("seed-first-run", now)
	if err != nil {
		t.Fatal(err)
	}
	j.SeedError(errors.New("predecessor lost"), 0)
	j.SeedError(errors.New("second loss"), 5)
	if closeErr := j.Close(Summary{Version: "test", Start: now, End: now}); closeErr == nil ||
		!strings.Contains(closeErr.Error(), "predecessor lost") || strings.Contains(closeErr.Error(), "second loss") {
		t.Fatalf("the first failure should win, got %v", closeErr)
	}
}

// A negative dropped count is no count: the handoff is a file, and adding
// one would hide dropped events behind a smaller total.
func TestSeedErrorRefusesANegativeDroppedCount(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("seed-negative-run", now)
	if err != nil {
		t.Fatal(err)
	}
	j.SeedError(errors.New("predecessor lost"), 3)
	j.SeedError(errors.New("second loss"), -10)
	if closeErr := j.Close(Summary{Version: "test", Start: now, End: now}); closeErr == nil ||
		!strings.Contains(closeErr.Error(), "3 further events were not recorded") {
		t.Fatalf("the negative seed hid dropped events, got %v", closeErr)
	}
}
