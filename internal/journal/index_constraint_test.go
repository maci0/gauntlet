// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"testing"
)

// run_id is the index's primary key: one row per run, never an empty id.
// writeIndex is the rewrite path every bulk writer (rebuild, prune) lands
// through, so it holds the constraint the append path holds by scanning:
// an empty-id row or a second row for one id is dropped here rather than
// persisted for every later reader to dedupe around.
func TestWriteIndexEnforcesRunIDKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	old := Summary{RunID: "run-a", OK: 1}
	newer := Summary{RunID: "run-a", OK: 2}
	rows := []Summary{old, {RunID: ""}, {RunID: "run-b", OK: 3}, newer}
	if err := writeIndex(rows); err != nil {
		t.Fatalf("writeIndex: %v", err)
	}
	got, err := readAllIndex()
	if err != nil {
		t.Fatalf("readAllIndex: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("index rows = %d (%+v), want run-a kept once (last wins) and run-b", len(got), got)
	}
	for _, s := range got {
		if s.RunID == "" {
			t.Fatalf("an id-less row persisted: %+v", got)
		}
	}
	if got[0].RunID != "run-b" || got[1].RunID != "run-a" || got[1].OK != 2 {
		t.Fatalf("rows = %+v, want run-b then run-a(ok=2, the last row for the id)", got)
	}
}

// The append path holds the same key as the rewrite path: an empty-id
// row is refused, never appended for every later reader to skip.
func TestAppendIndexRejectsEmptyRunID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	if err := appendIndex(Summary{OK: 1}); err == nil {
		t.Fatal("appendIndex with no run id succeeded, want refusal")
	}
	if _, err := os.Stat(indexPath()); !os.IsNotExist(err) {
		t.Fatalf("empty-id append created the index: stat err = %v", err)
	}
}

// A duplicate id left in the file by a torn append must not shorten a
// listing: readIndex stops its tail walk at n decodable rows, and the
// duplicate spends a slot a distinct run behind it should have filled.
// The walk grows until n distinct ids are in hand or the file ends.
func TestRecentWithDuplicateIndexRowFillsPage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	if err := os.MkdirAll(runsDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	line := func(id string) string {
		return `{"run_id":"` + id + `","path":"p","version":"1","start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:00:00Z","loops":0,"reviews":0,"ok":0,"failed":0,"timeouts":0}` + "\n"
	}
	// Oldest first, with run-c written twice (the torn-append twin).
	data := line("run-a") + line("run-b") + line("run-c") + line("run-c")
	if err := os.WriteFile(indexPath(), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	rows, err := Recent(3)
	if err != nil {
		t.Fatalf("Recent: %v", err)
	}
	if len(rows) != 3 || rows[0].RunID != "run-c" || rows[1].RunID != "run-b" || rows[2].RunID != "run-a" {
		t.Fatalf("Recent(3) = %+v, want run-c, run-b, run-a", rows)
	}
}
