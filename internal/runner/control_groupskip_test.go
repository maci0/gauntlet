// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import "testing"

func TestGroupSkipOnceTogglesGroupMembers(t *testing.T) {
	const a, b = "code-review", "error-review"
	set, _ := promptSet(t, a, b)
	r := &Runner{cfg: Config{Set: set, Reviews: []string{a, b}}, st: &Stats{}, bus: NewBus()}
	r.setPending([]string{a, b})
	applyReviewControl(t, r, "group-skip", "quick", "")
	if got := r.pendingQueue(); len(got) != 0 {
		t.Fatalf("pending after group-skip = %v, want empty", got)
	}
	// Second skip is a no-op for members already removed, like review-skip-once.
	applyReviewControl(t, r, "group-skip-once", "quick", "")
	if got := r.pendingQueue(); len(got) != 0 {
		t.Fatalf("pending after second group-skip-once = %v, want empty", got)
	}
	if _, ok := safeControlChange(ControlCommand{Action: "group-skip-once", Target: "quick"}); !ok {
		t.Fatal("group-skip-once not journaled by safeControlChange")
	}
	if change, ok := safeControlChange(ControlCommand{Action: "group-skip", Target: "quick"}); ok {
		t.Fatalf("group-skip alias journaled directly: %+v", change)
	}
}
