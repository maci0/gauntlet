// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// CHANGELOG.md states the consumer contract: the run journal's event
// stream is API, because docs/RUNS.md tells operators to read it with jq
// or their own tools. Every other surface the contract names has a
// snapshot (flags, commands, exit codes, environment variables in
// cmd/gauntlet; review and set names in internal/prompt). The `ev` values had
// none, so renaming or dropping one would break a consumer's jq query with
// nothing failing here.

// goldenEventKinds is the `ev` field of every line in a run journal.
var goldenEventKinds = []string{
	"commit", "log", "loop_end", "loop_start", "merge", "pull_request",
	"reload", "review_end", "review_start", "run_end", "run_start",
}

// declaredEventKinds is every Kind constant in event.go, sorted.
func declaredEventKinds() []string {
	kinds := []string{
		string(EvRunStart), string(EvLoopStart), string(EvReviewStart),
		string(EvReviewEnd), string(EvMerge), string(EvPullRequest),
		string(EvCommit), string(EvLoopEnd), string(EvRunEnd),
		string(EvUsage), string(EvLog), string(EvOutput), string(EvReload),
	}
	slices.Sort(kinds)
	return kinds
}

func TestJournalEventKindsMatchTheContract(t *testing.T) {
	got := declaredEventKinds()
	journaled := make([]string, 0, len(got))
	for _, kind := range got {
		if !Droppable(Kind(kind)) {
			journaled = append(journaled, kind)
		}
	}
	if !slices.Equal(journaled, goldenEventKinds) {
		t.Fatalf("the journaled event-kind surface changed\n  got:  %s\n  want: %s\nremovals and renames are breaking and wait for the next major version; additions may land in a minor. Record the change in CHANGELOG.md, document the kind in docs/RUNS.md, and update goldenEventKinds in the same commit.",
			strings.Join(journaled, ", "), strings.Join(goldenEventKinds, ", "))
	}
}

// docs/RUNS.md is what a consumer reads to write the query, so a kind the
// runner journals and the page does not describe is an undocumented event.
func TestJournalEventKindsAreDocumented(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "RUNS.md"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, kind := range goldenEventKinds {
		if !strings.Contains(text, "`"+kind+"`") {
			t.Errorf("docs/RUNS.md does not document the %q event; the run journal's event stream is consumer contract API", kind)
		}
	}
}

// A handoff written by another binary carries commit counters as plain
// ints: a negative must not subtract, and MaxInt plus one must saturate.
func TestSeedSaturatesCommitCounters(t *testing.T) {
	st := NewStats(time.Time{}, nil)
	st.Seed(nil, -5, -1)
	if st.CommitRuns() != 0 || st.CommitFails() != 0 {
		t.Fatalf("negative seed counters = %d/%d, want 0/0", st.CommitRuns(), st.CommitFails())
	}
	// A Stats seeds once: the second call above already claimed it, so this
	// repeat converges on the first call's state instead of adding again.
	st.Seed(nil, 3, 2)
	if st.CommitRuns() != 0 || st.CommitFails() != 0 {
		t.Fatalf("repeat-seeded counters = %d/%d, want 0/0", st.CommitRuns(), st.CommitFails())
	}
	fresh := NewStats(time.Time{}, nil)
	fresh.Seed(nil, 3, 2)
	if fresh.CommitRuns() != 3 || fresh.CommitFails() != 2 {
		t.Fatalf("seeded counters = %d/%d, want 3/2", fresh.CommitRuns(), fresh.CommitFails())
	}
	maxInt := int(^uint(0) >> 1)
	total := maxInt
	addSaturating(&total, 1)
	if total != maxInt {
		t.Fatalf("addSaturating(MaxInt,1) = %d, want MaxInt", total)
	}
	addSaturating(&total, -1)
	if total != maxInt {
		t.Fatalf("addSaturating(MaxInt,-1) = %d, want MaxInt unchanged", total)
	}
	// A negative accumulator is no count: it takes the addend rather than
	// staying negative, as report's addSaturating reads the pair and as
	// Counts.Total already ignores a negative bucket.
	neg := -4
	addSaturating(&neg, 3)
	if neg != 3 {
		t.Fatalf("addSaturating(-4,3) = %d, want 3", neg)
	}
	c := Counts{OK: -5}
	c.Add(Counts{OK: 3})
	if c.OK != 3 {
		t.Fatalf("Counts{OK:-5}.Add(Counts{OK:3}).OK = %d, want 3", c.OK)
	}
	bounded := -4
	addBounded(&bounded, 3)
	if bounded != 3 {
		t.Fatalf("addBounded(-4,3) = %d, want 3", bounded)
	}
}
