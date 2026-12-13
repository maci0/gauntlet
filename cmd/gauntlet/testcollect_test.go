// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// testCollectTagSets are the tag configurations the gates compile and
// test (make check, make verify, and the CI matrix each run all three).
var testCollectTagSets = [][]string{{"sqlite"}, {}, {"notoktop"}}

// collectContext is one build configuration a gate actually compiles
// test binaries in. The gates do not run one configuration: make
// test, test-pkg, and cover all build with -race and CGO_ENABLED=1
// (cover adds coverage, which changes no admission), while make
// bench builds the shipped configuration (CGO_ENABLED=0, no race)
// and still collects benchmarks. Admission differs between them by
// design: the race and cgo build tags are set in the gate contexts
// and unset in the bench context, so a file gated on !race or !cgo
// is admitted by the bench listing while no gate-run test binary
// collects its tests, and a file gated on race or cgo is the mirror
// image. Judging collection in one context therefore passes a file
// the gates never run; each declared name is judged against the
// contexts that execute its kind instead (tests and fuzz seeds in
// the gate contexts, benchmarks in the bench context).
type collectContext struct {
	name  string // named in a failure so the missing context is visible
	race  bool   // the race build tag is set (gate contexts); bench leaves it unset
	cgo   bool   // CGO_ENABLED=1 (gate contexts); bench pins it off
	bench bool   // this context collects benchmarks rather than tests
	goos  string
	arch  string
	tags  []string
}

// collectContexts is every configuration whose collection is checked
// for one tag set. The platforms are the (GOOS, GOARCH) pairs dist
// ships, read from the Makefile's PLATFORMS the way the release test
// reads them (releasePlatforms in makefile_test.go) by
// collectPlatformPairs, so a platform added there is judged here
// without a second list to keep in step. The pairs are: the gate
// contexts (race, cgo) and the bench
// context (plain) on the host platform, listed from the binaries
// built there, plus the same contexts on every other release
// platform, judged by the go tool's own file admission (`go list`
// on that platform), whose TestGoFiles are exactly what testmain
// generation collects from there. A foreign test binary cannot be
// listed on this host, so the admission side is the proof for the
// platforms the host is not.
func collectContexts(platforms [][2]string, tags []string) []collectContext {
	host := [2]string{runtime.GOOS, runtime.GOARCH}
	var contexts []collectContext
	for _, plain := range []collectContext{{name: "gate (race)", race: true, cgo: true}, {name: "bench", bench: true}} {
		c := plain
		c.goos, c.arch, c.tags = host[0], host[1], tags
		contexts = append(contexts, c)
	}
	for _, p := range platforms {
		if p == host {
			continue
		}
		for _, plain := range []collectContext{{name: "gate (race)", race: true, cgo: true}, {name: "bench", bench: true}} {
			c := plain
			c.goos, c.arch, c.tags = p[0], p[1], tags
			contexts = append(contexts, c)
		}
	}
	return contexts
}

// declaredTests is one test file's declared top-level entry points,
// keyed by the file's slash-separated path from the module root.
// Tests and fuzz targets are split from benchmarks: they run in
// different configurations (the race gate against the plain bench
// build), so a name collected in one proves nothing about the other.
type declaredTests struct {
	file      string
	tests     []string
	benchmark []string
}

// A test file no gate collects is a suite that reads red nowhere: the
// file compiles (or not), its tests never run, and the run that
// should have caught the gap passes over it in silence. `go test
// ./...` collects by package admission, so a file excluded by a
// build tag, a GOOS or GOARCH suffix, or a nested module joins that
// set with no line anywhere naming the loss, and RUN_TESTS refuses
// only a run where nothing matched at all. Following imports or file
// names proves a file was reached, not that its tests were
// collected, so the proof here is each runnable binary's own list in
// the exact configuration the gates build it (race and cgo for the
// test gates, plain for bench), plus the go tool's admission on the
// release platforms this host cannot exec. The list is the gate's
// own answer, with the detector's build tag set as the gates set
// it: a file admitted only without it (or only without cgo) names
// tests no executed binary lists, and that is the loss above, now
// reported with the contexts that were checked.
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
		d := declaredTests{file: rel}
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			switch {
			case isBenchmarkName(fn.Name.Name):
				d.benchmark = append(d.benchmark, fn.Name.Name)
			case isTestName(fn.Name.Name):
				d.tests = append(d.tests, fn.Name.Name)
			}
		}
		if len(d.tests) > 0 || len(d.benchmark) > 0 {
			declared = append(declared, d)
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

	// collected[context] holds every entry-point name a binary (or,
	// on a foreign platform, the admission) collects for a directory
	// in that context, across the tag sets. A name must be collected
	// in at least one context of its kind: a test in any gate
	// context, a benchmark in a bench context.
	collected := map[string]map[string]map[string]bool{} // ctx -> dir -> name
	add := func(ctxName, dir, name string) {
		if collected[ctxName] == nil {
			collected[ctxName] = map[string]map[string]bool{}
		}
		if collected[ctxName][dir] == nil {
			collected[ctxName][dir] = map[string]bool{}
		}
		collected[ctxName][dir][name] = true
	}
	has := func(ctxName, dir, name string) bool {
		return collected[ctxName][dir][name]
	}

	platforms := collectPlatformPairs(t, root)
	var contexts []collectContext
	for _, tags := range testCollectTagSets {
		contexts = append(contexts, collectContexts(platforms, tags)...)
	}
	for _, c := range contexts {
		key := c.key()
		data, err := collectInContext(ctx, t, root, c, declared)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		for _, n := range data {
			add(key, n.dir, n.test)
		}
	}

	// A declared entry point no context of its kind collects runs
	// nowhere. A sub-benchmark is listed by its parent alone and a
	// fuzz seed run lists the fuzz target, so the parent name is the
	// collected unit. The contexts checked are named, so the loss
	// reads as the configuration that drops it rather than a bare
	// file list.
	gateCtxs, benchCtxs := contextKeys(contexts)
	for _, d := range declared {
		dir := filepath.ToSlash(filepath.Dir(d.file))
		for _, name := range d.tests {
			if !slices.ContainsFunc(gateCtxs, func(k string) bool { return has(k, dir, name) }) {
				t.Errorf("%s: %s is declared but no gate-run test binary collects it (gate contexts checked: %s), so it runs nowhere", d.file, name, strings.Join(gateCtxs, ", "))
			}
		}
		for _, name := range d.benchmark {
			if !slices.ContainsFunc(benchCtxs, func(k string) bool { return has(k, dir, name) }) {
				t.Errorf("%s: %s is declared but no bench binary collects it (bench contexts checked: %s), so make bench never runs it", d.file, name, strings.Join(benchCtxs, ", "))
			}
		}
	}
}

// contextKeys splits context keys by kind, deduplicated: the error
// reports name the contexts that were checked, so a missing name
// explains which build drops it.
func contextKeys(contexts []collectContext) (gate, bench []string) {
	seen := map[string]bool{}
	for _, c := range contexts {
		k := c.key()
		if seen[k] {
			continue
		}
		seen[k] = true
		if c.bench {
			bench = append(bench, k)
		} else {
			gate = append(gate, k)
		}
	}
	return gate, bench
}

// key names one collection context: kind, platform, and tag set, so
// a failure line carries the configuration that dropped the name.
func (c collectContext) key() string {
	kind := "gate"
	if c.bench {
		kind = "bench"
	}
	tags := "-tags="
	if len(c.tags) > 0 {
		tags = "-tags=" + strings.Join(c.tags, ",")
	}
	return kind + " " + c.goos + "/" + c.arch + " " + tags
}

// collectInContext returns the entry-point names collected in one
// context, as listedTest values keyed by package directory. On the
// host platform it lists the binaries the gates build (go test -list
// under the context's race/cgo settings); on a foreign platform it
// reads the go tool's admission, whose TestGoFiles and XTestGoFiles
// are exactly what testmain generation collects from there.
func collectInContext(ctx context.Context, t *testing.T, root string, c collectContext, declared []declaredTests) ([]listedTest, error) {
	t.Helper()
	if c.goos == runtime.GOOS && c.arch == runtime.GOARCH {
		return listTests(ctx, t, root, c)
	}
	return admittedTests(ctx, t, root, c, declared)
}

// isTestName reports whether name is a test or fuzz entry point the
// testing package collects: TestXxx (a following upper-case rune,
// digit, or underscore, so a helper named Testdata stays out) and
// FuzzXxx. TestMain is the harness itself: testmain generation uses
// it but `-list` never prints it, so it is excluded here and its
// reach is proved by the listed names it wrapped. Benchmarks are
// judged in the bench context only (isBenchmarkName), because the
// gates that collect them build differently from the gates that
// collect tests.
func isTestName(name string) bool {
	if name == "TestMain" {
		return false
	}
	for _, p := range []string{"Test", "Fuzz"} {
		if strings.HasPrefix(name, p) && len(name) > len(p) {
			c := name[len(p)]
			if ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') || c == '_' {
				return true
			}
		}
	}
	return false
}

// isBenchmarkName reports whether name is a benchmark entry point
// (BenchmarkXxx, with the same following-rune rule as isTestName).
func isBenchmarkName(name string) bool {
	const p = "Benchmark"
	if !strings.HasPrefix(name, p) || len(name) <= len(p) {
		return false
	}
	c := name[len(p)]
	return ('A' <= c && c <= 'Z') || ('0' <= c && c <= '9') || c == '_'
}

// collectPlatformPairs reads the Makefile's PLATFORMS release pairs
// (releasePlatforms, makefile_test.go) into the (GOOS, GOARCH) form
// the contexts carry. A pair that does not split is a Makefile the
// release test already refuses; naming it here too keeps this check
// from judging a platform list of one.
func collectPlatformPairs(t *testing.T, root string) [][2]string {
	t.Helper()
	pairs := releasePlatforms(readRepoFile(t, filepath.Join(root, "Makefile")))
	if len(pairs) == 0 {
		t.Fatal("Makefile names no PLATFORMS, so no release platform is judged here")
	}
	out := make([][2]string, 0, len(pairs))
	for _, pair := range pairs {
		goos, arch, ok := strings.Cut(pair, "/")
		if !ok || goos == "" || arch == "" {
			t.Fatalf("Makefile PLATFORMS entry %q is not a GOOS/GOARCH pair", pair)
		}
		out = append(out, [2]string{goos, arch})
	}
	return out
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

// listTests runs `go test -json -list` in one context and returns the
// entry-point names each package binary collects there. Listing
// compiles the test binaries and runs none of their tests, so this
// stays a fraction of the suite it guards; `-count=1` is not needed
// because a listing is computed from the binary, never served from a
// stored pass. The flags are the context's own: the gate contexts
// build with -race and CGO_ENABLED=1 exactly as make test does (so a
// file gated on !race or !cgo lists nowhere the gates run), and the
// bench context builds plain exactly as make bench does. Every test
// binary the gates run goes through one of the two shapes, so the
// listing names what admission collected in the build that runs.
func listTests(ctx context.Context, t *testing.T, root string, c collectContext) ([]listedTest, error) {
	t.Helper()
	module := modulePath(t, root)
	args := []string{"test", "-json"}
	if len(c.tags) > 0 {
		args = append(args, "-tags", strings.Join(c.tags, ","))
	}
	if c.race {
		args = append(args, "-race")
	}
	pattern := "[A-Za-z]"
	if c.bench {
		// The go tool collects BenchmarkXxx for any following rune the
		// testing package accepts (upper, digit, underscore), so the
		// listing pattern must name that class, not [A-Za-z] alone:
		// Benchmark1Foo and Benchmark_Foo run under `go test -bench`
		// and under make bench's '.' pattern, but a [A-Za-z]-only
		// listing never names them, so this check would refuse a
		// runnable benchmark as never collected.
		pattern = "Benchmark"
	}
	args = append(args, "-list", pattern, "./...")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = collectListEnv(c)
	// Stream the JSON events instead of buffering the whole listing:
	// Output held every package's events at once only to walk them
	// line by line.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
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
			// A truncated or corrupt event stream is not an empty
			// listing: swallowing the error would judge the names
			// collected so far and pass a benchmark or test the
			// tail of the stream never named (or fail it as never
			// collected when the loss was the tool's). Refuse the
			// run whole when Wait below does not already fail it.
			return nil, fmt.Errorf("decode test listing: %w", err)
		}
		if ev.Action == "fail" {
			failed = append(failed, ev.Package)
		}
		if name := strings.TrimSpace(ev.Output); isTestName(name) || isBenchmarkName(name) {
			// Keep only the kind this context collects: a bench
			// listing names benchmarks, a gate listing tests
			// and fuzz targets. The other kind is judged in
			// its own context.
			if c.bench == isBenchmarkName(name) {
				dir := strings.TrimPrefix(ev.Package, module)
				dir = strings.TrimPrefix(dir, "/")
				if dir == "" {
					dir = "."
				}
				tests = append(tests, listedTest{dir, name})
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, &collectError{msg: err.Error(), failed: failed, stderr: string(ee.Stderr)}
		}
		return nil, err
	}
	return tests, nil
}

type collectError struct {
	msg    string
	failed []string
	stderr string
}

func (e *collectError) Error() string {
	if len(e.failed) > 0 {
		return e.msg + " (failed packages " + strings.Join(e.failed, ", ") + ")\n" + e.stderr
	}
	return e.msg + "\n" + e.stderr
}

// admittedTests is the set of entry points the go tool admits for one
// foreign context, from `go list`: TestGoFiles plus XTestGoFiles per
// package are exactly the files testmain generation collects tests
// from on that platform under those tags and build settings. Cross
// listing is impossible (the binary it builds does not exec on this
// host), so admission on the exact (GOOS, GOARCH, tags, race, cgo)
// the gates build for is the proof there. The race tag rides in
// -tags: `go list -race` sets it too, but judging admission by the
// tag the context carries keeps the file set the testmain generation
// sees stated in the same spelling the gates pass.
func admittedTests(ctx context.Context, t *testing.T, root string, c collectContext, declared []declaredTests) ([]listedTest, error) {
	t.Helper()
	args := []string{"list", "-json"}
	tags := append([]string{}, c.tags...)
	if c.race {
		tags = append(tags, "race")
	}
	if len(tags) > 0 {
		args = append(args, "-tags", strings.Join(tags, ","))
	}
	args = append(args, "./...")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	cmd.Env = collectListEnv(c)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, &collectError{msg: err.Error(), stderr: string(ee.Stderr)}
		}
		return nil, err
	}
	admitted := map[string]bool{}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for dec.More() {
		var p struct {
			Dir          string
			TestGoFiles  []string
			XTestGoFiles []string
		}
		if err := dec.Decode(&p); err != nil {
			return nil, err
		}
		for _, name := range append(p.TestGoFiles, p.XTestGoFiles...) {
			rel, err := filepath.Rel(root, filepath.Join(p.Dir, name))
			if err != nil {
				continue
			}
			admitted[filepath.ToSlash(rel)] = true
		}
	}
	var tests []listedTest
	for _, d := range declared {
		if !admitted[d.file] {
			continue
		}
		dir := filepath.ToSlash(filepath.Dir(d.file))
		if c.bench {
			for _, name := range d.benchmark {
				tests = append(tests, listedTest{dir, name})
			}
		} else {
			for _, name := range d.tests {
				tests = append(tests, listedTest{dir, name})
			}
		}
	}
	return tests, nil
}

// collectListEnv is the environment the listing and admission
// commands run under: the configuration the Makefile pins for every
// other go command (the module graph verified, no ambient workspace
// or toolchain download, shipped instruction-set level), with the
// context's own GOOS/GOARCH and CGO setting. GOOS and GOARCH are set
// together, because a file named for one architecture is admitted
// on the other platform's list when only GOOS is judged. CGO is the
// context's: the gate contexts build with it on, as make test does,
// and the bench context with it off, as make bench does, so
// admission here names what the gates' own builds admit rather than
// a third configuration no gate runs. A build constraint naming cgo
// or race therefore changes admission between the contexts exactly
// as it does between the gates.
func collectListEnv(c collectContext) []string {
	env := []string{}
	for _, e := range os.Environ() {
		key, _, _ := strings.Cut(e, "=")
		switch key {
		case "GOFLAGS", "GOWORK", "GOTOOLCHAIN", "GOENV", "GOOS", "GOARCH",
			"GOAMD64", "GOARM64", "GOEXPERIMENT", "GOFIPS140", "CGO_ENABLED",
			"GOPROXY", "GOSUMDB", "GOPRIVATE", "GONOPROXY", "GONOSUMDB", "GOINSECURE", "GOVCS":
			continue
		}
		env = append(env, e)
	}
	cgo := "0"
	if c.cgo {
		cgo = "1"
	}
	return append(env,
		"GOFLAGS=-mod=readonly", "GOWORK=off", "GOTOOLCHAIN=local", "GOENV=off",
		"GOOS="+c.goos, "GOARCH="+c.arch, "GOAMD64=v1", "GOARM64=v8.0", "GOEXPERIMENT=", "GOFIPS140=off",
		"CGO_ENABLED="+cgo,
		"GOPROXY=https://proxy.golang.org", "GOSUMDB=sum.golang.org",
		"GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOINSECURE=", "GOVCS=*:off",
	)
}
