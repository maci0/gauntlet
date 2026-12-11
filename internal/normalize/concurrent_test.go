// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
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
