// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// Dependabot is the only process that proposes dependency and action bumps,
// and nothing read its config: yamllint checks the YAML shape, so a wrong
// ecosystem name (`go-mod` for `gomod`), a dropped `directory: /`, or a
// group that folded majors into the routine bundle would parse clean and
// either never open a pull request or open one nobody reads. The groups
// are the review discipline, not decoration: a major Go or action bump
// changes what a workflow does, so it must arrive on its own rather than
// ride a minor/patch bundle merged without reading it.
func TestDependabotCoversEveryEcosystemThisTreeHas(t *testing.T) {
	text := readRepoFile(t, filepath.Join(moduleRoot(t), ".github", "dependabot.yml"))
	for _, want := range []string{
		"package-ecosystem: gomod",
		"package-ecosystem: github-actions",
		"directory: /",
		"interval: weekly",
		"update-types:",
		"- minor",
		"- patch",
	} {
		if !strings.Contains(text, want) {
			t.Errorf(".github/dependabot.yml must contain %q; an ecosystem this tree has but dependabot does not watch only ever bumps by hand, and a renamed one silently stops the routine bumps", want)
		}
	}
	// Exactly the two updates this tree needs: a third ecosystem for a
	// manifest that does not exist opens no pull requests and reads as
	// cover for one that does.
	if n := strings.Count(text, "package-ecosystem:"); n != 2 {
		t.Errorf(".github/dependabot.yml names %d ecosystems, want the 2 this tree has (gomod, github-actions)", n)
	}
}

// .yamllint is the rule selection for the workflows' own lint, and nothing
// read it either: raising `line-length` to fit a line that broke it, or
// disabling a rule outright, loosens the gate every workflow edit merges
// under with no test naming the new shape. Pin the departures from
// yamllint's default it declares, so loosening one is a reviewed change
// to this test rather than a silent edit to the lint config.
func TestYamllintKeepsOnlyItsNamedDeparturesFromDefault(t *testing.T) {
	text := readRepoFile(t, filepath.Join(moduleRoot(t), ".yamllint"))
	for _, want := range []string{
		"extends: default",
		"document-start: disable",
		"check-keys: false",
		"max: 120",
		"min-spaces-from-content: 1",
	} {
		if !strings.Contains(text, want) {
			t.Errorf(".yamllint must contain %q; its departures from yamllint's default are the named shape of the workflow lint, and a missing one either breaks the workflows as written or loosens the gate unreviewed", want)
		}
	}
}
