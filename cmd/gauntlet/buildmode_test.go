// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

// A figure taken beside the version compares only when the mode that
// compiled the binary travels with it. The settings the go command records
// name that mode: -race and -cover appear only when passed, so their
// absence is uninstrumented, and the recorded -tags and CGO_ENABLED ride
// along because `make bench` (CGO off) and a shipped or TAGS-selected
// build differ there while reading alike as plain otherwise. The recorded
// GOAMD64 or GOARM64 rides along for the same reason: the shipped level
// is v1 or v8.0, and a v3 build timed beside it read alike as plain while
// carrying different bytes. No build info at all names nothing rather
// than guessing a mode nobody recorded. The recorded -gcflags rides
// along as its value, the recorded -asmflags as its value too, and
// scoped-coverage flags (-coverpkg/-covermode/-coverbindir/
// -coverprofile) by name: an unoptimized, assembler-repinned, or
// differently scoped-coverage build read alike as plain while timing
// different code. -pgo and -overlay stamp no setting, so no name here
// can carry them; the Makefile refuses them beside a timed figure.
// -asan/-msan ride along as their names for the same reason.
// The recorded -buildmode rides along as its value: the shipped build
// links `exe` on Linux and `pie` elsewhere, and a figure from the other
// link read alike as plain while timing a different link. The recorded
// GOEXPERIMENT rides along for the same reason: the toolchain stamps
// the set differing from its baseline into every binary, so an
// experiment build read alike as plain while running code the shipped
// empty set never enables — the simd experiment above all, since the
// shipped build pins it off and a simd figure is not a shipped-level
// figure. -ldflags does
// not ride along, because the shipped build stamps its
// version through it. The recorded GOOS and GOARCH ride along too: a
// linux/arm64 figure beside a darwin/amd64 one read alike as plain while
// timing a different binary. A FIPS selection rides along the same way:
// GOFIPS140=off records no line, while inprocess (or a pinned module)
// stamps the selected module, so a FIPS binary read alike as the shipped
// off build otherwise. A recorded -compiler other than gc rides along by
// value: a gccgo build read alike as plain while timing code generation
// the shipped gc build never ran.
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
		{"shipped amd64 level is named", with("CGO_ENABLED", "0", "GOAMD64", "v1"), "plain+cgo=0+amd64=v1"},
		{"a wider amd64 level reads unlike the shipped one", with("CGO_ENABLED", "0", "GOAMD64", "v3"), "plain+cgo=0+amd64=v3"},
		{"shipped arm64 level is named", with("GOARM64", "v8.0"), "plain+arm64=v8.0"},
		{"a wider arm64 level reads unlike the shipped one", with("GOARM64", "v9.0"), "plain+arm64=v9.0"},
		{"no level recorded names no level", with("-compiler", "gc"), "plain"},
		{"unoptimized gcflags are named", with("-gcflags", "all=-N"), "plain+gcflags=all=-N"},
		{"an empty gcflags names none", with("-gcflags", ""), "plain"},
		{"assembler flags are named", with("-asmflags", "all=-lang=go1.27"), "plain+asmflags=all=-lang=go1.27"},
		{"an empty asmflags names none", with("-asmflags", ""), "plain"},
		{"scoped coverage names its scope", with("-coverpkg", "./pkg"), "cover+coverpkg"},
		{"coverage mode names its mode", with("-covermode", "atomic"), "cover+covermode"},
		{"coverage bindir names its binding", with("-coverbindir", "/tmp"), "plain+coverbindir"},
		{"coverage profile names its build", with("-coverprofile", "c.out"), "plain+coverprofile"},
		{"empty coverage scope names none", with("-coverpkg", "", "-covermode", ""), "plain"},
		{"asan build reads unlike plain", with("-asan", "true"), "plain+asan"},
		{"asan recorded off reads plain", with("-asan", "false"), "plain"},
		{"msan build reads unlike plain", with("-msan", "true"), "plain+msan"},
		{"race under unoptimized gcflags names both", with("-race", "true", "-gcflags", "all=-N"), "race+gcflags=all=-N"},
		{"shipped linux link mode is named", with("-buildmode", "exe", "CGO_ENABLED", "0"), "plain+cgo=0+buildmode=exe"},
		{"other link mode reads unlike shipped", with("-buildmode", "pie", "CGO_ENABLED", "0"), "plain+cgo=0+buildmode=pie"},
		{"empty link mode names none", with("-buildmode", ""), "plain"},
		{"shipped gc compiler names no compiler mode", with("-compiler", "gc"), "plain"},
		{"gccgo compiler is named", with("-compiler", "gccgo"), "plain+compiler=gccgo"},
		{"empty compiler names none", with("-compiler", ""), "plain"},
		{"a recorded experiment set is named", with("-compiler", "gc", "GOEXPERIMENT", "greenteagc"), "plain+experiments=greenteagc"},
		{"the simd experiment is named, not read as plain", with("-compiler", "gc", "GOEXPERIMENT", "simd"), "plain+experiments=simd"},
		{"simd beside the shipped level reads unlike shipped", with("CGO_ENABLED", "0", "GOAMD64", "v1", "GOEXPERIMENT", "simd"), "plain+cgo=0+amd64=v1+experiments=simd"},
		{"an empty experiment set names none", with("GOEXPERIMENT", ""), "plain"},
		{"race under an experiment names both", with("-race", "true", "GOEXPERIMENT", "greenteagc"), "race+experiments=greenteagc"},
		{"a recorded FIPS selection is named", with("-compiler", "gc", "GOFIPS140", "v1.26.0"), "plain+fips140=v1.26.0"},
		{"FIPS under shipped tags reads unlike shipped", with("CGO_ENABLED", "0", "-tags", "sqlite,fips140v1.26", "GOFIPS140", "v1.26.0"), "plain+tags=sqlite,fips140v1.26+cgo=0+fips140=v1.26.0"},
		{"inprocess FIPS is named", with("GOFIPS140", "inprocess"), "plain+fips140=inprocess"},
		{"no FIPS selection recorded names none", with("-compiler", "gc"), "plain"},
		{"ldflags version stamp names no oddity", with("-ldflags", "-X main.version=1.2.3"), "plain"},
		{"platform names beside the level", with("GOOS", "linux", "GOARCH", "amd64", "GOAMD64", "v1"), "plain+linux/amd64+amd64=v1"},
		{"a figure from the other platform reads unlike this one", with("GOOS", "darwin", "GOARCH", "arm64", "GOARM64", "v8.0"), "plain+darwin/arm64+arm64=v8.0"},
		{"architecture alone names the platform", with("GOARCH", "amd64"), "plain+amd64"},
		{"an empty platform names none", with("GOOS", "", "GOARCH", ""), "plain"},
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
	// pinned. The tags, cgo, and level it carries are the test invocation's
	// own, so only their presence is checked, not their values.
	got := buildModeOf()
	lead, _, _ := strings.Cut(got, "+")
	if lead != "plain" && lead != "race" && lead != "cover" && lead != "race+cover" {
		t.Fatalf("buildModeOf() = %q, want a recorded mode for this binary", got)
	}
	// The level this binary actually recorded must be named: a mode that
	// dropped it would read a native or wider build alike as the shipped
	// level, which is the gap the table above pins for synthetic settings.
	// The value matters, not only the prefix: a mode that swapped the
	// shipped level for a canonical one (or dropped the value) would read
	// a v3 binary alike as shipped while still containing "amd64=".
	arch := ""
	switch runtime.GOARCH {
	case "amd64":
		arch = "amd64="
	case "arm64":
		arch = "arm64="
	}
	if arch != "" && !strings.Contains(got, "+"+arch) {
		t.Fatalf("buildModeOf() = %q, want the recorded %s level named", got, arch)
	}
	// The recorded value rides along after the level key, and the mode
	// names no level twice. Read the binary's own settings back rather
	// than assuming the build machine's level: under `make test` the
	// Makefile pins v1/v8.0, under a bare `go test` it is whatever the
	// toolchain recorded. Either way the named value must equal the
	// recorded one, or a figure taken beside the version silently
	// compares across instruction-set levels.
	// One read of the binary's own build info serves all three probes
	// below (level, experiments, FIPS); each reread re-parses the build
	// info for the same recorded settings.
	bi, hasBI := debug.ReadBuildInfo()
	wantLevel := ""
	if hasBI && bi != nil {
		for _, s := range bi.Settings {
			if (runtime.GOARCH == "amd64" && s.Key == "GOAMD64") ||
				(runtime.GOARCH == "arm64" && s.Key == "GOARM64") {
				wantLevel = s.Value
			}
		}
	}
	if wantLevel != "" {
		want := "+" + arch + wantLevel
		if !strings.Contains(got, want) {
			t.Fatalf("buildModeOf() = %q, want the recorded level %q named", got, want)
		}
		if n := strings.Count(got, arch); n != 1 {
			t.Fatalf("buildModeOf() = %q names the %s level %d times, want once", got, arch, n)
		}
	}
	// The recorded experiment set rides along the same way, read back
	// rather than assumed: a binary built at a non-baseline set that
	// the mode dropped would read alike as the shipped empty set.
	wantExp := ""
	if hasBI && bi != nil {
		for _, s := range bi.Settings {
			if s.Key == "GOEXPERIMENT" {
				wantExp = s.Value
			}
		}
	}
	if wantExp != "" && !strings.Contains(got, "+experiments="+wantExp) {
		t.Fatalf("buildModeOf() = %q, want the recorded experiment set %q named", got, wantExp)
	}
	// The recorded FIPS selection rides along the same way, read back
	// rather than assumed: under `make test` the Makefile pins off (no
	// line, so nothing to name), under a bare FIPS build the selection
	// is stamped and a mode that dropped it would read that binary
	// alike as the shipped off build.
	wantFIPS := ""
	if hasBI && bi != nil {
		for _, s := range bi.Settings {
			if s.Key == "GOFIPS140" {
				wantFIPS = s.Value
			}
		}
	}
	if wantFIPS != "" && !strings.Contains(got, "+fips140="+wantFIPS) {
		t.Fatalf("buildModeOf() = %q, want the recorded FIPS selection %q named", got, wantFIPS)
	}
	// The recorded assembler flags ride along by value, read back from
	// this binary rather than assumed: a binary built with assembler
	// arguments that the mode dropped would read alike as plain.
	wantAsm := ""
	if hasBI && bi != nil {
		for _, s := range bi.Settings {
			if s.Key == "-asmflags" {
				wantAsm = s.Value
			}
		}
	}
	if wantAsm != "" && !strings.Contains(got, "+asmflags="+wantAsm) {
		t.Fatalf("buildModeOf() = %q, want the recorded asmflags %q named", got, wantAsm)
	}
	if n := strings.Count(got, "+experiments="); n > 1 {
		t.Fatalf("buildModeOf() = %q names experiments %d times, want at most once", got, n)
	}
	if n := strings.Count(got, "+fips140="); n > 1 {
		t.Fatalf("buildModeOf() = %q names fips140 %d times, want at most once", got, n)
	}
}
