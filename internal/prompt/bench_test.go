// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"strings"
	"testing"
	"time"
)

// Every command that lists or runs reviews builds the bundled set and reads each
// review's display text once, before its first output. The text is memoized, so
// its derivation is timed apart from the set.
func BenchmarkDiscoverBundled(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if set, _, err := DiscoverBundled(""); err != nil || set.Len() == 0 {
			b.Fatalf("%d reviews, %v", set.Len(), err)
		}
	}
}

func BenchmarkBundledMetadata(b *testing.B) {
	var bodies []string
	size := 0
	for _, name := range BundledNames() {
		body, err := Review{Name: name, Origin: Bundled}.Body()
		if err != nil {
			b.Fatal(err)
		}
		bodies = append(bodies, body)
		size += len(body)
	}
	b.SetBytes(int64(size))
	b.ReportAllocs()
	for b.Loop() {
		for i, body := range bodies {
			summary, desc := summaryAndDescFromBody(body)
			if summary == "" || desc == "" {
				b.Fatalf("bundled review %d has summary %q and description %q", i, summary, desc)
			}
			signalSink = signalsFromBody(body)
		}
	}
}

var signalSink []string

// BenchmarkBundledSummaries reads every bundled prompt's summary as the first
// listing of a process does, with nothing cached.
func BenchmarkBundledSummaries(b *testing.B) {
	names := BundledNames()
	b.ReportAllocs()
	for b.Loop() {
		bundledMetadataCache.Clear()
		bundledBodyCache.Clear()
		for _, name := range names {
			if (Review{Name: name, Origin: Bundled}).Summary() == "" {
				b.Fatalf("%s has no summary", name)
			}
		}
	}
}

func BenchmarkCompose(b *testing.B) {
	body := "Your goal is to review the parser.\n\n" + strings.Repeat("- Read the callers of each function first.\n", 200) +
		"\nFor each finding include:\n- the file\n\nImportant:\n- Fix the cause.\n"
	b.ReportAllocs()
	for b.Loop() {
		text := Compose(body, time.Hour, "sec-review", false, DefaultFixLimits(), Tools{}, []string{"internal/parser"}, "Keep the API.")
		if len(text) < len(body) {
			b.Fatalf("composed %d bytes from a body of %d", len(text), len(body))
		}
	}
}

func BenchmarkParseSuggestions(b *testing.B) {
	out := strings.Repeat("The parser reads untrusted input, so I looked at its callers.\n", 200) +
		"RELEVANT: sec-review: weight=2: parses untrusted input\nRELEVANT: perf-review\n"
	available := BundledNames()
	b.ReportAllocs()
	for b.Loop() {
		if picked, _, _ := ParseSuggestions(out, available); len(picked) != 2 {
			b.Fatalf("picked %v, want two reviews", picked)
		}
	}
}
