// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// The agent label is tool:model@effort, and a custom agent name or a
// gateway-pinned model id can carry the operator home path or an address.
// The OTLP push and the Prometheus scrape are the telemetry copies that
// leave the machine (a collector, a scrape target), so no series or span
// may name the raw label: the journal already shortens it before disk.
func TestAgentLabelStaysOutOfTelemetry(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)
	clearEnv(t)
	tel, err := FromEnv("1.0")
	if err != nil || tel == nil {
		t.Fatalf("FromEnv = %v, %v", tel, err)
	}
	// Resource attributes leave the same way: FromEnv shortens them.
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://localhost:4318")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "user.home="+home+"/x,contact=alice@myhost")
	tel2, err := FromEnv("1.0")
	if err != nil || tel2 == nil {
		t.Fatalf("FromEnv with resource attributes = %v, %v", tel2, err)
	}
	defer tel2.Close()
	for _, a := range tel2.resource {
		if v := a.Value.StringValue; strings.Contains(v, home) || strings.Contains(v, "alice@myhost") {
			t.Fatalf("resource attribute %s names the operator: %q", a.Key, v)
		}
	}
	label := "tool:" + home + "/model alice@myhost"
	review := "alice@myhost-review"
	now := time.Now()
	ch := make(chan runner.Event, 2)
	ch <- runner.Event{Kind: runner.EvReviewStart, Review: review, Agent: label, Time: now}
	ch <- runner.Event{Kind: runner.EvReviewEnd, Review: review, Agent: label, Time: now.Add(time.Second), Status: runner.StatusOK, Tokens: 3, Elapsed: 1}
	close(ch)
	tel.Consume(ch)
	if got := agentLabel(label); got != "tool:~/model [redacted]" {
		t.Fatalf("agentLabel = %q", got)
	}
	if got := agentLabel("claude:opus@high"); got != "claude:opus@high" {
		t.Fatalf("agentLabel = %q, want the pinned effort kept", got)
	}
	if got := reviewName(review); got != "[redacted]" {
		t.Fatalf("reviewName = %q", got)
	}
	body := tel.exposition(false)
	if strings.Contains(body, home) || strings.Contains(body, "alice@myhost") {
		t.Fatalf("scrape names the operator: %s", body)
	}
	tel.mu.Lock()
	for p := range tel.tokens {
		if p.agent == label {
			t.Fatalf("token series keyed on the raw label: %v", p)
		}
		if p.review == review {
			t.Fatalf("token series keyed on the raw review stem: %v", p)
		}
	}
	for p := range tel.reviews {
		if p.agent == label {
			t.Fatalf("review series keyed on the raw label: %v", p)
		}
		if p.review == review {
			t.Fatalf("review series keyed on the raw review stem: %v", p)
		}
	}
	for _, s := range tel.spans {
		for _, a := range s.Attributes {
			if !a.Value.isInt && (strings.Contains(a.Value.StringValue, "alice@myhost") || strings.Contains(a.Value.StringValue, home)) {
				t.Fatalf("span attribute %s names the operator: %s", a.Key, a.Value.StringValue)
			}
		}
	}
	tel.mu.Unlock()
}
