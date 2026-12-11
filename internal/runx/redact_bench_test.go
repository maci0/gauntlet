// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runx

import "testing"

var benchSink string

// BenchmarkRedactPerLine measures one output line through the per-line sink.
// The lines are the two costs that sink pays: the prefilter miss most agent
// output takes, and a secret-carrying line through every regex pass. A
// miss-only set would time the prefilter and report the whole sink at that
// price, so each pass is probed before the timer: a line the prefilter
// rejects or a credential left standing means the case times a path that
// never reaches the work it names.
//
// The probe must pin each pass with a line only that pass rewrites. A
// secret-carrying line alone cannot do it: the API_KEY line is redacted by
// secretAssignRe and by secretPrefixRe alike, so disabling the assignment
// pass still leaves the probe green while the timed loop silently drops
// a whole regex, and no line in the set exercises the flag pass at all. An
// assignment whose value carries
// no token prefix, a --flag credential, and an Authorization header each
// reach exactly one pass, so a pass that stops running fails here before
// the timer rather than reporting a speed-up for work it no longer does.
// The prefix pass is pinned by a bare token with no assignment, flag, or
// header naming it, and the userinfo pass the same way: only it rewrites
// a URL's userinfo, and no other pass touches the line. Every hit line the
// timed loop runs is likewise pinned to its exact rewritten form below,
// the API_KEY line included: name kept, only the value replaced, which
// the prefix pass alone cannot produce, so a pass that stops reaching
// any seeded line fails the probe rather than dropping its cost from
// the figure.
//
// The two cost classes are timed as sub-benchmarks, never pooled into one
// ns/op. They differ by an order of magnitude (the miss pays the trigram
// scan alone; a hit pays five regex passes), so a pooled figure is the
// blend at this set's mix, not the price of either class: a slower
// prefilter hidden among six hit lines, or a slower regex pass hidden
// among three misses, moves the pooled number by a fraction of its own
// regression and reads as noise. benchstat on the pooled figure would
// credit or blame the blend. The whole probe above runs before either
// sub-benchmark's timer, so a pass that stops running fails both classes
// before the timer rather than reporting speed for work it no longer does.
func BenchmarkRedactPerLine(b *testing.B) {
	miss := []string{
		"reading internal/foo/bar.go:123: func handleRequest(ctx context.Context) error {",
		"edited internal/runner/exec.go (+42/-3)",
		"thinking: the shard routing should stay separate by tenant",
	}
	hit := []string{
		`API_KEY=sk-live-0123456789abcdefghij`,
		`{"client_secret": "abcd1234efgh5678"}`,
		"myagent --api-key A1b2C3d4E5f6G7h8 -p x",
		"Authorization: Bearer 8f3a9c1d7e5b2a4f6c8d0e1b",
		"https://alice:hunter2secret@example.com/repo.git",
		"ghp_0123456789abcdefABCDEF",
	}
	probeBenchmark(b, miss, hit)
	for _, tc := range []struct {
		name  string
		lines []string
	}{
		{"miss", miss},
		{"hit", hit},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				benchSink = RedactSecrets(tc.lines[i%len(tc.lines)])
			}
		})
	}
}

// probeBenchmark proves each seeded hit reaches the pass that names it, for
// both cost classes: a miss line tripping the prefilter (or a hit line the
// prefilter rejects) misclassifies the class the timed loop costs.
func probeBenchmark(b *testing.B, miss, hit []string) {
	b.Helper()
	// Miss lines must not trip the prefilter, or the "miss" sub-benchmark
	// stops timing the prefilter-alone path its name promises.
	for _, line := range miss {
		if mayCarrySecret(line) {
			b.Fatalf("seeded miss line trips the prefilter, so the miss case times the regex passes: %q", line)
		}
		if got := RedactSecrets(line); got != line {
			b.Fatalf("seeded miss line was rewritten: %q became %q", line, got)
		}
	}
	// Every hit line is pinned to its exact rewritten form, not merely
	// required to change: a pass that stops reaching one seeded line
	// (the assignment pass over the API_KEY line, whose sk- value the
	// prefix pass rewrites anyway) still changes that line, so a
	// changed-only check leaves the probe green while the timed loop
	// drops the pass and reports the drop as a speed-up.
	for _, line := range hit {
		if !mayCarrySecret(line) {
			b.Fatalf("seeded secret line never reaches the regex passes: %q", line)
		}
	}
	if got, want := RedactSecrets(hit[0]), "API_KEY="+Redacted; got != want {
		b.Fatalf("seeded secret line was not rewritten by its pass: RedactSecrets(%q) = %q, want %q", hit[0], got, want)
	}
	// Each probe line must trip the prefilter and be rewritten, or the
	// pass it names is never reached by the timed loop. The rewritten
	// form is pinned so a pass that redacts the wrong span still fails.
	probes := []struct{ in, want string }{
		{`{"client_secret": "abcd1234efgh5678"}`, `{"client_secret": "` + Redacted + `"}`},
		{"myagent --api-key A1b2C3d4E5f6G7h8 -p x", "myagent --api-key " + Redacted + " -p x"},
		{"Authorization: Bearer 8f3a9c1d7e5b2a4f6c8d0e1b", "Authorization: Bearer " + Redacted},
		{"https://alice:hunter2secret@example.com/repo.git", "https://example.com/repo.git"},
		{"ghp_0123456789abcdefABCDEF", Redacted},
	}
	for _, p := range probes {
		if !mayCarrySecret(p.in) {
			b.Fatalf("probe line never reaches the regex passes: %q", p.in)
		}
		if got := RedactSecrets(p.in); got != p.want {
			b.Fatalf("probe line was not rewritten by its pass: RedactSecrets(%q) = %q, want %q", p.in, got, p.want)
		}
	}
}
