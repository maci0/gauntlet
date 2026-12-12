// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package contracttest holds the surface assertion shared by the
// contract snapshots in cmd/gauntlet and internal/prompt. It is
// test-only support code with no production importers.
package contracttest

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// AssertSurfaceUnchanged fails on any difference between want and got,
// listing removals and additions separately so the required SemVer
// bump is obvious. Inputs are sorted copies; the slices passed in are
// not mutated.
func AssertSurfaceUnchanged(t *testing.T, what string, want, got []string) {
	t.Helper()
	removed, added := nameDiff(slices.Sorted(slices.Values(want)), slices.Sorted(slices.Values(got)))
	if len(removed) == 0 && len(added) == 0 {
		return
	}
	t.Fatalf("the %s surface changed; CHANGELOG.md's consumer contract makes these names API\n  removed: %s\n  added:   %s\nremovals and renames are breaking and wait for the next major version; additions may land in a minor. Record the change in CHANGELOG.md and update the snapshot in this test in the same commit.",
		what, quoteAll(removed), quoteAll(added))
}

func nameDiff(want, got []string) (missing, extra []string) {
	// A name appearing more often on one side than the other is a change
	// even when the set is identical: a duplicated flag, command or env
	// var (or a dropped duplicate golden) must not pass as unchanged on
	// the strength of the set alone. Count occurrences per name and
	// report each surplus copy once per excess occurrence, so the
	// failure names the duplicate itself.
	counts := make(map[string]int, len(want))
	for _, n := range want {
		counts[n]++
	}
	for _, n := range got {
		if counts[n] > 0 {
			counts[n]--
			continue
		}
		extra = append(extra, n)
	}
	for n, c := range counts {
		for range c {
			missing = append(missing, n)
		}
	}
	slices.Sort(missing)
	slices.Sort(extra)
	return missing, extra
}

func quoteAll(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = strconv.Quote(n)
	}
	return strings.Join(quoted, ", ")
}
