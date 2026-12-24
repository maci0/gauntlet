// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var (
	// An action step is spelled two ways: `- uses:` on its own line, or a
	// bare `uses:` under a `- name:` step (the release job's attestation
	// step). The bare spelling must not fall out of the pin check: a tag
	// there would run unreviewed code with the job's id-token.
	workflowUses = regexp.MustCompile(`^\s+(?:- )?uses:\s+(\S+)`)
	pinnedAction = regexp.MustCompile(`^[A-Za-z0-9._/-]+@[0-9a-f]{40}$`)
	// sha256Guarded is compiled once at package level rather than per test
	// invocation: the pattern below matches only the release step body, so
	// hoisting changes no semantics, only avoids a compile per run.
	sha256Guarded = regexp.MustCompile(`(?s)if command -v sha256sum[^\n]*\n[^\n]*sha256sum -c checksums\.txt[^\n]*\n\s*else`)
)

// workflowTextOnce caches each workflow file's bytes for the process: a dozen
// tests read the same three files, and re-reading them per test pays the disk
// and allocation cost a dozen times for bytes that cannot change mid-run.
var workflowTextOnce = sync.OnceValues(func() (map[string]string, error) {
	dir := filepath.Join("..", "..", ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	texts := make(map[string]string, len(entries))
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, ent.Name()))
		if err != nil {
			return nil, err
		}
		texts[ent.Name()] = string(b)
	}
	return texts, nil
})

func workflowText(t *testing.T, name string) string {
	t.Helper()
	texts, err := workflowTextOnce()
	if err != nil {
		t.Fatal(err)
	}
	text, ok := texts[name]
	if !ok {
		t.Fatalf("no workflow file %s", name)
	}
	return text
}

// levelNames are the Makefile variables that pin the shipped
// instruction-set level and the flag value exported beside it.
var levelNames = []string{"GOFLAGS", "GOAMD64", "GOARM64"}

// levelTargetSpecific matches a target-specific assignment
// (`bench: GOAMD64 := v3`): it moves the level for that target alone
// while the global pins still read the shipped values.
var levelTargetSpecific = regexp.MustCompile(`^(.+?)::?\s+(?:override\s+)?(?:export\s+)?(GOFLAGS|GOAMD64|GOARM64)\s*(::=|:=|\+=|\?=|=)\s*(.*)$`)

// levelPins is the effective state of the level variables after the
// Makefile's assignments resolve: make keeps the last winning
// assignment, a plain assignment after an `override` one is ignored,
// `?=` sets only an undefined variable, and a non-override `+=` after
// an `override` assignment appends nothing.
type levelPins struct {
	values         map[string]string
	defined        map[string]bool
	override       map[string]bool
	exported       map[string]bool
	targetSpecific []string
	evals          []string
}

func effectiveLevelPins(text string) levelPins {
	p := levelPins{
		values:   map[string]string{},
		defined:  map[string]bool{},
		override: map[string]bool{},
		exported: map[string]bool{},
	}
	type state struct {
		value    string
		defined  bool
		override bool
	}
	states := map[string]*state{}
	apply := func(name string, override, exported bool, op, value string) {
		if exported {
			p.exported[name] = true
		}
		st := states[name]
		if st == nil {
			st = &state{}
			states[name] = st
		}
		switch op {
		case ":=", "::=", "=":
			if st.override && !override {
				return
			}
			st.value, st.defined, st.override = value, true, override
		case "?=":
			if st.defined {
				return
			}
			st.value, st.defined, st.override = value, true, override
		case "+=":
			if st.override && !override {
				return
			}
			if st.defined && value != "" {
				st.value += " " + value
			} else {
				st.value, st.defined = value, true
			}
			if override {
				st.override = true
			}
		}
	}
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(line, "\t") {
			continue
		}
		rest := trimmed
		if i := strings.Index(rest, "#"); i >= 0 {
			rest = strings.TrimSpace(rest[:i])
		}
		if rest == "" {
			continue
		}
		if after, ok := strings.CutPrefix(rest, "unexport "); ok {
			name := strings.TrimSpace(after)
			for _, n := range levelNames {
				if name == n {
					p.exported[n] = false
				}
			}
			continue
		}
		if strings.Contains(rest, "eval") {
			for _, n := range levelNames {
				if strings.Contains(rest, n) {
					p.evals = append(p.evals, trimmed)
					break
				}
			}
			continue
		}
		override, exported := false, false
		r := rest
		for {
			if strings.HasPrefix(r, "override ") {
				override = true
				r = strings.TrimSpace(strings.TrimPrefix(r, "override "))
				continue
			}
			if strings.HasPrefix(r, "export ") {
				exported = true
				r = strings.TrimSpace(strings.TrimPrefix(r, "export "))
				continue
			}
			break
		}
		handled := false
		for _, name := range levelNames {
			if r == name {
				if exported {
					p.exported[name] = true
				}
				handled = true
				break
			}
			if !strings.HasPrefix(r, name) {
				continue
			}
			after := strings.TrimSpace(r[len(name):])
			for _, op := range []string{"::=", ":=", "+=", "?=", "="} {
				if strings.HasPrefix(after, op) {
					apply(name, override, exported, op, strings.TrimSpace(after[len(op):]))
					handled = true
					break
				}
			}
			if handled {
				break
			}
		}
		if handled {
			continue
		}
		if m := levelTargetSpecific.FindStringSubmatch(rest); m != nil {
			p.targetSpecific = append(p.targetSpecific,
				fmt.Sprintf("%s: %s %s %s", m[1], m[2], m[3], strings.TrimSpace(m[4])))
		}
	}
	for name, st := range states {
		p.values[name], p.defined[name], p.override[name] = st.value, st.defined, st.override
	}
	return p
}

// The exported level (GOAMD64=v1, GOARM64=v8.0) is a pin only while no
// ambient flag can move it. GOFLAGS is exported as -mod=readonly, but a
// compiler flag rides in GOFLAGS in the wild (d=checkptr builds do), and
// one naming a microarchitecture would build and test at a different
// level than the release ships, or fault on older CPUs, with the env
// pin still reading v1 to every recipe-env check below. So the exported
// GOFLAGS value itself must be exactly -mod=readonly, and the level pins
// must stay exported beside it. Each effective assignment must also carry
// `override`: without override a command-line assignment replaces it, and
// without the export the ambient value reaches recipes instead: either
// way the value read here is not the value every build carries. The
// effective value is the last winning assignment, not the first pin line:
// a later override assignment, a widened GOFLAGS value behind the same
// -mod=readonly substring, or a target-specific assignment moves the
// shipped level while the pin text still reads v1.
func TestMakefileLevelPinCannotBeOverriddenByGOFLAGS(t *testing.T) {
	pins := effectiveLevelPins(makefileText(t))
	for _, tc := range []struct{ name, want string }{
		{"GOFLAGS", "-mod=readonly"},
		{"GOAMD64", "v1"},
		{"GOARM64", "v8.0"},
	} {
		if !pins.defined[tc.name] {
			t.Errorf("Makefile assigns no %s; the level pin needs its effective value named", tc.name)
			continue
		}
		if got := pins.values[tc.name]; got != tc.want {
			t.Errorf("effective %s = %q, want %q: the last winning assignment is the shipped value, wherever it sits beside the pin", tc.name, got, tc.want)
		}
		if !pins.override[tc.name] {
			t.Errorf("effective %s assignment must carry override: a command-line %s would replace %q and move the shipped ISA beside the pin", tc.name, tc.name, tc.want)
		}
		if !pins.exported[tc.name] {
			t.Errorf("%s must be exported with its pin: without the export the ambient value, not %q, reaches recipes beside the pin", tc.name, tc.want)
		}
	}
	for _, ts := range pins.targetSpecific {
		t.Errorf("target-specific level assignment %q: it moves the shipped ISA for one target while the global pins read v1/v8.0", ts)
	}
	for _, ev := range pins.evals {
		t.Errorf("eval level assignment %q: an evaluated assignment moves the shipped ISA without the pin text changing", ev)
	}
}

// Every Go job compiles this tree, so the first `go` command in it downloads
// the whole module graph from the proxy. actions/setup-go caches that graph,
// keyed on go.sum, the way the scripts job already caches uv's tools: a
// restored cache holds only downloads a previous run verified against go.sum,
// and -mod=readonly still refuses a graph the manifests do not describe, so
// what a job builds does not depend on what the cache carried. The toolchain
// itself stays pinned by go-version, and `make repro` gives each of its two
// tree copies its own GOCACHE, which this does not touch. Read over every
// setup-go step, so the next job added is covered.
func TestGoStepsCacheTheModuleGraph(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var steps int
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		name := ent.Name()
		lines := strings.Split(workflowText(t, name), "\n")
		for i, line := range lines {
			if !strings.Contains(line, "uses: actions/setup-go") {
				continue
			}
			steps++
			// The step's own `with:` block, up to the next step or key, so
			// the flag is read as belonging to this setup-go and not to
			// whichever one follows it.
			cached := false
			for _, next := range lines[i+1:] {
				trimmed := strings.TrimSpace(next)
				if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "uses:") {
					break
				}
				if trimmed == "cache: true" {
					cached = true
					break
				}
			}
			if !cached {
				t.Errorf("%s: actions/setup-go does not cache the module graph; every Go job re-downloads go.sum from the proxy", name)
			}
		}
	}
	if steps == 0 {
		t.Fatal("no workflow installs Go")
	}
}

// Every workflow that installs uv must name the same action commit: the
// SHA pin keeps each copy honest on its own, but two copies can still drift
// to different commits, so the scripts job and any future job would run
// different installers under the same UV_VERSION pin. Read over every
// setup-uv step, so the next workflow that adds uv is covered.
func TestUvStepsPinOneActionCommit(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var steps int
	ref := ""
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		name := ent.Name()
		for line := range strings.SplitSeq(workflowText(t, name), "\n") {
			m := workflowUses.FindStringSubmatch(line)
			if m == nil || !strings.HasPrefix(m[1], "astral-sh/setup-uv@") {
				continue
			}
			steps++
			if ref == "" {
				ref = m[1]
			} else if m[1] != ref {
				t.Errorf("%s: astral-sh/setup-uv pins %q, earlier workflows pin %q; bump the action commit in one change so every job installs uv the same way", name, m[1], ref)
			}
		}
	}
	if steps == 0 {
		t.Fatal("no workflow installs uv")
	}
}

// Workflows are the supply-chain and release path. DESIGN.md pins actions by
// commit SHA and runner images by name; a tag or a -latest image sneaking
// back in would only be noticed after it had already run.
func TestWorkflowsPinSupplyChain(t *testing.T) {
	root := moduleRoot(t)
	dir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var files int
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		files++
		checkWorkflow(t, ent.Name(), workflowText(t, ent.Name()))
	}
	if files == 0 {
		t.Fatal("no workflow files under .github/workflows")
	}
}

// workflowLevelSetting reads every spelling of a level setting: shell
// `GOAMD64=v3`, YAML `GOAMD64: v3`, either with spaces, and `GOAMD64:` at
// end of line (empty is GitHub's unset). A reader taking only `=` misses
// the YAML map a workflow's env block most naturally uses.
var workflowLevelSetting = regexp.MustCompile(`\bGO(AMD64|ARM64)\s*[:=]`)

// workflowLevelName reports the variable name a workflow line sets, for the
// error above.
func workflowLevelName(line string) string {
	m := workflowLevelSetting.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return "GO" + m[1]
}

// The shipped microarchitecture level (GOAMD64=v1, GOARM64=v8.0) is pinned
// once, in the Makefile, and every workflow build reaches it through a make
// target. A workflow that set GOAMD64 or GOARM64 itself would build or test
// at a different level than the release ships, or fault on older CPUs,
// with nothing red: make dist verifies the level in the assets it builds,
// not in a benchmark or test binary a workflow compiled beside it. Read
// over every workflow, so the next one added is covered; a mention in a
// comment is not a setting.
func TestWorkflowsDoNotOverrideTheShippedMicroarchitectureLevel(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files int
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		files++
		name := ent.Name()
		for i, line := range strings.Split(workflowText(t, name), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			if level := workflowLevelName(line); level != "" {
				t.Errorf("%s:%d: workflow sets %s; the shipped level is the Makefile's pin (GOAMD64=v1, GOARM64=v8.0), reached through make, not set here", name, i+1, level)
			}
		}
	}
	if files == 0 {
		t.Fatal("no workflow files under .github/workflows")
	}
}

// An action step is spelled two ways: `- uses:` on its own line, or a bare
// `uses:` under a `- name:` step. The pin check must read both, or the bare
// spelling (the release job's attestation step, running with id-token)
// escapes the SHA pin and a tag there passes unnoticed.
func TestWorkflowUsesReaderCoversEveryUsesLine(t *testing.T) {
	readRef := func(line string) string {
		m := workflowUses.FindStringSubmatch(line)
		if m == nil {
			return ""
		}
		return m[1]
	}
	for _, line := range []string{
		"      - uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1",
		"        uses: actions/attest-build-provenance@4d101475d8b20a2381f78447822ac1eab6504dd8 # v4.2.2",
	} {
		ref := readRef(line)
		if ref == "" {
			t.Errorf("uses line not read: %q", line)
		} else if !pinnedAction.MatchString(ref) {
			t.Errorf("pinned uses line reads as unpinned %q: %q", ref, line)
		}
	}
	for _, line := range []string{
		"      - uses: actions/checkout@v4",
		"        uses: actions/attest-build-provenance@v4",
	} {
		ref := readRef(line)
		if ref == "" {
			t.Errorf("unpinned uses line not read: %q", line)
		} else if pinnedAction.MatchString(ref) {
			t.Errorf("unpinned uses line reads as pinned %q: %q", ref, line)
		}
	}
	dir := filepath.Join(moduleRoot(t), ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		for line := range strings.SplitSeq(workflowText(t, ent.Name()), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "uses:") || strings.HasPrefix(trimmed, "- uses:") {
				if workflowUses.FindStringSubmatch(line) == nil {
					t.Errorf("%s: uses line the pin check cannot read: %s", ent.Name(), trimmed)
				}
			}
		}
	}
}

func checkWorkflow(t *testing.T, name, text string) {
	t.Helper()
	for _, img := range []string{"ubuntu-latest", "macos-latest", "windows-latest"} {
		if strings.Contains(text, img) {
			t.Errorf("%s: runner image %s is unpinned; pin ubuntu-24.04 / macos-15 so an image rollout cannot turn a green tree red", name, img)
		}
	}
	if strings.Contains(text, "secrets.") {
		t.Errorf("%s: references repository secrets; this project's workflows use github.token only", name)
	}

	var uses, checkouts, persistFalse, timeouts, runsOn int
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		code := line
		if i := strings.Index(code, "#"); i >= 0 {
			code = strings.TrimSpace(code[:i])
		}
		switch {
		case strings.HasPrefix(code, "timeout-minutes:"):
			timeouts++
		case strings.HasPrefix(code, "runs-on:"):
			runsOn++
		case strings.HasPrefix(code, "persist-credentials:"):
			if !strings.Contains(code, "false") {
				t.Errorf("%s: persist-credentials must be false; git credentials are not needed after checkout", name)
			}
			persistFalse++
		}
		m := workflowUses.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		uses++
		ref := m[1]
		if !pinnedAction.MatchString(ref) {
			t.Errorf("%s: action %q is not pinned to a 40-character commit SHA", name, ref)
		}
		if strings.HasPrefix(ref, "actions/checkout@") {
			checkouts++
		}
	}
	if uses == 0 {
		t.Errorf("%s: no actions to pin", name)
	}
	if checkouts != persistFalse {
		t.Errorf("%s: %d checkout(s) but %d persist-credentials: false", name, checkouts, persistFalse)
	}
	if runsOn == 0 || timeouts != runsOn {
		t.Errorf("%s: %d runs-on and %d timeout-minutes; every job needs a timeout", name, runsOn, timeouts)
	}
}

func TestReleaseConcurrencyIsPerTag(t *testing.T) {
	text := workflowText(t, "release.yml")
	_, rest, ok := strings.Cut(text, "\nconcurrency:\n")
	if !ok {
		t.Fatal("release.yml has no workflow concurrency group")
	}
	block, _, _ := strings.Cut(rest, "\n\n")
	for _, want := range []string{
		"  group: release-${{ github.ref }}",
		"  cancel-in-progress: false",
	} {
		if !strings.Contains("\n"+block+"\n", "\n"+want+"\n") {
			t.Errorf("release concurrency must serialize each tag without canceling other tags; missing %q", want)
		}
	}
}

// Everything `make artifacts` writes into dist/ has to be uploaded, or the
// file it built for a release never reaches one. checksums.txt is what
// `gauntlet update` verifies an asset against, sbom.json is the inventory of
// what shipped, and LICENSE is the text of the grant the binaries are offered
// under, which a consumer who installs the binary alone has nowhere else to
// read.
func TestReleaseUploadsEveryArtifact(t *testing.T) {
	text := workflowText(t, "release.yml")
	var uploads int
	for line := range strings.SplitSeq(text, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "dist/gauntlet_*") {
			continue
		}
		uploads++
		for _, want := range []string{"dist/checksums.txt", "dist/sbom.json", "dist/LICENSE"} {
			if !strings.Contains(line, want) {
				t.Errorf("release upload is missing %s: %s", want, strings.TrimSpace(line))
			}
		}
	}
	if uploads != 1 {
		t.Errorf("release.yml has %d upload lines, want 1 (a repaired draft and a first publish share it)", uploads)
	}
}

func TestReleaseWriteTokenIsPublishOnly(t *testing.T) {
	text := workflowText(t, "release.yml")
	if !strings.Contains(text, "GITHUB_TOKEN: \"\"") || !strings.Contains(text, "GH_TOKEN: \"\"") {
		t.Fatal("release job must clear GITHUB_TOKEN and GH_TOKEN so make release and the smoke test cannot use the write token")
	}
	publish := strings.Index(text, "name: Publish")
	if publish < 0 {
		t.Fatal("release.yml has no Publish step")
	}
	// One read-only step runs before the build and asks the API which versions
	// are already published; it needs the token to do that. The build steps
	// between the two must not see it, so the token is granted to the guard
	// and to Publish, and to nothing in between.
	guard := strings.Index(text, "name: Refuse a tag that is not a new release")
	build := strings.Index(text, "name: Build every platform")
	if guard < 0 || build < 0 {
		t.Fatal("release.yml must refuse a tag that is not a new release before it builds anything")
	}
	before, after := text[:guard], text[build:publish]
	if strings.Contains(before, "github.token") {
		t.Fatal("github.token must not appear before the step that reads the published versions")
	}
	if !strings.Contains(text[guard:build], "GH_TOKEN: ${{ github.token }}") {
		t.Fatal("the guard step must set GH_TOKEN from github.token; gh reads the published releases with it")
	}
	if strings.Contains(after, "github.token") {
		t.Fatal("github.token must not appear between the build and the Publish step")
	}
	if !strings.Contains(text[publish:], "GH_TOKEN: ${{ github.token }}") {
		t.Fatal("Publish must set GH_TOKEN from github.token")
	}
}

// Every job in every workflow runs code that inherits its environment: the
// test suite spawns the agent CLIs a contributor has installed, the scripts
// job resolves and executes four tools from PyPI, vulnscan runs govulncheck
// from the module proxy, and the dist jobs build and run what they built. No
// step outside the release job's Publish needs a token (checkout persists
// none, and everything else reaches the module proxy, PyPI, or the advisory
// database), so every job clears both names and the write-capable token stays
// confined to the step that publishes. A job added later is covered by this
// reading every file rather than by remembering to extend a list.
func TestEveryJobClearsTheTokenItsProcessesInherit(t *testing.T) {
	root := moduleRoot(t)
	dir := filepath.Join(root, ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var jobs int
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		name := ent.Name()
		for job, block := range workflowJobs(workflowText(t, name)) {
			jobs++
			for _, want := range []string{`GITHUB_TOKEN: ""`, `GH_TOKEN: ""`} {
				if !strings.Contains(block, want) {
					t.Errorf("%s: job %s must carry %s; every step in it runs code that inherits this environment", name, job, want)
				}
			}
		}
	}
	if jobs == 0 {
		t.Fatal("no workflow jobs to check")
	}
}

// The scripts job resolves and executes four tools from PyPI through uvx.
// Pinning each version leaves the index that serves them to the runner
// image: an ambient index would choose where a pinned version resolves
// from, so the job verdict would depend on the runner image rather than
// on this commit. The Makefile closes the same hole for make
// check-scripts (UV_INDEX_URL named, UV_DEFAULT_INDEX, PIP_INDEX_URL,
// and UV_EXTRA_INDEX_URL emptied, UV_INDEX_STRATEGY pinned to
// first-index); this job carries the same closes for its direct uvx
// steps. UV_INDEX_STRATEGY is pinned rather than emptied because uv
// parses the env value as its enum: "" is a hard error, not the default.
// SHELLCHECK_OPTS and NODE_OPTIONS are emptied alongside them, matching
// the Makefile close, so an ambient --exclude cannot silence the direct
// shellcheck lint and an ambient --require cannot inject into the direct
// `node --check`, and UV_PYTHON is emptied so an ambient interpreter pin
// cannot run the direct uvx tools on a different interpreter than
// setup-uv's pinned python-version. The same job also reaches the pinned
// wrangler and Biome fetches through `make site-check check-web`, so it carries the
// Makefile's npm registry close too: without npm_config_registry named
// outright, an ambient registry serves those pinned versions from
// elsewhere under their pins' names.
func TestScriptsJobPinsTheIndexItsToolsResolveFrom(t *testing.T) {
	jobs := workflowJobs(workflowText(t, "ci.yml"))
	block, ok := jobs["scripts"]
	if !ok {
		t.Fatal("ci.yml has no scripts job")
	}
	for _, want := range []string{
		"UV_INDEX_URL: \"https://pypi.org/simple\"",
		"UV_DEFAULT_INDEX: \"\"",
		"PIP_INDEX_URL: \"\"",
		"UV_EXTRA_INDEX_URL: \"\"",
		"UV_INDEX_STRATEGY: \"first-index\"",
		"SHELLCHECK_OPTS: \"\"",
		"NODE_OPTIONS: \"\"",
		"UV_PYTHON: \"\"",
		"npm_config_registry: \"https://registry.npmjs.org/\"",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("scripts job must carry %s; an ambient index would choose where its pinned uvx tools resolve from", want)
		}
	}
	if strings.Contains(block, "UV_CONFIG_FILE:") {
		t.Error("scripts job must not name UV_CONFIG_FILE: setup-uv caching reads the runner config")
	}
}

var jobName = regexp.MustCompile(`^[a-z][a-z0-9_-]*:$`)

// workflowJobs maps each job name in a workflow to its block. A job key sits
// at exactly two spaces of indent and nothing else, which is what keeps a
// shell keyword inside a `run: |` body from reading as one.
func workflowJobs(text string) map[string]string {
	jobs := map[string]string{}
	blocks := map[string]*strings.Builder{}
	inJobs, name := false, ""
	for line := range strings.SplitSeq(text, "\n") {
		switch {
		case line == "jobs:":
			inJobs = true
		case !inJobs:
			continue
		case line == "" || line[0] != ' ':
			// The next top-level key ends the section.
			if line != "" {
				inJobs = false
			}
		case jobName.MatchString(strings.TrimPrefix(line, "  ")) && !strings.HasPrefix(line, "   "):
			name = strings.TrimSuffix(strings.TrimPrefix(line, "  "), ":")
			blocks[name] = &strings.Builder{}
		case name != "":
			blocks[name].WriteString(line)
			blocks[name].WriteString("\n")
		}
	}
	for job, b := range blocks {
		jobs[job] = b.String()
	}
	return jobs
}

// A tag is the only review the bytes behind it can get: the release job runs
// the suite but not the pull-request gates, and `update` and the README install
// both serve the tag. CONTRIBUTING says to cut it from a commit main carries,
// so the workflow has to be what makes that true.
func TestReleaseRefusesATagThatIsNotOnMain(t *testing.T) {
	text := workflowText(t, "release.yml")
	if !strings.Contains(text, "fetch-depth: 0") {
		t.Error("release checkout must fetch the full history; the ancestry check reads main")
	}
	if !strings.Contains(text, "git merge-base --is-ancestor HEAD origin/main") {
		t.Error("release job must refuse a tag whose commit origin/main does not carry")
	}
	build := strings.Index(text, "name: Build every platform")
	check := strings.Index(text, "name: Refuse a tag that is not a new release")
	if check < 0 {
		t.Fatal("release.yml has no guard step")
	}
	if check > build {
		t.Error("check the tag before building; the build is the expensive half")
	}
	if !strings.Contains(text, "make release VERSION=") {
		t.Error("release job must build through make release, which runs check and the suite")
	}
}

func TestReleaseKeepsPublishedVersionsImmutable(t *testing.T) {
	text := workflowText(t, "release.yml")
	for _, want := range []string{"--draft", "--json isDraft", `if [ "$draft" == false ]`} {
		if !strings.Contains(text, want) {
			t.Errorf("release.yml must publish through a draft and refuse to overwrite a published release; missing %q", want)
		}
	}
}

func TestReleasePublicationClassification(t *testing.T) {
	text := workflowText(t, "release.yml")
	_, step, ok := strings.Cut(text, "- name: Publish\n")
	if !ok {
		t.Fatal("release.yml has no Publish step")
	}
	_, body, ok := strings.Cut(step, "        run: |\n")
	if !ok {
		t.Fatal("Publish step has no shell body")
	}
	// Publish is stamped like the other release shells, but its `set -e`
	// is folded by hand: every `gh` after the view folds into rc and runs
	// only while rc is still 0, so a failed `gh release upload` cannot fall
	// through and publish the release anyway over assets that never landed,
	// and the already-published refusal sets rc rather than exiting before
	// the elapsed line. The stamp is part of the stamped-step shape
	// testStampedStepsFailClosed counts, so this body must carry exactly
	// one stamp and one `exit "$rc"`.
	if !strings.Contains(body, "          set +e\n          started=$(date +%s)\n          rc=0\n") {
		t.Fatal("Publish must stamp its start and fold its statuses into rc before any gh call; under plain `set -e` its refusal and a failed upload printed no elapsed")
	}
	if !strings.Contains(body, "release publish: wall") || !strings.Contains(body, `exit "$rc"`) {
		t.Fatal("Publish must print its elapsed line and exit the captured status like the other stamped release steps")
	}
	var script strings.Builder
	script.WriteString(`gh() {
  printf '%s\n' "$*" >> gh.log
  if [ "$2" = "$FAIL" ]; then echo "HTTP 502" >&2; return 1; fi
  if [ "$2" = list ]; then printf '%s\n' "$RELEASE_STATE"; fi
}
`)
	for line := range strings.SplitSeq(body, "\n") {
		if line == "" {
			continue
		}
		code, ok := strings.CutPrefix(line, "          ")
		if !ok {
			break
		}
		script.WriteString(code + "\n")
	}
	for _, tc := range []struct {
		tag        string
		prerelease string
	}{
		{"v1.2.3", "false"},
		{"v1.2.3-rc.1", "true"},
		{"v1.2.3-rc.1+build.4", "true"},
		{"v1.2.3+build-4", "false"},
	} {
		for _, state := range []string{"none", "true", "false", "fail list", "fail create", "fail upload"} {
			t.Run(tc.tag+"/"+state, func(t *testing.T) {
				state, fail := state, ""
				if _, after, ok := strings.Cut(state, "fail "); ok {
					state, fail = "none", after
				}
				dir := t.TempDir()
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, "bash", "-e", "-o", "pipefail", "-c", script.String())
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GITHUB_REF_NAME="+tc.tag, "RELEASE_STATE="+state, "FAIL="+fail)
				out, err := cmd.CombinedOutput()
				calls := readRepoFile(t, filepath.Join(dir, "gh.log"))
				if fail != "" {
					// The failed call is the last one.
					last := calls[strings.LastIndexByte(strings.TrimSpace(calls), '\n')+1:]
					if err == nil || !strings.HasPrefix(last, "release "+fail+" ") {
						t.Fatalf("a failed %s must end the step: err=%v, calls=%s", fail, err, calls)
					}
					return
				}
				if state == "false" {
					if err == nil || !strings.Contains(string(out), "already published") {
						t.Fatalf("published release must be refused: err=%v, output=%s", err, out)
					}
					if strings.Count(calls, "\n") != 1 {
						t.Fatalf("published release was mutated: %s", calls)
					}
					return
				}
				if err != nil {
					t.Fatalf("publish: %v: %s", err, out)
				}
				var published bool
				for call := range strings.SplitSeq(calls, "\n") {
					if strings.Contains(call, "--draft=false") {
						published = true
						if !strings.Contains(call, "--prerelease="+tc.prerelease) {
							t.Errorf("publication must set prerelease=%s: %s", tc.prerelease, call)
						}
					}
				}
				if !published {
					t.Fatalf("release stayed a draft: %s", calls)
				}
			})
		}
	}
}

// A tag is the whole release process, and two mistakes in one reach the
// publish step with a valid CHANGELOG section beside them. An older tag than
// the newest published becomes `releases/latest`, which is what both
// `gauntlet update` and the README install resolve, so every consumer is
// handed an older version, and the immutability rule then refuses to put it
// back. A tag on a commit main does not carry publishes code the next release
// from main reverts. The guard is what reads both facts.
func TestReleaseRefusesAStaleOrUnmergedTag(t *testing.T) {
	text := workflowText(t, "release.yml")
	_, step, ok := strings.Cut(text, "- name: Refuse a tag that is not a new release\n")
	if !ok {
		t.Fatal("release.yml has no step refusing a tag that is not a new release")
	}
	_, body, ok := strings.Cut(step, "        run: |\n")
	if !ok {
		t.Fatal("the guard step has no shell body")
	}
	var guard strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if line == "" {
			continue
		}
		code, ok := strings.CutPrefix(line, "          ")
		if !ok {
			break
		}
		guard.WriteString(code + "\n")
	}

	const (
		onMain    = "a tag main carries, newer than what is published"
		stale     = "a tag main carries, older than what is published"
		offMain   = "a tag newer than what is published, on a commit main lacks"
		candidate = "a release candidate, which sorts below its final"
	)
	const published = "v1.3.0\nv1.2.0"
	cases := []struct {
		name      string
		tag       string
		published string // "" makes the listing fail
		side      bool
		wantErr   string
	}{
		{onMain, "v1.4.0", published, false, ""},
		{stale, "v1.2.0", published, false, "older than the published v1.3.0"},
		{offMain, "v1.4.0", published, true, "origin/main does not carry"},
		{candidate, "v1.4.0-rc.1", published, false, ""},
		{"a second candidate", "v1.4.0-rc.2", "v1.4.0-rc.1\n" + published, false, ""},
		{"the tenth candidate", "v1.4.0-rc.10", "v1.4.0-rc.9\n" + published, false, ""},
		{"a candidate older than the last", "v1.4.0-rc.9", "v1.4.0-rc.10\n" + published, false, "older than the published v1.4.0-rc.10"},
		{"a candidate of a published release", "v1.3.0-rc.1", published, false, "older than the published v1.3.0"},
		{"a listing that fails", "v1.2.0", "", false, "cannot read the published releases"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, sha := releaseGuardRepo(t, tc.side)
			// gh is the only part of the guard that leaves the machine, and
			// the answer it would give is the whole question: it prints the
			// published tags the way the real --jq filter does, and the tag of
			// a draft unless told not to.
			var script strings.Builder
			script.WriteString(`gh() {
  [ -n "$PUBLISHED" ] || return
  case " $* " in *" --exclude-drafts "*) ;; *) echo v9.0.0 ;; esac
  printf '%s\n' "$PUBLISHED"
}
`)
			script.WriteString(guard.String())
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "-c", script.String())
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GITHUB_REF_NAME="+tc.tag,
				"GITHUB_SHA="+sha,
				"PUBLISHED="+tc.published,
			)
			out, err := cmd.CombinedOutput()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("guard refused a publishable tag: err=%v, output=%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), tc.wantErr) {
				t.Fatalf("guard must fail with %q: err=%v, output=%s", tc.wantErr, err, out)
			}
		})
	}
}

// releaseGuardRepo builds what the guard reads: a clone whose origin is a bare
// repository, a commit main carries, and a tagged commit either on main or on a
// branch of it. It returns the checkout and the tagged commit, the two things
// the guard resolves.
func releaseGuardRepo(t *testing.T, offMain bool) (dir, sha string) {
	t.Helper()
	root := t.TempDir()
	upstream := filepath.Join(root, "upstream.git")
	run := func(dir string, args ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	run(root, "init", "--quiet", "--bare", "--initial-branch=main", upstream)
	work := filepath.Join(root, "work")
	run(root, "clone", "--quiet", upstream, work)
	run(work, "config", "user.email", "release@example.com")
	run(work, "config", "user.name", "Release Test")
	run(work, "commit", "--quiet", "--allow-empty", "-m", "on main")
	run(work, "push", "--quiet", "origin", "main")
	if offMain {
		run(work, "checkout", "--quiet", "-b", "side")
	}
	run(work, "commit", "--quiet", "--allow-empty", "-m", "tagged")
	if !offMain {
		run(work, "push", "--quiet", "origin", "main")
	}
	tagged := strings.TrimSpace(runCapture(t, work, "git", "rev-parse", "HEAD"))
	return work, tagged
}

func runCapture(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v", strings.Join(args, " "), err)
	}
	return string(out)
}

func TestReleaseRejectsEmptyNotes(t *testing.T) {
	text := workflowText(t, "release.yml")
	_, step, ok := strings.Cut(text, "- name: Extract this version's CHANGELOG section\n")
	if !ok {
		t.Fatal("release.yml has no release notes step")
	}
	_, body, ok := strings.Cut(step, "        run: |\n")
	if !ok {
		t.Fatal("release notes step has no shell body")
	}
	var script strings.Builder
	for line := range strings.SplitSeq(body, "\n") {
		if line == "" {
			continue
		}
		code, ok := strings.CutPrefix(line, "          ")
		if !ok {
			break
		}
		script.WriteString(code + "\n")
	}
	for _, tc := range []struct {
		name      string
		changelog string
		want      string
	}{
		{"valid", "## Unreleased\n\n## 1.2.3\n\n### Fixed\n\n- Preserve settings.\n\n## 1.2.2\n- Older fix.\n", "\n### Fixed\n\n- Preserve settings.\n\n"},
		{"final section", "## 1.2.3\n\n### Fixed\n- Preserve settings.\n", "\n### Fixed\n- Preserve settings.\n"},
		{"bullet without a group", "## 1.2.3\n- Preserve settings.\n", ""},
		{"missing", "## 1.2.2\n- Older fix.\n", ""},
		{"empty", "## 1.2.3\n", ""},
		{"headings only", "## 1.2.3\n\n### Added\n\n### Fixed\n\n", ""},
		{"indented heading", "## 1.2.3\n  ### Fixed\n", ""},
		{"prose", "## 1.2.3\nNo changes since 1.2.2.\n", ""},
		{"blank", "## 1.2.3\n\n\n", ""},
		{"whitespace", "## 1.2.3\n \t \n\t\n", ""},
		{"next section", "## 1.2.3\n\n## 1.2.2\n- Older fix.\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(tc.changelog), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "bash", "-e", "-o", "pipefail", "-c", script.String())
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "GITHUB_REF_NAME=v1.2.3")
			out, err := cmd.CombinedOutput()
			if tc.want == "" {
				if err == nil || !strings.Contains(string(out), "CHANGELOG.md") {
					t.Fatalf("empty release notes must fail with a changelog error: err=%v, output=%s", err, out)
				}
				return
			}
			if err != nil {
				t.Fatalf("extract notes: %v: %s", err, out)
			}
			got := readRepoFile(t, filepath.Join(dir, "dist", "notes.md"))
			if got != tc.want {
				t.Fatalf("notes = %q, want %q", got, tc.want)
			}
		})
	}
}

// `artifacts` depends on `dist` and both targets are phony, so a `make dist`
// step of its own ahead of `make artifacts` cross-compiles every platform a
// second time, cold, on every push. One build per job is the difference
// between the job fitting its timeout and not. The long gate steps
// (`artifacts`, `repro`, and vulnscan's `make vuln`) are block bodies
// stamped like the test job's, so a slow cross-compile or cold repro
// leaves a start/wall beside the test legs' kept logs; an unstamped
// one-line `run: make <target>` passes `make check-workflow-shell` but
// prints no elapsed, so the chain that ends last has no recorded time.
func TestDistJobCrossCompilesEveryPlatformOnce(t *testing.T) {
	text := workflowText(t, "ci.yml")
	if !strings.Contains(text, "make artifacts VERSION=ci") || strings.Count(text, "make artifacts VERSION=ci") != 2 {
		t.Fatal("dist and repro-macos jobs must build the platform binaries through `make artifacts`, which depends on dist, once each")
	}
	if strings.Contains(text, "run: make artifacts") || strings.Contains(text, "run: make repro") {
		t.Error("dist/repro steps must be stamped block bodies like the test job's; a one-line `run: make` prints no start/elapsed")
	}
	for _, want := range []string{"artifacts: wall", "repro: wall"} {
		if n := strings.Count(text, want); n != 2 {
			t.Errorf("ci.yml has %d %q lines, want 2 (dist and repro-macos, one stamped wall each)", n, want)
		}
	}
	if strings.Contains(text, "run: make dist VERSION=ci") {
		t.Fatal("dist job must not run `make dist` before `make artifacts`; both are phony, so that cross-compiles every platform twice")
	}
	vuln := workflowText(t, "vulnscan.yml")
	if !strings.Contains(vuln, "make vuln") || strings.Contains(vuln, "run: make vuln") || !strings.Contains(vuln, "vuln: wall") {
		t.Error("vulnscan's `make vuln` must be a stamped block body like the test job's; unstamped it leaves no start/elapsed in the scan leg")
	}
}

// `artifacts` writes checksums.txt with `sha256sum` where it exists and falls
// back to `shasum -a 256` where it does not, and verifies it through the same
// pair. macOS is the only runner that takes the fallback, so a job that runs
// `artifacts` only under Ubuntu leaves the BSD half of both branches written
// but never executed, and the release cut by a macOS maintainer is the one
// that finds out. The coverage has to be pinned, not remembered.
func TestReproMacosJobRunsTheBSDArtifactBranches(t *testing.T) {
	text := workflowText(t, "ci.yml")
	job, ok := workflowJob(text, "repro-macos")
	if !ok {
		t.Fatal("ci.yml has no repro-macos job to cover the BSD branches of `make artifacts`")
	}
	if !strings.Contains(job, "runs-on: macos-15") {
		t.Error("repro-macos must run on macos-15; it is the runner that has no sha256sum")
	}
	for _, want := range []string{"make artifacts VERSION=ci", "make smoke VERSION=ci", "artifacts: wall", "repro: wall"} {
		if !strings.Contains(job, want) {
			t.Errorf("repro-macos must run %q; the BSD half of it is otherwise never executed (or, for the wall lines, leaves no recorded time)", want)
		}
	}
}

// workflowJob returns the body of one top-level job block, the lines from its
// name to the next line at the job's own indent.
func workflowJob(text, name string) (string, bool) {
	lines := strings.Split(text, "\n")
	start := -1
	for i, line := range lines {
		if line == "  "+name+":" {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	for i := start + 1; i < len(lines); i++ {
		if lines[i] != "" && !strings.HasPrefix(lines[i], "    ") {
			return strings.Join(lines[start:i], "\n"), true
		}
	}
	return strings.Join(lines[start:], "\n"), true
}

// The dist job must run the host binary it just built, not only link it.
// Asking the Makefile for that check is what keeps the job from carrying a
// second copy of it: `make smoke` resolves the asset through host-artifact and
// runs it. A job that inlines the comparison again is the drift this pins.
func TestDistJobSmokeTestsHostBinary(t *testing.T) {
	text := workflowText(t, "ci.yml")
	if !strings.Contains(text, "make smoke VERSION=ci") {
		t.Fatal("dist job must run `make smoke VERSION=ci`, the check that runs the binary dist built")
	}
	if strings.Contains(text, `"$binary" version`) {
		t.Fatal("dist job must not inline the version check; make smoke owns it")
	}
}

// A manual run and the push it repeats resolve to the same ref, so a workflow
// that can be dispatched by hand and cancels superseded runs needs the event
// in its group: without it, repeating a failed run stops the run it was asked
// to repeat. Read over every workflow, so the next one added is covered.
func TestManualDispatchIsNotCancelledByTheRunItRepeats(t *testing.T) {
	dir := filepath.Join(moduleRoot(t), ".github", "workflows")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".yml") {
			continue
		}
		name := ent.Name()
		text := workflowText(t, name)
		if !strings.Contains(text, "workflow_dispatch:") {
			continue
		}
		if !strings.Contains(text, "cancel-in-progress: true") {
			continue
		}
		if !strings.Contains(text, "github.event_name") {
			t.Errorf("%s: a workflow that can be dispatched by hand and cancels superseded runs must put github.event_name in its concurrency group", name)
		}
	}
}

// The three tag sets and two platforms are a matrix whose cells are selected by
// `if:` conditions on the test and cover steps, and a condition that stops
// matching one of them drops a build configuration off the gate with nothing
// red: the job still runs, on the cells that survived. So the matrix and its
// conditions are read and evaluated here rather than trusted to the comments
// beside them.
func TestTestJobRunsTheSuiteOnEveryMatrixCell(t *testing.T) {
	job := workflowJobs(workflowText(t, "ci.yml"))["test"]
	if job == "" {
		t.Fatal("ci.yml has no test job")
	}
	oses := matrixAxis(t, job, "os")
	tags := matrixAxis(t, job, "tags")
	if want := []string{"ubuntu-24.04", "macos-15"}; !slices.Equal(oses, want) {
		t.Errorf("test job os axis = %q, want %q", oses, want)
	}
	// The empty entry is the third configuration: transcripts without the
	// database driver. It is the one a reader drops as a typo, and a matrix
	// without it tests a build nothing ships.
	if want := []string{"sqlite", "", "notoktop"}; !slices.Equal(tags, want) {
		t.Errorf("test job tags axis = %q, want %q", tags, want)
	}

	steps := conditionalMakeSteps(job)
	if len(steps) == 0 {
		t.Fatal("test job has no conditional make step")
	}
	for _, os := range oses {
		var checked bool
		for _, tag := range tags {
			cell := map[string]string{"os": os, "tags": tag}
			var suite bool
			for _, step := range steps {
				run, err := evalWorkflowCondition(step.ifExpr, cell)
				if err != nil {
					t.Fatalf("step %q on %s/%q: %v", step.target, os, tag, err)
				}
				if !run {
					continue
				}
				if step.target == "test" || step.target == "cover" {
					suite = true
				}
				if step.target == "check" {
					checked = true
				}
			}
			if !suite {
				t.Errorf("%s/%s: no cell runs the suite; this build configuration is untested and the job is still green", os, tag)
			}
		}
		if !checked {
			t.Errorf("%s: no cell runs make check", os)
		}
	}
	// Every conditional make step must name its skip in the log of the cells
	// it does not run in: GitHub prints no line for an `if:`-skipped step, so a
	// dropped leg reads as an ordinary green cell unless a paired echo says
	// what was skipped and where it runs instead. Pairing is by target name in
	// both the echo's step name and its body.
	for _, step := range steps {
		if step.ifExpr == "true" {
			continue
		}
		name := "make " + step.target + " skipped here"
		found := false
		for line := range strings.SplitSeq(job, "\n") {
			if strings.Contains(line, name) || strings.Contains(line, "skipped: make "+step.target) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("test job step %q (if: %s) has no skip-naming echo; a cell skipping it prints nothing", step.target, step.ifExpr)
		}
	}
}

var (
	matrixAxisList = regexp.MustCompile(`(?m)^\s+` + `(\w+):\s*\[([^\]]*)\]\s*$`)
	stepRun        = regexp.MustCompile(`^\s+- run: make (\w+)`)
	stepRunBlock   = regexp.MustCompile(`^\s+- run:\s*\|`)
	// A stamped block prefixes the make line with its status capture
	// (`rc=0; make check || rc=$?`, so a failure still prints elapsed);
	// the target is read after that prefix as well as bare.
	blockMakeLine = regexp.MustCompile(`^\s+(?:rc=0;\s*)?make (\w+)`)
)

// matrixAxis reads one `key: [a, b]` list out of a job's matrix.
func matrixAxis(t *testing.T, job, key string) []string {
	t.Helper()
	for _, m := range matrixAxisList.FindAllStringSubmatch(job, -1) {
		if m[1] != key {
			continue
		}
		var out []string
		for item := range strings.SplitSeq(m[2], ",") {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, unquoteWorkflowLiteral(item))
			}
		}
		if len(out) == 0 {
			t.Fatalf("matrix axis %q is empty", key)
		}
		return out
	}
	t.Fatalf("test job matrix has no %q axis", key)
	return nil
}

type makeStep struct{ target, ifExpr string }

// conditionalMakeSteps pairs each `- run: make <target>` with the `if:` on the
// line below it. A step with no condition runs in every cell and carries the
// empty expression, which evaluates to true. A block `- run: |` body is read
// the same way: the first `make <target>` line inside it is the step's
// target, and its `if:` follows the body. A block with no make line (the
// skip echoes, the gate-timings summary) matches nothing here, so it cannot
// pose as a suite step.
func conditionalMakeSteps(job string) []makeStep {
	var steps []makeStep
	lines := strings.Split(job, "\n")
	for i, raw := range lines {
		target := ""
		if m := stepRun.FindStringSubmatch(raw); m != nil {
			target = m[1]
		} else if stepRunBlock.MatchString(raw) {
			for _, body := range lines[i+1:] {
				if strings.HasPrefix(body, "        if:") {
					break
				}
				if strings.HasPrefix(body, "      - ") {
					break
				}
				if m := blockMakeLine.FindStringSubmatch(body); m != nil {
					target = m[1]
					break
				}
			}
		}
		if target == "" {
			continue
		}
		step := makeStep{target: target, ifExpr: "true"}
		for _, next := range lines[i+1:] {
			trimmed := strings.TrimSpace(next)
			if after, ok := strings.CutPrefix(trimmed, "if:"); ok {
				step.ifExpr = strings.TrimSpace(after)
				break
			}
			if trimmed == "" {
				break
			}
		}
		steps = append(steps, step)
	}
	return steps
}

func unquoteWorkflowLiteral(s string) string {
	if len(s) >= 2 && (s[0] == '\'' && s[len(s)-1] == '\'' || s[0] == '"' && s[len(s)-1] == '"') {
		return s[1 : len(s)-1]
	}
	return s
}

// evalWorkflowCondition evaluates the flat subset of GitHub's expression
// grammar the workflows use: `||`, `&&`, and a `==` or `!=` against
// matrix.tags, matrix.os, or runner.os. Anything else is an error rather than
// a guess, so a condition written in a form this does not model fails the
// suite instead of being read as true.
func evalWorkflowCondition(expr string, cell map[string]string) (bool, error) {
	// Spacing around the operators is the only thing separating a comparison
	// into three fields, so it goes before the expression is split.
	expr = strings.Join(strings.Fields(expr), "")
	for or := range strings.SplitSeq(expr, "||") {
		all := true
		for factor := range strings.SplitSeq(or, "&&") {
			v, err := evalWorkflowFactor(factor, cell)
			if err != nil {
				return false, err
			}
			all = all && v
		}
		if all {
			return true, nil
		}
	}
	return false, nil
}

func evalWorkflowFactor(factor string, cell map[string]string) (bool, error) {
	negate := false
	if rest, ok := strings.CutPrefix(factor, "!"); ok {
		negate, factor = true, strings.TrimSpace(rest)
	}
	var value bool
	switch factor {
	case "true":
		value = true
	case "false":
		value = false
	default:
		if operand, known := workflowOperand(factor); known {
			// A bare operand is GitHub's truthiness, and the empty string is
			// false, which is the one matrix value that reads either way.
			value = operand(cell) != "" && operand(cell) != "false"
			return value != negate, nil
		}
		var ok bool
		if value, ok = compareWorkflowOperand(factor, cell); !ok {
			return false, fmt.Errorf("cannot evaluate %q: this reader covers `||`, `&&`, and == / != against matrix.tags, matrix.os, and runner.os", factor)
		}
	}
	return value != negate, nil
}

func compareWorkflowOperand(factor string, cell map[string]string) (bool, bool) {
	for _, op := range []string{"!=", "=="} {
		left, right, found := strings.Cut(factor, op)
		if !found {
			continue
		}
		lhs, ok := workflowOperandValue(strings.TrimSpace(left), cell)
		if !ok {
			return false, false
		}
		rhs, ok := workflowOperandValue(strings.TrimSpace(right), cell)
		if !ok {
			return false, false
		}
		return (lhs == rhs) == (op == "=="), true
	}
	return false, false
}

func workflowOperandValue(operand string, cell map[string]string) (string, bool) {
	if read, ok := workflowOperand(operand); ok {
		return read(cell), true
	}
	if literal, err := strconv.Unquote(operand); err == nil {
		return literal, true
	}
	return unquoteWorkflowLiteral(operand), true
}

// workflowOperand resolves the context references a condition can read. A
// literal resolves to a constant instead, and reports false, so a bare
// `matrix.tags` is not mistaken for the word.
func workflowOperand(operand string) (func(map[string]string) string, bool) {
	switch operand {
	case "matrix.tags":
		return func(cell map[string]string) string { return cell["tags"] }, true
	case "matrix.os":
		return func(cell map[string]string) string { return cell["os"] }, true
	case "runner.os":
		return func(cell map[string]string) string { return runnerOS(cell["os"]) }, true
	}
	return nil, false
}

// runnerOS maps a runner image to the value GitHub gives `runner.os`, which is
// what the workflow's own condition compares against.
func runnerOS(image string) string {
	if strings.HasPrefix(image, "macos") {
		return "macOS"
	}
	return "Linux"
}

// The reader decides which matrix cells run the suite, so its reading of a
// condition is what the check above rests on. Every form the workflows use is
// pinned here, including the two where GitHub's truthiness and the empty
// matrix value meet.
func TestWorkflowConditionReader(t *testing.T) {
	linux := map[string]string{"os": "ubuntu-24.04", "tags": "sqlite"}
	empty := map[string]string{"os": "ubuntu-24.04", "tags": ""}
	mac := map[string]string{"os": "macos-15", "tags": ""}
	for _, tc := range []struct {
		expr string
		cell map[string]string
		want bool
	}{
		{`matrix.tags == 'sqlite'`, linux, true},
		{`matrix.tags == 'sqlite'`, empty, false},
		{`matrix.tags != 'sqlite' || runner.os != 'Linux'`, mac, true},
		{`matrix.tags != 'sqlite' || runner.os != 'Linux'`, linux, false},
		{`matrix.tags != 'sqlite' && runner.os != 'Linux'`, mac, true},
		{`matrix.tags == 'sqlite' && runner.os == 'Linux'`, linux, true},
		{`matrix.tags == 'sqlite' && runner.os == 'Linux'`, empty, false},
		{`matrix.tags == 'sqlite' && runner.os == 'Linux'`, mac, false},
		{`runner.os == 'macOS'`, mac, true},
		{`runner.os == 'macOS'`, linux, false},
		{`matrix.tags == 'sqlite'`, empty, false},
		{`!matrix.tags`, empty, true},
		{`matrix.tags == "sqlite"`, linux, true},
	} {
		got, err := evalWorkflowCondition(tc.expr, tc.cell)
		if err != nil {
			t.Errorf("%s: %v", tc.expr, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%s with %q = %v, want %v", tc.expr, tc.cell, got, tc.want)
		}
	}
	if _, err := evalWorkflowCondition("contains(github.event.pull_request.labels, 'x')", linux); err == nil {
		t.Error("a condition this reader does not model must be an error, not a verdict")
	}
}

func TestVulnscanUsesLocalTargetAndRunsOnMainGoModPush(t *testing.T) {
	text := workflowText(t, "vulnscan.yml")
	if !strings.Contains(text, "make vuln") || strings.Contains(text, "run: make vuln") {
		t.Fatal("vulnscan must use make vuln (in its stamped block body) so its local and CI invocations stay identical")
	}
	if !strings.Contains(text, "push:") || !strings.Contains(text, "branches: [main]") {
		t.Fatal("vulnscan must run on push to main, not only on pull requests and the weekly schedule")
	}
}

// govulncheck reports what is reachable from this code, so its inputs are the
// source and what go:embed compiles in, the Makefile and .go-version with the
// tool and toolchain pins, and every workflow, besides the manifests. A filter
// narrowed to go.mod and go.sum would leave a new call into a vulnerable module
// to the weekly run. Directories are named whole where a new file must count:
// rules/ (header.txt is no markdown), webassets, and the workflows.
func TestVulnscanTriggersCoverTheSourceItReasonsAbout(t *testing.T) {
	text := workflowText(t, "vulnscan.yml")
	_, after, ok := strings.Cut(text, "\non:")
	if !ok {
		t.Fatal("vulnscan.yml has no on: block")
	}
	on, _, _ := strings.Cut(after, "\npermissions:")
	paths := map[string][]string{}
	trigger := ""
	for line := range strings.SplitSeq(on, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		// A trigger is a key at the block's own indent; anything deeper
		// belongs to it, so `paths:` under pull_request is not read as a
		// second trigger.
		case strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && strings.HasSuffix(trimmed, ":"):
			trigger = strings.TrimSuffix(trimmed, ":")
		case strings.HasPrefix(trimmed, "- ") && trigger != "":
			paths[trigger] = append(paths[trigger], strings.Trim(trimmed[2:], `"`))
		}
	}
	for _, want := range []string{"pull_request", "push"} {
		if len(paths[want]) == 0 {
			t.Fatalf("vulnscan.yml has no %s path filter, so what it scans is unread", want)
		}
		for _, path := range []string{"go.mod", "go.sum", "**/*.go", "**/*.s", "internal/prompt/prompts/*.md", "internal/prompt/rules/*", "cmd/gauntlet/webassets/**", "Makefile", ".go-version", ".github/workflows/*"} {
			if !slices.Contains(paths[want], path) {
				t.Errorf("vulnscan.yml %s paths are %v, which do not include %q: the scan reports vulnerabilities reachable from this code, so its inputs are the source as well as the manifests, and a filter over the manifests alone skips the change that starts calling a vulnerable symbol",
					want, paths[want], path)
			}
		}
	}
}

// `make cover` keeps dist/coverage.log with the per-package times, but a file
// written on a hosted runner dies with it: no step uploaded it, so no run's
// times survived to read, and a failed or cancelled run kept none at all.
// The upload runs on the one leg that runs cover, always, so failures keep
// theirs; if-no-files-found warns because a run cancelled before cover
// writes its log has no record, and that absence is the signal.
//
// The other five legs run `make test`, whose kept log is dist/test.log: an
// upload covering only linux/sqlite left the macOS and bare/notoktop
// configurations with no times at all, so a slow package there was invisible.
// Both uploads run always and name their artifact by leg, because six legs
// upload in parallel under one run and a shared name would collide.
func TestCoverLogIsUploadedFromTheLegThatRunsCover(t *testing.T) {
	text := workflowText(t, "ci.yml")
	if !strings.Contains(text, "uses: actions/upload-artifact@") {
		t.Fatal("ci.yml uploads no artifact, so the kept coverage log dies with its runner")
	}
	for _, want := range []string{
		"if: always() && matrix.tags == 'sqlite' && runner.os == 'Linux'",
		"path: dist/coverage.log",
		"if: always() && !(matrix.tags == 'sqlite' && runner.os == 'Linux')",
		"path: dist/test.log",
		"if-no-files-found: warn",
		"retention-days: 30",
		"gate-timings-${{ github.run_id }}-${{ github.run_attempt }}-linux-sqlite",
		"${{ runner.os }}-${{ matrix.tags || 'bare' }}",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("ci.yml gate-timings upload missing %q: the kept log must reach a record a later run can read, including on failure", want)
		}
	}
	if n := strings.Count(text, "uses: actions/upload-artifact@"); n != 2 {
		t.Errorf("ci.yml has %d upload-artifact steps, want 2 (cover leg and test legs)", n)
	}
	// The gate steps are block bodies (`started=$(date +%s)` around the make
	// line) so each prints its wall time beside the make target's own
	// elapsed stamp in the kept log: without one, `check` (the step with no
	// kept log at all) leaves no start/elapsed a later run can compare.
	// The make line must capture its status (`|| rc=$?`) and the body exit
	// it after the echo: GitHub runs the body under `bash -e`, so a bare
	// `make ...` line stops the body on failure and the elapsed lines
	// below it never print, and the failed run, whose time matters most,
	// keeps no record. Pinned for every stamped step, ci.yml and
	// vulnscan.yml alike (TestDistJobCrossCompilesEveryPlatformOnce counts
	// the wall lines; this holds the failure path beside them).
	for _, target := range []string{"make check", "make test TAGS=", "make cover TAGS=", "uvx ruff@", "uvx yamllint@", "make check-workflow-shell", "make check-readme-shell", "make site-check", "make smoke VERSION=ci", "test -s dist/sbom.json"} {
		if !strings.Contains(text, "started=$(date +%s)") || !strings.Contains(text, target) {
			t.Errorf("ci.yml gate step %q is not wrapped in a started/elapsed stamp", target)
		}
	}
	testStampedStepsFailClosed(t, "ci.yml", text)
	testStampedStepsFailClosed(t, "vulnscan.yml", workflowText(t, "vulnscan.yml"))
	// A leg whose kept log never got written (cancelled before the suite)
	// must say so in its own output: the upload's `warn` is the only line
	// otherwise, and a reader of the leg sees a green cell with no record.
	summary := strings.Index(text, "name: gate timings summary")
	if summary < 0 {
		t.Fatal("ci.yml has no gate timings summary step; a leg with no kept log prints nothing about the missing record")
	}
	if !strings.Contains(text, "no kept log on this leg") {
		t.Error("ci.yml gate timings summary does not name the missing-log case in the leg's own output")
	}
	cover := strings.Index(text, "make cover TAGS=")
	upload := strings.Index(text, "name: Upload gate timings (linux/sqlite)")
	if cover < 0 || upload < 0 || upload < cover {
		t.Fatal("ci.yml must upload the coverage log after the cover step that writes it")
	}
	// The test-leg upload must sit after the step that writes dist/test.log:
	// an upload placed before `make test` reads a file that does not exist
	// yet and warns over the gap.
	test := strings.Index(text, "make test TAGS=")
	testUpload := strings.Index(text, "name: Upload gate timings (test legs)")
	if test < 0 || testUpload < 0 || testUpload < test {
		t.Fatal("ci.yml must upload the test log after the make test step that writes it")
	}
	// The summary sits after both uploads, so its kept/missing line reads
	// over the uploads that already ran; pin that it does not drift above
	// them (where it would claim a log below that this leg never uploads).
	if summary < cover || summary < testUpload {
		t.Fatal("ci.yml gate timings summary must sit after the suite steps and both uploads")
	}
}

// testStampedStepsFailClosed checks one workflow's stamped gate steps: each
// `started=$(date +%s)` block must capture its work's status, print elapsed
// after it, and exit that status, so a failing step still prints its time
// (under `bash -e` a bare command line would stop the body before the echo).
// The counts are pinned together, with captures counted per block rather
// than per file: a multi-command body (the shell script lint) captures once
// per command and guards each later command on the status so far, which is
// the same fail-closed shape with more captures than stamps. A capture
// outside a stamped block is the counted asymmetry the other way (an
// unstamped step that set rc but never printed its elapsed), so the guard
// requires each block to capture at least once and no capture to sit
// outside a block, which holds however many jobs a future edit stamps.
func testStampedStepsFailClosed(t *testing.T, name, text string) {
	t.Helper()
	stamps := strings.Count(text, "started=$(date +%s)")
	exits := strings.Count(text, `exit "$rc"`)
	if stamps == 0 {
		t.Fatalf("%s has no stamped gate step, so its elapsed pin below covers nothing", name)
	}
	if exits != stamps {
		t.Errorf("%s: %d stamped steps but %d `exit \"$rc\"` lines: every stamped step must print elapsed on failure too, then exit the captured status, or bash -e stops the body before the echo",
			name, stamps, exits)
	}
	// A step whose whole work is one test carries no `|| rc=$?` capture:
	// shellcheck reads `$?` after `||` on a condition as SC2319, so it
	// sets rc itself (`if ! test ...; then rc=1; fi`), which is the same
	// fail-closed shape. Either spelling counts as the capture, in a
	// block and before the first one alike.
	blocks := strings.Split(text, "started=$(date +%s)")
	for i, block := range blocks[1:] {
		if !strings.Contains(block, "|| rc=$?") && !strings.Contains(block, "then rc=1; fi") {
			t.Errorf("%s: stamped step %d captures no status; a failure under bash -e stops its body before the elapsed echo", name, i+1)
		}
	}
	if outside := strings.Count(blocks[0], "|| rc=$?") + strings.Count(blocks[0], "then rc=1; fi"); outside != 0 {
		t.Errorf("%s: %d status capture(s) sit before the first stamped step, outside any stamped block; an unstamped step prints no elapsed", name, outside)
	}
}

// The scripts job and the dist jobs' short steps are stamped like the Go
// gate's long ones. Before this, the scripts job ran ruff, ty, yamllint,
// both shell lints, the shell script lint, and site-check as one-line
// `run:` steps with no start or elapsed anywhere, and `make smoke` plus
// the sbom presence check in both dist jobs were one-liners too: a slow
// or failing scripts leg kept no per-step time to read, and a smoke
// failure printed no elapsed beside the artifacts/repro stamps around it.
// Every gate step in ci.yml now leaves a start/wall line, on failure as
// well as on success, and a one-line `run: make` or `run: uvx` left behind
// is the shape that regresses it.
func TestScriptsStepsAreStampedLikeTheGoGate(t *testing.T) {
	text := workflowText(t, "ci.yml")
	for _, want := range []string{
		"scripts ruff check: wall",
		"scripts ruff format: wall",
		"scripts ty: wall",
		"scripts yamllint: wall",
		"scripts check-workflow-shell: wall",
		"scripts check-readme-shell: wall",
		"scripts shell lint: wall",
		"scripts site-check: wall",
		"install image tools (Linux): wall",
		"install image and lint tools (macOS): wall",
		"smoke: wall",
		"sbom check: wall",
	} {
		if n := strings.Count(text, want); want == "smoke: wall" || want == "sbom check: wall" {
			if n != 2 {
				t.Errorf("ci.yml has %d %q lines, want 2 (dist and repro-macos)", n, want)
			}
		} else if n != 1 {
			t.Errorf("ci.yml has %d %q lines, want 1 (scripts job)", n, want)
		}
	}
	// The test job's image-tool installs are stamped like release.yml's
	// twin: apt/brew is the slowest fetch in the job's prefix, and
	// unstamped a failed or slow install kept no start/wall line beside
	// the check/test stamps that follow it. Each leg folds its commands
	// into rc and exits once, after its elapsed line (the macOS shellcheck
	// version print masks its own status on purpose, pinned below).
	for _, bare := range []string{
		"run: make smoke",
		"run: make site-check",
		"run: make check-workflow-shell",
		"run: make check-readme-shell",
		"run: uvx ruff",
		"run: uvx yamllint",
		"run: test -s dist/sbom.json",
	} {
		if strings.Contains(text, bare) {
			t.Errorf("ci.yml still runs %q unstamped: a one-line gate step prints no start/elapsed on failure", bare)
		}
	}
	// The shell script lint folds its commands into `rc` by hand: a bare
	// `exit 1` on the node drift would stop before the elapsed echo, and a
	// later `node --check` under a failed shellcheck would mask the first
	// failure. Pin the fold: drift sets `rc=1`, each check runs only while
	// `rc` is still 0, and the one exit is the captured status.
	scr, ok := workflowJob(text, "scripts")
	if !ok {
		t.Fatal("ci.yml has no scripts job")
	}
	for _, want := range []string{
		"rc=1\n",
		`node --check examples/zcode/macos/zcode-keyring.cjs || rc=$?`,
		"scripts shell lint: wall",
	} {
		if !strings.Contains(scr, want) {
			t.Errorf("ci.yml scripts shell lint step missing %q: its failure must still print elapsed and exit the captured status", want)
		}
	}
	if strings.Contains(scr, "exit 1\n") {
		t.Error("ci.yml scripts shell lint step still exits early on node drift, before its elapsed line")
	}
}

// The release job is a gate too: its extraction, tag-guard, build, and
// smoke steps ran unstamped (one-line `make release`, bare `exit 1` under
// `set -e`), so a failed or slow tag kept no start/wall record for the
// steps the ci.yml gate already stamps. Publish was the one left: it ran
// under `set -eu -o pipefail`, so its already-published refusal and a
// failed upload stopped the body before any elapsed line, and the step
// that ends the job kept no time beside the stamps before it. Every gate
// step now leaves a start/wall line on failure as well as on success,
// beside the `make release` suite's own kept log.
func TestReleaseStepsAreStampedLikeTheGoGate(t *testing.T) {
	text := workflowText(t, "release.yml")
	for _, want := range []string{
		"extract notes: wall",
		"tag guard: wall",
		"release build: wall",
		"release smoke: wall",
		"release install image tools: wall",
		"release publish: wall",
		"make release VERSION=",
	} {
		if n := strings.Count(text, want); n != 1 {
			t.Errorf("release.yml has %d %q lines, want 1", n, want)
		}
	}
	if strings.Contains(text, "run: make release") {
		t.Error("release.yml still runs make release unstamped: a one-line gate step prints no start/elapsed on failure")
	}
	testStampedStepsFailClosed(t, "release.yml", text)
}

// The image-tool installs are the one unpinned fetch left in the workflows:
// apt and brew resolve against the runner image's package state, unlike the
// SHA-pinned actions and the version-pinned Go, uv, ruff, and wrangler pins
// elsewhere. What keeps that honest is recording what landed and not
// letting the package manager widen the fetch on its own: the macOS leg
// sets HOMEBREW_NO_AUTO_UPDATE=1 so `brew install` does not first run
// `brew update` and re-resolve the tap that week, and every apt leg runs
// noninteractive so a debconf prompt cannot hang a runner until the job
// timeout. The Linux and release legs print the ffmpeg and rsvg-convert
// versions they installed, so a rollout that changes what the image
// proofs decode with is visible in the log; the release leg is stamped
// like the other gate steps for the same reason.
func TestWorkflowImageToolInstallsRecordWhatLanded(t *testing.T) {
	ci := workflowText(t, "ci.yml")
	for _, want := range []string{
		"HOMEBREW_NO_AUTO_UPDATE=1 brew install ffmpeg librsvg shellcheck",
		"sudo env DEBIAN_FRONTEND=noninteractive apt-get update -qq",
		// Folded: the unfolded line with its `|| rc=$?` capture passes
		// yamllint's 120-column cap (.yamllint), so the capture rides the
		// continuation line the cap allows, as in release.yml.
		"sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq \\\n              --no-install-recommends ffmpeg librsvg2-bin || rc=$?",
	} {
		if n := strings.Count(ci, want); n != 1 {
			t.Errorf("ci.yml has %d %q lines, want 1: the image-tool install must not widen its own fetch or prompt", n, want)
		}
	}
	// No bare brew or sudo apt-get install may survive beside the closed
	// spellings: a second, unclosed copy would be the one that runs.
	for _, bare := range []string{
		"\n          brew install ",
		"\n          sudo apt-get ",
	} {
		if strings.Contains(ci, bare) {
			t.Errorf("ci.yml still carries a bare %q install line; close it like its sibling", strings.TrimSpace(bare))
		}
	}
	release := workflowText(t, "release.yml")
	for _, want := range []string{
		"sudo env DEBIAN_FRONTEND=noninteractive apt-get update -qq",
		// Folded: the unfolded line with its `|| rc=$?` capture passes
		// yamllint's 120-column cap (.yamllint), so the capture rides the
		// continuation line the cap allows.
		"sudo env DEBIAN_FRONTEND=noninteractive apt-get install -y -qq \\\n              --no-install-recommends ffmpeg librsvg2-bin || rc=$?",
		"ffmpeg -hide_banner -version",
		"rsvg-convert --version",
		"release install image tools: wall",
	} {
		if n := strings.Count(release, want); n != 1 {
			t.Errorf("release.yml has %d %q lines, want 1: the release install must record the tools it decoded the tag's proofs with", n, want)
		}
	}
	if strings.Contains(release, "\n          sudo apt-get ") {
		t.Error("release.yml still carries a bare sudo apt-get install line; close it like ci.yml's")
	}
}

// The install script is the only path that puts a release binary
// on a user's machine without going through `gauntlet update`, which verifies against
// checksums.txt. Every release ships that file, so the script must too, and
// must verify before the binary is made executable.
func TestReadmeInstallVerifiesReleaseChecksum(t *testing.T) {
	root := moduleRoot(t)
	text := readRepoFile(t, filepath.Join(root, "README.md"))
	if !strings.Contains(text, "scripts/install.sh") {
		t.Fatal("README.md does not reference scripts/install.sh")
	}
	block := readRepoFile(t, filepath.Join(root, "scripts", "install.sh"))
	for _, want := range []string{"checksums.txt", "sha256sum", "shasum -a 256", "could not resolve the latest release", "linux|darwin", "unsupported platform"} {
		if !strings.Contains(block, want) {
			t.Errorf("README install script missing %q; it must verify the download", want)
		}
	}
	verify := strings.Index(block, "sha256sum -c")
	chmod := strings.Index(block, "chmod +x")
	if verify < 0 || chmod < 0 {
		t.Fatalf("install script must verify and then chmod: verify=%d chmod=%d", verify, chmod)
	}
	if verify > chmod {
		t.Error("install script makes the binary executable before verifying it")
	}
	// checksums.txt names the release asset, so the download has to land under
	// that name for `sha256sum -c` to read the bytes it is checking. Saving it
	// straight to gauntlet makes every listed file "could not be read" on both
	// platforms, and the check passes over a file nobody verified.
	if !strings.Contains(block, `-o "$asset"`) {
		t.Error("install script must download to the asset name checksums.txt lists")
	}
	mv := strings.Index(block, `mv "$asset" gauntlet`)
	if mv < 0 {
		t.Fatal("install script must move the verified asset into place under its final name")
	}
	if mv < verify {
		t.Error("install script renames the download before verifying it")
	}
	// A subshell with set -e is what makes the failure visible: a bare `(cd ...
	// && sha256sum -c ...)` discards the verifier's exit status and the chmod
	// after it runs regardless.
	if !strings.Contains(block, "set -e") {
		t.Error("install script must abort on a failed verification, not carry on to chmod")
	}
	// awk matching nothing leaves an empty checksum file, and whether the
	// verifier treats that as success is a property of the local coreutils or
	// Perl shasum, not of this script. Refuse the install outright instead.
	if !strings.Contains(block, "if [ ! -s asset.sha256 ]; then") {
		t.Error("install script must refuse to install when checksums.txt lists no entry for the asset")
	}
}

// The quick-start command is pasted into a shell someone is using, and the
// installer it runs must end only its own subshell on failure, installing
// nothing. The quick-start block holds no comment: zsh reads one as a command
// when it is interactive.
func TestReadmeInstallKeepsTheShellThatRunsIt(t *testing.T) {
	root := moduleRoot(t)
	readme := readRepoFile(t, filepath.Join(root, "README.md"))
	_, rest, _ := strings.Cut(readme, "\n## Quick start\n")
	_, rest, _ = strings.Cut(rest, "\n```sh\n")
	quickStart, _, ok := strings.Cut(rest, "\n```\n")
	if !ok {
		t.Fatal("README.md has no sh block under Quick start")
	}
	for line := range strings.Lines(quickStart) {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			t.Errorf("the quick-start block has a comment, which an interactive zsh runs as a command: %s", line)
		}
	}
	block := readRepoFile(t, filepath.Join(root, "scripts", "install.sh"))
	const binary = "the released binary"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(binary)))
	stubs := t.TempDir()
	for name, body := range map[string]string{
		"uname": `[ "$1" = -s ] && printf '%s\n' "$FAKE_OS" || printf '%s\n' "$FAKE_ARCH"`,
		"curl": `[ -n "$FAKE_RELEASE" ] || exit 22
out=
while [ "$#" -gt 0 ]; do
	case "$1" in
	-o) out=$2; shift ;;
	https:*) url=$1 ;;
	esac
	shift
done
case "$url" in
*/releases/latest) printf '%s\n' "$FAKE_RELEASE" ;;
*/checksums.txt) printf '%s  gauntlet_1.2.3_linux_amd64\n' "$FAKE_SUM" > "$out" ;;
*) printf '%s' "$FAKE_BINARY" > "$out" ;;
esac`,
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	const release = `  "tag_name": "v1.2.3",`
	for _, tt := range []struct {
		name, release, os, arch, sum string
		installs                     bool
	}{
		{name: "a release that verifies", release: release, os: "Linux", arch: "x86_64", sum: sum, installs: true},
		{name: "no answer", os: "Linux", arch: "x86_64", sum: sum},
		{name: "an answer without a version", release: "{}", os: "Linux", arch: "x86_64", sum: sum},
		{name: "another system", release: release, os: "FreeBSD", arch: "x86_64", sum: sum},
		{name: "another machine", release: release, os: "Linux", arch: "riscv64", sum: sum},
		{name: "no checksum for the asset", release: release, os: "Linux", arch: "aarch64", sum: sum},
		{name: "another checksum", release: release, os: "Linux", arch: "x86_64", sum: strings.Repeat("0", 64)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", block+"\nprintf 'still open\\n'\n")
			cmd.Dir = home
			cmd.Env = append(os.Environ(),
				"PATH="+stubs+string(filepath.ListSeparator)+os.Getenv("PATH"), "HOME="+home,
				"FAKE_RELEASE="+tt.release, "FAKE_OS="+tt.os, "FAKE_ARCH="+tt.arch, "FAKE_SUM="+tt.sum, "FAKE_BINARY="+binary)
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.HasSuffix(string(out), "still open\n") {
				t.Errorf("the block ended the shell it was pasted into (%v): %s", err, out)
			}
			info, err := os.Stat(filepath.Join(home, ".local", "bin", "gauntlet"))
			if installed := err == nil && info.Mode()&0o100 != 0; installed != tt.installs {
				t.Errorf("installed = %v, want %v: %s", installed, tt.installs, out)
			}
		})
	}
}

// A checksum says which bytes shipped, not which workflow built them. The
// attestation is the signed record of the second, and it only exists if the
// release job asks for one: the permissions that sign it, the pinned action,
// and the checksums it covers.
func TestReleaseAttestsBuildProvenance(t *testing.T) {
	text := workflowText(t, "release.yml")
	// sbom.json rides in that same checksums.txt (makefile_test.go pins the
	// append), so the attestation binds the inventory to the binaries
	// alongside the binaries themselves.
	for _, want := range []string{
		"id-token: write",
		"attestations: write",
		"actions/attest-build-provenance@",
		"subject-checksums: dist/checksums.txt",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("release job must %q; without it a release ships no signed record of what built it", want)
		}
	}
	attest := strings.Index(text, "actions/attest-build-provenance@")
	if attest < 0 {
		t.Fatal("release job has no provenance attestation step")
	}
	if publish := strings.Index(text, "name: Publish"); attest > publish {
		t.Error("attest the artifacts before publishing them; an attestation written after the release exists describes nothing a consumer downloaded")
	}
	if smoke := strings.Index(text, "name: Smoke-test what would be published"); attest < smoke {
		t.Error("attest what the smoke test verified, not a build that has not been checked")
	}
}

func TestReleaseSmokeTestsSbom(t *testing.T) {
	text := workflowText(t, "release.yml")
	if !strings.Contains(text, "test -s dist/sbom.json") {
		t.Fatal("release job smoke test must verify dist/sbom.json is non-empty before publication")
	}
	if !strings.Contains(text, "dist/checksums.txt dist/sbom.json") {
		t.Fatal("release job must publish sbom.json beside the binaries and checksums.txt")
	}
}

// The release job is the last gate before bytes reach a consumer, so the
// checksum verification it runs has to be the one this repository actually
// writes. `make artifacts` writes checksums.txt with sha256sum where it exists
// and shasum -a 256 where it does not, and the README install reads it with
// the same pair; the smoke step named bare `sha256sum -c checksums.txt`, so
// the one check standing between a release and an attestation was the only
// verification in the tree that could not run on a host without GNU coreutils.
// On the ubuntu runner it happens to hold, which is why it went on holding:
// nothing in the tree executes it anywhere else.
//
// The subshell matters as much as the fallback. A `(cd dist && verify)` whose
// status the next line discards reports success over checksums that never
// matched, and the attest step then signs the binaries nothing checked.
func TestReleaseVerifiesChecksumsWithTheSamePairItWritesThem(t *testing.T) {
	text := workflowText(t, "release.yml")
	_, step, ok := strings.Cut(text, "- name: Smoke-test what would be published\n")
	if !ok {
		t.Fatal("release.yml has no smoke-test step")
	}
	// The step's own body, not the rest of the file: the guard's shell runs gh
	// and git, and a fallback named in a comment elsewhere would pass a plain
	// Contains.
	body := step
	if end := strings.Index(body, "\n      - name: "); end >= 0 {
		body = body[:end]
	}
	for _, want := range []string{
		"command -v sha256sum",
		"sha256sum -c checksums.txt",
		"shasum -a 256 -c checksums.txt",
		"cd dist || exit 1",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("release smoke test missing %q; it must read checksums.txt the way `make artifacts` writes it", want)
		}
	}
	// The guarded call has to sit between the `command -v` test and its else. A
	// `sha256sum -c checksums.txt` outside that branch is the defect: it runs
	// whatever coreutils happens to be there, and a host without it stops the
	// release over checksums that are fine.
	if !sha256Guarded.MatchString(body) {
		t.Error("release smoke test must call sha256sum -c checksums.txt inside the command -v branch, or a host without coreutils cannot run it")
	}
}
