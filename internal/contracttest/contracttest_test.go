// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package contracttest

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// AssertSurfaceUnchanged promises sorted copies, so a caller's golden
// snapshot in declared order must survive a call untouched: sorting the
// caller's slices in place would reorder the golden before the diff,
// hiding that the declared order itself moved. An equal surface (as a
// set) must return quietly and leave both inputs byte-identical.
func TestAssertSurfaceUnchangedDoesNotMutateInputs(t *testing.T) {
	want := []string{"beta", "alpha"}
	got := []string{"alpha", "beta"}
	wantCopy := slices.Clone(want)
	gotCopy := slices.Clone(got)
	AssertSurfaceUnchanged(t, "flag name", want, got)
	if !slices.Equal(want, wantCopy) || !slices.Equal(got, gotCopy) {
		t.Fatalf("AssertSurfaceUnchanged mutated its inputs: want %v (was %v), got %v (was %v)", want, wantCopy, got, gotCopy)
	}
}

func TestNameDiffSplitsMissingAndExtra(t *testing.T) {
	missing, extra := nameDiff([]string{"a", "b", "c"}, []string{"a", "x", "c"})
	if !slices.Equal(missing, []string{"b"}) || !slices.Equal(extra, []string{"x"}) {
		t.Fatalf("nameDiff = (%v, %v), want ([b], [x])", missing, extra)
	}
}

// A set-equal surface with different multiplicities is a change: a
// duplicated flag/command/env name, or a golden that lost a duplicate,
// passed the set diff unchanged while the surface's count moved.
func TestNameDiffReportsDuplicates(t *testing.T) {
	missing, extra := nameDiff([]string{"a", "b"}, []string{"a", "a", "b"})
	if len(missing) != 0 || !slices.Equal(extra, []string{"a"}) {
		t.Fatalf("nameDiff duplicate got = (%v, %v), want ([], [a])", missing, extra)
	}
	missing, extra = nameDiff([]string{"a", "a", "b"}, []string{"a", "b"})
	if !slices.Equal(missing, []string{"a"}) || len(extra) != 0 {
		t.Fatalf("nameDiff dropped duplicate = (%v, %v), want ([a], [])", missing, extra)
	}
	if missing, extra := nameDiff([]string{"a", "b"}, []string{"a", "b"}); len(missing) != 0 || len(extra) != 0 {
		t.Fatalf("nameDiff equal = (%v, %v), want both empty", missing, extra)
	}
}

func TestQuoteAll(t *testing.T) {
	for _, c := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{}, ""},
		{[]string{"a"}, `"a"`},
		{[]string{"a", "b"}, `"a", "b"`},
		// A name carrying a quote, backslash, or newline must stay one
		// quoted token: the failure message prints these names raw, so an
		// unescaped quote would let a renamed flag read as two names.
		{[]string{`a"b`}, `"a\"b"`},
		{[]string{`a\b`}, `"a\\b"`},
		{[]string{"a\nb"}, `"a\nb"`},
		{[]string{"tab\tname"}, `"tab\tname"`},
	} {
		if got := quoteAll(c.in); got != c.want {
			t.Fatalf("quoteAll(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// AssertSurfaceUnchanged is the guard every contract snapshot reports
// through, so its failure path is the one path that must be pinned: a
// version that only ever returns would let a removed flag, command, or
// env var pass every snapshot it is meant to hold. testing.T cannot be
// faked, so the test re-runs itself in a child process of the same test
// binary, flagged by env var, and checks the child's failure output.
func TestAssertSurfaceUnchangedFailsOnMismatch(t *testing.T) {
	if mode := os.Getenv("GAUNTLET_CONTRACTTEST_CHILD"); mode != "" {
		// Child: trigger the fatal. If the helper ever stops failing on a
		// mismatch, this Fatal is what the parent sees instead.
		AssertSurfaceUnchanged(t, "flag name",
			[]string{"alpha", "beta"}, []string{"alpha", "gamma"})
		t.Fatal("AssertSurfaceUnchanged passed on a mismatched surface")
	}
	out, err := runChild(t)
	if err == nil {
		t.Fatalf("child unexpectedly passed:\n%s", out)
	}
	for _, want := range []string{"removed:", `"beta"`, "added:", `"gamma"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("child failure output missing %q:\n%s", want, out)
		}
	}
}

// runChild re-executes this test binary running only
// TestAssertSurfaceUnchangedFailsOnMismatch, with the env flag that selects
// the child branch.
func runChild(t *testing.T) (string, error) {
	t.Helper()
	cmd := exec.Command(os.Args[0],
		"-test.run", "^TestAssertSurfaceUnchangedFailsOnMismatch$", "-test.v")
	cmd.Env = append(os.Environ(), "GAUNTLET_CONTRACTTEST_CHILD=1")
	out, err := cmd.CombinedOutput()
	return string(out), err
}
