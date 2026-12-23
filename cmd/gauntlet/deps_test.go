// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/sbom"
)

// goCmdTimeout bounds every `go` subprocess the dependency tests run. Two of
// them reach the network (`go mod download`, and the `go list` that asks for a
// module's directory), and on a machine that cannot answer one waits out its
// own retry schedule rather than failing: the package then sits in a wedged
// state until the whole binary is killed, and the failure it eventually
// reports is a timeout rather than the thing that broke. A slow toolchain on a
// cold cache is not slow enough to need minutes, so the bound is far above a
// healthy run and far below a hang.
const goCmdTimeout = 5 * time.Minute

// goCmd starts one `go` command in dir under a deadline, so a toolchain that
// stops answering fails the test that asked for it instead of stalling every
// test queued behind it. The instruction-set level is pinned to the shipped
// one (GOAMD64=v1, GOARM64=v8.0, as the Makefile pins): an ambient
// `go env -w GOAMD64=v3` or inherited GOEXPERIMENT=simd must not compile
// these probes for a level the shipped binary never runs, or a figure read
// beside them compares across levels. GOENV=off (as in restorerecipe_test.go)
// closes the file half the same way; it is set here, at the one helper every
// goCmd call goes through, rather than per call site, so a later call cannot
// quietly drop it. linkedModules appends its GOOS/GOARCH onto cmd.Env
// rather than replacing it, so the pin survives that call too.
func goCmd(t *testing.T, dir string, args ...string) *exec.Cmd {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), goCmdTimeout)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Env = append(os.Environ(),
		"GOENV=off",
		"GOAMD64=v1",
		"GOARM64=v8.0",
		"GOEXPERIMENT=",
	)
	return cmd
}

// Direct modules in go.mod are the supply-chain surface this repository
// chose. An unused one still downloads, still hashes, and still sits in the
// module graph; dropping it is the fix, and this test is how a leftover is
// found before it ships. Test files do not count: a module imported only
// from _test.go is a test dependency listed as production.
func TestDirectModulesAreImported(t *testing.T) {
	root := moduleRoot(t)
	direct := directModules(t, root)
	if len(direct) == 0 {
		t.Fatal("go.mod listed no direct modules")
	}
	used := importedModules(t, root, direct)
	for _, path := range direct {
		if !used[path] {
			t.Errorf("go.mod requires %s, but no non-test .go file imports it; remove the unused module", path)
		}
	}
}

// directModuleSites is the "Contained by" column in docs/DESIGN.md. A new
// direct module must appear here with the packages allowed to import it;
// an import outside those prefixes is the coupling that column exists to
// prevent.
var directModuleSites = map[string][]string{
	"github.com/charmbracelet/bubbletea": {"internal/ui/"},
	"github.com/charmbracelet/lipgloss":  {"internal/ui/"},
	"github.com/muesli/termenv":          {"internal/ui/"},
	"github.com/maci0/toktop":            {"cmd/gauntlet/", "internal/runner/"},
	"github.com/rivo/uniseg":             {"cmd/gauntlet/", "internal/ui/", "internal/report/", "internal/normalize/"},
	"golang.org/x/text":                  {"internal/agent/", "internal/evidence/", "internal/fuzzy/", "internal/gitx/", "internal/journal/", "internal/prompt/", "internal/runner/"},
	"golang.org/x/sys":                   {"internal/runner/", "internal/termbg/"},
	"golang.org/x/term":                  {"cmd/gauntlet/"},
}

// TestDirectModuleImportSites fails when a direct module is imported from
// a package docs/DESIGN.md does not allow, when a new direct module has no
// containment entry, or when an entry outlives the require. toktop is
// extra-constrained: every import site must carry a notoktop build tag, or
// `-tags notoktop` would not drop it.
func TestDirectModuleImportSites(t *testing.T) {
	root := moduleRoot(t)
	direct := directModules(t, root)
	for _, path := range direct {
		if _, ok := directModuleSites[path]; !ok {
			t.Errorf("go.mod requires %s, but directModuleSites has no allowed import prefixes; add the docs/DESIGN.md containment", path)
		}
	}
	for path := range directModuleSites {
		if !slices.Contains(direct, path) {
			t.Errorf("directModuleSites lists %s, which is not a direct module; drop the stale entry", path)
		}
	}

	// Every allowed prefix, and whether a file took it. Without the second
	// half a prefix nothing imports is a containment claim DESIGN.md never
	// had, which is how a package that stopped using a module keeps its name
	// in the table.
	used := make(map[string]map[string]bool, len(directModuleSites))
	err := walkGoFiles(root, func(rel, path string) error {
		body := readRepoFile(t, path)
		for _, imp := range cachedImportPaths(t, path) {
			for mod, prefixes := range directModuleSites {
				if imp != mod && !strings.HasPrefix(imp, mod+"/") {
					continue
				}
				ok := false
				for _, p := range prefixes {
					if strings.HasPrefix(rel, p) {
						ok = true
						if used[mod] == nil {
							used[mod] = make(map[string]bool, len(prefixes))
						}
						used[mod][p] = true
						break
					}
				}
				if !ok {
					t.Errorf("%s imports %s; docs/DESIGN.md allows that module in %s", rel, mod, strings.Join(prefixes, ", "))
				}
				if mod == "github.com/maci0/toktop" && !fileHasBuildTag(body, "notoktop") {
					t.Errorf("%s imports toktop without a notoktop build tag; -tags notoktop would not drop it", rel)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for mod, prefixes := range directModuleSites {
		for _, p := range prefixes {
			if !used[mod][p] {
				t.Errorf("docs/DESIGN.md allows %s in %s, but no file imports it there; drop the stale prefix", mod, p)
			}
		}
	}
}

// An allowed prefix nothing imports is the other direction of the same
// table: it widens the containment a reviewer reads without widening the
// imports that exist, so the document and the map agree on paper while the
// module can reach a package the claim does not mention. Every prefix must
// be earned by an import, or dropped.
func TestDirectModuleSitePrefixesAreImported(t *testing.T) {
	root := moduleRoot(t)
	mods := make([]string, 0, len(directModuleSites))
	for mod := range directModuleSites {
		mods = append(mods, mod)
	}
	dirs := importedDirsByModule(t, root, mods)

	for mod, prefixes := range directModuleSites {
		for _, prefix := range prefixes {
			// The prefixes are spelled as import-site path prefixes, with
			// the trailing slash a package directory carries; an import
			// directory is the same path without one.
			pkg := strings.TrimSuffix(prefix, "/")
			used := false
			for _, dir := range dirs[mod] {
				if dir == pkg || strings.HasPrefix(dir, pkg+"/") {
					used = true
					break
				}
			}
			if !used {
				t.Errorf("directModuleSites allows %s in %s, but no package under it imports the module; drop the prefix", mod, prefix)
			}
		}
	}
}

// importedDirsByModule maps each module to the directories that import it,
// a package's import and a test file's both counting: the containment a
// module is held to covers everything the tree compiles under it.
func importedDirsByModule(t *testing.T, root string, modules []string) map[string][]string {
	t.Helper()
	dirs := make(map[string][]string, len(modules))
	err := walkGoFiles(root, func(rel, path string) error {
		dir := filepath.ToSlash(filepath.Dir(rel))
		for _, imp := range cachedImportPaths(t, path) {
			for _, mod := range modules {
				if imp == mod || strings.HasPrefix(imp, mod+"/") {
					dirs[mod] = append(dirs[mod], dir)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

// A direct module pinned to a pseudo-version is an unpublished commit in
// the production graph. Transitives inherit whatever their parents asked
// for; the modules this repository chose must be tagged releases.
func TestDirectModulesAreTagged(t *testing.T) {
	root := moduleRoot(t)
	reqs := directReqs(t, root)
	if len(reqs) == 0 {
		t.Fatal("go.mod listed no direct modules")
	}
	for _, r := range reqs {
		if pseudoVersion.MatchString(r.version) {
			t.Errorf("go.mod requires %s %s, a pseudo-version; pin a tagged release", r.path, r.version)
		}
	}
}

// docs/DESIGN.md says every linked module is MIT or BSD-3-Clause. The
// modules this repository chose are one half of that claim, but the graph
// they drag in is the other half, and an unnamed transitive is an
// unaudited one: the LICENSE files of everything a release links into are
// what the claim is checked against, before a require lands and again on
// every version bump.
func TestLinkedModuleLicenses(t *testing.T) {
	root := moduleRoot(t)
	mods := shippedModules(t, root)
	dirs := moduleDirs(t, root, moduleReqs(mods))
	for _, mod := range mods {
		dir := dirs[mod]
		if dir == "" {
			t.Errorf("%s: go list -m did not report a module directory", mod)
			continue
		}
		body := readLicense(t, dir, mod)
		switch kind := licenseKind(body); kind {
		case "MIT", "BSD-3-Clause":
		default:
			t.Errorf("%s license is %s, not MIT or BSD-3-Clause; docs/DESIGN.md requires a check before adoption", mod, kind)
		}
	}
}

// docs/DESIGN.md inventories what a release ships. A module that links into
// a shipped build and is named nowhere is an anonymous addition to the
// binary, and a row left behind after a dependency leaves is a claim about
// the supply chain that is no longer true. Both directions are checked
// against the table itself, so an edit has to keep the whole surface honest.
func TestDesignDocumentsLinkedModules(t *testing.T) {
	root := moduleRoot(t)
	design := readRepoFile(t, filepath.Join(root, "docs", "DESIGN.md"))
	documented := designModules(design)

	shipped := shippedModules(t, root)
	for _, mod := range shipped {
		if !documented[designModuleName(mod)] {
			t.Errorf("docs/DESIGN.md does not name %s, which links into a shipped build; the dependency inventory is the record of what ships", mod)
		}
	}

	direct := make(map[string]bool)
	for _, path := range directModules(t, root) {
		direct[designModuleName(path)] = true
	}
	shippedNames := make(map[string]bool, len(shipped))
	for _, mod := range shipped {
		shippedNames[designModuleName(mod)] = true
	}
	for name := range documented {
		if !direct[name] && !shippedNames[name] {
			t.Errorf("docs/DESIGN.md names %s, which no shipped build links; drop the stale row", name)
		}
	}
}

// shipTagSets are the build-tag configurations a release ships, in the order
// the Makefile documents them. A module linked by only some of them still
// ships, so the inventory is the union: a release covers all three.
var shipTagSets = []string{"sqlite", "", "notoktop"}

// shipTargets are the platforms a release ships, matching the assets the
// dist target publishes. The module graph is resolved per target: a
// transitive only the darwin build links (`ncruces/go-strftime`, reached
// through `modernc.org/libc`) is still in a binary that ships, so the
// inventory unions the targets instead of reporting what the host resolves.
// Without this, the same commit passes on Linux and fails on macOS, and a row
// added for the darwin build reads as stale on Linux.
var shipTargets = []struct {
	goos   string
	goarch string
}{
	{"linux", "amd64"},
	{"linux", "arm64"},
	{"darwin", "amd64"},
	{"darwin", "arm64"},
}

const mainModule = "github.com/maci0/gauntlet"

// shippedModulesCache holds the union the tests below share. Each test asks
// for the same union over the same tree, and the ask is twelve `go list`
// subprocesses that answer identically within a run, so the second caller
// would pay the toolchain again for an answer nothing changed. Keyed by
// root so a test in a different tree never reads another tree's graph.
// Guarded by its mutex: the pin-regexp maps beside it are written from
// concurrent helpers, and a map read/write pair without a lock is a data
// race (and, for maps, a fatal concurrent-access crash) even when tests
// themselves stay sequential.
var shippedModulesCache = struct {
	sync.Mutex
	m map[string][]string
}{m: map[string][]string{}}

// shippedModules returns every third-party module whose packages link into a
// build under any shipped tag set, on any shipped platform. go.mod lists more
// than this: the modules it requires to resolve the graph but no binary
// imports. The difference is the point, since the linked set is what a
// consumer's binary contains.
func shippedModules(t *testing.T, root string) []string {
	t.Helper()
	shippedModulesCache.Lock()
	if mods, ok := shippedModulesCache.m[root]; ok {
		shippedModulesCache.Unlock()
		return mods
	}
	shippedModulesCache.Unlock()
	// One `go list` per tag set and target (twelve); run them with bounded
	// parallelism: the probes are independent reads and the toolchain pays
	// the same module-graph resolution in each, so sequential runs wait
	// on twelve startups where four lanes wait on three. Each worker
	// writes one slot, so the merge needs no lock, and the per-call
	// contexts (goCmd) already bound each subprocess.
	type query struct{ tags, goos, goarch string }
	var queries []query
	for _, tags := range shipTagSets {
		for _, target := range shipTargets {
			queries = append(queries, query{tags, target.goos, target.goarch})
		}
	}
	perQuery := make([][]string, len(queries))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, q := range queries {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			perQuery[i] = linkedModules(t, root, q.tags, q.goos, q.goarch)
		})
	}
	wg.Wait()
	seen := make(map[string]bool)
	for _, mods := range perQuery {
		for _, mod := range mods {
			seen[mod] = true
		}
	}
	mods := slices.Sorted(maps.Keys(seen))
	if len(mods) == 0 {
		t.Fatal("no module links into any shipped build")
	}
	shippedModulesCache.Lock()
	shippedModulesCache.m[root] = mods
	shippedModulesCache.Unlock()
	return mods
}

// linkedModules reports the modules of the packages the build imports under
// the given build tags for the given platform, the main module excluded. An
// empty tag set is the TAGS= build, and -tags= says so as explicitly as an
// empty string.
func linkedModules(t *testing.T, root, tags, goos, goarch string) []string {
	t.Helper()
	cmd := goCmd(t, root, "list", "-tags="+tags, "-deps", "-f", "{{if .Module}}{{.Module.Path}}{{end}}", "./...")
	cmd.Dir = root
	// GOOS/GOARCH are the target, not the host: the release is cross-compiled
	// with CGO_ENABLED=0, and `go list` resolves the imports that build sees.
	cmd.Env = append(cmd.Env, "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -tags=%s -deps for %s/%s: %v", tags, goos, goarch, err)
	}
	seen := make(map[string]bool)
	var mods []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		mod := strings.TrimSpace(line)
		if mod == "" || mod == mainModule || seen[mod] {
			continue
		}
		seen[mod] = true
		mods = append(mods, mod)
	}
	slices.Sort(mods)
	return mods
}

func moduleReqs(paths []string) []moduleReq {
	out := make([]moduleReq, len(paths))
	for i, path := range paths {
		out[i] = moduleReq{path: path}
	}
	return out
}

// designModuleName is how docs/DESIGN.md writes a module path: the GitHub
// host is noise in a table of module names, and the golang.org and
// modernc.org paths are the module identity, not a prefix over it.
func designModuleName(mod string) string {
	return strings.TrimPrefix(mod, "github.com/")
}

// designModules returns the module column of the External dependencies
// tables. The section is delimited so the other tables in the document, which
// name packages and not modules, are not read as dependency rows.
func designModules(design string) map[string]bool {
	mods := make(map[string]bool)
	inSection := false
	for raw := range strings.SplitSeq(design, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "## "):
			inSection = line == "## External dependencies"
		case !inSection, !strings.HasPrefix(line, "|"):
			continue
		}
		// The leading pipe is the row delimiter, not a column, so the
		// module name is the cell after it.
		row := strings.TrimPrefix(line, "|")
		name, _, ok := strings.Cut(row, "|")
		name = strings.Trim(strings.TrimSpace(name), "`")
		if !ok || !strings.Contains(name, "/") {
			continue
		}
		mods[name] = true
	}
	return mods
}

// The screenshot renderer and the scripts CI job must resolve the same rich.
// `uv run --isolated scripts/shots/render.py` reads the PEP 723 header; the ty step
// passes `--with rich==...`. A floating header would screenshot with a
// different renderer than CI typechecks.
func TestShotRendererRichPinMatchesCI(t *testing.T) {
	root := moduleRoot(t)
	script := readRepoFile(t, filepath.Join(root, "scripts", "shots", "render.py"))
	ci := readRepoFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"))
	scriptVer := richPin(script)
	ciVer := richPin(ci)
	if scriptVer == "" {
		t.Fatal("scripts/shots/render.py does not pin rich==VERSION in its PEP 723 header")
	}
	if ciVer == "" {
		t.Fatal(".github/workflows/ci.yml does not pin rich==VERSION")
	}
	if scriptVer != ciVer {
		t.Errorf("rich pin mismatch: render.py has %s, ci.yml has %s; bump them together", scriptVer, ciVer)
	}
}

// The scripts job's interpreter is a toolchain pin like the tools it runs:
// without an explicit python-version, uvx discovery falls to the runner
// image's system Python or to a managed download resolved at run time, so a
// runner rollout changes the interpreter ty checks against 3.11 under with
// no code change. The declaration the tree already carries is
// .python-version; the job must read the same number.
func TestScriptsJobPinsTheDeclaredPython(t *testing.T) {
	root := moduleRoot(t)
	declared := strings.TrimSpace(readRepoFile(t, filepath.Join(root, ".python-version")))
	if declared == "" {
		t.Fatal(".python-version declares no interpreter for the scripts job to pin")
	}
	ci := readRepoFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"))
	want := `python-version: "` + declared + `"`
	if !strings.Contains(ci, want) {
		t.Errorf("ci.yml scripts job does not carry %q from .python-version; uvx would resolve the interpreter from the runner image instead of the tree", want)
	}
	shots := readRepoFile(t, filepath.Join(root, "scripts", "shots.sh"))
	if !strings.Contains(shots, "UV_PYTHON") || !strings.Contains(shots, ".python-version") {
		t.Errorf("scripts/shots.sh does not pin UV_PYTHON from .python-version; uv would resolve the newest patch at or above it or the host system Python, so a patch release changes the checked-in picture")
	}
	// The PEP 723 headers are the same declaration for a direct
	// `uv run scripts/...` outside shots.sh: a floor (`>=3.11`) resolves
	// the newest patch the host offers, so the interpreter a maintainer
	// measures, calibrates or renders with drifts from the one CI pins.
	// Every script header must name the declared patch exactly. pyproject.toml
	// is the workspace declaration `uv run scripts/...` resolves against
	// (and the one uv.lock records), so it carries the same exact pin
	// rather than the floor the headers moved off.
	for _, path := range []string{
		filepath.Join(root, "scripts", "bench.py"),
		filepath.Join(root, "scripts", "bench-charts.py"),
		filepath.Join(root, "scripts", "suggest-calibrate.py"),
		filepath.Join(root, "scripts", "shots", "render.py"),
		filepath.Join(root, "pyproject.toml"),
	} {
		script := readRepoFile(t, path)
		if !strings.Contains(script, `requires-python = "==`+declared+`"`) {
			t.Errorf("%s does not pin requires-python to the .python-version patch %s; uv would resolve a floor against the host interpreter instead of the tree", filepath.Base(path), declared)
		}
	}
	// The pinned uvx/npx fetches name their index outright in the
	// Makefile, so an ambient UV_INDEX_URL, PIP_INDEX_URL, uv.toml, or
	// npm_config_registry cannot resolve a pinned version from a
	// different index under the pin's name.
	makefile := readRepoFile(t, filepath.Join(root, "Makefile"))
	for _, want := range []string{
		"UV_INDEX_URL := https://pypi.org/simple",
		"export UV_CONFIG_FILE",
		"npm_config_registry := https://registry.npmjs.org/",
	} {
		if !strings.Contains(makefile, want) {
			t.Errorf("Makefile does not carry %q; a pinned fetch could resolve from ambient index state instead of the named registry", want)
		}
	}
	// shots.sh renders with `uv run` outside make, so the Makefile's
	// exports never reach it: it must close the same ambient index state
	// itself, or a maintainer's UV_INDEX_URL serves a different build of
	// the pinned rich under the header's pin and the checked-in PNGs
	// carry bytes no other run reproduces.
	for _, want := range []string{
		`export UV_INDEX_URL="https://pypi.org/simple"`,
		`export UV_DEFAULT_INDEX=""`,
		`export PIP_INDEX_URL=""`,
		"export UV_CONFIG_FILE=",
	} {
		if !strings.Contains(shots, want) {
			t.Errorf("scripts/shots.sh does not carry %q; its `uv run` fetch could resolve the pinned rich from ambient index state instead of the named registry", want)
		}
	}
	// The UV_CONFIG_FILE it names must exist: uv refuses a config path
	// that does not exist, so the close has to create the empty file, the
	// way test-tmpdir creates the Makefile's.
	if !strings.Contains(shots, `: >"$work/uv-empty.toml"`) {
		t.Error("scripts/shots.sh does not create the empty UV_CONFIG_FILE it exports; uv would refuse the nonexistent path and the render would fail instead of fetching")
	}
}

// check-scripts must use the same ruff, ty, rich, yamllint, shellcheck,
// and node pins as the scripts job. A Makefile that lints with whatever is
// on PATH, or a CI bump that forgets the Makefile, is an after-push failure.
func TestScriptsToolPinsMatchCI(t *testing.T) {
	root := moduleRoot(t)
	makefile := readRepoFile(t, filepath.Join(root, "Makefile"))
	ci := readRepoFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"))
	script := readRepoFile(t, filepath.Join(root, "scripts", "shots", "render.py"))

	checks := []struct {
		name, makefile, ci string
	}{
		{"ruff", makefilePin(makefile, "RUFF_VERSION"), toolAtPin(ci, "ruff")},
		{"ty", makefilePin(makefile, "TY_VERSION"), toolAtPin(ci, "ty")},
		{"rich", makefilePin(makefile, "RICH_VERSION"), richPin(ci)},
		{"yamllint", makefilePin(makefile, "YAMLLINT_VERSION"), toolAtPin(ci, "yamllint")},
		{"uv", makefilePin(makefile, "UV_VERSION"), uvSetupPin(ci)},
		{"shellcheck", makefilePin(makefile, "SHELLCHECK_VERSION"), shellcheckPin(ci)},
		{"node", makefilePin(makefile, "NODE_VERSION"), nodePin(ci)},
	}
	for _, c := range checks {
		if c.makefile == "" {
			t.Errorf("Makefile does not set %s_VERSION", strings.ToUpper(c.name))
			continue
		}
		if c.ci == "" {
			t.Errorf("ci.yml does not pin %s", c.name)
			continue
		}
		if c.makefile != c.ci {
			t.Errorf("%s pin mismatch: Makefile has %s, ci.yml has %s; bump them together", c.name, c.makefile, c.ci)
		}
	}
	richMakefile := makefilePin(makefile, "RICH_VERSION")
	if scriptVer := richPin(script); scriptVer != richMakefile {
		t.Errorf("rich pin mismatch: render.py has %s, Makefile has %s", scriptVer, richMakefile)
	}
	nodeMakefile := makefilePin(makefile, "NODE_VERSION")
	if nodeFile := strings.TrimSpace(readRepoFile(t, filepath.Join(root, ".node-version"))); nodeFile != strings.TrimPrefix(nodeMakefile, "v") {
		t.Errorf(".node-version is %q; Makefile NODE_VERSION is %q; bump them together so nvm/fnm install the pinned node", nodeFile, nodeMakefile)
	}
}

// Matching pins are not the same as running the same checks: the two can
// agree on every version and still differ on a flag, so a rule enabled
// locally reads as passing while the pull request runs something else.
// Every analysis command in check-scripts, pins resolved, must appear in the
// scripts job.
func TestScriptsChecksMatchCI(t *testing.T) {
	root := moduleRoot(t)
	makefile := readRepoFile(t, filepath.Join(root, "Makefile"))
	ci := readRepoFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"))

	cmds := checkScriptsCommands(makefile)
	for _, tool := range []string{"uvx ", "shellcheck ", "node "} {
		if !slices.ContainsFunc(cmds, func(cmd string) bool { return strings.HasPrefix(cmd, tool) }) {
			t.Errorf("no %scommand was read out of check-scripts, so none is compared", tool)
		}
	}
	for _, cmd := range cmds {
		if !strings.Contains(ci, cmd) {
			t.Errorf("check-scripts runs %q, which ci.yml does not: local and CI enforce different rules", cmd)
		}
	}
}

// The other direction. A check added to the scripts job and not to
// check-scripts runs in CI and nowhere else, so the local gate a contributor
// runs before pushing never sees it and a failure arrives on the pull request.
// Every analysis command in the job must appear in the recipe, pins read back
// as the Makefile's own references.
func TestScriptsJobChecksAreReproducedLocally(t *testing.T) {
	root := moduleRoot(t)
	makefile := readRepoFile(t, filepath.Join(root, "Makefile"))
	ci := readRepoFile(t, filepath.Join(root, ".github", "workflows", "ci.yml"))
	recipe := makefileRecipe(makefile, "check-scripts")

	steps := 0
	pins := makefilePins(makefile)
	for line := range strings.SplitSeq(ci, "\n") {
		cmd, ok := analysisCommand(line)
		if !ok {
			continue
		}
		steps++
		if local := unresolveMakeVars(cmd, pins); !strings.Contains(recipe, local) {
			t.Errorf("ci.yml runs %q, which make check-scripts does not: the local gate misses a check CI enforces", cmd)
		}
	}
	if steps == 0 {
		t.Fatal("ci.yml runs no analysis commands, so the comparison is over nothing")
	}
}

// The site dry run is a make target, not an analysis command line, so the
// comparisons above cannot see it: drop the dependency from either side
// and the config the pinned wrangler rejects is discovered at publish.
func TestSiteCheckRunsInCIScriptsJobAndCheckScripts(t *testing.T) {
	makefile := makefileText(t)
	rule := checkScriptsRule(t, makefile)
	if !strings.Contains(rule, "site-check") {
		t.Error("make check-scripts must depend on site-check, so the site config is dry-run validated locally")
	}
	ci := readRepoFile(t, filepath.Join(moduleRoot(t), ".github", "workflows", "ci.yml"))
	if !strings.Contains(ci, "make site-check") || strings.Contains(ci, "run: make site-check") {
		t.Error("ci.yml's scripts job must run make site-check as a stamped gate step, so a rejected site config fails the pull request and leaves its wall time")
	}
}

// The README and CONTRIBUTING shell lint is a make target like site-check,
// so the command comparisons above cannot see it: drop the dependency from
// either side and the install snippet a user pastes is linted in neither
// place. The recipe must extract from both files and refuse an empty
// extraction from either, or dropping CONTRIBUTING's extraction reads as a
// clean tree.
func TestReadmeShellRunsInCIScriptsJobAndCheckScripts(t *testing.T) {
	makefile := makefileText(t)
	rule := checkScriptsRule(t, makefile)
	if !strings.Contains(rule, "check-readme-shell") {
		t.Error("make check-scripts must depend on check-readme-shell, so the README and CONTRIBUTING sh blocks are linted locally")
	}
	recipe := makefileRecipe(makefile, "check-readme-shell")
	for _, want := range []string{"README.md", "CONTRIBUTING.md", "contributing-", "no sh block was extracted from CONTRIBUTING.md"} {
		if !strings.Contains(recipe, want) {
			t.Errorf("check-readme-shell recipe missing %q: its extraction must cover CONTRIBUTING.md and fail on an empty one", want)
		}
	}
	ci := readRepoFile(t, filepath.Join(moduleRoot(t), ".github", "workflows", "ci.yml"))
	if !strings.Contains(ci, "make check-readme-shell") || strings.Contains(ci, "run: make check-readme-shell") {
		t.Error("ci.yml's scripts job must run make check-readme-shell as a stamped gate step, so a rejected README or CONTRIBUTING block fails the pull request and leaves its wall time")
	}
}

// checkScriptsRule returns the `check-scripts:` rule line itself, whose
// prerequisites are the part the recipe reader does not return.
func checkScriptsRule(t *testing.T, makefile string) string {
	t.Helper()
	for line := range strings.SplitSeq(makefile, "\n") {
		if strings.HasPrefix(line, "check-scripts:") {
			return line
		}
	}
	t.Fatal("Makefile declares no check-scripts rule")
	return ""
}

// lintOwner names the tool that has an opinion about a file extension, and so
// the path a file of that extension must sit under to be analyzed at all.
// Biome owns the web extensions and is pointed repo-wide by check-web (its
// includes in biome.jsonc, not a Makefile path), so `biome` here means every
// tracked file of those extensions is in biome's `files.includes` and not
// gitignored; a new web file outside that glob fails here instead of shipping
// unlinted.
var lintOwner = map[string][]string{
	".py":    {"ruff", "ty"},
	".sh":    {"shellcheck"},
	".yml":   {"yamllint"},
	".yaml":  {"yamllint"},
	".cjs":   {"node"},
	".js":    {"node", "biome"},
	".mjs":   {"node", "biome"},
	".css":   {"biome"},
	".html":  {"biome"},
	".htm":   {"biome"},
	".json":  {"biome"},
	".jsonc": {"biome"},
	".svg":   {"biome"},
}

// Agreement on the commands is not coverage of the tree. The shellcheck
// command names one file, so a second script beside it is analyzed by nothing,
// and nothing turns red when it arrives. Every tracked file a tool can judge
// has to sit under a path that tool is given, which is the same invariant the
// direct-module tests hold for import sites.
func TestAnalysisScopesCoverEveryLintedFile(t *testing.T) {
	root := moduleRoot(t)
	scopes := analysisScopes(readRepoFile(t, filepath.Join(root, "Makefile")))
	// Biome takes no path in the Makefile (`$(BIOME) check` with no files):
	// its scope is the includes glob in biome.jsonc, honored against git
	// ignores, so a tracked file is covered when the glob matches it. Reading
	// the glob here holds the same invariant: narrow it and a shipped web
	// file stops being analyzed with no red anywhere.
	scopes["biome"] = biomeIncludes(readRepoFile(t, filepath.Join(root, "biome.jsonc")))

	for _, tool := range []string{"ruff", "ty", "shellcheck", "yamllint", "node", "biome"} {
		if len(scopes[tool]) == 0 {
			t.Errorf("check-scripts never points %s at a path, so nothing of the language it owns is analyzed", tool)
		}
	}

	var covered int
	for _, file := range trackedFiles(t, root) {
		owners, ok := lintOwner[strings.ToLower(filepath.Ext(file))]
		if !ok {
			// An extensionless launcher (examples/zcode/macos/zcode) carries
			// no .sh suffix for the map above to see, so its shebang is the
			// only evidence it is shell at all.
			if filepath.Ext(file) != "" {
				continue
			}
			// Only the first line decides this, so read that much: an
			// extensionless tracked file can be a binary or a large
			// fixture, and the whole file is not evidence about its
			// shebang.
			f, err := os.Open(filepath.Join(root, file))
			if err != nil {
				continue
			}
			head, err := io.ReadAll(io.LimitReader(f, 128))
			f.Close()
			if err != nil || !strings.HasPrefix(string(head), "#!") || !strings.Contains(strings.SplitN(string(head), "\n", 2)[0], "sh") {
				continue
			}
			owners = lintOwner[".sh"]
		}
		for _, tool := range owners {
			if underScope(file, scopes[tool]) {
				covered++
				continue
			}
			t.Errorf("%s: no %s path in check-scripts covers it; add it, or move it under one of %v", file, tool, scopes[tool])
		}
	}
	if covered == 0 {
		t.Fatal("no tracked file carries an extension an analysis tool owns, so the comparison is over nothing")
	}
}

// underScope reports whether a repository-relative file is one of the paths a
// tool was given, or sits under one of them. A glob path such as
// `scripts/*.sh` covers the files its pattern matches, so a new script under
// `scripts/` is analysed without naming it.
func underScope(file string, paths []string) bool {
	for _, path := range paths {
		if file == path || strings.HasPrefix(file, path+"/") {
			return true
		}
		if strings.Contains(path, "*") {
			if ok, err := filepath.Match(path, file); err == nil && ok {
				return true
			}
			if dir := filepath.Dir(path); dir != "." && file != path && strings.HasPrefix(file, dir+"/") {
				if ok, err := filepath.Match(path, file); err == nil && ok {
					return true
				}
			}
			// Biome's repo-wide glob `**/*.html` recurses: filepath.Match
			// treats `/` as an ordinary character, so match the pattern
			// against the file's basename as well as the full path.
			if strings.HasPrefix(path, "**/") {
				if ok, err := filepath.Match(path[3:], filepath.Base(file)); err == nil && ok {
					return true
				}
			}
		}
	}
	return false
}

// biomeIncludes reads the `files.includes` globs from biome.jsonc: the
// strings in the first `includes` array, comments stripped. Biome's globs
// brace-expand (`*.{js,css}`), which filepath.Match does not, so they are
// expanded here per alternative. A negated glob (`!!...`) excludes what it
// names, so it contributes no coverage on its own.
func biomeIncludes(config string) []string {
	var lines []string
	for line := range strings.SplitSeq(config, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		lines = append(lines, line)
	}
	joined := strings.Join(lines, "\n")
	start := strings.Index(joined, "\"includes\"")
	if start < 0 {
		return nil
	}
	rest := joined[start:]
	open, closeBracket := strings.Index(rest, "["), strings.Index(rest, "]")
	if open < 0 || closeBracket < open {
		return nil
	}
	var globs []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(rest[open:closeBracket], -1) {
		glob := m[1]
		if strings.HasPrefix(glob, "!") {
			continue
		}
		if brace := strings.Index(glob, "{"); brace >= 0 {
			end := strings.Index(glob[brace:], "}")
			if end < 0 {
				continue
			}
			for alt := range strings.SplitSeq(glob[brace+1:brace+end], ",") {
				globs = append(globs, glob[:brace]+alt+glob[brace+end+1:])
			}
			continue
		}
		globs = append(globs, glob)
	}
	slices.Sort(globs)
	return globs
}

// analysisScopes maps each analysis tool in the check-scripts recipe to the
// paths it is pointed at: the tool's own flags, its version pin, and the
// subcommand that selects the check all come before the paths, and every
// non-flag field after the tool is a path (shellcheck takes two scripts).
// The preflight lines that print what CI would run open with `echo` and are
// not commands, so they contribute nothing.
func analysisScopes(makefile string) map[string][]string {
	scopes := map[string][]string{}
	for line := range strings.SplitSeq(makefileRecipe(makefile, "check-scripts"), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		tool, paths := "", []string{}
		for _, f := range fields {
			switch {
			case f == "shellcheck":
				tool = "shellcheck"
			case strings.HasPrefix(f, "ruff@"):
				tool = "ruff"
			case strings.HasPrefix(f, "ty@"):
				tool = "ty"
			case strings.HasPrefix(f, "yamllint@"):
				tool = "yamllint"
			case f == "node":
				tool = "node"
			case tool == "", f == "check", strings.HasPrefix(f, "-"):
				continue
			default:
				// Ruff's subcommand is not a path, and node's `--check`
				// selects the check the same way. A "--with rich==..."
				// value precedes the tool name, so it is skipped above
				// while tool is still empty.
				if f == "check" || f == "format" || f == "--check" {
					continue
				}
				paths = append(paths, f)
			}
		}
		if tool == "" {
			continue
		}
		for _, path := range paths {
			if !slices.Contains(scopes[tool], path) {
				scopes[tool] = append(scopes[tool], path)
			}
		}
	}
	for tool := range scopes {
		slices.Sort(scopes[tool])
	}
	return scopes
}

// trackedFiles lists the files git has, which is the set the tree ships: a
// scratch directory or a build output is not analyzed because it is not part
// of it.
func trackedFiles(t *testing.T, root string) []string {
	t.Helper()
	// Fatal, not a skip: a gate that needs git to list the tree must fail
	// where git is missing rather than pass without comparing anything;
	// `make doctor` names the same prerequisite.
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatalf("git is required: %v", err)
	}
	cmd := exec.Command("git", "ls-files")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	files := strings.Fields(string(out))
	if len(files) == 0 {
		t.Fatalf("git ls-files in %s returned nothing", root)
	}
	return files
}

// analysisCommand returns the analysis command a workflow line runs, however
// the step wraps it: a run step carries the `- run:` key, and a step with a
// name puts the name on the previous line. A comment, and the `echo` that
// prints which tool version a runner image carries, run no check.
func analysisCommand(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	for _, tool := range []string{"uvx ", "shellcheck ", "node "} {
		i := strings.Index(trimmed, tool)
		if i < 0 {
			continue
		}
		cmd := trimmed[i:]
		if strings.HasPrefix(trimmed[:i], "echo ") {
			continue
		}
		// A version probe invokes the tool only to compare or record its
		// version (`nodever=$(node --version)`, `if [ "$(node --version)" != ... ]`):
		// the tool sits inside a command substitution and the line carries
		// `--version`, but no check runs. It is not an analysis command:
		// locally the same drift is a note in check-scripts (the
		// developer's node is their choice), while in CI it fails the job
		// (the runner image is a fixed input), so the two spellings differ
		// on purpose and neither reproduces the other.
		if strings.Contains(trimmed[:i], "$(") && strings.Contains(cmd, "--version") {
			continue
		}
		// A stamped step folds the status into `rc` (`cmd || rc=$?`): the
		// suffix is the stamp's, not the check's, so it is trimmed before
		// the command is compared against check-scripts, and before the
		// version-record check below reads the command's own shape.
		cmd = strings.TrimSuffix(cmd, " || rc=$?")
		// A bare version record (`shellcheck --version | grep '^version:'`
		// on the macOS leg) likewise runs no check: it records which tool
		// the runner image carries so a brew rollout floats unrecorded
		// otherwise. The command is the version probe itself, with no
		// target file after it, so it is not analysis either.
		if cmd == "shellcheck --version | grep '^version:'" || strings.HasSuffix(cmd, "--version") && !strings.Contains(cmd, "check ") {
			continue
		}
		return cmd, true
	}
	return "", false
}

var makefileVarNames = []string{"RUFF_VERSION", "TY_VERSION", "RICH_VERSION", "YAMLLINT_VERSION"}

// unresolveMakeVars replaces a resolved pin in a CI command with the Makefile
// reference the recipe is written with, so the two are compared as written
// rather than as spelled by three different files.
func unresolveMakeVars(cmd string, pins [][2]string) string {
	for _, nv := range pins {
		cmd = strings.ReplaceAll(cmd, nv[1], "$("+nv[0]+")")
	}
	return cmd
}

// checkScriptsCommands returns the analysis commands of the check-scripts
// recipe with $(NAME)_VERSION references resolved to the values the Makefile
// sets. Commands that are not analysis (the preflight probes, which only
// print what CI would run) are skipped.
func checkScriptsCommands(makefile string) []string {
	recipe := makefileRecipe(makefile, "check-scripts")
	pins := makefilePins(makefile)
	cmds := make([]string, 0, 4)
	for line := range strings.SplitSeq(recipe, "\n") {
		cmd := strings.TrimSpace(line)
		// The uvx lines name their cache directories first.
		for field := range strings.FieldsSeq(cmd) {
			if !strings.Contains(field, "=") {
				break
			}
			cmd = strings.TrimSpace(strings.TrimPrefix(cmd, field))
		}
		switch {
		case strings.HasPrefix(cmd, "uvx "), strings.HasPrefix(cmd, "shellcheck "), strings.HasPrefix(cmd, "node "):
		default:
			continue
		}
		cmds = append(cmds, resolveMakeVars(cmd, pins))
	}
	return cmds
}

// resolveMakeVars replaces $(NAME_VERSION) with the Makefile's assignment.
func resolveMakeVars(cmd string, pins [][2]string) string {
	for _, nv := range pins {
		cmd = strings.ReplaceAll(cmd, "$("+nv[0]+")", nv[1])
	}
	return cmd
}

// makefileRecipe returns the lines of the named target, from the rule to the
// next rule that starts in column zero.
func makefileRecipe(makefile, target string) string {
	lines := strings.Split(makefile, "\n")
	start := -1
	for i, line := range lines {
		if strings.HasPrefix(line, target+":") {
			start = i + 1
			break
		}
	}
	if start < 0 {
		return ""
	}
	// A target can declare itself twice, once with its prerequisites and once
	// with the help text, and the recipe follows both: `dist` is
	// `dist: | toolchain` and then `dist: ## build every release platform`.
	// Stopping at the second line would hand back an empty recipe.
	for start < len(lines) && strings.HasPrefix(lines[start], target+":") {
		start++
	}
	end := len(lines)
	for i := start; i < len(lines); i++ {
		if line := lines[i]; line != "" && !strings.HasPrefix(line, "\t") {
			end = i
			break
		}
	}
	return strings.Join(lines[start:end], "\n")
}

var moduleRootOnce struct {
	sync.Once
	root string
	err  error
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	moduleRootOnce.Do(func() {
		root, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			moduleRootOnce.err = err
			return
		}
		if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
			moduleRootOnce.err = fmt.Errorf("module root %s has no go.mod: %w", root, err)
			return
		}
		moduleRootOnce.root = root
	})
	if moduleRootOnce.err != nil {
		t.Fatal(moduleRootOnce.err)
	}
	return moduleRootOnce.root
}

// repoFileCache memoizes readRepoFile and the ImportsOnly parse walkGoFiles
// consumers repeat per test: the same tree is walked by several contract
// tests, and re-reading plus re-parsing every .go file per test was the
// suite's steady cost, not the assertions. An entry is reused only while
// the file's (size, mtime) still match, so a test that writes a scratch
// file (makefile/ci suites read temp trees through this helper) never
// answers from a stale copy: a rewritten file stats differently and
// misses. Tests in this package run sequentially against one checkout,
// so a plain map under no lock is the discipline walkGoFiles already had.
type repoFileEntry struct {
	size  int64
	mtime time.Time
	body  string
}

var repoFileCache = map[string]repoFileEntry{}

func cachedRepoFile(t *testing.T, path string) string {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := repoFileCache[path]; ok && e.size == fi.Size() && e.mtime.Equal(fi.ModTime()) {
		return e.body
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(b)
	repoFileCache[path] = repoFileEntry{size: fi.Size(), mtime: fi.ModTime(), body: body}
	return body
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	return cachedRepoFile(t, path)
}

type moduleReq struct {
	path, version string
}

func directModules(t *testing.T, root string) []string {
	t.Helper()
	reqs := directReqs(t, root)
	out := make([]string, len(reqs))
	for i, r := range reqs {
		out[i] = r.path
	}
	return out
}

func directReqs(t *testing.T, root string) []moduleReq {
	t.Helper()
	var out []moduleReq
	inRequire := false
	for raw := range strings.SplitSeq(readRepoFile(t, filepath.Join(root, "go.mod")), "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case line == "require (":
			inRequire = true
		case inRequire && line == ")":
			inRequire = false
		case strings.HasPrefix(line, "require ") && !strings.HasPrefix(line, "require ("):
			if r, ok := requireModule(line); ok {
				out = append(out, r)
			}
		case inRequire:
			if r, ok := requireModule(line); ok {
				out = append(out, r)
			}
		}
	}
	return out
}

func requireModule(line string) (moduleReq, bool) {
	if strings.Contains(line, "// indirect") {
		return moduleReq{}, false
	}
	if i := strings.Index(line, "//"); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	fields := strings.Fields(line)
	if len(fields) > 0 && fields[0] == "require" {
		fields = fields[1:]
	}
	if len(fields) < 2 {
		return moduleReq{}, false
	}
	return moduleReq{path: fields[0], version: fields[1]}, true
}

// cachedImports returns a file's import paths, parsed once per
// (size, mtime) as in repoFileCache: the import-graph tests each walked
// and re-parsed the whole tree, and the parse, not the walk's listing,
// was the repeated cost. The FileSet is shared package state; its
// positions are never read here, only the import specs.
var (
	importsFset  = token.NewFileSet()
	importsCache = map[string]repoFileEntry{}
)

// cachedImportPaths is cachedImports' body under repoFileCache's key:
// the entry's body is the newline-joined import list, so no second
// cache shape is needed. An empty import list caches as "" and a
// strings.Split of "" would invent one empty import, so only a non-empty
// body is split.
func cachedImportPaths(t *testing.T, path string) []string {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := importsCache[path]; ok && e.size == fi.Size() && e.mtime.Equal(fi.ModTime()) {
		if e.body == "" {
			return nil
		}
		return strings.Split(e.body, "\n")
	}
	f, err := parser.ParseFile(importsFset, path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	imps := make([]string, 0, len(f.Imports))
	for _, spec := range f.Imports {
		imps = append(imps, strings.Trim(spec.Path.Value, `"`))
	}
	importsCache[path] = repoFileEntry{size: fi.Size(), mtime: fi.ModTime(), body: strings.Join(imps, "\n")}
	return imps
}

func importedModules(t *testing.T, root string, modules []string) map[string]bool {
	t.Helper()
	used := make(map[string]bool, len(modules))
	err := walkGoFiles(root, func(rel, path string) error {
		if strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		for _, imp := range cachedImportPaths(t, path) {
			for _, mod := range modules {
				if imp == mod || strings.HasPrefix(imp, mod+"/") {
					used[mod] = true
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return used
}

type goFileEntry struct {
	rel, path string
}

// goFileListCache holds each root's .go file listing: several contract
// tests walk the same tree, and WalkDir's stat-per-entry was paid per
// test. The listing is rebuilt when the root's own directory stats
// change is not a sound proxy (a file added in a subdirectory leaves
// ancestors untouched), so the cache is keyed only for the process and
// guarded by the same (size, mtime) discipline as repoFileCache through
// cachedGoFileList's caller-visible contract: a listing miss rewalks.
// Tests that plant scratch trees use their own roots, which never
// collide with the module root's cached listing in content because the
// key is the root itself.
var goFileListCache = map[string][]goFileEntry{}

func goFileList(root string) ([]goFileEntry, error) {
	if list, ok := goFileListCache[root]; ok {
		return list, nil
	}
	var list []goFileEntry
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			switch {
			case path == root:
				return nil
			case strings.HasPrefix(name, "."), name == "testdata":
				return fs.SkipDir
			default:
				return nil
			}
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		list = append(list, goFileEntry{rel: filepath.ToSlash(rel), path: path})
		return nil
	})
	if err != nil {
		return nil, err
	}
	goFileListCache[root] = list
	return list, nil
}

func walkGoFiles(root string, fn func(rel, path string) error) error {
	list, err := goFileList(root)
	if err != nil {
		return err
	}
	for _, f := range list {
		if err := fn(f.rel, f.path); err != nil {
			return err
		}
	}
	return nil
}

func fileHasBuildTag(body, tag string) bool {
	for raw := range strings.SplitSeq(body, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if !strings.HasPrefix(line, "//go:build") && !strings.HasPrefix(line, "// +build") {
			continue
		}
		if strings.Contains(line, tag) {
			return true
		}
	}
	return false
}

func moduleDirs(t *testing.T, root string, reqs []moduleReq) map[string]string {
	t.Helper()
	paths := make([]string, 0, len(reqs))
	for _, r := range reqs {
		paths = append(paths, r.path)
	}
	dirs := listModuleDirs(t, root, paths)
	// A module nothing imports under the active build tags is never
	// downloaded by the build, so go list -m reports no Dir for it.
	// Fetch the stragglers into the cache and ask again.
	var missing []string
	for _, path := range paths {
		if dirs[path] == "" {
			missing = append(missing, path)
		}
	}
	if len(missing) == 0 {
		return dirs
	}
	cmd := goCmd(t, root, append([]string{"mod", "download"}, missing...)...)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go mod download %s: %v\n%s", strings.Join(missing, " "), err, out)
	}
	maps.Copy(dirs, listModuleDirs(t, root, missing))
	return dirs
}

func listModuleDirs(t *testing.T, root string, paths []string) map[string]string {
	t.Helper()
	cmd := goCmd(t, root, append([]string{"list", "-m", "-f", "{{.Path}}\t{{.Dir}}"}, paths...)...)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		var stderr []byte
		if ee, ok := err.(*exec.ExitError); ok {
			stderr = ee.Stderr
		}
		t.Fatalf("go list -m: %v\n%s", err, stderr)
	}
	dirs := make(map[string]string, len(paths))
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		path, dir, ok := strings.Cut(line, "\t")
		if !ok {
			t.Fatalf("go list -m: unexpected line %q", line)
		}
		dirs[path] = dir
	}
	return dirs
}

func readLicense(t *testing.T, dir, module string) string {
	t.Helper()
	for _, name := range sbom.LicenseFileNames() {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err == nil {
			return string(b)
		}
	}
	t.Fatalf("%s ships no grant in %s under any of %v", module, dir, sbom.LicenseFileNames())
	return ""
}

// licenseKind names the license of a linked module's LICENSE file, so a
// verdict that is neither MIT nor BSD-3-Clause names the license it found
// instead of reporting "unknown".
func licenseKind(body string) string {
	switch {
	case strings.Contains(body, "Redistribution and use in source and binary forms") &&
		nonEndorsement(body):
		return "BSD-3-Clause"
	case strings.Contains(body, "Redistribution and use in source and binary forms"):
		return "BSD-2-Clause"
	// A BSD license with the endorsement clause (BSD-4-Clause, AFL-3.0) also
	// opens with the MIT grant, so the MIT case has to come last and to
	// refuse a body carrying that clause. Testing it first reported those as
	// MIT and admitted them to go.mod.
	case strings.Contains(body, "MIT License"):
		return "MIT"
	case strings.Contains(body, "Permission is hereby granted") &&
		!nonEndorsement(body):
		return "MIT"
	default:
		return "unknown"
	}
}

var pseudoVersion = regexp.MustCompile(`\d{14}-[0-9a-f]{12}$`)

// nonEndorsement is the third BSD condition, the one that separates
// BSD-3-Clause from BSD-2-Clause. Projects word it with a singular or a
// plural name ("Neither the name of ...", "Neither the names of ..."), so
// the marker is the endorsement clause, not the count of bullets. The
// release binary's scanner (internal/sbom) carries the same scan; it is
// duplicated here because this test package may not import that helper's
// logic ahead of licenseKind's own verdict.
func nonEndorsement(body string) bool {
	const stem = "neither the name"
	for i := 0; i+len(stem) <= len(body); i++ {
		if foldByte(body[i]) != 'n' {
			continue
		}
		if !strings.EqualFold(body[i:i+len(stem)], stem) {
			continue
		}
		rest := body[i+len(stem):]
		if len(rest) > 0 && (rest[0] == 's' || rest[0] == 'S') {
			rest = rest[1:]
		}
		if len(rest) >= 3 && strings.EqualFold(rest[:3], " of") {
			return true
		}
	}
	return false
}

func foldByte(b byte) byte {
	if 'A' <= b && b <= 'Z' {
		return b + ('a' - 'A')
	}
	return b
}

var richPinned = regexp.MustCompile(`rich==([0-9][0-9A-Za-z._-]*)`)

func richPin(text string) string {
	m := richPinned.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

// The pin helpers compile their per-name pattern once per distinct name:
// makefilePin alone is called for every version variable on every
// resolveMakeVars/unresolveMakeVars pass over the Makefile, and the pattern
// depends only on the name, never on the text. Both maps sit behind one
// mutex: compiling a pattern while another goroutine reads the map is a
// data race on the map (and a possible fatal concurrent map access),
// which a sequential-test assumption does not prevent once any helper
// runs concurrently.
var (
	pinResMu       sync.Mutex
	makefilePinRes = map[string]*regexp.Regexp{}
	toolAtPinRes   = map[string]*regexp.Regexp{}
)

func makefilePinRe(name string) *regexp.Regexp {
	pinResMu.Lock()
	defer pinResMu.Unlock()
	if re, ok := makefilePinRes[name]; ok {
		return re
	}
	re := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + ` := (v?[0-9][0-9A-Za-z._-]*)$`)
	makefilePinRes[name] = re
	return re
}

func toolAtPinRe(tool string) *regexp.Regexp {
	pinResMu.Lock()
	defer pinResMu.Unlock()
	if re, ok := toolAtPinRes[tool]; ok {
		return re
	}
	re := regexp.MustCompile(regexp.QuoteMeta(tool) + `@([0-9][0-9A-Za-z._-]*)`)
	toolAtPinRes[tool] = re
	return re
}

// makefilePin reads a `NAME := VERSION` line. The leading v is optional: a
// Go module version carries one and a Python or shell tool version does not,
// and both spellings are a version the recipe pastes into a command.
func makefilePin(text, name string) string {
	m := makefilePinRe(name).FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

// makefilePins resolves each makefileVarNames pin in text once. The resolve
// and unresolve passes run per command, so resolving once per caller keeps
// each Makefile scan to one pass per name instead of one per command.
func makefilePins(text string) [][2]string {
	vals := make([][2]string, 0, len(makefileVarNames))
	for _, name := range makefileVarNames {
		if v := makefilePin(text, name); v != "" {
			vals = append(vals, [2]string{name, v})
		}
	}
	return vals
}

func toolAtPin(text, tool string) string {
	m := toolAtPinRe(tool).FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

// uvSetupPin extracts the version from the astral-sh/setup-uv action's
// `version:` field (format: version: "0.12.6").
var uvVersionField = regexp.MustCompile(`(?m)^\s+version:\s+"([0-9][0-9A-Za-z._-]*)"`)

func uvSetupPin(text string) string {
	m := uvVersionField.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

// shellcheck and node are the lint tools the scripts job cannot install
// pinned copies of, so their versions are recorded in the step's env
// instead of an argument. That makes them the pins the two files must
// agree on, and the ones `make check-scripts` warns about when a local
// copy drifts.
var shellcheckVersionField = regexp.MustCompile(`(?m)^\s+SHELLCHECK_VERSION:\s+"([0-9][0-9A-Za-z._-]*)"`)

func shellcheckPin(text string) string {
	m := shellcheckVersionField.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

// nodePin reads the NODE_VERSION env value the same way, leading v
// included: `node --version` prints it that way, which is the spelling the
// drift note compares against.
var nodeVersionField = regexp.MustCompile(`(?m)^\s+NODE_VERSION:\s+"(v[0-9][0-9A-Za-z._-]*)"`)

func nodePin(text string) string {
	m := nodeVersionField.FindStringSubmatch(text)
	if m == nil {
		return ""
	}
	return m[1]
}

// Dependabot owns the Go modules and the Actions (measured by
// TestWorkflowsPinSupplyChain), but it reads no `run:` step and the
// `uvx`/`npx`/`go run`/`bunx` fetches have no manifest of their own: there
// are no Python or npm project dependencies for it to track. Those pins are
// exact by hand, and nothing else stops a new fetch site from landing
// floating: `uvx ruff` with no `@version` resolves whatever
// PyPI serves that day. This holds every command-position fetch in the
// Makefile, the workflows, shots.sh, and the dsh launcher constant to an
// exact version (a literal, or a Makefile variable whose own definition
// the pin helpers read back exact), so a new site must be pinned in the
// change that adds it. A mention inside prose ("the npx that fetches…",
// a doctor line naming the tool) is not a command and is not read.
//
// An exact version names which bytes the registry serves, not whether
// fetch-time lifecycle scripts run: npx runs a fetched package's
// `postinstall` (and its tree's, wrangler's workerd and esbuild included)
// unless `--ignore-scripts` says otherwise, as the dsh bunx fetch already
// states (`internal/agent/dsh.go`). Every npx command-position fetch must
// carry the flag, so a new site cannot turn a fetch into registry code
// execution at install time. Both pinned tools run identically with
// scripts skipped, verified against the pinned versions.
func TestRunStepToolPinsStayExact(t *testing.T) {
	root := moduleRoot(t)
	makefile := readRepoFile(t, filepath.Join(root, "Makefile"))

	exactVersion := regexp.MustCompile(`^v?[0-9][0-9A-Za-z._+-]*$`)
	makeVar := regexp.MustCompile(`^\$\(([A-Z0-9_]+)\)$`)

	// fetchVersion reports whether a fetched version token resolves to an
	// exact pin: a literal version, or $(VAR) with VAR defined exact in the
	// Makefile (makefilePin already requires that shape of the definition).
	fetchVersion := func(token string) bool {
		if exactVersion.MatchString(token) {
			return true
		}
		m := makeVar.FindStringSubmatch(token)
		return m != nil && makefilePin(makefile, m[1]) != ""
	}

	// fetchSite is one command-position fetch: the tool, and the first
	// argument token after any flags that carry their own pinned value.
	// An assignment value may be empty (`NODE_OPTIONS= npx ...`,
	// `UV_PYTHON= uvx ...`): the Makefile closes those empty on purpose,
	// and requiring `[^\s]+` there silently exempted every fetch line
	// carrying one from this scan.
	fetchSite := regexp.MustCompile(`(?:^|[;&|]|\|\||&&)\s*(?:[A-Za-z_][A-Za-z0-9_]*=[^\s]*\s+)*(?:\$\(GO\) run|uvx|npx|bunx|go run)\s+(.*)$`)
	// withPin reads a `uvx --with pkg==VERSION` requirement off the
	// argument tail: only `==` pins, a floor resolves at fetch time.
	withPin := regexp.MustCompile(`--with\s+(\S+?)(==|>=|~=|>|<)([^\s]+)`)
	// bunxPackage reads the dsh launcher's pinned package out of its
	// `--package=` argument, wherever the surrounding command is built.
	bunxPackage := regexp.MustCompile(`--package=(\S+)`)
	// npmPackage reads the pinned dsh package constant itself.
	npmPackage := regexp.MustCompile(`@deepseek-ai/dsh@([^\s"]+)`)

	files := []string{"Makefile", "scripts/shots.sh"}
	wfDir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(wfDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".yml") {
			files = append(files, ".github/workflows/"+ent.Name())
		}
	}
	slices.Sort(files)

	var sites int
	for _, rel := range files {
		text := readRepoFile(t, filepath.Join(root, filepath.FromSlash(rel)))
		for i, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			for _, m := range withPin.FindAllStringSubmatch(line, -1) {
				sites++
				if m[2] != "==" || !fetchVersion(m[3]) {
					t.Errorf("%s:%d: uvx --with %s%s%s is not an exact pin; a range resolves at fetch time, so the build reads whatever the index serves that day", rel, i+1, m[1], m[2], m[3])
				}
			}
			// A --package= fetch takes its package off a flag, not the
			// command's first argument, so it is read directly.
			for _, m := range bunxPackage.FindAllStringSubmatch(line, -1) {
				sites++
				at := strings.LastIndex(m[1], "@")
				if at <= 0 || !fetchVersion(m[1][at+1:]) {
					t.Errorf("%s:%d: bunx --package=%s carries no exact version", rel, i+1, m[1])
				}
			}
			m := fetchSite.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			rest := strings.TrimSpace(m[1])
			// Skip the flags that precede the package token: --yes and
			// --ignore-scripts take no value; --with consumed its value
			// above, but the pinned tool token still follows it.
			ignoreScripts := false
			for {
				fields := strings.Fields(rest)
				if len(fields) == 0 {
					break
				}
				if fields[0] == "--yes" || fields[0] == "--ignore-scripts" {
					if fields[0] == "--ignore-scripts" {
						ignoreScripts = true
					}
					rest = strings.TrimSpace(strings.TrimPrefix(rest, fields[0]))
					continue
				}
				if fields[0] == "--with" && len(fields) >= 3 {
					rest = strings.TrimSpace(strings.Join(fields[2:], " "))
					continue
				}
				break
			}
			token := strings.Fields(rest)
			if len(token) == 0 {
				continue
			}
			pkg := token[0]
			// Quoted prose reaches here only via a `(` command position;
			// a package token opens alphanumeric, `@` (scoped npm name),
			// or `$` (a Makefile variable spelling the whole fetch).
			if pkg == "" || (pkg[0] != '@' && pkg[0] != '$' && (pkg[0] < 'a' || pkg[0] > 'z') && (pkg[0] < 'A' || pkg[0] > 'Z') && (pkg[0] < '0' || pkg[0] > '9')) {
				continue
			}
			sites++
			// An npx fetch without --ignore-scripts runs the fetched
			// package's (and its tree's) install-time lifecycle scripts:
			// registry code executing at fetch time, before the pinned
			// tool itself starts. uvx and go run fetch no such scripts.
			if strings.Contains(line, "npx") && !ignoreScripts {
				t.Errorf("%s:%d: npx fetch %q carries no --ignore-scripts; install-time lifecycle scripts in its tree would execute at fetch time; add the flag, as the dsh bunx fetch states", rel, i+1, pkg)
			}
			// The version rides after the last `@` that is not the
			// scope marker: `@scope/name@1.2.3` pins at the second.
			at := strings.LastIndex(pkg, "@")
			if at <= 0 {
				t.Errorf("%s:%d: fetch %q carries no @version; it resolves at fetch time, so the build reads whatever the index serves that day; pin it exact", rel, i+1, pkg)
				continue
			}
			if version := pkg[at+1:]; !fetchVersion(version) {
				t.Errorf("%s:%d: fetch %q pins %q, which is not an exact version or a Makefile pin variable", rel, i+1, pkg, version)
			}
		}
	}
	// The dsh launcher fetches through bunx from a constant, not a shell
	// line in the files above: the constant carries the same exactness
	// obligation, so a bump that drops its version fails here.
	dsh := readRepoFile(t, filepath.Join(root, "internal", "agent", "dsh.go"))
	if m := npmPackage.FindStringSubmatch(dsh); m == nil || !fetchVersion(m[1]) {
		t.Errorf("internal/agent/dsh.go: the pinned dsh npm package carries no exact version; bunx would resolve it at launch time")
	} else {
		sites++
	}
	if sites == 0 {
		t.Fatal("no fetch sites found; the scan is broken, not the tree clean")
	}
}
