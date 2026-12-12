// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"
	"time"
)

// A handoff carrying the zero value reads as no timeout at the launch
// layer, which New, the flag parser, and settingControl all refuse. The
// restore must keep the launch timeout rather than adopt that zero.
func TestRestoreSettingsRejectsZeroTimeout(t *testing.T) {
	r := &Runner{cfg: Config{Timeout: time.Hour}}
	h := settingsHandoff{Limits: &limitsHandoff{Timeout: 0, Runtime: time.Minute, Retries: 1}}
	r.restoreSettings(ControlHandoff{Settings: h})
	if got := r.liveLimits().timeout; got != time.Hour {
		t.Fatalf("restored timeout = %v, want launch %v", got, time.Hour)
	}
	if got := r.liveLimits().runtime; got != time.Minute {
		t.Fatalf("restored runtime = %v, want %v", got, time.Minute)
	}
}
