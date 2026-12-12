// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"github.com/maci0/gauntlet/internal/agent"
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

func TestControlExportAllowsCostHistoryWithoutPolicy(t *testing.T) {
	for _, name := range []string{"measured", "estimated", "unpriced"} {
		t.Run(name, func(t *testing.T) {
			spec := agent.Spec{Tool: "claude"}
			r := &Runner{cfg: Config{Reviews: []string{"code-review"}, Agents: []agent.Spec{spec}}}
			switch name {
			case "measured":
				r.recordBilling(spec.Label(), billingReport{USD: new(int64(25_000_000))})
			case "estimated":
				applySetting(t, r, "cost-rate:claude", "flat:0.025")
				r.recordBilling(spec.Label(), billingReport{})
				applySetting(t, r, "cost-rate:claude", "off")
			case "unpriced":
				r.recordBilling(spec.Label(), billingReport{})
			}
			export, err := r.ExportControls()
			if err != nil || !slices.Equal(export.Agents, []agent.Spec{spec}) ||
				!slices.Equal(export.Reviews, r.cfg.Reviews) {
				t.Fatalf("export = %+v, err = %v", export, err)
			}
			applySetting(t, r, "cost-budget", "1")
			if _, err := r.ExportControls(); err == nil {
				t.Fatal("export dropped the live cost budget")
			}
			applySetting(t, r, "cost-budget", "0")
			applySetting(t, r, "cost-rate:claude", "flat:0")
			if _, err := r.ExportControls(); err == nil {
				t.Fatal("export dropped the live rate")
			}
		})
	}
}
