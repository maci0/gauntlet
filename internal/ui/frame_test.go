// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// staticFrame renders one frame from a sequence of events, for tests and
// for the scripts/shots.sh snapshots. Nothing in the shipped binary calls
// it, so it lives in this test file rather than beside the dashboard it
// renders. It drives the live model (apply, then View) and folds one
// activity sample at Started+90s, the tick a live view would take at that
// age, so a layout regression shows up here too.
func staticFrame(cfg Config, events []runner.Event, w, h int) string {
	mod := newModel(cfg)
	mod.w, mod.h, mod.ready = w, h, true
	for _, ev := range events {
		// Drive the arrival clock with each stamp, as a live dashboard's
		// ticks would: EvUsage windows are measured on m.now at apply.
		if !ev.Time.IsZero() {
			mod.now = ev.Time
		}
		mod.apply(ev)
	}
	mod.now = mod.cfg.Started.Add(90 * time.Second)
	mod.sampleActivity()
	return mod.View()
}
