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
