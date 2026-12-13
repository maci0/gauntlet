// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/sbom"
)

// buildTimeout bounds the one build this test needs.
const buildTimeout = 5 * time.Minute

// inventoryBinary builds a binary to inventory. A test binary cannot stand
// in for one: this package links nothing third-party, so its own build info
// lists zero modules and every assertion over the component set passes
// vacuously. The CLI is what a release actually ships.
//
// The build spells the shipped flavor here rather than calling the
// Makefile's build target: this test runs inside `make test`, whose recipe
// already holds the tree the nested make would rebuild, and a nested
// `make build` writes ./gauntlet into the reviewed tree. What must match
// the release is the tag set and the environment (CGO off, -trimpath, the
// pinned microarchitecture levels), so the build below is
// `make build`'s recipe with this package's tags made explicit: the
// Makefile default is sqlite, an explicit -tags here would silently test
// the no-database build under every tag leg of CI (`make test TAGS=` and
// `TAGS=notoktop` clear it for this binary, which is itself built without
// tests). GoLinks aside, a build with no tags inventories a program no
// release contains, so the component set it proves is the wrong set.
func inventoryBinary(t *testing.T, pkg, name string) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool is required to build the binary under inventory")
	}
	bin := filepath.Join(t.TempDir(), name)
	ctx, cancel := context.WithTimeout(t.Context(), buildTimeout)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build",
		"-tags", "sqlite",
		"-trimpath", "-buildvcs=false",
		"-ldflags", "-s -w -X main.version=dev",
		"-o", bin, pkg)
	build.Dir = filepath.Join("..", "..")
	// The Makefile pins these so an ambient `go env -w` cannot compile a
	// different program under the same name; the nested build inherits the
	// test binary's environment, which carries none of that pinning.
	build.Env = append(os.Environ(),
		"CGO_ENABLED=0",
		"GOFLAGS=-mod=readonly",
		"GOWORK=off",
		"GOTOOLCHAIN=local",
		"GOENV=off",
		"GOPROXY=https://proxy.golang.org",
		"GOSUMDB=sum.golang.org",
		"GOPRIVATE=",
		"GONOPROXY=",
		"GONOSUMDB=",
		"GOINSECURE=",
		"GOVCS=*:off",
		"GOAMD64=v1",
		"GOARM64=v8.0",
		"GOEXPERIMENT=",
		"GOFIPS140=off",
	)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, out)
	}
	return bin
}

// The release passes the built binaries and the tagged version, and gets a
// document a scanner can read. The CLI stands in for a release binary: it is
// the program every release ships, and it is the one that links modules.
func TestRunWritesCycloneDXDocument(t *testing.T) {
	self := inventoryBinary(t, "./cmd/gauntlet", "gauntlet")
	out := filepath.Join(t.TempDir(), "sbom.json")
	if err := run([]string{"-o", out, "-version", "9.9.9", self}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		BOMFormat string `json:"bomFormat"`
		Metadata  struct {
			Component struct {
				Name    string `json:"name"`
				Version string `json:"version"`
			} `json:"component"`
		} `json:"metadata"`
		Components []struct {
			PURL       string `json:"purl"`
			Properties []struct {
				Name  string `json:"name"`
				Value string `json:"value"`
			} `json:"properties"`
			Licenses []struct {
				License struct {
					ID string `json:"id"`
				} `json:"license"`
			} `json:"licenses"`
		} `json:"components"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("the document is not valid JSON: %v\n%s", err, body)
	}
	if doc.BOMFormat != "CycloneDX" {
		t.Errorf("bomFormat is %q, want CycloneDX", doc.BOMFormat)
	}
	if doc.Metadata.Component.Name != "gauntlet" || doc.Metadata.Component.Version != "9.9.9" {
		t.Errorf("subject is %+v, want gauntlet 9.9.9", doc.Metadata.Component)
	}
	// An empty component set satisfies the loop below without running it
	// once, and a release that ships dist/sbom.json naming no dependency
	// would still be green. This tool exists to list them.
	if len(doc.Components) == 0 {
		t.Fatal("the document lists no components: a release would ship an sbom.json naming nothing")
	}
	for _, c := range doc.Components {
		if !strings.HasPrefix(c.PURL, "pkg:golang/") {
			t.Errorf("component purl %q is not a Go package URL", c.PURL)
		}
		if len(c.Licenses) == 0 {
			t.Errorf("component %q ships no resolved license; an inventory silent about a module's terms is what this tool exists to prevent", c.PURL)
		}
		// The go.sum hash is what lets a scanner check this component
		// against the graph it would resolve itself, and checkInventory
		// refuses the document before it is written without one, so a
		// released sbom.json never names a module no one can account for.
		hashed := false
		for _, p := range c.Properties {
			if p.Name == "go:go.sum" && strings.HasPrefix(p.Value, "h1:") {
				hashed = true
			}
		}
		if !hashed {
			t.Errorf("component %q ships no go.sum hash; the inventory cannot be verified against anything", c.PURL)
		}
	}
}

func TestRunRejectsIncompleteInvocation(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"-version", "1.0.0", self},
		{"-o", filepath.Join(t.TempDir(), "sbom.json"), self},
		{"-o", filepath.Join(t.TempDir(), "sbom.json"), "-version", "1.0.0"},
		{"-o", filepath.Join(t.TempDir(), "sbom.json"), "-version", "1.0.0", filepath.Join(t.TempDir(), "absent")},
	} {
		if err := run(args); err == nil {
			t.Errorf("run(%q) succeeded; a missing flag or a missing binary must fail", args)
		}
	}
}

// -h is a request, not a failure: the usage screen is the answer, so it goes
// to stdout and the process exits zero. The flag package sent it to stderr
// behind "flag: help requested" and exited 1, which a make recipe reads as a
// broken release.
func TestHelpIsAnAnswerNotAFailure(t *testing.T) {
	for _, flag := range []string{"-h", "-help"} {
		if err := run([]string{flag}); err != nil {
			t.Errorf("run(%q) returned %v; help must succeed", flag, err)
		}
	}
}

// Help on a broken stdout is a failure, not success.
func TestHelpReportsOutputFailure(t *testing.T) {
	out, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	original := os.Stdout
	os.Stdout = out
	defer func() { os.Stdout = original }()
	if err := run([]string{"-h"}); err == nil {
		t.Fatal("run(-h) on a broken stdout succeeded; help must fail")
	}
}

// Exit 2 and exit 1 have to mean different things to the release recipe that
// runs this: a mistyped invocation is the operator's, a run that could not be
// inventoried is the build's. The usage screen rides along with the former.
func TestUsageErrorsAreDistinguishedFromFailures(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "sbom.json")
	for _, tc := range []struct {
		name  string
		args  []string
		usage bool
	}{
		{"unknown flag", []string{"-nope"}, true},
		{"missing -o", []string{"-version", "1.0.0", self}, true},
		{"missing -version", []string{"-o", out, self}, true},
		{"no binaries", []string{"-o", out, "-version", "1.0.0"}, true},
		{"binary that is not one", []string{"-o", out, "-version", "1.0.0", other}, false},
	} {
		err := run(tc.args)
		var refused usageError
		if got := errors.As(err, &refused); got != tc.usage {
			t.Errorf("%s: errors.As(usageError) = %v, want %v (err: %v)", tc.name, got, tc.usage, err)
			continue
		}
		if !tc.usage {
			continue
		}
		for _, want := range []string{"usage: sbom -o FILE -version VERSION", "example:", "-version string", "-o string"} {
			if !strings.Contains(refused.usage, want) {
				t.Errorf("%s: the usage screen does not carry %q:\n%s", tc.name, want, refused.usage)
			}
		}
		// usageError.Error must carry the underlying message (main
		// prints "sbom: <err>" before the usage screen) and Unwrap
		// must expose it: a swapped Error/Unwrap would print the
		// usage screen as the error line, or hide the cause from
		// errors.Is, while errors.As above still passed.
		if refused.err == nil {
			t.Errorf("%s: usageError carries a nil cause", tc.name)
			continue
		}
		if got := refused.Error(); got != refused.err.Error() {
			t.Errorf("%s: usageError.Error() = %q, want the cause %q", tc.name, got, refused.err.Error())
		}
		if got := refused.Unwrap(); got != refused.err {
			t.Errorf("%s: usageError.Unwrap() = %v, want the cause %v", tc.name, got, refused.err)
		}
		if !errors.Is(err, refused.err) {
			t.Errorf("%s: errors.Is(run error, cause) = false; Unwrap does not expose the cause", tc.name)
		}
	}
}

// A module whose grant could not be read is the one case where the document
// would ship incomplete: every other component is filled from the binary's own
// build info, and this one is a lookup that can come back empty. The run
// stopped, so the release that calls it stops too.
//
// An empty inventory passes both checks below vacuously: no module carries
// a missing grant or hash, because there are no modules. A release built
// from a binary linking nothing would ship an sbom.json naming no
// dependency, and this tool exists to list them.
func TestCheckInventoryRefusesAnEmptyInventory(t *testing.T) {
	if err := checkInventory(nil); err == nil {
		t.Fatal("checkInventory accepted an empty inventory; the release would ship a document naming nothing")
	}
	if err := checkInventory([]sbom.Module{}); err == nil {
		t.Fatal("checkInventory accepted a zero-module inventory; the release would ship a document naming nothing")
	}
}

func TestCheckInventoryRefusesAnUnresolvedGrant(t *testing.T) {
	mods := []sbom.Module{
		{Path: "example.com/resolved", Version: "v1.0.0", Sum: "h1:one=", License: "MIT"},
		{Path: "example.com/silent", Version: "v2.0.0", Sum: "h1:two="},
		{Path: "example.com/also-silent", Version: "v0.1.0", Sum: "h1:three="},
	}
	err := checkInventory(mods)
	if err == nil {
		t.Fatal("checkInventory accepted a module with no resolved license; the release would ship an inventory silent about its terms")
	}
	for _, want := range []string{"example.com/silent v2.0.0", "example.com/also-silent v0.1.0", "2 of 3"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not name %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "example.com/resolved") {
		t.Errorf("error %q names a module whose license was resolved", err)
	}
	if err := checkInventory(mods[:1]); err != nil {
		t.Errorf("checkInventory on a fully resolved inventory returned %v", err)
	}
}

// The grant is half of what an inventory has to say; the go.sum hash is the
// other. A module reached through a local-path or directory replace resolves
// a LICENSE like any other, so the grant check passes on it, and sbom.New
// then writes a component carrying no `go:go.sum` property: an entry a
// scanner has nothing to verify against, in a document a consumer reads as a
// complete account of what shipped.
func TestCheckInventoryRefusesAnUnhashedModule(t *testing.T) {
	mods := []sbom.Module{
		{Path: "example.com/hashed", Version: "v1.0.0", Sum: "h1:one=", License: "MIT"},
		{Path: "example.com/local", Version: "v0.0.0", License: "MIT"},
	}
	err := checkInventory(mods)
	if err == nil {
		t.Fatal("checkInventory accepted a module with no go.sum hash; the release would ship an inventory a scanner cannot verify")
	}
	if !strings.Contains(err.Error(), "example.com/local v0.0.0") {
		t.Errorf("error %q does not name the unhashed module", err)
	}
	if !strings.Contains(err.Error(), "1 of 2") {
		t.Errorf("error %q does not count the unhashed modules", err)
	}
	if strings.Contains(err.Error(), "no license resolved") {
		t.Errorf("error %q reports a license problem; every module here has one", err)
	}
	if strings.Contains(err.Error(), "example.com/hashed") {
		t.Errorf("error %q names a module whose hash was recorded", err)
	}
}

// Both halves fail at once when both are missing, and each is named: a run
// that reported only the first would send a maintainer to fix the grant and
// ship the unaccounted module on the next attempt.
func TestCheckInventoryNamesBothFailures(t *testing.T) {
	mods := []sbom.Module{
		{Path: "example.com/bare", Version: "v0.0.0"},
	}
	err := checkInventory(mods)
	if err == nil {
		t.Fatal("checkInventory accepted a module with neither a license nor a hash")
	}
	for _, want := range []string{"no license resolved", "no go.sum hash recorded", "example.com/bare v0.0.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

// Two programs in one release would produce one inventory naming the
// union of their modules, so the mismatch is refused instead.
func TestRunRejectsMixedBinaries(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"-o", filepath.Join(t.TempDir(), "sbom.json"), "-version", "1.0.0", self, other})
	if err == nil || !strings.Contains(err.Error(), "build info") {
		t.Fatalf("run on a mixed set returned %v, want a build info failure", err)
	}
}

// The output path is operator-chosen, but a planted symlink there must
// not redirect the inventory write outside dist/: the write goes through
// an atomic rename in the destination directory at 0644, so a symlink at
// the destination is replaced, not followed, and a pre-existing file's
// looser mode does not survive.
func TestRunOutputSymlinkIsNotFollowed(t *testing.T) {
	// The test binary links no third-party modules, so inventorying it
	// fails checkInventory before any write; inventory the CLI instead.
	self := inventoryBinary(t, "./cmd/gauntlet", "gauntlet")
	dir := t.TempDir()
	outside := filepath.Join(dir, "outside.txt")
	if err := os.WriteFile(outside, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0o777); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "sbom.json")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-o", link, "-version", "1.0.0", self}); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "keep" {
		t.Fatalf("symlink target overwritten: %q", got)
	}
	fi, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm() != 0o644 {
		t.Fatalf("output at link is mode %v, want regular 0644", fi.Mode())
	}
}
