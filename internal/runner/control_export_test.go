// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"slices"
	"testing"
)

func TestControlExportPreservesSeededOrder(t *testing.T) {
	const a, b, c = "code-review", "error-review", "perf-review"
	set, _ := promptSet(t, a, b, c)
	r := &Runner{
		cfg: Config{Set: set, Reviews: []string{a, b, a}},
		bus: NewBus(), seed: 42,
	}
	applyReviewControl(t, r, "review-enable", c, "")
	applyReviewControl(t, r, "review-weight", b, "3")
	applyReviewControl(t, r, "max-reviews", "", "3")
	export, err := r.ExportControls()
	if err != nil {
		t.Fatal(err)
	}
	replay := &Runner{
		cfg: Config{Set: set, Reviews: export.Reviews, MaxReviews: export.MaxReviews},
		bus: r.bus, seed: export.Seed,
	}
	for loop := 1; loop <= 5; loop++ {
		if got, want := replay.order(loop), r.order(loop); !slices.Equal(got, want) {
			t.Errorf("loop %d replay = %v, live = %v", loop, got, want)
		}
	}
}
