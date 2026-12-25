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
	case "makefile", "gnumakefile", "justfile", "pytest.ini", "tox.ini", "deno.json":
		return true
	}
	return false
}

// testCommandBytes is the zero-allocation byte-slice form of testCommand.
func testCommandBytes(command []byte) bool {
	b := bytes.TrimLeft(command, " \t@-+")
	var w0, w1 []byte
	next := func() ([]byte, bool) {
		if len(b) == 0 {
			return nil, false
		}
		f, r := nextField(b)
		b = r
		return f, len(f) > 0
	}
	w0, ok := next()
	if !ok {
		return false
	}
	w1, hasW1 := next()
	for {
		if bytes.IndexByte(w0, '=') >= 0 || string(w0) == "env" || string(w0) == "npx" || string(w0) == "bunx" {
			if !hasW1 {
				return false
			}
			w0 = w1
			w1, hasW1 = next()
			continue
		}
		if hasW1 && (string(w0) == "uv" || string(w0) == "poetry" || string(w0) == "pnpm" || string(w0) == "npm") && (string(w1) == "run" || string(w1) == "exec") {
			w0, ok = next()
			if !ok {
				return false
			}
			w1, hasW1 = next()
			continue
		}
		break
	}
	base := w0
	for len(base) > 1 && base[len(base)-1] == filepath.Separator {
		base = base[:len(base)-1]
	}
	if i := bytes.LastIndexByte(base, filepath.Separator); i >= 0 {
		base = base[i+1:]
	}
	switch string(base) {
	case "pytest", "jest", "vitest", "mocha", "ava", "bats":
		return true
	case "go", "cargo", "bun", "deno":
		return hasW1 && string(w1) == "test"
	case "node":
		for hasW1 {
			if string(w1) == "--test" {
				return true
			}
			if w1[0] != '-' {
				return false
			}
			w1, hasW1 = next()
		}
	case "python", "python3":
		if !hasW1 || string(w1) != "-m" {
			return false
		}
		w2, hasW2 := next()
		return hasW2 && (string(w2) == "pytest" || string(w2) == "unittest")
	}
	return false
}

// testRunner reads a test config's head for a runner. A fixture's config runs
// nothing of the project's own.
func testRunner(s *signals, f file, head []byte) {
	if f.fixture || s.mark["test_runner"] != 0 {
		return
	}
	if f.name == "deno.json" {
		var config struct{ Tasks map[string]string }
		if json.Unmarshal(head, &config) == nil && testCommand(config.Tasks["test"]) {
			s.mark["test_runner"] = 1
		}
		return
	}
	ini := f.name == "pytest.ini" || f.name == "tox.ini"
	for line := range bytes.SplitSeq(head, impNewline) {
		if ini {
			if bytes.Equal(bytes.TrimSpace(line), impPytestSect) {
				s.mark["test_runner"] = 1
				return
			}
		} else if len(line) > 0 && (line[0] == '\t' || line[0] == ' ') && testCommandBytes(bytes.TrimSpace(line)) {
			s.mark["test_runner"] = 1
			return
		}
	}
}

// wantsTestCode reports whether code in f can still set a test mark. Headers,
// declarations, SQL and fixtures establish no production path.
func wantsTestCode(s *signals, f file) bool {
	if f.fixture || !sourceExts[f.ext] || f.ext == ".sql" || f.ext == ".h" || f.ext == ".hpp" || strings.HasSuffix(f.name, ".d.ts") {
		return false
	}
	if f.testFile {
		return s.mark["test_contract"] == 0
	}
	return s.mark["test_production"] == 0 || nativeRunner(s, f.ext) && s.mark["test_runner"] == 0
}

// nativeRunner reports whether the language runs its own tests here.
func nativeRunner(s *signals, ext string) bool {
	return ext == ".go" && s.goTests || ext == ".rs" && s.rustTests
}

// markTestCode sets the marks f earns by holding code: comments, quoted
// examples and empty files are masked out before the caller asks.
func markTestCode(s *signals, f file) {
	if f.testFile {
		s.mark["test_contract"] = 1
		return
	}
	s.mark["test_production"] = 1
	if nativeRunner(s, f.ext) {
		s.mark["test_runner"] = 1
	}
}
