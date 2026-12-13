// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package envx reads the boolean environment variables gauntlet documents.
//
// Five consumer-facing variables mean "on" or "off" by their value rather
// than by their presence: CLICOLOR_FORCE, FORCE_COLOR, GAUNTLET_NO_ANIMATION,
// NO_MOTION, and REDUCED_MOTION. They are read from two packages, the plain
// reporter in internal/report and the dashboard in internal/ui, and each held
// its own copy of the list of values that mean off. docs/CLI.md states that
// list once for all of them, so two copies of the rule are two places to edit
// when it changes, and one of them answers differently the moment somebody
// forgets. Both read it here.
package envx

import "strings"

// off reports whether a value means "off" for a documented boolean variable.
// Anything else, including a value that is not a boolean at all, means "on":
// the variable is an opt-in the operator sets deliberately, and refusing to
// read it would silently ignore a setting someone typed.
//
// TrimSpace, not ToLower: the trim is a slice, so no lowercased copy is
// allocated. On is read on every dashboard tick (motionOff), so the
// allocation was per-tick churn. The words are matched by a byte fold
// instead of EqualFold: EqualFold also folds non-ASCII letters (ſ to s,
// K to k), so the fold is taken only when every byte is ASCII, where the
// two agree exactly ("false", "no" and "off" are ASCII), and a non-ASCII
// value keeps the EqualFold loop it had.
func off(value string) bool {
	value = strings.TrimSpace(value)
	if value == "" || value == "0" {
		return true
	}
	if isASCII(value) {
		fold := func(b byte) byte {
			if 'A' <= b && b <= 'Z' {
				return b + ('a' - 'A')
			}
			return b
		}
		switch len(value) {
		case 2: // "no"
			return fold(value[0]) == 'n' && fold(value[1]) == 'o'
		case 3: // "off"
			return fold(value[0]) == 'o' && fold(value[1]) == 'f' && fold(value[2]) == 'f'
		case 5: // "false"
			return fold(value[0]) == 'f' && fold(value[1]) == 'a' && fold(value[2]) == 'l' &&
				fold(value[3]) == 's' && fold(value[4]) == 'e'
		}
		return false
	}
	for _, word := range [...]string{"false", "no", "off"} {
		if strings.EqualFold(value, word) {
			return true
		}
	}
	return false
}

// isASCII reports whether every byte of s is below 0x80, the domain where
// the ASCII byte fold above and strings.EqualFold agree.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// On reports whether a documented boolean variable's value means on.
//
// The value is trimmed and case-folded first: a value that arrived in another
// case, or with a trailing space, is the same answer, and every one of these
// variables is read in whatever environment a wrapper script or a CI runner
// set up. NO_COLOR is not one of them and is not routed here: it counts at any
// value but empty, 0 and false included (no-color.org).
func On(value string) bool {
	return !off(value)
}

// Resolve reads a family of names for one switch in precedence order: the
// first non-blank value decides, and a blank one (unset, or a template's
// present-but-empty) defers to the next name. decided is false when every
// value is blank, so the caller falls through to its own default. An
// explicit false in an earlier name therefore outranks an ambient true in a
// later one, the same precedence GH_TOKEN holds over GITHUB_TOKEN.
func Resolve(values ...string) (on, decided bool) {
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			continue
		}
		return On(value), true
	}
	return false, false
}
