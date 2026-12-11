// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"regexp"
	"testing"
)

// TestParseShortstatMatchesRegexReference pins the hand scan in
// parseShortstat to the two regexes it replaced, on every digit-run
// shape the old captures could take. The scan skips a whole digit run
// after checking it, so a run glued to a keyword, a second count after
// a refused first, and counts past MaxInt all have a reference answer
// here; a drift in the skip (landing inside the next run) or in the
// keyword match changes a count and fails instead of passing as the
// plausible ordinary case.
func TestParseShortstatMatchesRegexReference(t *testing.T) {
	insRe := regexp.MustCompile(`(\d+) insertion`)
	delRe := regexp.MustCompile(`(\d+) deletion`)
	ref := func(out []byte) Stats {
		var st Stats
		if m := insRe.FindSubmatch(out); m != nil {
			st.Ins = parseCount(m[1])
		}
		if m := delRe.FindSubmatch(out); m != nil {
			st.Del = parseCount(m[1])
		}
		return st
	}
	cases := []string{
		"",
		" 3 files changed, 12 insertions(+), 4 deletions(-)",
		" 1 file changed, 1 insertion(+), 1 deletion(-)",
		"99 files changed, 0 insertions(+), 0 deletions(-)",
		"5 insertionx 7 insertions",
		"12insertion 3 deletion",
		"9foo1 insertions, 2 deletions",
		"123 bubbles, 45 insertions, 6 deletions",
		"insertion123 deletion 4 insertions",
		"1 insertions, 2 insertion, 3 deletions",
		"  12 insertions, 34 deletions, 56 insertions, 78 deletions",
		"7 deletions first, 8 insertions, 9 deletions",
		"2 insertions 3 insertions",
		"99999999999999999999 insertions, 2 deletions",
		"1 insertion 99999999999999999999 deletion",
		"18446744073709551615 insertions, 1 deletion",
		"12345foo 9 insertions, 8 deletions",
		"2026 insertions? 5 deletions",
	}
	for _, out := range cases {
		if got, want := parseShortstat([]byte(out)), ref([]byte(out)); got != want {
			t.Errorf("parseShortstat(%q) = %+v, want regex reference %+v", out, got, want)
		}
	}
	// Premise: the corpus reaches a refused first count with a later
	// count behind it, so the scan must not stop at the refusal.
	if got := parseShortstat([]byte(cases[13])); got.Del != 2 {
		t.Fatalf("premise broken: refused-count case = %+v, want later deletion 2", got)
	}
}
