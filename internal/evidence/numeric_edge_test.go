// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package evidence

import (
	"math"
	"testing"

	"github.com/maci0/gauntlet/internal/journal"
)

// TestHistoryWeightAtTheHalfBoundary pins the exact-half comparison at the
// edges the doubling form wrapped or misread: Changed at MaxInt doubled
// past int64 and wrapped negative, losing the boost; a negative Changed
// read a negative ratio as half. Ordinary halves keep their verdict.
func TestHistoryWeightAtTheHalfBoundary(t *testing.T) {
	cases := []struct {
		h    journal.ReviewHistory
		want float64
	}{
		{journal.ReviewHistory{Runs: 2, Changed: 1}, historyBoost},
		{journal.ReviewHistory{Runs: 4, Changed: 1}, 1},
		{journal.ReviewHistory{Runs: 3, Changed: math.MaxInt}, historyBoost},
		{journal.ReviewHistory{Runs: 3, Changed: math.MaxInt - 1}, historyBoost},
		{journal.ReviewHistory{Runs: 5, Changed: -3}, 1},
		{journal.ReviewHistory{Runs: 5, Changed: -1}, 1},
		{journal.ReviewHistory{Runs: 3, Changed: 0}, historyPenalty},
		{journal.ReviewHistory{Runs: 0, Changed: 5}, 1},
	}
	for _, c := range cases {
		if got := historyWeight(c.h); got != c.want {
			t.Errorf("historyWeight(%+v) = %v, want %v", c.h, got, c.want)
		}
	}
}

// TestTopReasonsComparesInThousandths pins the reason ordering to the
// integer comparison sortScored uses: exact-equal decimal weights that
// differ in float64 tie and keep rule order, and a NaN weight sorts last
// instead of tying every real weight cmp.Compare puts it against.
func TestTopReasonsComparesInThousandths(t *testing.T) {
	s := scored{reasons: []reason{
		{text: "dirty-three", weight: 2.9999999999999996},
		{text: "clean-three", weight: 3.0},
		{text: "nan-reason", weight: math.NaN()},
	}}
	if got := s.topReasons(3); got != "dirty-three, clean-three, nan-reason" {
		t.Fatalf("topReasons = %q, want dirty/clean tied in rule order, NaN last", got)
	}
	if got := s.topReasons(-1); got != "" {
		t.Fatalf("topReasons(-1) = %q, want empty", got)
	}
}

// TestTwentiethShareDoesNotWrap pins the twentieth-of-the-tree share at
// the counts the n*20 form wrapped: past MaxInt/20 the product reads
// negative, so a language present in a twentieth of an enormous tree
// scored as absent. Reachable counts (the scan caps at scanMaxFiles)
// keep the old verdicts; only the wrap is gone.
func TestTwentiethShareDoesNotWrap(t *testing.T) {
	for _, c := range []struct {
		total, want int
	}{
		{0, 0},
		{1, 1},
		{19, 1},
		{20, 1},
		{21, 2},
		{100, 5},
		{math.MaxInt, math.MaxInt/20 + 1},
		{-1, 0},
		{-20, 0},
		{-21, 0},
		{math.MinInt, 0},
	} {
		if got := twentiethOf(c.total); got != c.want {
			t.Errorf("twentiethOf(%d) = %d, want %d", c.total, got, c.want)
		}
	}
	// n at the wrap point is present: it is a twentieth of MaxInt rounded
	// up, so lang must not score it absent, and engineFiles must count it.
	huge := twentiethOf(math.MaxInt)
	s := signals{
		files: math.MaxInt, ext: map[string]int{".zz": huge},
		name: map[string]bool{}, path: map[string]bool{},
		mark: map[string]int{"gameengine": huge}, hot: map[string]int{},
		own: map[string]int{},
	}
	if got := lang(".zz")(s); got == 0 {
		t.Error("lang(huge share) = 0, want present (liveness 1 without churn)")
	}
	if !engineFiles(s, "gameengine") {
		t.Error("engineFiles(huge share) = false, want true")
	}
	// Below a twentieth and under langMinFiles stays absent.
	below := signals{
		files: 100, ext: map[string]int{".zz": 2},
		name: map[string]bool{}, path: map[string]bool{},
		mark: map[string]int{}, hot: map[string]int{}, own: map[string]int{},
	}
	if got := lang(".zz")(below); got != 0 {
		t.Errorf("lang(share below a twentieth) = %v, want 0", got)
	}
}

// TestCountSums pins count and hasDocs past the wrap threshold.
func TestCountSums(t *testing.T) {
	s := signals{ext: map[string]int{".a": math.MaxInt, ".b": math.MaxInt, ".md": math.MaxInt, ".rst": math.MaxInt}, name: map[string]bool{}, path: map[string]bool{}, mark: map[string]int{}, hot: map[string]int{}, own: map[string]int{}}
	if got := s.count(".a", ".b"); got != math.MaxInt {
		t.Errorf("count = %d, want %d", got, math.MaxInt)
	}
	if !hasDocs(s) {
		t.Error("hasDocs false, want true")
	}
}
