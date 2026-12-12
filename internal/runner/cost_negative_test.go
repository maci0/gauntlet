// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"math"
	"testing"
)

// A negative cost accumulator is no spend: folding a positive charge
// into it takes the charge, as the count folds (addSaturating,
// addBounded) read a negative accumulator. Before the fix addCost
// computed math.MaxInt64-a for a negative a, which overflowed to a
// negative bound and handed back MaxInt64 — a hand-seeded negative
// ledger read as the largest possible spend, tripping every budget.
func TestAddCostNegativeAccumulatorReadsAsZero(t *testing.T) {
	if got := addCost(-5, 3); got != 3 {
		t.Fatalf("addCost(-5,3) = %d, want 3", got)
	}
	if got := addCost(math.MinInt64, 1); got != 1 {
		t.Fatalf("addCost(MinInt64,1) = %d, want 1", got)
	}
	if got := addCost(-5, -3); got != -5 {
		t.Fatalf("addCost(-5,-3) = %d, want -5 unchanged (negative addend is no spend)", got)
	}
	if got := addCost(5, -3); got != 5 {
		t.Fatalf("addCost(5,-3) = %d, want 5 unchanged", got)
	}
	if got := addCost(math.MaxInt64-5, 10); got != math.MaxInt64 {
		t.Fatalf("addCost(MaxInt64-5,10) = %d, want saturated MaxInt64", got)
	}
}
