// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gauntlethome

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CheckChain is the no-create twin of MkdirAllPrivate: it answers whether the
// call would succeed, which is what a diagnostic needs. Creating the
// directories to find out would make doctor a writer of the state tree it is
// reporting on.
func TestCheckChainAnswersWithoutCreating(t *testing.T) {
	root := t.TempDir()
	// A scratch directory behind a symlinked component (macOS's /var) is
	// refused by the rule under test, so it cannot also be the fixture.
	if err := CheckChain(root); err != nil {
		t.Skipf("the scratch directory's own chain is not creatable: %v", err)
	}
	fresh := filepath.Join(root, "state", "runs", "2026-08-25")
	if err := CheckChain(fresh); err != nil {
		t.Fatalf("a chain the caller will create reported %q", err)
	}
	for _, p := range []string{filepath.Join(root, "state"), filepath.Join(root, "state", "runs")} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("CheckChain created %s", p)
		}
	}

	// What MkdirAllPrivate refuses, it refuses: the two have to agree, or a
	// diagnostic blesses a root every journal write is turned away from.
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	chain := filepath.Join(link, "runs")
	err := CheckChain(chain)
	if err == nil || !strings.Contains(err.Error(), "is not a real directory") {
		t.Fatalf("a symlinked component reported %v, want the refusal", err)
	}
	if err := MkdirAllPrivate(chain); err == nil {
		t.Fatal("MkdirAllPrivate created through a component CheckChain refused")
	}

	// A component that is a file rather than a link is refused the same way.
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckChain(filepath.Join(file, "runs")); err == nil {
		t.Fatal("CheckChain accepted a regular file where a directory belongs")
	}
}
