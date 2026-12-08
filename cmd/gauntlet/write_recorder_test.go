// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"io"
	"testing"
)

// The recorder keeps the first write failure so the run's tail can name
// it once: a reporter that writes unchecked line by line has no other
// signal that its destination died mid-run.
func TestWriteRecorderKeepsFirstFailure(t *testing.T) {
	dead := &failWriter{remaining: 0}
	w := &writeRecorder{W: dead}
	if _, err := w.Write([]byte("line\n")); err == nil {
		t.Fatal("a write to a dead writer reported no error")
	}
	if w.Err == nil {
		t.Fatal("the recorder kept no failure")
	}
	// A later failure does not replace the first, and bytes still reach a
	// live writer underneath.
	var buf bytes.Buffer
	live := &writeRecorder{W: &buf}
	if _, err := live.Write([]byte("ok\n")); err != nil {
		t.Fatalf("a live write failed: %v", err)
	}
	if live.Err != nil || buf.String() != "ok\n" {
		t.Fatalf("live recorder: err %v, wrote %q", live.Err, buf.String())
	}
	if _, err := io.WriteString(w, "again\n"); err == nil {
		t.Fatal("a repeated write to a dead writer reported no error")
	}
}
