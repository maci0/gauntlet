// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"fmt"
	"os"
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
	repo, linked := testRepo(t), filepath.Join(t.TempDir(), "linked")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	o := procOpts{Dir: linked, Tool: "sandbox-test-tool"}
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

// A plain checkout holds its own metadata, so its launch asks git nothing and
// needs none installed. A linked one names metadata elsewhere.
func TestSandboxRootsAskGitOnlyAboutLinkedCheckouts(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	repo, linked := testRepo(t), filepath.Join(t.TempDir(), "linked")
	gitRun(t, repo, "worktree", "add", "-q", "--detach", linked)
	moved := testRepo(t)
	if err := os.WriteFile(filepath.Join(moved, ".git", "commondir"),
		[]byte(filepath.Join(repo, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	metadata, err := filepath.EvalSymlinks(filepath.Join(repo, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{linked, moved} {
		roots, err := sandboxRoots(procOpts{Dir: dir, Tool: "sandbox-test-tool"})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(roots, metadata) {
			t.Errorf("roots %q of %s do not grant %q", roots, dir, metadata)
		}
	}

	t.Setenv("PATH", t.TempDir())
	roots, err := sandboxRoots(procOpts{Dir: repo, Tool: "sandbox-test-tool"})
	if err != nil {
		t.Fatalf("a plain checkout asked git: %v", err)
	}
	if real, _ := filepath.EvalSymlinks(repo); !slices.Contains(roots, real) {
		t.Errorf("roots %q do not grant the checkout %q", roots, real)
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
