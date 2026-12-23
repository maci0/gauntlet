// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// allowedInternalImports is the downward graph in docs/DESIGN.md: which
// internal package may import which other. cmd/gauntlet is the composition
// root and may import any of them. A new edge is a layering change; add it
// here only when DESIGN.md says the direction is intentional.
var allowedInternalImports = map[string][]string{
	"internal/agent":    {"internal/fuzzy", "internal/gauntlethome", "internal/normalize", "internal/runx", "internal/safefile"},
	"internal/envx":     {},
	"internal/evidence": {"internal/fuzzy", "internal/gitx", "internal/journal", "internal/prompt"},
	"internal/fuzzy":    {},
	// gauntlethome's SyncDir delegates to safefile.SyncDir, the leaf every
	// package that records a created entry syncs through; gitx syncing its
	// exclude file takes that edge, not one to the state-root package.
	"internal/gauntlethome": {"internal/safefile"},
	"internal/ghx":          {"internal/runx"},
	"internal/gitx":         {"internal/runx", "internal/safefile"},
	"internal/humanize":     {},
	"internal/journal":      {"internal/gauntlethome", "internal/humanize", "internal/safefile"},
	"internal/normalize":    {"internal/fuzzy"},
	"internal/contracttest": {},
	"internal/prompt":       {"internal/contracttest", "internal/fuzzy", "internal/gitx", "internal/humanize", "internal/normalize", "internal/safefile"},
	"internal/report": {
		"internal/agent", "internal/envx", "internal/fuzzy", "internal/humanize",
		"internal/normalize", "internal/prompt", "internal/runner",
	},
	"internal/runner": {
		"internal/agent", "internal/evidence", "internal/fuzzy", "internal/gauntlethome", "internal/ghx", "internal/gitx",
		"internal/humanize", "internal/normalize", "internal/prompt", "internal/runx",
		"internal/streamjson",
	},
	"internal/runx":       {},
	"internal/safefile":   {},
	"internal/selfupdate": {"internal/gauntlethome", "internal/runx", "internal/safefile"},
	"internal/sbom":       {"internal/runx"},
	"internal/streamjson": {},
	"internal/telemetry":  {"internal/humanize", "internal/normalize", "internal/runner"},
	"internal/termbg":     {},
	"internal/ui":         {"internal/agent", "internal/envx", "internal/fuzzy", "internal/humanize", "internal/normalize", "internal/prompt", "internal/runner", "internal/termbg"},
}

// TestInternalImportGraph fails when a package imports another against the
// documented direction, when a new internal package appears undeclared, when
// a declared package is gone, or when the map permits an edge nothing takes.
// telemetry importing humanize is test-only: its tests pin measurableElapsed
// against humanize.Seconds; no non-test file in internal/telemetry imports it.
// normalize importing fuzzy is test-only: its tests ask fuzzy.IsASCII rather
// than spelling the byte loop a third time; no non-test file in
// internal/normalize imports it.
// telemetry importing normalize is production: agentLabel shortens a home
// path or an address out of the agent label before it names a series.
// report importing agent is test-only: its tests build a result's agent spec.
// No non-test file in internal/report imports agent (summary.go's agentTime
// is an unrelated field), so the edge does not widen report's production
// surface; the results it prints carry an agent value, but report formats
// it through runner's types.
// report importing runner is the plain reporter reading the same event types
// the dashboard does, and the summary reading result types; it is the
// counterpart of ui importing runner, one screen and one log. report importing
// prompt is the --list rows naming reviews and sets, and importing fuzzy is
// the collation the summary orders its merged per-agent rows and failure list
// by. Nothing else in internal/ renders for a reader: report owns the plain
// reporter's palette and color decision, while ui owns the dashboard's
// Catppuccin theme and styled cell measurement, rather than the composition
// root spelling either per file.
// ui importing runner is the dashboard reading event types; the picker takes
// FastSuggest on PickConfig so it does not need that edge for itself. ui
// importing envx is the motion-off variables read by the one boolean reader,
// so the single list of values that mean off is the list the dashboard answers
// by. runner importing evidence is the triage step calling the suggester that
// is not an agent; that edge is the only reason the file-signal suggester is
// its own package rather than a second mode inside the scheduler, and it is
// the one place the runner's public Suggest reaches past its own files.
// runner importing fuzzy is the collation the run's result list and per-tool
// breakdown are ordered by, the order every other printed list of names in the
// tool already uses.
// gitx, journal, prompt, and agent importing safefile is the one guarded open a
// repository-planted path goes through (a project prompt, a run journal, a
// shared exclude, the operator's agents.json), so the refusal of a symlink, of a
// FIFO, and of a missing name is written once rather than four times in four
// flags. agent takes the edge for agents.json alone: the definitions there are
// exec'd as argv, and GAUNTLET_HOME may point inside the reviewed tree.
// selfupdate takes it for the reload handoff, for the same reason agent does:
// the path is named by the environment, GAUNTLET_HOME may point inside the
// reviewed tree, and the blob holds the state a successor resumes from.
// selfupdate takes runx for the one context-aware sleep its retry loop and
// the runner otherwise spelled identically.
// cmd/gauntlet reads the crash checkpoint through it as well, which declares no
// edge: the composition root may import any internal package.
// Nothing in internal/ may import ui. A permission no import uses is a
// hole left open for the next file, and docs/DESIGN.md would describe a
// dependency that does not exist, so the map has to name only the edges the
// tree really has.
func TestInternalImportGraph(t *testing.T) {
	root := moduleRoot(t)
	prefix := "github.com/maci0/gauntlet/internal/"
	seen := map[string]bool{}
	used := map[string]map[string]bool{}
	fset := token.NewFileSet()
	err := walkGoFiles(root, func(rel, path string) error {
		pkg := filepath.ToSlash(filepath.Dir(rel))
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		if strings.HasPrefix(pkg, "internal/") {
			seen[pkg] = true
			allow, known := allowedInternalImports[pkg]
			if !known {
				t.Errorf("%s is an internal package not listed in allowedInternalImports; add it with the imports docs/DESIGN.md allows, or move the code", pkg)
				return nil
			}
			if used[pkg] == nil {
				used[pkg] = map[string]bool{}
			}
			for _, spec := range f.Imports {
				imp := strings.Trim(spec.Path.Value, `"`)
				if !strings.HasPrefix(imp, prefix) {
					continue
				}
				short := "internal/" + strings.TrimPrefix(imp, prefix)
				if short == "internal/ui" {
					t.Errorf("%s imports ui (%s); a headless run must not pay for the TUI", pkg, rel)
					continue
				}
				used[pkg][short] = true
				if !slices.Contains(allow, short) {
					t.Errorf("%s imports %s (%s); docs/DESIGN.md forbids that edge. Add it to allowedInternalImports only if the direction is intentional",
						pkg, short, rel)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for pkg, allow := range allowedInternalImports {
		if !seen[pkg] {
			t.Errorf("allowedInternalImports lists %s, but no .go files were found there; drop the stale entry", pkg)
			continue
		}
		for _, dep := range allow {
			if !used[pkg][dep] {
				t.Errorf("allowedInternalImports permits %s to import %s, but nothing does; drop the edge so the map names only the dependencies the tree has", pkg, dep)
			}
		}
	}
}
