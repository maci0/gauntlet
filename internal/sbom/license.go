// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package sbom

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/maci0/gauntlet/internal/runx"
)

// licenseFileNames are the names a module ships its grant under, in the
// order they are read.
var licenseFileNames = []string{"LICENSE", "LICENSE.txt", "LICENSE.md", "LICENCE", "COPYING"}

// LicenseFileNames returns the names a grant is read from, in order. The
// license gate on a pull request reads the same list, so a module cannot
// pass it and then stop the release over a grant under another name.
func LicenseFileNames() []string {
	return slices.Clone(licenseFileNames)
}

// goListTimeout bounds the `go list` that locates the module directories. It
// answers from the module cache; a wedged toolchain fails the inventory
// instead of hanging the release.
const goListTimeout = 2 * time.Minute

// goListEnv is the environment moduleDirs hands its `go list` child. The
// release build already downloaded and verified every module against go.sum,
// so the listing reads the cache alone: no proxy, the public checksum
// database, no private path that skips a check, and no workspace, appended
// flag, or `go env` file.
var goListEnv = []string{
	"GOENV=off",
	"GOFLAGS=-mod=readonly",
	"GOPROXY=off",
	"GOSUMDB=sum.golang.org",
	"GOPRIVATE=",
	"GONOPROXY=",
	"GONOSUMDB=",
	"GOINSECURE=",
	"GOVCS=*:off",
	"GOWORK=off",
	"GOTOOLCHAIN=local",
	// GO111MODULE=off would resolve nothing, and an ambient GOROOT,
	// GOEXPERIMENT, or GOFIPS140 would run another toolchain. An empty
	// GOROOT means the one the binary belongs to.
	"GO111MODULE=on",
	"GOROOT=",
	"GOEXPERIMENT=",
	"GOFIPS140=off",
}

// goListMaxBytes caps what `go list` may print: one line per module, so only
// a corrupt graph reaches it.
const goListMaxBytes = 8 << 20

// licenseFileMax caps the part of a license file that is read. A real one is
// a few tens of kilobytes.
const licenseFileMax = 1 << 20

// licenseSep joins the identifiers of a module that carries several grants, the
// way an SPDX expression does.
const licenseSep = " AND "

// ResolveLicenses returns mods with License set to the SPDX identifiers of
// each module's grant, read from the module directory the toolchain reports.
// A grant that is missing or that spdxID does not know leaves License empty,
// for the caller to report.
func ResolveLicenses(mods []Module) ([]Module, error) {
	if len(mods) == 0 {
		return mods, nil
	}
	root, err := moduleRoot()
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(mods))
	for i, m := range mods {
		paths[i] = m.Path
	}
	dirs, err := moduleDirs(root, paths)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(mods)
	for i := range out {
		out[i].License = ""
		if dir := dirs[out[i].Path]; dir != "" {
			out[i].License = spdxID(readLicenseFile(dir))
		}
	}
	return out, nil
}

// moduleRoot walks up from the working directory to the go.mod of the module
// the binaries were built from. Outside any module it is an error: there is
// no graph to read licenses from.
func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("read the working directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("no go.mod above %s: the module graph to read licenses from is not reachable", dir)
		}
		dir = parent
	}
}

// moduleDirs maps each module path to the directory its sources are in, as
// the toolchain reports it: the layout of the module cache is its own. A
// module that was never downloaded has no directory.
//
// The child runs through runx like every other one: its own process group
// for the deadline kill, a bounded wait for its pipes, and capped output.
func moduleDirs(root string, paths []string) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), goListTimeout)
	defer cancel()
	args := append([]string{"list", "-m", "-f", "{{.Path}}\t{{.Dir}}"}, paths...)
	// Not a bare name to exec.Command, which reads this process's own PATH:
	// launchd and systemd hand over none, and runx.LookPath has a fallback.
	goBin := runx.LookPath("go")
	if goBin == "" {
		return nil, fmt.Errorf("go: not found on PATH")
	}
	cmd := exec.CommandContext(ctx, goBin, args...)
	cmd.Dir = root
	cmd.Env = runx.OverlayEnv(goListEnv)
	out, errOut := runx.Bound(cmd, goListMaxBytes, runx.WaitGrace)
	defer runx.KillGroup(cmd, syscall.SIGKILL)
	if err := runx.Outcome(ctx, cmd.Run()); err != nil {
		if detail := strings.TrimSpace(errOut.String()); detail != "" {
			return nil, fmt.Errorf("go list -m: %w: %s", err, runx.FirstLine(detail))
		}
		return nil, fmt.Errorf("go list -m: %w", err)
	}
	if out.Capped() {
		return nil, fmt.Errorf("go list -m: output exceeded %d bytes", goListMaxBytes)
	}
	dirs := make(map[string]string, len(paths))
	for line := range strings.SplitSeq(strings.TrimSpace(out.String()), "\n") {
		path, dir, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			return nil, fmt.Errorf("go list -m: unexpected line %q", line)
		}
		dirs[path] = dir
	}
	return dirs, nil
}

// readLicenseFile returns up to licenseFileMax bytes of the module's grant,
// or "" when it ships none.
func readLicenseFile(dir string) string {
	for _, name := range licenseFileNames {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, licenseFileMax))
		f.Close()
		if err == nil {
			return string(b)
		}
	}
	return ""
}

// spdxID names every license a grant text carries, as SPDX identifiers joined
// with " AND ": a module that vendors code under other terms states them all
// in one file, and which part a binary links is not known here. The markers
// are the clauses that identify a license, not a name in the header, so a
// reworded copyright line still resolves. A text with none of them returns "",
// which the inventory records as no license, not as the nearest one.
func spdxID(body string) string {
	var ids []string
	if strings.Contains(body, "Apache License") && strings.Contains(body, "Version 2.0") {
		ids = append(ids, "Apache-2.0")
	}
	if strings.Contains(body, "Redistribution and use in source and binary forms") {
		if nonEndorsement(body) {
			ids = append(ids, "BSD-3-Clause")
		} else {
			ids = append(ids, "BSD-2-Clause")
		}
	}
	if strings.Contains(body, "Permission to use, copy, modify, and/or distribute this software for any purpose") {
		// The ISC text is the 0BSD text plus the notice-retention clause.
		if strings.Contains(body, "provided that the above copyright notice") {
			ids = append(ids, "ISC")
		} else {
			ids = append(ids, "0BSD")
		}
	}
	if strings.Contains(body, "MIT License") ||
		strings.Contains(body, "Permission is hereby granted") && strings.Contains(body, "without restriction") {
		ids = append(ids, "MIT")
	}
	return strings.Join(ids, licenseSep)
}

// nonEndorsement reports the third BSD condition, which separates
// BSD-3-Clause from BSD-2-Clause: "neither the name(s) of", in any case.
func nonEndorsement(body string) bool {
	body = strings.ToLower(body)
	return strings.Contains(body, "neither the name of") || strings.Contains(body, "neither the names of")
}
