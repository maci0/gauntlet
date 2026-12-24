// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package ui

import (
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/runner"
)

// The tally is the one row that answers whether anything broke, and a short
// terminal used to drop it first: trimming from the top kept the header and
// the keys, so a terminal two rows tall showed the state with no outcome
// beside it. The rows below it go from the bottom: the resize hint first, then
// the running work, then the unmerged branches, and last the header.
func TestMinimalViewKeepsTheTallyOnAShortTerminal(t *testing.T) {
	for h, want := range map[int][]string{
		1: {"finish"},
		2: {"pass 1", "finish"},
		3: {"RUNNING", "pass 1", "finish"},
		4: {"RUNNING", "pass 1", "unmerged: 1", "finish"},
		5: {"RUNNING", "pass 1", "unmerged: 1", "running: ", "finish"},
		6: {"RUNNING", "pass 1", "unmerged: 1", "running: ", "resize for the panels", "finish"},
	} {
		m := newModel(demoConfig())
		m.w, m.h, m.ready = 60, h, true
		for _, ev := range demoEvents() {
			m.apply(ev)
		}
		m.apply(runner.Event{Kind: runner.EvReviewStart, Review: "api-review", Agent: "claude"})
		got := strings.Split(stripANSI(m.renderMinimal()), "\n")
		if len(got) != h {
			t.Errorf("h=%d: the fallback is %d rows:\n%s", h, len(got), strings.Join(got, "\n"))
			continue
		}
		for i, w := range want {
			if !strings.Contains(got[i], w) {
				t.Errorf("h=%d: row %d is %q, want %q in it", h, i, got[i], w)
			}
		}
		if h > 1 && !strings.Contains(strings.Join(got, "\n"), "timeout 1") {
			t.Errorf("h=%d: the fallback lost the outcome tally:\n%s", h, strings.Join(got, "\n"))
		}
	}
}
