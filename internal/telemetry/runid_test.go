// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// The journal run id is the pivot between signals: a span or metric point
// carrying it lets an operator go from a trace or scrape to the journal
// line (gauntlet show <id>) and back. Before SetRunID no exported span
// or series named the run at all.
func TestRunIDOnSpansResourceAndScrape(t *testing.T) {
	clearEnv(t)
	tel := &Telemetry{
		traceID: "4bf92f3577b34da6a3ce929d0e0e4736", tracesURL: "http://127.0.0.1:4318/v1/traces",
		runSpanID: "00f067aa0ba902b7",
		open:      map[openKey]*openReview{},
		tokens:    map[point]int64{},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
		lastSpan:  map[point]exemplar{},
	}
	tel.SetRunID("20261212T190000Z-abc123")
	tel.SetRunID("20261212T190000Z-abc123") // idempotent: one resource attr
	n := 0
	for _, a := range tel.resource {
		if a.Key == "gauntlet.run_id" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("resource gauntlet.run_id attrs = %d, want 1", n)
	}
	t0 := time.Unix(1_700_000_000, 0)
	events := make(chan runner.Event, 4)
	events <- runner.Event{Kind: runner.EvReviewEnd, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "aaaaaaaaaaaaaaaa", Status: runner.StatusFail, Elapsed: 2, Time: t0}
	events <- runner.Event{Kind: runner.EvMerge, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Status: runner.StatusFail, Time: t0}
	close(events)
	tel.Consume(events)
	for _, s := range tel.spans {
		found := false
		for _, a := range s.Attributes {
			if a.Key == "gauntlet.run_id" && a.Value.StringValue == "20261212T190000Z-abc123" {
				found = true
			}
		}
		if !found {
			t.Errorf("span %q lacks gauntlet.run_id attr: %v", s.Name, s.Attributes)
		}
	}
	run := tel.runSpan(t0, t0.Add(time.Minute))
	found := false
	for _, a := range run.Attributes {
		if a.Key == "gauntlet.run_id" {
			found = true
		}
	}
	if !found {
		t.Errorf("run span lacks gauntlet.run_id: %v", run.Attributes)
	}
	body := tel.exposition(false)
	if !strings.Contains(body, `gauntlet_run_id="20261212T190000Z-abc123"`) {
		t.Fatalf("target_info lacks run id:\n%s", body)
	}
	// Empty id is a no-op: no attribute appears.
	tel2 := &Telemetry{resource: []kv{str("service.name", "gauntlet")}}
	tel2.SetRunID("  ")
	if len(tel2.resource) != 1 {
		t.Fatalf("empty SetRunID mutated resource: %v", tel2.resource)
	}
}
