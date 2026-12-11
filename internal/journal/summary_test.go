// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package journal

import (
	"testing"
	"time"
)

// A row written before timeouts was its own field counted deadlines inside
// failed and carries no key to say so. decodeSummary is the one place that
// reads an index line, and it has to mark that row: a reader that added the
// new field on top of the old failed count would count each deadline twice,
// and one that trusted a zero timeouts would report a deadline as an agent
// failure. A row this build writes names the count, zero included, and is
// not marked.
func TestDecodeSummaryMarksARowThatFoldedTimeouts(t *testing.T) {
	old := []byte(`{"run_id":"20260101T000000Z-abcd","reviews":2,"ok":1,"failed":1}`)
	got, ok := decodeSummary(old)
	if !ok {
		t.Fatal("an old row did not decode")
	}
	if !got.Folded || got.Timeouts != 0 || got.Failed != 1 {
		t.Fatalf("old row read as split: %+v", got)
	}
	if n, known := got.TimeoutsCounted(); known || n != 0 {
		t.Fatalf("TimeoutsCounted = %d, %t, want 0, false", n, known)
	}

	fresh := []byte(`{"run_id":"20260101T000000Z-abcd","reviews":2,"ok":1,"failed":0,"timeouts":1}`)
	got, ok = decodeSummary(fresh)
	if !ok {
		t.Fatal("a fresh row did not decode")
	}
	if got.Folded || got.Timeouts != 1 || got.Failed != 0 {
		t.Fatalf("fresh row read as folded: %+v", got)
	}
	if n, known := got.TimeoutsCounted(); !known || n != 1 {
		t.Fatalf("TimeoutsCounted = %d, %t, want 1, true", n, known)
	}

	// Zero is a count, not an absence: a run that passed everything still
	// names the field, and must not be read as a row that hid its deadlines.
	none := []byte(`{"run_id":"20260101T000000Z-abcd","reviews":1,"ok":1,"failed":0,"timeouts":0}`)
	got, ok = decodeSummary(none)
	if !ok || got.Folded {
		t.Fatalf("a row that recorded no timeouts was marked folded: %+v", got)
	}
	// A folded row stays folded when an argument names the field: the
	// key's presence is a property of the object, not of any string in it.
	worded := []byte(`{"run_id":"20260101T000000Z-abcd","reviews":2,"ok":1,"failed":1,"args":["--flag","timeouts"]}`)
	got, ok = decodeSummary(worded)
	if !ok || !got.Folded {
		t.Fatalf("a folded row naming timeouts in its args was read as split: %+v", got)
	}
	if _, ok = decodeSummary([]byte(`{"run_id":`)); ok {
		t.Fatal("a torn line decoded")
	}

	// Counts are tallies the writer floors at zero, so a negative in a
	// persisted row is corruption, not a measurement: every count reads
	// back at zero, and a negative exit code reads as unknown rather
	// than clamped to the success code zero.
	neg := []byte(`{"run_id":"20260101T000000Z-abcd","reviews":-2,"ok":-1,"failed":-3,"timeouts":-1,"ins":-5,"del":-6,"tokens":-7,"thinking":-8,"exit_code":-9}`)
	got, ok = decodeSummary(neg)
	if !ok {
		t.Fatal("a row with negative counts did not decode")
	}
	if got.Reviews != 0 || got.OK != 0 || got.Failed != 0 || got.Timeouts != 0 ||
		got.Ins != 0 || got.Del != 0 || got.Tokens != 0 || got.Thinking != 0 {
		t.Fatalf("negative counts trusted: %+v", got)
	}
	if got.ExitCode != nil {
		t.Fatalf("negative exit code read as %d, want unknown", *got.ExitCode)
	}
	if got.Folded {
		t.Fatal("a row naming timeouts was marked folded")
	}

	// The presence scan walks values, so a nested object key and an
	// escaped quote inside a string answer for nothing either: only a
	// key at the top level of the row counts.
	nested := []byte(`{"run_id":"20260101T000000Z-abcd","failed":1,"path":"a\"timeouts\":0","args":["{\"timeouts\":0}"]}`)
	got, ok = decodeSummary(nested)
	if !ok || !got.Folded {
		t.Fatalf("a row naming timeouts only nested or escaped was read as split: %+v", got)
	}
	// Spacing and a real key after a nested value still count.
	spaced := []byte("{ \"run_id\" : \"20260101T000000Z-abcd\", \"args\" : [\"x\"], \"timeouts\" : 2 }")
	got, ok = decodeSummary(spaced)
	if !ok || got.Folded || got.Timeouts != 2 {
		t.Fatalf("a spaced row with a real timeouts key was read as folded: %+v", got)
	}
}

// A negative keep covers nothing, like zero: Prune refuses it at its own
// boundary, but trimQuarantine must not slice held[negative:] and panic on
// the way to evicting every quarantined run.
func TestTrimQuarantineNegativeKeepEvictsAll(t *testing.T) {
	t.Setenv("GAUNTLET_HOME", t.TempDir())
	record(t, "20260825T090000Z-0001", time.Date(2026, 8, 25, 9, 0, 0, 0, time.UTC))
	record(t, "20260825T100000Z-0002", time.Date(2026, 8, 25, 10, 0, 0, 0, time.UTC))
	if _, err := Prune(1); err != nil {
		t.Fatal(err)
	}
	evicted, err := trimQuarantine(-1)
	if err != nil {
		t.Fatal(err)
	}
	if evicted != 1 {
		t.Errorf("trimQuarantine(-1) evicted %d, want the one quarantined run", evicted)
	}
	if held, err := Quarantined(); err != nil || len(held) != 0 {
		t.Errorf("quarantine after trimQuarantine(-1) = %v, %v; want empty", held, err)
	}
}
