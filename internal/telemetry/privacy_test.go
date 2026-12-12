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
	label := "tool:" + home + "/model alice@myhost"
	now := time.Now()
	ch := make(chan runner.Event, 2)
	ch <- runner.Event{Kind: runner.EvReviewStart, Review: "sec-review", Agent: label, Time: now}
	ch <- runner.Event{Kind: runner.EvReviewEnd, Review: "sec-review", Agent: label, Time: now.Add(time.Second), Status: runner.StatusOK, Tokens: 3, Elapsed: 1}
	close(ch)
	tel.Consume(ch)
	if got := agentLabel(label); got != "tool:~/model [redacted]" {
		t.Fatalf("agentLabel = %q", got)
	}
	body := tel.exposition()
	if strings.Contains(body, home) || strings.Contains(body, "alice@myhost") {
		t.Fatalf("scrape names the operator: %s", body)
	}
	tel.mu.Lock()
	for p := range tel.tokens {
		if p.agent == label {
			t.Fatalf("token series keyed on the raw label: %v", p)
		}
	}
	for p := range tel.reviews {
		if p.agent == label {
			t.Fatalf("review series keyed on the raw label: %v", p)
		}
	}
	tel.mu.Unlock()
}
