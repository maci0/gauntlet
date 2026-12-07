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
func BenchmarkRedactPerLine(b *testing.B) {
	lines := []string{
		"reading internal/foo/bar.go:123: func handleRequest(ctx context.Context) error {",
		`API_KEY=sk-live-0123456789abcdefghij`,
		"edited internal/runner/exec.go (+42/-3)",
		"thinking: the cache key should include the tenant id so shards stay separate",
	}
	if line := lines[1]; !mayCarrySecret(line) {
		b.Fatalf("seeded secret line never reaches the regex passes: %q", line)
	} else if got := RedactSecrets(line); got == line {
		b.Fatalf("seeded secret line was not redacted: %q", line)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSink = RedactSecrets(lines[i%len(lines)])
	}
}
