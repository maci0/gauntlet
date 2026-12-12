// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"testing"
)

// The summary tally s starts at zero and every addend here is a count a
// handoff seeded, so *total is never negative in writeSummary and
// modes' confirm total. The fold itself, though, states the contract
// the sibling folds state: ignore a negative addend, saturate at
// MaxInt, and read a negative accumulator as zero. The last clause is
// the one this pins: before the fix a hand-seeded negative bucket
// stayed negative under a positive add (addSummarySaturating(-4,3)
// left -1), where runner's and report's folds take the addend.
func TestAddSummarySaturatingNegativeAccumulator(t *testing.T) {
	total := -4
	addSummarySaturating(&total, 3)
	if total != 3 {
		t.Fatalf("addSummarySaturating(-4,3) = %d, want 3", total)
	}
	total = math.MaxInt
	addSummarySaturating(&total, 1)
	if total != math.MaxInt {
		t.Fatalf("addSummarySaturating(MaxInt,1) = %d, want MaxInt", total)
	}
	addSummarySaturating(&total, -1)
	if total != math.MaxInt {
		t.Fatalf("addSummarySaturating(MaxInt,-1) = %d, want unchanged MaxInt", total)
	}
	loops := -5
	if got := addLoopsSaturating(loops, 3); got != 3 {
		t.Fatalf("addLoopsSaturating(-5,3) = %d, want 3", got)
	}
	if got := addLoopsSaturating(loops, -3); got != -5 {
		t.Fatalf("addLoopsSaturating(-5,-3) = %d, want -5 unchanged", got)
	}
}
