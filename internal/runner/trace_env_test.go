// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"strings"
	"testing"
)

// The agent reads the TRACEPARENT TraceChild returned, not an inherited one,
// and review_start carries the same span id.
func TestAgentEnvCarriesTheReviewSpan(t *testing.T) {
	const span = "00f067aa0ba902b7"
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-" + span + "-01"
	t.Setenv("TRACEPARENT", "00-11111111111111111111111111111111-2222222222222222-01")
	repo := testRepo(t)
	set, _ := promptSet(t, "sec-review")
	bin := fakeAgent(t, t.TempDir(), "claude", `echo "traceparent $TRACEPARENT"`)
	cfg := baseConfig(t, repo, set, []string{"sec-review"}, bin)
	cfg.TraceChild = func() (string, []string) { return span, []string{"TRACEPARENT=" + parent} }
	_, events := runRecorded(t, cfg)
	var started, printed bool
	for _, ev := range events {
		switch {
		case ev.Kind == EvReviewStart:
			started = ev.SpanID == span
		case ev.Kind == EvOutput && strings.Contains(ev.Text, "traceparent"):
			printed = strings.Contains(ev.Text, parent)
			if !printed {
				t.Errorf("agent saw %q, want %s", ev.Text, parent)
			}
		}
	}
	if !started || !printed {
		t.Fatalf("review_start span id matched: %v, agent printed the traceparent: %v", started, printed)
	}
}
