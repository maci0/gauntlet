// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package envx

import (
	"strings"
	"testing"
)

// TestOnMatchesEqualFoldReference pins the allocation-free ASCII fold in
// off to its EqualFold reference on every case pattern the contract
// separates: each off-word in every mixed case, the words with one letter
// changed, padded forms, and the non-ASCII folds EqualFold accepts
// (long s, Kelvin sign) beside near-misses it rejects. A fold that
// disagrees flips a documented variable's meaning silently.
func TestOnMatchesEqualFoldReference(t *testing.T) {
	refOn := func(v string) bool {
		v = strings.TrimSpace(v)
		if v == "" || v == "0" {
			return false
		}
		for _, w := range []string{"false", "no", "off"} {
			if strings.EqualFold(v, w) {
				return false
			}
		}
		return true
	}
	words := []string{"false", "no", "off"}
	variants := []string{"", "0", "1", "true", "yes", "on", "disabled", "anything else", " ", "fals", "of", "n", "falsex", "offx", "nox", "falſe", "ofſ", "K", "K", "ſ", "ﬀ", "İ", "AÄ"}
	for _, w := range words {
		for mask := 0; mask < 1<<len(w); mask++ {
			b := []byte(w)
			for i := range b {
				if mask&(1<<i) != 0 && 'a' <= b[i] && b[i] <= 'z' {
					b[i] -= 'a' - 'A'
				}
			}
			variants = append(variants, string(b), " "+string(b)+" ", "\t"+string(b))
		}
		for i := range w {
			b := []byte(w)
			if b[i] == 'x' {
				b[i] = 'y'
			} else {
				b[i] = 'x'
			}
			variants = append(variants, string(b))
		}
	}
	for _, v := range variants {
		if got, want := On(v), refOn(v); got != want {
			t.Errorf("On(%q) = %v, EqualFold reference %v", v, got, want)
		}
	}
}
