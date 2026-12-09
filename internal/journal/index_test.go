// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A restored tree verified by listing rebuilds its derived index
// (rebuildIndex via Recent; see homeForWrite in index.go). A tree under a
// linked ancestor (/var on macOS, a home directory that is itself a link)
// still holds every journal, so the rebuild is allowed there; refusing it
// made the listing report a disagreement it could not repair. The journal
// directories here are planted by this test, as a restore extracts them.
func TestRestoredTreeBehindALinkedAncestorRebuildsItsIndex(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	state := filepath.Join(link, "state")
	base := time.Date(2026, 8, 25, 13, 15, 0, 0, time.UTC)
	id := runIDFor(base, 0x1f4)
	shard := filepath.Join(state, "runs", shardFromRunID(id))
	if err := os.MkdirAll(shard, 0o700); err != nil {
		t.Fatal(err)
	}
	lines := `{"ev":"run_start","ts":"2026-08-25T13:15:00Z","dir":"/repo","version":"test","agents":["claude"]}
{"ev":"review_end","ts":"2026-08-25T13:16:00Z","dir":"/repo","review":"sec-review","status":"ok","loop":1}
`
	if err := os.WriteFile(filepath.Join(shard, id+".jsonl"), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAUNTLET_HOME", state)

	// Open is still refused there: homeForWrite allows the linked ancestor
	// for the derived index alone, while journal creation goes through
	// MkdirAllPrivateDurable, which rejects the linked chain.
	if _, err := Open(runIDFor(base.Add(time.Hour), 0x1f5), base.Add(time.Hour)); err == nil {
		t.Fatal("a journal directory was created under a linked ancestor")
	}

	rows, err := Recent(10)
	if err != nil {
		t.Fatalf("listing a restored tree behind a linked ancestor: %v", err)
	}
	if len(rows) != 1 || rows[0].RunID != id {
		t.Fatalf("listing = %+v, want the run the archive held", rows)
	}
	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 1 || st.Rows != 1 || st.Disagreed != 0 {
		t.Fatalf("restored tree reports %+v, want the rebuilt index to agree with the journal", st)
	}
}
