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

// The write side holds the same floor the read side clamps to: a Summary
// Close is handed counts a handoff or a caller accumulated below zero, and
// the row on disk must not carry them for every later reader to clean up
// (or, on a rewrite, copy forward). Negative counts persist as zero and a
// negative exit code as unknown, the reading decodeSummary already gives
// a corrupt row.
func TestWriteSideClampsNegativeCounts(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	negCode := -9
	j, err := Open(NewRunID(time.Now()), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Close(Summary{
		Loops: -3, Reviews: -99, OK: -7, Failed: -2, Timeouts: -1,
		Skipped: -1, Conflicts: -1, Interrupted: -1, Other: -1,
		Ins: -4, Del: -5, Tokens: -12345, Thinking: -9, ExitCode: &negCode,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(Home(), "index.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`"loops":-`, `"reviews":-`, `"ok":-`, `"failed":-`,
		`"timeouts":-`, `"tokens":-12345`, `"thinking":-`, `"exit_code":-`} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("persisted row %q carries a negative count:\n%s", bad, raw)
		}
	}
	rows, err := Recent(5)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("Recent = %d rows, want the one closed run", len(rows))
	}
	s := rows[0]
	if s.Loops != 0 || s.Reviews != 0 || s.OK != 0 || s.Failed != 0 ||
		s.Timeouts != 0 || s.Tokens != 0 || s.Thinking != 0 {
		t.Fatalf("read back negative counts: %+v", s)
	}
	if s.ExitCode != nil {
		t.Fatalf("read back exit code %d, want unknown", *s.ExitCode)
	}
}
