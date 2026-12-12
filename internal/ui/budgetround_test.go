// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"
	"time"
)

// The budget figure rounds to nearest, as its bar and the rate figures beside
// it do: truncating reads 99.97% (one second of an hour left) as "99%" beside
// a full bar, and 159.98% as "159% over".
func TestBudgetPercentRoundsToNearest(t *testing.T) {
	m := newModel(demoConfig())
	m.cfg.Budget = time.Hour
	for _, tc := range []struct {
		elapsed time.Duration
		want    string
	}{
		{3599 * time.Second, "budget 100%"},
		{95*time.Minute + 59*time.Second, "budget 160% over"},
		{30*time.Minute + 10*time.Second, "budget 50%"},
	} {
		m.now = m.cfg.Started.Add(tc.elapsed)
		footer := stripANSI(strings.Join(m.footerReadings(), "|"))
		if !strings.Contains(footer, tc.want) {
			t.Errorf("elapsed %v: footer = %q, want %q", tc.elapsed, footer, tc.want)
		}
	}
}
