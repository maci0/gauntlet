// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"testing"
)

// A generation counter that cannot be read or bumped aborts the rewrite
// before the index is touched, and says so. Swallowing the failure (as a
// best-effort bump after the rename did) landed new rows beside an old
// counter every peer still trusted, so the next appends routed on parked
// ids the rewrite had already invalidated: a dropped run re-appended
// beside its twin, two index rows for one run id.
func TestIndexRewriteAbortsWhenGenerationCannotBeBumped(t *testing.T) {
	home := t.TempDir()
	t.Setenv("GAUNTLET_HOME", home)
	old := `{"run_id":"old-run","path":"p","version":"1","start":"2026-01-01T00:00:00Z","end":"2026-01-01T00:00:00Z","loops":0,"reviews":0,"ok":0,"failed":0,"timeouts":0}` + "\n"
	if err := os.WriteFile(indexPath(), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory where the counter belongs: reading it fails, and the
	// rename that would replace it fails too.
	if err := os.Mkdir(indexGenPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeIndex([]Summary{{RunID: "new-run"}}); err == nil {
		t.Fatal("a rewrite whose generation bump failed reported success")
	}
	data, err := os.ReadFile(indexPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != old {
		t.Fatalf("index after aborted rewrite = %q, want the untouched old row", data)
	}
}
