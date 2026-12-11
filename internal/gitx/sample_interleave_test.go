// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestConcurrentSamplesKeepTheirOwnArtifactSets pins the fork-join in
// Sample under interleaved callers with different own-artifact sets: the
// two git queries run on goroutines while the caller holds the repo lock,
// and a sample cached or answered under another caller's set would report
// that set's number. Sequential samples under each set are the reference;
// every concurrent result must equal its own set's sequential result, and
// the batch must contain exactly one result per caller, so a dropped or
// doubled query fails instead of passing as a plausible count.
func TestConcurrentSamplesKeepTheirOwnArtifactSets(t *testing.T) {
	r := newRepo(t)
	ctx := context.Background()
	owned := filepath.Join(r.Dir, "owned.txt")
	kept := filepath.Join(r.Dir, "kept.txt")
	for p, body := range map[string]string{
		owned: "a\nb\nc\n",
		kept:  "x\ny\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	realOwned, err := filepath.EvalSymlinks(owned)
	if err != nil {
		t.Fatal(err)
	}
	wantAll, ok := r.Sample(ctx, nil)
	if !ok || wantAll.Ins != 5 {
		t.Fatalf("sequential sample (no own set) = %+v ok=%v, want 5 insertions", wantAll, ok)
	}
	wantOwned, ok := r.Sample(ctx, map[string]bool{realOwned: true})
	if !ok || wantOwned.Ins != 2 {
		t.Fatalf("sequential sample (owned excluded) = %+v ok=%v, want 2 insertions", wantOwned, ok)
	}

	const callers = 8
	for batch := range 3 {
		own := map[string]bool{realOwned: true}
		r.Invalidate()
		type result struct {
			excluded bool
			st       Stats
			ok       bool
		}
		results := make(chan result, callers)
		var wg sync.WaitGroup
		for i := range callers {
			excluded := i%2 == 0
			wg.Go(func() {
				var st Stats
				var ok bool
				if excluded {
					st, ok = r.Sample(ctx, own)
				} else {
					st, ok = r.Sample(ctx, nil)
				}
				results <- result{excluded: excluded, st: st, ok: ok}
			})
		}
		wg.Wait()
		close(results)
		seen := 0
		for res := range results {
			seen++
			want := wantAll
			if res.excluded {
				want = wantOwned
			}
			if !res.ok || res.st != want {
				t.Errorf("batch %d concurrent sample (excluded=%v) = %+v ok=%v, want %+v", batch, res.excluded, res.st, res.ok, want)
			}
		}
		if seen != callers {
			t.Fatalf("batch %d collected %d samples, want %d", batch, seen, callers)
		}
	}
}
