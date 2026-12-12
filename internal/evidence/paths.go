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

// foldKey is the one spelling a case-insensitive key is stored and looked up
// under: NFC, then lowercase, then NFC again. The second composition is the
// whole of the function. Lowercasing the decomposed capital I a macOS
// filesystem hands out ("I" plus a combining dot, the NFD of "İ") yields a
// lowercase i plus a combining dot that no composition takes back, so a key
// folded from that spelling never equals the "iş" the composed spelling of
// the same name folds to, and one directory becomes two. Composing after the
// fold closes it: both spellings land on the same bytes.
func foldKey(s string) string {
	if fuzzy.IsASCII(s) {
		// ASCII: NFC is identity and ToLower is ASCII-only. One scan
		// finds whether any byte needs lowering; an all-lower path (the
		// norm) returns itself, else one copy. The general path below
		// keeps NFC+lower+NFC, whose second composition the İ case needs.
		upper := false
		for i := 0; i < len(s); i++ {
			if 'A' <= s[i] && s[i] <= 'Z' {
				upper = true
				break
			}
		}
		if !upper {
			return s
		}
		b := []byte(s)
		for i, c := range b {
			if 'A' <= c && c <= 'Z' {
				b[i] = c + ('a' - 'A')
			}
		}
		return string(b)
	}
	return fuzzy.NFC(strings.ToLower(fuzzy.NFC(s)))
}
