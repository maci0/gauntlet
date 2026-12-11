// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"runtime/debug"
	"strings"
	"testing"
)

// A figure taken beside the version compares only when the mode that
// compiled the binary travels with it. The settings the go command records
// name that mode: -race and -cover appear only when passed, so their
// absence is uninstrumented, and the recorded -tags and CGO_ENABLED ride
// along because `make bench` (CGO off) and a shipped or TAGS-selected
// build differ there while reading alike as plain otherwise. No build
// info at all names nothing rather than guessing a mode nobody recorded.
func TestBuildMode(t *testing.T) {
	with := func(pairs ...string) *debug.BuildInfo {
		bi := &debug.BuildInfo{}
		for i := 0; i+1 < len(pairs); i += 2 {
			bi.Settings = append(bi.Settings, debug.BuildSetting{Key: pairs[i], Value: pairs[i+1]})
		}
		return bi
	}
	cases := []struct {
		name string
		bi   *debug.BuildInfo
		want string
	}{
		{"no build info names nothing", nil, ""},
		{"plain build", with("-compiler", "gc", "CGO_ENABLED", "0", "-tags", "sqlite"), "plain+tags=sqlite+cgo=0"},
		{"race test binary", with("-race", "true", "-tags", "sqlite"), "race+tags=sqlite"},
		{"coverage build", with("-cover", "true"), "cover"},
		{"race suite under cover", with("-race", "true", "-cover", "true"), "race+cover"},
		{"explicit false is not instrumented", with("-race", "false", "-cover", "false"), "plain"},
		{"cgo on reads unlike cgo off", with("CGO_ENABLED", "1", "-tags", "sqlite"), "plain+tags=sqlite+cgo=1"},
		{"a different tag set reads unlike the shipped one", with("CGO_ENABLED", "0", "-tags", "notoktop"), "plain+tags=notoktop+cgo=0"},
		{"no tags recorded names no tag set", with("CGO_ENABLED", "0"), "plain+cgo=0"},
		{"an unrecorded cgo value names no cgo", with("CGO_ENABLED", ""), "plain"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := buildMode(c.bi); got != c.want {
				t.Fatalf("buildMode(%+v) = %q, want %q", c.bi, got, c.want)
			}
		})
	}
	// This test binary itself was compiled by the go command, so it carries
	// settings; under make test that is the race detector. Whatever mode
	// it was built in, the name must be non-empty and lead with a known
	// instrumentation word: an empty answer here would mean the version
	// document dropped the field for a binary that does record how it was
	// built, and a lead word outside the set would mean a mode nobody
	// pinned. The tags and cgo it carries are the test invocation's own,
	// so only their presence is checked, not their values.
	got := buildModeOf()
	lead, _, _ := strings.Cut(got, "+")
	if lead != "plain" && lead != "race" && lead != "cover" && lead != "race+cover" {
		t.Fatalf("buildModeOf() = %q, want a recorded mode for this binary", got)
	}
}
