// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/maci0/gauntlet/internal/journal"
)

// A journal row read from a hand-written or newer build can carry buckets
// at the int ceiling. The FAILED column folds Failed+Timeouts+Conflicts+
// Other: a plain sum wraps negative and prints a failed run as a negative
// FAILED count beside its own positive OK. The fold must saturate at both
// ends. The negative end matters because the other saturating folds in
// this tree read a negative addend as no count (runner's addSaturating,
// report's addSaturating); this one clamps the sum instead, so
// MinInt + 1 stays MinInt rather than wrapping to a positive count.
func TestRunsFailedColumnSaturates(t *testing.T) {
	cases := []struct {
		name string
		row  journal.Summary
		want string
	}{
		{
			name: "failed and timeouts at ceiling",
			row:  journal.Summary{RunID: "r1", Failed: math.MaxInt, Timeouts: math.MaxInt},
			want: strconv.Itoa(math.MaxInt),
		},
		{
			name: "all buckets at ceiling",
			row:  journal.Summary{RunID: "r1", Failed: math.MaxInt, Timeouts: math.MaxInt, Conflicts: math.MaxInt, Other: math.MaxInt},
			want: strconv.Itoa(math.MaxInt),
		},
		{
			name: "ordinary sum",
			row:  journal.Summary{RunID: "r1", Failed: 2, Timeouts: 3, Conflicts: 4, Other: 5},
			want: "14",
		},
		{
			name: "folded timeouts not double counted",
			row:  journal.Summary{RunID: "r1", Failed: 7, Timeouts: 100, Folded: true},
			want: "7",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cols := newRunsColumns([]journal.Summary{c.row})
			idx := -1
			for i := range cols {
				if cols[i].head == "FAILED" {
					idx = i
					break
				}
			}
			if idx < 0 {
				t.Fatalf("no FAILED column in %v", cols)
			}
			if got := cols[idx].cells[0]; got != c.want {
				t.Errorf("FAILED cell = %q, want %q", got, c.want)
			}
			if strings.HasPrefix(cols[idx].cells[0], "-") && c.want != strconv.Itoa(math.MinInt) {
				t.Errorf("FAILED cell wrapped negative: %q", cols[idx].cells[0])
			}
		})
	}
	// The clamp itself, both directions: MaxInt+1 saturates up, MinInt-1
	// saturates down. No other test reaches this helper, and the sibling
	// helpers in runner/report clamp a negative addend to nothing rather
	// than to MinInt, so a copy-paste swap or a dropped branch here passes
	// every other saturation test in the tree.
	if got := saturatingAdd(math.MaxInt, 1); got != math.MaxInt {
		t.Errorf("saturatingAdd(MaxInt,1) = %d, want %d", got, math.MaxInt)
	}
	if got := saturatingAdd(math.MinInt, -1); got != math.MinInt {
		t.Errorf("saturatingAdd(MinInt,-1) = %d, want %d", got, math.MinInt)
	}
	if got := saturatingAdd(math.MinInt, 1); got != math.MinInt+1 {
		t.Errorf("saturatingAdd(MinInt,1) = %d, want %d", got, math.MinInt+1)
	}
	if got := saturatingAdd(2, 3); got != 5 {
		t.Errorf("saturatingAdd(2,3) = %d, want 5", got)
	}
}
