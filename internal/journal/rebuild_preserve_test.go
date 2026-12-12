// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"slices"
	"testing"
	"time"
)

// A rebuild folds every readable journal into a fresh row, but Args,
// ExitCode, and Elapsed exist only on the index row Close wrote: the
// events never carry them. Rebuilding must carry those fields forward
// from the held row, or a recovered listing loses the run's argv, its
// exit code, and its measured length even though the journal reads fine.
func TestRebuildPreservesCloseOnlyFields(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	now := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	id := runIDFor(now, 1)
	j, err := Open(id, now)
	if err != nil {
		t.Fatal(err)
	}
	j.Write(map[string]any{"ev": "run_start", "ts": now, "version": "test"})
	code := 3
	if err := j.Close(Summary{
		Version: "test", Start: now, End: now.Add(time.Minute),
		Args: []string{"--once"}, ExitCode: &code, Elapsed: 42.5,
		Reviews: 1, OK: 1,
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := rebuildIndex(); err != nil {
		t.Fatalf("rebuildIndex: %v", err)
	}
	rows, err := readAllIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rebuild left %d rows, want 1: %+v", len(rows), rows)
	}
	s := rows[0]
	if !slices.Equal(s.Args, []string{"--once"}) {
		t.Errorf("rebuilt row lost its args: %+v", s)
	}
	if s.ExitCode == nil || *s.ExitCode != 3 {
		t.Errorf("rebuilt row lost its exit code: %+v", s)
	}
	if s.Elapsed != 42.5 {
		t.Errorf("rebuilt row lost its elapsed: %+v", s)
	}
}
