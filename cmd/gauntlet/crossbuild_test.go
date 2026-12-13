// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"testing"
)

// TestWindowsCrossBuildResolvesLeafPackages pins the claim in
// docs/DESIGN.md that go.mod (and therefore this tree) resolves imports
// for GOOS=windows even though no release target is Windows: the two
// packages whose POSIX-only symbols used to break that resolution
// (runx's process-group kill, safefile's O_NOFOLLOW open) must still
// build for windows, with their windows branches failing closed. The
// rest of the tree (journal flock, selfupdate exec) is deliberately
// POSIX-only and is not claimed here. Vet runs too, so a POSIX-only test
// file (Setpgid, Mkfifo, adoptRegular) cannot silently break the claim
// again: the build alone never compiled the tests.
func TestWindowsCrossBuildResolvesLeafPackages(t *testing.T) {
	root := moduleRoot(t)
	for _, pkg := range []string{"./internal/runx/", "./internal/safefile/"} {
		for _, verb := range []string{"build", "vet"} {
			cmd := goCmd(t, root, verb, pkg)
			cmd.Dir = root
			cmd.Env = append(cmd.Env, "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("GOOS=windows go %s %s: %v\n%s", verb, pkg, err, out)
			}
		}
	}
}
