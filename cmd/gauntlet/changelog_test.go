// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/maci0/gauntlet/internal/prompt"
)

// changelogGroups is Keep a Changelog's impact headings, the vocabulary
// CHANGELOG.md actually uses. The release workflow dumps a version section
// verbatim as GitHub notes, so a repeated ### Fixed ships as duplicate
// headings instead of one list.
var changelogGroups = []string{
	"Added", "Changed", "Deprecated", "Removed", "Fixed", "Security",
}

func TestChangelogSectionsAreWellFormed(t *testing.T) {
	text := readChangelog(t)
	var (
		section   string
		seenGroup = map[string]int{}
		prevVer   *changelogVersion
		sawFirst  bool
		// sections tracks whether the current version section carries at
		// least one impact group and one bullet. A released section with
		// neither is a version number the consumer cannot act on: 1.45.0
		// shipped "No changes since 1.44.0." because the release workflow
		// accepted any non-empty prose as notes. It now requires a bullet
		// under an impact group, the same rule this check enforces.
		sections []changelogSection
	)
	flushSection := func() {
		if len(sections) == 0 {
			return
		}
		last := sections[len(sections)-1]
		// 1.45.0 and 0.1.0 are the documented historical exceptions: 1.45.0
		// shipped prose-only notes, 0.1.0 predates the ### group format and
		// lists its content as prose. Rewriting either would put notes
		// under a version nobody received, so they are named rather than
		// left silent, the way 1.0.1/1.0.2 and 1.12.2 are.
		if last.isVersion && last.title != "1.45.0" && last.title != "0.1.0" && !last.hasGroup && !last.hasBullet {
			t.Errorf("CHANGELOG.md:%d: %s has no ### group and no bullet; a release with no changes must not consume a version number", last.line, last.title)
		}
		if last.isVersion && last.title != "1.45.0" && last.title != "0.1.0" && last.hasGroup && !last.hasBullet {
			t.Errorf("CHANGELOG.md:%d: %s has a ### group but no bullet; a group with no entry ships as notes with a heading and nothing under it", last.line, last.title)
		}
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		n := i + 1
		// The release workflow dumps this section verbatim as the GitHub
		// notes, where a heading glued to the bullet above it is not a
		// heading. A 1.25.0 entry ended that way and shipped.
		if i > 0 && strings.HasPrefix(line, "#") && lines[i-1] != "" {
			t.Errorf("CHANGELOG.md:%d: %q follows a line of text; put a blank line above every heading", n, line)
		}
		// A leading ">" turns a bullet into a blockquote, so the entry
		// drops out of the list the reader is scanning and renders as
		// quoted text under nothing. The release workflow dumps a version
		// section verbatim as the GitHub notes, so it ships that way. Prose
		// in this file is never a blockquote, so the character at the start
		// of a line inside a section is always a typo. One entry in
		// Unreleased carried the stray character and was caught here
		// before a tag.
		if section != "" && strings.HasPrefix(line, ">") {
			t.Errorf("CHANGELOG.md:%d: %q starts a blockquote; a stray \">\" before a bullet makes the release notes render it as quoted text", n, line)
		}
		switch {
		case strings.HasPrefix(line, "- "):
			if len(sections) > 0 {
				sections[len(sections)-1].hasBullet = true
			}
		case strings.HasPrefix(line, "### "):
			if section == "" {
				t.Fatalf("CHANGELOG.md:%d: %q before any ## version heading", n, line)
			}
			if len(sections) > 0 {
				sections[len(sections)-1].hasGroup = true
			}
			group := strings.TrimPrefix(line, "### ")
			if !isChangelogGroup(group) {
				t.Fatalf("CHANGELOG.md:%d: unknown heading %q; want one of %s",
					n, line, strings.Join(changelogGroups, ", "))
			}
			if prev, ok := seenGroup[group]; ok {
				t.Fatalf("CHANGELOG.md:%d: %q repeats in %s (first at line %d); add another bullet, not another heading",
					n, line, section, prev)
			}
			seenGroup[group] = n
		case strings.HasPrefix(line, "## "):
			flushSection()
			title := strings.TrimPrefix(line, "## ")
			if !sawFirst {
				if title != "Unreleased" {
					t.Fatalf("CHANGELOG.md:%d: first version heading is %q, want ## Unreleased", n, line)
				}
				sawFirst = true
				section = line
				seenGroup = map[string]int{}
				sections = append(sections, changelogSection{title: title, line: n})
				continue
			}
			ver, ok := parseChangelogVersion(title)
			if !ok {
				t.Fatalf("CHANGELOG.md:%d: %q is not a SemVer heading without a v prefix (prerelease and build metadata are allowed)",
					n, line)
			}
			if prevVer != nil && !ver.less(*prevVer) {
				t.Fatalf("CHANGELOG.md:%d: versions must descend: %s follows %s",
					n, title, prevVer)
			}
			prevVer = &ver
			section = line
			seenGroup = map[string]int{}
			sections = append(sections, changelogSection{title: title, line: n, isVersion: true})
		}
	}
	flushSection()
	if !sawFirst {
		t.Fatal("CHANGELOG.md has no ## Unreleased heading")
	}
}

type changelogSection struct {
	title     string
	line      int
	isVersion bool
	hasGroup  bool
	hasBullet bool
}

// The release workflow dumps a version section verbatim as the GitHub notes,
// so a bullet pasted twice ships twice: the reader sees one fix announced two
// ways and cannot tell it is one fix. Two Unreleased entries were duplicated
// that way and were caught here only by reading. Bullets are compared over
// their whole block, continuation lines included, so a rewrap reads as a
// different entry rather than as a hidden duplicate.
func TestChangelogBulletsAreNotDuplicated(t *testing.T) {
	text := readChangelog(t)
	var (
		section  string
		current  []string
		first    int
		seenBull = map[string]int{}
	)
	flush := func() {
		if len(current) < 2 {
			return
		}
		key := strings.Join(current, "\n")
		if prev, ok := seenBull[key]; ok {
			t.Errorf("CHANGELOG.md:%d: this bullet repeats one at line %d, in %s", first, prev, section)
		}
		seenBull[key] = first
	}
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		switch {
		case strings.HasPrefix(line, "## "), strings.HasPrefix(line, "### "):
			flush()
			current, first = nil, 0
			section = line
		case strings.HasPrefix(line, "- "):
			flush()
			first = i + 1
			current = []string{line}
		case strings.HasPrefix(line, "  ") && line != "  ":
			if len(current) > 0 {
				current = append(current, line)
			}
		default:
			flush()
			current = nil
		}
	}
	flush()
}

// A patch release must contain only fixes (or security fixes): new features
// require a minor bump, and breaking changes require a major bump. A minor
// release may add features but must not remove or break documented contract
// surface. Only a major release may contain removals.
func TestChangelogSemVerBumps(t *testing.T) {
	text := readChangelog(t)
	for _, err := range validateChangelogSemVer(text) {
		t.Errorf("CHANGELOG.md:%s", err)
	}
}

func TestValidateChangelogSemVerCases(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{
			name: "valid patch and minor bumps",
			content: "## Unreleased\n\n### Added\n- Feature\n\n" +
				"## 1.23.0\n\n### Added\n- New feature\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n\n" +
				"## 1.22.0\n\n### Fixed\n- Earlier fix\n",
			wantErr: "",
		},
		{
			name: "unreleased contains removed",
			content: "## Unreleased\n\n### Removed\n- Dropped flag\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n",
			wantErr: "Unreleased section contains ### Removed",
		},
		{
			name: "unreleased breaking entry is flagged for a major",
			content: "## Unreleased\n\n### Changed\n- **Breaking:** --retries now stops at 5.\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n",
			wantErr: "Unreleased section contains a **Breaking:** entry",
		},
		{
			name: "minor release contains a breaking entry",
			content: "## Unreleased\n\n" +
				"## 1.23.0\n\n### Changed\n- **Breaking:** --retries now stops at 5.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "minor release 1.23.0 contains a **Breaking:** entry",
		},
		{
			name: "patch release contains a breaking entry",
			content: "## Unreleased\n\n" +
				"## 1.22.2\n\n### Security\n- **Breaking:** --retries now stops at 5.\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n",
			wantErr: "patch release 1.22.2 contains a **Breaking:** entry",
		},
		{
			name: "major release may contain a breaking entry",
			content: "## Unreleased\n\n" +
				"## 2.0.0\n\n### Changed\n- **Breaking:** --retries now stops at 5.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "",
		},
		{
			name: "patch release contains added",
			content: "## Unreleased\n\n" +
				"## 1.22.2\n\n### Added\n- New feature\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n",
			wantErr: "patch release 1.22.2 contains ### Added",
		},
		{
			name: "upgrade alias patch exception",
			content: "## Unreleased\n\n" +
				"## 1.52.1\n\n### Added\n- Add the upgrade alias\n\n" +
				"## 1.52.0\n\n### Fixed\n- Earlier fix\n",
		},
		{
			name: "patch release contains deprecated",
			content: "## Unreleased\n\n" +
				"## 1.22.2\n\n### Deprecated\n- Old feature\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n",
			wantErr: "patch release 1.22.2 contains ### Deprecated",
		},
		{
			name: "minor release contains removed",
			content: "## Unreleased\n\n" +
				"## 1.23.0\n\n### Removed\n- Old command\n\n" +
				"## 1.22.1\n\n### Fixed\n- Bug fix\n",
			wantErr: "minor release 1.23.0 contains ### Removed",
		},
		{
			name: "minor release fails to reset patch",
			content: "## Unreleased\n\n" +
				"## 1.23.1\n\n### Added\n- New feature\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "patch release 1.23.1 contains ### Added",
		},
		{
			name: "minor bump does not reset patch when only fixed",
			content: "## Unreleased\n\n" +
				"## 1.23.1\n\n### Fixed\n- Fix\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "minor release 1.23.1 must reset patch to 0",
		},
		{
			name: "major bump does not reset minor or patch",
			content: "## Unreleased\n\n" +
				"## 2.1.0\n\n### Removed\n- Old command\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "major release 2.1.0 must reset minor and patch to 0",
		},
		{
			name: "major bump resets minor but does not reset patch",
			content: "## Unreleased\n\n" +
				"## 2.0.1\n\n### Removed\n- Old command\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "major release 2.0.1 must reset minor and patch to 0",
		},
		{
			name: "patch release raises the minimum Go version",
			content: "## Unreleased\n\n" +
				"## 1.22.1\n\n### Changed\n- Source builds and `go install` need Go 1.28.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "raises the minimum Go version",
		},
		{
			name: "minor release may raise the minimum Go version",
			content: "## Unreleased\n\n" +
				"## 1.23.0\n\n### Changed\n- Source builds and `go install` need Go 1.28.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "",
		},
		{
			name: "unreleased may raise the minimum Go version",
			content: "## Unreleased\n\n### Changed\n- Source builds need Go 1.28.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "",
		},
		{
			name: "a patch fix that only names a Go version is not a raise",
			content: "## Unreleased\n\n" +
				"## 1.22.1\n\n### Fixed\n- A Go 1.27 binary crashed on a tree with no index.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "",
		},
		{
			name: "the 1.12.2 raise is a documented exception",
			content: "## Unreleased\n\n" +
				"## 1.12.2\n\n### Changed\n- Source builds and `go install` need Go 1.27.\n\n" +
				"## 1.12.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "",
		},
		{
			name: "released section with no group and no bullet",
			content: "## Unreleased\n\n" +
				"## 1.23.0\n\nNo changes since 1.22.0.\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "1.23.0 has no",
		},
		{
			name: "group with no bullet",
			content: "## Unreleased\n\n" +
				"## 1.23.0\n\n### Fixed\n\n" +
				"## 1.22.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "1.23.0 has a",
		},
		{
			name: "the 1.45.0 empty release is a documented exception",
			content: "## Unreleased\n\n" +
				"## 1.45.0\n\nNo changes since 1.44.0.\n\n" +
				"## 1.44.0\n\n### Fixed\n- Bug fix\n",
			wantErr: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := validateChangelogSemVer(tc.content)
			if tc.wantErr == "" {
				if len(errs) > 0 {
					t.Fatalf("unexpected errors: %v", errs)
				}
			} else {
				found := false
				for _, e := range errs {
					if strings.Contains(e, tc.wantErr) {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected error containing %q, got: %v", tc.wantErr, errs)
				}
			}
		})
	}
}

func validateChangelogSemVer(text string) []string {
	var (
		errs       []string
		currentVer *changelogVersion
		prevVer    *changelogVersion
		groups     []string
		changed    []string
		bullets    int
		inChanged  bool
		lineNum    int
		// breaking tracks whether the section being read carries a `**Breaking:**`
		// bullet: contract behavior narrowed under Changed or Security reaches a
		// major release only under that mark (see the check below).
		breaking bool
	)
	check := func(ver *changelogVersion, groups []string, bullets int, line int) {
		if ver == nil {
			if slices.Contains(groups, "Removed") {
				errs = append(errs, fmt.Sprintf("line %d: Unreleased section contains ### Removed; removals are breaking and require a major release", line))
			}
			// A `**Breaking:**` bullet staged in Unreleased awaits its
			// major number: flag it here, while renaming the section at
			// release time can still land on the major bump, rather than
			// only after a 1.x minor or patch tag carries the mark (the
			// check below refuses that case, but by then the tag exists).
			if breaking {
				errs = append(errs, fmt.Sprintf("line %d: Unreleased section contains a **Breaking:** entry; breaking changes require a major release, so the section must be renamed to the next major at release time", line))
			}
			return
		}
		if *ver != "1.45.0" && *ver != "0.1.0" {
			if len(groups) == 0 && bullets == 0 {
				errs = append(errs, fmt.Sprintf("line %d: %s has no ### group and no bullet; a release with no changes must not consume a version number", line, *ver))
			} else if len(groups) > 0 && bullets == 0 {
				errs = append(errs, fmt.Sprintf("line %d: %s has a ### group but no bullet; a group with no entry ships as notes with a heading and nothing under it", line, *ver))
			}
		}
		// 1.0.1 and 1.0.2 are documented historical exceptions that shipped before contract guards.
		if *ver == "1.0.1" || *ver == "1.0.2" {
			prevVer = ver
			return
		}
		maj, min, pat := ver.numbers()
		if maj < 1 {
			prevVer = ver
			return // 0.x releases allowed breaking changes in minor
		}
		// A `**Breaking:**` bullet is how a narrowing that is not a removal
		// (a capped flag value, a refused name) is marked: without the mark
		// a minor or patch could carry it silently, which is what the
		// contract at the top of CHANGELOG.md forbids. 1.0.1/1.0.2 returned
		// above, so the one historical `**Breaking:**` stays exempt.
		if breaking && maj == 1 {
			kind := "minor release"
			if pat > 0 {
				kind = "patch release"
			}
			errs = append(errs, fmt.Sprintf("line %d: %s %s contains a **Breaking:** entry; breaking changes require a major release", line, kind, *ver))
		}
		if pat > 0 {
			// 1.52.1 shipped the upgrade alias as a one-time patch exception.
			if *ver != "1.52.1" && slices.Contains(groups, "Added") {
				errs = append(errs, fmt.Sprintf("line %d: patch release %s contains ### Added; additions require a minor release", line, *ver))
			}
			if slices.Contains(groups, "Deprecated") {
				errs = append(errs, fmt.Sprintf("line %d: patch release %s contains ### Deprecated; deprecations require a minor release", line, *ver))
			}
			if slices.Contains(groups, "Removed") {
				errs = append(errs, fmt.Sprintf("line %d: patch release %s contains ### Removed; removals are breaking and require a major release", line, *ver))
			}
		} else if min > 0 {
			if slices.Contains(groups, "Removed") {
				errs = append(errs, fmt.Sprintf("line %d: minor release %s contains ### Removed; removals are breaking and require a major release", line, *ver))
			}
		}
		if prevVer != nil {
			pMaj, pMin, pPat := prevVer.numbers()
			if maj >= 1 && pMaj >= 1 {
				if pMaj > maj {
					if pMin != 0 || pPat != 0 {
						errs = append(errs, fmt.Sprintf("line %d: major release %s must reset minor and patch to 0, got .%d.%d",
							line, *prevVer, pMin, pPat))
					}
				} else if pMin > min {
					if pPat != 0 {
						errs = append(errs, fmt.Sprintf("line %d: minor release %s must reset patch to 0, got patch %d",
							line, *prevVer, pPat))
					}
				}
			}
		}
		prevVer = ver
	}
	for i, line := range strings.Split(text, "\n") {
		n := i + 1
		if strings.HasPrefix(line, "- ") {
			bullets++
			if strings.Contains(line, "**Breaking:**") {
				breaking = true
			}
			if inChanged {
				changed = append(changed, line)
			}
		}
		switch {
		case strings.HasPrefix(line, "### "):
			group := strings.TrimPrefix(line, "### ")
			groups = append(groups, group)
			if group == "Changed" {
				inChanged = true
			}
		case strings.HasPrefix(line, "## "):
			title := strings.TrimPrefix(line, "## ")
			check(currentVer, groups, bullets, lineNum)
			if inChanged {
				errs = append(errs, toolchainRaiseErrors(lineNum, currentVer, changed)...)
			}
			groups, changed, bullets, inChanged, breaking = nil, nil, 0, false, false
			lineNum = n
			if title == "Unreleased" {
				currentVer = nil
				continue
			}
			ver, ok := parseChangelogVersion(title)
			if ok {
				currentVer = &ver
			} else {
				currentVer = nil
			}
		}
	}
	check(currentVer, groups, bullets, lineNum)
	if inChanged {
		errs = append(errs, toolchainRaiseErrors(lineNum, currentVer, changed)...)
	}
	return errs
}

// A minimum toolchain raise is the one `Changed` a patch release may not carry.
// Every other behavior change a patch makes is invisible to a consumer who
// is on it; raising the Go a source build needs stops a build that worked an
// hour earlier, on a machine nobody upgraded anything on, and the failure is
// the toolchain's rather than this tool's. 1.12.2 shipped that way and is
// listed here as the exception that motivated the rule, the way 1.0.1 and
// 1.0.2 are: a change in what a build needs is an addition to what is
// supported, which is a minor.
//
// The wording is matched rather than the meaning: a bullet has to say a
// minimum moved up, in the words this file has used for it since 1.12.2. A
// release note that raises the floor in other words is not caught here, and
// the alternative — reading every Changed bullet for intent — is a judgement
// a test cannot make.
var changelogToolchainRaises = []string{
	"need Go ",
	"needs Go ",
	"require Go ",
	"requires Go ",
	"minimum Go ",
	"Go minimum",
}

// toolchainRaiseErrors reports every Changed bullet in a patch release that
// announces a raised minimum Go version. A nil ver is `## Unreleased`, which
// may hold anything: the number is chosen at release time, when the section is
// renamed, and that is where the question is asked.
func toolchainRaiseErrors(line int, ver *changelogVersion, changed []string) []string {
	if ver == nil {
		return nil
	}
	// The documented historical exceptions, as in validateChangelogSemVer,
	// plus 1.12.2, which shipped "Source builds and `go install` need Go 1.27"
	// in a patch. It is listed rather than left silent: the entry is what the
	// rule below was written for, and rewriting a released section would put
	// notes under a version nobody received.
	if *ver == "1.0.1" || *ver == "1.0.2" || *ver == "1.12.2" {
		return nil
	}
	if _, _, patch := ver.numbers(); patch == 0 {
		return nil
	}
	var errs []string
	for _, bullet := range changed {
		for _, phrase := range changelogToolchainRaises {
			if strings.Contains(bullet, phrase) {
				errs = append(errs, fmt.Sprintf(
					"line %d: patch release %s raises the minimum Go version in a ### Changed entry; a source build that worked stops working, so that is a minor release",
					line, *ver))
				break
			}
		}
	}
	return errs
}

// A name on the environment-variable contract is something a consumer can
// set. If it is not in CHANGELOG.md, the addition or rename shipped without
// notes, which is how GH_TOKEN would have gone out undocumented.
func TestChangelogMentionsEveryContractEnvVar(t *testing.T) {
	text := readChangelog(t)
	for _, name := range goldenEnvVars {
		needle := "`" + name + "`"
		if !strings.Contains(text, needle) {
			t.Errorf("CHANGELOG.md does not mention %s; environment names are API and land in Unreleased in the same change as the snapshot", needle)
		}
	}
}

// Long flag names are the consumer-facing spellings. Short aliases are the
// same flags; requiring "-j" in the notes would match every hyphenated word.
func TestChangelogMentionsEveryContractFlag(t *testing.T) {
	text := readChangelog(t)
	for _, name := range goldenFlagNames {
		if len(name) < 2 {
			continue
		}
		if !mentionsFlag(text, name) {
			t.Errorf("CHANGELOG.md does not mention --%s; flag names are API and land in Unreleased in the same change as the snapshot", name)
		}
	}
}

func TestChangelogMentionsEveryContractCommand(t *testing.T) {
	text := readChangelog(t)
	for _, cmd := range goldenCommands {
		word := cmd
		if i := strings.Index(word, " ["); i >= 0 {
			word = word[:i]
		}
		if i := strings.Index(word, " <"); i >= 0 {
			word = word[:i]
		}
		if word == "gauntlet" {
			continue
		}
		if !strings.Contains(text, word) {
			t.Errorf("CHANGELOG.md does not mention %q; command names are API and land in Unreleased in the same change as the snapshot", word)
		}
	}
}

func TestChangelogMentionsEveryContractReview(t *testing.T) {
	text := readChangelog(t)
	for _, name := range prompt.BundledNames() {
		stem := strings.TrimSuffix(name, "-review")
		if strings.Contains(text, name) || strings.Contains(text, "`"+stem+"`") {
			continue
		}
		t.Errorf("CHANGELOG.md does not mention %s; review names are API and land in Unreleased in the same change as the snapshot", name)
	}
}

func TestChangelogMentionsEveryContractSet(t *testing.T) {
	text := readChangelog(t)
	for _, name := range prompt.SetNames() {
		if !strings.Contains(text, "`"+name+"`") {
			t.Errorf("CHANGELOG.md does not mention `%s`; set names are API and land in Unreleased in the same change as the snapshot", name)
		}
	}
}

func TestChangelogMentionsEveryContractExitCode(t *testing.T) {
	text := readChangelog(t)
	mentioned := map[string]bool{}
	for _, m := range exitCodeMentionRe.FindAllStringSubmatch(text, -1) {
		mentioned[m[1]] = true
	}
	for _, code := range goldenExitCodes {
		if !mentioned[code] {
			t.Errorf("CHANGELOG.md does not mention exit code %s; exit codes are API and land in Unreleased in the same change as the snapshot", code)
		}
	}
}

// exitCodeMentionRe is compiled once and captures the code each mention
// names: compiling a pattern per code recompiled it on every run of the test.
var exitCodeMentionRe = regexp.MustCompile(`(?i)\bexit(?:s|ing)?(?:\s+code)?\s+(\d+)\b`)

var changelogOnce = sync.OnceValues(func() (string, error) {
	b, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		return "", err
	}
	return string(b), nil
})

func readChangelog(t *testing.T) string {
	t.Helper()
	text, err := changelogOnce()
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func isChangelogGroup(name string) bool {
	return slices.Contains(changelogGroups, name)
}

func TestParseChangelogVersion(t *testing.T) {
	for _, text := range []string{
		"0.0.0", "1.21.0", "1.22.0-rc.1", "1.22.0-rc.1+build.4",
		"1.22.0+build-4", "1.22.0+001", "1.22.0-0", "1.22.0-01a",
		"999999999999999999999999999999.0.0",
	} {
		t.Run(text, func(t *testing.T) {
			got, ok := parseChangelogVersion(text)
			if !ok || got.String() != text {
				t.Fatalf("parseChangelogVersion(%q) = %q, %v", text, got, ok)
			}
		})
	}
	for _, text := range []string{
		"", "v1.2.3", "1", "1.2", "1.2.3.4", "01.2.3", "1.02.3", "1.2.03",
		"-1.2.3", "1.-2.3", "1.2.-3", "+1.2.3", "1.2.3-", "1.2.3+",
		"1.2.3-rc..1", "1.2.3-01", "1.2.3-rc.01", "1.2.3+build..4",
		"1.2.3+build+4", "1.2.3-rc_1", "1.2.3-β", "1.2.3\n", " 1.2.3",
	} {
		t.Run(text, func(t *testing.T) {
			if got, ok := parseChangelogVersion(text); ok {
				t.Fatalf("parseChangelogVersion(%q) accepted %q", text, got)
			}
		})
	}
	for _, tc := range []struct {
		text string
		maj  int
		min  int
		pat  int
	}{
		{"1.2.3", 1, 2, 3},
		{"9999999999999999999999.0.0", int(^uint(0) >> 1), 0, 0},
		{"0.10.0", 0, 10, 0},
		{"1.22.1", 1, 22, 1},
		{"2.0.0-rc.1+build.4", 2, 0, 0},
	} {
		v, ok := parseChangelogVersion(tc.text)
		if !ok {
			t.Fatalf("rejected %q", tc.text)
		}
		maj, min, pat := v.numbers()
		if maj != tc.maj || min != tc.min || pat != tc.pat {
			t.Fatalf("%s.numbers() = (%d, %d, %d), want (%d, %d, %d)", tc.text, maj, min, pat, tc.maj, tc.min, tc.pat)
		}
	}
}

func TestChangelogVersionPrecedence(t *testing.T) {
	ordered := []string{
		"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta",
		"1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0",
		"1.0.1", "1.1.0", "2.0.0-rc.9", "2.0.0-rc.10",
		"2.0.0-rc.999999999999999999999999999999", "2.0.0", "10.0.0",
	}
	for i, text := range ordered {
		v, ok := parseChangelogVersion(text)
		if !ok {
			t.Fatalf("rejected %q", text)
		}
		for j, other := range ordered {
			o, ok := parseChangelogVersion(other)
			if !ok {
				t.Fatalf("rejected %q", other)
			}
			if got := v.less(o); got != (i < j) {
				t.Errorf("%s.less(%s) = %v, want %v", text, other, got, i < j)
			}
		}
		withBuild, ok := parseChangelogVersion(text + "+build-4")
		if !ok || withBuild.less(v) || v.less(withBuild) {
			t.Errorf("build metadata changed precedence for %s", text)
		}
	}
}

type changelogVersion string

var changelogSemver = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-([0-9A-Za-z-]+)(\.[0-9A-Za-z-]+)*)?(\+([0-9A-Za-z-]+)(\.[0-9A-Za-z-]+)*)?$`)

func (v changelogVersion) String() string {
	return string(v)
}

func (v changelogVersion) numbers() (major, minor, patch int) {
	m := changelogSemver.FindStringSubmatch(string(v))
	if len(m) < 4 {
		return 0, 0, 0
	}
	// Atoi saturates at MaxInt on range error and reports it; discarding
	// the error read an out-of-range component ("9999999999999999999999")
	// as MaxInt, so patch/minor/major rules compared a clamped value
	// instead of the version written. A component past int range is a
	// huge number the string-length comparison in less already orders
	// correctly; numbers() saturates deliberately only after the error
	// is checked, keeping the callers' int comparisons total.
	atoiSaturate := func(s string) int {
		n, err := strconv.Atoi(s)
		if err != nil {
			return int(^uint(0) >> 1)
		}
		return n
	}
	return atoiSaturate(m[1]), atoiSaturate(m[2]), atoiSaturate(m[3])
}

func (v changelogVersion) less(o changelogVersion) bool {
	left, _, _ := strings.Cut(string(v), "+")
	right, _, _ := strings.Cut(string(o), "+")
	leftCore, leftPre, _ := strings.Cut(left, "-")
	rightCore, rightPre, _ := strings.Cut(right, "-")
	leftParts, rightParts := strings.Split(leftCore, "."), strings.Split(rightCore, ".")
	for i, part := range leftParts {
		if part != rightParts[i] {
			return changelogNumberLess(part, rightParts[i])
		}
	}
	if leftPre == "" || rightPre == "" {
		return leftPre != "" && rightPre == ""
	}
	leftParts, rightParts = strings.Split(leftPre, "."), strings.Split(rightPre, ".")
	for i := range min(len(leftParts), len(rightParts)) {
		a, b := leftParts[i], rightParts[i]
		if a == b {
			continue
		}
		aNumeric, bNumeric := changelogNumeric(a), changelogNumeric(b)
		if aNumeric && bNumeric {
			return changelogNumberLess(a, b)
		}
		if aNumeric != bNumeric {
			return aNumeric
		}
		return a < b
	}
	return len(leftParts) < len(rightParts)
}

func changelogNumberLess(a, b string) bool {
	if len(a) != len(b) {
		return len(a) < len(b)
	}
	return a < b
}

func changelogNumeric(s string) bool {
	return strings.Trim(s, "0123456789") == ""
}

func parseChangelogVersion(s string) (changelogVersion, bool) {
	if !changelogSemver.MatchString(s) {
		return "", false
	}
	version, _, _ := strings.Cut(s, "+")
	if _, pre, ok := strings.Cut(version, "-"); ok {
		for part := range strings.SplitSeq(pre, ".") {
			if len(part) > 1 && part[0] == '0' && changelogNumeric(part) {
				return "", false
			}
		}
	}
	return changelogVersion(s), true
}
