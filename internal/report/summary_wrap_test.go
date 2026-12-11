// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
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
}
