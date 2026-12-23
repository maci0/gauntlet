// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"path"
	"strings"

	"github.com/maci0/gauntlet/internal/fuzzy"
)

// file is one path of the tree with everything the scans ask about it, folded
// and classified once.
type file struct {
	rel, lower, name, ext string // lower is rel's foldKey, name its base, ext the name's extension
	pathKinds
}

func fileAt(rel string) file {
	lower := foldKey(rel)
	name := path.Base(lower)
	return file{rel: rel, lower: lower, name: name, ext: path.Ext(name), pathKinds: classifyPath(rel, lower)}
}

// pathKinds says where a path stands in its tree.
type pathKinds struct {
	fixture   bool // under a testdata, fixtures or examples directory
	carried   bool // an example, sample or demo shipped beside a library, a template a tool copies out, or a project under external/
	named     bool // its folded name follows a test naming convention
	testFile  bool // named, in a test directory, or named like FooTest or FooSpec
	inTestDir bool // under a test directory
}

func classifyPath(rel, lower string) pathKinds {
	stem := strings.TrimSuffix(path.Base(rel), path.Ext(rel))
	k := pathKinds{named: isTestFile(path.Base(lower))}
	k.testFile = k.named || strings.HasSuffix(stem, "Test") || strings.HasSuffix(stem, "Tests") ||
		strings.HasSuffix(stem, "Spec") || strings.HasSuffix(stem, "Specs")
	for part, rest, more := strings.Cut(lower, "/"); ; part, rest, more = strings.Cut(rest, "/") {
		switch part {
		case "testdata", "fixtures":
			k.fixture = true
		case "examples":
			k.fixture, k.carried = true, true
		case "sample", "samples", "samples~", "demo", "demos", "template", "templates", "external", "extern":
			k.carried = true // Samples~ is Unity's package convention
		case "test", "tests", "spec", "specs", "__tests__":
			k.testFile = true
			k.inTestDir = k.inTestDir || more
		}
		if !more {
			return k
		}
	}
}

// isTestFile recognizes the naming conventions test files follow, since a
// project is as likely to keep them beside the code as in a tests directory.
func isTestFile(name string) bool {
	stem := strings.TrimSuffix(name, path.Ext(name))
	return strings.HasSuffix(stem, "_test") || strings.HasSuffix(stem, "_spec") ||
		strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec") ||
		strings.HasPrefix(stem, "test_")
}

// foldKey is the form every path, name and extension is stored and asked for
// in: a tree's names arrive in whatever bytes the filesystem and git carry,
// and a review's Signals: line in whatever its author typed.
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

// IsSource reports whether a path is code by its extension, the test the
// suggester applies.
func IsSource(name string) bool {
	return sourceExts[foldKey(path.Ext(name))]
}
