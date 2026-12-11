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
// a whole regex (measured: 61µs/op falls to 45µs/op), and no line in the
// set exercises the flag pass at all. An assignment whose value carries
// no token prefix, a --flag credential, and an Authorization header each
// reach exactly one pass, so a pass that stops running fails here before
// the timer rather than reporting a speed-up for work it no longer does.
// The prefix pass is pinned by a bare token with no assignment, flag, or
// header naming it, and the userinfo pass the same way: only it rewrites
// a URL's userinfo, and no other pass touches the line.
func BenchmarkRedactPerLine(b *testing.B) {
	lines := []string{
		"reading internal/foo/bar.go:123: func handleRequest(ctx context.Context) error {",
		`API_KEY=sk-live-0123456789abcdefghij`,
		"edited internal/runner/exec.go (+42/-3)",
		"thinking: the cache key should include the tenant id so shards stay separate",
		// One line per remaining pass, each shaped so only that pass
		// rewrites it: an assignment value with no token prefix, a
		// credential after a flag, an Authorization value no prefix
		// recognizes, a URL userinfo, and a bare prefixed token no
		// other pass names.
		`{"client_secret": "abcd1234efgh5678"}`,
		"myagent --api-key A1b2C3d4E5f6G7h8 -p x",
		"Authorization: Bearer 8f3a9c1d7e5b2a4f6c8d0e1b",
		"https://alice:hunter2secret@example.com/repo.git",
		"ghp_0123456789abcdefABCDEF",
	}
	if line := lines[1]; !mayCarrySecret(line) {
		b.Fatalf("seeded secret line never reaches the regex passes: %q", line)
	} else if got := RedactSecrets(line); got == line {
		b.Fatalf("seeded secret line was not redacted: %q", line)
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
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSink = RedactSecrets(lines[i%len(lines)])
	}
}
