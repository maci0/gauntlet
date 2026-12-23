// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"strings"
	"testing"
	"unicode"
)

// The gate compares bytes, so its case fold is spelled by hand: a member of an
// orbit it misses (the KELVIN SIGN was one) reads as "no usage" on every line
// spelled with it. Every rune is tried in each of the four places against the
// standard library's fold, so a Go version whose tables grow a member fails
// here with the rune named.
func TestMayCarryUsageFoldsEveryRune(t *testing.T) {
	const word = "oken"
	for i := range word {
		for r := rune(0); r <= unicode.MaxRune; r++ {
			if r >= 0xD800 && r <= 0xDFFF {
				continue // surrogates are not decodable runes
			}
			line := word[:i] + string(r) + word[i+1:]
			if got, want := MayCarryUsage(line), strings.EqualFold(line, word); got != want {
				t.Fatalf("MayCarryUsage(%q) with %U = %v, want %v", line, r, got, want)
			}
		}
	}
}
