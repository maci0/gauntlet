// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"path/filepath"
	"strings"

	"github.com/maci0/gauntlet/internal/fuzzy"
)

// isTestFile recognizes the naming conventions test files follow, since a
// project is as likely to keep them beside the code as in a tests directory.
func isTestFile(name string) bool {
	// filepath.Ext scans back to the last dot; one scan serves both the
	// extension and the stem it trims.
	return hasTestStem(strings.TrimSuffix(name, fileExt(name)))
}

// pathBaseOf is filepath.Base(path) for a slash path, found in the same
// backward scan fileExt makes.
func pathBaseOf(path string) string {
	orig := path
	for len(path) > 0 && path[len(path)-1] == '/' {
		path = path[:len(path)-1]
	}
	if path == "" {
		if len(orig) == 0 {
			return "."
		}
		return "/"
	}
	if i := strings.LastIndexByte(path, '/'); i >= 0 {
		return path[i+1:]
	}
	return path
}

// fileExt is filepath.Ext(path) computed once.
func fileExt(path string) string {
	for i := len(path) - 1; i >= 0 && path[i] != '/'; i-- {
		if path[i] == '.' {
			return path[i:]
		}
	}
	return ""
}

// dirFolded is path.Dir on an already-folded slash path: "." for a bare
// name, "/" for a root child, else the prefix before the last slash.
func dirFolded(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return "."
	}
	if i == 0 {
		return "/"
	}
	return p[:i]
}

// hasTestStem reports whether a file name without its extension follows a
// test naming convention.
func hasTestStem(base string) bool {
	return strings.HasSuffix(base, "_test") || strings.HasSuffix(base, "_spec") ||
		strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".spec") ||
		strings.HasPrefix(base, "test_")
}

// nfcPath slashes and NFC-normalizes one path received from outside (git
// output or a directory walk). ASCII input passes through untouched at
// no cost; only a path with combining marks pays.
func nfcPath(p string) string {
	return fuzzy.NFC(filepath.ToSlash(p))
}

// foldKey is fuzzy.FoldKey, kept under the name the call sites here
// read with; see fuzzy.FoldKey for why the second composition is the
// whole of the function.
func foldKey(s string) string { return fuzzy.FoldKey(s) }

// sourceExts identify code. Their heads and selected package/build manifests
// are read; other files contribute only their names and extensions.
var sourceExts = map[string]bool{
	".go": true, ".py": true, ".rs": true, ".c": true, ".cc": true, ".cpp": true,
	".cxx": true, ".h": true, ".hpp": true, ".java": true, ".kt": true, ".swift": true,
	".rb": true, ".php": true, ".cs": true, ".zig": true, ".ts": true, ".tsx": true,
	".js": true, ".jsx": true, ".mjs": true, ".vue": true, ".svelte": true,
	".sh": true, ".bash": true, ".sql": true, ".lua": true, ".dart": true, ".ex": true,
	".ino": true, ".scad": true, ".asm": true, ".s": true, ".c3": true,
	".ps1": true, ".bat": true, ".cmd": true, ".m": true, ".mm": true,
	".scala": true, ".pl": true, ".exs": true, ".jl": true, ".r": true,
	".zsh": true, ".gd": true,
}

// IsSource reports whether path is code by its extension, the test the
// suggester applies.
func IsSource(path string) bool {
	return sourceExts[foldKey(fileExt(path))]
}
