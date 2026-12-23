// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"errors"
	"math"
	"os"
	"strconv"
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

// A seeded loss is the predecessor's: the successor's own stream is healthy,
// so its events must reach the journal, or one refused event before a hot
// reload costs the record of every review after it.
func TestSeededErrorKeepsRecordingEvents(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("seed-then-write-run", now)
	if err != nil {
		t.Fatal(err)
	}
	j.SeedError(errors.New("predecessor lost"), 1)
	j.Write(map[string]any{"ev": "review_end", "ts": now, "dir": "/repo", "review": "fix-review", "status": "ok"})
	if closeErr := j.Close(Summary{Version: "test", Start: now, End: now}); closeErr == nil ||
		!strings.Contains(closeErr.Error(), "1 further events were not recorded") {
		t.Fatalf("Close = %v, want only the predecessor's loss counted", closeErr)
	}
	s, err := summarizeFile("seed-then-write-run", j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 1 {
		t.Fatalf("the journal holds %d reviews, want the one written after the seed", s.Reviews)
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

// A handoff near math.MaxInt plus a further seed must saturate, not wrap
// negative: Close reads a non-positive dropped as no loss, so the wrapped
// total would report a complete journal beside the events it lost. The
// Write increments after the seed saturate the same way.
func TestSeedErrorSaturatesDroppedCount(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("seed-saturate-run", now)
	if err != nil {
		t.Fatal(err)
	}
	j.SeedError(errors.New("predecessor lost"), math.MaxInt-1)
	j.SeedError(errors.New("more lost"), 5)
	j.Write(map[string]string{"ev": "log"})
	if closeErr := j.Close(Summary{Version: "test", Start: now, End: now}); closeErr == nil ||
		!strings.Contains(closeErr.Error(), "further events were not recorded") {
		t.Fatalf("saturated dropped count vanished from Close, got %v", closeErr)
	}
	// Saturation, not merely non-vanishing: MaxInt-1 + 5 + one Write holds
	// at MaxInt. A wrapping fold lands negative and Close drops the count
	// (caught above); a smaller clamp would print a smaller total and
	// still pass the substring check.
	j.mu.Lock()
	dropped := j.dropped
	j.mu.Unlock()
	if dropped != math.MaxInt {
		t.Fatalf("saturated dropped count = %d, want %d", dropped, math.MaxInt)
	}
}

// A Write racing CloseQuiet must not vanish silently: the first
// post-close event is counted dropped and named, and a Flush after
// close neither reopens the error nor appends to the closed file.
// A generation counter planted at MaxUint64 must saturate, not wrap to 0:
// 0 is the value a missing index.gen reads as, so wrapping would collide
// with a cache seeded before any rewrite and let a stale id survive it.
func TestIndexGenerationSaturatesAtMaxUint64(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	if err := os.WriteFile(indexGenPath(), []byte(strconv.FormatUint(math.MaxUint64, 10)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeIndex([]Summary{{RunID: "gen-max-run"}}); err != nil {
		t.Fatal(err)
	}
	got, err := indexGeneration()
	if err != nil {
		t.Fatal(err)
	}
	if got != math.MaxUint64 {
		t.Fatalf("generation after rewrite at ceiling = %d, want %d (wrapped to missing)", got, uint64(math.MaxUint64))
	}
}

func TestWriteAfterCloseQuietIsCountedAndNamed(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("write-after-close-run", now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "run_start"})
	if err := j.CloseQuiet(); err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]string{"ev": "review_end"})
	j.Flush()
	lost := j.CloseQuiet()
	if lost == nil {
		t.Fatal("a write after close reported no error")
	}
	if !strings.Contains(lost.Error(), "1 further events were not recorded") {
		t.Fatalf("post-close write should be counted dropped, got %v", lost)
	}
}
