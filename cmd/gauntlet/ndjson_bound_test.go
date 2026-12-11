// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// A producer streaming one endless line with no newline must not grow
// ndjsonText.buf without bound: past ndjsonPendingMax the oldest chunk is
// emitted as one JSON text object and the remainder is kept.
func TestNdjsonTextBoundsPendingLine(t *testing.T) {
	var out bytes.Buffer
	n := &ndjsonText{dst: &out}
	chunk := strings.Repeat("x", ndjsonPendingMax+100)
	if _, err := n.Write([]byte(chunk)); err != nil {
		t.Fatal(err)
	}
	if len(n.buf) > ndjsonPendingMax {
		t.Fatalf("pending = %d bytes, want <= %d", len(n.buf), ndjsonPendingMax)
	}
	if len(n.buf) != 100 {
		t.Fatalf("pending = %d bytes, want 100 held back", len(n.buf))
	}
	// First emitted object carries ndjsonPendingMax x's.
	line := out.String()
	nl := strings.IndexByte(line, '\n')
	if nl < 0 {
		t.Fatalf("no emitted line in %q", line)
	}
	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(line[:nl]), &obj); err != nil {
		t.Fatal(err)
	}
	if len(obj.Text) != ndjsonPendingMax {
		t.Fatalf("emitted text = %d bytes, want %d", len(obj.Text), ndjsonPendingMax)
	}
	// Flush emits the held tail.
	if err := n.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(n.buf) != 0 {
		t.Fatalf("pending after flush = %d, want 0", len(n.buf))
	}
}

// TestNdjsonTextSplitWritesMatchOneShot: a line split across writes emits
// the same records as the same bytes in one write, and a final unterminated
// tail Flush emits. The writer resumes its newline scan where the last
// Write stopped; a stale resume offset would swallow a newline, and this
// is the byte-for-byte pin for that. A line crossing the pending cap is
// covered by TestNdjsonTextBoundsPendingLine alone: the cap emits at
// whatever write crosses it, so chunk boundaries legitimately change
// where the drained chunks fall.
func TestNdjsonTextSplitWritesMatchOneShot(t *testing.T) {
	long := strings.Repeat("y", 100000)
	input := "first line\n\nsecond\tline\r\n" + long + "\nthird-no-newline"
	var want bytes.Buffer
	one := &ndjsonText{dst: &want}
	if _, err := one.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}
	if err := one.Flush(); err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	split := ndjsonText{dst: &got}
	for _, chunk := range []string{
		"first li", "ne\n\nsecond\tli", "ne\r\n",
		long[:50000], long[50000:99999],
		long[99999:], "\nthird-no-", "newline",
	} {
		if _, err := split.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if err := split.Flush(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		gb, wb := got.Bytes(), want.Bytes()
		d := 0
		for d < len(gb) && d < len(wb) && gb[d] == wb[d] {
			d++
		}
		t.Fatalf("split writes differ from one-shot at byte %d (got %d bytes, want %d bytes)", d, len(gb), len(wb))
	}
}
