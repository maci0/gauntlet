// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package report

import (
	"io"
	"testing"
	"time"

	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runner"
)

func benchHandle(b *testing.B, alternate bool) {
	r := &Reporter{Out: io.Discard, MultiDir: true}
	evA := runner.Event{Kind: runner.EvOutput, Dir: "/repo/a", Review: "sec-review", Text: "an ordinary agent output line", LineKind: normalize.Plain}
	evB := runner.Event{Kind: runner.EvOutput, Dir: "/repo/b", Review: "doc-review", Text: "another ordinary agent output line", LineKind: normalize.Plain}
	r.handle(evA)
	r.handle(evB)
	b.ResetTimer()
	for range b.N {
		r.handle(evA)
		if alternate {
			r.handle(evB)
		}
	}
}

func BenchmarkHandleOutputSingle(b *testing.B) { benchHandle(b, false) }

func BenchmarkHandleOutputAlternate(b *testing.B) { benchHandle(b, true) }

var benchSink string

func BenchmarkPaintPlainNoColor(b *testing.B) {
	r := &Reporter{}
	for range b.N {
		benchSink = r.paint(normalize.Plain, "an ordinary agent output line")
	}
}

func BenchmarkTimestamped(b *testing.B) {
	r := &Reporter{}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	b.ResetTimer()
	for range b.N {
		benchSink = r.timestamped(at, "a log line that needs stamping")
	}
}
