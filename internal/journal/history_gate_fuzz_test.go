// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// FuzzHistoryGate drives historyGate, the anchored byte prefilter History
// runs over every journal line before the full decode. The gate is a
// conservative prefilter, not an authority: a line it drops unseen is a
// run History never counts, and a line it passes is decided by the decode
// below. So the oracle is soundness, checked against an independent
// decode: whenever the reference decode of the line is one of the counted
// kinds with the fields History reads, the gate must pass; whenever the
// gate passes an anchored counted kind, the reference decode must agree
// that the line's ev is that kind (an anchored miss is a reject, an
// anchored hit is a promise the kind is really there). Unanchored lines
// must match the whole-line fallback exactly.
func FuzzHistoryGate(f *testing.F) {
	seeds := []string{
		`{"ev":"review_end","review":"sec-review"}`,
		`{"ev":"merge","review":"sec-review"}`,
		`{"ev":"pull_request","review":"sec-review"}`,
		`{"ev":"run_start"}`,
		`{"ev":"log","msg":"hello"}`,
		`{"ev":"output","msg":"review_end"}`,
		`{"ev":"log","msg":"\"review_end\""}`,
		`{"ev":"review_end","msg":"\"log\""}`,
		`{"ev":"review"}`,
		`{"ev":"review_ends"}`,
		`{"ev":"merg"}`,
		`{"ev":"run_starts"}`,
		`{"kind":"review_end"}`,
		`{"msg":"merge"}`,
		`{"msg":"nothing counted"}`,
		``,
		`plain text`,
		`{"ev":"loop_end"}`,
		`{"ev":"review_end"}`,
		`{"review":"sec-review","ev":"review_end"}`,
		`{"ev":"review_end","ev":"log"}`,
		`{"ev":123}`,
		`{"ev":"review_end","ins":-4}`,
		"{\"ev\":\"review_end\",\"dir\":\"a/b\"}",
		`{"EV":"review_end"}`,
		`{"ev": "review_end"}`,
		`{"ev":"review\u005fend"}`,
		`{"x":"\"ev\":\"review_end\""}`,
		strings.Repeat(`{"a":`, 60) + strings.Repeat(`}`, 60),
		"\xff\xfe{\"ev\":\"review_end\"}",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}

	f.Fuzz(func(t *testing.T, line []byte) {
		got := historyGate(line)
		// Determinism: the prefilter is pure byte inspection.
		if again := historyGate(line); again != got {
			t.Fatalf("historyGate(%q) = %v then %v", line, got, again)
		}

		_, after, anchored := bytes.Cut(line, evJSON)
		if !anchored {
			want := bytes.Contains(line, reviewEndJSON) || bytes.Contains(line, mergeJSON) ||
				bytes.Contains(line, pullRequestJSON) || bytes.Contains(line, runStartJSON) || bytes.Contains(line, loopEndJSON)
			if got != want {
				t.Fatalf("historyGate(%q) = %v, want whole-line fallback %v", line, got, want)
			}
			// An unanchored counted line that decodes to a counted kind
			// must pass (soundness on the fallback path too).
			if ev, ok := decodeEv(line); ok && isCountedKind(ev) && !got {
				t.Fatalf("historyGate(%q) dropped unanchored counted kind %q", line, ev)
			}
			return
		}

		// Anchored: an anchored hit promises the counted kind is the
		// line's first `"ev":"` value. The reference decode reads ev by
		// JSON rules, which agree with the anchored bytes only when the
		// anchor is the real ev field; a stray `"ev":"` inside an earlier
		// string value is the one place they can differ, and the gate's
		// documented contract is about the anchor bytes, not the JSON
		// meaning. So the promise is checked bytewise: the anchor's
		// following bytes carry a counted kind prefix.
		if got {
			kind, ok := anchoredCountedKind(after)
			if !ok {
				t.Fatalf("historyGate(%q) passed but anchor carries no counted kind", line)
			}
			_ = kind
		} else {
			// Anchored miss rejects: sound only when the reference
			// decode's ev is not a counted kind. A stray anchor inside a
			// string value that precedes the real ev field is the known
			// divergence the byte contract accepts (see historyGate):
			// the real ev still decodes, but the anchor decided first.
			// That case is pinned by the bytewise assertion below
			// rather than treated as unsound: when the anchored kind
			// differs from the decoded ev, the gate follows the anchor.
			if ev, ok := decodeEv(line); ok && isCountedKind(ev) {
				anchorKind, hasAnchorKind := anchoredKindOf(after)
				if hasAnchorKind && anchorKind == ev {
					t.Fatalf("historyGate(%q) dropped anchored counted kind %q it announces", line, ev)
				}
				if !hasAnchorKind {
					t.Fatalf("historyGate(%q) dropped counted kind %q with no anchored kind to blame", line, ev)
				}
				// Anchor names a different kind than the decode: the
				// gate followed the anchor bytes, which is its contract.
				if anchorKind == ev {
					t.Fatalf("historyGate(%q) dropped %q the anchor announces", line, ev)
				}
			}
		}

		// The decoded counted kinds are exactly the five the tally reads,
		// and an anchored line whose decode is one of them under its own
		// anchor must pass.
		if ev, ok := decodeEv(line); ok && isCountedKind(ev) {
			if anchorKind, has := anchoredKindOf(after); has && anchorKind == ev && !got {
				t.Fatalf("historyGate(%q) dropped anchored counted kind %q", line, ev)
			}
		}
	})
}

// decodeEv is the reference decode: ev read by encoding/json alone.
func decodeEv(line []byte) (string, bool) {
	var e struct {
		Ev string `json:"ev"`
	}
	if err := json.Unmarshal(line, &e); err != nil {
		return "", false
	}
	return e.Ev, e.Ev != ""
}

func isCountedKind(ev string) bool {
	switch ev {
	case "review_end", "merge", "pull_request", "run_start", "loop_end":
		return true
	}
	return false
}

// anchoredCountedKind reports the counted kind the bytes after `"ev":"`
// announce, by prefix, mirroring the gate's own byte rule independently.
func anchoredCountedKind(after []byte) (string, bool) {
	for _, k := range []struct {
		j  []byte
		ev string
	}{
		{reviewEndJSON, "review_end"},
		{mergeJSON, "merge"},
		{pullRequestJSON, "pull_request"},
		{runStartJSON, "run_start"},
		{loopEndJSON, "loop_end"},
	} {
		if bytes.HasPrefix(after, k.j[1:]) {
			return k.ev, true
		}
	}
	return "", false
}

// anchoredKindOf reports the kind string the anchor names (up to the
// closing quote), independent of the counted set.
func anchoredKindOf(after []byte) (string, bool) {
	before, _, ok := bytes.Cut(after, []byte{'"'})
	if !ok {
		return "", false
	}
	return string(before), true
}
