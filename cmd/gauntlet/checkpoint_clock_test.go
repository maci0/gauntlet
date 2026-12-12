// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// A crash checkpoint is what `gauntlet resume` picks the run back up
// from. Its stamp answers "is this process still alive"; its handoff
// elapsed feeds the successor's startedAt and --runtime. Both once came
// from the process monotonic clock, not the run clock, so two runs of
// one seed under one frozen run clock wrote identical journals and
// different checkpoints: no replay could reproduce the checkpoint.
//
// The assertion is the pairing the clock promises everywhere else: the stamp
// and the elapsed come from the same reading, and both are that reading. A
// checkpoint stamped from the wall clock while its elapsed comes from the run
// clock fails the second check; one stamped from neither fails both.
func TestCheckpointStampsFromTheRunClock(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())

	const runID = "20261001T015123Z-1a2b"
	origin := time.Date(2026, 10, 1, 1, 51, 23, 0, time.UTC)
	// An hour into the run, so the elapsed is a figure a reader can check by
	// hand and a zero would not pass for a clock that was never asked.
	at := origin.Add(time.Hour)
	runs := []*dirRun{{dir: t.TempDir()}}

	bus := runner.NewBus()
	progress := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		writeCheckpoints(progress, nil, nil, nil, runs, runID, origin, origin, 4242, 0,
			[]string{"--once"}, bus, func() time.Time { return at })
	}()

	progress <- struct{}{}
	close(progress)
	<-done

	cp, err := readCheckpoint(mustCheckpointPath(t, runID))
	if err != nil {
		t.Fatalf("read the checkpoint the writer left: %v", err)
	}
	if !cp.Updated.Equal(at) {
		t.Errorf("checkpoint stamped %s, want the run clock's %s", cp.Updated, at)
	}
	if got := cp.Handoff.Elapsed; got != time.Hour {
		t.Errorf("handoff elapsed %s, want %s measured from the same reading", got, time.Hour)
	}
	// The pairing: elapsed is the stamp's distance from the origin, not a
	// second measurement of its own. A writer that stamped correctly and
	// measured independently passes the two checks above and fails this one.
	if got := at.Sub(origin); got != cp.Handoff.Elapsed {
		t.Errorf("elapsed %s does not match the stamp's %s since the origin",
			cp.Handoff.Elapsed, got)
	}
}

// A checkpoint saved before the journal consumer flushed the result it
// cites would be durable while that result was not: saveCheckpoint syncs,
// the journal buffer does not until Flush. A power cut in that window
// loses the review_end the checkpoint already retired, and resume skips
// the review. The writer must therefore wait for the consumer's drain
// signal before saving. The consumer is staged here: progress arrives,
// the signal is withheld, and the checkpoint must not appear until the
// signal lands.
func TestCheckpointWaitsForTheJournalDrain(t *testing.T) {
	synctest.Test(t, testCheckpointWaitsForTheJournalDrain)
}

func testCheckpointWaitsForTheJournalDrain(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())

	const runID = "20261001T015123Z-9c9d"
	origin := time.Date(2026, 10, 1, 1, 51, 23, 0, time.UTC)
	runs := []*dirRun{{dir: t.TempDir()}}

	bus := runner.NewBus()
	// progress is unbuffered, so the send below completes only once the
	// writer has taken the tick and is parked on the drain wait. A
	// buffered channel would let the send return while the send itself
	// is the only thing the drain check ever observed: a writer still
	// in flight, or never started, would pass the withheld window and
	// only the second wait would tell them apart.
	progress := make(chan struct{})
	journalDrained := make(chan struct{}, 1)
	journalDone := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		writeCheckpoints(progress, journalDrained, journalDone, nil, runs, runID, origin, origin, 4242, 0,
			[]string{"--once"}, bus, func() time.Time { return origin })
	}()

	progress <- struct{}{}
	cpPath, err := checkpointPath(runID)
	if err != nil {
		t.Fatal(err)
	}
	// With the drain withheld the checkpoint must not land. synctest.Wait
	// returns once the writer is durably parked on the drain wait, so the
	// withheld window is proven by the writer's own block, not by how long
	// the wall clock ran: a scheduling delay past a fixed window read as
	// "still withheld" even if the writer had never been scheduled, and
	// the drain then passed on a writer that had not waited at all.
	synctest.Wait()
	if _, serr := os.Stat(cpPath); serr == nil {
		t.Fatal("checkpoint written before the journal drain signal")
	}
	journalDrained <- struct{}{}
	// The writer now runs to the save and parks on the next progress tick;
	// Wait returns only once it is blocked there, which is after the save.
	synctest.Wait()
	if _, serr := os.Stat(cpPath); serr != nil {
		t.Fatalf("checkpoint never written after the journal drain signal: %v", serr)
	}
	close(progress)
	close(journalDone)
	<-done
}

// mustCheckpointPath resolves a run's checkpoint file, failing the test when
// the writer never produced one.
func mustCheckpointPath(t *testing.T, runID string) string {
	t.Helper()
	path, err := checkpointPath(runID)
	if err != nil {
		t.Fatalf("checkpoint path for %s: %v", runID, err)
	}
	return path
}

// A planted negative Reloads is not a count: its successor is the first
// reload, not a still-negative generation laneTag drops to generation 0,
// indistinguishable from a fresh run. Pins nextReloads on the resume
// path's saturating guard (checkpoint_busy_test covers positive saturation).
func TestNextReloadsTreatsNegativeAsNoPriorReload(t *testing.T) {
	if got := nextReloads(-5); got != 1 {
		t.Fatalf("nextReloads(-5) = %d, want 1", got)
	}
	if got := nextReloads(math.MinInt); got != 1 {
		t.Fatalf("nextReloads(MinInt) = %d, want 1", got)
	}
}

// The plain integer flags read decimal, like --seed and --timeout:
// the flag package's base-0 parser made --jobs 010 run 8 lanes and
// --limit 0x10 list 16, and refused --limit 08 as a parse error. A
// leading-zero count must mean what it says, and a base-0 spelling with
// no decimal reading (hex, underscore) must be refused rather than
// taken at its octal or hex value.
func TestIntFlagsReadDecimal(t *testing.T) {
	for _, c := range []struct {
		args string
		want int
		get  func(*options) int
	}{
		{"--jobs=010", 10, func(o *options) int { return o.jobs }},
		{"--jobs=08", 8, func(o *options) int { return o.jobs }},
		{"--retries=010", 5, func(o *options) int { return o.retries }},
		{"--token-budget=010", 10, func(o *options) int { return o.tokenBudget }},
		{"--max-loops=010", 10, func(o *options) int { return o.maxLoops }},
		{"-n=010", 10, func(o *options) int { return o.maxLoops }},
		{"--max-reviews=010", 10, func(o *options) int { return o.maxReviews }},
		{"--keep-runs=010", 10, func(o *options) int { return o.keepRuns }},
		{"runs --limit=010", 10, func(o *options) int { return o.runsLimit }},
		{"runs --offset=010", 10, func(o *options) int { return o.runsOffset }},
	} {
		o, err := parseFlags(strings.Fields(c.args))
		if err != nil {
			t.Errorf("%s: %v", c.args, err)
			continue
		}
		if got := c.get(o); got != c.want {
			t.Errorf("%s = %d, want decimal %d", c.args, got, c.want)
		}
	}
	for _, args := range []string{"--jobs=0x10", "--jobs=1_0", "--limit=0x10", "--limit=99999999999999999999999"} {
		if _, err := parseFlags([]string{args}); err == nil {
			t.Errorf("%s accepted, want a parse error", args)
		}
	}
}
