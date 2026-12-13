// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/runner"
)

type failWriter struct{ err error }

func (w failWriter) Write(p []byte) (int, error) { return 0, w.err }

// A summary write failure must reach the caller: the composition root fails
// the run on it, where a discarded error exited 0 with the failed-review
// list silently dropped.
func TestSummaryReturnsWriteError(t *testing.T) {
	boom := errors.New("broken pipe")
	err := Summary(failWriter{boom}, Palette{}, []Dir{{Loops: 1, Stats: &runner.Stats{}}}, time.Second)
	if !errors.Is(err, boom) {
		t.Fatalf("Summary error = %v, want %v", err, boom)
	}
	if err := Summary(&strings.Builder{}, Palette{}, []Dir{{Loops: 1, Stats: &runner.Stats{}}}, time.Second); err != nil {
		t.Fatalf("Summary to a writable sink: %v, want nil", err)
	}
}
