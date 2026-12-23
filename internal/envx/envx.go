// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package envx reads the boolean environment variables gauntlet documents.
//
// Such a variable means "on" or "off" by its value rather than by its presence.
// The plain reporter (internal/report) and the dashboard (internal/ui) both read
// theirs here, by the one list of values that mean off.
package envx

import "strings"

// On reports whether a documented boolean variable's value means on: anything
// but blank, 0, false, no, or off, trimmed and in any case. A value that is not
// a boolean at all is on, since somebody set it deliberately. NO_COLOR is not
// routed here: it counts at any value but empty, 0 and false included
// (no-color.org).
//
// The dashboard reads it on every tick, so nothing here allocates.
func On(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && value != "0" && !strings.EqualFold(value, "false") &&
		!strings.EqualFold(value, "no") && !strings.EqualFold(value, "off")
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
