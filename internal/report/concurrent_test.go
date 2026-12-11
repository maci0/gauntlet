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
//
// --jobs lanes interleave their output lines on one Reporter, so two
// directories and reviews alternate per line. The tag/prefix memo must
// hold a slot per key, not a single last slot that misses on every
// alternation, and the bytes must match the one-key-at-a-time form.
func TestReporterMemoSurvivesLaneInterleave(t *testing.T) {
	render := func(alternate bool) (string, *Reporter) {
		var out bytes.Buffer
		r := &Reporter{Out: &out, MultiDir: true}
		evs := []runner.Event{
			{Kind: runner.EvOutput, Dir: "/repo/a", Review: "rev-a", Text: "x"},
			{Kind: runner.EvOutput, Dir: "/repo/b", Review: "rev-b", Text: "y"},
		}
		if alternate {
			for range 50 {
				for _, ev := range evs {
					r.handle(ev)
				}
			}
		} else {
			for range 50 {
				r.handle(evs[0])
			}
			for range 50 {
				r.handle(evs[1])
			}
		}
		return out.String(), r
	}
	alt, r := render(true)
	seq, _ := render(false)
	if len(r.tags) != 2 || len(r.prefixes) != 2 {
		t.Fatalf("memo holds %d tags, %d prefixes, want one slot per alternating key", len(r.tags), len(r.prefixes))
	}
	if got := strings.Count(alt, "rev-a │ x\n"); got != 50 {
		t.Fatalf("rev-a lines = %d, want 50:\n%s", got, alt)
	}
	if got := strings.Count(alt, "[b] rev-b │ y\n"); got != 50 {
		t.Fatalf("rev-b lines = %d, want 50:\n%s", got, alt)
	}
	sortLines := func(s string) string {
		ls := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
		for i := range ls {
			for j := i + 1; j < len(ls); j++ {
				if ls[j] < ls[i] {
					ls[i], ls[j] = ls[j], ls[i]
				}
			}
		}
		return strings.Join(ls, "\n")
	}
	if sortLines(alt) != sortLines(seq) {
		t.Fatalf("interleaved output differs from sequential:\nalt:\n%s\nseq:\n%s", alt, seq)
	}
}

func TestReporterConcurrentConsumeAndLogf(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out, MultiDir: true}
	ch1 := make(chan runner.Event, 1000)
	ch2 := make(chan runner.Event, 1000)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.Consume(ch1) }()
	go func() { defer wg.Done(); r.Consume(ch2) }()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 100 {
				r.Logf(time.Time{}, "header")
			}
		}()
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
