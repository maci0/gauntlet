// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import "testing"
import "time"

// A review_end can reach the journal twice naming one execution: written
// twice by one process, or replayed by a hot-reload successor under its own
// run_start with loop numbering restarted. History must count one run, the
// way summarizeFile does, while a review scheduled twice inside one process
// (later stamp, same process) still counts twice.
func TestHistoryCountsAReplayedReviewEndOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	at := func(min int) time.Time { return time.Date(2026, 1, 2, 0, min, 0, 0, time.UTC) }
	id := NewRunID(at(0))
	j, err := Open(id, at(0))
	if err != nil {
		t.Fatal(err)
	}
	events := []map[string]any{
		{"ev": "run_start", "ts": at(0), "dir": "/w/replay"},
		{"ev": "review_end", "ts": at(1), "dir": "/w/replay", "review": "sec-review", "status": "ok"},
		{"ev": "review_end", "ts": at(1), "dir": "/w/replay", "review": "sec-review", "status": "ok"},
		{"ev": "run_start", "ts": at(2), "dir": "/w/replay"},
		{"ev": "review_end", "ts": at(3), "dir": "/w/replay", "review": "sec-review", "status": "ok"},
		{"ev": "review_end", "ts": at(4), "dir": "/w/replay", "review": "perf-review", "status": "ok"},
		{"ev": "review_end", "ts": at(5), "dir": "/w/replay", "review": "perf-review", "status": "ok"},
	}
	for _, e := range events {
		j.Write(e)
	}
	if err := j.Close(Summary{Dirs: []string{"/w/replay"}}); err != nil {
		t.Fatal(err)
	}
	got, err := History("/w/replay")
	if err != nil {
		t.Fatal(err)
	}
	if h := got["sec-review"]; h.Runs != 1 {
		t.Fatalf("sec-review in /w/replay = %+v, want Runs:1 (one ending replayed twice)", h)
	}
	if h := got["perf-review"]; h.Runs != 2 {
		t.Fatalf("perf-review in /w/replay = %+v, want Runs:2 (scheduled twice)", h)
	}
}
