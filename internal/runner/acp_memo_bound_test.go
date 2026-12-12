// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"testing"
)

// TestRunProbeMemoIsBounded pins the answer-memo cap: past acpProbeMemoMax
// distinct keys the memo is dropped whole rather than growing for the life
// of the process, and a dropped key re-probes on its next ask.
func TestRunProbeMemoIsBounded(t *testing.T) {
	store := map[acpProbeKey]bool{}
	runs := 0
	fn := func() (bool, bool) { runs++; return true, true }
	for i := range acpProbeMemoMax + 2 {
		key := acpProbeKey{binary: fmt.Sprintf("memo-bound-%d", i)}
		if !runProbe(store, key, fn) {
			t.Fatalf("probe %d = false, want true", i)
		}
		if len(store) > acpProbeMemoMax {
			t.Fatalf("memo holds %d entries after %d probes, over the cap of %d",
				len(store), i+1, acpProbeMemoMax)
		}
	}
	if runs != acpProbeMemoMax+2 {
		t.Fatalf("probe ran %d times, want one per distinct key", runs)
	}
	// What the drop threw away is rebuilt on the next ask, not lost.
	first := acpProbeKey{binary: "memo-bound-0"}
	if !runProbe(store, first, fn) {
		t.Fatal("dropped key re-probe = false, want true")
	}
	if runs != acpProbeMemoMax+3 {
		t.Fatalf("dropped key was not re-probed: ran %d times, want %d", runs, acpProbeMemoMax+3)
	}
}
