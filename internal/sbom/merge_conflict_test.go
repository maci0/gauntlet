// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package sbom

import "testing"

// Same version, different go.sum hash (or license): not one tree either.
// First-wins would ship the first-named binary's hash as the release's.
func TestMergeRejectsConflictingHashAndLicense(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b Module
	}{
		{"hash", Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:aaa"}, Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:bbb"}},
		{"license", Module{Path: "golang.org/x/text", Version: "v0.42.0", License: "MIT"}, Module{Path: "golang.org/x/text", Version: "v0.42.0", License: "BSD-3-Clause"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Merge([][]Module{{tc.a}, {tc.b}}); err == nil {
				t.Fatalf("merging conflicting %s succeeded", tc.name)
			}
		})
	}
}
