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
// On is read on every dashboard tick (motionOff), so nothing here allocates.
func off(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || value == "0" || strings.EqualFold(value, "false") ||
		strings.EqualFold(value, "no") || strings.EqualFold(value, "off")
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
