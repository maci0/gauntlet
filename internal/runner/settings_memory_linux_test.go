// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import "testing"

func TestLiveMemoryPressureFromMeminfo(t *testing.T) {
	for _, tc := range []struct {
		data       string
		low, known bool
	}{
		{"MemTotal: 1000 kB\nMemAvailable: 0 kB", true, true},
		{"MemTotal: 1000 kB\nMemAvailable: 100 kB", false, true},
		{"MemTotal: 1000 kB\nMemFree: 15 kB", false, false},
		{"MemTotal: 1000 kB\nMemAvailable: 1001 kB", false, false},
	} {
		if low, known := memoryPressureFromMeminfo(tc.data); low != tc.low || known != tc.known {
			t.Errorf("%q: got (%v, %v), want (%v, %v)", tc.data, low, known, tc.low, tc.known)
		}
	}
}
