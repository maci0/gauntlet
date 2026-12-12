// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"
	"time"
)

// TestHelperTallyUsesInjectedClock pins the DST seam: helper Stats.Start
// must come from the caller's run clock, not wall time, so a frozen-clock
// replay stamps helper launches identically.
func TestHelperTallyUsesInjectedClock(t *testing.T) {
	stamp := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	st, _ := helperTally(0, nil, func() time.Time { return stamp })
	if !st.Start.Equal(stamp) {
		t.Fatalf("helper Stats.Start %v, want injected %v", st.Start, stamp)
	}
	// Nil clock leaves Start unset rather than reading wall time.
	st2, _ := helperTally(0, nil, nil)
	if !st2.Start.IsZero() {
		t.Fatalf("helper Stats.Start %v, want zero for nil clock", st2.Start)
	}
}
