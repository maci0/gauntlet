// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package selfupdate

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestAssetJitterIsReproducibleFromTheSeed is the property the retry wait
// lost when it was drawn from the process-wide random generator: the same
// seed and the same attempt must give the same wait, twice over. Without it a
// report of what the updater waited cannot be checked, because nothing about
// the sequence survives the process.
func TestAssetJitterIsReproducibleFromTheSeed(t *testing.T) {
	defer func(s uint64) { jitterSeed.Store(s) }(jitterSeed.Load())
	jitterSeed.Store(0x0123456789abcdef)
	first := assetJitter(2, 1000)
	if again := assetJitter(2, 1000); again != first {
		t.Errorf("assetJitter(2, 1000) = %d then %d under one seed; want a stable draw", first, again)
	}
	jitterSeed.Store(0xfedcba9876543210)
	if other := assetJitter(2, 1000); other == first {
		t.Errorf("assetJitter(2, 1000) = %d under both seeds; the seed decorrelates nothing", first)
	}
}

// TestAssetJitterStaysInRange covers the bound and the degenerate n, the two
// ways a keyed draw can be out of its contract: a value at or above n would
// make the wait overshoot its cap, and n <= 1 has exactly one answer.
func TestAssetJitterStaysInRange(t *testing.T) {
	for attempt := range 64 {
		for _, n := range []int64{1, 2, 3, 7, 1000, 1 << 20, int64(assetRetryMax/2) + 1} {
			got := assetJitter(attempt, n)
			if n <= 1 {
				if got != 0 {
					t.Errorf("assetJitter(%d, %d) = %d, want 0 for a single-valued range", attempt, n, got)
				}
				continue
			}
			if got < 0 || got >= n {
				t.Errorf("assetJitter(%d, %d) = %d, outside [0, %d)", attempt, n, got, n)
			}
		}
	}
}

// TestAssetBackoffIsCappedAndVaries is the reason the jitter is there: two
// attempts after one outage must not wait the same length, and neither may
// wait past the cap the doubling would otherwise pass. The seed is pinned:
// the draw's variation is a property of the keyed hash, and judging it under
// the process's wall-clock seed (set at package load) makes the verdict a
// coin flip on the instant the test binary started.
func TestAssetBackoffIsCappedAndVaries(t *testing.T) {
	defer func(s uint64) { jitterSeed.Store(s) }(jitterSeed.Load())
	jitterSeed.Store(0x0123456789abcdef)
	seen := make(map[int]bool, assetAttempts)
	for attempt := range assetAttempts {
		d := assetBackoff(attempt)
		if d < assetRetryBase>>1 {
			t.Errorf("assetBackoff(%d) = %v, under half the base delay", attempt, d)
		}
		if d > assetRetryMax {
			t.Errorf("assetBackoff(%d) = %v, past the %v cap", attempt, d, assetRetryMax)
		}
		seen[int(d)] = true
	}
	if len(seen) < 2 {
		t.Errorf("every attempt waited the same length (%v); the jitter is not reaching the wait", seen)
	}
	// Attempts past the shift width must saturate at the cap, not wrap
	// the shift to zero or negative and sleep nothing. A negative
	// attempt clamps to the first doubling step.
	for _, attempt := range []int{62, 63, 64, 100, math.MaxInt} {
		d := assetBackoff(attempt)
		if d < assetRetryMax/2 || d > assetRetryMax {
			t.Errorf("assetBackoff(%d) = %v, outside [%v, %v]", attempt, d, assetRetryMax/2, assetRetryMax)
		}
	}
	if d := assetBackoff(-1); d != assetBackoff(0) {
		t.Errorf("assetBackoff(-1) = %v, want the attempt-0 wait %v", d, assetBackoff(0))
	}
}

// TestAssetBackoffKeepsJitterPastInt32 pins the bound's width: the cap's
// half in nanoseconds (4s) does not fit an int on a 32-bit platform, where
// converting it narrowed was read as a degenerate bound and every wait
// collapsed to exactly half the doubling. The draw must still move off
// that half at the cap attempt, seed pinned so the case is not a coin flip.
func TestAssetBackoffKeepsJitterPastInt32(t *testing.T) {
	defer func(s uint64) { jitterSeed.Store(s) }(jitterSeed.Load())
	jitterSeed.Store(0x0123456789abcdef)
	if d := assetBackoff(3); d == assetRetryMax/2 {
		t.Errorf("assetBackoff(3) = %v, exactly half the cap; the jitter bound truncated away", d)
	}
	if d := assetBackoff(3); d < assetRetryMax/2 || d > assetRetryMax {
		t.Errorf("assetBackoff(3) = %v, outside [%v, %v]", d, assetRetryMax/2, assetRetryMax)
	}
	for attempt := range 8 {
		n := int64(assetRetryMax/2) + 1
		if got := assetJitter(attempt, n); got < 0 || got >= n {
			t.Errorf("assetJitter(%d, %d) = %d, outside range", attempt, n, got)
		}
	}
}

// TestFetchRefusesOverflowingLimit pins the probe arithmetic: limit+1 at
// the int64 ceiling wraps negative, the limited reader then yields no
// bytes at all, and the length check passes on the empty body. A bound
// that cannot be probed must be refused, not read as an empty asset.
func TestFetchRefusesOverflowingLimit(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("asset"))
	}))
	defer ts.Close()
	for _, limit := range []int64{-1, math.MaxInt64} {
		data, err := fetch(context.Background(), ts.URL, limit)
		if err == nil {
			t.Errorf("fetch(limit=%d) = %q, nil; want a refused bound", limit, data)
		}
	}
}

// TestJitterSeedForFoldsPreEpoch pins the sign fold: a pre-epoch UnixNano
// read as uint64 wraps near MaxUint64; the fold keeps pre- and post-epoch
// apart and never returns 0 (unset).
func TestJitterSeedForFoldsPreEpoch(t *testing.T) {
	for _, tm := range []time.Time{{}, time.Unix(0, 0), time.Unix(-1, 0), time.Unix(1234567890, 987654321)} {
		if got := jitterSeedFor(tm); got == 0 {
			t.Errorf("jitterSeedFor(%v) = 0, want nonzero", tm)
		}
	}
	pre := jitterSeedFor(time.Unix(-1, 0))
	if pre < 1<<63 {
		t.Errorf("jitterSeedFor(epoch-1s) = %d, want folded high range", pre)
	}
	if jitterSeedFor(time.Unix(-1, 0)) == jitterSeedFor(time.Unix(1, 0)) {
		t.Errorf("pre- and post-epoch seeds collide")
	}
}

// TestJitterSeedForOutsideUnixNanoRange pins the fold past the
// 1678-2262 range UnixNano covers: outside it UnixNano wraps onto an
// in-range instant's count, so two distinct out-of-range instants must
// not share a seed, and neither may share the seed of the instant it
// wrapped onto.
func TestJitterSeedForOutsideUnixNanoRange(t *testing.T) {
	far := time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
	farther := time.Date(3000, 1, 1, 0, 0, 1, 0, time.UTC)
	if jitterSeedFor(far) == 0 || jitterSeedFor(farther) == 0 {
		t.Fatalf("out-of-range seeds = %d/%d, want nonzero", jitterSeedFor(far), jitterSeedFor(farther))
	}
	if jitterSeedFor(far) == jitterSeedFor(farther) {
		t.Errorf("out-of-range seeds collide: %d", jitterSeedFor(far))
	}
	if wrapped := time.Unix(0, far.UnixNano()); jitterSeedFor(far) == jitterSeedFor(wrapped) {
		t.Errorf("out-of-range seed aliases its wrapped instant %v", wrapped)
	}
}
