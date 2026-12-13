// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// The flag caps and the runner caps are one ceiling each, stated once in
// the runner: a restated literal on either side drifts until a value the
// parser accepted is refused live (or clamped live to a different bound).
func TestFlagCapsDeriveFromRunnerCaps(t *testing.T) {
	if maxRetries != runner.MaxRetriesReruns {
		t.Fatalf("maxRetries = %d, want runner.MaxRetriesReruns %d", maxRetries, runner.MaxRetriesReruns)
	}
	if maxJobs != runner.MaxLiveJobs {
		t.Fatalf("maxJobs = %d, want runner.MaxLiveJobs %d", maxJobs, runner.MaxLiveJobs)
	}
	if defaultTimeout != runner.DefaultReviewTimeout {
		t.Fatalf("defaultTimeout = %v, want runner.DefaultReviewTimeout %v", defaultTimeout, runner.DefaultReviewTimeout)
	}
}
