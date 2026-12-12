// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"math"
	"path/filepath"
	"testing"
)

// A non-positive limit must refuse, not read empty as success: at
// MaxInt64, size+1 wraps negative, and io.LimitReader(negative) is an
// immediate EOF that sameFile/sameContent would otherwise compare as
// equal empty reads.
func TestReadBoundedRefusesNonPositiveLimit(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real-review.md")
	write(t, real, "x")
	for _, limit := range []int64{0, -1, math.MinInt64} {
		if _, ok := readBounded(real, limit); ok {
			t.Errorf("readBounded(limit=%d) ok, want refusal", limit)
		}
	}
}
