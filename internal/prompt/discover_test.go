// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Discovery asks git about one repository twice: once for the prompts it
// tracks and once for which of them are ignored. Both questions go through one
// handle, so the per-repo safe-config overlay -- rev-parse
// --absolute-git-dir, hash-object -t tree, and config --list --show-scope
// --show-origin -- is built once. A handle per question pays those
// three children twice, on the startup path the sub-100ms first-output budget
// is measured on.
func TestDiscoverBuildsOneSafeConfigOverlayPerTree(t *testing.T) {
	dir := gitRepo(t)
	write(t, filepath.Join(dir, "kept-review.md"), "Your goal is to stay.\n")

	// git missing is fatal, not a skip: this package's gates run where git
	// exists (the whole tool is git plumbing), and a skip here would pass
	// the gate while never reaching the compared work.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("git is required for this test: %v", err)
	}
	// A git on PATH that records its argv and then runs the real one: the
	// count is what the overlay's cost is made of, and it is not observable
	// from the answers Discover returns.
	calls := filepath.Join(t.TempDir(), "calls")
	wrap := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %s\nexec %q \"$@\"\n", calls, realGit)
	if err := os.WriteFile(filepath.Join(wrap, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", wrap+string(os.PathListSeparator)+os.Getenv("PATH"))

	set, _, err := Discover(t.Context(), "", dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := set.Get("kept-review"); !ok {
		t.Fatal("the project prompt was not discovered")
	}
	body, err := os.ReadFile(calls)
	if err != nil {
		t.Fatalf("discovery ran no git at all: %v", err)
	}
	log := string(body)
	for _, call := range []string{"hash-object -t tree", "config --list --show-scope --show-origin", "ls-files", "check-ignore"} {
		if n := strings.Count(log, call); n != 1 {
			t.Fatalf("%q ran %d times, want once:\n%s", call, n, log)
		}
	}
}

// DiscoverBundled seeds the same set Discover starts from, with no project
// scan: the web configure screen falls back to it when a directory's scan
// cannot finish in its bound.
func TestDiscoverBundledSeedsWithoutScanning(t *testing.T) {
	set, _, err := DiscoverBundled("")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := set.Get("sec-review"); !ok {
		t.Fatal("bundled sec-review missing")
	}
	if set.Len() != len(BundledNames()) {
		t.Fatalf("bundled set = %d reviews, want %d", set.Len(), len(BundledNames()))
	}

	promptDir := t.TempDir()
	write(t, filepath.Join(promptDir, "only-review.md"), "Your goal is to stay.\n")
	set, _, err = DiscoverBundled(promptDir)
	if err != nil {
		t.Fatal(err)
	}
	if set.Len() != 1 {
		t.Fatalf("prompt-dir set = %d reviews, want 1", set.Len())
	}
	if rev, ok := set.Get("only-review"); !ok || rev.Origin != Dir {
		t.Fatalf("only-review origin = %+v ok=%v, want Dir", rev, ok)
	}
}
