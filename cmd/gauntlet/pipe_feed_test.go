// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"io"
	"strings"
	"testing"
	"time"
)

// A JSON show-prompt whose write fails already reported that failure: its
// prose line and the envelope naming it. The deferred feed flush must not
// add a second, different sentence for the same dead pipe.
func TestShowPromptJSONWriteFailureIsReportedOnce(t *testing.T) {
	set := promptPair(t)
	opts := &options{showPrompt: "sec", timeout: 30 * time.Minute}
	dead := &failWriter{remaining: 0}
	feed := &ndjsonText{dst: dead}
	resetExit()
	exitState.json = true
	code, diagnostic := captureStderrFor(t, func() int {
		c := cmdShowPrompt(feed, set, opts)
		if err := feed.Flush(); err != nil && lastFailExit() == "" {
			t.Errorf("flush after a reported write failure must stay silent, got %v", err)
		}
		writeExitEnvelope(c)
		return c
	})
	if code != exitFail {
		t.Fatalf("exit %d, want %d", code, exitFail)
	}
	note := diagnostic.String()
	if strings.Count(note, "cannot write the prompt: "+io.ErrClosedPipe.Error()) != 2 {
		t.Fatalf("the write failure belongs once in prose and once in the envelope, got %q", note)
	}
	if strings.Contains(note, "cannot write JSON output") {
		t.Fatalf("no second prose line for the same failure, got %q", note)
	}
	if _, ok := set.Get("sec-review"); !ok {
		t.Fatal("fixture missing")
	}
}
