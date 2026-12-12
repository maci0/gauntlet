// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package sbom

import (
	"errors"
	"strings"
	"testing"
)

// The existing Merge conflict checks (sbom_test.go, merge_conflict_test.go)
// assert only err != nil. That passes even if a branch returns the wrong
// error (e.g. a version conflict reported for differing hashes), a
// different module than the conflicting one, or an empty message -- and it
// would not catch Merge returning a partial result alongside the error.
// Pin the named module, the conflicting dimension, both values, and a nil
// result for each dimension.
func TestMergeConflictNamesTheDivergingField(t *testing.T) {
	for _, tc := range []struct {
		name    string
		a, b    Module
		want    []string
		notWant string
	}{
		{
			name:    "version",
			a:       Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:same"},
			b:       Module{Path: "golang.org/x/text", Version: "v0.43.0", Sum: "h1:same"},
			want:    []string{"golang.org/x/text", "v0.42.0", "v0.43.0", "one release is one dependency graph"},
			notWant: "go.sum hashes",
		},
		{
			name:    "hash",
			a:       Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:aaa", License: "MIT"},
			b:       Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:bbb", License: "MIT"},
			want:    []string{"golang.org/x/text", "h1:aaa", "h1:bbb", "go.sum hashes", "one release is one dependency graph"},
			notWant: "licenses",
		},
		{
			name:    "license",
			a:       Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:same", License: "MIT"},
			b:       Module{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:same", License: "BSD-3-Clause"},
			want:    []string{"golang.org/x/text", "MIT", "BSD-3-Clause", "licenses", "one release is one dependency graph"},
			notWant: "go.sum hashes",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Merge([][]Module{{tc.a}, {tc.b}})
			if err == nil {
				t.Fatalf("merging conflicting %s succeeded: %v", tc.name, got)
			}
			if got != nil {
				t.Errorf("merging conflicting %s returned %v alongside the error, want nil (no partial inventory)", tc.name, got)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("conflicting %s error %q does not mention %q", tc.name, err, want)
				}
			}
			if tc.notWant != "" && strings.Contains(err.Error(), tc.notWant) {
				t.Errorf("conflicting %s error %q mentions %q; the wrong dimension was reported", tc.name, err, tc.notWant)
			}
		})
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write(p []byte) (int, error) { return 0, w.err }

// Write must surface a destination failure as a named error, not swallow it
// and leave the caller believing a complete SBOM was written. The success
// path is pinned in TestDocumentIsCycloneDX; this pins the failure path.
func TestDocumentWriteReportsDestinationFailure(t *testing.T) {
	sentinel := errors.New("disk full")
	doc := New("gauntlet", "github.com/maci0/gauntlet", "1.2.3", []Module{
		{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:x="},
	})
	err := doc.Write(failingWriter{err: sentinel})
	if !errors.Is(err, sentinel) {
		t.Fatalf("Write to a failing writer = %v, want it wrapped around %v", err, sentinel)
	}
	if !strings.Contains(err.Error(), "write the SBOM") {
		t.Errorf("Write error %q does not name the write step", err)
	}
}

// A serial that ignores a field lets two different releases collide on one
// identifier: a scanner deduplicating by serialNumber would treat a
// relicensed or rehashed module set as the same document. TestDocumentIs-
// Reproducible pins version/module-version sensitivity; this pins the
// remaining fields serialNumber hashes (license, sum property, component
// PURL) and the UUIDv4-shape bits (version nibble 4, variant 8/9/a/b),
// which a format-only prefix check would pass even if set wrong.
func TestSerialNumberChangesWithLicenseHashAndPURL(t *testing.T) {
	base := New("gauntlet", "github.com/maci0/gauntlet", "1.2.3", []Module{
		{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:aaa=", License: "MIT"},
	})
	s := base.SerialNumber
	if !strings.HasPrefix(s, "urn:uuid:") || len(s) != len("urn:uuid:")+36 {
		t.Fatalf("serial %q is not a urn:uuid identifier", s)
	}
	hexPart := strings.TrimPrefix(s, "urn:uuid:")
	parts := strings.Split(hexPart, "-")
	if len(parts) != 5 || len(parts[0]) != 8 || len(parts[1]) != 4 || len(parts[2]) != 4 || len(parts[3]) != 4 || len(parts[4]) != 12 {
		t.Fatalf("serial %q does not have UUID group lengths 8-4-4-4-12", s)
	}
	if parts[2][0] != '4' {
		t.Errorf("serial version nibble = %q, want 4 (name-based UUID): %q", parts[2], s)
	}
	if v := parts[3][0]; v != '8' && v != '9' && v != 'a' && v != 'b' {
		t.Errorf("serial variant nibble = %q, want 8/9/a/b: %q", v, s)
	}
	for _, tc := range []struct {
		name string
		mods []Module
	}{
		{"relicensed", []Module{{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:aaa=", License: "BSD-3-Clause"}}},
		{"rehashed", []Module{{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:bbb=", License: "MIT"}}},
		{"different module", []Module{{Path: "golang.org/x/other", Version: "v0.42.0", Sum: "h1:aaa=", License: "MIT"}}},
		{"unlicensed", []Module{{Path: "golang.org/x/text", Version: "v0.42.0", Sum: "h1:aaa="}}},
	} {
		other := New("gauntlet", "github.com/maci0/gauntlet", "1.2.3", tc.mods)
		if other.SerialNumber == s {
			t.Errorf("a %s module set produced base serial %s; serialNumber does not hash that field", tc.name, s)
		}
	}
}

// ResolveLicenses on an empty/nil input returns it unchanged without
// consulting the toolchain (which would fail here on a bare test binary
// with no third-party modules if the early return regressed), and duplicate
// paths each carry the resolved license (the dedupe-in-lookup branch).
func TestResolveLicensesEmptyAndDuplicates(t *testing.T) {
	if got, err := ResolveLicenses(nil); err != nil || got != nil {
		t.Errorf("ResolveLicenses(nil) = %v, %v; want nil, nil", got, err)
	}
	empty := []Module{}
	if got, err := ResolveLicenses(empty); err != nil || len(got) != 0 {
		t.Errorf("ResolveLicenses(empty) = %v, %v; want empty, nil", got, err)
	}
	// Duplicate paths: the second entry must carry the license resolved for
	// the first (licenses map hit), not be left empty by a fresh lookup.
	mods := linkedModules(t)
	if len(mods) == 0 {
		t.Fatal("the CLI links no third-party module, so nothing is covered")
	}
	dup := []Module{mods[0], mods[0]}
	licensed, err := ResolveLicenses(dup)
	if err != nil {
		t.Fatal(err)
	}
	if len(licensed) != 2 || licensed[0].License == "" || licensed[1].License == "" {
		t.Errorf("duplicate paths licensed as %+v; want both entries carrying the resolved license", licensed)
	}
	if licensed[0].License != licensed[1].License {
		t.Errorf("duplicate paths licensed differently: %q vs %q for %s", licensed[0].License, licensed[1].License, mods[0].Path)
	}
	// The caller's slice must not be mutated: ResolveLicenses clones.
	if dup[0].License != "" || dup[1].License != "" {
		t.Errorf("ResolveLicenses mutated its input: %+v", dup)
	}
}
