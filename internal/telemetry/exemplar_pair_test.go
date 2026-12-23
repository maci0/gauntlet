// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// A retry reuses dir/review/agent/loop: its end must close its own span,
// not the first attempt's, and the duration exemplar must name that span.
func TestRetryEndClosesItsOwnSpan(t *testing.T) {
	clearEnv(t)
	tel := &Telemetry{
		traceID: "4bf92f3577b34da6a3ce929d0e0e4736", tracesURL: "http://127.0.0.1:4318/v1/traces",
		runSpanID: "00f067aa0ba902b7",
		open:      map[openKey]*openReview{},
		tokens:    map[point]int64{},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	t0 := time.Unix(1_700_000_000, 0)
	base := runner.Event{Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Time: t0}
	events := make(chan runner.Event, 8)
	s1 := base
	s1.Kind, s1.Attempt, s1.SpanID = runner.EvReviewStart, 1, "aaaaaaaaaaaaaaaa"
	e1 := base
	e1.Kind, e1.Attempt, e1.SpanID, e1.Status, e1.Elapsed = runner.EvReviewEnd, 1, "aaaaaaaaaaaaaaaa", runner.StatusFail, 1
	s2 := base
	s2.Kind, s2.Attempt, s2.SpanID, s2.Time = runner.EvReviewStart, 2, "bbbbbbbbbbbbbbbb", t0.Add(time.Second)
	e2 := base
	e2.Kind, e2.Attempt, e2.SpanID, e2.Status, e2.Elapsed, e2.Time = runner.EvReviewEnd, 2, "bbbbbbbbbbbbbbbb", runner.StatusOK, 2, t0.Add(3*time.Second)
	events <- s1
	events <- s2
	events <- e1
	events <- e2
	close(events)
	tel.Consume(events)
	if len(tel.spans) != 2 {
		t.Fatalf("spans = %d, want 2 (one per attempt)", len(tel.spans))
	}
	bySpan := map[string]span{}
	for _, s := range tel.spans {
		bySpan[s.SpanID] = s
	}
	if _, ok := bySpan["aaaaaaaaaaaaaaaa"]; !ok {
		t.Fatalf("attempt 1 span missing: %v", bySpan)
	}
	if _, ok := bySpan["bbbbbbbbbbbbbbbb"]; !ok {
		t.Fatalf("attempt 2 span missing: %v", bySpan)
	}
	if tel.inFlight != 0 {
		t.Fatalf("inFlight = %d, want 0", tel.inFlight)
	}
}

// Metrics-only mode emits no exemplar; tracing mode names the trace on
// the histogram bucket, so a latency spike pivots to its span.
func TestPrometheusExemplarsOnlyWithTracing(t *testing.T) {
	clearEnv(t)
	mk := func(traces bool) *Telemetry {
		tel := &Telemetry{
			traceID:   "4bf92f3577b34da6a3ce929d0e0e4736",
			runSpanID: "00f067aa0ba902b7",
			open:      map[openKey]*openReview{},
			tokens:    map[point]int64{},
			reviews:   map[point]int64{},
			durations: map[point]*histogram{},
		}
		if traces {
			tel.tracesURL = "http://127.0.0.1:4318/v1/traces"
		}
		ev := runner.Event{Kind: runner.EvReviewEnd, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "bbbbbbbbbbbbbbbb", Status: runner.StatusOK, Elapsed: 2, Time: time.Unix(1_700_000_000, 0)}
		ch := make(chan runner.Event, 1)
		ch <- ev
		close(ch)
		tel.Consume(ch)
		return tel
	}
	body := mk(true).exposition(true)
	if !strings.Contains(body, "# {trace_id=") || !strings.Contains(body, `span_id="bbbbbbbbbbbbbbbb"`) {
		t.Fatalf("tracing scrape lacks exemplar:\n%s", body)
	}
	body = mk(false).exposition(false)
	if strings.Contains(body, "# {trace_id=") {
		t.Fatalf("metrics-only scrape carries exemplar to a span no backend holds:\n%s", body)
	}
}

// A failed merge after a successful agent run is the dependency failure
// an operator pivots to: it gets a span and a counter point, successes
// get neither.
func TestDownstreamFailureSpanAndPoint(t *testing.T) {
	clearEnv(t)
	tel := &Telemetry{
		traceID: "4bf92f3577b34da6a3ce929d0e0e4736", tracesURL: "http://127.0.0.1:4318/v1/traces",
		runSpanID: "00f067aa0ba902b7",
		open:      map[openKey]*openReview{},
		tokens:    map[point]int64{},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	t0 := time.Unix(1_700_000_000, 0)
	events := make(chan runner.Event, 4)
	events <- runner.Event{Kind: runner.EvMerge, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Branch: "lane/x", Status: runner.StatusOK, Time: t0}
	events <- runner.Event{Kind: runner.EvMerge, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Branch: "lane/x", Status: runner.StatusFail, Text: "merge boom", Time: t0}
	events <- runner.Event{Kind: runner.EvPullRequest, Dir: "/r", Review: "sec-review", Loop: 1, Status: runner.StatusFail, Text: "gh: no auth", Time: t0}
	events <- runner.Event{Kind: runner.EvCommit, Dir: "/r", Agent: "claude", Status: runner.StatusOK, Time: t0}
	close(events)
	tel.Consume(events)
	if len(tel.spans) != 2 {
		t.Fatalf("spans = %d, want 2 failures only", len(tel.spans))
	}
	for _, s := range tel.spans {
		if s.Status == nil || s.Status.Code != statusCodeError {
			t.Fatalf("downstream span %q not error: %+v", s.Name, s.Status)
		}
	}
	p := point{"claude", "sec-review", "merge:fail"}
	if tel.reviews[p] != 1 {
		t.Fatalf("reviews[%v] = %d, want 1", p, tel.reviews[p])
	}
}
