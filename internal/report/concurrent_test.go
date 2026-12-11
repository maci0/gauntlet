// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// Two Consume goroutines sharing one Reporter, plus Logf from other
// goroutines, must not race on the tag/prefix memo or tear a line.
func TestReporterConcurrentConsumeAndLogf(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out, MultiDir: true}
	ch1 := make(chan runner.Event, 1000)
	ch2 := make(chan runner.Event, 1000)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.Consume(ch1) }()
	go func() { defer wg.Done(); r.Consume(ch2) }()
	for g := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				r.Logf(time.Time{}, "header")
			}
		}()
		_ = g
	}
	for i := range 400 {
		dir := "/repo/a"
		rev := "rev-a"
		if i%2 == 1 {
			dir = "/repo/b"
			rev = "rev-b"
		}
		ch1 <- runner.Event{Kind: runner.EvOutput, Dir: dir, Review: rev, Text: "x"}
		ch2 <- runner.Event{Kind: runner.EvOutput, Dir: dir, Review: rev, Text: "x"}
	}
	close(ch1)
	close(ch2)
	wg.Wait()
	got := out.String()
	if n := strings.Count(got, "header"); n != 400 {
		t.Fatalf("headers = %d, want 400\n%s", n, got)
	}
	// Every output line carries its own review prefix whole: a torn memo
	// would pair rev-a's line with rev-b's prefix or split a line.
	for line := range strings.SplitSeq(got, "\n") {
		if strings.Contains(line, "rev-a") && strings.Contains(line, "rev-b") {
			t.Fatalf("mixed prefixes in line: %q", line)
		}
	}
}
