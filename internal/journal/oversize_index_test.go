// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"os"
	"strings"
	"testing"
	"time"
)

// One index row past indexLineMax must not brick the walks that maintain
// the index: scanIndex and indexLines skip it whole and keep going, so a
// later Close, Prune, or Inspect still answers for the rows around it.
// The writers refuse such a row instead of laying it down.
func TestOversizedIndexRowSkippedNotFatal(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	base := time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC)
	record(t, "20260825T090000Z-0001", base)
	record(t, "20260825T100000Z-0002", base.Add(time.Hour))

	// Wedge an oversized corrupt row between the two good ones.
	f, err := os.OpenFile(indexPath(), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"run_id":"bogus","args":["` + strings.Repeat("x", indexLineMax+10) + `"]}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// The full scan sees both good rows and no error.
	rows, err := readAllIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("readAllIndex = %d rows, want the 2 good ones", len(rows))
	}
	// A later Close appends past the bogus row without failing.
	record(t, "20260825T110000Z-0003", base.Add(2*time.Hour))
	// Prune's rewrite walks the same file and must survive it too.
	if _, err := Prune(2); err != nil {
		t.Fatal(err)
	}
	rows, err = readAllIndex()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("after prune readAllIndex = %d rows, want 2", len(rows))
	}

	// The writer refuses to lay down its own oversized row.
	if err := appendIndexLocked(Summary{
		RunID: "20260825T120000Z-0004",
		Args:  []string{strings.Repeat("y", indexLineMax+10)},
	}); err == nil {
		t.Fatal("appendIndexLocked laid down an oversized row")
	}
}
