// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"math"
	"testing"
	"time"
)

// TestSampleRateInexactDivisionMatchesScalarByBits extends the one-second
// witnesses in TestSampleRateSmoothsByBits to intervals whose rate is not
// exact: at dt = 1s division and the reciprocal multiply coincide, so a
// reciprocal rewrite or an FMA contraction of the smoothing blend passes
// there while changing a replayed rate by an ulp at every other interval.
// Each case's rate separates division from the reciprocal form and its blend
// separates the unfused form from a fused multiply-add (verified witnesses),
// and the reference writes both operations out in the unfused, divided form.
func TestSampleRateInexactDivisionMatchesScalarByBits(t *testing.T) {
	base := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		prev float64
		d    int
		dur  time.Duration
	}{
		{"delta 12345 over 900ms", 1498.201, 12345, 900 * time.Millisecond},
		{"delta 1000 over 1.234s", 828.038, 1000, 1234 * time.Millisecond},
		{"delta 1000 over 3.7s", 100, 1000, 3700 * time.Millisecond},
		{"delta 1000 over 5.432s", 100, 1000, 5432 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &laneState{tokenRate: tc.prev, lastTokens: 0, lastAt: base}
			l.sampleRate(tc.d, base.Add(tc.dur))
			rate := float64(tc.d) / tc.dur.Seconds()
			a, b := 0.6*tc.prev, 0.4*rate
			want := a + b
			if got := l.tokenRate; math.Float64bits(got) != math.Float64bits(want) {
				t.Fatalf("tokenRate bits = %#x (%v), want %#x (%v)", math.Float64bits(got), got, math.Float64bits(want), want)
			}
		})
	}
}

// TestSampleActivityInexactDivisionMatchesScalarByBits pins the activity
// fold at intervals where pending/elapsed is inexact: the existing cases
// divide by 2s, where division and the reciprocal multiply agree, so a
// reciprocal rewrite of pendingRate/elapsed passes them while shifting
// every sampled rate by an ulp. The reference is the division itself.
func TestSampleActivityInexactDivisionMatchesScalarByBits(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pending float64
		dur     time.Duration
	}{
		{"7 lines over 900ms", 7, 900 * time.Millisecond},
		{"10 lines over 3.7s", 10, 3700 * time.Millisecond},
		{"333 lines over 5.432s", 333, 5432 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
			m := newModel(demoConfig())
			m.now, m.lastSample = start.Add(tc.dur), start
			m.pendingRate = tc.pending
			l := m.lane("claude")
			l.pending = tc.pending
			m.sampleActivity()
			want := tc.pending / tc.dur.Seconds()
			if got := m.activity[len(m.activity)-1]; math.Float64bits(got) != math.Float64bits(want) {
				t.Fatalf("activity bits = %#x (%v), want %#x (%v)", math.Float64bits(got), got, math.Float64bits(want), want)
			}
			if got := l.lineRate; math.Float64bits(got) != math.Float64bits(want) {
				t.Fatalf("lane lineRate bits = %#x (%v), want %#x (%v)", math.Float64bits(got), got, math.Float64bits(want), want)
			}
		})
	}
}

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

// The delta must not wrap in int arithmetic: a baseline at MaxInt against
// a small report subtracted negative in int64 terms, but wrapped positive
// as an int and read as phantom growth. The widened delta keeps it the
// no-measurement arm it is.
func TestSampleRateDeltaDoesNotWrapInt(t *testing.T) {
	base := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	l := &laneState{tokenRate: 250, lastTokens: math.MaxInt, lastAt: base}
	l.sampleRate(-5, base.Add(time.Second))
	if l.tokenRate != 250 {
		t.Fatalf("wrapped delta: tokenRate = %v, want 250 kept", l.tokenRate)
	}
	if l.lastTokens != -5 {
		t.Fatalf("wrapped delta: lastTokens = %d, want -5 baseline", l.lastTokens)
	}
	l = &laneState{lastTokens: 0, lastAt: base}
	l.sampleRate(1<<40, base.Add(time.Second))
	if l.tokenRate != float64(int64(1)<<40) {
		t.Fatalf("bound delta: tokenRate = %v, want %v", l.tokenRate, float64(int64(1)<<40))
	}
}
