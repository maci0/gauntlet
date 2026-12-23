// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gauntlethome

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// CheckChain is the no-create twin of MkdirAllPrivateDurable: it answers whether the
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

	// What MkdirAllPrivateDurable refuses, it refuses: the two have to agree, or a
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
	if err := MkdirAllPrivateDurable(chain); err == nil {
		t.Fatal("MkdirAllPrivateDurable created through a component CheckChain refused")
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

// The components are checked and created one at a time under the held
// parent, so swapping a verified component for a symlink while the walk
// is below it cannot redirect the creation outside the chain. A
// path-based lstat-then-mkdir walk slips exactly there: the swap lands
// between the check of the parent and the mkdir of the child. The
// assertion is the one the refusal exists for: nothing is ever created
// through the link, however the race lands.
func TestMkdirAllPrivateCannotBeSlippedThroughASwappedComponent(t *testing.T) {
	root := t.TempDir()
	if err := CheckChain(root); err != nil {
		t.Skipf("the scratch directory's own chain is not creatable: %v", err)
	}
	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	real := filepath.Join(root, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(link, "pwned", "runs")

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			_ = os.RemoveAll(real)
			_ = os.Remove(link)
			_ = os.Symlink(outside, link)
			_ = os.Remove(link)
			_ = os.Mkdir(real, 0o700)
		}
	})

	for range 200 {
		_, _ = walkChain(filepath.Join(real, "state", "runs"), true)
		_, _ = walkChain(child, true)
	}
	close(stop)
	wg.Wait()
	_ = os.RemoveAll(real)
	_ = os.Remove(link)
	_ = os.RemoveAll(link)
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("recreating the link after the swap loop: %v", err)
	}

	if _, err := walkChain(child, true); err == nil {
		t.Fatal("walkChain created through a symlinked component")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("directory was created through a symlinked component: %v entries, %v", entries, err)
	}
}

// An ancestor may allow passing through it but not opening it, as a shared
// host's 0711 /home does. The chain below it is still built, and still only
// out of real directories.
func TestWalkChainPassesAnAncestorItCannotRead(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	root := t.TempDir()
	if err := CheckChain(root); err != nil {
		t.Skipf("the scratch directory's own chain is not creatable: %v", err)
	}
	home := filepath.Join(root, "home")
	outside := filepath.Join(root, "outside")
	for _, dir := range []string{home, outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(home, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(home, 0o700) })

	state := filepath.Join(home, "state")
	runs := filepath.Join(state, "runs")
	if err := CheckChain(runs); err != nil {
		t.Fatalf("CheckChain: %v", err)
	}
	if _, err := os.Lstat(state); !os.IsNotExist(err) {
		t.Fatalf("CheckChain created %s: %v", state, err)
	}
	for _, want := range [][]string{{state, runs}, nil} {
		if made, err := walkChain(runs, true); err != nil || !slices.Equal(made, want) {
			t.Fatalf("walkChain made %q, %v, want %q", made, err, want)
		}
	}
	other := filepath.Join(home, "other", "runs")
	if err := MkdirAllPrivateDurable(other); err != nil {
		t.Fatalf("MkdirAllPrivateDurable: %v", err)
	}
	for _, dir := range []string{state, runs, other} {
		if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Fatalf("%s: %v, %v, want a directory at 0700", dir, fi, err)
		}
	}
	for _, planted := range []string{"link", "file"} {
		for _, create := range []bool{false, true} {
			if _, err := walkChain(filepath.Join(home, planted, "runs"), create); err == nil {
				t.Errorf("create=%v: accepted a component that is a %s", create, planted)
			}
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("created through a symlinked component: %v, %v", entries, err)
	}
}
