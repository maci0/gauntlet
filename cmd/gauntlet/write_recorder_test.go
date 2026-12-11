// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bytes"
	"errors"
	"io"
	"testing"
)

var (
	errFirstBoom  = errors.New("first boom")
	errSecondBoom = errors.New("second boom")
)

// seqFailWriter fails each Write with the next error in errs, so a recorder
// that replaced its first failure with a later one is distinguishable by
// identity; failWriter's single io.ErrClosedPipe cannot show that.
type seqFailWriter struct {
	errs []error
	i    int
}

func (w *seqFailWriter) Write(p []byte) (int, error) {
	err := w.errs[min(w.i, len(w.errs)-1)]
	w.i++
	return 0, err
}

// The recorder keeps the first write failure so the run's tail can name
// it once: a reporter that writes unchecked line by line has no other
// signal that its destination died mid-run.
func TestWriteRecorderKeepsFirstFailure(t *testing.T) {
	dead := &failWriter{remaining: 0}
	w := &writeRecorder{W: dead}
	if _, err := w.Write([]byte("line\n")); err == nil {
		t.Fatal("a write to a dead writer reported no error")
	}
	if w.firstErr() == nil {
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
	// The comment above promises the later failure does not replace the
	// first; without this identity check a recorder that overwrote Err
	// on every failure would pass both checks above while naming the
	// wrong (second) failure at the run's tail. failWriter always
	// returns io.ErrClosedPipe, so identity alone cannot distinguish
	// first from second here: swap in a writer failing with a distinct
	// error and require the recorded first error to survive it.
	second := &writeRecorder{W: &seqFailWriter{errs: []error{errFirstBoom, errSecondBoom}}}
	if _, err := second.Write([]byte("one\n")); err == nil {
		t.Fatal("first distinct failure reported no error")
	}
	if _, err := second.Write([]byte("two\n")); err == nil {
		t.Fatal("second distinct failure reported no error")
	}
	if got := second.firstErr(); got != errFirstBoom {
		t.Fatalf("recorder kept %v after two failures, want the first %v", got, errFirstBoom)
	}
}
