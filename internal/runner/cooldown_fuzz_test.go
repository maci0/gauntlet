// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// FuzzExplicitRetryDelay drives explicitRetryDelay over agent output:
// a retry-after phrase in a failed launch's note, error, or stream
// error decides the next launch's cooldown, and the answer is
// untrusted — a compromised or merely verbose agent controls that
// line. The bound that matters is the cap: no crafted answer may
// turn a cooldown negative (a launch freed early) or past
// maxProviderCooldown (the pool wedged for a day), and a rejected
// answer must report no delay at all. Determinism is what lets a
// replay of the same tail reproduce the same schedule.
func FuzzExplicitRetryDelay(f *testing.F) {
	now := time.Date(2026, time.December, 2, 10, 0, 0, 0, time.FixedZone("GMT", 0))
	seeds := []string{
		"HTTP 429, Retry-After: 1200",
		"429 Too Many Requests, retry after 20m",
		"429 Too Many Requests, retry after 1m30s",
		`429: {"retryDelay":"1.5s"}`,
		"retry in 250 milliseconds",
		"retry after 250 ms",
		"Retry-After: 48h",
		"Retry-After: 999999999999999999999",
		"Retry-After: 999999999999999999999h",
		"HTTP 429, Retry-After: 0",
		"HTTP 429",
		"HTTP 429, retry after 20unknown",
		"Retry-After: Wed, 02 Dec 2026 10:20:00 GMT",
		"Retry-After: Wed, 32 Dec 2026 10:00:00 GMT",
		"retry after 1.5.2.3s",
		"retry after .5s",
		"retry after 5µs",
		"retry after 5μs",
		"retry after 9999999999999999999999999999999999999ns",
		"retry after " + strings.Repeat("9", 400),
		"retry after " + strings.Repeat(".", 100),
		"retry-after: " + strings.Repeat("1h", 100),
		"retry after 0x10",
		"retry_after 5m",
		"retry-delay: 7s",
		"RETRY AFTER 3H",
		"",
		"no delay here",
		"retry after",
		"retry after ",
		"retry after -5s",
		"retry after +5s",
		"retry after 5s extra text 429",
		strings.Repeat("retry after 1s ", 50),
		"Retry-After: " + now.Add(48*time.Hour).Format("Mon, 02 Jan 2006 15:04:05 GMT"),
		"Retry-After: " + now.Add(-time.Hour).Format("Mon, 02 Jan 2006 15:04:05 GMT"),
		"retry after 9223372036854775807ns",
		"retry after 9223372036854775808ns",
		"retry after 1e3s",
		"retry after 20 unknown units",
		"retry after 20seconds",
		"error\x00retry after 5s\x00",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, answer string) {
		delay, ok := explicitRetryDelay(answer, now)
		delay2, ok2 := explicitRetryDelay(answer, now)
		if delay != delay2 || ok != ok2 {
			t.Fatalf("explicitRetryDelay(%q) is not deterministic: (%v,%v) vs (%v,%v)", answer, delay, ok, delay2, ok2)
		}
		if !ok {
			if delay != 0 {
				t.Fatalf("explicitRetryDelay(%q) rejected but returned %v", answer, delay)
			}
			return
		}
		if delay < 0 || delay > maxProviderCooldown {
			t.Fatalf("explicitRetryDelay(%q) = %v outside [0,%v]", answer, delay, maxProviderCooldown)
		}
	})
}

// FuzzAgentFailureClassification drives the two classifiers that read
// the same untrusted tail: terminalAgentFailure decides whether a
// retry is worthwhile, agentCooldown decides how long to wait. The
// invariants: empty text is never terminal, padding the line does
// not flip the verdict (the line arrives trimmed, so the trim must
// not be load-bearing), and any cooldown — explicit, rate-limit
// backoff, or none — stays inside the provider cap the explicit
// path already promises. A slow agentCooldown on crafted input is a
// hang in the pool; the harness needs no clock of its own because
// `go test -fuzz` bounds each iteration.
func FuzzAgentFailureClassification(f *testing.F) {
	seeds := []string{
		"Error: Claude usage limit reached. Your limit will reset at 3pm.",
		"You exceeded your current quota, please check your plan and billing details.",
		"insufficient_quota: You exceeded your current quota",
		"Credit balance is too low to access the Anthropic API",
		`Error: 401 {"type":"error","error":{"type":"authentication_error"}}`,
		"Invalid API key provided",
		"model_not_found: The model `gpt-9-turbo` does not exist",
		"unknown model: qwen-nonsense",
		"Error: 429 Too Many Requests, retry after 20s",
		"API is overloaded, please try again",
		"rate limit exceeded for requests, retrying",
		"src/handler.go:28 drops the auth check, so an unauthorized caller reaches the row",
		"docs/api-review.md: rate limiting is missing on the public endpoint",
		"Done: sec-review in 4m2s",
		"",
		"Error: invalid api key\x00with nul",
		"\xff\xfe invalid model",
		"usage limit reached" + strings.Repeat("x", 500),
		"billing" + strings.Repeat("a", 100) + "required",
		"model" + strings.Repeat(" ", 30) + "not found",
		"api key" + strings.Repeat("-", 40) + "invalid",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	now := time.Date(2026, time.December, 2, 10, 0, 0, 0, time.UTC)
	f.Fuzz(func(t *testing.T, note string) {
		got := terminalAgentFailure(note)
		if got != terminalAgentFailure(note) {
			t.Fatalf("terminalAgentFailure(%q) is not deterministic", note)
		}
		if note == "" && got {
			t.Fatal("terminalAgentFailure(\"\") = true, want false")
		}
		if padded := terminalAgentFailure("  " + note + "  "); padded != got {
			t.Fatalf("terminalAgentFailure(%q) = %v but padded = %v", note, got, padded)
		}
		r := &Runner{cfg: Config{}}
		pr := procResult{Note: note, Err: errors.New(note), ExitCode: 1}
		delay, ok := r.agentCooldown(pr, "commit", now)
		delay2, ok2 := r.agentCooldown(pr, "commit", now)
		if delay != delay2 || ok != ok2 {
			t.Fatalf("agentCooldown(%q) is not deterministic: (%v,%v) vs (%v,%v)", note, delay, ok, delay2, ok2)
		}
		if ok && (delay < 0 || delay > maxProviderCooldown) {
			t.Fatalf("agentCooldown(%q) = %v outside [0,%v]", note, delay, maxProviderCooldown)
		}
	})
}
