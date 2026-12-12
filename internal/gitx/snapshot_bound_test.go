// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"fmt"
	"testing"
	"time"
)

// TestSweepStaleDoneBounded pins the per-tree sweep marker bound: many
// trees in one long-lived process must not grow it without limit.
// Past the cap the map drops whole, so only recent markers survive.
func TestSweepStaleDoneBounded(t *testing.T) {
	sweepStaleDoneMu.Lock()
	sweepStaleDone = nil
	sweepStaleDoneMu.Unlock()
	t.Cleanup(func() {
		sweepStaleDoneMu.Lock()
		sweepStaleDone = nil
		sweepStaleDoneMu.Unlock()
	})
	now := time.Now()
	for i := range gitDirMemoMax + 10 {
		sweepStaleSnapshotsOnce(fmt.Sprintf("/tree-%d", i), now.Add(time.Duration(i)*time.Hour))
	}
	sweepStaleDoneMu.Lock()
	n := len(sweepStaleDone)
	sweepStaleDoneMu.Unlock()
	if n > gitDirMemoMax {
		t.Fatalf("sweepStaleDone grew to %d, cap is %d", n, gitDirMemoMax)
	}
}
