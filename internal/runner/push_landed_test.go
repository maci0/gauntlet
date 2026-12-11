// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/gitx"
)

// remoteHoldsHEAD is the lost-response check pushAfterCommit's yolo recovery
// asks before rebasing: a remote tip already at HEAD means the push landed
// and only its response was lost, so rebasing would replay commits the
// remote holds and the trailer strip would amend HEAD away from them. A
// remote behind HEAD, or moved past it, is the ordinary rejection the
// recovery exists for.
func TestPushLandedReadsTheRemoteTipAgainstHEAD(t *testing.T) {
	origin, cloneDir := pushFixture(t)
	repo := gitx.Open(cloneDir)
	ctx := context.Background()
	if err := repo.Push(ctx); err != nil {
		t.Fatalf("seeding the remote: %v", err)
	}
	if landed, err := remoteHoldsHEAD(ctx, repo); err != nil || !landed {
		t.Fatalf("a tip the remote already holds: landed=%v err=%v, want true, nil", landed, err)
	}

	if err := os.WriteFile(filepath.Join(cloneDir, "local.go"), []byte("package local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, cloneDir, "add", "-A")
	runGit(t, cloneDir, "commit", "-qm", "local work")
	if landed, err := remoteHoldsHEAD(ctx, repo); err != nil || landed {
		t.Fatalf("a commit the remote does not hold: landed=%v err=%v, want false, nil", landed, err)
	}

	if err := os.WriteFile(filepath.Join(origin, "upstream.go"), []byte("package upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, origin, "add", "-A")
	runGit(t, origin, "commit", "-qm", "upstream moved")
	if landed, err := remoteHoldsHEAD(ctx, repo); err != nil || landed {
		t.Fatalf("a remote that moved past HEAD: landed=%v err=%v, want false, nil", landed, err)
	}
}

// Loop 0 is the zero-value laneItem's loop, and it is also a real value a
// queue can hold. oldestLocked used 0 as its nothing-seen sentinel, so
// "oldest is loop 0" read as "nothing seen yet": a loop-1 item overwrote
// it, and loop 0's reviews vanished from the handoff a successor continues
// from. Production loops start at 1, so this pins the sentinel against
// every loop value, 0 and negative included, rather than the minted ones.
func TestOldestLockedTreatsLoopZeroAsAValue(t *testing.T) {
	cases := []struct {
		name           string
		running, queue []laneItem
		wantRunning    []string
		wantQueued     []string
	}{
		{"loop zero running, loop one queued",
			[]laneItem{{review: "zero-review", loop: 0}}, []laneItem{{review: "one-review", loop: 1}},
			[]string{"zero-review"}, nil},
		{"loop zero queued behind loop one running",
			[]laneItem{{review: "one-review", loop: 1}}, []laneItem{{review: "zero-review", loop: 0}},
			nil, []string{"zero-review"}},
		{"only loop zero",
			nil, []laneItem{{review: "zero-review", loop: 0}},
			nil, []string{"zero-review"}},
		{"negative loop is oldest",
			[]laneItem{{review: "neg-review", loop: -2}}, []laneItem{{review: "zero-review", loop: 0}},
			[]string{"neg-review"}, nil},
		{"ordinary loops unchanged",
			[]laneItem{{review: "two-review", loop: 2}, {review: "one-review", loop: 1}},
			[]laneItem{{review: "one-queued", loop: 1}, {review: "three-queued", loop: 3}},
			[]string{"one-review"}, []string{"one-queued"}},
		{"empty queue",
			nil, nil, nil, nil},
	}
	for _, c := range cases {
		ro := &rolling{running: c.running, queue: c.queue}
		running, queued := ro.oldestLocked()
		if len(running) != len(c.wantRunning) || len(queued) != len(c.wantQueued) {
			t.Fatalf("%s: oldestLocked = (%v, %v), want (%v, %v)", c.name, running, queued, c.wantRunning, c.wantQueued)
		}
		for i := range running {
			if running[i] != c.wantRunning[i] {
				t.Fatalf("%s: running[%d] = %q, want %q (all: %v)", c.name, i, running[i], c.wantRunning[i], running)
			}
		}
		for i := range queued {
			if queued[i] != c.wantQueued[i] {
				t.Fatalf("%s: queued[%d] = %q, want %q (all: %v)", c.name, i, queued[i], c.wantQueued[i], queued)
			}
		}
	}
}

// nextLoopNo holds the next loop number at math.MaxInt rather than wrapping
// negative, the same saturation queueSeq and stackPass apply: a wrapped
// number would publish a negative Loop, collide lane tags across loops,
// and defeat Run's loops >= MaxLoops stop. Ordinary counts advance by one.
func TestNextLoopNoSaturatesAtMaxInt(t *testing.T) {
	if got := nextLoopNo(0); got != 1 {
		t.Errorf("nextLoopNo(0) = %d, want 1", got)
	}
	if got := nextLoopNo(41); got != 42 {
		t.Errorf("nextLoopNo(41) = %d, want 42", got)
	}
	if got := nextLoopNo(math.MaxInt - 1); got != math.MaxInt {
		t.Errorf("nextLoopNo(MaxInt-1) = %d, want %d", got, math.MaxInt)
	}
	if got := nextLoopNo(math.MaxInt); got != math.MaxInt {
		t.Errorf("nextLoopNo(MaxInt) = %d, want %d (no wrap to MinInt)", got, math.MaxInt)
	}
	r := &Runner{cfg: Config{RunID: "run7"}}
	if tag := r.laneTag(nextLoopNo(math.MaxInt)); !strings.Contains(tag, "-l9223372036854775807") {
		t.Errorf("laneTag at the ceiling = %q, want the MaxInt loop suffix, not a wrapped negative", tag)
	}
}
