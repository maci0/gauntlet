// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"fmt"
	"slices"
	"sync"
	"testing"
)

// Decoder documents that mu serializes Parse and Flush so two goroutines
// feeding one stream cannot tear a held line. Whole (non-fragment) records
// carry no held state, so every concurrent ParseString must return exactly
// its own record's event, once: the concurrent output must equal the
// one-thread output on the same records as a set, and a Flush racing the
// parses must hand over nothing (nothing was ever held). A torn held line
// or a lost update splices or drops a record and breaks the equality.
func TestDecoderConcurrentParseStringMatchesSequential(t *testing.T) {
	const lanes, perLane = 4, 250
	record := func(lane, i int) string {
		return fmt.Sprintf(`{"type":"text","text":"record-%d-%04d","usage":{"output_tokens":%d}}`,
			lane, i, lane*1000+i+1)
	}

	// The one-thread reference: the same records through one Decoder.
	var seq Decoder
	want := make([]Event, 0, lanes*perLane)
	for lane := range lanes {
		for i := range perLane {
			ev, ok := seq.ParseString(record(lane, i))
			if !ok {
				t.Fatalf("sequential ParseString(%d, %d) rejected", lane, i)
			}
			want = append(want, ev)
		}
	}
	if ev := seq.Flush(); ev != (Event{}) {
		t.Fatalf("sequential Flush after whole records = %+v, want empty", ev)
	}

	var dec Decoder
	results := make(chan Event, lanes*perLane)
	flushDone := make(chan struct{})
	var flushWG sync.WaitGroup
	flushWG.Go(func() {
		for {
			select {
			case <-flushDone:
				return
			default:
			}
			if ev := dec.Flush(); ev != (Event{}) {
				t.Errorf("concurrent Flush handed over %+v, want empty (no fragment was held)", ev)
				return
			}
		}
	})
	var wg sync.WaitGroup
	for lane := range lanes {
		wg.Go(func() {
			for i := range perLane {
				ev, ok := dec.ParseString(record(lane, i))
				if !ok {
					t.Errorf("concurrent ParseString(%d, %d) rejected", lane, i)
					return
				}
				results <- ev
			}
		})
	}
	wg.Wait()
	close(flushDone)
	flushWG.Wait()
	close(results)
	if ev := dec.Flush(); ev != (Event{}) {
		t.Fatalf("Flush after whole records = %+v, want empty", ev)
	}

	got := make([]Event, 0, lanes*perLane)
	for ev := range results {
		got = append(got, ev)
	}
	if len(got) != len(want) {
		t.Fatalf("parsed %d records concurrently, want %d (every record exactly once)", len(got), len(want))
	}
	byText := func(events []Event) func(a, b Event) int {
		return func(a, b Event) int {
			if a.Text != b.Text {
				if a.Text < b.Text {
					return -1
				}
				return 1
			}
			return a.Usage.Output - b.Usage.Output
		}
	}
	slices.SortFunc(got, byText(nil))
	slices.SortFunc(want, byText(nil))
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("record %d = %+v, want %+v (records spliced, lost, or duplicated)", i, got[i], want[i])
		}
	}
}
