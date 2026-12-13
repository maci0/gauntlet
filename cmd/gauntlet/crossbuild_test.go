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
// POSIX-only and is not claimed here.
func TestWindowsCrossBuildResolvesLeafPackages(t *testing.T) {
	root := moduleRoot(t)
	for _, pkg := range []string{"./internal/runx/", "./internal/safefile/"} {
		cmd := goCmd(t, root, "build", pkg)
		cmd.Dir = root
		cmd.Env = append(cmd.Env, "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("GOOS=windows go build %s: %v\n%s", pkg, err, out)
		}
	}
}
