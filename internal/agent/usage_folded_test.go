// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"testing"
	"unicode"
)

// TestFoldedRuneOkenMembersAreExact: foldedRune unfolds only the runes
// that can fold to O, K, E or N and returns every other rune unchanged,
// so its correctness rests on one fact asserted in usage.go without an
// in-tree proof: no other rune folds to one of those four letters. The
// line-level gate tests exercise the four letters through whole lines,
// but a member missed here (the KELVIN SIGN was the historical one)
// parses as "no usage" on every line spelled with it. Pin the
// membership exhaustively over the rune range: a Go version whose
// fold table grows a member, or this switch dropping an arm, fails
// here with the rune named.
func TestFoldedRuneOkenMembersAreExact(t *testing.T) {
	wantMembers := map[rune]rune{
		'k': 'K', 'K': 'K', 0x212A: 'K',
		'o': 'O', 'O': 'O',
		'e': 'E', 'E': 'E',
		'n': 'N', 'N': 'N',
	}
	for _, want := range []rune{'O', 'K', 'E', 'N'} {
		for r := rune(0); r <= unicode.MaxRune; r++ {
			if r >= 0xD800 && r <= 0xDFFF {
				continue // surrogates are not decodable runes
			}
			// The reference: r folds to want iff want is in r's
			// simple-fold orbit (ASCII letters fold by case alone,
			// which SimpleFold already expresses).
			foldsToWant := false
			for f := r; ; {
				if f == want {
					foldsToWant = true
					break
				}
				f = unicode.SimpleFold(f)
				if f == r {
					break
				}
			}
			member, declared := wantMembers[r]
			if foldsToWant && member != want {
				t.Fatalf("rune %U (%q) folds to %c, but foldedRune's table has no %c arm for it", r, r, want, want)
			}
			if declared && member == want && foldedRune(r) != want {
				t.Fatalf("foldedRune(%U) = %U, want %c", r, foldedRune(r), want)
			}
		}
	}
	// And the table itself: each declared member folds as claimed.
	for r, want := range wantMembers {
		if got := foldedRune(r); got != want {
			t.Errorf("foldedRune(%U) = %U, want %c", r, got, want)
		}
	}
}
