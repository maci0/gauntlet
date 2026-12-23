// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"strconv"
	"testing"
)

// firstDottedPair is the oracle's own reading of the first dotted number pair,
// digit by digit where parseVersion matches a pattern: the first dot between
// two digits, and the digits around it. A number past MaxInt is unread.
func firstDottedPair(line string) (major, minor int, ok bool) {
	digit := func(i int) bool { return i >= 0 && i < len(line) && line[i] >= '0' && line[i] <= '9' }
	for dot := range len(line) {
		if line[dot] != '.' || !digit(dot-1) || !digit(dot+1) {
			continue
		}
		start, end := dot, dot+1
		for digit(start - 1) {
			start--
		}
		for digit(end) {
			end++
		}
		major, majorErr := strconv.Atoi(line[start:dot])
		minor, minorErr := strconv.Atoi(line[dot+1 : end])
		return major, minor, majorErr == nil && minorErr == nil
	}
	return 0, 0, false
}

// The line comes from whatever git is on PATH, and doctor claims from it that
// the machine meets the floor: an old git read as new, or one that cannot be
// read counted as either, is a wrong claim.
func FuzzBelowFloor(f *testing.F) {
	for _, s := range []string{
		"git version 2.43.0",
		"git version 2.24",
		"git version 2.23.6",
		"git version 1.99.9",
		"git version 3.0.0",
		"git version 2.39.3 (Apple Git-146)",
		"git version 2.43.0.windows.1",
		"git version 2.17.1 (Apple Git-55)",
		"",
		"git version unknown",
		"git version 2.x",
		"git version 99999999999999999999.1",
		"git version 2.99999999999999999999",
		"2.24",
		"v1.a2.3.4",
		"1..2",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		major, minor, ok := firstDottedPair(line)
		want := ok && (major < 2 || major == 2 && minor < 24)
		if below, known := BelowFloor(line); below != want || known != ok {
			t.Fatalf("BelowFloor(%q) = %v, %v; want %v, %v (read as %d.%d)", line, below, known, want, ok, major, minor)
		}
	})
}
