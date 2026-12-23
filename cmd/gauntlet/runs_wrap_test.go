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
// FAILED count beside its own positive OK. The fold must saturate.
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
}
