// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gauntlethome

import (
	"fmt"
	"testing"
	"time"
)

// sweepDue's cap branch (sweepSeenMax=64) evicts the oldest marker when a
// new dir+prefix arrives at a full map, bounding growth for callers handing
// distinct dirs per write. No existing test fills the map: a regression
// that dropped the eviction (unbounded growth) or evicted the newest/right
// one (the just-armed throttle re-arms every write) passed silently.
// Isolate this test: save/restore the global throttle map so its 65 entries
// do not leak into sibling tests sharing dir strings.
func TestSweepDueEvictsTheOldestMarkerAtTheCap(t *testing.T) {
	sweepSeen.Lock()
	saved := sweepSeen.last
	sweepSeen.last = make(map[string]time.Time)
	sweepSeen.Unlock()
	defer func() {
		sweepSeen.Lock()
		sweepSeen.last = saved
		sweepSeen.Unlock()
	}()

	base := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	// Fill exactly to the cap with strictly increasing markers: dir-00 is
	// the oldest, dir-63 the newest.
	for i := range sweepSeenMax {
		dir := fmt.Sprintf("/sweepcap-%02d", i)
		if !sweepDue(dir, ".p-", base.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("filling entry %d (%s) was not due", i, dir)
		}
	}
	sweepSeen.Lock()
	if len(sweepSeen.last) != sweepSeenMax {
		t.Fatalf("after filling: %d markers, want the cap %d", len(sweepSeen.last), sweepSeenMax)
	}
	sweepSeen.Unlock()

	// One new distinct pair at-cap: due, map stays at the cap, and the
	// oldest (dir-00, base) is the eviction victim.
	if !sweepDue("/sweepcap-new", ".p-", base.Add(time.Hour)) {
		t.Fatal("a new pair at the cap was not due")
	}
	sweepSeen.Lock()
	got := make(map[string]time.Time, len(sweepSeen.last))
	for k, v := range sweepSeen.last {
		got[k] = v
	}
	sweepSeen.Unlock()
	if len(got) != sweepSeenMax {
		t.Errorf("after eviction: %d markers, want the cap %d (unbounded growth)", len(got), sweepSeenMax)
	}
	if _, ok := got["/sweepcap-00\x00.p-"]; ok {
		t.Error("the oldest marker survived; eviction dropped the wrong entry (or none)")
	}
	newest := fmt.Sprintf("/sweepcap-%02d", sweepSeenMax-1) + "\x00.p-"
	if _, ok := got[newest]; !ok {
		t.Errorf("the newest marker was evicted instead of the oldest; markers now %v", got)
	}
	if _, ok := got["/sweepcap-new\x00.p-"]; !ok {
		t.Errorf("the new marker was not recorded; markers now %v", got)
	}

	// Behavioral consequence: the evicted dir-00 re-arms (due now even
	// inside the interval), while a surviving dir-01 is still throttled
	// inside its interval and the just-added pair is throttled too.
	if !sweepDue("/sweepcap-00", ".p-", base.Add(2*time.Second)) {
		t.Error("evicted oldest marker did not re-arm as due")
	}
	if sweepDue(fmt.Sprintf("/sweepcap-%02d", sweepSeenMax-1), ".p-", base.Add(time.Duration(sweepSeenMax)*time.Second)) {
		t.Error("surviving newest marker lost its throttle inside the interval")
	}
	// Re-adding dir-00 evicted the then-oldest survivor; size is still capped.
	sweepSeen.Lock()
	n := len(sweepSeen.last)
	sweepSeen.Unlock()
	if n != sweepSeenMax {
		t.Errorf("after re-adding the evicted pair: %d markers, want cap %d", n, sweepSeenMax)
	}
}
