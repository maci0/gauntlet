// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package humanize

import "testing"

// TestPluralMatchesCount pins Plural to Count's spelling on both sides of the
// first separator: every count but one reads exactly as Count(n)+" "+many.
func TestPluralMatchesCount(t *testing.T) {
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
