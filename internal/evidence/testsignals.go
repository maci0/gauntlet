// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
)

// TDD needs a runner already present in the project, not a dependency name or
// an echo of a command. Recognize common invocations without executing them.
func testCommand(command string) bool {
	words := strings.Fields(strings.TrimLeft(command, " \t@-+"))
	for len(words) > 0 {
		if strings.Contains(words[0], "=") || words[0] == "env" || words[0] == "npx" || words[0] == "bunx" {
			words = words[1:]
			continue
		}
		if len(words) > 1 && (words[0] == "uv" || words[0] == "poetry" || words[0] == "pnpm" || words[0] == "npm") && (words[1] == "run" || words[1] == "exec") {
			words = words[2:]
			continue
		}
		break
	}
	if len(words) == 0 {
		return false
	}
	switch filepath.Base(words[0]) {
	case "pytest", "jest", "vitest", "mocha", "ava", "bats":
		return true
	case "go", "cargo", "bun", "deno":
		return len(words) > 1 && words[1] == "test"
	case "node":
		for _, word := range words[1:] {
			if word == "--test" {
				return true
			}
			if !strings.HasPrefix(word, "-") {
				return false
			}
		}
	case "python", "python3":
		return len(words) > 2 && words[1] == "-m" && (words[2] == "pytest" || words[2] == "unittest")
	}
	return false
}

func testConfig(name string) bool {
	switch name {
	case "makefile", "justfile", "pytest.ini", "tox.ini", "deno.json":
		return true
	}
	return false
}

func testFixture(rel string) bool {
	return testFixtureFolded(foldKey(filepath.ToSlash(rel)))
}

// testFixtureFolded is testFixture over an already-folded path. record and
// the peek path classify every file in a tree, and refolding the same path
// in each helper re-ran NFC+lower+NFC per helper per file.
func testFixtureFolded(lower string) bool {
	for part := range strings.SplitSeq(lower, "/") {
		if part == "testdata" || part == "fixtures" || part == "examples" {
			return true
		}
	}
	return false
}

// testDir is a directory name that holds tests.
func testDir(part string) bool {
	switch part {
	case "test", "tests", "spec", "specs", "__tests__":
		return true
	}
	return false
}

// testFile is a test by its own name or by a test directory it sits in.
func testFile(rel string) bool {
	return testFileFolded(rel, foldKey(filepath.ToSlash(rel)))
}

// testFileFolded is testFile over an already-folded path: lower is
// foldKey(filepath.ToSlash(rel)), and base is filepath.Base(rel) unfolded
// for the case-sensitive suffix checks testFile keeps.
func testFileFolded(rel, lower string) bool {
	if isTestFile(pathBaseFolded(lower)) {
		return true
	}
	// The stem stays unfolded: Test/Tests/Spec/Specs are case-sensitive.
	base := strings.TrimSuffix(pathBaseOf(rel), fileExt(rel))
	if strings.HasSuffix(base, "Test") || strings.HasSuffix(base, "Tests") || strings.HasSuffix(base, "Spec") || strings.HasSuffix(base, "Specs") {
		return true
	}
	for part := range strings.SplitSeq(lower, "/") {
		if testDir(part) {
			return true
		}
	}
	return false
}

// pathBaseFolded is the last element of an already-folded slash path.
func pathBaseFolded(lower string) string {
	if i := strings.LastIndexByte(lower, '/'); i >= 0 {
		return lower[i+1:]
	}
	return lower
}

// dirFolded is the directory part of an already-folded slash path, the
// folded Dir(rel) its callers used to recompute with a second ToSlash and
// foldKey pass over the same path. Clean only collapses runs of slashes
// and drops a trailing slash; the segment scan over its result reads the
// same test directories either way, so no new value is needed here.
func dirFolded(lower string) string {
	if i := strings.LastIndexByte(lower, '/'); i >= 0 {
		if i == 0 {
			return "/"
		}
		return lower[:i]
	}
	return "."
}

// testPathFolded is a test, or a fixture tree a test reads.
func testPathFolded(rel, lower string) bool {
	return testFixtureFolded(lower) || testFileFolded(rel, lower)
}

// programData is a file whose game, graphics and machine-level code is data
// the repository checks, reads or carries: anything in a fixture tree or a
// carried tree, and a file in a test directory that is not a test by its own
// name. A test by its own name exercises the repository's own code, and a file
// named for what it does (DepthTest.cpp, HitTest.cpp) outside a test directory
// is production code, so neither is data.
func programData(rel string) bool {
	return programDataFolded(rel, foldKey(filepath.ToSlash(rel)))
}

func programDataFolded(rel, lower string) bool {
	if testFixtureFolded(lower) || carriedTreeFolded(lower) {
		return true
	}
	if isTestFile(pathBaseFolded(lower)) {
		return false
	}
	for part := range strings.SplitSeq(dirFolded(lower), "/") {
		if testDir(part) {
			return true
		}
	}
	return false
}

// carriedTree is a file in a project the repository carries rather than its
// own: an example, sample or demo shipped beside a library (Samples~ is
// Unity's package convention), a template a tool copies out, or a project
// under external/.
func carriedTree(rel string) bool {
	return carriedTreeFolded(foldKey(filepath.ToSlash(rel)))
}

func carriedTreeFolded(lower string) bool {
	for part := range strings.SplitSeq(lower, "/") {
		switch part {
		case "examples", "sample", "samples", "samples~", "demo", "demos", "template", "templates", "external", "extern":
			return true
		}
	}
	return false
}

// testSignals shares the bounded head scan. Comments, quoted examples, test
// fixtures, and empty files cannot establish a production path. Config-only
// heads do not enter the other marker scans. It returns the masked code it
// built (comments and quoted text blanked) so the caller can reuse it for
// the domain scan instead of masking the same head a second time; nil means
// no mask was built.
func testSignals(s *signals, rel string, head []byte) []byte {
	return testSignalsFolded(s, rel, head, foldKey(filepath.ToSlash(rel)), foldKey(filepath.Base(rel)), foldKey(fileExt(rel)), isTestFile(filepath.Base(rel)))
}

// testSignalsFolded is testSignals over the folds peek already made for
// this head: lower is foldKey(filepath.ToSlash(rel)), name and ext the
// folded base and extension, isTest isTestFile over the base. testFile
// folds the path a third time over lower; testFileFolded reads it as
// made. The config-file branches run on name alone and need no fold.
func testSignalsFolded(s *signals, rel string, head []byte, lower, name, ext string, isTest bool) []byte {
	if testFixtureFolded(lower) {
		return nil
	}
	if name == "deno.json" {
		var config struct{ Tasks map[string]string }
		if json.Unmarshal(head, &config) == nil && testCommand(config.Tasks["test"]) {
			s.mark["test_runner"] = 1
		}
		return nil
	}
	if testConfig(name) {
		for line := range strings.SplitSeq(string(head), "\n") {
			trim := strings.TrimSpace(line)
			if (name == "pytest.ini" || name == "tox.ini") && trim == "[pytest]" ||
				(name == "makefile" || name == "justfile") && len(line) > 0 && (line[0] == '\t' || line[0] == ' ') && testCommand(trim) {
				s.mark["test_runner"] = 1
			}
		}
		return nil
	}
	if !sourceExts[ext] || ext == ".sql" || ext == ".h" || ext == ".hpp" || strings.HasSuffix(name, ".d.ts") {
		return nil
	}
	return testSignalsMasked(s, rel, head, lower, ext, isTest)
}

// domainMask is testSignalsFolded's source-file tail without the mask:
// the test marks it sets depend only on whether the masked code is
// non-empty, and checking the head directly answers that without a
// ReplaceAll. peek calls it when the domain scan is settled and no
// consumer needs the mask. The empty check mirrors the masked tail:
// it asks whether anything survives masking, which only the mask
// answers, so this branch still pays one ReplaceAll when the head is
// non-empty after trimming. What it saves is the domain walk and the
// second mask domainSignalsFolded would build from a nil code.
func domainMask(s *signals, rel string, head []byte, lower, ext string, isTest bool) []byte {
	code := domainNonCode.ReplaceAll(head, []byte(" "))
	if len(bytes.TrimSpace(code)) == 0 {
		return nil
	}
	_ = code
	if isTest || testFileFolded(rel, lower) {
		s.mark["test_contract"] = 1
		return nil
	}
	s.mark["test_production"] = 1
	if ext == ".go" && s.goTests || ext == ".rs" && s.rustTests {
		s.mark["test_runner"] = 1
	}
	return nil
}

// testSignalsMasked is the masked tail of testSignalsFolded: it builds
// the mask once and folds the test marks into it.
func testSignalsMasked(s *signals, rel string, head []byte, lower, ext string, isTest bool) []byte {
	code := domainNonCode.ReplaceAll(head, []byte(" "))
	if len(bytes.TrimSpace(code)) == 0 {
		return code
	}
	if isTest || testFileFolded(rel, lower) {
		s.mark["test_contract"] = 1
		return code
	}
	s.mark["test_production"] = 1
	if ext == ".go" && s.goTests || ext == ".rs" && s.rustTests {
		s.mark["test_runner"] = 1
	}
	return code
}
