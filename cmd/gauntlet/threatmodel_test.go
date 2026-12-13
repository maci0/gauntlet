// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The threat model points at the code that implements each control, so a
// reader can check a claim against the function it names. A pointer that names
// a line the file no longer has is worse than none: it sends the reader to
// the wrong place and reads as checked. The Makefile pointers were pinned by
// makefile_test.go; these are the rest of them.

// sourcePointer is a `path:line` or `path:line-line` reference to a Go source
// file, a script, a workflow, or the Makefile, as written in backticks. Several
// pointers in one span carry bare line numbers after the first path
// (`reload.go:24,188-196`), so every number in the span is checked against that
// file. The workflow files are here for the same reason as the rest: a pointer
// into `.github/workflows` is a claim about the release pipeline, and it drifts
// when a step is added above the one it names.
var sourcePointer = regexp.MustCompile(
	"`([\\w./-]+\\.(?:go|py|sh|yml)|Makefile):([\\d,-]+)`")

// TestThreatModelPointersResolve checks that every source pointer in
// docs/THREAT_MODEL.md names a file in the tree and a line range inside it.
func TestThreatModelPointersResolve(t *testing.T) {
	root := moduleRoot(t)
	doc := filepath.Join(root, "docs", "THREAT_MODEL.md")
	lines := fileLines(t, doc)
	if len(lines) == 0 {
		t.Fatal("docs/THREAT_MODEL.md is empty; the walk is broken, not the document")
	}
	qualified := qualifiedPointers(lines)
	targets := newPointerIndex(t, root)
	depth := map[string]int{}
	checked := 0
	for i, text := range lines {
		for _, m := range sourcePointer.FindAllStringSubmatch(text, -1) {
			path := resolvePointer(t, m[1], qualified, targets)
			checked++
			n, seen := depth[path]
			if !seen {
				n = len(fileLines(t, path))
				depth[path] = n
			}
			for span := range strings.SplitSeq(m[2], ",") {
				first, last, err := pointerRange(span)
				if err != nil {
					t.Errorf("docs/THREAT_MODEL.md:%d: %s: %v", i+1, m[1], err)
					continue
				}
				if last > n {
					t.Errorf("docs/THREAT_MODEL.md:%d: %s points at %d-%d but %s has %d lines",
						i+1, m[1], first, last, path[len(root)+1:], n)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source pointer was found in docs/THREAT_MODEL.md; the walk is broken, not the document")
	}
}

// A line range inside the file is not the claim the document makes. Three
// citations into release.yml sat well inside it while naming steps other than
// the ones they describe: a step added above them moved what a reader lands
// on, and TestThreatModelPointersResolve reports nothing, because a range that
// fits the file is a range, not the right one. Every workflow citation is
// therefore a case below, keyed by the file and the line it names, holding
// the text that line's range must contain. A citation with no case is a gap in
// the list, not a pass.
var workflowPointer = regexp.MustCompile("`(?:[\\w./-]*/)?([\\w-]+\\.yml):([\\d,-]+)`")

func TestThreatModelWorkflowPointersNameTheStep(t *testing.T) {
	root := moduleRoot(t)
	doc := strings.Join(fileLines(t, filepath.Join(root, "docs", "THREAT_MODEL.md")), "\n")
	cases := []struct {
		file, want string
		at         int
	}{
		{"release.yml", "git merge-base --is-ancestor HEAD origin/main", 229},
		{"release.yml", "actions/attest-build-provenance@", 324},
		{"release.yml", "Every file named in checksums.txt is attested", 315},
		{"release.yml", "dist/sbom.json", 363},
		{"ci.yml", "UV_INDEX_URL", 239},
		{"release.yml", "set +e", 82},
		{"release.yml", "set -eu -o pipefail", 343},
		{"release.yml", "make smoke VERSION=", 286},
		{"ci.yml", "make smoke VERSION=ci", 471},
		{"ci.yml", "make smoke VERSION=ci", 544},
		{"ci.yml", "GITHUB_TOKEN", 49},
		{"ci.yml", "cache-dependency-path: go.sum", 72},
		{"release.yml", "cache-dependency-path: go.sum", 64},
		{"vulnscan.yml", "cache-dependency-path: go.sum", 112},
		{"vulnscan.yml", "schedule:", 46},
		{"vulnscan.yml", "GITHUB_TOKEN", 96},
		{"vulnscan.yml", "make vuln", 117},
		{"ci.yml", "DEBIAN_FRONTEND=noninteractive apt-get update", 88},
		{"ci.yml", "HOMEBREW_NO_AUTO_UPDATE=1 brew install", 118},
		{"release.yml", "DEBIAN_FRONTEND=noninteractive apt-get update", 254},
		{"release.yml", "already published", 358},
		{"release.yml", "Draft first, assets second, publish last", 367},
	}
	dir := filepath.Join(root, ".github", "workflows")
	covered := map[string]bool{}
	var cited []string
	for _, m := range workflowPointer.FindAllStringSubmatchIndex(doc, -1) {
		file, span := doc[m[2]:m[3]], doc[m[4]:m[5]]
		spans, err := pointerRanges(span)
		if err != nil {
			t.Errorf("docs/THREAT_MODEL.md cites %s:%s: %v", file, span, err)
			continue
		}
		lines := fileLines(t, filepath.Join(dir, file))
		for _, r := range spans {
			if r.last > len(lines) {
				t.Errorf("docs/THREAT_MODEL.md cites %s:%d-%d, which has %d lines",
					file, r.first, r.last, len(lines))
				continue
			}
		}
		first := spans[0].first
		key := file + ":" + strconv.Itoa(first)
		want, known := "", false
		for _, tc := range cases {
			if tc.file == file && tc.at == first {
				want, known = tc.want, true
				covered[key] = true
			}
		}
		if !known {
			t.Errorf("docs/THREAT_MODEL.md cites %s and no case names what it points at; add one", key)
			continue
		}
		// Every range the citation names, not just its first: a step the
		// document points at in its second range is as movable as one in the
		// first, and checking only the first would leave it unchecked.
		for _, r := range spans {
			if r.last > len(lines) {
				continue
			}
			got := strings.Join(lines[r.first-1:r.last], "\n")
			if !strings.Contains(got, want) {
				t.Errorf("docs/THREAT_MODEL.md points at %s (%d-%d), which reads %q, not %q",
					key, r.first, r.last, got, want)
			}
		}
		cited = append(cited, key)
	}
	if len(cited) == 0 {
		t.Fatal("no workflow pointer was found in docs/THREAT_MODEL.md; the walk is broken, not the document")
	}
	for _, tc := range cases {
		if key := tc.file + ":" + strconv.Itoa(tc.at); !covered[key] {
			t.Errorf("docs/THREAT_MODEL.md no longer cites %s; drop the case or cite it", key)
		}
	}
}

// goDeclaration is a top-level func, type, var, or const line, the first thing
// a `path:span` citation can name that the citation is about.
var goDeclaration = regexp.MustCompile(`^(?:func (?:\([^)]*\) )?|type |var |const )(\w+)`)

// goSymbolPointer is a citation that names the Go identifier it points at: a
// backticked symbol immediately followed by a backticked Go path and line span,
// with or without a comma or an opening parenthesis between them
// (`journaledArgs`, `cmd/gauntlet/main.go:997-1003`; `Worktree.CommitScope`
// (`internal/gitx/worktree.go:703-716`)). Every one of them is checked against
// where that symbol is declared, which is the claim the pointer makes and the
// one a line range alone cannot hold.
var goSymbolPointer = regexp.MustCompile("`(\\w+(?:\\.\\w+)*)`,?\\s*\\(?`([\\w./-]+\\.go):([\\d,-]+)`")

// citedIdentifier is the identifier a citation's symbol is declared as: the
// last segment of a qualified name, so `Worktree.CommitScope` is looked up as
// the method CommitScope and `runx.KillGroup` as KillGroup.
func citedIdentifier(symbol string) string {
	return symbol[strings.LastIndexByte(symbol, '.')+1:]
}

// goDeclarationsCache memoizes goDeclarations by path, for the same reason as
// fileLinesCache: a cited file is walked once per citation that names it, and
// the walk cost a regexp match per line whether or not the line declared the
// cited symbol. The mutexes keep concurrent callers from racing these maps.
var (
	goDeclarationsCacheMu sync.Mutex
	goDeclarationsCache   = map[string]map[string][]int{}
	fileLinesCacheMu      sync.Mutex
)

// goDeclarations indexes a Go file's top-level declarations by name, in line
// order. The citation check looks up one symbol per pointer; scanning the
// file for each pointer instead priced the test by citations times file
// lines.
func goDeclarations(path string, src []string) map[string][]int {
	goDeclarationsCacheMu.Lock()
	defer goDeclarationsCacheMu.Unlock()
	if index, ok := goDeclarationsCache[path]; ok {
		return index
	}
	index := map[string][]int{}
	for n, line := range src {
		if d := goDeclaration.FindStringSubmatch(line); d != nil {
			index[d[1]] = append(index[d[1]], n+1)
		}
	}
	goDeclarationsCache[path] = index
	return index
}

// A pointer that fits the file is a range, not the right one. Adding a
// function above the one a citation names leaves every number in bounds, so
// the citation silently starts naming different code and the control it
// documents reads as checked when nothing checked it: four citations here
// named wasInterrupted, exitCode, and isTerminal after `journaledEvent` and
// `journaledArgs` moved. A range therefore has to reach the declaration of
// the symbol it is written next to. The document's convention is to point at
// the declaration and its doc comment, so both the first line of the comment
// and the declaration line count.
func TestThreatModelGoPointersNameTheSymbol(t *testing.T) {
	root := moduleRoot(t)
	lines := fileLines(t, filepath.Join(root, "docs", "THREAT_MODEL.md"))
	qualified := qualifiedPointers(lines)
	targets := newPointerIndex(t, root)
	checked := 0
	for i, text := range lines {
		for _, m := range goSymbolPointer.FindAllStringSubmatch(text, -1) {
			symbol, span := citedIdentifier(m[1]), m[3]
			path := resolvePointer(t, m[2], qualified, targets)
			full := path[len(root)+1:]
			src := fileLines(t, path)
			declared := goDeclarations(path, src)[symbol]
			if len(declared) == 0 {
				continue // not a symbol of that file: the walk is best effort
			}
			spans, err := pointerRanges(span)
			if err != nil {
				t.Errorf("docs/THREAT_MODEL.md:%d: cites %s:%s: %v", i+1, full, span, err)
				continue
			}
			checked++
			if !spansReach(spans, src, declared) {
				t.Errorf("docs/THREAT_MODEL.md:%d: %s is cited as %s:%s, which reaches none of its declarations (%v)",
					i+1, symbol, full, span, declared)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no Go symbol pointer was found in docs/THREAT_MODEL.md; the walk is broken, not the document")
	}
}

// The document writes most citations in parentheses and many with a
// qualified name, and a pattern that matched neither form left those
// citations unchecked while their declarations moved.
func TestGoSymbolPointerForms(t *testing.T) {
	cases := []struct {
		text, ident, path, span string
	}{
		{"`journaledArgs`, `cmd/gauntlet/main.go:997-1003`", "journaledArgs", "cmd/gauntlet/main.go", "997-1003"},
		{"`fetch` `selfupdate.go:574`", "fetch", "selfupdate.go", "574"},
		{"`ParseAgentCmd` (`internal/agent/custom.go:502-520`)", "ParseAgentCmd", "internal/agent/custom.go", "502-520"},
		{"`Worktree.CommitScope` (`internal/gitx/worktree.go:703,707`)", "CommitScope", "internal/gitx/worktree.go", "703,707"},
		{"`runx.KillGroup`, `dsh.go:81`", "KillGroup", "dsh.go", "81"},
	}
	for _, tc := range cases {
		m := goSymbolPointer.FindStringSubmatch(tc.text)
		if m == nil {
			t.Errorf("goSymbolPointer does not match %s", tc.text)
			continue
		}
		if got := citedIdentifier(m[1]); got != tc.ident || m[2] != tc.path || m[3] != tc.span {
			t.Errorf("%s parsed as (%s, %s, %s), want (%s, %s, %s)", tc.text, got, m[2], m[3], tc.ident, tc.path, tc.span)
		}
	}
}

// spansReach reports whether any cited range reaches any of the declaration
// lines, counting the doc comment directly above a declaration as part of it.
func spansReach(spans []lineRange, src []string, declared []int) bool {
	for _, d := range declared {
		start := d
		for start > 1 && strings.HasPrefix(src[start-2], "//") {
			start--
		}
		for _, s := range spans {
			if s.first <= d && d <= s.last {
				return true
			}
			if s.first <= start && start <= s.last {
				return true
			}
		}
	}
	return false
}

// qualifiedPointers maps a file name to the one path the document spells with
// a directory. A bare name is ambiguous where two packages hold the same file
// name and the document qualifies both, so ambiguousNames says which one the
// bare name means. exec.go is that case for the agent-side file: the tables
// name internal/runner/exec.go for the child-process plumbing and spell the
// git one internal/gitx/exec.go wherever it points at git's own execs.
var ambiguousNames = map[string]string{
	"reload.go": "internal/selfupdate/reload.go",
	"main.go":   "cmd/gauntlet/main.go",
	"exec.go":   "internal/runner/exec.go",
}

func qualifiedPointers(lines []string) map[string]string {
	byName := map[string]map[string]bool{}
	for _, text := range lines {
		for _, m := range sourcePointer.FindAllStringSubmatch(text, -1) {
			if filepath.Dir(m[1]) == "." {
				continue
			}
			name := filepath.Base(m[1])
			if byName[name] == nil {
				byName[name] = map[string]bool{}
			}
			byName[name][m[1]] = true
		}
	}
	qualified := make(map[string]string, len(byName))
	for name, paths := range byName {
		if len(paths) == 1 {
			for p := range paths {
				qualified[name] = p
			}
			continue
		}
		if p, ok := ambiguousNames[name]; ok {
			qualified[name] = p
		}
	}
	return qualified
}

// pointerRange parses `N` or `N-M` into the two line numbers it names.
func pointerRange(span string) (int, int, error) {
	first, last, found := strings.Cut(span, "-")
	if !found {
		last = first
	}
	lo, err := strconv.Atoi(first)
	if err != nil || lo < 1 {
		return 0, 0, errBadPointer
	}
	hi, err := strconv.Atoi(last)
	if err != nil || hi < lo {
		return 0, 0, errBadPointer
	}
	return lo, hi, nil
}

type lineRange struct{ first, last int }

// pointerRanges splits a citation's comma-separated spans, so a pointer
// naming more than one range has all of them checked rather than the first.
func pointerRanges(span string) ([]lineRange, error) {
	var out []lineRange
	for part := range strings.SplitSeq(span, ",") {
		lo, hi, err := pointerRange(part)
		if err != nil {
			return nil, err
		}
		out = append(out, lineRange{lo, hi})
	}
	return out, nil
}

var errBadPointer = errors.New("line pointer is not a range of positive integers")

// resolvePointer turns a pointer's path into one file in the tree. The
// document writes a path the way the surrounding prose does, sometimes from
// the root and sometimes from a package directory (`prompt/discover.go`), so a
// path with a directory is matched on its tail; a bare file name is resolved
// through the qualified name the document gives it elsewhere, then by looking
// in the command, in every internal package, and at the root.
func resolvePointer(t *testing.T, name string, qualified map[string]string, targets *pointerIndex) string {
	t.Helper()
	found := targets.matches(name)
	if len(found) > 1 {
		// Two packages here each hold a reload.go, and the document writes
		// the selfupdate one qualified in the same table it abbreviates
		// elsewhere: the qualified spelling settles which one is meant.
		if spelled, ok := qualified[name]; ok {
			for _, path := range targets.matches(spelled) {
				if slices.Contains(found, path) {
					return path
				}
			}
		}
	}
	switch len(found) {
	case 1:
		return found[0]
	case 0:
		t.Fatalf("docs/THREAT_MODEL.md points at %s, which is in no package in the tree", name)
	default:
		t.Fatalf("docs/THREAT_MODEL.md points at %s and it names %d files: %v; spell one of them with its directory", name, len(found), found)
	}
	return ""
}

// pointerIndex indexes every file a pointer can name by path suffix, so a
// citation resolves in one map lookup instead of a scan over every target:
// a document path is either the relative path whole or a tail of it
// (`prompt/discover.go` matches `internal/prompt/discover.go`), so every
// suffix of every target is a key. Suffix collisions are kept in target
// order, the same order the scan returned them, so the ambiguous-name
// error above prints the same list.
type pointerIndex struct {
	bySuffix map[string][]string
}

func newPointerIndex(t *testing.T, root string) *pointerIndex {
	t.Helper()
	idx := &pointerIndex{bySuffix: map[string][]string{}}
	for _, path := range pointerTargets(t, root) {
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		for suffix := rel; suffix != ""; {
			idx.bySuffix[suffix] = append(idx.bySuffix[suffix], path)
			i := strings.IndexByte(suffix, '/')
			if i < 0 {
				break
			}
			suffix = suffix[i+1:]
		}
	}
	return idx
}

func (idx *pointerIndex) matches(name string) []string {
	return idx.bySuffix[filepath.ToSlash(name)]
}

// pointerTargets lists every file a pointer can name: the repository root, the
// command, the scripts directory, the workflows, and each internal package.
func pointerTargets(t *testing.T, root string) []string {
	t.Helper()
	dirs := []string{root, filepath.Join(root, "scripts"), filepath.Join(root, ".github", "workflows")}
	for _, parent := range []string{"internal", "cmd"} {
		dirs = append(dirs, filepath.Join(root, parent))
		entries, err := os.ReadDir(filepath.Join(root, parent))
		if err != nil {
			t.Fatal(err)
		}
		for _, ent := range entries {
			if ent.IsDir() {
				dirs = append(dirs, filepath.Join(root, parent, ent.Name()))
			}
		}
	}
	var paths []string
	for _, dir := range dirs {
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			paths = append(paths, filepath.Join(dir, f.Name()))
		}
	}
	return paths
}

// fileLinesCache memoizes fileLines by path: the citation tests below resolve
// the same target files (the Makefile, each workflow, each cited Go source)
// once per pointer, and re-opening and re-scanning them per citation priced
// the checks by citation count rather than by distinct file. The tree does
// not change under a running test binary, so the cache lives for the process.
var fileLinesCache = map[string][]string{}

func fileLines(t *testing.T, path string) []string {
	t.Helper()
	fileLinesCacheMu.Lock()
	defer fileLinesCacheMu.Unlock()
	if lines, ok := fileLinesCache[path]; ok {
		return lines
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	fileLinesCache[path] = lines
	return lines
}
