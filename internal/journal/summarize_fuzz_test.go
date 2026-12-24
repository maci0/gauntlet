// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FuzzSummarizeTotals drives summarizeFile, the rebuild that turns one
// run's event stream back into its Summary row, with arbitrary journal
// bytes. FuzzDecodeEvents already pins that the two decoders agree; what
// it does not pin is the arithmetic the row is printed from. A journal is
// a file a killed process left half written and a newer build may have
// written, so every figure in it is whatever the bytes held: a line count
// past maxPlausibleCount, a negative token count, or a thousand repetitions
// of a plausible one must not wrap a total negative, and an unrecognized
// status must land in Other rather than vanish or read as a pass.
func FuzzSummarizeTotals(f *testing.F) {
	seeds := []string{
		`{"ev":"run_start","ts":"2026-08-25T12:00:00Z","dir":"a","version":"1.0.0","agents":["claude"]}`,
		`{"ev":"review_end","ts":"2026-08-25T12:01:00Z","dir":"a","review":"sec","status":"ok","ins":3,"del":1,"tokens":900,"thinking":40}`,
		`{"ev":"review_end","dir":"a","review":"sec","status":"weird","ins":-4,"del":-4,"tokens":-1}`,
		`{"ev":"review_end","dir":"a","review":"big","status":"ok","ins":1099511627776,"del":5,"tokens":1099511627776}`,
		`{"ev":"review_end","dir":"a","review":"zero","status":"ok","ins":0,"del":0}`,
		`{"ev":"merge","dir":"a","review":"sec","branch":"b","loop":1,"status":"ok","ins":10,"del":2}`,
		`{"ev":"pull_request","dir":"a","review":"sec","branch":"b","loop":1,"status":"ok","ins":10,"del":2}`,
		`{"ev":"review_end","dir":"a","review":"sec","status":"ok"}` + "\n" +
			`{"ev":"merge","dir":"a","review":"sec","agent":"claude","status":"conflict"}`,
		`{"ev":"loop_end"}` + "\n" + `{"ev":"merge","ins":10,"del":2}`,
		strings.Repeat(`{"ev":"review_end","dir":"a","review":"r","status":"ok","ins":1,"del":1,"tokens":10}`+"\n", 8),
		"",
		"not json\n{\"ev\":",
		strings.Repeat("{\"a\":", 100) + strings.Repeat("}", 100),
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		path := filepath.Join(t.TempDir(), "events.jsonl")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := summarizeFile("fuzz", path)
		if err != nil {
			t.Fatalf("summarizeFile rejected a journal: %v", err)
		}
		if s.Reviews < 0 || s.OK < 0 || s.Failed < 0 || s.Timeouts < 0 ||
			s.Skipped < 0 || s.Conflicts < 0 || s.Interrupted < 0 || s.Other < 0 {
			t.Fatalf("negative review tally from %q: %+v", data, s)
		}
		// Every counted review lands in exactly one bucket, and the
		// negative-tally check above already refused a bucket below zero.
		// An ending this build does not name (a newer journal's status, or
		// none at all) counts in Other, so the buckets always account for
		// Reviews.
		// Saturating sum: a plain sum of buckets at the int ceiling wraps
		// (MaxInt+MaxInt reads -2) and reports a mismatch never made.
		bucketed := 0
		for _, n := range []int{s.OK, s.Failed, s.Timeouts, s.Skipped, s.Conflicts, s.Interrupted, s.Other} {
			if n > 0 && bucketed <= math.MaxInt-n {
				bucketed += n
			} else if n > 0 {
				bucketed = math.MaxInt
			}
		}
		if bucketed != s.Reviews {
			t.Fatalf("buckets %d do not account for %d reviews: %q -> %+v",
				bucketed, s.Reviews, data, s)
		}
		// addCount holds every total at maxPlausibleCount: a figure past
		// the bound reads as nothing, and repetitions saturate there
		// rather than wrapping past the end of an int, which is what
		// turned a run into one that deleted a negative number of lines.
		for name, total := range map[string]int{
			"Ins": s.Ins, "Del": s.Del, "Tokens": s.Tokens, "Thinking": s.Thinking,
		} {
			if total < 0 || int64(total) > maxPlausibleCount {
				t.Fatalf("%s = %d, outside [0, %d] for %q", name, total, maxPlausibleCount, data)
			}
		}
		// Thinking is a share of Tokens: bounded per ending before the
		// fold, so the rebuilt row never carries Thinking > Tokens for
		// clampCounts to re-read as thinking == tokens on the way back.
		if s.Thinking > s.Tokens {
			t.Fatalf("Thinking %d exceeds Tokens %d for %q", s.Thinking, s.Tokens, data)
		}
		// LinesMeasured is set by any folded event carrying either field,
		// counted or not: a del-only (or ins-only) line is measured even when the
		// count it carries saturates to zero below.
		measured := false
		for line := range strings.SplitSeq(string(data), "\n") {
			// A line counts only if it is an event that can carry lines: one
			// of another kind, or of none ({"del":0}), is not decoded, and a
			// wrong-typed field ({"ev":10,"del":0}) fails the whole line.
			if classifySummarizeLine([]byte(line)) != summarizeDecode {
				continue
			}
			var e indexEvent
			if err := json.Unmarshal([]byte(line), &e); err != nil {
				continue
			}
			if e.Ins != nil || e.Del != nil {
				measured = true
			}
		}
		if s.LinesMeasured != measured && measured {
			t.Fatalf("LinesMeasured = %v, want true: journal carried ins/del but summary did not: %+v", s.LinesMeasured, s)
		}
		if !measured && s.LinesMeasured {
			t.Fatalf("LinesMeasured = true, want false: no event carried ins/del: %+v", s)
		}
		// Determinism across the persistence boundary: a rebuild rewritten
		// into the index and read back by the listing must carry the same
		// totals, or the row repairs itself into a different run.
		row, err := json.Marshal(s)
		if err != nil {
			t.Fatalf("summary does not marshal: %v", err)
		}
		back, ok := decodeSummary(row)
		if !ok {
			t.Fatalf("summary does not round-trip through decodeSummary: %q", row)
		}
		if back.Ins != s.Ins || back.Del != s.Del || back.Tokens != s.Tokens ||
			back.Thinking != s.Thinking || back.Reviews != s.Reviews || back.Other != s.Other ||
			back.LinesMeasured != s.LinesMeasured {
			t.Fatalf("totals drifted across write/read: %+v vs %+v", s, back)
		}
	})
}
