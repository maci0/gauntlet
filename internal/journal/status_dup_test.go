// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"testing"
	"time"
)

// A second row for a run whose journal is still present is one run held
// twice, not a second row: Recent dedupes by run id and can show only one
// of them, so Rows counts distinct runs and a restore compare against the
// journals count stays meaningful. The duplicate line itself stays on
// disk; Inspect only stops counting it twice.
func TestInspectCountsDuplicateRowForPresentJournalOnce(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)

	f, err := os.OpenFile(indexPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"run_id":"20260825T090000Z-0001","start":"2026-08-25T09:00:00Z","end":"2026-08-25T09:01:00Z","timeouts":0,"tokens":999}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Inspect()
	if err != nil {
		t.Fatal(err)
	}
	if st.Journals != 1 || st.Rows != 1 || st.Disagreed != 0 {
		t.Fatalf("Inspect reports %+v, want the duplicated run held once and in agreement", st)
	}
}
