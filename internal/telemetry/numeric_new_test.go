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
		// The exact-fit boundary: MaxInt64 - (-1) is one past range and
		// saturates, while (MaxInt64-1) - (-1) fits exactly and must not
		// saturate a step early.
		{math.MaxInt64, -1, math.MaxInt64},
		{math.MaxInt64 - 1, -1, math.MaxInt64},
		{5, 3, 2},
		{3, 5, -2},
	} {
		if got := saturatingDelta64(c.hi, c.lo); got != c.want {
			t.Errorf("saturatingDelta64(%d,%d)=%d want %d", c.hi, c.lo, got, c.want)
		}
	}
}

// TestSaturatingAdd64ClampsBothEnds: every counter and cumulative bucket
// in the exposition goes through saturatingAdd64, so a wrap there
// publishes a negative or reset series. The delta half was pinned
// above; the add half only ever ran inside the MaxInt64-bucket case,
// whose 1-step overflow cannot distinguish a clamp from a wrap to a
// still-huge positive. Both directions and the exact-fit boundary are
// pinned here: MaxInt64+1 wraps to MinInt64 (a negative token count on
// the dashboard) and MinInt64-1 wraps to MaxInt64 if either clamp is
// dropped or its comparison off by one.
func TestSaturatingAdd64ClampsBothEnds(t *testing.T) {
	for _, c := range []struct {
		a, b int64
		want int64
	}{
		{math.MaxInt64, 1, math.MaxInt64},
		{math.MaxInt64, math.MaxInt64, math.MaxInt64},
		{math.MaxInt64 - 1, 1, math.MaxInt64},
		{math.MinInt64, -1, math.MinInt64},
		{math.MinInt64, math.MinInt64, math.MinInt64},
		{math.MinInt64 + 1, -1, math.MinInt64},
		{0, 0, 0},
		{2, 3, 5},
		{-5, 3, -2},
		{math.MaxInt64, 0, math.MaxInt64},
		{math.MinInt64, 0, math.MinInt64},
	} {
		if got := saturatingAdd64(c.a, c.b); got != c.want {
			t.Errorf("saturatingAdd64(%d,%d)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

// TestCumulativeBucketSaturates: buckets at the ceiling must not wrap
// the cumulative le series negative; it saturates instead.
func TestCumulativeBucketSaturates(t *testing.T) {
	tel := &Telemetry{
		open:      map[openKey]*openReview{},
		tokens:    map[point]int64{{"a", "r", "output"}: -5},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	if out := tel.exposition(false); strings.Contains(out, " -5\n") {
		t.Fatalf("negative token counter exported:\n%s", out)
	}
	h := &histogram{count: 2, sum: 1, buckets: make([]int64, len(durationBounds)+1)}
	h.buckets[0] = math.MaxInt64
	h.buckets[1] = 1
	tel.durations[point{"a", "r", ""}] = h
	tel.reviews[point{"a", "r", "ok"}] = 2
	want := `gauntlet_review_duration_seconds_bucket{gen_ai_agent_name="a",gauntlet_review="r",le="5"} 9223372036854775807`
	found := false
	for l := range strings.SplitSeq(tel.exposition(false), "\n") {
		if l == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("exposition missing saturated line %q", want)
	}
}
