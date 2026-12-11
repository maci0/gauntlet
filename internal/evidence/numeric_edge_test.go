// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"math"
	"testing"

	"github.com/maci0/gauntlet/internal/journal"
)

// TestHistoryWeightAtTheHalfBoundary pins the exact-half comparison at the
// edges the doubling form wrapped or misread: Changed at MaxInt doubled
// past int64 and wrapped negative, losing the boost; a negative Changed
// read a negative ratio as half. Ordinary halves keep their verdict.
func TestHistoryWeightAtTheHalfBoundary(t *testing.T) {
	cases := []struct {
		h    journal.ReviewHistory
		want float64
	}{
		{journal.ReviewHistory{Runs: 2, Changed: 1}, historyBoost},
		{journal.ReviewHistory{Runs: 4, Changed: 1}, 1},
		{journal.ReviewHistory{Runs: 3, Changed: math.MaxInt}, historyBoost},
		{journal.ReviewHistory{Runs: 3, Changed: math.MaxInt - 1}, historyBoost},
		{journal.ReviewHistory{Runs: 5, Changed: -3}, 1},
		{journal.ReviewHistory{Runs: 5, Changed: -1}, 1},
		{journal.ReviewHistory{Runs: 3, Changed: 0}, historyPenalty},
		{journal.ReviewHistory{Runs: 0, Changed: 5}, 1},
	}
	for _, c := range cases {
		if got := historyWeight(c.h); got != c.want {
			t.Errorf("historyWeight(%+v) = %v, want %v", c.h, got, c.want)
		}
	}
}

// TestTopReasonsComparesInThousandths pins the reason ordering to the
// integer comparison sortScored uses: exact-equal decimal weights that
// differ in float64 tie and keep rule order, and a NaN weight sorts last
// instead of tying every real weight cmp.Compare puts it against.
func TestTopReasonsComparesInThousandths(t *testing.T) {
	s := scored{reasons: []reason{
		{text: "dirty-three", weight: 2.9999999999999996},
		{text: "clean-three", weight: 3.0},
		{text: "nan-reason", weight: math.NaN()},
	}}
	if got := s.topReasons(3); got != "dirty-three, clean-three, nan-reason" {
		t.Fatalf("topReasons = %q, want dirty/clean tied in rule order, NaN last", got)
	}
	if got := s.topReasons(-1); got != "" {
		t.Fatalf("topReasons(-1) = %q, want empty", got)
	}
}
