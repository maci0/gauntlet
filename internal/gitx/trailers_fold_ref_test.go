// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package gitx

import (
	"strings"
	"testing"
)

// TestFoldHelpersMatchStdlib pins the hand-rolled ASCII fold in
// aiTrailer (containsFold/equalFoldTrim/foldByte) to the stdlib
// EqualFold/Contains+ToLower reference it replaced, on the byte shapes
// where folding differs: mixed case, split matches, short batches, and
// non-ASCII bytes that must never fold onto an ASCII needle. A drift
// here flips a verdict silently: a human co-author stripped, or an AI
// trailer kept, while every full-message fixture still passed.
func TestFoldHelpersMatchStdlib(t *testing.T) {
	cases := []string{
		"",
		"x",
		"cursor",
		"CURSOR",
		"Cursor",
		"cuRsOr",
		"cursoragent@cursor.com",
		"CURSORAGENT@CURSOR.COM",
		"xxcursoragentxx",
		"cursoragen",
		"cursoragentx",
		"cursoragent",
		"Co-Authored-By: Cursor <cursoragent@cursor.com>",
		"  Co-Authored-By: Human <human@example.com>  ",
		"Generated-by: Cursor",
		"Made-with: Cursor",
		"made-with: anything",
		"MADE-WITH",
		"made-wİth: x",
		"co-authored-by",
		"CO-AUTHORED-BY",
		"co-authored-b",
		"co-authored-byx",
		"xco-authored-by",
		"c",
		"cu",
		"ĸursor",
		"ｃursor",
		"ſigned-off-by: test",
		"Cursor\x00agent",
		"\xffcursor\xfe",
		"ocursor",
		"cursorxagent",
	}
	for _, s := range cases {
		if got, want := containsFold(s, "cursoragent"), strings.Contains(strings.ToLower(s), "cursoragent"); got != want {
			t.Errorf("containsFold(%q, cursoragent) = %v, want stdlib %v", s, got, want)
		}
		if got, want := containsFold(s, "cursor"), strings.Contains(strings.ToLower(s), "cursor"); got != want {
			t.Errorf("containsFold(%q, cursor) = %v, want stdlib %v", s, got, want)
		}
		if got, want := equalFoldTrim(s, "co-authored-by"), strings.EqualFold(strings.TrimSpace(s), "co-authored-by"); got != want {
			t.Errorf("equalFoldTrim(%q, co-authored-by) = %v, want stdlib %v", s, got, want)
		}
		if got, want := equalFoldTrim(s, "generated-by"), strings.EqualFold(strings.TrimSpace(s), "generated-by"); got != want {
			t.Errorf("equalFoldTrim(%q, generated-by) = %v, want stdlib %v", s, got, want)
		}
		if got, want := equalFoldTrim(s, "made-with"), strings.EqualFold(strings.TrimSpace(s), "made-with"); got != want {
			t.Errorf("equalFoldTrim(%q, made-with) = %v, want stdlib %v", s, got, want)
		}
	}
	// A kept direction must be exercised, so the test cannot pass on a
	// corpus that never folds: the exact ASCII forms must fold equal.
	if !containsFold("xxCURSORagentxx", "cursoragent") || !equalFoldTrim("  MADE-WITH ", "made-with") {
		t.Fatalf("fold lost its positive direction on ASCII probes")
	}
}
