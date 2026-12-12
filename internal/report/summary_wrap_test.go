// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"math"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// A negative accumulator likewise contributes only its addend.
func TestTotalCountSaturates(t *testing.T) {
	max := int(^uint(0) >> 1)
	if got := (runner.Counts{OK: max, Fail: max}).Total(); got != max {
		t.Errorf("Counts.Total at ceiling = %d, want %d", got, max)
	}
	if got := (runner.Counts{OK: 2, Fail: 3}).Total(); got != 5 {
		t.Errorf("Counts.Total(2,3) = %d, want 5", got)
	}
	if got := addSaturating(-4, 3); got != 3 {
		t.Errorf("addSaturating(-4,3) = %d, want 3", got)
	}
	if got := failedCount(runner.Counts{Fail: -4, Timeout: 3}); got != 3 {
		t.Errorf("failedCount(negative,3) = %d, want 3", got)
	}
	if got := addSaturatingDuration(-time.Second, 3*time.Second); got != 3*time.Second {
		t.Errorf("addSaturatingDuration(-1s,3s) = %v, want 3s", got)
	}
	// Overflow saturates: two agentTime values near MaxInt64 must not wrap
	// negative. A plain a+b would return a negative duration, which
	// Summary renders as 0s or a negative elapsed; saturating holds the
	// largest representable duration.
	maxDur := time.Duration(math.MaxInt64)
	if got := addSaturatingDuration(maxDur, time.Second); got != maxDur {
		t.Errorf("addSaturatingDuration(MaxInt64,1s) = %v, want %v (saturated, not wrapped)", got, maxDur)
	}
	if got := addSaturatingDuration(maxDur/2, maxDur/2+time.Second); got != maxDur {
		t.Errorf("addSaturatingDuration(MaxInt64/2, MaxInt64/2+1s) = %v, want %v", got, maxDur)
	}
	if got := addSaturatingDuration(3*time.Second, -time.Second); got != 3*time.Second {
		t.Errorf("addSaturatingDuration(3s,-1s) = %v, want 3s (negative addend ignored)", got)
	}
	if got := addSaturatingDuration(0, 5*time.Second); got != 5*time.Second {
		t.Errorf("addSaturatingDuration(0,5s) = %v, want 5s", got)
	}
	// Exact-max: a == MaxInt64-b must not saturate early (the > guard).
	if got, want := addSaturatingDuration(maxDur-time.Second, time.Second), maxDur; got != want {
		t.Errorf("addSaturatingDuration(MaxInt64-1s,1s) = %v, want %v (exact sum)", got, want)
	}
}
