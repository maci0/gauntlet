// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
)

// Two goroutines sharing one Normalizer must not tear pendCount: Push
// serializes, so concurrent pushes neither race nor lose the collapse count.
func TestNormalizerConcurrentPush(t *testing.T) {
	n := New(Config{})
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 250 {
				n.Push("same line")
				n.Push("other line")
			}
		})
	}
	wg.Wait()
	out := n.Flush()
	if len(out) > 1 {
		t.Fatalf("Flush emitted %d lines, want at most 1 pending: %v", len(out), texts(out))
	}
}

// Every concurrent Push must be applied exactly once: the serialized order
// decides how many runs the duplicates collapse into, so the run shape is
// not asserted, but the Repeat counts over every emitted line (Push returns
// and Flush) must sum to the pushes per text. A torn pendCount loses or
// double-counts a push and breaks the sum.
func TestNormalizerConcurrentPushCountsEveryLine(t *testing.T) {
	n := New(Config{})
	const lanes, perLane = 4, 250
	var mu sync.Mutex
	var emitted []Line
	collect := func(lines []Line) {
		mu.Lock()
		emitted = append(emitted, lines...)
		mu.Unlock()
	}
	var wg sync.WaitGroup
	for range lanes {
		wg.Go(func() {
			for range perLane {
				collect(n.Push("same line"))
				collect(n.Push("other line"))
			}
		})
	}
	wg.Wait()
	collect(n.Flush())

	got := map[string]int{}
	for _, l := range emitted {
		if l.Repeat < 1 {
			t.Fatalf("emitted line has Repeat %d, want >= 1: %+v", l.Repeat, l)
		}
		got[l.Text] += l.Repeat
	}
	want := map[string]int{"same line": lanes * perLane, "other line": lanes * perLane}
	if len(got) != len(want) {
		t.Fatalf("emitted texts = %v, want every push counted under %v", got, want)
	}
	for text, w := range want {
		if got[text] != w {
			t.Errorf("pushes of %q counted %d times, want %d (lost or duplicated under concurrency)", text, got[text], w)
		}
	}
}

// lockedBuffer is a dst safe for the race detector to read only after the
// writers join; the mutex keeps the test's own buffer out of the verdict.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// DisplayWriter documents that mu serializes Write and Flush so two
// goroutines copying one stream into one writer cannot interleave held
// appends and lose or duplicate bytes. Each Write here is one whole line,
// so the concurrent output must be exactly the sequential output as a set:
// every line intact and present once, no spliced neighbours, no blank
// line where a newline write landed alone.
func TestDisplayWriterConcurrentWholeLines(t *testing.T) {
	var dst lockedBuffer
	w := NewDisplayWriter(&dst)
	const lanes, perLane = 4, 250
	want := make([]string, 0, lanes*perLane)
	for lane := range lanes {
		for i := range perLane {
			want = append(want, fmt.Sprintf("lane-%d-line-%04d-%s", lane, i, strings.Repeat("x", 64)))
		}
	}
	var wg sync.WaitGroup
	for lane := range lanes {
		wg.Go(func() {
			for i := range perLane {
				line := fmt.Sprintf("lane-%d-line-%04d-%s\n", lane, i, strings.Repeat("x", 64))
				if n, err := w.Write([]byte(line)); err != nil || n != len(line) {
					t.Errorf("Write = %d, %v, want %d, nil", n, err, len(line))
					return
				}
			}
		})
	}
	wg.Wait()
	if err := w.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	gotText := dst.String()
	if !strings.HasSuffix(gotText, "\n") {
		t.Fatalf("output does not end in a newline: %q", gotText[len(gotText)-min(len(gotText), 40):])
	}
	got := strings.Split(strings.TrimSuffix(gotText, "\n"), "\n")
	if len(got) != len(want) {
		t.Fatalf("wrote %d lines, output has %d (lost, duplicated, or spliced): first mismatched output line kept below", len(want), len(got))
	}
	slices.Sort(got)
	slices.Sort(want)
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("output line %d = %q, want %q (lines interleaved or lost)", i, got[i], want[i])
		}
	}
}
