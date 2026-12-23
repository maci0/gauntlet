// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/gitx"
)

var makefileTextOnce = sync.OnceValues(func() (string, error) {
	b, err := os.ReadFile(filepath.Join("..", "..", "Makefile"))
	if err != nil {
		return "", err
	}
	return string(b), nil
})

func makefileText(t *testing.T) string {
	t.Helper()
	text, err := makefileTextOnce()
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// makefileDryRunText expands one target the way make would run it, so a
// guard can census the commands an expansion actually names.
func makefileDryRunText(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", append([]string{"--no-print-directory", "--dry-run"}, args...)...)
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make --dry-run %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// The Makefile is the build: a go command that can rewrite go.mod/go.sum
// would let the lockfile drift from the source that produced a binary.
func TestMakefileHonorsGoSum(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "-mod=readonly") {
		t.Fatal("Makefile must pass -mod=readonly so a build cannot rewrite go.mod or go.sum")
	}
	// GNU make 3.81, macOS's /usr/bin/make, reads `override export X := v`
	// as a variable named "export X": no pin reaches a recipe and
	// UV_CONFIG_FILE expands empty, failing test-tmpdir on every macOS leg.
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "override export ") {
			t.Errorf("Makefile line %q: split it into `override X := v` and `export X`; make 3.81 misreads the combined form", line)
		}
	}
	if !strings.Contains(text, "override GOWORK := off\nexport GOWORK") {
		t.Fatal("Makefile must export GOWORK=off so an ambient go.work cannot join the build")
	}
	if !strings.Contains(text, "override GOTOOLCHAIN := local\nexport GOTOOLCHAIN") {
		t.Fatal("Makefile must export GOTOOLCHAIN=local so builds use the local toolchain rather than downloading over the network")
	}
	if !strings.Contains(text, "override GO111MODULE := on\nexport GO111MODULE") {
		t.Fatal("Makefile must export GO111MODULE=on so an ambient GO111MODULE=off cannot drop go.mod from the build into GOPATH mode")
	}
	if !strings.Contains(text, "override GOROOT := $(GO111MODULE_PINNED_GOROOT)\nexport GOROOT") {
		t.Fatal("Makefile must export the toolchain's own GOROOT so an ambient or command-line GOROOT cannot relocate the standard library the build compiles against")
	}
	if !strings.Contains(text, "override GOEXPERIMENT :=\nexport GOEXPERIMENT") {
		t.Fatal("Makefile must export GOEXPERIMENT empty so an ambient or command-line experiment set cannot change the binary's bytes")
	}
	if !strings.Contains(text, "override GOFIPS140 := off\nexport GOFIPS140") {
		t.Fatal("Makefile must export GOFIPS140=off so an ambient FIPS module choice cannot change the binary's bytes")
	}
	// GOFMT formerly resolved through a bare `go env GOROOT`, which echoes
	// a hostile GOROOT verbatim, so ambient state chose the formatter
	// `make check`/`make fmt` executed while every other tool read the
	// pinned root with :=, not ?=; a command-line override still wins.
	if strings.Contains(text, "env GOROOT)/bin/gofmt") {
		t.Fatal("Makefile must not resolve gofmt through an unguarded `go env GOROOT`: a hostile GOROOT chooses the formatter make check runs")
	}
	if !strings.Contains(text, "GOFMT := $(GO111MODULE_PINNED_GOROOT)/bin/gofmt") {
		t.Fatal("Makefile must resolve gofmt from the pinned toolchain root with :=, so ambient GOROOT or GOFMT cannot choose it")
	}
	if !strings.Contains(text, "override LC_ALL := C\nexport LC_ALL") {
		t.Fatal("Makefile must export LC_ALL=C so the host locale cannot order checksums.txt or format dates differently")
	}
	if !strings.Contains(text, "override TZ := UTC\nexport TZ") {
		t.Fatal("Makefile must export TZ=UTC so the host timezone cannot format dates into a recipe's output")
	}
	if !strings.Contains(text, "override UV_PYTHON :=\nexport UV_PYTHON") {
		t.Fatal("Makefile must export UV_PYTHON empty so an ambient interpreter pin cannot run the pinned uvx tools on a different interpreter")
	}
	if !strings.Contains(text, "override NODE_OPTIONS :=\nexport NODE_OPTIONS") {
		t.Fatal("Makefile must export NODE_OPTIONS empty so an ambient --require cannot inject code into the pinned wrangler's node process")
	}
	// A `?=` version pin is no pin at all against the environment: make
	// treats an inherited variable as already defined, so a shell profile
	// or CI environment exporting RUFF_VERSION (or WRANGLER_VERSION, or
	// GOVULNCHECK_VERSION) fetches that tool under the recorded pin's
	// name. `:=` closes the environment half; the command-line half stays
	// the deliberate, visible override (a toolchain bump's
	// `make dist GO_VERSION=...`). Each fetched-tool version must
	// therefore be a plain assignment, never conditional.
	for _, pin := range []string{
		"GO_VERSION", "RUFF_VERSION", "TY_VERSION", "RICH_VERSION",
		"YAMLLINT_VERSION", "UV_VERSION", "SHELLCHECK_VERSION",
		"NODE_VERSION", "GOVULNCHECK_VERSION", "STATICCHECK_VERSION",
		"WRANGLER_VERSION", "BIOME_VERSION",
	} {
		for line := range strings.SplitSeq(text, "\n") {
			if strings.HasPrefix(line, pin+" ?=") {
				t.Errorf("Makefile line %q: a fetched-tool version pin must be `:=`, not `?=`: an ambient %s would replace the pinned tool under its recorded name", line, pin)
			}
		}
		if makefilePin(text, pin) == "" {
			t.Errorf("Makefile carries no plain %s := VERSION pin for the fetched-tool contract to read", pin)
		}
	}
	if !strings.Contains(text, "unexport GOOS") {
		t.Fatal("Makefile must unexport GOOS so an ambient GOOS cannot stamp a foreign binary under the host name gauntlet")
	}
	if !strings.Contains(text, "unexport GOARCH") {
		t.Fatal("Makefile must unexport GOARCH so an ambient GOARCH cannot stamp a foreign binary under the host name gauntlet")
	}
	if !strings.Contains(text, "CGO_ENABLED=0 GOOS= GOARCH= $(GO) build") {
		t.Fatal("make build must clear GOOS and GOARCH in its own command line, because a command-line GOOS=... beats the unexport above and would stamp a foreign binary under the host name")
	}
	if !strings.Contains(text, "env -u GOPRIVATE -u GONOPROXY -u GONOSUMDB -u GOINSECURE GOTOOLCHAIN=local GOFLAGS= GO111MODULE=on GOROOT=$(GO111MODULE_PINNED_GOROOT) GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOVCS='*:off' GOEXPERIMENT= GOFIPS140=off $(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)") {
		t.Fatal("make vuln must close the proxy/checksum ambient state, clear GOFLAGS, name the pinned toolchain, and use the pinned govulncheck version")
	}
	if !strings.Contains(text, "env -u GOPRIVATE -u GONOPROXY -u GONOSUMDB -u GOINSECURE GOTOOLCHAIN=local GOFLAGS= GO111MODULE=on GOROOT=$(GO111MODULE_PINNED_GOROOT) GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOVCS='*:off' GOEXPERIMENT= GOFIPS140=off $(GO) run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)") {
		t.Fatal("make staticcheck must close the proxy/checksum ambient state, clear GOFLAGS, name the pinned toolchain, and use the pinned staticcheck version")
	}
	if !strings.Contains(text, `mkdir -p "$(TMPDIR)"`) {
		t.Fatal(`mkdir TMPDIR must quote the path: HOME can contain spaces`)
	}
	// The scratch dir is shared staging under the ambient umask by default:
	// world-readable and listable, and a predictable stamp name inside it.
	// test-tmpdir must create it owner-only and tighten a pre-existing one.
	if !strings.Contains(text, `chmod 0700 "$(TMPDIR)"`) {
		t.Fatal("test-tmpdir must make the scratch directory owner-only: it stages predictable names every test recipe reads")
	}
	if !strings.Contains(text, "BINDIR ?= $(HOME)/.local/bin") {
		t.Fatal("BINDIR must default to the per-user directory the README install uses, so the documented install is unchanged")
	}
	if !strings.Contains(text, `install -d "$(BINDIR)"`) {
		t.Fatal(`make install must quote destination path: HOME can contain spaces`)
	}
	if !strings.Contains(text, "is not on PATH") {
		t.Fatal("make install must say when the destination is not on PATH")
	}
	if !strings.Contains(text, `cp -p "$(BINDIR)/$(BINARY)" "$(BINDIR)/$(BINARY).previous"`) {
		t.Fatal(`make install must keep the binary it replaces as $(BINARY).previous, the name gauntlet update keeps its copy under, so a locally built install can be rolled back the same way`)
	}
	// POSIX sh has no pipefail, so `sha256sum | cut` reports cut's exit: a
	// failed hash wrote an empty .previous.sha256 and install continued
	// over a rollback copy no digest could verify. The digest is captured
	// and checked non-empty before it is written.
	for _, want := range []string{
		`digest=$$(sha256sum "$(BINDIR)/$(BINARY).previous") || exit 1`,
		`digest=$$(shasum -a 256 "$(BINDIR)/$(BINARY).previous") || exit 1`,
		`[ -n "$${digest%% *}" ]`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("make install must fail when the previous binary's digest cannot be read; missing %q", want)
		}
	}
	if strings.Contains(text, `sha256sum "$(BINDIR)/$(BINARY).previous" | cut`) || strings.Contains(text, `shasum -a 256 "$(BINDIR)/$(BINARY).previous" | cut`) {
		t.Error("make install must not pipe the digest through cut: POSIX sh reports only cut's exit, so a failed hash reads as success")
	}
	// `make help` piped grep into awk the same way: grep finding nothing
	// (exit 1) still printed nothing and exited 0 through awk, so a help
	// target over an unreadable Makefile list passed empty. Grep now
	// writes a file whose failure is checked before awk reads it.
	if !strings.Contains(text, `grep -E '^[a-zA-Z_-]+:.*## .*$$' $(MAKEFILE_LIST) > "$$tmp" ||`) {
		t.Error("make help must check grep's exit before formatting its output, not pipe it into awk under POSIX sh")
	}
}

// A run hands over to an installed binary while it is being replaced, so
// make install may only put a complete one in place.
func TestMakeInstallKeepsTheOldBinaryUntilTheNewOneIsWhole(t *testing.T) {
	root := moduleRoot(t)
	for _, fails := range []bool{false, true} {
		t.Run(fmt.Sprintf("fails=%v", fails), func(t *testing.T) {
			work, tools := t.TempDir(), t.TempDir()
			bin := filepath.Join(work, "bin")
			write := func(path, text string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(path, []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(bin, 0o700); err != nil {
				t.Fatal(err)
			}
			write(filepath.Join(bin, "gauntlet"), "old", 0o700)
			write(filepath.Join(work, "gauntlet"), "new", 0o700)
			if fails {
				write(filepath.Join(tools, "install"), `#!/bin/sh
[ "$1" != -d ] || exit 0
for to; do :; done
printf n > "$to"
exit 1
`, 0o700)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-f", filepath.Join(root, "Makefile"),
				"-o", "build", "install", "BINDIR="+bin)
			cmd.Dir = work
			cmd.Env = append(without(os.Environ(), "MAKEFLAGS="), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if (err != nil) != fails {
				t.Fatalf("make install: %v\n%s", err, out)
			}
			want := "new"
			if fails {
				want = "old"
			}
			if got := readRepoFile(t, filepath.Join(bin, "gauntlet")); got != want {
				t.Errorf("the installed binary holds %q, want %q\n%s", got, want, out)
			}
			entries, err := os.ReadDir(bin)
			if err != nil {
				t.Fatal(err)
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if want := []string{"gauntlet", "gauntlet.previous", "gauntlet.previous.sha256"}; !slices.Equal(names, want) {
				t.Errorf("the directory holds %q, want %q", names, want)
			}
		})
	}
}

// DIST and BINARY are `:=` but overridable on the command line, and the
// release path used them unquoted everywhere: `mkdir -p $(DIST)` on a path
// with a space became `mkdir -p /tmp/gt spaced`, which failed before
// compiling anything, so a `make dist DIST=...` naming a path a user can
// actually have never worked. Every recipe that names them quotes them, and
// the globs keep their `*` outside the quotes, which is what a glob is.
//
// Read from a dry run of the recipes rather than from the source text: a
// quoted and an unquoted spelling differ only in whether the shell would
// re-split it, and the dry run is what the shell will run.
//
// quotedAt reports whether the byte at off in line sits inside a double- or
// single-quoted span. It walks from the start of the line tracking the open
// quote, which is enough for the recipes here: none of them escapes a quote or
// opens one inside an unquoted argument, and one that did would be rewritten by
// hand rather than machine-checked.
func quotedAt(line string, off int) bool {
	var quote byte
	for i := 0; i < off; i++ {
		switch c := line[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '\\':
			i++
		}
	}
	return quote != 0
}

func TestArtifactPathsAreQuoted(t *testing.T) {
	root := moduleRoot(t)
	const dist = "/tmp/gauntlet repro space"
	for _, target := range []string{"clean", "dist", "artifacts"} {
		t.Run(target, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-n", target, "DIST="+dist)
			cmd.Dir = root
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make %s dry run: %v\n%s", target, err, out)
			}
			text := string(out)
			if !strings.Contains(text, `"`+dist) {
				t.Errorf("make %s never names the quoted DIST the caller asked for, so a path with a space word-splits into a different one:\n%s", target, out)
			}
			for line := range strings.SplitSeq(text, "\n") {
				// A message the recipe prints is not an argument the
				// shell splits; every other use of the path is. So
				// quote spans are dropped and only what is left can
				// be an unquoted argument. `cd` and the `[ -s ]`
				// loop read bare names by design and are named
				// here so the check says what it skips.
				if strings.Contains(line, "echo ") {
					continue
				}
				if at := strings.Index(line, "gauntlet repro space"); at >= 0 &&
					!quotedAt(line, at) {
					t.Errorf("make %s names DIST unquoted, so the shell re-splits it into a different path: %s", target, line)
				}
			}
		})
	}
}

// The compiler is the one build input nothing in the build normalizes: a Go
// binary records the version that compiled it, and GOTOOLCHAIN=local compiles
// with whatever is installed. So the exact release is pinned once, in the
// Makefile, and every job installs that one. A workflow that resolved its Go
// from go.mod would follow the `go` line, which is a minimum, and build
// releases with whichever patch came out that week.
func TestGoVersionPinMatchesCI(t *testing.T) {
	root := moduleRoot(t)
	pin := goPinFromMakefile(makefileText(t))
	if pin == "" {
		t.Fatal("Makefile must set GO_VERSION to the exact Go release artifacts are built with")
	}
	dir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var steps int
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		name := ent.Name()
		text := readRepoFile(t, filepath.Join(dir, name))
		if strings.Contains(text, "go-version-file:") {
			t.Errorf("%s: go-version-file resolves the `go` line in go.mod, a minimum; pin go-version to %s", name, pin)
		}
		for line := range strings.SplitSeq(text, "\n") {
			if !strings.Contains(line, "uses: actions/setup-go") {
				continue
			}
			steps++
			if !strings.Contains(text, "go-version: "+pin) {
				t.Errorf("%s: actions/setup-go must install go-version: %s, the pin the Makefile builds release artifacts with", name, pin)
			}
		}
	}
	if steps == 0 {
		t.Fatal("no workflow installs Go")
	}
	// .go-version is the same declaration for gimme/goenv switchers, and
	// nothing else held it to the pin: bump GO_VERSION and every workflow
	// follows while a local switcher keeps installing the old release.
	if got := strings.TrimSpace(readRepoFile(t, filepath.Join(root, ".go-version"))); got != pin {
		t.Errorf(".go-version is %q, Makefile GO_VERSION is %q; bump them together so local switchers install the pinned release", got, pin)
	}
}

// goPinFromMakefile returns the Makefile's GO_VERSION, without the variable's
// `:=` assignment.
func goPinFromMakefile(text string) string {
	for line := range strings.SplitSeq(text, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "GO_VERSION := ")
		if !ok {
			continue
		}
		return strings.TrimSpace(rest)
	}
	return ""
}

// The artifact targets are the ones whose bytes ship, so they are the ones
// that refuse a toolchain the pin does not name. build, test, and check must
// keep working on whatever a contributor has installed.
func TestToolchainPinGatesArtifactTargets(t *testing.T) {
	text := makefileText(t)
	for _, target := range []string{"dist", "repro"} {
		if !strings.Contains(text, target+": | toolchain\n") {
			t.Errorf("make %s must require the toolchain pin; a release is the compiler version recorded in every binary it ships", target)
		}
	}
	for _, target := range []string{"build", "test", "check", "ci"} {
		if strings.Contains(text, "\n"+target+": | toolchain\n") {
			t.Errorf("make %s must not require the toolchain pin; contributors build and test on the toolchain they have", target)
		}
	}
}

func TestMakefileExportsBuildEnvironment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-f", "-", "print-env")
	cmd.Dir = moduleRoot(t)
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		switch key {
		case "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "GOFLAGS", "GOWORK", "GOAMD64", "GOARM64", "GOTOOLCHAIN", "GOOS", "GOARCH", "GOEXPERIMENT", "GOFIPS140", "TMPDIR", "GOENV", "GOPROXY", "GOSUMDB", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOINSECURE", "GOVCS", "GO111MODULE", "GOROOT", "UV_PYTHON", "NODE_OPTIONS", "LC_ALL", "TZ", "GOCACHEPROG", "GOTMPDIR", "CC", "CXX", "GCCGO", "CGO_CFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS", "UV_EXTRA_INDEX_URL", "UV_INDEX_STRATEGY", "SHELLCHECK_OPTS":
			continue
		}
		cmd.Env = append(cmd.Env, env)
	}
	cmd.Env = append(cmd.Env, "GOWORK=/nonexistent/go.work", "GOFLAGS=-buildvcs=false", "GOAMD64=v3", "GOARM64=v9.0", "GOTOOLCHAIN=auto", "GOOS=darwin", "GOARCH=arm64",
		"GOEXPERIMENT=loopvar", "GOFIPS140=inprocess", "GO111MODULE=off", "GOROOT=/nonexistent/goroot", "UV_PYTHON=/nonexistent/python", "NODE_OPTIONS=--require /nonexistent/evil.js", "LC_ALL=xx_YY.UTF-8", "TZ=Pacific/Kiritimati", "TMPDIR="+t.TempDir(), "GOENV=/nonexistent/go/env", "GOPROXY=https://example.invalid", "GOSUMDB=off", "GOPRIVATE=*", "GONOPROXY=*", "GONOSUMDB=*", "GOINSECURE=*", "GOVCS=*:all", "GOCACHEPROG=/nonexistent/cacheprog", "GOTMPDIR=/nonexistent/gotmpdir", "CC=/nonexistent/cc", "CXX=/nonexistent/cxx", "GCCGO=/nonexistent/gccgo", "CGO_CFLAGS=-O0 -fno-stack-protector", "CGO_CXXFLAGS=-O0", "CGO_FFLAGS=-O0", "CGO_LDFLAGS=-Wl,-z,norelro", "UV_EXTRA_INDEX_URL=https://example.invalid/extra", "UV_INDEX_STRATEGY=unsafe-best-match", "SHELLCHECK_OPTS=--exclude=SC2086")
	cmd.Stdin = strings.NewReader(strings.Join([]string{
		"include Makefile",
		"print-env:",
		"\t@printf 'TMPDIR=%s\\n' \"$$TMPDIR\"",
		"\t@printf 'GOFLAGS=%s\\nGOWORK=%s\\nGOAMD64=%s\\nGOARM64=%s\\nGOTOOLCHAIN=%s\\nGOOS=%s\\nGOARCH=%s\\nGOEXPERIMENT=%s\\nGOFIPS140=%s\\nGOENV=%s\\nGOPROXY=%s\\nGOSUMDB=%s\\nGOPRIVATE=%s\\nGONOPROXY=%s\\nGONOSUMDB=%s\\nGOINSECURE=%s\\nGOVCS=%s\\nGO111MODULE=%s\\nGOROOT=%s\\nUV_PYTHON=%s\\nNODE_OPTIONS=%s\\nLC_ALL=%s\\nTZ=%s\\nGOCACHEPROG=%s\\nGOTMPDIR=%s\\nCC=%s\\nCXX=%s\\nGCCGO=%s\\nCGO_CFLAGS=%s\\nCGO_CXXFLAGS=%s\\nCGO_FFLAGS=%s\\nCGO_LDFLAGS=%s\\nUV_EXTRA_INDEX_URL=%s\\nUV_INDEX_STRATEGY=%s\\nSHELLCHECK_OPTS=%s\\n' \"$$GOFLAGS\" \"$$GOWORK\" \"$$GOAMD64\" \"$$GOARM64\" \"$$GOTOOLCHAIN\" \"$$GOOS\" \"$$GOARCH\" \"$$GOEXPERIMENT\" \"$$GOFIPS140\" \"$$GOENV\" \"$$GOPROXY\" \"$$GOSUMDB\" \"$$GOPRIVATE\" \"$$GONOPROXY\" \"$$GONOSUMDB\" \"$$GOINSECURE\" \"$$GOVCS\" \"$$GO111MODULE\" \"$$GOROOT\" \"$$UV_PYTHON\" \"$$NODE_OPTIONS\" \"$$LC_ALL\" \"$$TZ\" \"$$GOCACHEPROG\" \"$$GOTMPDIR\" \"$$CC\" \"$$CXX\" \"$$GCCGO\" \"$$CGO_CFLAGS\" \"$$CGO_CXXFLAGS\" \"$$CGO_FFLAGS\" \"$$CGO_LDFLAGS\" \"$$UV_EXTRA_INDEX_URL\" \"$$UV_INDEX_STRATEGY\" \"$$SHELLCHECK_OPTS\"",
		"",
	}, "\n"))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make print-env: %v\n%s", err, out)
	}
	got := make(map[string]string)
	for line := range strings.SplitSeq(string(out), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			got[key] = value
		}
	}
	if env, want := got["GOFLAGS"], "-mod=readonly"; env != want {
		t.Fatalf("GOFLAGS in a recipe environment: %q, want %q", env, want)
	}
	if env := got["GOWORK"]; env != "off" {
		t.Fatalf("GOWORK in a recipe environment: %q, want \"off\"", env)
	}
	if env := got["GOTOOLCHAIN"]; env != "local" {
		t.Fatalf("GOTOOLCHAIN in a recipe environment: %q, want \"local\"", env)
	}
	for key, want := range map[string]string{"GOAMD64": "v1", "GOARM64": "v8.0", "GOOS": "", "GOARCH": "", "GOEXPERIMENT": "", "GOFIPS140": "off", "TMPDIR": "", "GOENV": "off", "GO111MODULE": "on", "UV_PYTHON": "", "NODE_OPTIONS": "", "LC_ALL": "C", "TZ": "UTC", "GOPROXY": "https://proxy.golang.org", "GOSUMDB": "sum.golang.org", "GOPRIVATE": "", "GONOPROXY": "", "GONOSUMDB": "", "GOINSECURE": "", "GOVCS": "*:off"} {
		if env := got[key]; env != want {
			t.Errorf("%s in a recipe environment: %q, want %q", key, env, want)
		}
	}
	for _, key := range []string{"GOCACHEPROG", "GOTMPDIR", "CC", "CXX", "GCCGO", "CGO_CFLAGS", "CGO_CXXFLAGS", "CGO_FFLAGS", "CGO_LDFLAGS", "UV_EXTRA_INDEX_URL", "SHELLCHECK_OPTS"} {
		if env := got[key]; env != "" {
			t.Errorf("%s in a recipe environment: %q, want \"\": an exported value names the cache program, temp dir, C compiler, or extra index the pinned build must not use", key, env)
		}
	}
	// UV_INDEX_STRATEGY is the one close that cannot be empty: uv parses
	// the env value as its enum, so "" is a hard error rather than the
	// default. It is pinned to first-index, uv's own default, which with
	// UV_INDEX_URL naming PyPI alone resolves exactly as the default did.
	if env := got["UV_INDEX_STRATEGY"]; env != "first-index" {
		t.Errorf("UV_INDEX_STRATEGY in a recipe environment: %q, want \"first-index\": an empty value fails uvx outright and a host-chosen strategy resolves the pinned tools from the wrong index", env)
	}
	if env := got["GOROOT"]; env == "" || env == "/nonexistent/goroot" {
		t.Fatalf("GOROOT in a recipe environment: %q, want the toolchain's own root (resolved from the go binary, never the caller's)", env)
	}
}

// AGENTS.md is loaded into every agent session. The three shipped tag
// sets must be named the way make and CI invoke them: a wrong command
// here is re-run by something that trusts it.
// TestMakefileLevelPinsBeatCommandLine pins the shipped instruction-set
// level against the command line itself. GOFLAGS carries override, so a
// command-line GOFLAGS cannot replace it; the level exports above carry
// none, and a command-line assignment outranks an ordinary := in make, so
// `make GOAMD64=v3` (or a sub-make spelling it beside a target, which
// MAKEOVERRIDES forwards) builds and tests at v3 while every recipe-env
// check still reads the pin. dist would then verify against the moved
// level rather than refuse it, and a local build could fault on a CPU the
// shipped v1 binary runs on. Each pin needs its own override and export,
// the way GOFLAGS has both.
func TestMakefileLevelPinsBeatCommandLine(t *testing.T) {
	text := makefileText(t)
	for _, pin := range []string{"GOAMD64", "GOARM64"} {
		line := ""
		for l := range strings.SplitSeq(text, "\n") {
			trimmed := strings.TrimSpace(l)
			if strings.HasPrefix(trimmed, "export "+pin+" :=") || strings.HasPrefix(trimmed, "override "+pin+" :=") {
				line = trimmed
				break
			}
		}
		if line == "" {
			t.Fatalf("Makefile assigns no %s pin", pin)
		}
		if !strings.HasPrefix(line, "override ") {
			t.Errorf("the %s assignment %q must carry override beside export: a command-line %s outranks the pin and moves the shipped ISA", pin, line, pin)
		}
	}
	const (
		stub    = "include Makefile\nprint-level:\n\t@printf 'GOAMD64=%s GOARM64=%s\\n' \"$$GOAMD64\" \"$$GOARM64\"\n"
		wantAll = "GOAMD64=v1 GOARM64=v8.0"
	)
	for _, args := range [][]string{
		{"GOAMD64=v3"},
		{"GOARM64=v9.0"},
		{"GOAMD64=v3", "GOARM64=v9.0"},
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-f", "-", "print-level")
		cmd.Args = append(cmd.Args, args...)
		cmd.Dir = moduleRoot(t)
		cmd.Env = os.Environ()
		cmd.Stdin = strings.NewReader(stub)
		out, err := cmd.CombinedOutput()
		cancel()
		if err != nil {
			t.Fatalf("make %v print-level: %v\n%s", args, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != wantAll {
			t.Errorf("make %v print-level = %q, want the pins %q: the command line moved the shipped ISA level", args, got, wantAll)
		}
	}
}

func TestAgentsMdDocumentsTheThreeTagSets(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !strings.Contains(text, "TAGS=notoktop") {
		t.Fatal("AGENTS.md must name TAGS=notoktop (drops transcript reading)")
	}
	if !strings.Contains(text, "`TAGS=`") {
		t.Fatal("AGENTS.md must name TAGS= (empty tags: drops the sqlite driver)")
	}
	if strings.Contains(text, "drop both") {
		t.Fatal("AGENTS.md must not treat TAGS=notoktop as dropping toktop and sqlite together; TAGS= is the sqlite-off build")
	}
	// `TAGS=notoktop` alone carries no `sqlite` tag either, so its build
	// reports crush as reading nothing (see `crushNote`); only a build
	// carrying both tags reads crush's database. Naming the bare
	// notoktop build as keeping crush usage would send a contributor to
	// a mode that has no driver in it.
	if !strings.Contains(text, "carrying both tags") {
		t.Fatal("AGENTS.md must say the sqlite driver reads crush only in a build carrying both tags")
	}
}

// AGENTS.md is loaded into every agent session and is the first description
// of CI a contributor reads. Two claims here drifted once each: the dist job
// read as Linux-only beside a `repro-macos` job that also runs `artifacts`
// and `smoke`, and `make check-scripts`' wrangler dry run read as prose
// beside the `site-check` target that `TestSiteCheckRunsInCIScriptsJobAnd-
// CheckScripts` holds. Pin the corrected spellings so the next workflow or
// Makefile rename fails here, naming the rules file, not only in CI.
func TestAgentsMdDocumentsCIAndCheckScripts(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, tc := range []struct {
		want string
		msg  string
	}{
		{"repro-macos", "AGENTS.md must name repro-macos (the dist job's macOS leg runs artifacts, smoke, and repro)"},
		{"`make site-check`", "AGENTS.md must name `make site-check` as part of make check-scripts"},
		{"`-checks=all`", "AGENTS.md must name staticcheck's -checks=all (make check runs every check, not the default set)"},
		{"shellcheck stays warn-only", "AGENTS.md must say shellcheck stays warn-only in CI (only the node pin fails there)"},
	} {
		if !strings.Contains(text, tc.want) {
			t.Error(tc.msg)
		}
	}
}

// CLAUDE.md is the same rules file for a different host, and a copy of it
// would be loaded and edited separately: the two drift, and every session pays
// for both. The link is the whole mechanism, so it is what the test holds.
func TestClaudeMdLinksToAgentsMd(t *testing.T) {
	link := filepath.Join("..", "..", "CLAUDE.md")
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("CLAUDE.md must exist as a symlink to AGENTS.md: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("CLAUDE.md is a regular file, not a symlink to AGENTS.md; replace it with the link rather than editing a second copy")
	}
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}
	if target != "AGENTS.md" {
		t.Fatalf("CLAUDE.md points at %q, want the relative \"AGENTS.md\"", target)
	}
}

func TestMakefileVulnScansSelectedTags(t *testing.T) {
	goPin := goPinFromMakefile(makefileText(t))
	if goPin == "" {
		t.Fatal("Makefile must pin GO_VERSION for the fetched govulncheck")
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "default", want: "-tags sqlite ./..."},
		{name: "bare", args: []string{"TAGS="}, want: "./..."},
		{name: "notoktop", args: []string{"TAGS=notoktop"}, want: "-tags notoktop ./..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			args := append([]string{"--no-print-directory", "-n", "vuln", "GO=go", "GOVULNCHECK_VERSION=v1.7.0", "GO_VERSION=" + goPin}, tc.args...)
			cmd := exec.CommandContext(ctx, "make", args...)
			cmd.Dir = moduleRoot(t)
			for _, env := range os.Environ() {
				key, _, _ := strings.Cut(env, "=")
				switch key {
				case "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES", "TAGS":
					continue
				}
				cmd.Env = append(cmd.Env, env)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make vuln dry run: %v\n%s", err, out)
			}
			// The scan command is the last recipe line; the order-only
			// prerequisites above it (the scratch directory the go command
			// refuses to start without) are not part of this contract.
			printed := strings.Split(strings.TrimSpace(string(out)), "\n")
			got := strings.Join(strings.Fields(printed[len(printed)-1]), " ")
			want := "env -u GOPRIVATE -u GONOPROXY -u GONOSUMDB -u GOINSECURE GOTOOLCHAIN=local GOFLAGS= GO111MODULE=on GOROOT=" + pinnedGOROOT(t) + " GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOVCS='*:off' GOEXPERIMENT= GOFIPS140=off go run golang.org/x/vuln/cmd/govulncheck@v1.7.0 " + tc.want
			if got != want {
				t.Fatalf("scan command:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// staticcheck is fetched rather than installed, so the version a run uses is
// the one the Makefile records: a recipe that dropped the pin would resolve
// whatever the proxy serves that week, and a green tree would stop meaning
// the same thing twice. It reads the same TAGS variable vet does, so one of
// the three shipped configurations can be checked on its own.
//
// -checks=all is the other half of that contract. The default set leaves the
// style and quickfix groups off, so a doc comment that stopped naming the
// symbol it documents, or a missed simplification, would never fail a run;
// the tree passes every check the tool carries, so the whole set runs.
func TestMakefileStaticcheckIsPinnedAndScansSelectedTags(t *testing.T) {
	pin := makefilePin(makefileText(t), "STATICCHECK_VERSION")
	if pin == "" {
		t.Fatal("the Makefile does not pin STATICCHECK_VERSION, so make check resolves whatever the proxy serves")
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "default", want: "-checks=all -tags sqlite ./..."},
		{name: "bare", args: []string{"TAGS="}, want: "-checks=all ./..."},
		{name: "notoktop", args: []string{"TAGS=notoktop"}, want: "-checks=all -tags notoktop ./..."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			args := append([]string{"--no-print-directory", "-n", "staticcheck", "GO=go", "STATICCHECK_VERSION=" + pin, "GO_VERSION=" + goPinFromMakefile(makefileText(t))}, tc.args...)
			cmd := exec.CommandContext(ctx, "make", args...)
			cmd.Dir = moduleRoot(t)
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make staticcheck dry run: %v\n%s", err, out)
			}
			// The analyzer command is the last recipe line; the order-only
			// prerequisite above it (the scratch directory the go command
			// refuses to start without) is not part of this contract.
			printed := strings.Split(strings.TrimSpace(string(out)), "\n")
			got := strings.Join(strings.Fields(printed[len(printed)-1]), " ")
			want := "env -u GOPRIVATE -u GONOPROXY -u GONOSUMDB -u GOINSECURE GOTOOLCHAIN=local GOFLAGS= GO111MODULE=on GOROOT=" + pinnedGOROOT(t) + " GOPROXY=https://proxy.golang.org GOSUMDB=sum.golang.org GOVCS='*:off' GOEXPERIMENT= GOFIPS140=off go run honnef.co/go/tools/cmd/staticcheck@" + pin + " " + tc.want
			if got != want {
				t.Fatalf("analysis command:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// The gofmt of the toolchain on PATH, asked of the toolchain rather than
// read off the test binary. runtime.GOROOT is deprecated: it is the root the
// running binary was built with, not the one whose gofmt the Makefile
// invokes, and the two differ whenever the test runs under a toolchain
// wrapper or a rebuilt binary.
func toolchainGofmt(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "env", "GOROOT").Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	return filepath.Join(strings.TrimSpace(string(out)), "bin", "gofmt")
}

// pinnedGOROOT is the root the Makefile exports for a recipe: the running
// toolchain's own root (`go env GOROOT`), queried the guarded way the header
// queries it so an ambient GOROOT cannot move the answer.
func pinnedGOROOT(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "GOROOT")
	env := []string{"GOENV=off", "GOTOOLCHAIN=local"}
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if k == "GOROOT" || k == "GO111MODULE" || k == "GOEXPERIMENT" || k == "GOFIPS140" || k == "GOENV" || k == "GOTOOLCHAIN" {
			continue
		}
		env = append(env, kv)
	}
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go env GOROOT: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// Every target reads the Makefile, so what it asks of go while reading must not
// fetch a toolchain newer than the installed one, which is what go does when
// GOTOOLCHAIN is not set: make before 4.4 exports nothing to a $(shell).
func TestMakefileProbesFetchNoToolchain(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	fake := filepath.Join(dir, "go")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$GOTOOLCHAIN $*\" >> '"+calls+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "help", "GO="+fake)
	cmd.Dir = moduleRoot(t)
	for _, kv := range os.Environ() {
		switch key, _, _ := strings.Cut(kv, "="); key {
		case "GOTOOLCHAIN", "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES":
		default:
			cmd.Env = append(cmd.Env, kv)
		}
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make help: %v\n%s", err, out)
	}
	got, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(got)) {
		if !strings.HasPrefix(line, "local env ") {
			t.Errorf("a probe ran go as %q, want GOTOOLCHAIN=local", strings.TrimSpace(line))
		}
	}
}

func TestMakefileFmtWithSpacedToolchainPath(t *testing.T) {
	dir := t.TempDir()
	formatter := filepath.Join(dir, "go fmt")
	if err := os.Symlink(toolchainGofmt(t), formatter); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefileText(t)), 0o600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "sample.go")
	if err := os.WriteFile(source, []byte("package sample\nvar value=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// `make fmt` runs the toolchain-min preflight, which reads the minimum
	// from go.mod in the working directory; the scratch tree has none, so
	// it stands in with the module root's own go line.
	minimum, err := os.ReadFile(filepath.Join(moduleRoot(t), "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(minimum)) {
		if strings.HasPrefix(line, "go ") {
			if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "fmt", "GOFMT="+formatter, "GOFILES=sample.go")
	cmd.Dir = dir
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		switch key {
		case "MAKEFLAGS", "MFLAGS", "MAKEOVERRIDES":
			continue
		}
		cmd.Env = append(cmd.Env, env)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make fmt: %v\n%s", err, out)
	}
	got, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if want := "package sample\n\nvar value = 1\n"; string(got) != want {
		t.Fatalf("formatted source = %q, want %q", got, want)
	}
}

func TestMakefileCheckAlwaysAnalyzesShippedTags(t *testing.T) {
	for _, tags := range []string{"sqlite", "", "notoktop"} {
		t.Run("tags="+tags, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-n", "check", "TAGS="+tags, "GO=go", "GOFMT=gofmt", "GOFILES=.", "MAKE=make")
			cmd.Dir = moduleRoot(t)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make check dry run: %v\n%s", err, out)
			}
			var analysis []string
			for line := range strings.SplitSeq(string(out), "\n") {
				// The go fix legs carry the shell guard that names the command
				// to apply the rewrites, so the recorded command is the line up
				// to it, with the recipe's silencing @ stripped. `check` is one
				// shell, so a leg can follow a `; \` chain on its own line; a
				// bare `go vet`/`make staticcheck` can join it the same way, so
				// each `;`-separated chunk is read on its own.
				for chunk := range strings.SplitSeq(line, ";") {
					cmd, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(chunk), "@"), " ||")
					cmd = strings.TrimSpace(cmd)
					switch {
					case strings.HasPrefix(cmd, "go fix "), strings.HasPrefix(cmd, "go vet "):
						analysis = append(analysis, cmd)
					case strings.HasPrefix(cmd, "make --no-print-directory staticcheck"):
						analysis = append(analysis, cmd)
					}
				}
			}
			want := strings.Join([]string{
				"go fix -diff -tags sqlite ./...",
				"go fix -diff ./...",
				"go fix -diff -tags notoktop ./...",
				"go vet -tags sqlite ./...",
				"go vet ./...",
				"go vet -tags notoktop ./...",
				"make --no-print-directory staticcheck TAGS=sqlite",
				"make --no-print-directory staticcheck TAGS=",
				"make --no-print-directory staticcheck TAGS=notoktop",
			}, "\n")
			if got := strings.Join(analysis, "\n"); got != want {
				t.Fatalf("analysis commands:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

// A failed `make check` leg says how long the run took, counted from a stamp
// the first recipe line wrote. A stamp that is gone by then must be named, not
// read as zero, which reported a run as old as the epoch.
func TestMakefileCheckTimesAFailedLeg(t *testing.T) {
	for _, tc := range []struct {
		name, onVet string
		unreadable  bool
	}{
		{name: "stamp present", onVet: "true"},
		{name: "stamp gone", onVet: "rm -f", unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scratch := t.TempDir()
			// Stands in for both go and gofmt: every command passes until vet.
			tool := filepath.Join(t.TempDir(), "go")
			script := "#!/bin/sh\ncase \"$1\" in\nenv) exec go \"$@\" ;;\nvet) " + tc.onVet + " '" + scratch + "'/check-started-*; exit 1 ;;\nesac\n"
			if err := os.WriteFile(tool, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "check",
				"GO="+tool, "GOFMT="+tool, "GOFILES=.", "TMPDIR="+scratch)
			cmd.Dir = moduleRoot(t)
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make check passed over a failing vet:\n%s", out)
			}
			m := regexp.MustCompile(`failed during vet \(sqlite\) after (\d+)s started (\d+)`).FindSubmatch(out)
			if m == nil {
				t.Fatalf("make check did not name the failed leg:\n%s", out)
			}
			if elapsed, err := strconv.Atoi(string(m[1])); err != nil || elapsed > 600 {
				t.Errorf("the leg reports %ss since %s, want this run's own time:\n%s", m[1], m[2], out)
			}
			if got := strings.Contains(string(out), "start stamp unreadable"); got != tc.unreadable {
				t.Errorf("unreadable stamp named = %v, want %v:\n%s", got, tc.unreadable, out)
			}
		})
	}
}

// Two clones share the scratch directory. A target that removes and refills a
// directory of its own there takes it from the clone still linting or building
// in it, unless the path names the checkout.
func TestMakefileScratchPathsNameTheCheckout(t *testing.T) {
	for _, target := range []string{"check-workflow-shell", "check-readme-shell", "repro"} {
		t.Run(target, func(t *testing.T) {
			recipes := map[string]bool{}
			for range 2 {
				dir := t.TempDir()
				if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefileText(t)), 0o600); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-n", target)
				cmd.Dir = dir
				cmd.Env = cleanMakeEnv()
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("make %s dry run: %v\n%s", target, err, out)
				}
				recipes[string(out)] = true
			}
			if len(recipes) != 2 {
				t.Errorf("make %s uses the same paths in two checkouts:\n%v", target, recipes)
			}
		})
	}
}

// A require nobody imports is still downloaded, still hashed, and still in
// the module graph, and -mod=readonly stops a build from noticing. `make
// check` asks the module graph itself, with -diff so the check cannot become
// the edit it is checking for.
func TestMakefileCheckVerifiesModuleManifests(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "check: tidy\n") {
		t.Fatal("make check must run the tidy target, or an untidy go.mod ships without a build noticing")
	}
	if !strings.Contains(text, "$(GO) mod tidy -diff") {
		t.Fatal("make tidy must ask for the diff rather than applying it, so a check never rewrites go.mod or go.sum")
	}
	if strings.Contains(text, "$(GO) mod tidy\n") {
		t.Fatal("a bare 'go mod tidy' would rewrite the manifests from whatever target ran it")
	}
}

// The dry run has to name the command, not just declare the target: a
// prerequisite that no rule defines makes `make check` fail, not pass, so
// this is about the recipe being reachable at all.
func TestMakefileTidyIsReachableFromCheck(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-n", "check", "GO=go", "GOFMT=gofmt", "GOFILES=.")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make check dry run: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "mod tidy -diff") {
		t.Fatalf("make check does not reach go mod tidy -diff:\n%s", out)
	}
}

// make ci is the one local command that covers the pull-request Go job.
func TestMakefileHasCITarget(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "\nci: check test ##") {
		t.Fatal("make ci must run check then test, the Go checks a pull request runs")
	}
}

// The full local verification is otherwise a sentence in CONTRIBUTING that
// names five commands, which is how a leg gets skipped and the failure only
// appears after push. make verify runs them, all three tag legs included.
func TestMakefileHasVerifyTarget(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "\nverify: check check-scripts ##") {
		t.Fatal("make verify must run check and check-scripts, the two static pull-request jobs")
	}
	for _, want := range []string{
		"\t$(MAKE) test\n",
		"\t$(MAKE) test TAGS=\n",
		"\t$(MAKE) test TAGS=notoktop\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("make verify missing recipe line %q", want)
		}
	}
}

// A fresh clone had no single entry point: doctor, build, and a first
// package run was three commands in CONTRIBUTING, in order, by hand. setup
// runs them so the first failure names the missing prerequisite once.
//
// Setup gates on doctor-core, not the whole-machine doctor: a fresh clone
// that lacks only a screenshot browser, ImageMagick, or the script-lint
// tools setup never runs must still build and prove the loop, or the
// documented first command fails on a machine that could have built.
func TestMakefileHasSetupTarget(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "\nsetup: ##") {
		t.Fatal("make setup must be the documented fresh-clone entry point")
	}
	for _, want := range []string{
		"\t$(MAKE) doctor-core\n",
		"\t$(MAKE) build\n",
		"\t$(MAKE) test-pkg PKG=./internal/prompt\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("make setup missing recipe line %q", want)
		}
	}
	if strings.Contains(text, "\t$(MAKE) doctor\n") {
		t.Error("make setup must gate on doctor-core, not the whole-machine doctor: setup never runs the screenshot, release, or script-lint targets doctor also probes")
	}
	recipe := makefileRecipe(text, "doctor")
	if !strings.Contains(recipe, "DOCTOR_CORE") {
		t.Error("make doctor must honour DOCTOR_CORE so doctor-core can skip the prerequisites setup never uses")
	}
	if core := makefileRecipe(text, "doctor-core"); !strings.Contains(core, "DOCTOR_CORE=1") {
		t.Error("make doctor-core must run doctor with DOCTOR_CORE=1")
	}
}

// Missing uvx, shellcheck, node, or gofmt used to surface as a bare "command not found".
func TestMakefileCheckScriptsPreflight(t *testing.T) {
	text := makefileText(t)
	for _, want := range []string{
		"uvx not found",
		"shellcheck not found",
		"node not found",
		"gofmt not found",
		"uvx ruff@$(RUFF_VERSION) check scripts",
		"uvx ruff@$(RUFF_VERSION) format --check scripts",
		"uvx --with rich==$(RICH_VERSION) ty@$(TY_VERSION) check scripts",
		"uvx yamllint@$(YAMLLINT_VERSION) --strict .github",
		"node --check examples/zcode/macos/zcode-keyring.cjs",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile missing %q", want)
		}
	}
}

// `make test-pkg` promises one package. With PKG unset it used to fall back
// to ./... and run the whole suite under that name, so the target meant for
// the fast loop was the slow one.
func TestMakefileTestPkgRefusesToRunEveryPackage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-pkg")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("make test-pkg with no PKG ran the whole tree instead of refusing:\n%s", out)
	}
	if !strings.Contains(string(out), "make test-pkg PKG=./internal/prompt") {
		t.Fatalf("make test-pkg must name the invocation that works:\n%s", out)
	}
}

// The other direction. `make test PKG=./internal/prompt` took the package and
// ran ./... under the race detector without saying so, which is the six-minute
// gate the per-package targets exist to avoid, reached by typing the PKG the
// docs describe on the target whose name matches them.
func TestMakefileTestRefusesAPackage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test", "PKG=./internal/humanize")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("make test with a PKG ran the whole tree instead of refusing:\n%s", out)
	}
	if !strings.Contains(string(out), "make test-pkg PKG=./internal/humanize") {
		t.Fatalf("make test must name the invocation that runs one package:\n%s", out)
	}
}

// PKG=./... is the whole tree written out, which is what a sub-make of the
// gate passes, so the refusal above cannot be the whole story. A RUN that
// matches nothing ends the run at the selection check, which is the point
// where the guard would have fired had it fired at all.
func TestMakefileTestAcceptsTheWholeTreeAsAPackage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test",
		"PKG=./...", "RUN=TestNoSuchTestNameAnywhere")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, _ := cmd.CombinedOutput()
	if strings.Contains(string(out), "takes no PKG") {
		t.Fatalf("make test PKG=./... is the whole tree and must not be refused:\n%s", out)
	}
	if !strings.Contains(string(out), "no test matches RUN=") {
		t.Fatalf("make test PKG=./... must reach the test run, not stop at the guard:\n%s", out)
	}
}

// `go test -run` exits 0 when the pattern selects nothing, so a mistyped test
// name reported a pass. Both targets that take RUN must turn that into a
// failure that names the pattern and how to list the real names.
func TestMakefileTestRefusesARunThatSelectsNothing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-pkg",
		"PKG=./internal/humanize", "RUN=TestNoSuchTestNameAnywhere")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("make test-pkg with a RUN that matches nothing reported success:\n%s", out)
	}
	if !strings.Contains(string(out), "TestNoSuchTestNameAnywhere") {
		t.Fatalf("the failure must name the pattern that selected nothing:\n%s", out)
	}
	if !strings.Contains(string(out), "-list") {
		t.Fatalf("the failure must say how to list the real test names:\n%s", out)
	}
}

// The command the failure prints is the only recovery a contributor has, so
// it is run here rather than believed: it named an empty PKG and a bare `.`
// regexp, which the go command reads as the module root and answers "no Go
// files" while listing nothing.
func TestMakefileTestPrintsAListCommandThatRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-pkg",
		"PKG=./internal/humanize", "RUN=TestNoSuchTestNameAnywhere")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("make test-pkg with a RUN that matches nothing reported success:\n%s", out)
	}

	const prefix = "test: list the candidates with: "
	var listed string
	for line := range strings.Lines(string(out)) {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), prefix); ok {
			listed = strings.TrimSpace(after)
		}
	}
	if listed == "" {
		t.Fatalf("the failure must print the listing command after %q:\n%s", prefix, out)
	}

	run := exec.CommandContext(ctx, "sh", "-c", listed)
	run.Dir = moduleRoot(t)
	run.Env = cleanMakeEnv()
	names, err := run.CombinedOutput()
	if err != nil {
		t.Fatalf("the listing command the failure prints does not run: %s\n%s", listed, names)
	}
	if !strings.Contains(string(names), "Test") {
		t.Fatalf("the listing command names no tests: %s\n%s", listed, names)
	}
}

// A package whose tests really do match must still pass, so the guard above
// cannot be satisfied by refusing everything. Exit zero alone would also
// pass a recipe that drops RUN (go test then passes with every test run and
// no === RUN line for the named one would still be missing) and one that
// runs nothing at all, so the named test must appear in the output and no
// other test in the package may run under it.
func TestMakefileTestPkgRunsAMatchingTest(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-pkg",
		"PKG=./internal/humanize", "RUN=TestDuration")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make test-pkg PKG=./internal/humanize RUN=TestDuration: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "=== RUN   TestDuration\n") {
		t.Fatalf("make test-pkg RUN=TestDuration never ran TestDuration:\n%s", out)
	}
	if strings.Contains(string(out), "=== RUN   TestPlural\n") {
		t.Fatalf("make test-pkg RUN=TestDuration ran tests outside the pattern:\n%s", out)
	}
}

// `make test RUN=TestName` is the documented one-test-anywhere loop: the
// pattern lives in one package, so every other package reports
// `[no tests to run]` and that shape must pass, while a pattern matching
// nowhere still fails.
func TestMakefileTestRunPassesWhenOnePackageMatches(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test", "RUN=TestDuration")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make test RUN=TestDuration: %v\n%s", err, out)
	}
	cmd = exec.CommandContext(ctx, "make", "--no-print-directory", "test", "RUN=TestNoSuchTestNameAnywhere")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("make test RUN=TestNoSuchTestNameAnywhere reported success:\n%s", out)
	}
	if !strings.Contains(string(out), "no test matches RUN=") {
		t.Fatalf("the failure must name the pattern:\n%s", out)
	}
}

// `make test-fast` exists to cut the wait between two edits, so it drops only
// the race detector. Everything else it passes has to match
// what `test-pkg` passes, build tags above all: a bare `go test` leaves those
// off and runs the no-database build, which is the trap the target replaces.
func TestMakefileTestFastDropsOnlyTheRaceDetector(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	flags := func(target string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "--dry-run", target,
			"PKG=./internal/humanize")
		cmd.Dir = moduleRoot(t)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make --dry-run %s: %v\n%s", target, err, out)
		}
		return string(out)
	}

	// Only the expanded `go test` line counts: the shared recipe now
	// carries a guard whose echo text names -race, and a dry run prints
	// that text whether or not the flag reaches the compiler.
	goTestLine := func(dry string) string {
		t.Helper()
		// The recipe is one physical line holding both the guard and the
		// invocation; the `{ TMPDIR=... go test ...;` segment is the part
		// that reaches the compiler.
		start := strings.Index(dry, "{ TMPDIR=")
		if start < 0 {
			t.Fatalf("dry run carries no go test invocation:\n%s", dry)
		}
		rest := dry[start:]
		before, _, ok := strings.Cut(rest, "; echo")
		if !ok {
			t.Fatalf("dry run carries no go test invocation:\n%s", dry)
		}
		return before
	}

	fast := goTestLine(flags("test-fast"))
	if strings.Contains(fast, "-race") {
		t.Fatalf("make test-fast still passes -race, so it is the slow loop under a new name:\n%s", fast)
	}
	if !strings.Contains(fast, "-tags sqlite") {
		t.Fatalf("make test-fast dropped the build tags, so it tests a configuration nothing ships:\n%s", fast)
	}
	if !strings.Contains(fast, "-shuffle=on") {
		t.Fatalf("make test-fast dropped -shuffle=on, so it is not the run test-pkg does:\n%s", fast)
	}
	if !strings.Contains(goTestLine(flags("test-pkg")), "-race") {
		t.Fatal("make test-pkg no longer passes -race, so the gate a contributor runs before pushing stopped checking for races")
	}
}

// A fast target that quietly stopped running, or that grew a divergence from
// the recipe it shares, would read as a passing loop. As with test-pkg,
// exit zero alone proves neither: the named test must appear in the output
// and no other test in the package may run under the pattern.
func TestMakefileTestFastRunsAMatchingTest(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-fast",
		"PKG=./internal/humanize", "RUN=TestDuration")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make test-fast PKG=./internal/humanize RUN=TestDuration: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "=== RUN   TestDuration\n") {
		t.Fatalf("make test-fast RUN=TestDuration never ran TestDuration:\n%s", out)
	}
	if strings.Contains(string(out), "=== RUN   TestPlural\n") {
		t.Fatalf("make test-fast RUN=TestDuration ran tests outside the pattern:\n%s", out)
	}
}

// It takes the package it is named for, on the same terms test-pkg does.
func TestMakefileTestFastRefusesToRunEveryPackage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-fast")
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("make test-fast with no PKG ran the whole tree instead of refusing:\n%s", out)
	}
	if !strings.Contains(string(out), "make test-fast PKG=./internal/prompt") {
		t.Fatalf("make test-fast must name the invocation that works:\n%s", out)
	}
}

// The Makefile exports the build environment, so a test that shells out to it
// inherits a command line the caller never wrote. PKG and RUN go with
// MAKEFLAGS: make exports a command-line variable to every recipe, so the
// documented `make test-pkg PKG=./cmd/gauntlet` reached the nested
// `make test-pkg` with PKG set, the guard never fired, and the package ran
// itself until the test binary's timeout killed it. TAGS and MAKEOVERRIDES
// also go: each nested check must use its own requested build configuration.
var cleanMakeEnvOnce = sync.OnceValue(func() []string {
	var env []string
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "MAKEFLAGS", "MFLAGS", "MAKELEVEL", "MAKEOVERRIDES", "TAGS", "PKG", "RUN", "SHOT_DIR":
			continue
		}
		env = append(env, entry)
	}
	return env
})

func cleanMakeEnv() []string {
	return slices.Clone(cleanMakeEnvOnce())
}

// GOTOOLCHAIN is pinned to local, so a Go older than the `go` line in go.mod
// fails inside the go command with a message about a knob the caller never
// set. The preflight has to name the minimum instead, and the dev targets have
// to run it: the minimum is not the release pin `toolchain` gates.
func TestMakefileToolchainMinNamesTheGoRequirement(t *testing.T) {
	text := makefileText(t)
	for _, target := range []string{"build", "check"} {
		if !strings.Contains(text, "\n"+target+": | toolchain-min\n") {
			t.Errorf("make %s must run the toolchain-min preflight", target)
		}
	}
	for _, want := range []string{
		"the go line in go.mod",
		"go.dev/dl/",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile toolchain-min missing %q", want)
		}
	}
	// GOTOOLCHAIN is overridden and exported as local above, so advice to pass
	// GOTOOLCHAIN=auto (command line or environment) cannot take effect:
	// `make toolchain-min GOTOOLCHAIN=auto` still runs local. The refusal
	// must not name a knob the Makefile overrules.
	if strings.Contains(text, "pass GOTOOLCHAIN=auto") || strings.Contains(text, "let go fetch it") || strings.Contains(text, "let $(GO) fetch") {
		t.Error("Makefile must not advise passing GOTOOLCHAIN=auto: the override pin to local defeats it")
	}
	// A stub go stands in for the toolchain the contributor has, so the
	// comparison is exercised without installing one.
	stub := func(t *testing.T, version string) string {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "go")
		// toolchain-min also asks for a writable build cache; a scratch one stands in.
		script := "#!/bin/sh\n[ \"$1 $2\" = \"env GOVERSION\" ] && echo " + version + " && exit 0\n" +
			"[ \"$1 $2\" = \"env GOCACHE\" ] && echo " + dir + " && exit 0\nexit 1\n"
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	root := moduleRoot(t)
	for _, tc := range []struct {
		version string
		wantErr bool
	}{
		{version: "go1.27.5"},
		{version: "go1.27.4", wantErr: true},
		{version: "go1.28.1"},
		{version: "go1.27.5-X:nodwarf5"},
		{version: "go1.26.3", wantErr: true},
		{version: "go1.26.3-X:nodwarf5", wantErr: true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "toolchain-min",
				"GO="+stub(t, tc.version), "GOFMT=gofmt")
			cmd.Dir = root
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("toolchain-min accepted %s:\n%s", tc.version, out)
				}
				if !strings.Contains(string(out), "1.27.5") {
					t.Fatalf("the failure must name the minimum:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("toolchain-min rejected %s: %v\n%s", tc.version, err, out)
			}
		})
	}
}

func TestMakefileTestPreflight(t *testing.T) {
	text := makefileText(t)
	for _, want := range []string{
		"C compiler",
		"not found on PATH",
		"CGO_ENABLED=1",
		"-run '$(RUN)'",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile missing %q", want)
		}
	}
}

func TestMakefileFmtScriptsTarget(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "fmt-scripts: ## rewrite scripts with ruff format") {
		t.Fatal("Makefile missing fmt-scripts target")
	}
	if !strings.Contains(text, "uvx ruff@$(RUFF_VERSION) format scripts") {
		t.Fatal("Makefile fmt-scripts must invoke ruff format with pinned version")
	}
}

// The asset name has three would-be sources of truth: the Makefile's dist
// target, the two release workflows' smoke tests, and the runtime lookup in
// internal/selfupdate. The workflows must run the Makefile's check, which
// resolves the asset through host-artifact, or a rename leaves a job running a
// path that no longer exists.
func TestReleaseSmokeTestsAskTheMakefileForTheAsset(t *testing.T) {
	root := moduleRoot(t)
	for _, workflow := range []string{"ci.yml", "release.yml"} {
		t.Run(workflow, func(t *testing.T) {
			text := readRepoFile(t, filepath.Join(root, ".github", "workflows", workflow))
			if !strings.Contains(text, "make smoke VERSION=") {
				t.Errorf("%s: the smoke test must run `make smoke`, the one implementation of the check", workflow)
			}
			if strings.Contains(text, "gauntlet_${version}_linux_amd64") || strings.Contains(text, "dist/gauntlet_ci_linux_amd64") {
				t.Errorf("%s: the smoke test restates the asset name; make host-artifact owns it", workflow)
			}
		})
	}
}

// The check the two workflows share must live in the Makefile, ask
// host-artifact for the asset, and compare what the binary reports against the
// version it was stamped with. A workflow that inlines the comparison again
// is the duplication this target exists to end. Smoke compares the full
// reported mode: lead word, tags, platform, cgo, level, and buildmode.
func TestSmokeTargetRunsTheHostArtifact(t *testing.T) {
	recipe := makefileRecipe(makefileText(t), "smoke")
	if recipe == "" {
		t.Fatal("Makefile smoke target has no recipe")
	}
	for _, want := range []string{
		"host-artifact VERSION=$(VERSION)",
		`"$$binary" version`,
		`[ "$$got" = "$$want" ]`,
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make smoke missing %q", want)
		}
	}
}

// The target has to pass on a binary that reports the stamped version and
// fail on one that does not, or the workflows run a check that decides
// nothing. DIST points the recipe at a stand-in, so no cross-compilation is
// needed to drive the real target. A second stand-in answers for the
// toolchain's default experiments: distributions build Go with a non-empty
// set (nodwarf5), which every binary it links then records.
func TestSmokePassesAndFailsOnWhatTheBinaryReports(t *testing.T) {
	const version = "1.2.3"
	for _, experiments := range []string{"", "nodwarf5"} {
		t.Run("experiments="+experiments, func(t *testing.T) {
			goTool := filepath.Join(t.TempDir(), "go")
			script := "#!/bin/sh\n[ \"$*\" = \"env GOEXPERIMENT\" ] && { echo '" + experiments + "'; exit 0; }\nexec go \"$@\"\n"
			if err := os.WriteFile(goTool, []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			smokeStampCases(t, version, experiments, goTool)
		})
	}
}

// smokeStampCases drives make smoke over stand-in assets under goTool, whose
// `go env GOEXPERIMENT` answers experiments.
func smokeStampCases(t *testing.T, version, experiments, goTool string) {
	// What a shipped binary built on this host reports: the default tags,
	// the platform, cgo off, the pinned instruction-set level, the link mode,
	// and the toolchain's default experiments.
	base := "plain+tags=sqlite+" + runtime.GOOS + "/" + runtime.GOARCH + "+cgo=0"
	switch runtime.GOARCH {
	case "amd64":
		base += "+amd64=v1"
	case "arm64":
		base += "+arm64=v8.0"
	}
	link, otherLink := "+buildmode=pie", "+buildmode=exe"
	if runtime.GOOS == "linux" {
		link, otherLink = otherLink, link
	}
	exp, otherExp := "", "+experiments=simd"
	if experiments != "" {
		exp, otherExp = "+experiments="+experiments, ""
	}
	stamped := func(mode string) string { return "gauntlet " + version + " (" + mode + ")" }
	for _, tc := range []struct {
		name    string
		reports string
		wantErr bool
	}{
		{name: "stamped plain", reports: stamped(base + link + exp)},
		// A bare "(plain)" names none of the build inputs a shipped binary
		// records, so it is not the asset dist built.
		{name: "stamped plain without inputs", reports: stamped("plain"), wantErr: true},
		{name: "stamped plain with other gcflags", reports: stamped(base + link + exp + "+gcflags=all=-N"), wantErr: true},
		{name: "stamped plain at the wrong link mode", reports: stamped(base + otherLink + exp), wantErr: true},
		{name: "stamped plain without its link mode", reports: stamped(base + exp), wantErr: true},
		{name: "stamped plain at another experiment set", reports: stamped(base + link + otherExp), wantErr: true},
		// A release asset reporting an instrumented mode is not the plain
		// build its name claims, even at the right version: smoke refuses
		// it so a race/cover binary never stands in for a shipped figure.
		{name: "stamped but race", reports: stamped("race"), wantErr: true},
		{name: "stamped with no mode", reports: "gauntlet " + version, wantErr: true},
		{name: "wrong version", reports: "gauntlet 0.0.1 (" + base + link + exp + ")", wantErr: true},
		{name: "not the binary", reports: "segfault", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dist := t.TempDir()
			asset := filepath.Join(dist, "gauntlet_"+version+"_"+runtime.GOOS+"_"+runtime.GOARCH)
			if err := os.WriteFile(asset, []byte("#!/bin/sh\necho '"+tc.reports+"'\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "smoke",
				"VERSION="+version, "DIST="+dist, "GO="+goTool)
			cmd.Dir = moduleRoot(t)
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("a binary reporting %q passed the smoke test:\n%s", tc.reports, out)
				}
				if !strings.Contains(string(out), "smoke:") {
					t.Fatalf("the failure must say which check failed:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("make smoke on a binary reporting %q: %v\n%s", tc.reports, err, out)
			}
		})
	}
}

// A release built from the default VERSION is a release nobody tagged: the
// assets are named gauntlet_dev_*, the binary reports `gauntlet dev`, and
// `make smoke VERSION=dev` passes because it compares the stamp against the
// same placeholder it was handed. The refusal belongs to the target the
// release workflow runs, before the suite and the cross-compiles.
func TestReleaseRefusesTheDefaultVersion(t *testing.T) {
	if !strings.Contains(makefileText(t), "release: | clean-tree release-version ") {
		t.Error("make release must run release-version; a release is cut from a tag, and the tag is what names the version")
	}
	for _, tc := range []struct {
		version string
		wantErr bool
	}{
		{version: "", wantErr: true},
		{version: "dev", wantErr: true},
		// VERSION lands unquoted in LDFLAGS and in asset names, so a value
		// carrying flags or a path separator must refuse rather than build.
		{version: "1.2.3 -s -w", wantErr: true},
		{version: "1.2/x", wantErr: true},
		{version: "1.2.3..4", wantErr: true},
		{version: "1.26.0"},
		{version: "1.26.0-rc.1"},
		{version: "1.44.0+build"},
		{version: "ci"},
	} {
		t.Run(tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "release-version", "VERSION="+tc.version)
			cmd.Dir = moduleRoot(t)
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("make release-version VERSION=%q succeeded; it ships unversioned assets:\n%s", tc.version, out)
				}
				if !strings.Contains(string(out), "release-version:") {
					t.Fatalf("the refusal must name the check that failed:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("make release-version VERSION=%q: %v\n%s", tc.version, err, out)
			}
		})
	}
}

// make host-artifact must print a path dist actually built, or the smoke
// tests that consume it fail on a file that was never produced.
func TestHostArtifactNamesABinaryDistBuilds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "host-artifact", "VERSION=1.2.3", "GO=go")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make host-artifact: %v\n%s", err, out)
	}
	got := strings.TrimSpace(string(out))
	if want := filepath.Join("dist", "gauntlet_1.2.3_"+runtime.GOOS+"_"+runtime.GOARCH); got != want {
		t.Fatalf("make host-artifact = %q, want %q", got, want)
	}
}

// `go env GOOS` echoes whatever GOOS the caller exported, so a shell that
// exports it for a scratch cross-build made host-artifact name a binary for
// another platform. `smoke` runs what it names, so it then refused a healthy
// release over a file it could never execute. The host is GOHOSTOS/GOHOSTARCH,
// which no GOOS override moves.
func TestHostArtifactIgnoresAnExportedGOOS(t *testing.T) {
	other, otherArch := "darwin", "arm64"
	if runtime.GOOS == other && runtime.GOARCH == otherArch {
		other, otherArch = "linux", "arm64"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "host-artifact", "VERSION=1.2.3", "GO=go")
	cmd.Dir = moduleRoot(t)
	cmd.Env = append(cleanMakeEnv(), "GOOS="+other, "GOARCH="+otherArch)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make host-artifact: %v\n%s", err, out)
	}
	got := strings.TrimSpace(string(out))
	if want := filepath.Join("dist", "gauntlet_1.2.3_"+runtime.GOOS+"_"+runtime.GOARCH); got != want {
		t.Fatalf("make host-artifact under GOOS=%s GOARCH=%s = %q, want the host asset %q", other, otherArch, got, want)
	}
}

// The README install snippet names the asset from uname rather than asking
// the Makefile, because it runs before anything is built. That only works
// while every platform in PLATFORMS is one the snippet can spell: a release
// adding one its uname mapping does not produce ships an asset a user on that
// platform cannot install, and the smoke tests never see it because they run
// on the CI runner.
func TestReadmeInstallNamesEveryReleasedPlatform(t *testing.T) {
	root := moduleRoot(t)
	readme := readRepoFile(t, filepath.Join(root, "README.md"))
	_, rest, ok := strings.Cut(readme, "\n## Install\n")
	if !ok {
		t.Fatal("README.md has no Install section")
	}
	block, _, _ := strings.Cut(rest, "\n## ")

	asset := strings.Index(block, "asset=\"gauntlet_")
	if asset < 0 {
		t.Fatal("README install script does not build the asset name")
	}
	// The uname reads sit on the lines above the asset name, each in its
	// own assignment so a failing uname is not masked inside the asset
	// substitution (SC2312, held by make check-readme-shell): the mapping
	// under test is those lines plus the asset line, read as one span.
	start := strings.LastIndex(block[:asset], "os=$(uname")
	if start < 0 {
		start = asset
	}
	assetEnd := len(block)
	if end := strings.IndexByte(block[asset:], '\n'); end >= 0 {
		assetEnd = asset + end
	}
	expr := block[start:assetEnd]

	platforms := releasePlatforms(makefileText(t))
	if len(platforms) == 0 {
		t.Fatal("no platform parsed out of the Makefile's PLATFORMS; this test would pass on nothing")
	}
	if !strings.Contains(expr, "uname -s") {
		t.Fatalf("README asset expression %q does not read uname -s, so it cannot name a released platform", expr)
	}
	if !strings.Contains(expr, "uname -m") {
		t.Fatalf("README asset expression %q does not read uname -m, so it cannot name a released platform", expr)
	}
	// Run the snippet's own mapping under a stub uname answering with the
	// values each released platform's host really reports: Linux says
	// aarch64 where macOS says arm64 for the same GOARCH, so a mapping
	// that only spells one of them names no asset on the other. A
	// substring check cannot see that: it passed while darwin/arm64
	// worked only because the old sed left a macOS arm64 untouched. A
	// platform outside the vocabulary below needs a uname mapping
	// added here and in the snippet, not a test change alone.
	stubDir := t.TempDir()
	stub := "#!/bin/sh\n" +
		"case \"$1\" in\n" +
		"-s) printf '%s\\n' \"$FAKE_UNAME_S\" ;;\n" +
		"-m) printf '%s\\n' \"$FAKE_UNAME_M\" ;;\n" +
		"*) exit 1 ;;\n" +
		"esac\n"
	if err := os.WriteFile(filepath.Join(stubDir, "uname"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, platform := range platforms {
		goos, goarch, _ := strings.Cut(platform, "/")
		var unameS, unameM string
		switch {
		case goarch == "amd64" && (goos == "linux" || goos == "darwin"):
			unameM = "x86_64"
		case goos == "linux" && goarch == "arm64":
			unameM = "aarch64"
		case goos == "darwin" && goarch == "arm64":
			unameM = "arm64"
		default:
			t.Errorf("PLATFORMS ships %s; no uname -s/-m vocabulary for it here or in the README install snippet", platform)
			continue
		}
		switch goos {
		case "linux":
			unameS = "Linux"
		case "darwin":
			unameS = "Darwin"
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", expr+"\nprintf '%s\\n' \"$asset\"\n")
		cmd.Env = append(slices.Clone(os.Environ()),
			"PATH="+stubDir+string(filepath.ListSeparator)+os.Getenv("PATH"),
			"FAKE_UNAME_S="+unameS,
			"FAKE_UNAME_M="+unameM,
			"ver=1.2.3",
		)
		out, err := cmd.Output()
		cancel()
		if err != nil {
			t.Errorf("README install mapping under uname -s %s -m %s failed: %v", unameS, unameM, err)
			continue
		}
		if got, want := strings.TrimSpace(string(out)), "gauntlet_1.2.3_"+goos+"_"+goarch; got != want {
			t.Errorf("README install mapping under uname -s %s -m %s names %q, want the %s asset %q", unameS, unameM, got, platform, want)
		}
	}
}

// releasePlatforms returns the os/arch pairs the Makefile builds a binary for.
// PLATFORMS is a variable assignment, not a rule, and its value is continued
// across indented lines.
func releasePlatforms(makefile string) []string {
	lines := strings.Split(makefile, "\n")
	var out []string
	for i, line := range lines {
		if !strings.HasPrefix(line, "PLATFORMS") {
			continue
		}
		value := line
		for _, next := range lines[i+1:] {
			if !strings.HasPrefix(next, "\t") {
				break
			}
			value += " " + next
		}
		for field := range strings.FieldsSeq(value) {
			if strings.Count(field, "/") == 1 && !strings.HasPrefix(field, "$(") {
				out = append(out, field)
			}
		}
		break
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// A doc pointer into the Makefile is a promise that the line a reader lands
// on is the thing the sentence names. Editing the Makefile moved the release
// target out from under one of them, and the reference that caught it is the
// only thing that keeps the rest from going stale the same way.
//
// Every pointer in the document is a case here. Covering two names while five
// more pointed into the same file is how those five survived a build commit
// that moved every one of them, and how TestDocsPointAtTheMakefileLineTheyName
// sat red for a whole pass. A new `Makefile:` citation is a new case.
func TestDocsPointAtTheMakefileLineTheyName(t *testing.T) {
	root := moduleRoot(t)
	lines := strings.Split(makefileText(t), "\n")
	doc := readRepoFile(t, filepath.Join(root, "docs", "THREAT_MODEL.md"))
	for _, tc := range []struct {
		name string
		want string
	}{
		{name: "GOVULNCHECK_VERSION", want: "GOVULNCHECK_VERSION"},
		{name: "STATICCHECK_VERSION", want: "STATICCHECK_VERSION"},
		{name: "make release", want: ".PHONY: release"},
		{name: "release-version", want: ".PHONY: release-version"},
		{name: "make repro", want: ".PHONY: repro"},
		{name: "make dist platform check", want: "GOAMD64=$(GOAMD64)"},
		{name: "make doctor", want: ".PHONY: doctor"},
		{name: "member list and archive", want: "git ls-files -z --cached --others --exclude-standard"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked := 0
			prev := 0
			for i := 0; ; {
				at := strings.Index(doc[i:], "Makefile:")
				if at < 0 {
					break
				}
				i += at + len("Makefile:")
				// The sentence that owns the reference is the one naming
				// it, so a reference belongs to a case only when that
				// name is close behind it. The lookback stops at the
				// previous reference, not at a fixed offset: a
				// sentence that cites two targets would otherwise put
				// both names in front of the second pointer, and each
				// case would then demand the other's line.
				from := max(prev, i-200)
				prev = i
				if !strings.Contains(doc[from:i], tc.name) {
					continue
				}
				end := strings.IndexAny(doc[i:], "-)\n,`")
				if end < 0 {
					t.Fatal("unterminated Makefile reference in THREAT_MODEL.md")
				}
				atol, err := strconv.Atoi(doc[i : i+end])
				if err != nil || atol < 1 || atol > len(lines) {
					t.Fatalf("THREAT_MODEL.md has a Makefile reference with no usable line number: %q", doc[i-9:i+end])
				}
				checked++
				if !strings.Contains(lines[atol-1], tc.want) {
					t.Errorf("THREAT_MODEL.md points at Makefile:%d for %s, which reads %q", atol, tc.name, lines[atol-1])
				}
			}
			if checked == 0 {
				t.Fatalf("THREAT_MODEL.md has no Makefile reference that names %s", tc.name)
			}
		})
	}
}

// The race suite compiles the tree but never vets it or checks its
// formatting, so a release gate that runs only the tests can publish a tag
// that `make ci` rejects.
func TestReleaseRunsCheck(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "\nrelease: | clean-tree release-version check test dist artifacts ##") {
		t.Fatal("make release must run check as well as the tests, dist, the artifacts beside the binaries, the version check, and the clean-tree check")
	}
}

// -buildvcs=false is what makes the shipped bytes reproducible, and it is also
// what removes the evidence of what was built: a release from a modified tree
// produces binaries indistinguishable from a clean one, and the tag would name
// source nobody reviewed. The check is order-only so it refuses before the
// suite and the four cross-compiles, and it passes outside a git work tree,
// where a source tarball has no notion of clean.
func TestReleaseRefusesADirtyTree(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, "\nrelease: | clean-tree release-version check test dist artifacts ##") {
		t.Fatal("make release must depend on clean-tree first, so a modified tree cannot reach a release asset")
	}
	recipe := makefileRecipe(text, "clean-tree")
	if recipe == "" {
		t.Fatal("Makefile has no clean-tree target")
	}
	for _, want := range []string{
		"git status --porcelain",
		"git rev-parse --is-inside-work-tree",
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make clean-tree missing %q", want)
		}
	}
	if !strings.Contains(recipe, "exit 1") {
		t.Error("make clean-tree must fail the build, not report a dirty tree and carry on")
	}
}

// The inventory a release ships is a CycloneDX document a scanner can
// read, generated from the binaries dist just built, and it carries no build
// directory path: the modules it names are the same on every machine. Both
// it and checksums.txt are written by `artifacts`, so a target that reaches
// the binaries must not skip that.
func TestMakefileReleaseGeneratesCleanSbom(t *testing.T) {
	text := makefileText(t)
	recipe := makefileRecipe(text, "artifacts")
	if recipe == "" {
		t.Fatal("Makefile has no artifacts target: the files beside the binaries are written by the release recipe and nothing else exercises them")
	}
	// The paths are quoted: DIST is overridable on the command line, so an
	// unquoted spelling word-splits a path that has a space in it and the
	// release fails before it compiles anything.
	if !strings.Contains(recipe, `$(GO) run ./cmd/sbom -o "$(DIST)/sbom.json" -version $(VERSION) "$(DIST)"/$(BINARY)_*`) {
		t.Fatal("make artifacts must write dist/sbom.json from the binaries dist built, through cmd/sbom, with the paths quoted")
	}
	if !strings.Contains(recipe, "$(BINARY)_* > checksums.txt") {
		t.Fatal("make artifacts must write dist/checksums.txt from the binaries dist built")
	}
	// The inventory's hash joins checksums.txt only after sbom has written
	// the document it hashes, and through the same sha256sum/shasum pair
	// the binary lines use: the release attestation signs one statement
	// per checksums.txt entry, so an sbom.json no entry names is bound to
	// the attested binaries by nothing but the directory it sat in.
	for _, want := range []string{
		"sha256sum sbom.json >> checksums.txt",
		"shasum -a 256 sbom.json >> checksums.txt",
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make artifacts missing %q: sbom.json must enter checksums.txt so the attestation covers the inventory it describes", want)
		}
	}
	if sbomAt, appendAt := strings.Index(recipe, `run ./cmd/sbom`), strings.Index(recipe, "sbom.json >> checksums.txt"); sbomAt < 0 || appendAt < sbomAt {
		t.Error("make artifacts must hash sbom.json after cmd/sbom writes it, not before")
	}
	if !strings.Contains(recipe, "sha256sum -c checksums.txt") {
		t.Fatal("make artifacts must verify the checksums it just wrote against the files they name")
	}
	if !strings.Contains(recipe, `for f in checksums.txt sbom.json LICENSE; do`) ||
		!strings.Contains(recipe, `[ -s "$$f" ]`) {
		t.Fatal("make artifacts must refuse to report success for a missing or empty checksums.txt, sbom.json or LICENSE; CI checks the first with `test -s`, and no make target reproduced it")
	}
	if !strings.Contains(recipe, `install -m 0644 LICENSE "$(DIST)/LICENSE"`) {
		t.Fatal("make artifacts must copy LICENSE into dist, so a release ships the grant its binaries are offered under")
	}
	if !strings.Contains(text, `rm -f "$(DIST)"/$(BINARY)_* "$(DIST)/checksums.txt" "$(DIST)/sbom.json" "$(DIST)/LICENSE"`) {
		t.Fatal("make dist must remove a previous sbom.json, so a stale inventory cannot ship with new binaries")
	}
}

// The asset name carries the platform and nothing else, so the loop at the
// end of `make dist` is the only thing that can tell a correctly named binary
// from the wrong one. It reads the settings out of the binary the compiler
// stamped there, and the microarchitecture level is part of that: GOAMD64 and
// GOARM64 are exported precisely so a `go env -w` left behind once cannot
// change the shipped bytes, and a check that read only GOOS/GOARCH would pass
// a release built at a different level than the pin names. The comparison has
// to name the make variables rather than a literal, so raising the pin moves
// the check with it.
func TestDistVerifiesTheBuildSettingsInEveryAsset(t *testing.T) {
	text := makefileText(t)
	recipe := makefileRecipe(text, "dist")
	if recipe == "" {
		t.Fatal("Makefile has no dist recipe")
	}
	for _, want := range []string{
		"$(GO) version -m",
		`kv="GOOS=$$goos GOARCH=$$goarch -buildmode=$$mode CGO_ENABLED=0 -trimpath=true"`,
		"GOAMD64=$(GOAMD64)",
		"GOARM64=$(GOARM64)",
		`[ "$$got" = "$$want" ]`,
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make dist missing %q: the built settings are read out of the binary, not trusted from the asset name", want)
		}
	}
	// CGO_ENABLED and -trimpath are recorded per asset too: a cgo build
	// (dynamic link, cgo net resolver) or an untrimmed build (absolute build
	// paths embedded, not reproducible from another directory) must not ship
	// under the release name. The tag set is compared separately because an
	// empty TAGS= records no -tags line at all.
	for _, want := range []string{
		"CGO_ENABLED=0 -trimpath=true",
		`[ "$$gottags" = "$(TAGS)" ]`,
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make dist missing %q: the recorded CGO_ENABLED, -trimpath, and tag set are part of what the asset name claims", want)
		}
	}
	for _, want := range []string{"override GOAMD64 := v1\nexport GOAMD64", "override GOARM64 := v8.0\nexport GOARM64"} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile missing %q: without the export the level is whatever the host's go env file says", want)
		}
	}
}

// make clean must sweep dist, build binaries, and scratch files. The paths
// are quoted and the glob's `*` stays outside them, which is what a glob is.
// Every place that links the shipped binary asks for the per-GOOS build
// mode, and `dist` reads the mode back out of each asset, so a dropped or
// swapped flag ships a wrong-mode binary only if the check goes with it.
// The mode travels in the same kv list as GOOS, as a `-buildmode=<mode>`
// pair because the setting has no `key=value` spelling. Linux links `exe`:
// a Go PIE names a glibc loader (PT_INTERP) and will not exec on musl,
// while the static `exe` link runs on both; Darwin links `pie`.
func TestDistBuildsPieAndVerifiesIt(t *testing.T) {
	text := makefileText(t)
	for _, target := range []string{"dist", "repro"} {
		recipe := makefileRecipe(text, target)
		if !strings.Contains(recipe, `-buildmode=$$mode`) {
			t.Errorf("make %s must build with -buildmode=$$mode, chosen per GOOS: Linux needs the static exe link to exec on musl as well as glibc", target)
		}
		if !strings.Contains(recipe, `linux) mode=exe`) {
			t.Errorf("make %s must link linux with -buildmode=exe, so the shipped binary carries no glibc PT_INTERP", target)
		}
	}
	build := makefileRecipe(text, "build")
	if !strings.Contains(build, "-buildmode=$(BUILD_MODE)") {
		t.Errorf("make build must build with -buildmode=$(BUILD_MODE), so a host build records the same per-GOOS mode dist ships")
	}
	if !strings.Contains(text, "BUILD_MODE :=") {
		t.Fatal("Makefile must define BUILD_MODE with :=, so an ambient BUILD_MODE cannot link a host binary in a mode dist does not ship")
	}
	if strings.Contains(text, "BUILD_MODE ?=") {
		t.Fatal("Makefile BUILD_MODE must not use ?=: an ambient BUILD_MODE would keep a pie link on Linux, where dist ships the static exe")
	}
	recipe := makefileRecipe(text, "dist")
	if !strings.Contains(recipe, `kv="GOOS=$$goos GOARCH=$$goarch -buildmode=$$mode CGO_ENABLED=0 -trimpath=true"`) {
		t.Fatal("make dist must verify the recorded build mode of every asset, not only its platform")
	}
	// The recorded mode is what was asked for; the headers are what the
	// linker emitted. A Linux PIE satisfies the mode check and still names
	// a glibc loader, and an RWE stack satisfies every check until the
	// header is read, so dist reads GNU_STACK (non-exec) and the absence
	// of PT_INTERP back out of each Linux asset, and MH_PIE out of each
	// Darwin asset.
	for _, want := range []string{"GNU_STACK", "PT_INTERP", "MH_PIE", `od -An -tu1 -v -N 64 "$$f"`, `od -An -tu1 -v -N "$$end" "$$f"`} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make dist must read hardening back from the asset headers (%q), not only the recorded build mode: a PIE linux link or an executable stack would otherwise ship under the mode check", want)
		}
	}
	if !strings.Contains(text, "SOURCE_DATE_EPOCH ?= 0") {
		t.Fatal("Makefile must export a default SOURCE_DATE_EPOCH, so a recipe that formats a date never reads the wall clock")
	}
}

func TestMakefileCleanRemovesScratchAndBinaries(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, `rm -rf "$(DIST)" "$(BINARY)" "$(BINARY)"_* *.test .scratch`) {
		t.Fatal("make clean must remove dist, binaries, test binaries, and scratch files")
	}
}

// reproFileList is the command make repro builds its member list with, and the
// only thing standing between the archive and a tree's ignored output. tar
// cannot do this job on its own: libarchive matches an `--exclude` pattern with
// no slash against the basename of every path component, so the pattern that
// drops the built binary also drops the `cmd/<binary>` package and the copies
// stop building. GNU tar anchors its patterns and archived a different tree.
const reproFileList = `git ls-files -z --cached --others --exclude-standard`

// reproRecipe returns the recipe of one target: its line through the last line
// indented as its body.
func reproRecipe(t *testing.T, target string) string {
	t.Helper()
	var out []string
	seen := false
	for line := range strings.SplitSeq(makefileText(t), "\n") {
		if strings.HasPrefix(line, target+":") {
			seen = true
			continue
		}
		if !seen {
			continue
		}
		if !strings.HasPrefix(line, "\t") {
			break
		}
		out = append(out, line)
	}
	if !seen {
		t.Fatalf("Makefile has no %s recipe", target)
	}
	return strings.Join(out, "\n")
}

// gitIgnores reports whether .gitignore keeps a repository-root path out of
// git's listing, which is the member list the repro archive is built from.
func gitIgnores(t *testing.T, path string) bool {
	t.Helper()
	cmd := exec.Command("git", "check-ignore", "--no-index", "--quiet", path)
	cmd.Dir = moduleRoot(t)
	return cmd.Run() == nil
}

// make repro must keep the tree's ignored output out of the archives, and the
// ignore rules live in .gitignore, so the member list has to come from git's
// own reading of them rather than from a second list that can go stale.
func TestMakefileReproExcludesScratchAndCaches(t *testing.T) {
	recipe := reproRecipe(t, "repro")
	if !strings.Contains(recipe, reproFileList) {
		t.Errorf("make repro must take its member list from %q", reproFileList)
	}
	if strings.Contains(recipe, "--exclude=") || strings.Contains(recipe, "--exclude ") {
		t.Error("make repro must not filter the archive with tar excludes: libarchive matches a pattern with no slash against every basename, so one that drops the built binary also drops the package that shares its name")
	}
	ignore := readRepoFile(t, filepath.Join(moduleRoot(t), ".gitignore"))
	for _, want := range []string{".scratch", ".ruff_cache", ".mypy_cache", "__pycache__"} {
		if !strings.Contains(ignore, want) {
			t.Errorf(".gitignore must list %q; the archive is the working tree minus what git ignores", want)
		}
	}
}

// The maintainer scripts run under uv, and `uv sync` in a checkout with a
// pyproject.toml writes a .venv into the repository root. It is host state:
// pyvenv.cfg records the absolute interpreter path, so the two copies make repro
// builds from would not even hold the same bytes, and `make release` refuses a
// tree carrying an untracked path, so a developer who synced once could not cut
// a tag. Nothing builds through it, but it lands in the checkout all the same.
func TestPythonVirtualenvIsIgnoredAndOutOfTheReproArchive(t *testing.T) {
	if !slices.Contains(gitignoreEntries(t), ".venv") {
		t.Error(".gitignore must list .venv/; `uv sync` writes one into the repository root and nothing else keeps it out of the tree")
	}
	// The listing excludes it because .gitignore does, so prove the rule is
	// the one that decides, with a path the directory has.
	if !gitIgnores(t, ".venv/pyvenv.cfg") {
		t.Error(".gitignore no longer ignores .venv: make repro would archive the host's interpreter path into both tree copies")
	}
}

// The archive is the whole working tree, copied to two directories under
// $HOME, so anything a build or a run of this tool leaves in the checkout is
// an input to one copy and not the other. Every .gitignore entry is such a
// file, which is why the member list is git's ignore-aware listing: it cannot
// drift from .gitignore, and a new entry covers the archive as soon as it is
// written.
func TestMakefileReproArchiveMirrorsGitignore(t *testing.T) {
	recipe := reproRecipe(t, "repro")
	if !strings.Contains(recipe, reproFileList) {
		t.Fatalf("make repro must archive what %q lists", reproFileList)
	}
	for _, entry := range gitignorePatterns(t) {
		// The rule has to still bite for a path the entry names, or the
		// entry has stopped keeping its output out of the archive. A
		// directory pattern needs a path inside the directory: git matches
		// no directory itself, and `.gitignore` lists `.scratch/`.
		sample := strings.ReplaceAll(entry, "*", "1")
		if strings.HasSuffix(sample, "/") {
			sample += "content"
		}
		if !gitIgnores(t, sample) {
			t.Errorf(".gitignore entry %q does not ignore %q: it no longer keeps that output out of the archive", entry, sample)
		}
	}
}

// Dropping .env from both lists at once would satisfy the mirror above, and
// .env is the one file here holding credentials: .env.example is the template
// a developer copies, and the copy is theirs.
func TestEnvFileIsIgnoredAndOutOfTheReproArchive(t *testing.T) {
	if !slices.Contains(gitignoreEntries(t), ".env") {
		t.Error(".gitignore must list .env; the copy of .env.example a developer makes holds real tokens")
	}
	if !strings.Contains(reproRecipe(t, "repro"), reproFileList) {
		t.Error("make repro must archive git's ignore-aware listing; the archive is the working tree, tokens and all")
	}
	// The listing excludes .env because .gitignore does, so prove the rule
	// is the one that decides, with a path the file would have.
	if !gitIgnores(t, ".env") {
		t.Error(".gitignore no longer ignores .env: the archive would carry the tokens")
	}
}

// gitignorePatterns returns the .gitignore lines as git reads them, with the
// leading slash that anchors one at the repository root removed and everything
// else, including a trailing slash, kept.
func gitignorePatterns(t *testing.T) []string {
	t.Helper()
	var out []string
	for line := range strings.SplitSeq(readRepoFile(t, filepath.Join(moduleRoot(t), ".gitignore")), "\n") {
		entry := strings.TrimSpace(line)
		if entry == "" || strings.HasPrefix(entry, "#") {
			continue
		}
		out = append(out, strings.TrimPrefix(entry, "/"))
	}
	return out
}

func gitignoreEntries(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, entry := range gitignorePatterns(t) {
		out = append(out, strings.Trim(entry, "/"))
	}
	return out
}

// A shared GOCACHE lets the second copy reuse the first copy's compiled
// objects, since -trimpath makes both builds hash to one cache key, so a build
// that leaked its own directory would still compare equal. Each side needs its
// own. `.gauntlet/` holds a lane worktree per job when this tool runs in its own
// checkout, which has no business in a reproducibility archive or in a commit.
func TestMakefileReproIsolatesBuildCachesAndWorktrees(t *testing.T) {
	recipe := reproRecipe(t, "repro")
	for _, want := range []string{`GOCACHE="$(REPRO_DIR)/a.gocache"`, `GOCACHE="$(REPRO_DIR)/b.gocache"`, reproFileList} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make repro missing %q", want)
		}
	}
	ignore := readRepoFile(t, filepath.Join(moduleRoot(t), ".gitignore"))
	for _, want := range []string{".gauntlet/", ".gauntlet.lock"} {
		if !strings.Contains(ignore, want) {
			t.Errorf(".gitignore must list %q; a run of the tool writes both into the reviewed tree", want)
		}
	}
	if !gitIgnores(t, ".gauntlet/lanes/x") {
		t.Error(".gitignore no longer ignores a lane worktree: the archive would copy one")
	}
}

// A release ships six files out of the build: the four binaries plus the
// checksums.txt and sbom.json beside them. Both are built from the binaries,
// `gauntlet update` reads the first, and a scanner reads the second, so a
// reproducibility check that compares only the binaries leaves two published
// artifacts unverified. The license text a release also uploads is copied out
// of the tree by `artifacts` rather than built, so two copies of that source
// have nothing to disagree about.
// sbom.json is the one with a determinism claim of its own: its serial number
// is hashed from what it describes, and its licenses are resolved out of the
// module cache the build filled. The copies have to build under the release
// asset name, or the glob filling checksums.txt reads names the release never
// ships and the comparison proves nothing about what it names.
func TestMakefileReproComparesTheWholeAssetSet(t *testing.T) {
	recipe := reproRecipe(t, "repro")
	for _, want := range []string{
		`asset="$(BINARY)_$(VERSION)_$${goos}_$${goarch}"`,
		`LC_ALL=C sha256sum $(BINARY)_* > checksums.txt`,
		`$(GO) run ./cmd/sbom -o dist/sbom.json -version $(VERSION) dist/$(BINARY)_$(VERSION)_*`,
		`LC_ALL=C sha256sum sbom.json >> checksums.txt`,
		`for f in checksums.txt sbom.json; do`,
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make repro missing %q: a release ships checksums.txt and sbom.json beside the binaries, so the comparison has to cover them", want)
		}
	}
	// checksums.txt carries the inventory's hash line, so the two copies'
	// lists compare only if each side hashes the sbom it just generated:
	// a side that skipped the append would pass the cmp on a list naming
	// binaries alone while the release ships the longer one.
	if sbomAt, appendAt := strings.Index(recipe, `run ./cmd/sbom`), strings.Index(recipe, "sbom.json >> checksums.txt"); sbomAt < 0 || appendAt < sbomAt {
		t.Error("make repro must hash each copy's sbom.json into its checksums.txt after generating it, or the compared list is not the shipped one")
	}
}

// The test scratch directory is a test-only concern, so only the targets that
// hand TMPDIR to a `go test` may name test-tmpdir. Both toolchain preflights
// used to, which refused `make build` and `make dist` on a machine with no
// HOME and told the caller the problem was tests.
func TestToolchainPreflightsDoNotRequireTheTestScratchDirectory(t *testing.T) {
	// The prerequisite line is the one that opens a target's rule, the line
	// that carries its order-only dependencies; a target-specific variable
	// line (`bench: TESTFLAGS :=`) comes before it and is skipped.
	dependencies := func(target string) string {
		text := makefileText(t)
		for line := range strings.SplitSeq(text, "\n") {
			if strings.HasPrefix(line, target+":") && !strings.Contains(line, "=") {
				return line
			}
		}
		t.Fatalf("Makefile has no rule for %s", target)
		return ""
	}
	for _, target := range []string{"toolchain-min", "toolchain"} {
		if line := dependencies(target); strings.Contains(line, "test-tmpdir") {
			t.Errorf("make %s must not depend on test-tmpdir (%s): it runs no test and needs no scratch directory", target, line)
		}
	}
	for _, target := range []string{"test", "test-pkg", "bench", "cover", "tidy", "vet"} {
		if line := dependencies(target); !strings.Contains(line, "test-tmpdir") {
			t.Errorf("make %s must create the test scratch directory it hands to go (%s)", target, line)
		}
	}
}

// make repro must preflight REPRO_DIR so an unset HOME does not wipe root directories.
func TestMakefileReproPreflight(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, `test "$(REPRO_DIR)" != "/.cache/gauntlet/repro-$(CHECKOUT)"`) {
		t.Fatal(`make repro must verify REPRO_DIR is not unset`)
	}
}

// An exported TMPDIR points at the tmpfs the test rules exist to avoid, and
// `?=` would keep it: make treats an environment variable as already defined.
// The assignments must be `:=`, which a command-line override still beats.
// Side b is the hostile copy: ambient locale and zone, an unset
// SOURCE_DATE_EPOCH (the Makefile exports a default of 0, so inheriting it
// would pin both sides to one stamp), and every file's mtime reset, since
// tar preserves mtimes and identical stamps on both sides would let a build
// that embedded file times compare equal to itself. checksums.txt is
// written under LC_ALL=C on both sides so glob order cannot differ.
func TestMakefileReproVariesEpochAndMtimesOnTheHostileSide(t *testing.T) {
	recipe := reproRecipe(t, "repro")
	for _, want := range []string{
		"env -u LC_ALL -u TZ -u SOURCE_DATE_EPOCH",
		`find "$(REPRO_DIR)/b" -exec touch -t 200102030405.06 {} +`,
		"LC_ALL=C sha256sum $(BINARY)_* > checksums.txt",
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make repro missing %q: the hostile copy must differ in locale, zone, epoch, and file mtimes, or the comparison cannot see those leaks", want)
		}
	}
}

func TestAmbientSettingsDoNotReachARecipe(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(home, ".cache/gauntlet/test")
	for _, tc := range []struct {
		target string
		want   string
	}{
		{target: "test-tmpdir", want: `mkdir -p "` + scratch + `"`},
		{target: "bench", want: `TMPDIR="` + scratch + `" CGO_ENABLED=0 go test`},
		{target: "repro", want: `rm -rf "` + filepath.Join(home, ".cache/gauntlet/repro-")},
		{target: "cover", want: "(floor " + makefileDefault(makefileText(t), "COVER_MIN") + "%)"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "-n", tc.target)
			if tc.target == "bench" {
				cmd.Args = append(cmd.Args, "PKG=./internal/journal")
			}
			cmd.Dir = moduleRoot(t)
			// The outer make hands its command-line variables to this process
			// in MAKEFLAGS, and make reads them back in preference to the
			// environment: with `make test TMPDIR=...` (the override
			// CONTRIBUTING and every test target's error message document)
			// the dry run below would print the outer TMPDIR and this test,
			// the one that checks an exported TMPDIR is ignored, would fail.
			env := without(os.Environ(), "MAKEFLAGS=")
			env = without(env, "MFLAGS=")
			env = without(env, "MAKEOVERRIDES=")
			cmd.Env = append(env, "TMPDIR=/tmp", "REPRO_DIR=/tmp/repro", "COVER_MIN=1.5")
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("make %s dry run: %v\n%s", tc.target, err, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("make %s with TMPDIR, REPRO_DIR and COVER_MIN in the environment:\n%swant a recipe using %s", tc.target, out, tc.want)
			}
			if strings.Contains(string(out), "/tmp/repro") {
				t.Errorf("make %s acted on REPRO_DIR from the environment: %s", tc.target, out)
			}
		})
	}
}

// Every target a contributor is told to run is a promise that it exists, and
// nothing held the promise: a rename in the Makefile left README.md,
// CONTRIBUTING.md, and the pull-request checklist naming targets that fail with
// "No rule to make target" on the first try of a clean clone.
func TestDocumentedMakeTargetsExist(t *testing.T) {
	declared := makefileTargets(t)
	root := moduleRoot(t)
	docs := []string{
		filepath.Join(root, "README.md"),
		filepath.Join(root, "CONTRIBUTING.md"),
		filepath.Join(root, "AGENTS.md"),
		filepath.Join(root, ".github", "pull_request_template.md"),
	}
	// CHANGELOG.md is history: it records the targets that shipped in a past
	// release, which is not a claim about the current Makefile.
	more, err := filepath.Glob(filepath.Join(root, "docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	docs = append(docs, more...)

	documented := map[string]bool{}
	for _, doc := range docs {
		for _, name := range documentedMakeInvocations(readRepoFile(t, doc)) {
			documented[name] = true
			if !declared[name] {
				t.Errorf("%s tells a contributor to run `make %s`, which the Makefile does not declare", relativeTo(root, doc), name)
			}
		}
	}
	// The loop every contributor is told to run has to be in that set, or the
	// scan above could pass by reading nothing.
	for _, name := range []string{"build", "test", "test-pkg", "test-fast", "check", "ci", "verify"} {
		if !documented[name] {
			t.Errorf("no document runs `make %s`, so the scan above is reading less than it claims", name)
		}
	}
}

func relativeTo(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil {
		return rel
	}
	return path
}

// makefileTargets reads the rules a `make <name>` can reach, which is every
// line that starts at column 0 with a name and a colon. A variable assignment
// is not a rule: its colon is followed by `=` or `?=`, never a space.
func makefileTargets(t *testing.T) map[string]bool {
	t.Helper()
	targets := map[string]bool{}
	for line := range strings.Lines(makefileText(t)) {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || name == "" || strings.ContainsAny(name, " \t$(") {
			continue
		}
		if rest != "" && !strings.HasPrefix(rest, " ") && !strings.HasPrefix(rest, "\t") {
			continue
		}
		targets[name] = true
	}
	if len(targets) < 20 {
		t.Fatalf("read %d targets from the Makefile, which cannot be right", len(targets))
	}
	return targets
}

// documentedMakeInvocations returns every `make <target>` a reader could copy,
// which is the ones inside a fenced block or an inline code span. Prose says
// "make a copy" as readily as it says "make test", and only the copyable one
// is a promise about the Makefile.
func documentedMakeInvocations(doc string) []string {
	var out []string
	fenced := false
	for line := range strings.Lines(doc) {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			out = append(out, makeTargetsInLine(line)...)
			continue
		}
		// Splitting on the backtick leaves the code spans at the odd
		// positions; the first and last are whatever surrounds them.
		parts := strings.Split(line, "`")
		for i := 1; i < len(parts); i += 2 {
			out = append(out, makeTargetsInLine(parts[i])...)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func makeTargetsInLine(line string) []string {
	var out []string
	rest := line
	for {
		at := strings.Index(rest, "make ")
		if at < 0 {
			return out
		}
		fields := strings.Fields(rest[at+len("make "):])
		if len(fields) == 0 {
			return out
		}
		rest = strings.Join(fields[1:], " ")
		name := strings.Trim(fields[0], "\"'`(),.;:")
		// An assignment, not a target: `make GO=1` is a variable.
		if name == "" || strings.Contains(name, "=") {
			continue
		}
		out = append(out, name)
	}
}

// Three places build the shipped binary: the Makefile's `build`, the
// screenshot script, and the suggester calibrator. The first two used to
// spell the go invocation out, which meant the tag set, the ldflags, and the
// build environment had three owners; the calibrator had drifted furthest and
// was scoring a binary no release ships. One build command, called by all
// three, is what keeps a number or a screenshot comparable to the last one.
func TestMaintainerScriptsBuildThroughTheMakefile(t *testing.T) {
	root := moduleRoot(t)
	calibrate := readRepoFile(t, filepath.Join(root, "scripts", "suggest-calibrate.py"))
	shots := readRepoFile(t, filepath.Join(root, "scripts", "shots.sh"))

	if !strings.Contains(calibrate, `"--no-print-directory", "build"`) {
		t.Error("scripts/suggest-calibrate.py must run `make build` rather than a go build of its own: the tag set, ldflags, and build environment have one owner, the Makefile")
	}
	if strings.Contains(calibrate, `"-buildvcs=false"`) {
		t.Error("scripts/suggest-calibrate.py must not spell out a go build; a second copy of the flags is a second thing to forget")
	}

	// shots.sh cannot call `make build`: it needs `go test` to write the
	// frames, not a linked binary. It renders through `make test-fast`
	// (pinned by TestShotsPreflightTheFontsItNames), which inherits the
	// Makefile's default TAGS, or a picture is drawn from a build flavor no
	// release ships and nothing downstream notices. An ambient TAGS in the
	// environment would override that default on the command line, so the
	// script must not carry one and the delegation must stay tag-free.
	tags := makefileDefault(makefileText(t), "TAGS")
	if tags == "" {
		t.Fatal("Makefile does not give TAGS a default")
	}
	if strings.Contains(shots, "-tags "+tags) {
		t.Error("scripts/shots.sh must not spell -tags itself: make test-fast owns the tag set, and a second spelling drifts from the Makefile default")
	}
	if strings.Contains(shots, "TAGS=") {
		t.Error("scripts/shots.sh must not set TAGS: make test-fast inherits the Makefile default, and an ambient assignment would move the shipped tag set")
	}

	// The Makefile closes every toolchain setting that would otherwise follow
	// the maintainer's environment or `go env` file, for its own recipes only. A
	// go command of the script's own would draw the checked-in PNGs from a
	// build no release ships.
	if direct := regexp.MustCompile(`(?m)^[^#\n]*\bgo (build|env|install|list|run|test)\b.*$`).FindString(shots); direct != "" {
		t.Errorf("scripts/shots.sh must reach go through make alone, got: %q", direct)
	}
	makefile := makefileText(t)
	// The sbom inventory test's nested build is a second copy of the same
	// recipe: it inherits the test binary's environment, which carries none
	// of the Makefile's exports when the test is run outside `make test`, so
	// an ambient `go env` file or `GOPRIVATE=*` there compiles a program no
	// release contains and the component set it proves is the wrong set.
	sbomTest := readRepoFile(t, filepath.Join(root, "cmd", "sbom", "main_test.go"))
	for _, name := range []string{"GOENV", "GOEXPERIMENT", "GOFIPS140", "GOAMD64", "GOARM64", "GOPROXY", "GOSUMDB", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOINSECURE", "GOVCS"} {
		pin, ok := makefileExportedPin(makefile, name)
		if !ok {
			continue
		}
		if want := `"` + name + "=" + pin + `"`; !strings.Contains(sbomTest, want) {
			t.Errorf("cmd/sbom/main_test.go must set %q in its nested build, the pin the Makefile closes the ambient `go env` file with", want)
		}
	}
	// The zcode launcher execs the bundled CLI: a failed `cd` computing HERE
	// left it empty, and without `set -eu` the exec ran with a wrong preload
	// path rather than stopping.
	zcode := readRepoFile(t, filepath.Join(root, "examples", "zcode", "macos", "zcode"))
	if !strings.Contains(zcode, "set -eu") {
		t.Error("examples/zcode/macos/zcode must run under `set -eu`, so a failed path computation stops it instead of exec'ing with a wrong preload")
	}
}

// The calibrator compares what the agent picked with what the suggester
// proposes today, so a suggester invocation that failed proposed nothing that
// can be compared: scored, its empty output reads as a complete miss while
// nothing ran. The script refuses it instead, and this holds that refusal in
// place.
func TestSuggestCalibratorRefusesAFailedRun(t *testing.T) {
	calibrate := readRepoFile(t, filepath.Join(moduleRoot(t), "scripts", "suggest-calibrate.py"))
	_, after, ok := strings.Cut(calibrate, "def fast_picks(")
	if !ok {
		t.Fatal("scripts/suggest-calibrate.py has no fast_picks: the calibrator's proposal reader was renamed")
	}
	body, _, ok := strings.Cut(after, "\ndef ")
	if !ok {
		t.Fatal("scripts/suggest-calibrate.py no longer has a function after fast_picks: the module's shape changed")
	}
	if !strings.Contains(body, "proc.returncode != 0") {
		t.Error("scripts/suggest-calibrate.py must refuse a --suggest-agent gauntlet run that exited non-zero: an empty proposal set scores a directory that was never compared as a complete miss")
	}
}

// The calibrator scores the suggester against agents, so a run the suggester
// picked for itself, which is every one that names no other, is no reference.
// A row written before the state root moved still finds its journal.
func TestSuggestCalibratorReadsOnlyAgentPicks(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not on PATH")
	}
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, py, args...)
		cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("python3: %v: %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if run("-c", "import sys; print(sys.version_info >= (3, 11))") != "True" {
		t.Skip("python3 is older than the 3.11 the script declares")
	}
	home := t.TempDir()
	day := filepath.Join(home, "runs", "2026-01-02")
	if err := os.MkdirAll(day, 0o700); err != nil {
		t.Fatal(err)
	}
	var index strings.Builder
	for i, tc := range []struct{ dir, args string }{
		{"default", `"--suggest"`},
		{"short", `"-s"`},
		{"named", `"--suggest","--suggest-agent","Gauntlet"`},
		{"agent", `"--suggest-agent","claude"`},
		{"model", `"-s","--suggest-agent=claude:opus"`},
		{"plain", `"--reviews","sec"`},
	} {
		id := fmt.Sprintf("20260102T030405Z-%06x.jsonl", i)
		lines := fmt.Sprintf(`{"ev":"run_start","dir":%q}`, tc.dir) + "\n" + `{"ev":"loop_start","loop":1}` + "\n"
		for _, review := range []string{"a-review", "b-review", "c-review"} {
			lines += fmt.Sprintf(`{"ev":"review_start","review":%q}`, review) + "\n"
		}
		if err := os.WriteFile(filepath.Join(day, id), []byte(lines), 0o600); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&index, `{"path":"/moved/.gauntlet/runs/2026-01-02/%s","args":[%s]}`+"\n", id, tc.args)
	}
	if err := os.WriteFile(filepath.Join(home, "index.jsonl"), []byte(index.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GAUNTLET_HOME", home)
	script := filepath.Join(moduleRoot(t), "scripts", "suggest-calibrate.py")
	got := run("-c", `import runpy, sys
print(sorted(runpy.run_path(sys.argv[1])["agent_picks"]()))`, script)
	if want := "['agent', 'model']"; got != want {
		t.Errorf("scored directories = %s, want %s", got, want)
	}
}

// makefileDefault reads the default value of a Makefile variable, so a
// reference to it names the tree's setting rather than a value typed again
// where it is checked. Line scan, not a compiled pattern: the pattern's only
// variable part was `name`, so each call paid a regexp compile to match one
// of a handful of lines in a file the suite reads whole anyway.
func makefileDefault(makefile, name string) string {
	for line := range strings.SplitSeq(makefile, "\n") {
		rest, ok := strings.CutPrefix(line, name)
		if !ok {
			continue
		}
		rest = strings.TrimLeft(rest, " \t")
		if v, ok := strings.CutPrefix(rest, "?="); ok || strings.HasPrefix(rest, ":=") {
			v = strings.TrimPrefix(v, ":=")
			if v = strings.TrimLeft(v, " \t"); v != "" && !strings.ContainsAny(v, " \t\r") {
				return v
			}
		}
	}
	return ""
}

// makefileExportedPin reads one exported `NAME := value` pin, which is how the
// Makefile closes the toolchain settings that would otherwise follow whatever
// a developer's `go env` file last wrote. `:=` rather than `?=` on purpose:
// these are build inputs rather than defaults, and the reason GOEXPERIMENT is
// empty is that an empty value means the toolchain's own default set rather
// than no experiments, so the empty string is a value to hold something to and
// not a missing assignment. Same line scan as makefileDefault, for the same
// reason: compiling a pattern per exported pin (five per run of the shots
// test) bought nothing the lines do not say.
//
// A pin is `export NAME := value`, or `override NAME := value` followed by
// `export NAME` (the level pins, so a command-line assignment cannot move the
// shipped ISA). The export must be there so the pin reaches recipes. Reading
// only the plain spelling left GOAMD64 and GOARM64 unread, so shots.sh and
// the sbom nested build were held to no level at all.
func makefileExportedPin(makefile, name string) (string, bool) {
	lines := strings.Split(makefile, "\n")
	for i, line := range lines {
		rest := strings.TrimLeft(line, " \t")
		rest, override := strings.CutPrefix(rest, "override ")
		var exported bool
		if !override {
			if rest, exported = strings.CutPrefix(rest, "export "); !exported {
				continue
			}
		}
		rest = strings.TrimLeft(rest, " \t")
		rest, ok := strings.CutPrefix(rest, name)
		if !ok {
			continue
		}
		rest = strings.TrimLeft(rest, " \t")
		v, ok := strings.CutPrefix(rest, ":=")
		if !ok {
			continue
		}
		v = strings.TrimLeft(v, " \t")
		if strings.ContainsAny(v, " \t\r") {
			continue
		}
		if override && (i+1 >= len(lines) || strings.TrimSpace(lines[i+1]) != "export "+name) {
			continue
		}
		return v, true
	}
	return "", false
}

// A new machine finds out what it is missing one target at a time otherwise:
// the Go minimum belongs to toolchain-min, the C compiler to test-cgo, and
// uvx and shellcheck to check-scripts, which `make verify` reaches only after
// `make check` has run. make doctor answers the whole question in one run, and
// it reports every gap before it fails, since a contributor told one missing
// tool at a time re-runs it once per tool, which is the loop it exists to end.
func TestMakefileDoctorPreflightsEveryPrerequisite(t *testing.T) {
	text := makefileText(t)
	recipe := makefileRecipe(text, "doctor")
	if recipe == "" {
		t.Fatal("Makefile must declare a doctor target: one run that names every missing prerequisite")
	}
	// Each prerequisite its own target already preflights, so `make doctor`
	// is a fold-in of the existing checks rather than a second, driftable
	// opinion about what this repository needs.
	for _, want := range []string{
		`awk '$$1 == "go" { print $$2; exit }' go.mod`, // the Go minimum, as toolchain-min reads it
		`command -v "$(GO)"`,                           // go on PATH
		`cc=$$($(GO) env CC)`,                          // the C compiler, as test-cgo reads it
		`command -v "$$cc"`,                            //
		`[ -x /usr/bin/sandbox-exec ]`,
		"command -v git",          //
		`gitwant="2.24"`,          // the floor gauntlet doctor enforces (gitx.MinVersion)
		"command -v uvx",          // as check-scripts reads it
		"uv python find",          // the .python-version interpreter uv resolves for check-scripts
		"command -v shellcheck",   // as check-scripts reads it
		"command -v node",         // as check-scripts reads it
		"command -v npx",          // as site-check and site-deploy read it
		"command -v fc-match",     // as scripts/shots.sh reads it
		"command -v bash",         // as scripts/shots.sh's shebang names it
		"command -v magick",       // as scripts/shots.sh reads it
		"command -v convert",      // as scripts/shots.sh reads it
		"command -v ffmpeg",       // as scripts/shots.sh and the WebP/AVIF pixel proofs read it
		"command -v rsvg-convert", // as the site-mark render proof reads it
		"command -v perl",         // as the runner pump-leak tests read it
		"google-chrome-stable",    // as scripts/shots.sh reads it
		`mkdir -p "$(TMPDIR)"`,    // the test scratch directory test-tmpdir creates
		"command -v tar",          // the archive repro cuts twice
		"command -v cmp",          // the comparison repro ends on
		"command -v od",           // the header dist reads back out of each binary
		"command -v sha256sum",    // the checksum artifacts writes and verifies
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make doctor must check %q", want)
		}
	}
	// Counting the gaps rather than exiting at the first one is the whole
	// point: a recipe that stops at the first miss sends the reader round the
	// loop once per missing tool.
	if !strings.Contains(recipe, "missing=$$((missing + 1))") {
		t.Error("make doctor must count a missing prerequisite and report every one before it fails")
	}
	if !strings.Contains(recipe, `if [ "$$missing" -gt 0 ]; then`) {
		t.Error("make doctor must exit nonzero only after reporting every missing prerequisite")
	}
	// A gap is only actionable if it says what to install and which targets
	// need it.
	if !strings.Contains(recipe, "install: %s") || !strings.Contains(recipe, "needed by: %s") {
		t.Error("make doctor must name what to install and which targets need each missing prerequisite")
	}
	// The pins it prints are the ones CI installs, read from this Makefile
	// rather than typed again where they are reported.
	for _, want := range []string{"$(UV_VERSION)", "$(SHELLCHECK_VERSION)", "$(NODE_VERSION)", "$(WRANGLER_VERSION)", "$(BIOME_VERSION)"} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make doctor must report the CI pin %q rather than a value of its own", want)
		}
	}
	// A target nobody is told about is the one nobody runs.
	if doc := readRepoFile(t, filepath.Join(moduleRoot(t), "CONTRIBUTING.md")); !strings.Contains(doc, "make doctor") {
		t.Error("CONTRIBUTING.md must tell a contributor to run `make doctor` before the edit-test loop")
	}
	// The three tools the release-path targets need and nothing else
	// preflights: a gap there otherwise arrives as a raw tar or shasum
	// error, after a contributor has read a target that promised to check
	// this machine.
	for _, want := range []string{`"repro"`, `"artifacts, release"`} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make doctor must name the target that needs %s when that tool is missing", want)
		}
	}
	// The git floor is the one prerequisite with a named minimum beyond
	// presence: README states it and `gauntlet doctor` enforces it against
	// gitx.MinVersion, so the Makefile spelling has to stay that value or the
	// two doctors disagree about one machine.
	if gitx.MinVersion != "2.24" {
		t.Errorf("gitx.MinVersion is %q; make doctor pins 2.24 and README states the same floor", gitx.MinVersion)
	}
	// A stub git below the floor must fail the run; presence alone passed it
	// before, and the failure arrived later as a raw unknown-option error.
	stubDir := t.TempDir()
	// The Go test jobs and release builds need none of these tools.
	for _, name := range []string{"uv", "uvx", "shellcheck", "npx", "fc-match", "chromium", "magick", "ffmpeg", "rsvg-convert"} {
		if err := os.WriteFile(filepath.Join(stubDir, name), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		version string
		wantErr bool
	}{
		{version: "2.20.0", wantErr: true},
		{version: "2.24.0"},
		{version: "2.43.0"},
	} {
		t.Run("git "+tc.version, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "doctor",
				fmt.Sprintf("TMPDIR=%s", filepath.Join(t.TempDir(), "scratch")))
			cmd.Dir = moduleRoot(t)
			env := cleanMakeEnv()
			gitDir := t.TempDir()
			script := "#!/bin/sh\necho 'git version " + tc.version + "'\n"
			if err := os.WriteFile(filepath.Join(gitDir, "git"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			var filtered []string
			path := gitDir + string(os.PathListSeparator) + stubDir
			for _, e := range env {
				if after, ok := strings.CutPrefix(e, "PATH="); ok {
					path += string(os.PathListSeparator) + after
					continue
				}
				filtered = append(filtered, e)
			}
			// Doctor also probes writable GOPATH/GOMODCACHE; point them at
			// scratch dirs so a read-only ambient home fails git here for
			// the wrong reason instead of passing.
			goScratch := t.TempDir()
			cmd.Env = append(filtered, "PATH="+path,
				"GOPATH="+goScratch,
				"GOMODCACHE="+filepath.Join(goScratch, "pkg", "mod"))
			out, err := cmd.CombinedOutput()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("make doctor accepted git %s:\n%s", tc.version, out)
				}
				if !strings.Contains(string(out), "MISSING git 2.24 or newer (found "+tc.version+")") {
					t.Fatalf("the failure must name the git floor:\n%s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("make doctor rejected git %s: %v\n%s", tc.version, err, out)
			}
		})
	}
}

// makefileRecipe, which deps_test.go owns, reads the lines of one target
// without its rule line; the doctor test above is its second caller, which is
// what keeps that helper from drifting to one caller's shape.

// A scratch directory that cannot be written to used to reach the loop as a
// green run: `mkdir -p` succeeds on an existing read-only directory, go test
// fails with a permission error the preflight never saw, the status file the
// recipe reads is never written, and `[ "" -ne 0 ]` is a usage error that
// leaves the recipe exiting 0. Every test target has to refuse it up front and
// say which path and which knob, and the failure has to be a failure.
func TestUnwritableTestScratchDirectoryFailsTheTestTargets(t *testing.T) {
	root := moduleRoot(t)
	if os.Getuid() == 0 {
		t.Skip("root writes into a directory with mode 555")
	}
	scratch := filepath.Join(t.TempDir(), "read-only")
	if err := os.MkdirAll(scratch, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(scratch, 0o755) })

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, target := range []string{"test-tmpdir", "doctor"} {
		t.Run(target, func(t *testing.T) {
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", target, "TMPDIR="+scratch)
			cmd.Dir = root
			cmd.Env = cleanMakeEnv()
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make %s with an unwritable TMPDIR reported success:\n%s", target, out)
			}
			if !strings.Contains(string(out), "writable") {
				t.Errorf("make %s must say the scratch directory is not writable:\n%s", target, out)
			}
			if !strings.Contains(string(out), scratch) {
				t.Errorf("make %s must print the path it could not write to:\n%s", target, out)
			}
		})
	}

	// The full target has to fail for the same reason, not run a suite and
	// exit 0 over a status file that was never written.
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-fast",
		"PKG=./internal/humanize", "RUN=TestDuration", "TMPDIR="+scratch)
	cmd.Dir = root
	cmd.Env = cleanMakeEnv()
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("make test-fast with an unwritable TMPDIR reported success:\n%s", out)
	}
}

// A writable scratch directory is the normal case, and the probe must not
// narrow it: it creates and removes its own file and leaves the run alone.
func TestWritableTestScratchDirectoryStillPasses(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "scratch")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-tmpdir", "TMPDIR="+scratch)
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make test-tmpdir with a writable TMPDIR: %v\n%s", err, out)
	}
}

// The module cache is where the first tidy or build downloads, and it is the
// one writable directory the doctor and tidy preflights did not probe: a
// read-only home or a stale root-owned cache made `make check` fail in tidy
// with a wall of permission errors while `make doctor` reported every
// prerequisite present. Both must name the cache and the GOMODCACHE override.
//
// GOPATH is the same gap one level up: `go run` fetches the pinned
// staticcheck and govulncheck under GOPATH, not under GOMODCACHE, so an
// unwritable GOPATH passed the cache probe and failed mid-fetch with a
// sumdb permission error. doctor, staticcheck, and vuln must probe it and
// name the GOPATH override.

// GOCACHE is the same gap one level further: every build and test compiles
// there, so an unwritable build cache passed doctor and failed the first
// `make build` with 'failed to initialize build cache' and no fix named.
// doctor must probe it, and toolchain-min (the gate build, tidy, check,
// test, and ci all run first) must refuse before any compile starts.
//
// The override each probe names is the environment variable, never
// `go env -w`: the Makefile exports GOENV=off over every recipe, so a
// value written to the go env file never reaches `go env GOMODCACHE`
// here and the retry fails the same way. A remedy that cannot work sends
// the contributor round the loop once per cache.
func TestMakefileDoctorAndTidyProbeTheModuleCache(t *testing.T) {
	text := makefileText(t)
	for _, bad := range []string{
		"go env -w GOMODCACHE",
		"go env -w GOPATH",
		"go env -w GOCACHE",
	} {
		if strings.Contains(text, bad) {
			t.Errorf("Makefile must not advise %q: GOENV=off closes the go env file over every recipe, so that write never takes effect here", bad)
		}
	}
	for _, want := range []string{
		"$(GO) env GOMODCACHE",
		"a writable Go module cache",
		"GOMODCACHE=/path/to/modcache",
		"tidy: the Go module cache",
		"$(GO) env GOPATH",
		"a writable Go path",
		"GOPATH=/path/to/gopath",
		"staticcheck: GOPATH",
		"vuln: GOPATH",
		"$(GO) env GOCACHE",
		"a writable Go build cache",
		"GOCACHE=/path/to/gocache",
		"toolchain-min: the Go build cache",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("Makefile must probe the module cache and name the override (%q)", want)
		}
	}
	if os.Getuid() == 0 {
		t.Skip("root writes into a directory with mode 555")
	}
	modcache := filepath.Join(t.TempDir(), "modcache")
	if err := os.MkdirAll(modcache, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(modcache, 0o755) })
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	for _, tc := range []struct {
		target string
		want   string
	}{
		{target: "doctor", want: "MISSING a writable Go module cache (" + modcache + ")"},
		{target: "tidy", want: "tidy: the Go module cache " + modcache + " is not writable"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", tc.target)
			cmd.Dir = moduleRoot(t)
			env := without(cleanMakeEnv(), "GOMODCACHE=")
			cmd.Env = append(env, "GOMODCACHE="+modcache)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make %s with an unwritable GOMODCACHE reported success:\n%s", tc.target, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("make %s must name the unwritable module cache:\n%s", tc.target, out)
			}
			if !strings.Contains(string(out), "GOMODCACHE") {
				t.Errorf("make %s must name the GOMODCACHE override:\n%s", tc.target, out)
			}
		})
	}
	gocache := filepath.Join(t.TempDir(), "gocache")
	if err := os.MkdirAll(gocache, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(gocache, 0o755) })
	for _, tc := range []struct{ target, want string }{
		{target: "doctor", want: "MISSING a writable Go build cache (" + gocache + ")"},
		{target: "toolchain-min", want: "toolchain-min: the Go build cache " + gocache + " is not writable"},
	} {
		t.Run(tc.target+"_gocache", func(t *testing.T) {
			cmd := exec.CommandContext(ctx, "make", "--no-print-directory", tc.target)
			cmd.Dir = moduleRoot(t)
			env := without(cleanMakeEnv(), "GOCACHE=")
			cmd.Env = append(env, "GOCACHE="+gocache)
			out, err := cmd.CombinedOutput()
			if err == nil {
				t.Fatalf("make %s with an unwritable GOCACHE reported success:\n%s", tc.target, out)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Errorf("make %s must name the unwritable build cache:\n%s", tc.target, out)
			}
			if !strings.Contains(string(out), "GOCACHE") {
				t.Errorf("make %s must name the GOCACHE override:\n%s", tc.target, out)
			}
		})
	}
}

// The help listing is the only index of the targets a contributor runs, and
// its column was 14 wide: check-workflow-shell, the longest documented name,
// overran it and ate the gap before its description, so the one target a
// reader looks up there was the one they could not read.
func TestMakefileHelpColumnFitsEveryDocumentedTarget(t *testing.T) {
	text := makefileText(t)
	if !strings.Contains(text, `%-22s`) {
		t.Fatal("make help must pad the target column wide enough for the longest documented name")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "help")
	cmd.Dir = moduleRoot(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make help: %v\n%s", err, out)
	}
	const name = "check-workflow-shell"
	line := ""
	for raw := range strings.SplitSeq(string(out), "\n") {
		if strings.Contains(raw, name) {
			line = raw
			break
		}
	}
	if line == "" {
		t.Fatalf("make help does not list %s:\n%s", name, out)
	}
	if !strings.Contains(line, name+" ") {
		t.Fatalf("make help runs the description of %s into its name:\n%s", name, line)
	}
	// Piped output (a log, a CI step, another command) is not a terminal,
	// so the listing must carry no colour there either.
	if strings.Contains(string(out), "\x1b[") {
		t.Fatalf("make help piped must not emit ANSI colour:\n%s", out)
	}
}

// The site deploy had no target and no pin: a maintainer ran whatever
// wrangler was on PATH, from whatever directory, so the bytes served
// depended on the operator and a rejected config surfaced only in the
// deploy itself. Both targets must name the one config by absolute path
// (its assets directory is relative to the file) and fetch the pinned
// wrangler through npx, and the check must dry-run rather than upload.
func TestMakefileSiteDeployTargetsPinWrangler(t *testing.T) {
	pin := makefilePin(makefileText(t), "WRANGLER_VERSION")
	if pin == "" {
		t.Fatal("the Makefile does not pin WRANGLER_VERSION, so a site deploy resolves whatever wrangler is current")
	}
	for _, target := range []string{"site-check", "site-deploy"} {
		recipe := makefileRecipe(makefileText(t), target)
		if recipe == "" {
			t.Fatalf("Makefile must declare a %s target", target)
		}
		for _, want := range []string{
			"npx --yes --ignore-scripts wrangler@$(WRANGLER_VERSION)",
			`--config "$(CURDIR)/site/wrangler.jsonc"`,
			"command -v npx",
		} {
			if !strings.Contains(recipe, want) {
				t.Errorf("make %s must contain %q; an unpinned or relative config deploys a different site than the one in the tree", target, want)
			}
		}
	}
	if recipe := makefileRecipe(makefileText(t), "site-check"); !strings.Contains(recipe, "deploy --dry-run") {
		t.Error("make site-check must dry-run the deploy; a check that uploads is a deploy under another name")
	}
	if strings.Contains(makefileRecipe(makefileText(t), "site-deploy"), "--dry-run") {
		t.Error("make site-deploy must not dry-run; it is the publish")
	}
	// A deploy that skips the dry run turns a config the pinned wrangler
	// rejects into a publish-time failure; the dependency is what makes
	// site-check a gate rather than advice.
	if !strings.Contains(makefileText(t), "site-deploy: site-check") {
		t.Error("make site-deploy must depend on site-check, so the dry run precedes every publish")
	}
	if doc := readRepoFile(t, filepath.Join(moduleRoot(t), "CONTRIBUTING.md")); !strings.Contains(doc, "make site-deploy") {
		t.Error("CONTRIBUTING.md must tell a maintainer to publish with `make site-deploy`, not an unpinned wrangler")
	}
	if doc := readRepoFile(t, filepath.Join(moduleRoot(t), "CONTRIBUTING.md")); !strings.Contains(doc, "no rollback target") {
		t.Error("CONTRIBUTING.md must state that a site deploy has no rollback target, so a bad publish is fixed and redeployed rather than rolled back")
	}
	// The login command the doc hands a maintainer is a fetch site too:
	// `npx wrangler login` resolves the latest wrangler, so the session is
	// minted by a release this tree never chose. Name the pin it must carry.
	if doc := readRepoFile(t, filepath.Join(moduleRoot(t), "CONTRIBUTING.md")); !strings.Contains(doc, "npx --ignore-scripts wrangler@"+pin+" login") {
		t.Errorf("CONTRIBUTING.md must name the pinned login `npx --ignore-scripts wrangler@%s login`; an unpinned login resolves the latest wrangler", pin)
	}
	// The session the login mints must be the one the publish reads:
	// `wrangler login` writes it under the operator's config home, so a
	// test-scratch XDG_CONFIG_HOME in site-deploy's recipe hides it and the
	// deploy fails unauthenticated after the dry run passed. site-check is
	// the inverse: a dry run needs no session, and wrangler mkdirs the
	// config home for its log on every run, so a read-only or root-owned
	// ~/.config failed `make verify` before the config was ever read. The
	// check names its own scratch home under TMPDIR and never the deploy
	// one, so the two cannot drift onto each other's session.
	if recipe := makefileRecipe(makefileText(t), "site-deploy"); !strings.Contains(recipe, `XDG_CONFIG_HOME="$(WRANGLER_CONFIG_HOME)"`) {
		t.Error("make site-deploy must read the wrangler session from $(WRANGLER_CONFIG_HOME); a scratch config home hides the login session from the publish")
	}
	if recipe := makefileRecipe(makefileText(t), "site-check"); !strings.Contains(recipe, `XDG_CONFIG_HOME="$(WRANGLER_CHECK_CONFIG_HOME)"`) {
		t.Error("make site-check must name its scratch config home $(WRANGLER_CHECK_CONFIG_HOME); the operator's ~/.config is read-only or root-owned on machines that still validate the config")
	}
	if recipe := makefileRecipe(makefileText(t), "site-check"); strings.Contains(recipe, `XDG_CONFIG_HOME="$(WRANGLER_CONFIG_HOME)"`) {
		t.Error("make site-check must not redirect into the deploy config home; a dry run needs no session and must not depend on one")
	}
	if !strings.Contains(makefileText(t), "WRANGLER_CONFIG_HOME ?= $(HOME)/.config") {
		t.Error("WRANGLER_CONFIG_HOME must default to $(HOME)/.config, the config home `wrangler login` writes to by default")
	}
	if doc := readRepoFile(t, filepath.Join(moduleRoot(t), "CONTRIBUTING.md")); !strings.Contains(doc, "WRANGLER_CONFIG_HOME") {
		t.Error("CONTRIBUTING.md must name WRANGLER_CONFIG_HOME, so a maintainer whose session lives elsewhere knows how to point the deploy at it")
	}
	// The schema reference is the same floating-`latest` hazard in editor
	// clothing: an unversioned unpkg URL resolves whatever wrangler is
	// current, so the file the editor validates against drifts from the
	// pinned binary that deploys it. Pin it to WRANGLER_VERSION.
	config := readRepoFile(t, filepath.Join(moduleRoot(t), "site", "wrangler.jsonc"))
	want := `"https://unpkg.com/wrangler@` + pin + `/config-schema.json"`
	if !strings.Contains(config, want) {
		t.Errorf("site/wrangler.jsonc must pin its $schema to %q; an unversioned URL resolves the latest wrangler schema, not the pinned deploy tool", want)
	}
	// The config names one route, the custom domain, and wrangler's default
	// publishes a second public origin beside it: the worker's
	// gauntlet-site.<account>.workers.dev subdomain, serving the same static
	// assets with none of the route, header, or cache governance this tree
	// pins for the domain. `workers_dev: false` is the explicit refusal of
	// that second origin; without the line the deploy's surface is whatever
	// wrangler's default chose this release.
	if !strings.Contains(config, `"workers_dev": false`) {
		t.Error("site/wrangler.jsonc must set \"workers_dev\": false; the default also publishes the site on the account's workers.dev subdomain, a second public origin no test or header here governs")
	}
	// The one route the deploy owns is the custom domain the site's own
	// metadata names (`og:image` in site/public/index.html): a route
	// spelled as a workers.dev pattern, or dropped to the default, would
	// publish the same assets under an origin no header or cache rule in
	// this tree governs, and the custom-domain flag is what binds the
	// deploy to the domain Cloudflare already holds. Pin the route as
	// written, not a prefix of it a second route could hide behind.
	if !strings.Contains(config, `"routes": [{ "pattern": "gauntlet.rocks", "custom_domain": true }]`) {
		t.Error(`site/wrangler.jsonc must route exactly "gauntlet.rocks" as a custom domain; a workers.dev route or a dropped route publishes the site at an origin no header here governs`)
	}
}

// scripts/shots.sh names the two font families render.py draws with, and
// Chromium substitutes a fallback silently when one is absent, so the
// checked-in PNGs could change shape with no error. The script has to
// preflight both families with fc-match (and refuse when fontconfig is
// absent) before it renders, and doctor has to name fc-match so a fresh
// machine learns it from the one run that lists every prerequisite.
func TestShotsPreflightTheFontsItNames(t *testing.T) {
	shots := readRepoFile(t, filepath.Join(moduleRoot(t), "scripts", "shots.sh"))
	for _, want := range []string{"command -v fc-match", `'DejaVu Sans Mono'`, `'MesloLGS Nerd Font Mono'`} {
		if !strings.Contains(shots, want) {
			t.Errorf("scripts/shots.sh must preflight %q before rendering; a substituted fallback silently changes the checked-in picture", want)
		}
	}
	preflight := strings.Index(shots, "command -v fc-match")
	render := strings.Index(shots, "TestWriteShots")
	if preflight < 0 || render < 0 || preflight > render {
		t.Error("scripts/shots.sh must preflight the fonts before it renders the frames, not after")
	}
	if recipe := makefileRecipe(makefileText(t), "doctor"); !strings.Contains(recipe, "command -v fc-match") {
		t.Error("make doctor must check fc-match; scripts/shots.sh refuses without it and a fresh machine should learn that from doctor")
	}
	if recipe := makefileRecipe(makefileText(t), "doctor"); !strings.Contains(recipe, "command -v bash") {
		t.Error("make doctor must check bash; scripts/shots.sh runs under it and sh cannot run it, so a fresh machine should learn that from doctor")
	}
	// Run under sh, the script must name bash itself: its first bashism is
	// `set -o pipefail`, which dash rejects without saying what shell the
	// script needs, and the shebang that names bash is bypassed by `sh`.
	if !strings.Contains(shots, "needs bash") || !strings.Contains(shots, "BASH_VERSION") {
		t.Error("scripts/shots.sh must refuse with a bash message when run under sh, before any bashism executes")
	}
	guard := strings.Index(shots, "BASH_VERSION")
	pipefail := strings.Index(shots, "set -euo pipefail")
	if guard < 0 || pipefail < 0 || guard > pipefail {
		t.Error("scripts/shots.sh must check BASH_VERSION before set -o pipefail, the first bashism a POSIX sh rejects")
	}
	// The renderer runs under uv, so the interpreter is pinned from
	// .python-version and the ambient project is isolated: without either,
	// uv takes the newest patch at or above the floor or the host system
	// Python, and reads whatever project the maintainer's shell carries, so
	// the checked-in picture follows the machine it was made on.
	for _, want := range []string{"UV_PYTHON", ".python-version", "uv run --isolated"} {
		if !strings.Contains(shots, want) {
			t.Errorf("scripts/shots.sh must pin %q so the renderer interpreter does not follow the host", want)
		}
	}
	// The frame render goes through make test-fast, whose RUN_TESTS refuses
	// a run that selected nothing: a bare `go test -run` exits 0 over a
	// renamed or constrained-away TestWriteShots and the script then
	// rasterizes frames an earlier run left behind. test-fast, not
	// test-pkg: the render takes no figure, so the race detector's compile
	// bought nothing the first run did not already draw.
	renderLine := ""
	for line := range strings.SplitSeq(shots, "\n") {
		if strings.Contains(line, "TestWriteShots") && !strings.HasPrefix(strings.TrimSpace(line), "#") {
			renderLine = line
		}
	}
	if !strings.Contains(renderLine, "test-fast PKG=./internal/ui RUN=TestWriteShots") {
		t.Errorf("scripts/shots.sh must render through make test-fast (PKG=./internal/ui RUN=TestWriteShots); a bare go test passes over a test it never ran, got: %q", renderLine)
	}
}

// go test's own 10m default is shorter than internal/runner takes under
// the race detector on a slow host, so every recipe that runs the suite
// names its deadline, and a command-line TESTFLAGS, which replaces the
// default flags, keeps it.
// A test that skips itself (TestWriteShots off a shot run) passes `go test`
// either way, and only the verbose verdict names it. RUN_TESTS tallies those
// verdicts, so -v has to be forced after TESTFLAGS the way -count=1 and
// -shuffle=on are: under the defaults a skipped test read as a pass with no
// count at all, which is a silent skip in the gate that promised to print one.
// The tally matches any indent, since a subtest nested under a subtest is
// indented past four spaces and the old four-space match missed it.
//
// TestWriteShots lives in internal/ui and skips unless SHOT_DIR is set, so it
// is the one test that provably skips under every gate invocation. The
// dry-run assertions pin cover's forced -v without paying for a second full
// suite: cover's tally is the same awk the recipe here exercises.
//
// `go test` also exits 0 when a -run pattern selects nothing, or when a
// package's tests all leave the build under the tags in use. RUN_TESTS
// refuses both shapes; cover runs its own copy of the recipe rather than
// RUN_TESTS, so it carries the same refusal, and a PKG= names its
// whole-tree refusal the way it does for `test`. A full cover suite to
// prove the refusal from the log would pay the gate it guards, so the
// refusal is pinned on the recipe text and on the PKG= refusal, which
// does run.
func TestMakefileTestReportsSkippedTests(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	// A nested run must replace the published log without truncating an open reader.
	dist := t.TempDir()
	log := filepath.Join(dist, "test.log")
	if err := os.WriteFile(log, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous, err := os.Stat(log)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, "make", "--no-print-directory", "test-pkg",
		"PKG=./internal/ui", "RUN=TestWriteShots", "DIST="+dist)
	cmd.Dir = moduleRoot(t)
	cmd.Env = cleanMakeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make test-pkg on a skipping test: %v\n%s", err, out)
	}
	current, err := os.Stat(log)
	if err != nil || os.SameFile(previous, current) {
		t.Fatalf("test-pkg did not publish a separate log: %v", err)
	}
	if !strings.Contains(string(out), "1 test(s) skipped in this run") {
		t.Fatalf("a skipped test must be counted in the output of the gate that passed over it:\n%s", out)
	}
	if !strings.Contains(string(out), "--- SKIP: TestWriteShots") {
		t.Fatalf("the report must name the skipped test:\n%s", out)
	}
	for _, target := range [][]string{
		{"test"},
		{"test-pkg", "PKG=./internal/humanize"},
		{"test-fast", "PKG=./internal/humanize"},
		{"cover"},
		{"test", "TESTFLAGS=-race"},
	} {
		dry := exec.CommandContext(ctx, "make", append([]string{"--no-print-directory", "--dry-run"}, target...)...)
		dry.Dir = moduleRoot(t)
		dry.Env = cleanMakeEnv()
		dout, derr := dry.CombinedOutput()
		if derr != nil {
			t.Fatalf("make --dry-run %v: %v\n%s", target, derr, dout)
		}
		if !strings.Contains(string(dout), "-shuffle=on -v ") {
			t.Errorf("make %v does not force -v after TESTFLAGS, so its skip tally reads nothing:\n%s", target, dout)
		}
		if !strings.Contains(string(dout), "[[:space:]]*--- SKIP:") {
			t.Errorf("make %v skip tally does not match any subtest indent:\n%s", target, dout)
		}
		// The kept log lives under $(DIST)/, beside cover's, not under the
		// test scratch directory: a CI leg runs on a fresh runner whose
		// scratch dies with the job, so a log kept only there was a record
		// no later run could read, and five of six legs kept none at all.
		if target[0] != "cover" && !strings.Contains(string(dout), `kept_log="dist/test.log"`) {
			t.Errorf("make %v does not keep its log under $(DIST)/ for the gate-timings upload:\n%s", target, dout)
		}
		// The kept exits stamp elapsed and start onto the log before
		// deciding, and remove only the status file; a log deleted on the
		// failing exit is the record the gate most needs gone.
		// The stamp carries TESTFLAGS beside the elapsed, because test and
		// test-fast keep the same log: without the mode, a fast-loop
		// elapsed reads as the race gate's when the log is compared.
		if !strings.Contains(string(dout), "elapsed ${elapsed}s started ${started}") || !strings.Contains(string(dout), "TESTFLAGS='") {
			t.Errorf("make %v does not stamp elapsed/start and its build mode (TESTFLAGS) onto its kept log:\n%s", target, dout)
		}
		fail := `kept per-package times in $kept_log (elapsed ${elapsed}s)" >&2; exit "$rc"`
		if target[0] == "cover" {
			fail = `kept per-package times in $log (elapsed ${elapsed}s)" >&2; rm -f "$log.status"; exit "$rc"`
		}
		if !strings.Contains(string(dout), fail) {
			t.Errorf("make %v deletes its kept log on a failing exit instead of naming it:\n%s", target, dout)
		}
		// The empty-package refusal must not exit before the skip tally, so
		// a run that skipped tests and selected none in a package names
		// both instead of only the second.
		if target[0] == "cover" {
			if i, j := strings.Index(string(dout), "skipped=$(awk"), strings.Index(string(dout), `if [ -n "$empty" ]; then echo "cover: kept`); i < 0 || j < 0 || i > j {
				t.Errorf("make cover exits on its empty-package refusal before its skip tally, so a run that did both named only the empty package")
			}
		} else {
			if i, j := strings.Index(string(dout), "skipped=$(awk"), strings.Index(string(dout), `if [ -n "$empty" ]; then echo "test: kept`); i < 0 || j < 0 || i > j {
				t.Errorf("make %v exits on its empty-package refusal before its skip tally, so a run that did both named only the empty package", target)
			}
		}
	}
	coverDry := exec.CommandContext(ctx, "make", "--no-print-directory", "--dry-run", "cover")
	coverDry.Dir = moduleRoot(t)
	coverDry.Env = cleanMakeEnv()
	cout, cerr := coverDry.CombinedOutput()
	if cerr != nil {
		t.Fatalf("make --dry-run cover: %v\n%s", cerr, cout)
	}
	if !strings.Contains(string(cout), "cover: a package selected no tests") || !strings.Contains(string(cout), "no tests to run|no test files") {
		t.Errorf("make cover passes over an empty package in silence, where `go test` exits 0 on a pattern that selects nothing:\n%s", cout)
	}
	if !strings.Contains(string(cout), "NEEDS_NO_PKG") && !strings.Contains(string(cout), "make test-pkg") {
		t.Errorf("make cover drops a PKG= in silence instead of naming the whole-tree refusal test names:\n%s", cout)
	}
	if !strings.Contains(string(cout), "cover: kept per-package times") || !strings.Contains(string(cout), "coverage.log") {
		t.Errorf("make cover discards its per-package times, so a slow package has no kept record to read:\n%s", cout)
	}
	// A `tee` that cannot write its log fails the pipeline while the suite
	// itself may have passed: without the capture, cover carried on to
	// read a status file beside a log that never landed and reported a
	// green floor over no record. The failure must name the loss and exit.
	if !strings.Contains(string(cout), `tee "$log" || {`) || !strings.Contains(string(cout), "cover: failed to keep the run log at $log") {
		t.Errorf("make cover does not fail when keeping its log fails, so a lost log reads as a green run:\n%s", cout)
	}
	// Every exit that kept the log names it; the only `rm -f` of the log
	// itself is the unwritable-scratch refusal, whose log records a run that
	// never happened. A dry run cannot tell those exits apart, so the
	// kept exits are pinned by their own lines instead: each must remove
	// only the status file.
	for _, kept := range []string{
		`kept per-package times in $log (elapsed ${elapsed}s)" >&2; rm -f "$log.status"; exit "$rc"`,
		`kept per-package times in $log (elapsed ${elapsed}s)" >&2; rm -f "$log.status"; exit 1`,
	} {
		if !strings.Contains(string(cout), kept) {
			t.Errorf("make cover discards its kept log on a failing exit; missing %q:\n%s", kept, cout)
		}
	}
	if !strings.Contains(string(cout), "elapsed ${elapsed}s started ${started}") || !strings.Contains(string(cout), "TESTFLAGS='") {
		t.Errorf("make cover stamps no elapsed time, start, and build mode (TESTFLAGS) onto its kept log, so its times cannot be compared across runs:\n%s", cout)
	}
	// The empty-package refusal must not exit before the skip tally: a run
	// that skipped tests in one package and selected none in another named
	// only the second. The refusal fires after the tally now, so both print.
	if i, j := strings.Index(string(cout), "skipped=$(awk"), strings.Index(string(cout), `if [ -n "$empty" ]; then echo "cover: kept`); i < 0 || j < 0 || i > j {
		t.Errorf("make cover exits on its empty-package refusal before its skip tally, so a run that did both named only the empty package:\n%s", cout)
	}
	pkgCmd := exec.CommandContext(ctx, "make", "--no-print-directory", "cover", "PKG=./internal/prompt")
	pkgCmd.Dir = moduleRoot(t)
	pkgCmd.Env = cleanMakeEnv()
	pout, perr := pkgCmd.CombinedOutput()
	if perr == nil {
		t.Fatalf("make cover PKG=./internal/prompt succeeded, so the dropped package passed over nothing:\n%s", pout)
	}
	if !strings.Contains(string(pout), "cover runs the whole tree and takes no PKG") {
		t.Errorf("make cover PKG= must refuse rather than ignore the package:\n%s", pout)
	}
}

// The bench line carries no flags that change which work is timed
// or how it is measured. A `-fuzz`, `-benchtime`, profile or trace
// flag turns the figure into a different workload than the shipped
// mode the target promises; a pattern selecting nothing is already
// refused by the target's own no-benchmark check (see
// TestMakefileSpeedFiguresRunInShippedMode in speedmode_test.go).
// Instrumentation (-race, -cover/-coverprofile) and compiler flags
// (-gcflags, which can switch optimization off) likewise time a
// different build than ships, so a bench command carrying any of
// them, in any spelling go test accepts, must fail here rather
// than pass as the shipped-mode figure. The same holds for a
// -tags (a different program), an -exec wrapper (a different
// runner), a -short (shortened work), and the CGO_ENABLED=1 or
// GOEXPERIMENT= environment prefixes: none instruments, and each
// moved the figure off the shipped build or workload while the
// name scan read it clean.
//
// The scan reads logical lines and tokenizes flags the way
// speedmode_test.go does, not physical lines by substring: a
// continued recipe puts the flag that matters on the next line, a
// `-test.bench` spelling carries no "-bench" substring at all, and
// a bare `go test` names the same command without $(GO). Each of
// those spellings read clean under the old substring scan while
// timing instrumented or uncalibrated work as a shipped figure.
// The Makefile's own refusal echoes name the flags it refuses on
// the same logical line as a `go test` mention (see the echoed
// bench help case in speedmode_test.go) and are not timed
// commands, so they are skipped by that marker.
//
// Bool flags are judged enabled, as speedmode_test.go judges them:
// `-race=false` beside `-bench=.` times the shipped build (the
// "race explicitly off" case there), so the name-only scan here
// refused it and failed an unchanged bench for a switch that is
// off. A non-bool flag's =value is its argument, never a switch
// (-cpuprofile=false names a file), so hasEnabledSpeedFlag's
// always-on rule for those keeps them refused. Two spellings carry
// their flags where speedFlags never looks: a bench line expanding
// $(TESTFLAGS) inherits the default `-race` the variable holds
// today (TESTFLAGS ?= -race -shuffle=on), and a `GOFLAGS=-race`
// assignment prefixing the command sets flags through the
// environment the exported override otherwise pins. Both read clean
// under the name scan while timing instrumented work as shipped.
//
// benchLineGOFLAGSInstrumented reports whether one logical line sets
// GOFLAGS=<value> with an instrumentation flag in the value: the
// assignment prefix a recipe puts before the test command reaches the go
// command through the environment, where speedFlags (which reads only
// dash-led words) never sees it. The exported Makefile pin (override
// GOFLAGS := -mod=readonly) covers the ambient value; a per-command
// prefix is the same flags arriving by the other door. A -tags, -exec,
// or -short in the value changes the program, its runner, or its
// workload the same way it does spelled beside the command, so it
// refuses here too rather than only under the dash-led scan. The
// value is read off the raw line, not a quote-split field: the shell
// binds GOFLAGS="-race" to -race, so a FieldsFunc split on the quote
// read the value as empty and timed the detector build as shipped.
// A quoted value runs to its closing quote, spaces included, so
// GOFLAGS="-benchtime 1x" reaches the pin check whole; a pinned
// -benchtime inside GOFLAGS refuses the same way it does beside
// the command, since it fixes the iteration count the figure
// divides by.
func benchLineGOFLAGSInstrumented(line string) bool {
	for rest := line; ; {
		_, after, ok := strings.Cut(rest, "GOFLAGS=")
		if !ok {
			break
		}
		rest = after
		quoted := strings.HasPrefix(after, "\"") || strings.HasPrefix(after, "'")
		value := strings.TrimLeft(after, "\"'`")
		if quoted {
			if end := strings.IndexAny(value, "\"'"); end >= 0 {
				value = value[:end]
			}
		} else {
			for i := range len(value) {
				if value[i] == ' ' || value[i] == '\t' || value[i] == ';' || value[i] == '&' || value[i] == '|' || value[i] == '(' || value[i] == ')' {
					value = value[:i]
					break
				}
			}
		}
		value = strings.Trim(value, "\"'`")
		flags := speedFlags("-x " + value)
		if instrumentedSpeedFlags(flags) || figureChangingSpeedFlags(flags) || benchtimePinned(value) {
			return true
		}
		// -cpu in GOFLAGS pins the parallelism a figure is taken at
		// the same way it does spelled beside the command: a GOFLAGS
		// prefix carrying it read clean while the timed command ran
		// at that GOMAXPROCS list, so its figure compared against a
		// default-pool run at a different workload. figureChanging-
		// SpeedFlags already names cpu; the explicit check keeps the
		// refusal if that list ever narrows.
		if hasEnabledSpeedFlag(flags, "cpu") {
			return true
		}
	}
	return false
}

// benchLineBuildEnv reports whether one logical line prefixes the
// command with an environment assignment that changes the timed build
// without naming a flag at all: a CGO_ENABLED other than 0 (cgo on
// where the bench target pins it off: every value but "0" resolves to
// cgo enabled, empty included), a non-empty GOEXPERIMENT (an experiment the
// shipped build does not carry), a GOFIPS140 other than off (a FIPS
// module the shipped off build does not link), or a GOAMD64/GOARM64 level other than
// the shipped v1/v8.0 (vector code the shipped binary never runs; a
// per-command prefix is the one door the Makefile's exported level
// pins do not close, because a shell assignment beside the command
// wins over the exported value, where GOENV=off and the pins cover
// the env file and the command line), a non-empty GODEBUG,
// GOMAXPROCS, GOGC, GOMEMLIMIT, GOTRACEBACK or GORACE (runtime
// settings the test binary reads, so the figure times a workload the
// shipped binary never runs; GOGC=off never collects, so allocation
// work the shipped binary pays for vanishes from the figure, and a
// quiet GOGC or a tight GOMEMLIMIT charges collection it never
// takes). The bench line's own
// CGO_ENABLED=0 pin, an empty GOEXPERIMENT=, and the shipped levels
// stay accepted; only a self-expansion ($(GOAMD64), ${GOAMD64})
// stays accepted, its effective value being the probe's job: a
// bare $-prefix ($v3, ${LVL}, $(LEVEL), $$(...)) names no make
// variable this line knows, and in a recipe the shell expands it
// (a shell variable, another variable's value, a command
// substitution) to a level nobody here named, so it refuses like
// the literal it would produce. The value is read whole past any
// quote, not split on it: the shell binds
// GOAMD64="v3" (or 'v3', `v3`) to v3, so a FieldsFunc split on the
// quote read the value as empty and timed the wider level as shipped.
func benchLineBuildEnv(line string) bool {
	// anyValue reports whether any assignment of key satisfies bad.
	// Every occurrence is judged: beside one command the shell's
	// last assignment wins, so GOAMD64=v1 GOAMD64=v3 times v3.
	anyValue := func(key string, bad func(string) bool) bool {
		rest := line
		for {
			_, after, ok := strings.Cut(rest, key)
			if !ok {
				return false
			}
			rest = after
			v := strings.TrimLeft(after, "\"'`")
			// A parenthesised expansion ($(LEVEL), $$(...)) carries
			// its own closing paren: cut past it whole, or the value
			// reads as "" at the "(" and every $... slips the check
			// that judges it. Any other value ends at the first
			// shell separator, "(" and ")" included.
			if strings.HasPrefix(v, "$(") {
				if depth := strings.Index(v, ")"); depth >= 0 {
					v = v[:depth+1]
				} else {
					v = v[:strings.IndexFunc(v, func(r rune) bool { return r == ' ' || r == '\t' || r == '\n' })]
				}
			} else if end := strings.IndexFunc(v, func(r rune) bool {
				switch r {
				case ' ', '\t', '\n', ';', '&', '|', '(', ')', '\'', '"', '`':
					return true
				}
				return false
			}); end >= 0 {
				v = v[:end]
			}
			if bad(strings.Trim(v, "\"'`")) {
				return true
			}
		}
	}
	// A backquoted value is a command substitution, not the literal
	// the scan reads: a backquoted 0 runs a command that prints
	// nothing, so the go command sees an empty value (cgo on) while
	// the stripped backquotes read as "0".
	if strings.Contains(line, "CGO_ENABLED=`") {
		return true
	}
	if anyValue("CGO_ENABLED=", func(v string) bool { return v != "0" }) {
		return true
	}
	if anyValue("GOEXPERIMENT=", func(v string) bool { return v != "" }) {
		return true
	}
	if anyValue("GOFIPS140=", func(v string) bool { return v != "" && v != "off" }) {
		return true
	}
	// GODEBUG and GOMAXPROCS name no flag and no build input: both are
	// read by the test binary's runtime, so a prefix beside the bench
	// command retimes the shipped workload under settings the shipped
	// binary never carries. GODEBUG=allocfreetrace=1 charges a trace to
	// every allocation the bench makes; GOMAXPROCS=1 pins the pool the
	// same way -cpu=1 does, beside a -N suffix benchstat reads at the
	// default pool. No Makefile pin closes either door (the exports
	// above pin GOFLAGS, the levels, GOEXPERIMENT, and GOFIPS140), so
	// refusing a non-empty prefix here is the only door left, the way
	// a GOEXPERIMENT prefix is refused. An empty value sets nothing
	// and stays accepted.
	if anyValue("GODEBUG=", func(v string) bool { return v != "" }) {
		return true
	}
	if anyValue("GOMAXPROCS=", func(v string) bool { return v != "" }) {
		return true
	}
	// GOGC and GOMEMLIMIT pace the collector the test binary reads at
	// startup the same way: GOGC=off (never collect) or a quiet GOGC
	// times allocation without the collection the shipped binary pays
	// for, and a tight GOMEMLIMIT charges collection it never takes.
	// An empty value sets nothing and stays accepted, as above.
	if anyValue("GOGC=", func(v string) bool { return v != "" }) {
		return true
	}
	if anyValue("GOMEMLIMIT=", func(v string) bool { return v != "" }) {
		return true
	}
	// GOTRACEBACK and GORACE are read by the test binary at startup the
	// same way: GOTRACEBACK sets its crash reporting and GORACE the
	// race detector's own, so a prefix beside the bench figure changes
	// the runtime the figure runs under. An empty value sets nothing
	// and stays accepted, as above.
	if anyValue("GOTRACEBACK=", func(v string) bool { return v != "" }) {
		return true
	}
	if anyValue("GORACE=", func(v string) bool { return v != "" }) {
		return true
	}
	for _, level := range []struct{ key, name, want string }{
		{"GOAMD64=", "GOAMD64", "v1"},
		{"GOARM64=", "GOARM64", "v8.0"},
	} {
		want, name := level.want, level.name
		if anyValue(level.key, func(v string) bool {
			if v == "" {
				return false
			}
			// Only the self-expansion defers to the pin: $(GOAMD64)
			// or ${GOAMD64} (the kv line the dist check reads back).
			// Any other $-value is the shell expanding something
			// this line does not name to a level, and refusing it
			// here is the only door left: the probe reads the
			// make pin, not the shell's expansion of the prefix.
			if v == "$("+name+")" || v == "${"+name+"}" {
				return false
			}
			return v != want
		}) {
			return true
		}
	}
	return false
}

func TestMakefileBenchRunsOneSubBenchmarkAndNoFuzz(t *testing.T) {
	text := makefileText(t)
	// Census first, over the dry-run expansion the way
	// TestMakefileSpeedFiguresRunInShippedMode reads it: the Makefile
	// text scan below skips any logical line carrying a refusal echo,
	// and bench's own timed command rides the same logical line as
	// those echoes (one @-recipe, continuations joined), so the text
	// census reads zero while the guard itself examines the line the
	// echo markers skip. Counting the expansion's timed commands
	// keeps a renamed or buffered bench line from passing unguarded:
	// the expansion names exactly bench's one `go test` figure.
	benchCommands := 0
	for line := range strings.SplitSeq(makefileDryRunText(t, "bench", "PKG=./internal/report"), "\n") {
		// The expansion's refusal echoes and its no-benchmark hint
		// also name `go test` with a -bench word; a timed command is
		// the one that runs it: `go test ... -bench`.
		if !strings.Contains(line, "go test") || !strings.Contains(line, "-bench") {
			continue
		}
		if hasSpeedFigure(speedFlags(line)) && !strings.Contains(line, "reports success") && !strings.Contains(line, "candidates with") {
			benchCommands++
		}
	}
	if benchCommands != 1 {
		t.Errorf("bench guard expansion names %d timed command(s), want exactly bench's own; a renamed or buffered bench line would pass unguarded", benchCommands)
	}
	// The figure's own output must name the shipped mode it ran in:
	// the elapsed stamp lands only in the run log a successful run
	// deletes, so without the printed line a pasted figure carries
	// no build mode beside it (buildspeed-review section 4).
	if !strings.Contains(makefileDryRunText(t, "bench", "PKG=./internal/report"), "bench: $mode") {
		t.Errorf("make bench prints no build-mode line beside its figures; a copied figure would carry no mode beside it")
	}
	// The missing-result check must not reduce both sides to roots: a
	// pattern naming BenchmarkAppendIndexLocked/100 also matches its
	// Duplicate sibling, and stripping every timed line to its root made
	// that sibling's line satisfy the named parent, so a dropped /100
	// sub-case passed beside the sibling's figure. A slash pattern must
	// require a timed Root/sub line (the exact root plus the slash);
	// a bare pattern keeps the root check. The slash is found in the
	// shell pattern (`$$pat`): the make expansion `$(pat)` is empty, so
	// a check keyed on it never sees the slash and accepts any child.
	recipe := makefileRecipe(text, "bench")
	for _, want := range []string{
		"slash = index(pat, \"/\")",
		"ranline[name]",
		"prefix = r \"/\"",
		"index(k, prefix)",
	} {
		if !strings.Contains(recipe, want) {
			t.Errorf("make bench missing-result check lacks %q: a sub-case pattern must require its own Root/sub line, not any line under its root prefix", want)
		}
	}
	if strings.Contains(recipe, "sub(/\\/.*$$/") {
		t.Errorf("make bench missing-result check strips timed lines to roots, so a sibling root sharing the pattern prefix satisfies a dropped sub-case")
	}
	// The census counts the bench line without judging it, and the
	// text scan below skips it (it rides one logical line with the
	// refusal echoes), so a bench line shipped carrying race, a
	// pinned benchtime, a GOGC/GOMEMLIMIT prefix or a GOFLAGS
	// prefix passes both scans clean. Judge the expansion's
	// own timed line with the same predicates the planted table
	// below uses, so an instrumented bench line added to the
	// Makefile fails here even where the text scan never sees it.
	for line := range strings.SplitSeq(makefileDryRunText(t, "bench", "PKG=./internal/report"), "\n") {
		if !strings.Contains(line, "go test") || !strings.Contains(line, "-bench") {
			continue
		}
		if !hasSpeedFigure(speedFlags(line)) || strings.Contains(line, "reports success") || strings.Contains(line, "candidates with") {
			continue
		}
		// figureChangingSpeedFlags is not judged on the expansion:
		// GOTAGS always spells the shipped -tags there (the shipped
		// program, as speedmode_test.go's bench check records), so
		// the figure-changing row is exec/short/cpu/fuzz only here.
		flags := speedFlags(line)
		instrumented := instrumentedSpeedFlags(flags) ||
			hasEnabledSpeedFlag(flags, "exec") || hasEnabledSpeedFlag(flags, "short") ||
			hasEnabledSpeedFlag(flags, "fuzz") || hasEnabledSpeedFlag(flags, "cpu") ||
			benchtimePinned(line) || strings.Contains(line, "$(TESTFLAGS)") ||
			strings.Contains(line, "${TESTFLAGS}") ||
			benchLineGOFLAGSInstrumented(line) || benchLineBuildEnv(line)
		if instrumented {
			t.Errorf("make bench's expanded timed line carries instrumentation, a pinned benchtime, or a build/runtime prefix the shipped figure never takes:\n%s", line)
		}
	}
	for _, line := range logicalLines(text) {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(line, "a speed figure (-bench") ||
			strings.Contains(line, "TESTFLAGS carries a flag") ||
			strings.Contains(line, "is not forwarded: make bench") {
			continue
		}
		if !strings.Contains(line, "go test") && !strings.Contains(line, "$(GO) test") && !strings.Contains(line, "`go test") {
			continue
		}
		flags := speedFlags(line)
		isBench := hasSpeedFlag(flags, "bench") ||
			hasSpeedFlag(flags, "cpuprofile") || hasSpeedFlag(flags, "memprofile") ||
			hasSpeedFlag(flags, "trace") || hasSpeedFlag(flags, "blockprofile") ||
			hasSpeedFlag(flags, "mutexprofile")
		if !isBench {
			continue
		}
		// asmflags/pgo/overlay/buildmode stand beside gcflags: each
		// changes code generation or the linked program without
		// instrumenting it (instrumentedSpeedFlags in
		// speedmode_test.go names the same four), so a bench line
		// carrying one timed a build nothing ships while this scan
		// read it clean. -compiler is judged by value instead:
		// =gc is the shipped compiler, any other value is not, so
		// the enabled-name check below would refuse the shipped
		// spelling too.
		for _, flag := range []string{"fuzz", "race", "cover", "coverprofile", "gcflags", "ldflags", "toolexec", "asan", "msan", "cpuprofile", "memprofile", "trace", "blockprofile", "mutexprofile", "tags", "exec", "short", "cpu", "asmflags", "pgo", "overlay", "buildmode"} {
			if hasEnabledSpeedFlag(flags, flag) {
				t.Errorf("make bench carries -%s, so its figure is not the shipped-mode workload it promises:\n%s", flag, line)
			}
		}
		if strings.Contains(line, "$(TESTFLAGS)") || strings.Contains(line, "${TESTFLAGS}") {
			t.Errorf("make bench expands TESTFLAGS, whose default carries -race, so its figure times instrumented work:\n%s", line)
		}
		if hasNonShippedCompilerFlag(flags) {
			t.Errorf("make bench carries a non-shipped -compiler, so its figure is not the shipped gc workload it promises:\n%s", line)
		}
		if benchLineGOFLAGSInstrumented(line) {
			t.Errorf("make bench sets GOFLAGS carrying instrumentation the shipped figure never takes:\n%s", line)
		}
		if benchLineBuildEnv(line) {
			t.Errorf("make bench prefixes a build-changing environment assignment (CGO_ENABLED=1 or GOEXPERIMENT), so its figure is not the shipped build it promises:\n%s", line)
		}
		if benchtimePinned(line) {
			t.Errorf("make bench pins -benchtime to a fixed iteration count, so its figure is not the calibrated workload it promises:\n%s", line)
		}
	}
	// Planted spellings the old substring scan passed, each refused
	// here or the guard reads clean over the workload it exists
	// to refuse. A plain shipped bench stays accepted.
	for _, tc := range []struct {
		name    string
		command string
		want    bool
	}{
		{"plain bench", "$(GO) test $(GOTAGS) -run='^$$' -bench=. -count=1 ./internal/journal", false},
		{"race beside bench", "$(GO) test -bench=. -race ./...", true},
		{"coverprofile beside bench", "$(GO) test -bench=. -coverprofile=c.out ./...", true},
		{"unoptimized gcflags", "$(GO) test -bench=. -gcflags=all=-N ./...", true},
		{"stripped ldflags", "$(GO) test -bench=. -ldflags='-s -w' ./...", true},
		{"toolexec wrapper", "$(GO) test -bench=. -toolexec=wrapper ./...", true},
		{"test. bench spelling with pinned benchtime", "$(GO) test -test.bench=. -test.benchtime=1x ./...", true},
		{"bare go test with pinned benchtime", "go test -bench=. -benchtime=1x ./...", true},
		{"fuzz beside bench", "$(GO) test -bench=. -fuzz=FuzzX ./...", true},
		{"race as separate token", "$(GO) test -bench=.  -race ./...", true},
		{"trace under race", "$(GO) test -trace=t.out -race ./...", true},
		{"blockprofile under cover", "$(GO) test -blockprofile=b.out -cover ./...", true},
		{"mutexprofile under race", "$(GO) test -mutexprofile=m.out -race ./...", true},
		{"duration benchtime calibrates", "$(GO) test -bench=. -benchtime=1s ./...", false},
		{"race explicitly off", "$(GO) test -bench=. -race=false ./...", false},
		{"cover explicitly off", "$(GO) test -bench=. -cover=false ./...", false},
		{"race off, cover on", "$(GO) test -bench=. -race=false -cover ./...", true},
		{"TESTFLAGS expansion carries default race", "$(GO) test $(TESTFLAGS) -bench=. ./...", true},
		{"GOFLAGS prefix carries race", "GOFLAGS=-race $(GO) test -bench=. ./...", true},
		{"GOFLAGS prefix carries cpu", "GOFLAGS=-cpu=1 $(GO) test -bench=. ./...", true},
		{"GOFLAGS prefix carries fuzz", "GOFLAGS=-fuzz=FuzzX $(GO) test -bench=. ./...", true},
		{"GOFLAGS prefix without instrumentation", "GOFLAGS=-mod=readonly $(GO) test -bench=. ./...", false},
		// A quoted GOFLAGS value is still the shell's value: splitting
		// on the quote read GOFLAGS="-race" as an empty value and timed
		// the detector build as shipped, and a pinned -benchtime
		// inside GOFLAGS fixes the iteration count the same way it
		// does beside the command.
		{"GOFLAGS quoted race beside bench", `GOFLAGS="-race" $(GO) test -bench=. ./...`, true},
		{"GOFLAGS single-quoted race beside bench", `GOFLAGS='-race' $(GO) test -bench=. ./...`, true},
		{"GOFLAGS quoted benchtime pin beside bench", `GOFLAGS="-benchtime=1x" $(GO) test -bench=. ./...`, true},
		{"GOFLAGS benchtime pin beside bench", "GOFLAGS=-benchtime=1x $(GO) test -bench=. ./...", true},
		{"GOFLAGS quoted benchtime space pin beside bench", `GOFLAGS="-benchtime 1x" $(GO) test -bench=. ./...`, true},
		{"GOFLAGS quoted mod beside bench", `GOFLAGS="-mod=readonly" $(GO) test -bench=. ./...`, false},
		{"gofips140 beside bench", "GOFIPS140=inprocess $(GO) test -bench=. ./...", true},
		{"gofips140 off beside bench", "GOFIPS140=off $(GO) test -bench=. ./...", false},
		// GODEBUG/GOMAXPROCS are read by the test binary's runtime, so a
		// prefix beside the bench retimes the shipped workload under
		// settings the shipped binary never carries, with no flag for
		// the name scan to refuse: an allocation trace charged to
		// every allocation, a pool pinned beside a -N suffix read at
		// the default pool.
		{"godebug alloc trace beside bench", "GODEBUG=allocfreetrace=1 $(GO) test -bench=. ./...", true},
		{"godebug quoted beside bench", `GODEBUG="http2client=0" $(GO) test -bench=. ./...`, true},
		{"godebug empty beside bench", "GODEBUG= $(GO) test -bench=. ./...", false},
		{"gomaxprocs one beside bench", "GOMAXPROCS=1 $(GO) test -bench=. ./...", true},
		{"gomaxprocs quoted beside bench", `GOMAXPROCS="2" $(GO) test -bench=. ./...`, true},
		{"gomaxprocs empty beside bench", "GOMAXPROCS= $(GO) test -bench=. ./...", false},
		// GOGC/GOMEMLIMIT are read by the test binary at startup the
		// same way: GOGC=off never collects, so a figure taken under
		// it omits collection the shipped binary pays for, and a
		// tight GOMEMLIMIT charges collection it never takes.
		{"gogc off beside bench", "GOGC=off $(GO) test -bench=. ./...", true},
		{"gogc quoted beside bench", `GOGC="1000" $(GO) test -bench=. ./...`, true},
		{"gogc empty beside bench", "GOGC= $(GO) test -bench=. ./...", false},
		{"gomemlimit beside bench", "GOMEMLIMIT=100MiB $(GO) test -bench=. ./...", true},
		{"gomemlimit empty beside bench", "GOMEMLIMIT= $(GO) test -bench=. ./...", false},
		{"gotraceback beside bench", "GOTRACEBACK=all $(GO) test -bench=. ./...", true},
		{"gotraceback empty beside bench", "GOTRACEBACK= $(GO) test -bench=. ./...", false},
		{"gorace beside bench", "GORACE=history_size=1 $(GO) test -bench=. ./...", true},
		{"gorace empty beside bench", "GORACE= $(GO) test -bench=. ./...", false},
		// -tags, -exec, and -short change the program, its runner, or
		// its workload without instrumenting it, so the name scan
		// passed them as shipped-mode figures; the environment
		// prefixes change the build without naming a flag at all.
		{"non-shipped tags beside bench", "$(GO) test -bench=. -tags=notoktop ./...", true},
		{"exec wrapper beside bench", "$(GO) test -bench=. -exec=taskset ./...", true},
		{"short mode beside bench", "$(GO) test -bench=. -short ./...", true},
		{"GOFLAGS prefix carries tags", "GOFLAGS=-tags=notoktop $(GO) test -bench=. ./...", true},
		{"cgo on beside bench", "CGO_ENABLED=1 $(GO) test -bench=. ./...", true},
		{"cgo empty beside bench", "CGO_ENABLED= $(GO) test -bench=. ./...", true},
		{"cgo backquoted beside bench", "CGO_ENABLED=`0` $(GO) test -bench=. ./...", true},
		{"goexperiment beside bench", "GOEXPERIMENT=simd $(GO) test -bench=. ./...", true},
		{"cgo off beside bench", "CGO_ENABLED=0 $(GO) test -bench=. ./...", false},
		// A GOAMD64/GOARM64 prefix is the one spelling the exported
		// level pins cannot close: a shell assignment beside the
		// command wins over the exported value, so v3 times vector
		// code the shipped v1 binary never runs while the pin and
		// probe still read v1. The shipped levels and the level's
		// own expansion stay accepted; anything else refuses,
		// including a $-value the shell (not make) would expand:
		// $v3, ${LVL}, $(LEVEL), and $$(...) each reached the go
		// command at a level this line never named while the
		// $-prefix read as a make expansion and passed clean.
		{"amd64 v3 beside bench", "GOAMD64=v3 $(GO) test -bench=. ./...", true},
		{"arm64 v9 beside bench", "GOARM64=v9.0 $(GO) test -bench=. ./...", true},
		{"amd64 native beside bench", "GOAMD64=native $(GO) test -bench=. ./...", true},
		{"amd64 shipped beside bench", "GOAMD64=v1 $(GO) test -bench=. ./...", false},
		{"arm64 shipped beside bench", "GOARM64=v8.0 $(GO) test -bench=. ./...", false},
		{"amd64 expansion beside bench", "GOAMD64=$(GOAMD64) $(GO) test -bench=. ./...", false},
		{"arm64 expansion beside bench", "GOARM64=$(GOARM64) $(GO) test -bench=. ./...", false},
		{"amd64 braced expansion beside bench", "GOAMD64=${GOAMD64} $(GO) test -bench=. ./...", false},
		{"amd64 shell variable beside bench", "GOAMD64=$v3 $(GO) test -bench=. ./...", true},
		{"amd64 shell braced variable beside bench", "GOAMD64=${LVL} $(GO) test -bench=. ./...", true},
		{"amd64 other-variable expansion beside bench", "GOAMD64=$(LEVEL) $(GO) test -bench=. ./...", true},
		{"amd64 escaped expansion beside bench", "GOAMD64=$$(echo v3) $(GO) test -bench=. ./...", true},
		{"arm64 shell variable beside bench", "GOARM64=$v9 $(GO) test -bench=. ./...", true},
		{"amd64 v3 quoted beside bench", `GOAMD64="v3" $(GO) test -bench=. ./...`, true},
		{"amd64 v3 single-quoted beside bench", "GOAMD64='v3' $(GO) test -bench=. ./...", true},
		{"amd64 v3 backquoted beside bench", "GOAMD64=`v3` $(GO) test -bench=. ./...", true},
		{"arm64 v9 quoted beside bench", `GOARM64="v9.0" $(GO) test -bench=. ./...`, true},
		{"amd64 shipped quoted beside bench", `GOAMD64="v1" $(GO) test -bench=. ./...`, false},
		{"goexperiment quoted beside bench", `GOEXPERIMENT="simd" $(GO) test -bench=. ./...`, true},
		{"cgo quoted on beside bench", `CGO_ENABLED="1" $(GO) test -bench=. ./...`, true},
		{"goexperiment empty quoted beside bench", `GOEXPERIMENT="" $(GO) test -bench=. ./...`, false},
		{"amd64 second assignment wins beside bench", `GOAMD64=v1 GOAMD64="v3" $(GO) test -bench=. ./...`, true},
		// GOARM64 carries comma-suffixed extensions (v8.0,lse and
		// v8.0,crypto are valid, non-shipped levels: lse atomics and
		// crypto instructions the shipped v8.0 binary cannot assume),
		// so the comma is part of the value here, never a terminator:
		// a scan ending the value at the comma reads v8.0 and times
		// the wider level as shipped.
		{"arm64 lse extension beside bench", "GOARM64=v8.0,lse $(GO) test -bench=. ./...", true},
		{"arm64 crypto extension beside bench", "GOARM64=v8.0,crypto $(GO) test -bench=. ./...", true},
		{"arm64 lse and crypto beside bench", "GOARM64=v8.0,lse,crypto $(GO) test -bench=. ./...", true},
		{"arm64 crypto quoted beside bench", `GOARM64="v8.0,crypto" $(GO) test -bench=. ./...`, true},
		// -cpu is the one figure-changing spelling both scans above
		// left clean: a bench line pinning -cpu=1 times a parallelism
		// the shipped reader, with benchstat's -N suffix taken at the
		// default pool, never reads, so the verdict beside a default
		// run compares different workloads.
		{"cpu beside bench", "$(GO) test -bench=. -cpu=1 ./...", true},
		// Code-generation flags beside bench: -asmflags (assembler
		// arguments), -pgo (including =off, an argument not a switch:
		// the shipped build runs PGO auto), -overlay (source files
		// replaced at build time), -buildmode (pie/c-shared against
		// the shipped default), and -compiler other than =gc (the
		// other Go compiler) each move the timed build off
		// the shipped binary while reading as its speed. They were
		// absent from this guard's list and from its planted table,
		// so its own census passed a bench line carrying any of them;
		// speedmode_test.go's instrumentedSpeedFlags already refused
		// them, and this list now names them too rather than leaving
		// the refusal to one scan.
		{"asmflags beside bench", "$(GO) test -bench=. -asmflags=all=-lang=go1.27 ./...", true},
		{"pgo beside bench", "$(GO) test -bench=. -pgo=default.pgo ./...", true},
		{"pgo off beside bench", "$(GO) test -bench=. -pgo=off ./...", true},
		{"overlay beside bench", "$(GO) test -bench=. -overlay=overlay.json ./...", true},
		{"buildmode beside bench", "$(GO) test -bench=. -buildmode=pie ./...", true},
		{"GOFLAGS carries pgo beside bench", "GOFLAGS=-pgo=off $(GO) test -bench=. ./...", true},
		{"GOFLAGS carries asmflags beside bench", "GOFLAGS=-asmflags=all=-lang=go1.27 $(GO) test -bench=. ./...", true},
		{"gccgo compiler beside bench", "$(GO) test -bench=. -compiler=gccgo ./...", true},
		{"shipped gc compiler beside bench", "$(GO) test -bench=. -compiler=gc ./...", false},
		{"GOFLAGS carries gccgo beside bench", "GOFLAGS=-compiler=gccgo $(GO) test -bench=. ./...", true},
	} {
		flags := speedFlags(tc.command)
		got := (hasEnabledSpeedFlag(flags, "race") || hasEnabledSpeedFlag(flags, "cover") || hasEnabledSpeedFlag(flags, "coverprofile") ||
			hasEnabledSpeedFlag(flags, "gcflags") || hasEnabledSpeedFlag(flags, "ldflags") || hasEnabledSpeedFlag(flags, "toolexec") || hasEnabledSpeedFlag(flags, "asan") || hasEnabledSpeedFlag(flags, "msan") || hasEnabledSpeedFlag(flags, "fuzz") ||
			hasEnabledSpeedFlag(flags, "asmflags") || hasEnabledSpeedFlag(flags, "pgo") ||
			hasEnabledSpeedFlag(flags, "overlay") || hasEnabledSpeedFlag(flags, "buildmode") ||
			hasNonShippedCompilerFlag(flags) ||
			hasEnabledSpeedFlag(flags, "cpuprofile") || hasEnabledSpeedFlag(flags, "memprofile") ||
			hasEnabledSpeedFlag(flags, "trace") || hasEnabledSpeedFlag(flags, "blockprofile") ||
			hasEnabledSpeedFlag(flags, "mutexprofile") || hasEnabledSpeedFlag(flags, "tags") ||
			hasEnabledSpeedFlag(flags, "exec") || hasEnabledSpeedFlag(flags, "short") ||
			hasEnabledSpeedFlag(flags, "cpu") ||
			benchtimePinned(tc.command) ||
			strings.Contains(tc.command, "$(TESTFLAGS)") || strings.Contains(tc.command, "${TESTFLAGS}") ||
			benchLineGOFLAGSInstrumented(tc.command) || benchLineBuildEnv(tc.command)) &&
			(hasSpeedFigure(flags) || benchtimePinned(tc.command))
		if got != tc.want {
			t.Errorf("%s: bench guard refused %v, want %v:\n%s", tc.name, got, tc.want, tc.command)
		}
	}
}

func TestMakefileTestRecipesNameTheirDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	dryRun := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, "make", append([]string{"--no-print-directory", "--dry-run"}, args...)...)
		cmd.Dir = moduleRoot(t)
		cmd.Env = cleanMakeEnv()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make --dry-run %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	for _, args := range [][]string{
		{"test"},
		{"test-pkg", "PKG=./internal/humanize"},
		{"test-fast", "PKG=./internal/humanize"},
		{"cover"},
		{"test", "TESTFLAGS=-v"},
	} {
		if out := dryRun(args...); !strings.Contains(out, "-timeout=60m") {
			t.Errorf("make %v runs go test without -timeout=60m, so it falls back to the 10m default:\n%s", args, out)
		}
	}
	if out := dryRun("test", "TEST_TIMEOUT=45m"); !strings.Contains(out, "-timeout=45m") {
		t.Errorf("make test ignored TEST_TIMEOUT=45m:\n%s", out)
	}
}

func TestWebChecksUsePinnedBiome(t *testing.T) {
	text := makefileText(t)
	if makefilePin(text, "BIOME_VERSION") == "" || !strings.Contains(text, "npx --yes --ignore-scripts @biomejs/biome@$(BIOME_VERSION)") {
		t.Fatal("pin Biome for local and CI web checks")
	}
	for target, command := range map[string]string{"check-web": "$(BIOME) check --error-on-warnings", "fmt-web": "$(BIOME) format --write"} {
		if !strings.Contains(makefileRecipe(text, target), command) {
			t.Errorf("%s must run %s", target, command)
		}
	}
	if !strings.Contains(workflowText(t, "ci.yml"), "make site-check check-web") {
		t.Fatal("CI must run the web checks")
	}
	// The recommended preset is named, not left to Biome's implicit default:
	// dropping it would silently re-decide which rules merely warn.
	config := readRepoFile(t, filepath.Join(moduleRoot(t), "biome.jsonc"))
	if !strings.Contains(config, `"preset": "recommended"`) {
		t.Fatal("biome.jsonc must name the recommended preset explicitly")
	}
}
