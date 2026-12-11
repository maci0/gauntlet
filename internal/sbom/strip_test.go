// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package sbom

import "testing"

// stripMajorVersion takes the whole last segment: /v10 and /v100 are major
// versions like /v2, and /v0, /v1, /v02, and /v2x are not suffixes.
func TestStripMajorVersion(t *testing.T) {
	cases := map[string]string{
		"example.com/foo/v2":   "example.com/foo",
		"example.com/foo/v10":  "example.com/foo",
		"example.com/foo/v100": "example.com/foo",
		"example.com/foo/v0":   "example.com/foo/v0",
		"example.com/foo/v1":   "example.com/foo/v1",
		"example.com/foo/v02":  "example.com/foo/v02",
		"example.com/foo/v2x":  "example.com/foo/v2x",
		"example.com/foo":      "example.com/foo",
		"v2":                   "v2",
	}
	for in, want := range cases {
		if got := stripMajorVersion(in); got != want {
			t.Errorf("stripMajorVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
