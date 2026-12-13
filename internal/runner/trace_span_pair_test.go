// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"testing"
)

// review_end carries the span review_start named, so a telemetry consumer
// pairs each attempt's outcome with the span the agent was handed instead
// of re-deriving it from a key a retry shares.
func TestReviewEndCarriesItsStartSpan(t *testing.T) {
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "RESULT_OK: done"`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	n := 0
	cfg.TraceChild = func() (string, []string) {
		n++
		return fmt.Sprintf("%016x", n), nil
	}
	_, events := runRecorded(t, cfg)
	var startSpan, endSpan string
	for _, ev := range events {
		switch ev.Kind {
		case EvReviewStart:
			startSpan = ev.SpanID
		case EvReviewEnd:
			endSpan = ev.SpanID
		}
	}
	if startSpan == "" || endSpan != startSpan {
		t.Fatalf("review_start span %q, review_end span %q, want equal", startSpan, endSpan)
	}
}
