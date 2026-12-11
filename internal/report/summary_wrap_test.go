// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// A Counts merged from handoffs at the ceiling in two buckets wraps
// Counts.Total() (a plain sum) negative; the printed total folds
// saturating, so the largest run reads at the ceiling, not below zero.
// A negative accumulator likewise contributes only its addend.
func TestTotalCountSaturates(t *testing.T) {
	max := int(^uint(0) >> 1)
	if got := totalCount(runner.Counts{OK: max, Fail: max}); got != max {
		t.Errorf("totalCount at ceiling = %d, want %d", got, max)
	}
	if got := totalCount(runner.Counts{OK: 2, Fail: 3}); got != 5 {
		t.Errorf("totalCount(2,3) = %d, want 5", got)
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
