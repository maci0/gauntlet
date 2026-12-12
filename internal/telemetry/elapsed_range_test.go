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

// TestMeasurableElapsedMatchesHumanizeSeconds: measurableElapsed spells
// humanize.Seconds' refusal in this package because the import graph
// forbids reaching humanize from the non-test files. The agreement is the
// verdict: a sample humanize refuses must record none here, and one it
// accepts must record one, else the duration histogram admits a value
// every other reader drops (or drops a timed review) and its percentiles
// judge a different sample than the dashboard and journal do. The
// boundary values are derived from the reader here, not re-spelled:
// floor is just under and at one nanosecond, ceiling is the quotient
// humanize refuses at or past and the largest float below it.
func TestMeasurableElapsedMatchesHumanizeSeconds(t *testing.T) {
	ceiling := float64(math.MaxInt64) / float64(time.Second)
	belowCeiling := math.Nextafter(ceiling, 0)
	for _, s := range []float64{
		math.NaN(), math.Inf(1), math.Inf(-1), 0, -1,
		0.5e-9, 0.9e-9, 1e-9, 1.5e-9, 7, 1e12,
		belowCeiling, ceiling, math.Nextafter(ceiling, math.Inf(1)), math.MaxFloat64,
	} {
		_, accepted := humanize.Seconds(s)
		if got := measurableElapsed(s); got != accepted {
			t.Errorf("measurableElapsed(%v) = %v, humanize.Seconds accepts %v", s, got, accepted)
		}
	}
}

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
