// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// testCollectTagSets are the tag configurations the gates compile and
// test (make check, make verify, and the CI matrix each run all three).
var testCollectTagSets = [][]string{{"sqlite"}, {}, {"notoktop"}}

// declaredTests is one test file's declared top-level tests, keyed by the
// file's slash-separated path from the module root.
type declaredTests struct {
	file  string
	names []string
}

// A test file no gate collects is a suite that reads red nowhere: the
// file compiles (or not), its tests never run, and the run that should
// have caught the gap passes over it in silence. `go test ./...` collects
// by package admission, so a file excluded by a build tag, a GOOS suffix,
// or a nested module joins that set with no line anywhere naming the
// loss, and RUN_TESTS refuses only a run where nothing matched at all.
// Following imports or file names proves a file was reached, not that
// its tests were collected, so the proof here is each runnable binary's
// own list: under the host GOOS, `go test -list` in every tag set the
// gates run; under the other release GOOS, admission by the go tool's
// own `go list`, whose TestGoFiles are exactly what its testmain
// generation collects tests from there (a foreign test binary cannot be
// listed here, and on the macOS gate the darwin leg is the listed one
// and linux takes the admission side instead).
func TestEveryDeclaredTestIsCollected(t *testing.T) {
	root := moduleRoot(t)
	fset := token.NewFileSet()
	var declared []declaredTests
	err := walkGoFiles(root, func(rel, path string) error {
		if !strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		var names []string
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			if isTestName(fn.Name.Name) {
				names = append(names, fn.Name.Name)
			}
		}
		if len(names) > 0 {
			declared = append(declared, declaredTests{rel, names})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(declared) == 0 {
		t.Fatal("no test files found; the walk that feeds this check ran past the tree")
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()

	// collected[dir] holds every test name a gate-run binary lists for
	// that package, across the tag sets and the release GOOS.
	collected := map[string]map[string]bool{}
	add := func(dir, name string) {
		if collected[dir] == nil {
			collected[dir] = map[string]bool{}
		}
		collected[dir][name] = true
	}
	hostGOOS := runtime.GOOS
	otherGOOS := otherReleaseGOOS(hostGOOS)

	for _, tags := range testCollectTagSets {
		for _, name := range listTests(ctx, t, root, tags) {
			add(name.dir, name.test)
		}
		// Admission on the other release GOOS: the go tool's own file
		// list for that GOOS under these tags.
		for _, f := range admittedFiles(ctx, t, root, otherGOOS, tags) {
			for _, d := range declared {
				if d.file == f {
					for _, name := range d.names {
						add(filepath.ToSlash(filepath.Dir(f)), name)
					}
				}
			}
		}
	}

	// A declared test no collected list names runs nowhere. A
	// sub-benchmark is listed by its parent alone and a fuzz seed run
	// lists the fuzz target, so the parent name is the collected unit.
	// Admission is judged per file as well: a file every context
	// excludes names its tests nowhere, and the per-name report below
	// already says so, file by file.
	for _, d := range declared {
		dir := filepath.ToSlash(filepath.Dir(d.file))
		for _, name := range d.names {
			if !collected[dir][name] {
				t.Errorf("%s: %s is declared but no gate-run test binary collects it under the host build or the %s admission, so it runs nowhere", d.file, name, otherGOOS)
			}
		}
	}
}

// isTestName reports whether name is a test, fuzz, or benchmark entry
// point the testing package collects: TestXxx (a following upper-case
// rune, digit, or underscore, so a helper named Testdata stays out),
// FuzzXxx, and BenchmarkXxx. TestMain is the harness itself: testmain
// generation uses it but `-list` never prints it, so it is excluded here
// and its reach is proved by the listed names it wrapped.
func isTestName(name string) bool {
	if name == "TestMain" {
		return false
	}
	for _, p := range []string{"Test", "Fuzz", "Benchmark"} {
		if strings.HasPrefix(name, p) && len(name) > len(p) {
			c := name[len(p)]
			if ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') || c == '_' {
				return true
			}
		}
	}
	return false
}

func otherReleaseGOOS(host string) string {
	if host == "darwin" {
		return "linux"
	}
	return "darwin"
}

func modulePath(t *testing.T, root string) string {
	t.Helper()
	for line := range strings.SplitSeq(readRepoFile(t, filepath.Join(root, "go.mod")), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(v)
		}
	}
	t.Fatal("go.mod names no module")
	return ""
}

type listedTest struct {
	dir, test string
}

// listTests runs `go test -json -list` over the whole tree under one tag
// set and returns the test names each package binary collects. Listing
// compiles the test binaries and runs none of their tests, so this stays
// a fraction of the suite it guards; `-count=1` is not needed because a
// listing is computed from the binary, never served from a stored pass.
// The race detector and coverage flags a gate adds change no name in the
// list, so they are left off: the list names what admission collected,
// which is the property under test.
func listTests(ctx context.Context, t *testing.T, root string, tags []string) []listedTest {
	t.Helper()
	module := modulePath(t, root)
	args := []string{"test", "-json"}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	args = append(args, "-list", "[A-Za-z]", "./...")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = collectListEnv(runtime.GOOS)
	// Stream the JSON events instead of buffering the whole listing: Output
	// held every package's events at once only to walk them line by line.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("go test -list %v: %v", tags, err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("go test -list %v: %v", tags, err)
	}
	var failed []string
	var tests []listedTest
	dec := json.NewDecoder(stdout)
	for dec.More() {
		var ev struct {
			Package string
			Action  string
			Output  string
		}
		if err := dec.Decode(&ev); err != nil {
			break
		}
		if ev.Action == "fail" {
			failed = append(failed, ev.Package)
		}
		if name := strings.TrimSpace(ev.Output); isTestName(name) {
			dir := strings.TrimPrefix(ev.Package, module)
			dir = strings.TrimPrefix(dir, "/")
			if dir == "" {
				dir = "."
			}
			tests = append(tests, listedTest{dir, name})
		}
	}
	if err := cmd.Wait(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go test -list %v: %v (failed packages %s)\n%s", tags, err, strings.Join(failed, ", "), ee.Stderr)
		}
		t.Fatalf("go test -list %v: %v", tags, err)
	}
	return tests
}

// admittedFiles is the set of test files the go tool admits for one GOOS
// under one tag set, from `go list`: TestGoFiles plus XTestGoFiles per
// package are exactly the files testmain generation collects tests from
// on that GOOS. Cross listing is impossible (the binary it builds does
// not exec on this host), and no _test.go file name here carries an
// architecture suffix, so admission is judged on GOOS alone.
func admittedFiles(ctx context.Context, t *testing.T, root, goos string, tags []string) []string {
	t.Helper()
	args := []string{"list", "-json"}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	args = append(args, "./...")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = collectListEnv(goos)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("go list (GOOS=%s tags=%v): %v\n%s", goos, tags, err, ee.Stderr)
		}
		t.Fatalf("go list (GOOS=%s tags=%v): %v", goos, tags, err)
	}
	var files []string
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for dec.More() {
		var p struct {
			Dir          string
			TestGoFiles  []string
			XTestGoFiles []string
		}
		if err := dec.Decode(&p); err != nil {
			t.Fatalf("go list (GOOS=%s): %v", goos, err)
		}
		for _, name := range append(p.TestGoFiles, p.XTestGoFiles...) {
			rel, err := filepath.Rel(root, filepath.Join(p.Dir, name))
			if err != nil {
				continue
			}
			files = append(files, filepath.ToSlash(rel))
		}
	}
	return files
}

// collectListEnv is the environment the listing and admission commands
// run under: the configuration the Makefile pins for every other go
// command (the module graph verified, no ambient workspace or toolchain
// download, shipped instruction-set level), with GOOS set to the release
// platform being judged and CGO off so no cross C toolchain is needed. A
// build constraint naming cgo would change admission between this env
// and a gate's; none in this tree's test files does, and the engine that
// would notice is the host listing, which runs the same env the gates'
// binaries are built to admit by.
func collectListEnv(goos string) []string {
	env := []string{}
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		switch key {
		case "GOFLAGS", "GOWORK", "GOTOOLCHAIN", "GOENV", "GOOS", "GOARCH",
			"GOAMD64", "GOARM64", "GOEXPERIMENT", "GOFIPS140", "CGO_ENABLED",
			"GOPROXY", "GOSUMDB", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOINSECURE":
			continue
		}
		env = append(env, e)
	}
	return append(env,
		"GOFLAGS=-mod=readonly", "GOWORK=off", "GOTOOLCHAIN=local", "GOENV=off",
		"GOOS="+goos, "GOAMD64=v1", "GOARM64=v8.0", "GOEXPERIMENT=", "GOFIPS140=off",
		"CGO_ENABLED=0",
		"GOPROXY=https://proxy.golang.org,direct", "GOSUMDB=sum.golang.org",
		"GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOINSECURE=",
	)
}
