// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"runtime/debug"
	"testing"
)

// A figure taken beside the version compares only when the mode that
// compiled the binary travels with it. The settings the go command records
// name that mode: -race and -cover appear only when passed, so their
// absence is a plain build, and no build info at all names nothing rather
// than guessing a mode nobody recorded.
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
		{"plain build", with("-compiler", "gc", "CGO_ENABLED", "0", "-tags", "sqlite"), "plain"},
		{"race test binary", with("-race", "true", "-tags", "sqlite"), "race"},
		{"coverage build", with("-cover", "true"), "cover"},
		{"race suite under cover", with("-race", "true", "-cover", "true"), "race+cover"},
		{"explicit false is not instrumented", with("-race", "false", "-cover", "false"), "plain"},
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
	// it was built in, the name must be one of the known set, never empty:
	// an empty answer here would mean the version document dropped the
	// field for a binary that does record how it was built.
	if got := buildModeOf(); got != "plain" && got != "race" && got != "cover" && got != "race+cover" {
		t.Fatalf("buildModeOf() = %q, want a recorded mode for this binary", got)
	}
}
