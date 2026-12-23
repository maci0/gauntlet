// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import "testing"

// An empty Summary: line before the goal line ends the summary half at the
// empty line, but Desc is a separate scan with no such stop: the one-pass
// metadata derivation must still find the goal below it, or a bundled
// review's Desc and Summary both read empty where the project path finds
// them. A goal above the empty line is the fallback, as before.
func TestEmptySummaryLineBeforeGoalStillYieldsDesc(t *testing.T) {
	for _, body := range []string{
		"Summary:\nYour goal is to audit the thing.\n",
		"Summary: \x00\x1b\nYour goal is to audit the thing.\n",
		"Summary:\nnot a goal\nYour goal is to audit the thing.\n",
	} {
		summary, desc := summaryAndDescFromBody(body)
		if desc != "audit the thing." {
			t.Fatalf("summaryAndDescFromBody(%q) desc = %q, want %q (summary %q)", body, desc, "audit the thing.", summary)
		}
		if got := descFromBody(body); got != desc {
			t.Fatalf("descFromBody(%q) = %q, one-pass desc = %q", body, got, desc)
		}
	}
	summary, desc := summaryAndDescFromBody("Your goal is to audit the thing.\nSummary:\n")
	if summary != "audit the thing." || desc != "audit the thing." {
		t.Fatalf("goal-before-empty = %q/%q, want fallback twice", summary, desc)
	}
	summary, desc = summaryAndDescFromBody("Summary: short\nYour goal is to audit the thing.\n")
	if summary != "short" || desc != "audit the thing." {
		t.Fatalf("declared-before-goal = %q/%q, want short/audit", summary, desc)
	}
}
