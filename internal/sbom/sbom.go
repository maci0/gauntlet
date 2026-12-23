// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package sbom renders the modules a built binary links as a CycloneDX 1.5
// document. The inventory is read out of the binary's own build info, so it
// describes what shipped. It uses the standard library alone: a supply-chain
// artifact must not add a supply-chain dependency.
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

// Document is a CycloneDX 1.5 software bill of materials, with only the
// fields a release can fill truthfully: modules, versions, go.sum hashes,
// and licenses.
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

// LicenseChoice is the CycloneDX wrapper around one license entry; a
// component may carry several.
type LicenseChoice struct {
	License License `json:"license"`
}

// License is an SPDX identifier, which is what a scanner resolves a license
// by.
type License struct {
	ID string `json:"id"`
}

// Property carries a value CycloneDX has no field for. The go.sum hash is
// one: h1 is a dirhash over the module zip, not a hash algorithm CycloneDX
// names.
type Property struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

const (
	// specVersion is the CycloneDX release this document conforms to.
	specVersion = "1.5"

	// sumProperty names the go.sum hash of a module's zip.
	sumProperty = "go:go.sum"

	// subjectLicense is the grant the CLI itself ships under, the one in
	// every file's SPDX header.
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

// modulesOf lists the modules of a build info value, following a replace to
// the module the binary contains and skipping a nil dependency. No binary in
// the tests has either, so they call this directly.
func modulesOf(info *buildinfo.BuildInfo) []Module {
	var mods []Module
	for _, dep := range info.Deps {
		if dep == nil {
			continue
		}
		if dep.Replace != nil {
			dep = dep.Replace
		}
		mods = append(mods, Module{Path: dep.Path, Version: dep.Version, Sum: dep.Sum})
	}
	return mods
}

// Merge unions the per-binary module lists of a release, sorted by module
// path: binaries of one release differ by platform, and a module only one of
// them links still ships. One path at two versions, hashes, or licenses
// means the binaries were not built from one tree, which is an error.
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

// New builds the document for a release: the CLI at the given version, built
// from modulePath, and the given modules. The serial number is derived from
// the contents and the components are sorted here, so one module set in any
// order writes the same bytes and a rebuilt release a comparable inventory.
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
		// CycloneDX carries the major version as the component's version, so
		// the /vN goes before the split.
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

// Write encodes the document as indented JSON with a trailing newline.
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
// namespace hashed from the contents, since a release must be reproducible.
// The version and variant bits are those of a version 4 UUID: the name-based
// versions 3 and 5 promise MD5 and SHA-1.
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

// purlOf is the package URL a scanner resolves a Go module by.
func purlOf(path, version string) string {
	return "pkg:golang/" + path + "@" + version
}

// stripMajorVersion drops a trailing /vN segment, N at least 2 without a
// leading zero, which CycloneDX carries as the component version. The digits
// are compared as text, so a major version past the int range strips too.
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
	// A single digit is 2-9, a longer digit string at least 10.
	if digits[0] == '0' || (len(digits) == 1 && digits[0] < '2') {
		return path
	}
	return base
}
