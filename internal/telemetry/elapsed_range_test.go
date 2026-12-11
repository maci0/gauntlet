// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"math"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/humanize"
	"github.com/maci0/gauntlet/internal/runner"
)

// TestOutOfRangeElapsedRecordsNoDurationSample: an elapsed at or past
// the time.Duration ceiling humanize.Seconds refuses is no measurement
// on the same terms as zero or non-finite: every reader treats it as
// missing, while recording it would land it in the +Inf bucket and
// poison the histogram sum (two finite MaxFloat64 samples sum to +Inf
// for every later scrape), so the percentiles this series feeds would
// read a corrupt journaled value as an infinitely slow review.
func TestOutOfRangeElapsedRecordsNoDurationSample(t *testing.T) {
	ceiling := float64(math.MaxInt64) / float64(time.Second)
	for _, elapsed := range []float64{ceiling, 1e12, 1e300, math.MaxFloat64} {
		tel := &Telemetry{
			open:      map[reviewKey]*openReview{},
			tokens:    map[point]int64{},
			reviews:   map[point]int64{},
			durations: map[point]*histogram{},
		}
		events := make(chan runner.Event, 1)
		events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK, Elapsed: elapsed}
		close(events)
		tel.Consume(events)
		if len(tel.durations) != 0 {
			t.Errorf("elapsed %v recorded a duration sample, want none", elapsed)
		}
		if _, ok := humanize.Seconds(elapsed); ok {
			t.Errorf("humanize.Seconds(%v) accepted a value the histogram must refuse", elapsed)
		}
	}
	tel := &Telemetry{
		open:      map[reviewKey]*openReview{},
		tokens:    map[point]int64{},
		reviews:   map[point]int64{},
		durations: map[point]*histogram{},
	}
	events := make(chan runner.Event, 2)
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK, Elapsed: math.MaxFloat64}
	events <- runner.Event{Kind: runner.EvReviewEnd, Time: time.Now(), Review: "r", Agent: "a", Status: runner.StatusOK, Elapsed: math.MaxFloat64}
	close(events)
	tel.Consume(events)
	if len(tel.durations) != 0 {
		t.Errorf("huge elapsed pair recorded %d duration series, want none", len(tel.durations))
	}
}
