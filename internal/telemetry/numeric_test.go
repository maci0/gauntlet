// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"math"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// TestTokenDeltaSaturatesAtInt64Range: MinInt to MaxInt is past int64
// range on a 64-bit build and wrapped to -1, reading as a negative
// delta on a monotonic counter.
func TestTokenDeltaSaturatesAtInt64Range(t *testing.T) {
	tel := &Telemetry{
		open:      map[openKey]*openReview{},
		tokens:    map[point]int64{},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	o := &openReview{agent: "a", review: "r", tokens: math.MinInt, thinking: math.MinInt}
	tel.addTokens(o, runner.Event{Agent: "a", Review: "r", Tokens: math.MaxInt, Thinking: math.MaxInt})
	if got := tel.tokens[point{"a", "r", "output"}]; got != math.MaxInt64 {
		t.Fatalf("output delta saturated = %d, want %d", got, int64(math.MaxInt64))
	}
	o2 := &openReview{agent: "a", review: "r", tokens: math.MinInt, thinking: math.MinInt}
	tel.addTokens(o2, runner.Event{Agent: "a", Review: "r", Tokens: math.MaxInt, Thinking: math.MaxInt})
	if got := tel.tokens[point{"a", "r", "output"}]; got != math.MaxInt64 {
		t.Fatalf("output total after second delta = %d, want saturation %d", got, int64(math.MaxInt64))
	}
}

// TestNanosOutsideUnixNanoRange: 1600 and 2184 differ by one 584-year
// UnixNano wrap period and must not share a timestamp.
func TestNanosOutsideUnixNanoRange(t *testing.T) {
	a := time.Date(1600, 1, 1, 0, 0, 0, 123, time.UTC)
	b := time.Date(2184, 1, 1, 0, 0, 0, 123, time.UTC)
	if nanos(a) == nanos(b) {
		t.Fatalf("nanos collide outside int64 range: %s", nanos(a))
	}
	pre := time.Date(1969, 12, 31, 23, 59, 59, 500_000_000, time.UTC)
	if got := nanos(pre); got != "-500000000" {
		t.Fatalf("nanos(pre-epoch) = %s, want -500000000", got)
	}
	now := time.Unix(1_700_000_000, 42)
	if got, want := nanos(now), "1700000000000000042"; got != want {
		t.Fatalf("nanos(now) = %s, want %s", got, want)
	}
}
