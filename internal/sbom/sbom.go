// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sbom renders the modules a built binary links as a CycloneDX 1.5
// document. The inventory is read out of the binary's own build info, so it
// describes what shipped rather than what the current tree would resolve to,
// and it is produced with the standard library alone: a supply-chain artifact
// must not add a supply-chain dependency.
package sbom

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

// Module is one third-party module a binary links, as recorded in its build
// info. Sum is the go.sum hash of the module zip, empty when the build
// recorded none. License is the SPDX identifier of the module's grant, several
// joined with licenseSep, empty when no license was resolved for it.
type Module struct {
	Path    string
	Version string
	Sum     string
	License string
}

// Document is a CycloneDX 1.5 software bill of materials. Only the fields
// this inventory can fill truthfully are declared: a release knows the
// modules, their versions, their go.sum hashes, and the license each one
// ships, and claims nothing about the files a module contributed.
type Document struct {
	BOMFormat    string      `json:"bomFormat"`
	SpecVersion  string      `json:"specVersion"`
	SerialNumber string      `json:"serialNumber"`
	Version      int         `json:"version"`
	Metadata     Metadata    `json:"metadata"`
	Components   []Component `json:"components"`
}

// Metadata describes the subject the components belong to: the CLI, at the
// released version.
type Metadata struct {
	Component Component `json:"component"`
}

// Component is one entry of the inventory.
type Component struct {
	Type       string          `json:"type"`
	BOMRef     string          `json:"bom-ref"`
	Name       string          `json:"name"`
	Group      string          `json:"group,omitempty"`
	Version    string          `json:"version"`
	PURL       string          `json:"purl"`
	Licenses   []LicenseChoice `json:"licenses,omitempty"`
	Properties []Property      `json:"properties,omitempty"`
}

// LicenseChoice is the CycloneDX wrapper around one license entry. The
// licenses field is a list because a component may carry more than one grant,
// and a single-element list is how CycloneDX 1.5 spells one.
type LicenseChoice struct {
	License License `json:"license"`
}

// License is the SPDX identifier of a module's grant, which is what a
// scanner resolves a component by. A module whose grant was not resolved
// carries no license field at all rather than a name this package guessed.
type License struct {
	ID string `json:"id"`
}

// Property carries a value CycloneDX has no field for. The go.sum hash is
// one: h1 is a dirhash over the module zip, not one of the hash algorithms
// CycloneDX names, so writing it into hashes would be a claim a scanner
// cannot verify.
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

const (
	// specVersion is the CycloneDX release this document conforms to.
	specVersion = "1.5"

	// sumProperty names the go.sum hash of a module's zip.
	sumProperty = "go:go.sum"

	// subjectLicense is the grant the CLI itself ships under, the same one
	// every file in this repository carries in its SPDX header. The subject
	// component is the one a consumer reads the terms of the artifact they
	// installed from, so it carries them like every component below it.
	subjectLicense = "AGPL-3.0-or-later"
)

// FromBinary reads the modules a built binary links, together with the main
// module's path, from the build info the compiler stamped into it.
func FromBinary(path string) (mainPath string, mods []Module, err error) {
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return "", nil, fmt.Errorf("read build info from %s: %w", path, err)
	}
	if info.GoVersion == "" {
		return "", nil, fmt.Errorf("%s carries no Go build info", path)
	}
	return info.Main.Path, modulesOf(info), nil
}

// modulesOf is FromBinary's policy over a build info value: follow a
// replace to the module the binary actually contains, and skip a nil
// dependency rather than inventorying an empty path. Split out so the
// replace and nil cases are pinned by a unit test: no binary present in this
// suite carries a replaced dependency for FromBinary to read.
func modulesOf(info *buildinfo.BuildInfo) []Module {
	var mods []Module
	for _, dep := range info.Deps {
		if dep == nil {
			continue
		}
		// A replaced module records the replacement under Replace and the
		// original path under Path, so the inventory has to follow it or it
		// names a version no binary contains.
		if dep.Replace != nil {
			dep = dep.Replace
		}
		mods = append(mods, Module{Path: dep.Path, Version: dep.Version, Sum: dep.Sum})
	}
	return mods
}

// Merge unions the per-binary module lists of a release, sorted by module
// path. Two binaries of the same release differ only by platform, so a
// module that links into one but not the other is still part of what the
// release ships. One path recorded at two versions means the binaries were
// not built from one tree, and picking either would put a version in the
// inventory that no binary carries. The same rule holds for the go.sum hash
// and the license: a path recorded with two different hashes (or two
// licenses) was not built from one tree either, and first-wins would ship
// whichever binary happened to be named first as the release's hash.
func Merge(perBinary [][]Module) ([]Module, error) {
	seen := make(map[string]Module)
	for _, mods := range perBinary {
		for _, m := range mods {
			if prev, ok := seen[m.Path]; ok {
				if prev.Version != m.Version {
					return nil, fmt.Errorf("%s is recorded at %s and %s; one release is one dependency graph", m.Path, prev.Version, m.Version)
				}
				if prev.Sum != m.Sum {
					return nil, fmt.Errorf("%s is recorded with go.sum hashes %q and %q; one release is one dependency graph", m.Path, prev.Sum, m.Sum)
				}
				if prev.License != m.License {
					return nil, fmt.Errorf("%s is recorded with licenses %q and %q; one release is one dependency graph", m.Path, prev.License, m.License)
				}
				continue
			}
			seen[m.Path] = m
		}
	}
	out := slices.Collect(maps.Values(seen))
	slices.SortFunc(out, func(a, b Module) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// New builds the document for a release: the CLI at the given version, and
// the given modules. modulePath is the main module the binaries were built
// from, so the subject carries the same package URL the components do, and
// the grant this repository ships under, which cmd/sbom fails a run over for
// the modules and would have nothing to say about for the subject. The
// serial number is derived from the contents, not drawn at random, so two
// runs over the same binaries write the same bytes and a rebuilt release
// produces a comparable inventory. Components are sorted by PURL here, not
// left to the caller: Merge sorts, but a caller handing New a differently
// ordered slice (a future path that skips Merge) would otherwise write a
// different document, with a different serial, for the same module set.
func New(name, modulePath, version string, mods []Module) *Document {
	subjectPURL := purlOf(modulePath, version)
	subject := Component{
		Type:    "application",
		BOMRef:  subjectPURL,
		Name:    name,
		Version: version,
		PURL:    subjectPURL,
		Licenses: []LicenseChoice{
			{License: License{ID: subjectLicense}},
		},
	}
	components := make([]Component, 0, len(mods))
	for _, m := range mods {
		// CycloneDX carries the major version as the component's version, not
		// as part of the name or the group, so the /vN goes before the split.
		path := stripMajorVersion(m.Path)
		group, module, found := strings.CutLast(path, "/")
		if !found {
			group, module = "", path
		}
		purl := purlOf(m.Path, m.Version)
		c := Component{
			Type:    "library",
			BOMRef:  purl,
			Name:    module,
			Group:   group,
			Version: m.Version,
			PURL:    purl,
		}
		if m.Sum != "" {
			c.Properties = []Property{{Name: sumProperty, Value: m.Sum}}
		}
		if m.License != "" {
			for id := range strings.SplitSeq(m.License, licenseSep) {
				c.Licenses = append(c.Licenses, LicenseChoice{License: License{ID: id}})
			}
		}
		components = append(components, c)
	}
	slices.SortFunc(components, func(a, b Component) int { return strings.Compare(a.PURL, b.PURL) })
	doc := &Document{
		BOMFormat:   "CycloneDX",
		SpecVersion: specVersion,
		Version:     1,
		Metadata:    Metadata{Component: subject},
		Components:  components,
	}
	doc.SerialNumber = serialNumber(doc)
	return doc
}

// Write encodes the document as indented JSON with a trailing newline, the
// shape a file a release ships is read as.
func (d *Document) Write(w io.Writer) error {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return fmt.Errorf("encode the SBOM: %w", err)
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		return fmt.Errorf("write the SBOM: %w", err)
	}
	return nil
}

// serialNumber is the CycloneDX document identifier, a UUID in the urn:uuid
// namespace. A release must be byte-reproducible, so the bytes are hashed
// rather than generated. The version and variant bits are those of a version 4
// UUID: the name-based versions 3 and 5 promise MD5 and SHA-1.
func serialNumber(d *Document) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s@%s\n", d.Metadata.Component.Name, d.Metadata.Component.Version)
	for _, c := range d.Components {
		fmt.Fprintf(h, "%s\t%s\n", c.PURL, d.Metadata.Component.Name)
		for _, l := range c.Licenses {
			fmt.Fprintf(h, "\tlicense=%s\n", l.License.ID)
		}
		for _, p := range c.Properties {
			fmt.Fprintf(h, "\t%s=%s\n", p.Name, p.Value)
		}
	}
	sum := h.Sum(nil)
	var u [16]byte
	copy(u[:], sum[:16])
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	hexed := hex.EncodeToString(u[:])
	return "urn:uuid:" + hexed[0:8] + "-" + hexed[8:12] + "-" + hexed[12:16] + "-" + hexed[16:20] + "-" + hexed[20:32]
}

// purlOf is the package URL a scanner resolves a Go module by: the module
// path is the namespace and the name, and the version follows an @.
func purlOf(path, version string) string {
	return "pkg:golang/" + path + "@" + version
}

// stripMajorVersion drops a trailing /vN segment (N of at least 2), which
// CycloneDX carries as the component version rather than the name. The
// suffix is the whole last segment: 'v' then decimal digits with no leading
// zero, and the numeric value at least 2, so /v10 and /v100 strip like /v2
// while /v0, /v1, /v02, and /v2x stay. The value is compared by length
// first, so a major version past int range (/v followed by a thousand
// digits) still strips without overflowing an atoi. Checked byte by byte
// rather than by a regexp compiled for the one call New makes per module.
func stripMajorVersion(path string) string {
	base, suffix, found := strings.CutLast(path, "/")
	if !found || len(suffix) < 2 || suffix[0] != 'v' {
		return path
	}
	digits := suffix[1:]
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return path
		}
	}
	// No leading zero (the Go module rule), and at least 2: a single digit
	// is 2-9, a longer digit string is at least 10.
	if digits[0] == '0' || (len(digits) == 1 && digits[0] < '2') {
		return path
	}
	return base
}
