// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"math"
	"regexp"
	"strconv"
	"testing"
)

// FuzzParseShortstat pins the hand scan in parseShortstat against an
// independent regexp+strconv oracle on arbitrary git output bytes. The
// output comes from a `git` binary on PATH, so a hostile or broken git
// could print anything; a misparse here is a wrong insertion/deletion
// count in the journal, and a figure past the bound parsed as a huge
// positive would report a review deleting quintillions of lines.
var (
	shortstatInsRe = regexp.MustCompile(`(\d+) insertion`)
	shortstatDelRe = regexp.MustCompile(`(\d+) deletion`)
)

// shortstatOracleCount reads one digit run with strconv under the same
// bounds as parseCount (past maxPlausibleCount or MaxInt is no count),
// sharing no scan code with parseShortstat.
func shortstatOracleCount(digits []byte) int {
	n, err := strconv.ParseUint(string(digits), 10, 64)
	if err != nil || n > maxPlausibleCount || n > uint64(math.MaxInt) {
		return 0
	}
	return int(n)
}

func FuzzParseShortstat(f *testing.F) {
	seeds := []string{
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
		" 1 file changed",
		"1099511627776 insertions, 1099511627777 deletions",
	}
	for _, s := range seeds {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, out []byte) {
		got := parseShortstat(out)
		var want Stats
		if m := shortstatInsRe.FindSubmatch(out); m != nil {
			want.Ins = shortstatOracleCount(m[1])
		}
		if m := shortstatDelRe.FindSubmatch(out); m != nil {
			want.Del = shortstatOracleCount(m[1])
		}
		if got != want {
			t.Fatalf("parseShortstat(%q) = %+v, want regexp oracle %+v", out, got, want)
		}
		if got.Ins < 0 || got.Del < 0 {
			t.Fatalf("parseShortstat(%q) = %+v, negative count", out, got)
		}
	})
}
