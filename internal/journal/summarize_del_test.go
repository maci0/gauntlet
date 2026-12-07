// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"testing"
	"time"
)

func TestSummarizeFileDelOnlyLinesMeasured(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	at := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := NewRunID(at)
	j, err := Open(id, at)
	if err != nil {
		t.Fatal(err)
	}
	// Del-only events: every publisher pairs Ins+Del, but a journal line
	// carrying only Del must still count: LinesMeasured and the counted-key
	// claim key on either field, or Del sums unmeasured and double-counts.
	j.Write(map[string]any{"ev": "review_end", "dir": "/w", "loop": 1,
		"review": "sec-review", "status": "ok", "del": 7})
	j.Write(map[string]any{"ev": "merge", "dir": "/w", "loop": 1,
		"review": "other-review", "branch": "b1", "status": "ok", "del": 5})
	j.Flush()
	j.CloseQuiet()
	s, err := summarizeFile(id, j.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Ins=%d Del=%d LinesMeasured=%v", s.Ins, s.Del, s.LinesMeasured)
	if s.Del != 12 {
		t.Errorf("Del=%d want 12 (both Del-only events)", s.Del)
	}
	if !s.LinesMeasured {
		t.Errorf("LinesMeasured=false want true (Del present)")
	}
}
