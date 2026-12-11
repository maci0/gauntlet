// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The tag guard compares the tag against every release this repository has
// published, and `gh release list` returns the 30 most recent ones unless the
// command says otherwise. A repository shipping faster than that outruns the
// default within a couple of releases, at which point the listing stops
// holding the newest published tag and the guard's maximum names an older
// one: the new tag is then compared against a stale ceiling, which passes for
// a tag that is in fact older than what is already out there, and the
// immutability rule below refuses to put it right. So the ceiling is named
// rather than left at the tool's default, and read here rather than remembered.
//
// It lives in its own file because it is about the release workflow's own
// limits rather than about any one of its steps.
var releaseLimitRe = regexp.MustCompile(`--limit[= ]+(\d+)`)

// releaseVersionRe counts published versions in CHANGELOG.md. Compiled
// once at package level: an in-body MustCompile recompiles per run.
var releaseVersionRe = regexp.MustCompile(`(?m)^## \d`)

func TestReleaseTagGuardReadsTheWholePublishedSet(t *testing.T) {
	text := readRepoFile(t, filepath.Join(moduleRoot(t), ".github", "workflows", "release.yml"))
	i := strings.Index(text, "gh release list")
	if i < 0 {
		t.Fatal("release.yml has no gh release list; the guard reads no published set to compare the tag against")
	}
	line := text[i:]
	if end := strings.IndexByte(line, '\n'); end >= 0 {
		line = line[:end]
	}
	limit := releaseLimitRe.FindStringSubmatch(line)
	if limit == nil {
		t.Fatalf("gh release list carries no --limit, so it reads gh's default of 30 releases:\n%s", line)
	}
	// Twice what this repository has published, counted from the
	// `## <version>` headings in CHANGELOG.md rather than typed in, and far
	// under the API's 1000-per-page ceiling, so the bound is headroom rather
	// than a guess at today's count. A typed count goes stale on the next
	// release and passes below the real ceiling while claiming to match;
	// counting makes the guard fail the release that outgrows twice its own
	// published set. The workflow limit itself must still be raised by hand
	// before that point.
	changelog := readRepoFile(t, filepath.Join(moduleRoot(t), "CHANGELOG.md"))
	published := len(releaseVersionRe.FindAllString(changelog, -1))
	if published == 0 {
		t.Fatal("CHANGELOG.md names no released version, so the --limit comparison below is over nothing and passes for any limit")
	}
	n, err := strconv.Atoi(limit[1])
	if err != nil {
		t.Fatalf("--limit %q is not a number: %v", limit[1], err)
	}
	// Divided, not published*2: the product form wraps negative if a
	// future tree ever named past MaxInt/2 versions, reading every limit
	// as failing. n < 2*published iff n/2 < published (integer division
	// exact here: n/2 < p iff n < 2p for non-negative n, p).
	if n/2 < published {
		t.Errorf("gh release list reads %d releases; the guard compares the tag against the whole published set, and the tree names %d", n, published)
	}
}
