// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

// FuzzDecodeSummary drives decodeSummary on one index line, the reader
// Recent and the listing run over rows a killed process or a newer build
// wrote. FuzzParseTail covers the tail contract and FuzzSummarizeTotals the
// rebuild; neither pins the two things decodeSummary alone decides: whether
// a row predates the timeouts field (Folded) and whether clampCounts
// leaves every count inside the bounds the display trusts. The oracle for
// Folded is an independent top-level decode into a key map: the answer must
// agree with what the object actually carries, nested "timeouts" keys and
// escaped quotes in values included, or a modern row reads as folded and
// its deadline count vanishes from the listing.
func FuzzDecodeSummary(f *testing.F) {
	seeds := []string{
		`{"run_id":"r","timeouts":2,"failed":1}`,
		`{"run_id":"r","failed":1}`,
		`{"run_id":"r","dir":{"timeouts":9},"failed":1}`,
		`{"run_id":"r\"timeout\",\"timeouts\":2}`,
		`{"run_id":"r","note":"\"timeouts\":5","timeouts":1}`,
		`{"reviews":-3,"ok":-1,"timeouts":-2,"thinking":9,"tokens":4,"exit_code":-1}`,
		`{"elapsed_s":1e999,"timeouts":0}`,
		`{"timeouts":0}`,
		`{"a":[1,{"timeouts":3}],"timeouts":2}`,
		`{"run_id":"r","timeouts":2,"timeouts":7}`,
		`{}`, ``, `not json`, `{"timeouts":`, `[1,2,3]`, `null`,
		strings.Repeat(`{"x":`, 60) + strings.Repeat(`}`, 60),
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		s, ok := decodeSummary(data)
		// Acceptance matches the standard decoder plus the primary-key
		// constraint: what encoding/json refuses, decodeSummary skips;
		// what it accepts but names no run_id, decodeSummary refuses as
		// the writers do; every other accepted row reads.
		var probe Summary
		stdErr := json.Unmarshal(data, &probe)
		wantOK := stdErr == nil && probe.RunID != ""
		if ok != wantOK {
			t.Fatalf("decodeSummary(%q) ok=%v, want %v (json err=%v, run_id=%q)", data, ok, wantOK, stdErr, probe.RunID)
		}
		if !ok {
			return
		}
		// Independent oracle for Folded: decode the object into a key map and
		// ask it directly, so a nested key or one spelled inside a string
		// never counts. encoding/json matches keys in any case, which the map
		// does not, and a null is no count, so neither is compared.
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(data, &keys); err != nil {
			t.Fatal(err)
		}
		_, topLevel := keys["timeouts"]
		decided := !probe.Folded
		for k, v := range keys {
			if strings.EqualFold(k, "timeouts") && (k != "timeouts" || string(v) == "null") {
				decided = false
			}
		}
		if decided && s.Folded == topLevel {
			t.Fatalf("Folded=%v for %q, top-level timeouts present=%v", s.Folded, data, topLevel)
		}
		// clampCounts bounds: no negative survives, thinking never
		// exceeds tokens, and Reviews is exactly the saturating sum of
		// its buckets, recomputed here.
		for name, n := range map[string]int{
			"Loops": s.Loops, "Reviews": s.Reviews, "OK": s.OK, "Failed": s.Failed,
			"Timeouts": s.Timeouts, "Skipped": s.Skipped, "Conflicts": s.Conflicts,
			"Interrupted": s.Interrupted, "Other": s.Other,
			"Ins": s.Ins, "Del": s.Del, "Tokens": s.Tokens, "Thinking": s.Thinking,
		} {
			if n < 0 {
				t.Fatalf("%s=%d survived clamping for %q", name, n, data)
			}
		}
		if s.Thinking > s.Tokens {
			t.Fatalf("Thinking %d exceeds Tokens %d for %q", s.Thinking, s.Tokens, data)
		}
		if s.ExitCode != nil && *s.ExitCode < 0 {
			t.Fatalf("negative ExitCode %d survived for %q", *s.ExitCode, data)
		}
		bucketed := 0
		for _, n := range []int{s.OK, s.Failed, s.Timeouts, s.Skipped, s.Conflicts, s.Interrupted, s.Other} {
			if n > 0 {
				if bucketed > math.MaxInt-n {
					bucketed = math.MaxInt
				} else {
					bucketed += n
				}
			}
		}
		if s.Reviews != bucketed {
			t.Fatalf("Reviews %d, buckets sum %d for %q: %+v", s.Reviews, bucketed, data, s)
		}
		// String fields survive the decode unchanged (clamping touches
		// counts only), and a rewrite of the clamped row reads back
		// identical: the row writeIndex copies forward is the row this
		// reader saw, or a corrupt row repairs itself differently on
		// every pass.
		if s.RunID != probe.RunID || s.Path != probe.Path || s.Version != probe.Version ||
			!reflect.DeepEqual(s.Dirs, probe.Dirs) || !reflect.DeepEqual(s.Agents, probe.Agents) {
			t.Fatalf("fields drifted for %q: %+v vs %+v", data, s, probe)
		}
		row, err := marshalIndexLine(s)
		if err != nil {
			t.Fatalf("clamped summary does not marshal: %v", err)
		}
		back, ok := decodeSummary(row)
		if !ok {
			t.Fatalf("clamped summary does not round-trip: %q", row)
		}
		if !reflect.DeepEqual(back, s) {
			t.Fatalf("round trip drifted for %q: %+v vs %+v (%q)", data, back, s, row)
		}
	})
}
