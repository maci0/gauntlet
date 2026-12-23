// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// A token series point is keyed by token type (output/thinking) while a
// review-end exemplar is keyed by status (ok/fail): looking the token
// point up in lastSpan by its own key found nothing, so gauntlet_tokens_total
// never carried an exemplar even when spans were exported. The usage tick
// that grew the counter must register its span under the token point.
func TestTokenSeriesCarriesExemplar(t *testing.T) {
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
	t0 := time.Unix(1_700_000_000, 0)
	events := make(chan runner.Event, 4)
	events <- runner.Event{Kind: runner.EvReviewStart, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "aaaaaaaaaaaaaaaa", Time: t0}
	events <- runner.Event{Kind: runner.EvUsage, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "aaaaaaaaaaaaaaaa", Tokens: 120, Thinking: 30, Time: t0.Add(time.Second)}
	events <- runner.Event{Kind: runner.EvReviewEnd, Dir: "/r", Review: "sec-review", Agent: "claude", Loop: 1, Attempt: 1, SpanID: "aaaaaaaaaaaaaaaa", Status: runner.StatusOK, Tokens: 120, Thinking: 30, Elapsed: 2, Time: t0.Add(2 * time.Second)}
	close(events)
	tel.Consume(events)
	body := tel.exposition(true)
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "gauntlet_tokens_total{") {
			if !strings.Contains(line, `# {trace_id="4bf92f3577b34da6a3ce929d0e0e4736",span_id="aaaaaaaaaaaaaaaa"}`) {
				t.Errorf("token exemplar missing on line %q", line)
			}
		}
	}
	if !strings.Contains(body, "gauntlet_tokens_total") {
		t.Fatalf("no token series at all:\n%s", body)
	}
	// OTLP push must carry it too: exportMetrics builds the same lookup.
	if _, ok := tel.lastSpan[point{"claude", "sec-review", "output"}]; !ok {
		t.Fatalf("lastSpan lacks token point output: %v", tel.lastSpan)
	}
	if _, ok := tel.lastSpan[point{"claude", "sec-review", "thinking"}]; !ok {
		t.Fatalf("lastSpan lacks token point thinking: %v", tel.lastSpan)
	}
}

// The root run span always closed unset, so a run whose reviews all
// failed showed green at the trace root. runFailed names that outcome
// from the counted reviews, skipping the non-failing statuses.
func TestRunFailedFromReviews(t *testing.T) {
	clearEnv(t)
	mk := func(reviews map[point]int64) *Telemetry {
		return &Telemetry{reviews: reviews}
	}
	if mk(map[point]int64{{"claude", "sec-review", "ok"}: 3}).runFailed() {
		t.Fatal("ok-only run marked failed")
	}
	if mk(map[point]int64{{"claude", "sec-review", "skipped"}: 1}).runFailed() {
		t.Fatal("skipped run marked failed")
	}
	if !mk(map[point]int64{{"claude", "sec-review", "fail"}: 1}).runFailed() {
		t.Fatal("fail review not marked failed")
	}
	if !mk(map[point]int64{{"claude", "sec-review", "merge:fail"}: 1}).runFailed() {
		t.Fatal("downstream merge failure not marked failed")
	}
	if mk(map[point]int64{}).runFailed() {
		t.Fatal("empty run marked failed")
	}
	run := mk(map[point]int64{{"claude", "sec-review", "fail"}: 2}).runSpan(time.Unix(1_700_000_000, 0), time.Unix(1_700_000_060, 0))
	if run.Status == nil || run.Status.Code != statusCodeError {
		t.Fatalf("failed run span status = %+v, want error", run.Status)
	}
	okRun := mk(map[point]int64{{"claude", "sec-review", "ok"}: 1}).runSpan(time.Unix(1_700_000_000, 0), time.Unix(1_700_000_060, 0))
	if okRun.Status != nil {
		t.Fatalf("ok run span status = %+v, want unset", okRun.Status)
	}
}
