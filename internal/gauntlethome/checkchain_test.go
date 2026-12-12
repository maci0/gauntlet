// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gauntlethome

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// CheckChain is the no-create twin of mkdirAllPrivateOnly: it answers whether the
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

	// What mkdirAllPrivateOnly refuses, it refuses: the two have to agree, or a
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
	if err := mkdirAllPrivateOnly(chain); err == nil {
		t.Fatal("mkdirAllPrivateOnly created through a component CheckChain refused")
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
		_ = MkdirAllPrivate(filepath.Join(real, "state", "runs"))
		_ = MkdirAllPrivate(child)
	}
	close(stop)
	wg.Wait()
	_ = os.RemoveAll(real)
	_ = os.Remove(link)
	_ = os.RemoveAll(link)
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("recreating the link after the swap loop: %v", err)
	}

	if err := MkdirAllPrivate(child); err == nil {
		t.Fatal("MkdirAllPrivate created through a symlinked component")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("directory was created through a symlinked component: %v entries, %v", entries, err)
	}
}

// walkChainByPath is the fallback for a platform whose os.Root cannot be
// opened at the filesystem root; neither Linux nor macOS takes it, so the
// only way it is ever exercised is by calling it directly. Its contract is
// the refusal the anchored walk exists for, minus the held-directory
// anchor: components outermost first, a non-directory (a symlink included,
// since Lstat does not follow one) refuses before anything below it is
// made, and with create false the first missing component ends the walk
// and creates nothing. A bug here is a state chain created through a
// planted link on the platform that falls back to it.
func TestWalkChainByPathRefusesLinksAndCreatesNothingWhenChecking(t *testing.T) {
	root := t.TempDir()
	if err := CheckChain(root); err != nil {
		t.Skipf("the scratch directory's own chain is not creatable: %v", err)
	}
	// Components run from the filesystem root down to dir itself.
	comps := chainComponents(filepath.Join(root, "a", "b"))
	requireRealComponents(t, comps)
	if comps[0] != string(filepath.Separator) {
		t.Fatalf("chainComponents starts at %q, want the filesystem root", comps[0])
	}
	if got, want := comps[len(comps)-1], filepath.Join(root, "a", "b"); got != want {
		t.Fatalf("chainComponents ends at %q, want %q", got, want)
	}
	// A trailing slash or a dot component must not add a phantom level.
	comps = chainComponents(filepath.Join(root, "a") + string(filepath.Separator))
	if got, want := comps[len(comps)-1], filepath.Join(root, "a"); got != want {
		t.Fatalf("chainComponents with trailing slash ends at %q, want %q", got, want)
	}

	missing := filepath.Join(root, "state", "runs", "shard")
	made, err := walkChainByPath(missing, false)
	if err != nil {
		t.Fatalf("walkChainByPath(check) on a missing chain: %v", err)
	}
	if len(made) != 0 {
		t.Fatalf("a checking walk reported creating %v", made)
	}
	if _, err := os.Stat(filepath.Join(root, "state")); !os.IsNotExist(err) {
		t.Fatalf("a checking walk created a component: %v", err)
	}

	made, err = walkChainByPath(missing, true)
	if err != nil {
		t.Fatalf("walkChainByPath(create): %v", err)
	}
	wantMade := []string{
		filepath.Join(root, "state"),
		filepath.Join(root, "state", "runs"),
		filepath.Join(root, "state", "runs", "shard"),
	}
	if len(made) != len(wantMade) {
		t.Fatalf("created %v, want %v outermost first", made, wantMade)
	}
	for i := range wantMade {
		if made[i] != wantMade[i] {
			t.Fatalf("created %v, want %v outermost first", made, wantMade)
		}
		fi, err := os.Lstat(wantMade[i])
		if err != nil {
			t.Fatalf("created component %s: %v", wantMade[i], err)
		}
		if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
			t.Fatalf("created %s as %v, want a directory at 0700", wantMade[i], fi.Mode().Perm())
		}
	}
	// A second creating walk over an existing chain makes nothing.
	made, err = walkChainByPath(missing, true)
	if err != nil || len(made) != 0 {
		t.Fatalf("second walk = %v, %v; want nothing made", made, err)
	}

	outside := filepath.Join(root, "outside")
	if err := os.Mkdir(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	for _, create := range []bool{false, true} {
		if _, err := walkChainByPath(filepath.Join(link, "runs"), create); err == nil {
			t.Fatalf("create=%v: walkChainByPath accepted a symlinked component", create)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("directory was created through a symlinked component: %v entries, %v", entries, err)
	}

	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := walkChainByPath(filepath.Join(file, "runs"), true); err == nil {
		t.Fatal("walkChainByPath accepted a regular file where a directory belongs")
	}
	if _, err := os.Lstat(filepath.Join(file, "runs")); err == nil {
		t.Fatal("walk created below a file component")
	}
}

func requireRealComponents(t *testing.T, comps []string) {
	t.Helper()
	for i := 1; i < len(comps); i++ {
		if !strings.HasPrefix(comps[i], comps[i-1]) {
			t.Fatalf("chainComponents not outermost first: %v", comps)
		}
	}
}
