// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package sbom

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/runx"
)

// The inventory records the license a module ships under, so the grant a
// consumer reads has to be the one its LICENSE file actually grants. A
// license named by proximity rather than by its terms is a false claim in a
// document whose whole purpose is traceability.
func TestSPDXIDNamesTheGrant(t *testing.T) {
	const mit = "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy,\n" +
		"to deal in the Software without restriction.\n"
	const bsd3 = "Redistribution and use in source and binary forms, with or without modification,\n" +
		"are permitted provided that the following conditions are met:\n\n" +
		"3. Neither the name of the copyright holder nor the names of its contributors\n"
	const bsd2 = "Redistribution and use in source and binary forms, with or without modification,\n" +
		"are permitted provided that the following conditions are met:\n\n" +
		"1. Redistributions of source code must retain the above copyright notice.\n"
	const isc = "Permission to use, copy, modify, and/or distribute this software for any purpose\n" +
		"with or without fee is hereby granted, provided that the above copyright notice and\n" +
		"this permission notice appear in all copies.\n"
	const zeroBSD = "Permission to use, copy, modify, and/or distribute this software for any purpose\n" +
		"with or without fee is hereby granted.\n"
	for _, tc := range []struct{ name, body, want string }{
		{"mit", mit, "MIT"},
		{"mit reworded", "MIT License\n\nPermission is hereby granted, free of charge, to any person obtaining a copy of\nthis software, to deal in the Software without restriction.\n", "MIT"},
		{"bsd3", bsd3, "BSD-3-Clause"},
		{"bsd2", bsd2, "BSD-2-Clause"},
		{"isc", isc, "ISC"},
		{"0bsd", zeroBSD, "0BSD"},
		{"unknown", "This software is provided as-is, and the author makes no promises about it.\n", ""},
		{"empty", "", ""},
		{"three grants in one file", bsd3 + "\nFiles: http/*\n\nApache License\nVersion 2.0, January 2004\n\nFiles: hash/*\n\n" + mit, "Apache-2.0 AND BSD-3-Clause AND MIT"},
		{"isc beside bsd2", isc + bsd2, "BSD-2-Clause AND ISC"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := spdxID(tc.body); got != tc.want {
				t.Errorf("spdxID = %q, want %q", got, tc.want)
			}
		})
	}
}

// A module whose grant is not resolved carries no license field: the
// document says what is known, and the missing field is the honest record of
// what is not.
func TestDocumentOmitsAnUnresolvedLicense(t *testing.T) {
	doc := New("gauntlet", "github.com/maci0/gauntlet", "1.2.3", []Module{
		{Path: "github.com/rivo/uniseg", Version: "v0.4.7", License: "MIT"},
		{Path: "github.com/only-owner/thing", Version: "v1.0.0"},
		{Path: "github.com/klauspost/compress", Version: "v1.20.5", License: "BSD-3-Clause AND MIT"},
	})
	// New sorts by PURL, so look components up by name rather than index.
	byName := make(map[string]Component)
	for _, c := range doc.Components {
		byName[c.Name] = c
	}
	if c := byName["uniseg"]; len(c.Licenses) != 1 || c.Licenses[0].License.ID != "MIT" {
		t.Errorf("a resolved license is %+v, want one MIT entry", c.Licenses)
	}
	if c := byName["thing"]; c.Licenses != nil {
		t.Errorf("an unresolved license is %+v; the component must claim none", c.Licenses)
	}
	// CycloneDX takes one identifier per entry.
	want := []LicenseChoice{{License: License{ID: "BSD-3-Clause"}}, {License: License{ID: "MIT"}}}
	if c := byName["compress"]; !slices.Equal(c.Licenses, want) {
		t.Errorf("a module with two grants lists %+v, want %+v", c.Licenses, want)
	}
}

// The licenses are read from the module cache of the tree the binaries were
// built from, so every module that links into a build has to resolve to a
// license this package names. A new dependency whose grant is missing or
// unrecognized fails here rather than shipping an inventory that says
// nothing about its terms. The module set is the one the CLI links under the
// tags this run is built with, which is what a release built the same way
// inventories.
func TestResolveLicensesCoversEveryLinkedModule(t *testing.T) {
	mods := linkedModules(t)
	if len(mods) == 0 {
		t.Fatal("the CLI links no third-party module, so nothing is covered")
	}
	licensed, err := ResolveLicenses(mods)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range licensed {
		if m.License == "" {
			t.Errorf("%s resolved no license; the shipped inventory would claim none", m.Path)
		}
	}
}

// linkedModules reports the third-party modules the CLI links under the build
// tags this test runs with, the way the dependency tests in cmd/gauntlet read
// the same graph. A test binary of this package links nothing third-party, so
// the CLI is what has to be asked.
func linkedModules(t *testing.T) []Module {
	t.Helper()
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), goListTimeout)
	defer cancel()
	// The same resolution moduleDirs uses, so a run under an empty PATH
	// exercises the fallback instead of skipping on a bare-name lookup.
	goBin := runx.LookPath("go")
	if goBin == "" {
		t.Skip("the go toolchain is not on PATH")
	}
	cmd := exec.CommandContext(ctx, goBin, "list", "-deps",
		"-f", "{{with .Module}}{{if .Version}}{{.Path}}{{end}}{{end}}", "./cmd/gauntlet")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps ./cmd/gauntlet: %v", err)
	}
	var mods []Module
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		if path := strings.TrimSpace(line); path != "" {
			mods = append(mods, Module{Path: path})
		}
	}
	return mods
}

// The first grant file found is the one the module ships as its license; a
// second file beside it (a bundled notice, a font license) is not read.
func TestResolveLicensesReadsTheGrantFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/README.md", []byte("nothing here"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/COPYING", []byte("MIT License\n\nPermission is hereby granted, free of charge,\nto deal in the Software without restriction.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if body := readLicenseFile(dir); spdxID(body) != "MIT" {
		t.Errorf("readLicenseFile = %q; want the MIT text in COPYING", body)
	}
	if body := readLicenseFile(t.TempDir()); body != "" {
		t.Errorf("a module with no grant file reported %q", body)
	}
}

// A grant past the read cap still classifies: the identifiers live in the first
// few hundred bytes, so the cap bounds memory without bounding the answer. The
// test pins both halves, because a cap that silently returned nothing would
// look exactly like a module that ships no license at all.
func TestResolveLicensesReadsAnOversizedGrantUpToTheCap(t *testing.T) {
	dir := t.TempDir()
	big := strings.Repeat("padding to push this past the cap\n", licenseFileMax/32)
	if err := os.WriteFile(dir+"/LICENSE", []byte(big+"MIT License\n\nPermission is hereby granted, free of charge,\nto deal in the Software without restriction.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(dir + "/LICENSE"); err != nil || fi.Size() <= licenseFileMax {
		t.Fatalf("fixture is %v bytes, want more than the %d-byte cap", fi.Size(), licenseFileMax)
	}
	body := readLicenseFile(dir)
	if len(body) != licenseFileMax {
		t.Errorf("read %d bytes, want the read capped at %d", len(body), licenseFileMax)
	}
	if id := spdxID(body); id != "" {
		t.Errorf("spdxID = %q, want no identifier: the text is past the cap", id)
	}

	// The same cap with the grant at the head of the file, which is the shape
	// every real license has.
	head := t.TempDir()
	if err := os.WriteFile(head+"/LICENSE", []byte("MIT License\n\nPermission is hereby granted, free of charge,\nto deal in the Software without restriction.\n"+big), 0o644); err != nil {
		t.Fatal(err)
	}
	if body := readLicenseFile(head); spdxID(body) != "MIT" {
		t.Errorf("readLicenseFile/spdxID on a padded grant = %q; want MIT", body[:min(len(body), 80)])
	}
}

// The listing reads the cache the release build just filled, so an ambient
// GOPROXY, GOPRIVATE, or workspace left on the build machine must not fetch,
// skip verification, or repoint the lookup at another graph. The child
// environment is pinned in moduleDirs; this holds that an ambient hostile
// set still resolves the same directories from the cache.
func TestModuleDirsIgnoresAmbientModuleSettings(t *testing.T) {
	root, err := moduleRoot()
	if err != nil {
		t.Fatal(err)
	}
	if runx.LookPath("go") == "" {
		t.Skip("the go toolchain is not on PATH")
	}
	want, err := moduleDirs(root, []string{"github.com/rivo/uniseg"})
	if err != nil {
		t.Fatal(err)
	}
	if want["github.com/rivo/uniseg"] == "" {
		t.Fatalf("moduleDirs returned %v, want a directory for the module", want)
	}
	t.Setenv("GOPROXY", "https://example.invalid")
	t.Setenv("GOPRIVATE", "*")
	t.Setenv("GONOSUMDB", "*")
	t.Setenv("GOINSECURE", "*")
	t.Setenv("GOVCS", "*:all")
	t.Setenv("GO111MODULE", "off")
	t.Setenv("GOROOT", "/nonexistent")
	t.Setenv("GOEXPERIMENT", "nocoverageredesign")
	t.Setenv("GOFIPS140", "only")
	got, err := moduleDirs(root, []string{"github.com/rivo/uniseg"})
	if err != nil {
		t.Fatal(err)
	}
	if got["github.com/rivo/uniseg"] != want["github.com/rivo/uniseg"] {
		t.Errorf("moduleDirs under an ambient GOPROXY/GOPRIVATE = %v, want the cached %v", got, want)
	}
}

// A release built by a program launchd or systemd started is handed no PATH,
// and the ambient one is what exec.Command resolves a bare command name
// against. Resolving the toolchain the way every other subprocess in this
// tree does, through runx.LookPath over the absolute-only list AbsPATH falls
// back to, is what keeps the inventory working there: the child already
// receives that PATH, so a bare name is failed by the parent and reported as
// a missing toolchain rather than found.
func TestModuleDirsFindsTheToolchainWithAnEmptyAmbientPath(t *testing.T) {
	// The fallback may find a host compiler older than the one running this
	// suite. A minimal module isolates executable discovery from our Go floor.
	root := t.TempDir()
	const module = "example.com/empty-path"
	if err := os.WriteFile(root+"/go.mod", []byte("module "+module+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The premise, or the test proves nothing: runx has to be able to answer
	// from its own fallback before this says anything about the old path.
	t.Setenv("PATH", "")
	if runx.LookPath("go") == "" {
		t.Skip("the toolchain is not on the absolute PATH either, so there is nothing to find")
	}
	dirs, err := moduleDirs(root, []string{module})
	if err != nil {
		t.Fatalf("moduleDirs with an empty ambient PATH: %v", err)
	}
	if dirs[module] == "" {
		t.Errorf("moduleDirs returned %v, want a directory for the module", dirs)
	}
}

// LicenseFileNames is the list both the release inventory and the pull
// request license gate read. They must agree: a name only one side knew
// would pass the gate and then stop the tag. The returned slice is a clone,
// so a caller scribbling on it must not rewrite the table the next reader
// uses to find a grant — a dropped name there makes a module ship no grant
// the inventory can record, and the release then fails on a license the
// module does carry under that name.
func TestLicenseFileNamesIsTheSharedClone(t *testing.T) {
	got := LicenseFileNames()
	want := []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "LICENCE", "COPYING"}
	if !slices.Equal(got, want) {
		t.Fatalf("LicenseFileNames() = %v, want %v", got, want)
	}
	got[0] = "EVIL"
	if again := LicenseFileNames(); !slices.Equal(again, want) {
		t.Fatalf("mutating a LicenseFileNames result rewrote the table: %v", again)
	}
	// The inventory reader must agree with the exported list, or the gate
	// sentence above is false in the code that matters.
	if !slices.Equal(licenseFileNames, want) {
		t.Fatalf("licenseFileNames = %v, want %v (LicenseFileNames drifted from the reader)", licenseFileNames, want)
	}
}
