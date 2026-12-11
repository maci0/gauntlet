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

// pathBaseFolded is the last element of an already-folded slash path.
func pathBaseFolded(lower string) string {
	if i := strings.LastIndexByte(lower, '/'); i >= 0 {
		return lower[i+1:]
	}
	return lower
}

// pathKinds is the verdict of classifyPath, in one segment walk over
// lower so peek and record pay the walk once instead of once per
// helper per file. Each field is one helper's exact answer:
// fixture is testFixtureFolded, carried is carriedTreeFolded (an
// example, sample or demo shipped beside a library, a template a
// tool copies out, or a project under external/; Samples~ is
// Unity's package convention), testFile is testFileFolded, named is
// isTestFile over the folded base alone (the program-data name
// test, which ignores the stem suffixes testFile also accepts), and
// inTestDir is a testDir word among the directory segments.
type pathKinds struct {
	fixture   bool
	carried   bool
	named     bool
	testFile  bool
	inTestDir bool
}

func classifyPath(rel, lower string) pathKinds {
	var k pathKinds
	k.named = isTestFile(pathBaseFolded(lower))
	k.testFile = k.named
	if !k.testFile {
		base := strings.TrimSuffix(pathBaseOf(rel), fileExt(rel))
		k.testFile = strings.HasSuffix(base, "Test") || strings.HasSuffix(base, "Tests") ||
			strings.HasSuffix(base, "Spec") || strings.HasSuffix(base, "Specs")
	}
	segTest := false
	for start := 0; ; {
		i := strings.IndexByte(lower[start:], '/')
		var part string
		last := i < 0
		if last {
			part = lower[start:]
		} else {
			part = lower[start : start+i]
		}
		switch part {
		case "testdata", "fixtures", "examples":
			k.fixture = true
			k.carried = part == "examples" || k.carried
		case "sample", "samples", "samples~", "demo", "demos", "template", "templates", "external", "extern":
			k.carried = true
		}
		if testDir(part) {
			segTest = true
			k.inTestDir = k.inTestDir || !last
		}
		if last {
			break
		}
		start += i + 1
	}
	k.testFile = k.testFile || segTest
	return k
}

// testSignals shares the bounded head scan. Comments, quoted examples, test
// fixtures, and empty files cannot establish a production path. Config-only
// heads do not enter the other marker scans. It returns the masked code it
// built (comments and quoted text blanked) so the caller can reuse it for
// the domain scan instead of masking the same head a second time; nil means
// no mask was built.
func testSignals(s *signals, rel string, head []byte) []byte {
	// One fold of the path serves lower, name and classifyPath: the
	// previous form folded the full path twice (lower and again for
	// classifyPath) and folded the base again for name, paying NFC/lower
	// per head over the same string. name is the tail of lower after its
	// last '/', exactly filepath.Base of the folded slash path; ext is
	// its suffix from the last '.' in that tail, which is fileExt of the
	// same tail (peek derives both from lower the same way).
	lower := foldKey(filepath.ToSlash(rel))
	name := lower
	if i := strings.LastIndexByte(lower, '/'); i >= 0 {
		name = lower[i+1:]
	}
	return testSignalsFolded(s, rel, head, lower, name, fileExt(name), isTestFile(filepath.Base(rel)), classifyPath(rel, lower))
}

// testSignalsFolded is testSignals over the folds peek already made for
// this head: lower is foldKey(filepath.ToSlash(rel)), name and ext the
// folded base and extension, isTest isTestFile over the base. testFile
// folds the path a third time over lower; testFileFolded reads it as
// made. The config-file branches run on name alone and need no fold.
func testSignalsFolded(s *signals, rel string, head []byte, lower, name, ext string, isTest bool, kinds pathKinds) []byte {
	if kinds.fixture {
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
		for line := range bytes.SplitSeq(head, []byte{'\n'}) {
			trim := bytes.TrimSpace(line)
			if (name == "pytest.ini" || name == "tox.ini") && bytes.Equal(trim, []byte("[pytest]")) ||
				(name == "makefile" || name == "justfile") && len(line) > 0 && (line[0] == '\t' || line[0] == ' ') && testCommand(string(trim)) {
				s.mark["test_runner"] = 1
			}
		}
		return nil
	}
	if !sourceExts[ext] || ext == ".sql" || ext == ".h" || ext == ".hpp" || strings.HasSuffix(name, ".d.ts") {
		return nil
	}
	return testSignalsMasked(s, head, ext, isTest, kinds)
}

// markTestCode sets the test marks a masked source-file head earns and
// returns the mask when keepMask holds (the domain scan reuses it);
// peek's settled-domain branch needs only whether any code survived
// masking, so it passes false and gets nil.
func markTestCode(s *signals, head []byte, ext string, isTest bool, kinds pathKinds, keepMask bool) []byte {
	code := maskNonCode(head)
	ret := func() []byte {
		if keepMask {
			return code
		}
		return nil
	}
	if len(bytes.TrimSpace(code)) == 0 {
		return ret()
	}
	if isTest || kinds.testFile {
		s.mark["test_contract"] = 1
		return ret()
	}
	s.mark["test_production"] = 1
	if ext == ".go" && s.goTests || ext == ".rs" && s.rustTests {
		s.mark["test_runner"] = 1
	}
	return ret()
}

// domainMask is testSignalsFolded's source-file tail without the mask:
// the test marks it sets depend only on whether the masked code is
// non-empty. A head has surviving code iff it holds a byte that is not
// whitespace and not inside a comment or quoted literal; maskNonCode
// leaves exactly those bytes (plus spaces for masked spans and kept
// newlines), so TrimSpace on the mask answers it. Checking the head
// directly would need the same state machine, so this branch pays
// one mask build. peek calls it when the domain scan is settled and
// no consumer needs the mask, saving the domain walk and the second
// mask domainSignalsFolded would build from a nil code.
func domainMask(s *signals, head []byte, ext string, isTest bool, kinds pathKinds) []byte {
	return markTestCode(s, head, ext, isTest, kinds, false)
}

// testSignalsMasked is the masked tail of testSignalsFolded: it builds
// the mask once and folds the test marks into it.
func testSignalsMasked(s *signals, head []byte, ext string, isTest bool, kinds pathKinds) []byte {
	return markTestCode(s, head, ext, isTest, kinds, true)
}
