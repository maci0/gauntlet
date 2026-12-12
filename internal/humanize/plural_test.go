// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package humanize

import "testing"

// TestPluralFastPathMatchesCount pins Plural's no-separator fast path
// (0 <= n < 1000) against the Count-based spelling it skips, including
// the boundary values a digit typo would flip; the table in
// humanize_test covers only one fast-path value (0). Every fast-path
// input must read exactly as Count(n)+" "+many.
func TestPluralFastPathMatchesCount(t *testing.T) {
	for _, n := range []int{0, 1, 2, 9, 10, 11, 19, 20, 42, 99, 100, 101, 109, 110, 119, 200, 999} {
		want := Count(n) + " journals"
		if n == 1 {
			want = "1 journal"
		}
		if got := Plural(n, "journal", "journals"); got != want {
			t.Errorf("Plural(%d) = %q, want %q", n, got, want)
		}
	}
	for _, n := range []int{1000, 1200, -1, -10, -100, 1234567} {
		if want := Count(n) + " journals"; Plural(n, "journal", "journals") != want {
			t.Errorf("Plural(%d) = %q, want %q", n, Plural(n, "journal", "journals"), want)
		}
	}
	if got := Plural(12, "", ""); got != "12 " {
		t.Errorf("Plural(12, empty) = %q, want %q", got, "12 ")
	}
}
