// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"testing"
)

// A cancel does not stop a finished review from landing, so its line counts
// are read under the same uncancelled context as its commit and merge.
func TestCancelAfterAReviewKeepsItsLineCounts(t *testing.T) {
	set, _ := promptSet(t, "a-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `printf 'one\ntwo\n' > new.txt; echo 'RESULT: changed=1'`)
	cfg := baseConfig(t, testRepo(t), set, []string{"a-review"}, bin)
	cfg.Jobs = 2
	bus := NewBus()
	r, err := New(t.Context(), cfg, bus)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	onFirstEvent(bus, EvReviewEnd, cancel)
	r.Run(ctx)
	bus.Close()
	results := r.Stats().Results()
	if len(results) != 1 || results[0].Status != StatusOK {
		t.Fatalf("results = %+v, want the finished review landed", results)
	}
	if got := results[0]; !got.HaveLines || got.Ins != 2 || got.Del != 0 {
		t.Fatalf("lines = +%d -%d (measured %v), want +2 -0", got.Ins, got.Del, got.HaveLines)
	}
}
