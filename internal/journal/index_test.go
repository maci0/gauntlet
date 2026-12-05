// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A restore is verified by listing the extracted tree, and the listing rebuilds
// the derived index. A tree restored under a path whose ancestor is a link --
// /var on macOS, the system temporary directory, a home directory that is
// itself a link -- still holds every journal, so the rebuild has to be allowed
// there: refusing it made the listing exit nonzero with a disagreement it could
// not repair, which reads as an archive that lost runs when the archive is
// whole. The directories the journals live in are not created here, which is
// what a restore gives: they came out of the archive.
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

	// A journal directory is still refused there: the link above the root is
	// allowed for the derived index alone, and runs/ stays uncreatable, so a
	// run on such a machine keeps failing loudly in doctor rather than
	// recording through a path nobody chose.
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
