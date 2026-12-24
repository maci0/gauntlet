// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"testing"
)

// TestHistoryGateMatchesWholeLineReference pins the anchored byte prefilter
// to the whole-line scans it replaces: historyGate is sound only because an
// anchored miss rejects a line the fallback scans would have passed on a
// stray later-field occurrence, and an anchored hit passes a counted kind.
// A line the gate drops unseen is a run History never counts, so every
// anchored case is checked against its kind, and the fallback itself is
// checked on unanchored lines.
func TestHistoryGateMatchesWholeLineReference(t *testing.T) {
	fallback := func(line []byte) bool {
		return bytes.Contains(line, reviewEndJSON) || bytes.Contains(line, mergeJSON) ||
			bytes.Contains(line, pullRequestJSON) || bytes.Contains(line, runStartJSON) || bytes.Contains(line, loopEndJSON)
	}
	cases := []struct {
		line string
		want bool
	}{
		{`{"ev":"review_end","review":"sec-review"}`, true},
		{`{"ev":"merge","review":"sec-review"}`, true},
		{`{"ev":"pull_request","review":"sec-review"}`, true},
		{`{"ev":"run_start"}`, true},
		{`{"ev":"loop_end"}`, true},
		{`{"ev":"log","msg":"hello"}`, false},
		{`{"ev":"output","msg":"review_end"}`, false},
		// Anchored miss with a counted kind named in a later field: the
		// fallback would pass it, the gate must reject it (the decode
		// would ignore the stray bytes). This is the optimization.
		{`{"ev":"log","msg":"\"review_end\""}`, false},
		{`{"ev":"log","review":"\"merge\""}`, false},
		// Anchored hit: a counted kind named first decides it even when a
		// later field names another kind.
		{`{"ev":"review_end","msg":"\"log\""}`, true},
		{`{"ev":"merge","msg":"\"review_end\""}`, true},
		// Near miss: the kind is a prefix of a counted kind.
		{`{"ev":"review"}`, false},
		{`{"ev":"review_ends"}`, false},
		{`{"ev":"merg"}`, false},
		{`{"ev":"run_starts"}`, false},
		// Unanchored lines (no `"ev":"`): the fallback scans decide.
		{`{"kind":"review_end"}`, true},
		{`{"msg":"merge"}`, true},
		{`{"msg":"nothing counted"}`, false},
		{``, false},
		{`plain text`, false},
	}
	for _, tc := range cases {
		line := []byte(tc.line)
		got := historyGate(line)
		if got != tc.want {
			t.Errorf("historyGate(%q) = %v, want %v (fallback %v)", tc.line, got, tc.want, fallback(line))
		}
		// Unanchored lines must agree with the fallback exactly.
		if !bytes.Contains(line, evJSON) && got != fallback(line) {
			t.Errorf("historyGate(%q) = %v, want fallback %v", tc.line, got, fallback(line))
		}
	}
	// Every counted kind the tally reads must pass the gate when anchored,
	// or History silently undercounts that kind.
	for _, kind := range []string{"review_end", "merge", "pull_request", "run_start", "loop_end"} {
		line := []byte(`{"ev":"` + kind + `"}`)
		if !historyGate(line) {
			t.Errorf("historyGate(%q) = false, want true for counted kind %q", line, kind)
		}
	}
}
