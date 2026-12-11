// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// Status and DirtyPaths snapshot the caller's own-artifact set before
// scanning, as Sample does: the run shares one map across runners, so a
// concurrent add during the checker reads would be a fatal concurrent map
// access. This holds readers against a writer growing the set to pin it.
func TestStatusSnapshotsSharedOwnArtifacts(t *testing.T) {
	r := newRepo(t)
	if err := os.WriteFile(filepath.Join(r.Dir, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	own := map[string]bool{filepath.Join(r.Dir, ".probe"): true}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-start
			for range 20 {
				if _, err := r.Status(context.Background(), own); err != nil {
					t.Error(err)
					return
				}
			}
		})
		wg.Go(func() {
			<-start
			for range 20 {
				if _, err := r.DirtyPaths(context.Background(), own); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	close(start)
	for i := range 200 {
		own[filepath.Join(r.Dir, fmt.Sprintf("probe-%d", i))] = true
	}
	wg.Wait()
}
