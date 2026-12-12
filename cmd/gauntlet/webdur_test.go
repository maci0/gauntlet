// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"testing"
	"time"
)

// TestWebDurString pins webDurString's spelling contract: whole
// minutes as "Nm", anything else as total seconds, never a negative
// (parseDuration refuses negatives, so a published default must read
// back), and never truncated by an int conversion on a 32-bit build.
func TestWebDurString(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0m"},
		{30 * time.Minute, "30m"},
		{90 * time.Second, "90s"},
		{time.Second, "1s"},
		{-90 * time.Second, "0s"},
		{-time.Minute, "0s"},
		{time.Duration(math.MaxInt64), "9223372036s"},
	} {
		if got := webDurString(tc.d); got != tc.want {
			t.Errorf("webDurString(%v) = %q, want %q", tc.d, got, tc.want)
		}
		if _, err := parseDuration(webDurString(tc.d)); err != nil {
			t.Errorf("webDurString(%v) = %q does not parse back: %v", tc.d, webDurString(tc.d), err)
		}
	}
}
