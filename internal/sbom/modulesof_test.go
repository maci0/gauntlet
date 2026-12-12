// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package sbom

import (
	"debug/buildinfo"
	"runtime/debug"
	"slices"
	"testing"
)

// TestModulesOfFollowsReplaceAndSkipsNil pins the replace and nil
// policy: a replaced dependency records the replacement under
// Replace, so inventorying the requirer names a version no binary
// contains; a nil entry is skipped, not inventoried as an empty
// module. No binary in this suite carries either shape, so both ran
// untested while TestFromBinaryReadsBuildInfo discarded its list.
func TestModulesOfFollowsReplaceAndSkipsNil(t *testing.T) {
	got := modulesOf(&buildinfo.BuildInfo{Deps: []*debug.Module{
		{Path: "example.com/plain", Version: "v1.0.0", Sum: "h1:plain="},
		nil,
		{
			Path:    "example.com/original",
			Version: "v1.0.0",
			Sum:     "h1:original=",
			Replace: &debug.Module{Path: "example.com/copy", Version: "v9.9.9", Sum: "h1:copy="},
		},
		{Path: "example.com/local"},
	}})
	want := []Module{
		{Path: "example.com/plain", Version: "v1.0.0", Sum: "h1:plain="},
		{Path: "example.com/copy", Version: "v9.9.9", Sum: "h1:copy="},
		{Path: "example.com/local"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("modulesOf = %+v, want %+v", got, want)
	}
}
