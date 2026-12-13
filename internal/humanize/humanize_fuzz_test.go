// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package humanize

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// FuzzSeconds drives Seconds, the one decoder of a journal's elapsed_s
// field. json.Unmarshal hands back whatever the bytes held, and a journal
// is read rather than trusted: this value decides whether a run shows a
// measured duration or falls back, across the report, the dashboard, and
// the journal summary. The bug class here has already shipped once (the
// quotient band that wrapped to MinInt64), so the invariants are the
// contract: an accepted value is a positive duration at most
// MaxInt64, strictly below the quotient whose product reaches 2^63, and
// within one nanosecond of the rounded product — never negative, never
// zero. A refused value is exactly (0, false). The fuzzer takes raw
// float64 bits so it can reach NaN payloads, subnormals, and the
// magnitudes beside the ceiling that unit seeds cannot spell.
func FuzzSeconds(f *testing.F) {
	for _, secs := range []float64{
		0, -1, 1, 0.5, 1.001, 1e-9, 1.5e-9, 4.9e-10, 1e-12,
		math.NaN(), math.Inf(1), math.Inf(-1), math.MaxFloat64, -math.MaxFloat64,
		float64(math.MaxInt64) / float64(time.Second),
		math.Nextafter(float64(math.MaxInt64)/float64(time.Second), 0),
		math.Nextafter(float64(math.MaxInt64)/float64(time.Second), math.Inf(1)),
		5e-324, math.SmallestNonzeroFloat64,
	} {
		f.Add(math.Float64bits(secs))
	}
	f.Fuzz(func(t *testing.T, bits uint64) {
		secs := math.Float64frombits(bits)
		got, ok := Seconds(secs)
		if !ok {
			if got != 0 {
				t.Fatalf("Seconds(%v) refused with %v, want 0", secs, got)
			}
			return
		}
		if got <= 0 {
			t.Fatalf("Seconds(%v) = %v, accepted durations are positive", secs, got)
		}
		if secs >= float64(math.MaxInt64)/float64(time.Second) {
			t.Fatalf("Seconds(%v) accepted a value at or past the quotient bound", secs)
		}
		// Within one nanosecond of the rounded product: the decoder is
		// documented to round the float product to nearest, so any
		// larger drift is a truncation or overflow in disguise.
		want := time.Duration(float64(secs*float64(time.Second)) + 0.5)
		if d := got - want; d < -1 || d > 1 {
			t.Fatalf("Seconds(%v) = %v, want within 1ns of %v", secs, got, want)
		}
		// A duration the writer could have measured — one that survives
		// as float64 seconds — reads back as itself. That is the pair
		// assertion across the persistence boundary: Seconds is the
		// read half of a write that Event.Elapsed made.
		if again, ok2 := Seconds(got.Seconds()); !ok2 || again != got {
			t.Fatalf("Seconds(%v) = %v does not round-trip: (%v, %v)", secs, got, again, ok2)
		}
	})
}

// FuzzCountAndDuration drive the render half of the same boundary: every
// int a journal or a stat can carry — MinInt included — renders as
// digits, separators, and the documented shape, and the rendering reads
// back as the value it came from. Count's reverse-digit loop and
// Duration's stack buffer are the arithmetic a wrap would show in.
func FuzzCountAndDuration(f *testing.F) {
	for _, n := range []int64{0, 1, -1, 999, 1000, -1000, math.MaxInt64, math.MinInt64} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n int64) {
		rendered := Count(int(n))
		back, err := strconv.ParseInt(strings.ReplaceAll(rendered, ",", ""), 10, 64)
		if err != nil || back != n {
			t.Fatalf("Count(%d) = %q, which reads back as (%d, %v)", n, rendered, back, err)
		}
		d := Duration(time.Duration(n))
		if !durationSpellingOK(t, n, d) {
			t.Fatalf("Duration(%v) = %q, not the documented spelling of its clamped seconds", time.Duration(n), d)
		}
	})
}

// durationSpellingOK re-derives Duration's three shapes from the clamped
// seconds, independently of its buffer arithmetic.
func durationSpellingOK(t *testing.T, n int64, got string) bool {
	t.Helper()
	secs := max(n, 0) / int64(time.Second)
	switch {
	case secs >= 3600:
		want := strconv.FormatInt(secs/3600, 10) + "h" +
			twoDigit((secs%3600)/60) + "m"
		return got == want
	case secs >= 60:
		return got == strconv.FormatInt(secs/60, 10)+"m"+twoDigit(secs%60)+"s"
	default:
		return got == strconv.FormatInt(secs, 10)+"s"
	}
}

func twoDigit(v int64) string {
	s := strconv.FormatInt(v, 10)
	if len(s) < 2 {
		return "0" + s
	}
	return s
}
