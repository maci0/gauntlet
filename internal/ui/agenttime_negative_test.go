// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// A negative agentTime accumulator is no duration: folding a timed
// review into it takes that review's duration, as runner.addElapsed
// and report.addSaturatingDuration read the pair, rather than
// subtracting a phantom and reading as no rate at all. m.agentTime
// starts at zero and only this fold writes it, so a negative value
// arrives only from a hand-seeded model — the fold must not preserve it.
func TestAgentTimeNegativeAccumulatorReadsAsZero(t *testing.T) {
	m := newModel(demoConfig())
	m.agentTime = -10 * time.Second
	m.apply(runner.Event{Kind: runner.EvReviewEnd, Review: "sec-review",
		Agent: "claude", Status: runner.StatusOK, Tokens: 90, Elapsed: 3})
	if m.agentTime != 3*time.Second {
		t.Fatalf("agentTime = %v, want 3s (negative accumulator reads as zero)", m.agentTime)
	}
}
