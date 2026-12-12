// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package runner

import (
	"testing"
	"time"
)

// A negative elapsed accumulator is no duration — the same reading
// report's addSaturatingDuration gives a negative accumulator, and
// runner's addSaturating/addBounded now give a negative count — so
// folding a positive duration into it takes the addend rather than
// subtracting a phantom. Before the fix addElapsed(-10s, 3s) stayed
// negative and read downstream (TokensPerSec, the report average) as
// no rate for work that did happen.
func TestAddElapsedNegativeAccumulatorReadsAsZero(t *testing.T) {
	if got := addElapsed(-time.Second, 3*time.Second); got != 3*time.Second {
		t.Fatalf("addElapsed(-1s,3s) = %v, want 3s", got)
	}
	if got := addElapsed(-10*time.Second, 3*time.Second); got != 3*time.Second {
		t.Fatalf("addElapsed(-10s,3s) = %v, want 3s", got)
	}
	if got := addElapsed(-10*time.Second, -3*time.Second); got != -10*time.Second {
		t.Fatalf("addElapsed(-10s,-3s) = %v, want unchanged -10s (non-positive addend ignored)", got)
	}
}
