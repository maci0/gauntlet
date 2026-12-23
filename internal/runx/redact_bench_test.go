// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runx

import "testing"

// BenchmarkRedactPerLine is one line of agent output through RedactSecrets,
// apart for the two costs it has: a line that names nothing ends after the
// scan, and one with a credential runs at least one pass and is copied.
func BenchmarkRedactPerLine(b *testing.B) {
	same := func(line string) [2]string { return [2]string{line, line} }
	for _, class := range []struct {
		name  string
		lines [][2]string // the line, and what it has to become
	}{
		{"miss", [][2]string{
			same("reading internal/foo/bar.go:123: func handleRequest(ctx context.Context) error {"),
			same("edited internal/runner/exec.go (+42/-3)"),
			same("thinking: the shard routing should stay separate by tenant"),
		}},
		{"hit", [][2]string{
			{"API_KEY=sk-live-0123456789abcdefghij", "API_KEY=" + Redacted},
			{`{"client_secret": "abcd1234efgh5678"}`, `{"client_secret": "` + Redacted + `"}`},
			{"myagent --api-key A1b2C3d4E5f6G7h8 -p x", "myagent --api-key " + Redacted + " -p x"},
			{"Authorization: Bearer 8f3a9c1d7e5b2a4f6c8d0e1b", "Authorization: Bearer " + Redacted},
			{"https://alice:hunter2secret@example.com/repo.git", "https://example.com/repo.git"},
			{"ghp_0123456789abcdefABCDEF", Redacted},
		}},
	} {
		b.Run(class.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				line := class.lines[i%len(class.lines)]
				if got := RedactSecrets(line[0]); got != line[1] {
					b.Fatalf("RedactSecrets(%q) = %q, want %q", line[0], got, line[1])
				}
			}
		})
	}
}
