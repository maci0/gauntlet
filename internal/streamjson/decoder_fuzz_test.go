// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"strings"
	"testing"
)

// FuzzDecoderStream drives the stateful Decoder the runner feeds one line at
// a time. FuzzParse pins the stateless Parse beneath it; this pins the held
// fragments across records: a rejected record contributes nothing, Flush
// hands over the held remainder exactly once, and the same stream into a
// fresh decoder emits the same events.
func FuzzDecoderStream(f *testing.F) {
	seeds := []string{
		streamDelta("text_start", "") + "\n" +
			streamDelta("text_delta", "first line\n") + "\n" +
			streamDelta("text_delta", "second line") + "\n" +
			streamDelta("text_delta", "\n") + "\n" +
			streamDelta("text_end", ""),
		streamDelta("reasoning_delta", "Earlier.\n") + "\n" +
			streamDelta("reasoning_delta", "The") + "\n" +
			streamDelta("text_delta", "The file compiles."),
		streamDelta("text_delta", "RESULT: no line break"),
		`{"type":"assistant","message":{"content":[{"type":"text","text":"RESULT: done"}]}}`,
		"not json\n" + `{"broken": `,
		"",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		drive := func() ([]Event, Event) {
			var d Decoder
			var events []Event
			for _, line := range strings.Split(string(data), "\n") {
				ev, ok := d.Parse([]byte(line))
				if _, pok := Parse([]byte(line)); !pok {
					if ok || ev != (Event{}) {
						t.Fatalf("rejected record %q emitted %+v (ok=%v)", line, ev, ok)
					}
					continue
				}
				events = append(events, ev)
			}
			return events, d.Flush()
		}
		events, flushed := drive()
		events2, flushed2 := drive()
		if len(events) != len(events2) || flushed != flushed2 {
			t.Fatalf("decoder is not deterministic for %q", data)
		}
		for i := range events {
			if events[i] != events2[i] {
				t.Fatalf("decoder is not deterministic for %q at record %d", data, i)
			}
		}
		// A second Flush hands over nothing.
		var d Decoder
		for _, line := range strings.Split(string(data), "\n") {
			d.Parse([]byte(line))
		}
		if again := d.Flush(); again != flushed {
			t.Fatalf("fresh decoder flush %q differs: %+v vs %+v", data, again, flushed)
		}
		if twice := d.Flush(); twice != (Event{}) {
			t.Fatalf("second Flush = %+v, want nothing (input %q)", twice, data)
		}
		if flushed.Text != "" && strings.Contains(flushed.Text, "\n\n") {
			t.Fatalf("Flush joined held lines with a blank line: %q", flushed.Text)
		}
	})
}
