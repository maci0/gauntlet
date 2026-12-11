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

// A poisoned seed must not stand between reports: the lane row and the
// aggregate read tokenRate directly, so NaN suppresses every lane's live
// rate and +Inf renders "n/a tok/s live" beside lanes that measured fine.
// Any report — baseline move, inside-window tick, or flat delta — clears it
// to no measurement (0) until a growing delta reseeds it.
func TestSampleRateClearsPoisonedSeedOnAnyReport(t *testing.T) {
	base := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	for _, seed := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), -5} {
		l := &laneState{tokenRate: seed}
		l.sampleRate(1000, base)
		if l.tokenRate != 0 {
			t.Errorf("seed %v baseline: tokenRate = %v, want 0 (no measurement)", seed, l.tokenRate)
		}
		l = &laneState{tokenRate: seed, lastTokens: 500, lastAt: base}
		l.sampleRate(1000, base.Add(100*time.Millisecond))
		if l.tokenRate != 0 {
			t.Errorf("seed %v inside window: tokenRate = %v, want 0", seed, l.tokenRate)
		}
		if l.lastTokens != 500 || !l.lastAt.Equal(base) {
			t.Errorf("seed %v inside window: baseline moved to %d/%v, want 500/%v", seed, l.lastTokens, l.lastAt, base)
		}
		l = &laneState{tokenRate: seed, lastTokens: 1000, lastAt: base}
		l.sampleRate(1000, base.Add(time.Second))
		if l.tokenRate != 0 {
			t.Errorf("seed %v flat: tokenRate = %v, want 0", seed, l.tokenRate)
		}
		l = &laneState{tokenRate: seed, lastTokens: 1000, lastAt: base.Add(time.Second)}
		l.sampleRate(2000, base)
		if l.tokenRate != 0 {
			t.Errorf("seed %v backwards: tokenRate = %v, want 0", seed, l.tokenRate)
		}
	}
	l := &laneState{tokenRate: 250, lastTokens: 1000, lastAt: base}
	l.sampleRate(1000, base.Add(time.Second))
	if l.tokenRate != 250 {
		t.Errorf("healthy flat: tokenRate = %v, want 250 kept", l.tokenRate)
	}
}
