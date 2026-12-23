// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import "testing"

// Names hands out a copy: the list and byName are one invariant, so a
// caller rewriting a returned name must not desync Get from Names.
func TestSetNamesReturnsACopy(t *testing.T) {
	s := Set{
		names: []string{"bundled-1"},
		byName: map[string]Review{
			"bundled-1": {Name: "bundled-1", Origin: Bundled},
		},
	}
	got := s.Names()
	got[0] = "renamed-1"
	if _, ok := s.Get("bundled-1"); !ok {
		t.Fatal("mutating the returned slice renamed the review in the set")
	}
	if _, ok := s.Get("renamed-1"); ok {
		t.Fatal("mutating the returned slice invented a review in the set")
	}
	if again := s.Names(); again[0] != "bundled-1" {
		t.Fatalf("second Names() = %v, want the original name", again)
	}
}

// SetNames hands out a copy of the memoized list: renaming a returned
// name must not rename the set for the next caller.
func TestSetNamesFunctionReturnsACopy(t *testing.T) {
	first := SetNames()
	if len(first) == 0 {
		t.Fatal("SetNames() is empty")
	}
	want := first[0]
	first[0] = "renamed-set"
	if again := SetNames(); again[0] != want {
		t.Fatalf("second SetNames()[0] = %q, want %q", again[0], want)
	}
}
