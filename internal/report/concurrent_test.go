// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"bytes"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

// Two Consume goroutines sharing one Reporter, plus Logf from other
// goroutines, must not race on the prefix memo or tear a line.
//
// --jobs lanes interleave their output lines on one Reporter, so two
// directories and reviews alternate per line. The prefix memo must
// hold a slot per key, not a single last slot that misses on every
// alternation, and the bytes must match the one-key-at-a-time form.
func TestReporterMemoSurvivesLaneInterleave(t *testing.T) {
	render := func(alternate bool) (string, *Reporter) {
		var out bytes.Buffer
		r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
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
	if len(r.prefixes) != 2 {
		t.Fatalf("memo holds %d prefixes, want one slot per alternating key", len(r.prefixes))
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
	r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
	ch1 := make(chan runner.Event, 1000)
	ch2 := make(chan runner.Event, 1000)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.Consume(ch1) }()
	go func() { defer wg.Done(); r.Consume(ch2) }()
	for range 4 {
		wg.Go(func() {
			for range 100 {
				r.Logf(time.Time{}, "header")
			}
		})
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
	// Every one of the 800 EvOutput events (400 per lane, alternating
	// directories) must survive both Consume goroutines whole: a memo or
	// lock fault that drops, duplicates, or merges lines reads clean
	// against the prefix check below, which only inspects lines the test
	// can still see. Count each lane's tagged line exactly, as the
	// sequential interchange test does for its own form.
	if n := strings.Count(got, "[a] rev-a │ x\n"); n != 400 {
		t.Fatalf("rev-a lines = %d, want 400 (one per event per Consume goroutine):\n%s", n, got)
	}
	if n := strings.Count(got, "[b] rev-b │ x\n"); n != 400 {
		t.Fatalf("rev-b lines = %d, want 400 (one per event per Consume goroutine):\n%s", n, got)
	}
	// Every output line carries its own review prefix whole: a torn memo
	// would pair rev-a's line with rev-b's prefix or split a line.
	for line := range strings.SplitSeq(got, "\n") {
		if strings.Contains(line, "rev-a") && strings.Contains(line, "rev-b") {
			t.Fatalf("mixed prefixes in line: %q", line)
		}
	}
}

// TestReporterMemoEvictionRecomputesByteExact pins the bound past
// prefixMemoMax keys: lanes naming more than sixteen directories and
// reviews cycle keys through the bounded memo, and a miss after eviction must
// recompute the same bytes the one-thread (unmemoized) form writes. Hits
// renew the entry, so eviction follows least recent use, not insertion.
func TestReporterMemoEvictionRecomputesByteExact(t *testing.T) {
	var out bytes.Buffer
	r := &Reporter{Out: &out, Dirs: []string{"/repo/a", "/repo/b"}}
	send := func(i int) {
		letter := string(rune('a' + i))
		r.handle(runner.Event{Kind: runner.EvOutput, Dir: "/repo/d" + letter, Review: "rev-" + letter, Text: "x"})
	}
	expected := func(i int) string {
		letter := string(rune('a' + i))
		return "[d" + letter + "] rev-" + letter + " │ x\n"
	}
	for i := range 20 {
		send(i)
	}
	if len(r.prefixes) != prefixMemoMax {
		t.Fatalf("memo holds %d prefixes past the bound, want %d", len(r.prefixes), prefixMemoMax)
	}
	// The first twenty fill sixteen slots (e..t). A hit on e renews it,
	// so the next new key u evicts f, the least recently used survivor.
	memoized := func(i int) bool {
		review := "rev-" + string(rune('a'+i))
		return slices.ContainsFunc(r.prefixes, func(p linePrefix) bool { return p.review == review })
	}
	send(4)
	send(20)
	if memoized(5) {
		t.Fatal("least recently used key df survived, want it evicted for u")
	}
	if !memoized(4) {
		t.Fatal("renewed key de was evicted, want only the least recently used key evicted")
	}
	// Key a was evicted by the first fill; asking again recomputes it.
	send(0)
	if !memoized(0) {
		t.Fatal("evicted key da was not recomputed and re-memoized")
	}
	want := map[string]int{}
	for i := range 20 {
		want[expected(i)]++
	}
	want[expected(4)]++
	want[expected(20)]++
	want[expected(0)]++
	for line := range strings.SplitSeq(out.String(), "\n") {
		if line == "" {
			continue
		}
		if want[line+"\n"] == 0 {
			t.Fatalf("line %q is not the byte-exact recomputation for its key", line+"\n")
		}
		want[line+"\n"]--
	}
	for line, n := range want {
		if n != 0 {
			t.Fatalf("expected line %q still owed %d copies", line, n)
		}
	}
}
