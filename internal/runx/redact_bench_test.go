// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runx

import "testing"

var benchSink string

func BenchmarkRedactPerLine(b *testing.B) {
	lines := []string{
		"reading internal/foo/bar.go:123: func handleRequest(ctx context.Context) error {",
		"  return fmt.Errorf(\"failed to open %s: %w\", path, err)",
		"edited internal/runner/exec.go (+42/-3)",
		"thinking: the cache key should include the tenant id so shards stay separate",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchSink = RedactSecrets(lines[i%len(lines)])
	}
}
