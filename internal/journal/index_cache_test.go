// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A row appendIndexLocked writes is parked, so a batch of appends after one
// read pays one scan rather than a rescan per row: a second ending for the
// same run takes the cached-known rewrite without re-reading the index.
// Without the parking the comment on cachedIndexKnown promises, every
// repeated ending rescans.
func TestAppendIndexLockedParksWrittenID(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	if err := os.WriteFile(filepath.Join(home, "index.jsonl"), []byte(`{"run_id":"other","path":"/x/other.jsonl","start":"2026-08-25T13:00:00Z","end":"2026-08-25T13:10:00Z"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clearIndexCache()
	now := time.Date(2026, 8, 25, 13, 0, 0, 0, time.UTC)
	row := Summary{RunID: "again", Path: "/x/again.jsonl", Start: now, End: now.Add(10 * time.Minute)}
	if err := appendIndexLocked(row); err != nil {
		t.Fatal(err)
	}
	if !cachedIndexKnown("again") {
		t.Fatal("appendIndexLocked did not park the id it wrote")
	}
	if err := appendIndexLocked(row); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(string(data), `"run_id":"again"`); got != 1 {
		t.Fatalf("second append left %d rows naming again, want 1: %q", got, data)
	}
}
