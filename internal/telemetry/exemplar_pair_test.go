// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/agent"
	"github.com/maci0/gauntlet/internal/prompt"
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

// An attempt that failed and was retried publishes no end. It stops running all
// the same, and its span is in the trace: the agent was handed its id as the
// parent of its own spans.
func TestRetriedAttemptEndsItsSpanAndLeavesTheGauge(t *testing.T) {
	const review, first, second = "sec-review", "aaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbb"
	t0 := time.Unix(1_700_000_000, 0)
	at := func(kind runner.Kind, sec, lane, attempt int, agent, spanID string) runner.Event {
		return runner.Event{Kind: kind, Dir: "/r", Review: review, Agent: agent, Loop: 1, Lane: lane,
			Attempt: attempt, SpanID: spanID, Time: t0.Add(time.Duration(sec) * time.Second)}
	}
	say := func(sec, lane int, text string) runner.Event {
		return runner.Event{Kind: runner.EvLog, Dir: "/r", Review: review, Lane: lane, Text: text, Time: t0.Add(time.Duration(sec) * time.Second)}
	}
	fail := func(sec, lane, attempt int, agent, spanID string) runner.Event {
		ev := at(runner.EvLog, sec, lane, attempt, agent, spanID)
		ev.Status, ev.Text = runner.StatusFail, "FAILED: sec-review, exit 1"
		return ev
	}
	end := func(sec, lane, attempt int, agent, spanID string) runner.Event {
		ev := at(runner.EvReviewEnd, sec, lane, attempt, agent, spanID)
		ev.Status = runner.StatusOK
		return ev
	}
	usage := at(runner.EvUsage, 3, 0, 1, "claude", first)
	usage.Tokens = 40
	for _, tt := range []struct {
		name    string
		events  []runner.Event
		running int64 // before the last event
		spans   map[string]string
	}{
		{"on another agent", []runner.Event{
			say(0, 0, "Running sec-review with claude (timeout 1h)"),
			at(runner.EvReviewStart, 0, 0, 1, "claude", first), usage,
			fail(4, 0, 1, "claude", first),
			say(4, 0, "Retrying sec-review with another agent after claude failed"),
			say(9, 0, "Running sec-review with codex (timeout 1h)"),
			at(runner.EvReviewStart, 9, 0, 2, "codex", second),
			end(12, 0, 2, "codex", second),
		}, 1, map[string]string{first: "4 fail 40", second: "12 ok "}},
		{"narrated while it runs", []runner.Event{
			at(runner.EvReviewStart, 0, 0, 1, "claude", first),
			say(1, 0, "Warning: no readable session transcript for claude, so its token counts and budgets rest on what it prints"),
			end(9, 0, 1, "claude", first),
		}, 1, map[string]string{first: "9 ok "}},
		{"waiting for its next attempt", []runner.Event{
			at(runner.EvReviewStart, 0, 0, 1, "claude", first),
			fail(4, 0, 1, "claude", first),
			end(9, 0, 1, "claude", first),
		}, 0, map[string]string{first: "9 ok "}},
		{"next attempt never launched", []runner.Event{
			at(runner.EvReviewStart, 0, 0, 1, "claude", first),
			fail(4, 0, 1, "claude", first),
			end(9, 0, 2, "claude", second),
		}, 0, map[string]string{first: "4 fail ", second: "9 ok "}},
		{"beside a copy on another worker", []runner.Event{
			at(runner.EvReviewStart, 0, 1, 1, "claude", first),
			at(runner.EvReviewStart, 1, 2, 1, "claude", "cccccccccccccccc"),
			fail(4, 1, 1, "claude", first),
			at(runner.EvReviewStart, 5, 1, 2, "claude", second),
			end(6, 2, 1, "claude", "cccccccccccccccc"),
			end(7, 1, 2, "claude", second),
		}, 1, map[string]string{first: "4 fail ", "cccccccccccccccc": "6 ok ", second: "7 ok "}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			tel := &Telemetry{tracesURL: "http://127.0.0.1:4318/v1/traces", open: map[openKey]*openReview{},
				tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{}}
			feed := func(events ...runner.Event) {
				ch := make(chan runner.Event, len(events))
				for _, ev := range events {
					ch <- ev
				}
				close(ch)
				tel.Consume(ch)
			}
			last := len(tt.events) - 1
			feed(tt.events[:last]...)
			if tel.inFlight != tt.running {
				t.Errorf("in flight = %d, want %d", tel.inFlight, tt.running)
			}
			feed(tt.events[last])
			if tel.inFlight != 0 || len(tel.open) != 0 {
				t.Errorf("after the review ended: in flight = %d, %d open", tel.inFlight, len(tel.open))
			}
			got := map[string]string{}
			for _, s := range tel.spans {
				nanos, err := strconv.ParseInt(s.End, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				attrs := map[string]string{}
				for _, a := range s.Attributes {
					attrs[a.Key] = a.Value.StringValue + a.Value.IntValue
				}
				got[s.SpanID] = fmt.Sprintf("%d %s %s", (nanos-t0.UnixNano())/1e9, attrs["gauntlet.status"], attrs["gen_ai.usage.output_tokens"])
				if failed := attrs["gauntlet.status"] == "fail"; failed != (s.Status != nil && strings.HasPrefix(s.Status.Message, "FAILED:")) {
					t.Errorf("span %s has status %+v", s.SpanID, s.Status)
				}
			}
			if !maps.Equal(got, tt.spans) || len(tel.spans) != len(tt.spans) {
				t.Errorf("spans (end, status, tokens) = %v, want %v", got, tt.spans)
			}
			if tel.runFailed() {
				t.Error("a retried attempt failed the run")
			}
		})
	}
}

// The runner narrates while an agent without a session transcript runs, so only
// what it says about the attempt may end it.
func TestInFlightFollowsTheRunnersAttempts(t *testing.T) {
	repo, scripts := t.TempDir(), t.TempDir()
	for _, args := range [][]string{{"init", "-q"},
		{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	bin := filepath.Join(scripts, "agent")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n[ -e \"$0.ran\" ] || { : > \"$0.ran\"; exit 1; }\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scripts, "a-review.md"), []byte("Your goal is to test.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set, _, err := prompt.Discover(t.Context(), scripts, scripts)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := agent.ParseAgentCmds([]string{"one=" + bin + " {prompt}", "two=" + bin + " {prompt}"})
	if err != nil {
		t.Fatal(err)
	}
	agent.SetOverrides(defs)
	t.Cleanup(func() { agent.SetOverrides(nil) })

	bus := runner.NewBus()
	events := bus.Subscribe(256)
	r, err := runner.New(t.Context(), runner.Config{
		Dir: repo, Set: set, Reviews: []string{"a-review"}, Agents: []agent.Spec{{Tool: "one"}, {Tool: "two"}},
		Bin: map[string]string{"one": bin, "two": bin}, Timeout: time.Minute, Jobs: 1, MaxLoops: 1, RunID: "test",
	}, bus)
	if err != nil {
		t.Fatal(err)
	}
	r.Run(t.Context())
	bus.Close()

	tel := &Telemetry{open: map[openKey]*openReview{}, tokens: map[point]int64{}, reviews: map[point]int64{}, durations: map[point]*histogram{}}
	var got []string
	for ev := range events {
		ch := make(chan runner.Event, 1)
		ch <- ev
		close(ch)
		tel.Consume(ch)
		if ev.Review != "" {
			what, _, _ := strings.Cut(ev.Text, " ")
			got = append(got, fmt.Sprint(ev.Kind, " ", what, " ", tel.inFlight))
		}
	}
	want := []string{
		"log Running 0", "review_start  1", "log Warning: 1", "log FAILED: 0", "log Retrying 0",
		"log Running 0", "review_start  1", "log Warning: 1", "log Done: 1", "review_end  0",
	}
	if !slices.Equal(got, want) {
		t.Errorf("reviews in flight after each event:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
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
