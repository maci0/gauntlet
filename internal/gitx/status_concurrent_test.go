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

// sharedOwnArtifacts guards the shared own-artifact set the way the run's
// lockAll does in production: Status, DirtyPaths, and Sample clone the
// caller's map before reading it, so the writer must hold this lock while
// adding and each reader must hold it across the clone-taking call. A clone
// raced against a write is a fatal concurrent map access in its own right:
// the clone is not the guard, the lock is.
type sharedOwnArtifacts struct {
	mu  sync.Mutex
	set map[string]bool
}

func (s *sharedOwnArtifacts) add(path string) {
	s.mu.Lock()
	s.set[path] = true
	s.mu.Unlock()
}

func (s *sharedOwnArtifacts) status(r *Repo) (Changes, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.Status(context.Background(), s.set)
}

func (s *sharedOwnArtifacts) dirty(r *Repo) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return r.DirtyPaths(context.Background(), s.set)
}

// Status and DirtyPaths read the caller's own-artifact set through a clone
// taken at entry, as Sample does: the run shares one map across runners, so
// a concurrent add during the checker reads would be a fatal concurrent map
// access. The clone at entry is itself a read, so the snapshot protects the
// scan after entry, not the entry clone. This holds readers against a writer
// growing the set, each pair serialized by the shared lock, to pin that one
// snapshot makes a whole scan read one set. The production caller meets the
// same rule by finishing every add (log file, each directory's lock) before
// any runner starts.
func TestStatusSnapshotsSharedOwnArtifacts(t *testing.T) {
	r := newRepo(t)
	if err := os.WriteFile(filepath.Join(r.Dir, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	own := &sharedOwnArtifacts{set: map[string]bool{filepath.Join(r.Dir, ".probe"): true}}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-start
			for range 20 {
				if _, err := own.status(r); err != nil {
					t.Error(err)
					return
				}
			}
		})
		wg.Go(func() {
			<-start
			for range 20 {
				if _, err := own.dirty(r); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	close(start)
	for i := range 200 {
		own.add(filepath.Join(r.Dir, fmt.Sprintf("probe-%d", i)))
	}
	wg.Wait()
	// The grown set is still readable: the adds landed whole.
	if _, err := own.status(r); err != nil {
		t.Fatal(err)
	}
}
