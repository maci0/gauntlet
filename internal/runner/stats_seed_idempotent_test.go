// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"
	"time"
)

func TestSeedTwiceIsIdempotent(t *testing.T) {
	st := NewStats(time.Now(), nil)
	rows := []Result{{Review: "a-review", Status: StatusOK, Tokens: 100, Elapsed: time.Second}}
	st.Seed(rows, 1, 0)
	st.Seed(rows, 1, 0)
	if got := st.Tokens(); got != 100 {
		t.Fatalf("tokens after double seed = %d, want 100", got)
	}
	if got := st.Counts().Total(); got != 1 {
		t.Fatalf("count total after double seed = %d, want 1", got)
	}
	if got := len(st.Results()); got != 1 {
		t.Fatalf("results after double seed = %d, want 1", got)
	}
	if got := st.CommitRuns(); got != 1 {
		t.Fatalf("commit runs after double seed = %d, want 1", got)
	}
}
