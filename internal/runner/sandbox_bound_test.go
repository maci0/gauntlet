// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// A --sandbox-write entry names a variable's value at launch, not the first
// value any launch saw.
func TestSandboxRootsNameTheExpandedWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	o := procOpts{Dir: t.TempDir(), Tool: "sandbox-test-tool", SandboxWrite: []string{"$SANDBOX_TEST_DIR"}}
	for range 2 {
		dir := t.TempDir()
		t.Setenv("SANDBOX_TEST_DIR", dir)
		roots, err := sandboxRoots(o)
		if err != nil {
			t.Fatal(err)
		}
		want, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(roots, want) {
			t.Fatalf("roots %q do not grant %q", roots, want)
		}
	}
}

// Lanes derive their roots at the same time, and each may append to its own.
func TestSandboxRootsOfConcurrentLanesAreEqualAndUnshared(t *testing.T) {
	o := procOpts{Dir: testRepo(t), Tool: "sandbox-test-tool"}
	results, errs := make([][]string, 8), make([]error, 8)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() { results[i], errs[i] = sandboxRoots(o) })
	}
	wg.Wait()
	if len(results[0]) == 0 {
		t.Fatal("no roots, want at least the checkout")
	}
	want := slices.Clone(results[0])
	for i, got := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if !slices.Equal(got, want) {
			t.Fatalf("lane %d roots %q, want %q", i, got, want)
		}
		got[0] = "changed by its lane"
	}
}

// Many trees in one long-lived process must not grow the memo past its bound.
func TestCommonDirMemoIsBounded(t *testing.T) {
	full := map[string]string{}
	for i := range commonDirsMax {
		full[fmt.Sprintf("/checkout-%d", i)] = "/tmp"
	}
	commonDirs.Lock()
	old := commonDirs.m
	commonDirs.m = full
	commonDirs.Unlock()
	t.Cleanup(func() {
		commonDirs.Lock()
		commonDirs.m = old
		commonDirs.Unlock()
	})
	repo := testRepo(t)
	common, err := commonDirFor(repo)
	if err != nil {
		t.Fatal(err)
	}
	commonDirs.Lock()
	defer commonDirs.Unlock()
	if n := len(commonDirs.m); n > commonDirsMax {
		t.Fatalf("the memo grew to %d entries, bound is %d", n, commonDirsMax)
	}
	if commonDirs.m[repo] != common {
		t.Fatalf("the memo holds %q for the last checkout, want %q", commonDirs.m[repo], common)
	}
}
