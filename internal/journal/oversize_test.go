// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// One journal event past journalLineMax must not make the whole run
// unreadable: every reader scans with that bound (bufio.Scanner refuses a
// longer token outright), so writing the line would hide the run from the
// listing and break its rebuild. The writer turns the oversized event away
// alone, counts it, and still records the events after it; a journal that
// already carries such a line (written before the bound, or by hand) still
// rebuilds and replays, skipping only that line.
func TestOversizedJournalLineSkippedNotFatal(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	j, err := Open(NewRunID(now), now)
	if err != nil {
		t.Fatal(err)
	}
	three := 3
	j.Write(map[string]any{"ev": "run_start", "ts": now, "version": "test"})
	j.Write(map[string]any{"ev": "log", "ts": now, "text": strings.Repeat("x", journalLineMax+10)})
	j.Write(map[string]any{"ev": "review_end", "ts": now.Add(time.Minute), "dir": "/repo", "review": "fix-review", "status": "ok", "ins": &three})
	j.Flush()
	raw, err := os.ReadFile(j.path)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.SplitSeq(string(raw), "\n") {
		if len(line) > journalLineMax {
			t.Fatalf("journal carries a %d-byte line past the %d bound", len(line), journalLineMax)
		}
	}
	rows, err := Recent(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Reviews != 1 || rows[0].OK != 1 || rows[0].Ins != 3 {
		t.Fatalf("rebuilt %+v; want the one review_end counted", rows)
	}
	s, err := summarizeFile(rows[0].RunID, j.path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Reviews != 1 || s.Ins != 3 {
		t.Fatalf("summarizeFile = %+v, want the review counted", s)
	}
	seen := 0
	if err := eventsFile(j.path, nil, func(line []byte) { seen++ }); err != nil {
		t.Fatal(err)
	}
	if seen != 2 {
		t.Fatalf("eventsFile visited %d lines, want the 2 within-bound lines", seen)
	}
	if cerr := j.Close(Summary{}); cerr == nil || !strings.Contains(cerr.Error(), ErrLineTooLong.Error()) {
		t.Fatalf("Close = %v, want the oversized refusal named", cerr)
	}
}

// An oversized event is refused on its own, but a stream that then refuses a
// write is broken: later events must be turned away and counted rather than
// buffered without bound, and Close must name the write failure beside the
// refusal that preceded it.
func TestStreamFailureAfterAnOversizedEvent(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("oversized-then-full", now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "log", "text": strings.Repeat("x", journalLineMax+10)})
	full := errors.New("no space left on device")
	j.w.f = func([]byte) (int, error) { return 0, full }
	event := map[string]any{"ev": "log", "text": strings.Repeat("x", journalBufferBytes)}
	for range 4 {
		j.Write(event)
	}
	if held := len(j.w.buf); held >= 2*journalBufferBytes {
		t.Fatalf("a broken stream still buffers events: %d bytes held", held)
	}
	err = j.Close(Summary{Version: "test", Start: now, End: now})
	if !errors.Is(err, full) || !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("Close = %v, want both the refused event and the failed write", err)
	}
	// The oversized event, the one whose write failed, and the three after it.
	if !strings.Contains(err.Error(), "5 events were not recorded") {
		t.Fatalf("Close = %v, want every lost event counted", err)
	}
}

// A disk that fills loses the events a flush was writing too: one that landed
// in part, and those behind it.
func TestCloseCountsTheEventsAFailedFlushHeld(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Now()
	j, err := Open("full-at-flush", now)
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		j.Write(map[string]string{"ev": "log"})
	}
	j.w.f = func(p []byte) (int, error) {
		return min(len(p), len(`{"ev":"log"}`)+5), errors.New("no space left on device")
	}
	j.Flush()
	j.w.f = func([]byte) (int, error) { return 0, errors.New("no space left on device") }
	j.Write(map[string]string{"ev": "log"})
	if err := j.Close(Summary{Version: "test", Start: now, End: now}); err == nil ||
		!strings.Contains(err.Error(), "3 events were not recorded") {
		t.Fatalf("Close = %v, want 3 of the 4 events counted as lost", err)
	}
}
