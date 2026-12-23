// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

var (
	releaseListRe = regexp.MustCompile(`gh release list( .*)`)
	// The ceiling is named: gh lists the 30 most recent releases by default.
	releaseLimitRe   = regexp.MustCompile(`--limit[= ]+(\d+)`)
	releaseVersionRe = regexp.MustCompile(`(?m)^## \d`)
)

// The tag guard compares the tag against every published release, and Publish
// looks for the tag among them. A listing shorter than that set lets an older
// tag pass as the newest, or a published one as missing. The limit stays over
// twice the versions CHANGELOG.md names, so it is raised before it is reached.
func TestReleaseTagGuardReadsTheWholePublishedSet(t *testing.T) {
	root := moduleRoot(t)
	published := len(releaseVersionRe.FindAllString(readRepoFile(t, filepath.Join(root, "CHANGELOG.md")), -1))
	if published == 0 {
		t.Fatal("CHANGELOG.md names no released version")
	}
	listings := releaseListRe.FindAllStringSubmatch(workflowText(t, "release.yml"), -1)
	if len(listings) != 2 {
		t.Fatalf("release.yml has %d gh release list calls, want 2 (the tag guard, Publish)", len(listings))
	}
	for _, listing := range listings {
		limit := releaseLimitRe.FindStringSubmatch(listing[1])
		if limit == nil {
			t.Errorf("gh release list carries no --limit, so it reads gh's default of 30 releases: %s", listing[1])
			continue
		}
		if n, err := strconv.Atoi(limit[1]); err != nil || n < 2*published {
			t.Errorf("gh release list reads %s releases, want at least twice the %d the tree names", limit[1], published)
		}
	}
}
