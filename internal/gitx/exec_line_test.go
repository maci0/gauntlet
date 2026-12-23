// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import "testing"

// A git error is one line in the log, the summary, and the journal, which drop
// the line breaks and would run its sentences together.
func TestGitErrorIsOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"": "",
		"fatal: a: File exists.\n\nAnother git process seems to be running.\n":                       "fatal: a: File exists.; Another git process seems to be running.",
		"error: these files would be overwritten by merge:\n\ta b.txt\n\tc.txt\r\nPlease move them.": "error: these files would be overwritten by merge: a b.txt; c.txt; Please move them.",
	} {
		if got := oneLine(in); got != want {
			t.Errorf("oneLine(%q) = %q, want %q", in, got, want)
		}
	}
}
