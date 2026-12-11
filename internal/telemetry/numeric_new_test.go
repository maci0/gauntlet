// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"math"
	"strings"
	"testing"
)

// TestTokenDeltaSaturatesMidRange: a zero or negative hi against
// MinInt64 still spans past int64 range (0-MinInt64 = 2^63), so the
// saturation check must not gate on hi being positive.
func TestTokenDeltaSaturatesMidRange(t *testing.T) {
	for _, c := range []struct {
		hi, lo int
		want   int64
	}{
		{0, math.MinInt64, math.MaxInt64},
		{-1, math.MinInt64, math.MaxInt64},
		{math.MaxInt32, math.MinInt64, math.MaxInt64},
		{math.MaxInt32, math.MinInt32, int64(math.MaxInt32) - int64(math.MinInt32)},
	} {
		if got := saturatingDelta64(c.hi, c.lo); got != c.want {
			t.Errorf("saturatingDelta64(%d,%d)=%d want %d", c.hi, c.lo, got, c.want)
		}
	}
}

// TestCumulativeBucketSaturates: buckets at the ceiling must not wrap
// the cumulative le series negative; it saturates instead.
func TestCumulativeBucketSaturates(t *testing.T) {
	tel := &Telemetry{
		open:      map[reviewKey]*openReview{},
		tokens:    map[point]int64{point{"a", "r", "output"}: -5},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	if out := tel.exposition(); strings.Contains(out, " -5\n") {
		t.Fatalf("negative token counter exported:\n%s", out)
	}
	h := &histogram{count: 2, sum: 1, buckets: make([]int64, len(durationBounds)+1)}
	h.buckets[0] = math.MaxInt64
	h.buckets[1] = 1
	tel.durations[point{"a", "r", ""}] = h
	tel.reviews[point{"a", "r", "ok"}] = 2
	want := `gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="a",gauntlet_review="r",le="5"} 9223372036854775807`
	found := false
	for l := range strings.SplitSeq(tel.exposition(), "\n") {
		if l == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("exposition missing saturated line %q", want)
	}
}
