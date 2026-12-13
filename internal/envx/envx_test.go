// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package envx

import "testing"

// The list of values that mean off is what docs/CLI.md promises the operator,
// so it is pinned here rather than left to whichever call site reads it. A
// value that means on and a value nobody thought of both read as on: the
// operator set the variable deliberately, and ignoring it would leave a
// setting that looks applied and is not.
func TestOn(t *testing.T) {
	cases := []struct {
		value string
		want  bool
	}{
		{"1", true},
		{"true", true},
		{"yes", true},
		{"on", true},
		{"disabled", true},
		{"anything else", true},
		{"", false},
		{" ", false},
		{"0", false},
		{"false", false},
		{"FALSE", false},
		{" False ", false},
		{"no", false},
		{"NO", false},
		{"off", false},
		{"OFF", false},
		{"falſe", false},
		{"ofſ", true},
		{" off\t", false},
	}
	for _, c := range cases {
		if got := On(c.value); got != c.want {
			t.Errorf("On(%q) = %v, want %v", c.value, got, c.want)
		}
	}
}

// Resolve pins family precedence: the first non-blank value decides, so an
// explicit false outranks a later ambient true, and blanks defer.
func TestResolve(t *testing.T) {
	cases := []struct {
		name    string
		values  []string
		on      bool
		decided bool
	}{
		{"first true decides", []string{"1", "0"}, true, true},
		{"first false outranks later true", []string{"0", "1"}, false, true},
		{"blank defers", []string{"", "1"}, true, true},
		{"padded blank defers", []string{"  ", "false"}, false, true},
		{"all blank undecided", []string{"", " "}, false, false},
		{"no values undecided", nil, false, false},
	}
	for _, c := range cases {
		on, decided := Resolve(c.values...)
		if on != c.on || decided != c.decided {
			t.Errorf("%s: Resolve(%q) = (%v, %v), want (%v, %v)", c.name, c.values, on, decided, c.on, c.decided)
		}
	}
}
