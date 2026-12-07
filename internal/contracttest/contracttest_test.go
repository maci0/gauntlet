// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package contracttest

import (
	"slices"
	"testing"
)

func TestAssertSurfaceUnchangedSortedInputsNotMutated(t *testing.T) {
	in := []string{"b", "a", "c"}
	got := slices.Sorted(slices.Values(in))
	if !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("sortedCopy = %v, want [a b c]", got)
	}
	if !slices.Equal(in, []string{"b", "a", "c"}) {
		t.Fatalf("Sorted mutated its input: %v", in)
	}
}

func TestNameDiffSplitsMissingAndExtra(t *testing.T) {
	missing, extra := nameDiff([]string{"a", "b", "c"}, []string{"a", "x", "c"})
	if !slices.Equal(missing, []string{"b"}) || !slices.Equal(extra, []string{"x"}) {
		t.Fatalf("nameDiff = (%v, %v), want ([b], [x])", missing, extra)
	}
}

func TestQuoteAll(t *testing.T) {
	if got := quoteAll([]string{"a", "b"}); got != `"a", "b"` {
		t.Fatalf("quoteAll = %q, want %q", got, `"a", "b"`)
	}
}
