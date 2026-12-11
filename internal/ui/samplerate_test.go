// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"testing"
	"time"
)

// A non-finite or negative tokenRate seed must reseed on the next positive
// delta, not blend forward forever: the weights are both nonzero, so NaN and
// +Inf would otherwise poison the lane rate and the aggregate for the run.
func TestSampleRateReseedsPoisonedRate(t *testing.T) {
	base := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	for _, seed := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5} {
		l := &laneState{tokenRate: seed, lastTokens: 0, lastAt: base}
		l.sampleRate(1000, base.Add(time.Second))
		if l.tokenRate != 1000 {
			t.Errorf("seed %v: tokenRate = %v, want reseeded 1000", seed, l.tokenRate)
		}
		l.sampleRate(2000, base.Add(2*time.Second))
		if l.tokenRate != 1000 {
			t.Errorf("seed %v step 2: tokenRate = %v, want 1000", seed, l.tokenRate)
		}
	}
}
