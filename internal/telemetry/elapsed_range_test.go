// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package telemetry

import (
	"math"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/humanize"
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
