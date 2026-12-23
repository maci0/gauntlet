// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package humanize

import (
	"errors"
	"math"
	"testing"
	"time"
)

// The persisted elapsed_s field is JSON seconds, and three readers decode it
// for three surfaces. What they must not do is turn a value the field cannot
// hold into a duration: a negative renders as a run that never ended, and one
// past the nanosecond range wraps to a negative int64 and does the same.
func TestSeconds(t *testing.T) {
	cases := []struct {
		secs float64
		want time.Duration
		ok   bool
	}{
		{0, 0, false},
		{-1, 0, false},
		// Below one nanosecond the multiply truncates to a zero duration,
		// which a caller reads as a measured zero: journal.Summary.Duration
		// would return (0, true) instead of falling back, and the
		// reporter/dashboard would clear a row's elapsed as if measured.
		// The writer measures in Duration, so its smallest nonzero is 1ns.
		{1e-12, 0, false},
		{4.9e-10, 0, false},
		{1e-9, time.Nanosecond, true},
		{0.5, 500 * time.Millisecond, true},
		{1, time.Second, true},
		// Round-trip at nanosecond scale: a Duration of 1001ms reaches the
		// journal as 1.001 float seconds, whose product with 1e9 is
		// 1000999999.9999999. Truncating read that back a nanosecond short
		// of what the writer measured; decoding rounds to nearest.
		{1.001, 1001 * time.Millisecond, true},
		{1.5e-9, 2 * time.Nanosecond, true},
		{1800.25, 30*time.Minute + 250*time.Millisecond, true},
		{math.NaN(), 0, false},
		{math.Inf(1), 0, false},
		{math.Inf(-1), 0, false},
		{float64(math.MaxInt64), 0, false},
		// The last representable second whose nanoseconds still fit, and the
		// quotient above it: float64(math.MaxInt64) rounds up to 2^63, so a >
		// against the quotient admitted values that multiply to 2^63 and
		// convert to MinInt64, the negative duration this refuses.
		{math.Nextafter(float64(math.MaxInt64)/float64(time.Second), 0),
			time.Duration(int64(9223372036854774784)), true},
		{float64(math.MaxInt64) / float64(time.Second), 0, false},
	}
	for _, c := range cases {
		got, ok := Seconds(c.secs)
		if ok != c.ok || got != c.want {
			t.Errorf("Seconds(%v) = (%v, %v), want (%v, %v)", c.secs, got, ok, c.want, c.ok)
		}
	}
}

// Every duration the writer can measure reads back as itself: a
// Duration stored as float64 seconds (Event.Elapsed, Summary.Elapsed)
// comes through Seconds unchanged. The writer's smallest nonzero report
// is 1ns, and the largest value whose seconds still decode is the last
// representable one below the quotient TestSeconds pins, so the round
// trip is pinned at both ends and across the range a review actually
// lasts; below the writer's floor (under half a nanosecond) stays
// refused. MaxInt64 itself is not in the list: its seconds are the
// refused quotient, which TestSeconds already pins.
func TestSecondsRoundTripsWriterDurations(t *testing.T) {
	for _, want := range []time.Duration{
		time.Nanosecond,
		2 * time.Nanosecond,
		999 * time.Nanosecond,
		time.Microsecond,
		123456789 * time.Nanosecond,
		1001 * time.Millisecond,
		45 * time.Second,
		90*time.Minute + 123456789*time.Nanosecond,
		time.Duration(1) << 62,
		time.Duration(int64(9223372036854774784)),
	} {
		if got, ok := Seconds(want.Seconds()); !ok || got != want {
			t.Errorf("Seconds(%v.Seconds()) = (%v, %v), want (%v, true)", want, got, ok, want)
		}
	}
	// The representable span sweeps the same way: every duration whose
	// float64 seconds still land on the nanosecond it came from (the
	// whole run a review can last, and the magnitudes beside it) reads
	// back as itself. Only past the spacing at the top of the range do
	// float64 seconds stop naming one nanosecond, and the swept points
	// stay where the spacing is still one nanosecond.
	for _, want := range []time.Duration{
		999999999 * time.Nanosecond,
		1000000001 * time.Nanosecond,
		2000000001 * time.Nanosecond,
		45*time.Second + 999999999*time.Nanosecond,
		time.Duration(1) << 53,
	} {
		if got, ok := Seconds(want.Seconds()); !ok || got != want {
			t.Errorf("Seconds(%v.Seconds()) = (%v, %v), want (%v, true)", want, got, ok, want)
		}
	}
	// Below half a nanosecond the rounded value is the refused zero band,
	// not a measured nanosecond nobody reported.
	for _, secs := range []float64{0.4e-9, 5e-324, math.Copysign(0, -1)} {
		if got, ok := Seconds(secs); ok || got != 0 {
			t.Errorf("Seconds(%v) = (%v, %v), want (0, false)", secs, got, ok)
		}
	}
}

func TestDuration(t *testing.T) {
	cases := map[time.Duration]string{
		0:                   "0s",
		45 * time.Second:    "45s",
		60 * time.Second:    "1m00s",
		90 * time.Second:    "1m30s",
		3600 * time.Second:  "1h00m",
		7500 * time.Second:  "2h05m",
		-5 * time.Second:    "0s",
		3599 * time.Second:  "59m59s",
		36000 * time.Second: "10h00m",
		90061 * time.Second: "25h01m",
	}
	for in, want := range cases {
		if got := Duration(in); got != want {
			t.Errorf("Duration(%v) = %q, want %q", in, got, want)
		}
	}
}

// A log or replay prefix must name the zone, not only the wall clock:
// a fall-back repeats one local hour, so the two instants below would
// both render 02:30:00 without it, an hour apart in real time. Width
// stays 13 to match the `gauntlet show` layout.
func TestClockSeparatesRepeatedWallClock(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		t.Skipf("no zone database: %v", err)
	}
	// Clock renders in the host zone, so the host is the zone under test
	// here. time.Local is a package var the runtime reads through, not one a
	// TZ change refreshes, which is why this assigns it rather than setting
	// TZ. It is restored before the next test reads it.
	prev := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = prev })
	// 2026-10-25 02:30 CEST and 2026-10-25 02:30 CET: the hour the clock is
	// put back over, the same wall clock twice.
	summer := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC).In(loc)
	winter := time.Date(2026, 10, 25, 1, 30, 0, 0, time.UTC).In(loc)
	first, second := Clock(summer), Clock(winter)
	if first == second {
		t.Fatalf("Clock rendered both readings of a repeated hour as %q", first)
	}
	if want := "02:30:00+0200"; first != want {
		t.Errorf("Clock(early) = %q, want %q", first, want)
	}
	if want := "02:30:00+0100"; second != want {
		t.Errorf("Clock(late) = %q, want %q", second, want)
	}
	if n := len(Clock(summer)); n != 13 {
		t.Errorf("Clock width = %d, want 13 to fit the show column", n)
	}
}

// A FixedZone can carry any int offset. Negating MinInt overflows back
// onto itself, so the magnitude is taken unsigned: a MinInt offset must
// fall back to Format (more than 99 hours) instead of emitting non-digit
// bytes from negative divisions. tzdata never produces such an offset;
// this pins the arithmetic, not a real zone.
func TestClockHugeNegativeOffsetFallsBack(t *testing.T) {
	prev := time.Local
	time.Local = time.FixedZone("min", math.MinInt)
	t.Cleanup(func() { time.Local = prev })
	stamp := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	got := Clock(stamp)
	want := stamp.Local().Format("15:04:05-0700")
	if got != want {
		t.Errorf("Clock(MinInt offset) = %q, want Format fallback %q", got, want)
	}
	// A large negative ordinary offset still takes the 13-byte path.
	time.Local = time.FixedZone("neg", -(5*3600 + 30*60))
	if got := Clock(stamp); got != "09:34:05-0530" {
		t.Errorf("Clock(-0530 offset) = %q, want %q", got, "09:34:05-0530")
	}
}

// Plural is how a listing counts a thing, and the callers pass an irregular
// plural rather than appending "s". One is the singular spelling with the
// digit ungrouped; everything else, including zero and a negative, is the
// grouped count Count already prints plus the plural spelling.
func TestPlural(t *testing.T) {
	cases := []struct {
		n         int
		one, many string
		want      string
	}{
		{1, "journal", "journals", "1 journal"},
		{0, "journal", "journals", "0 journals"},
		{2, "entry was", "entries were", "2 entries were"},
		{1200, "run", "runs", "1,200 runs"},
		{-1, "file", "files", "-1 files"},
	}
	for _, c := range cases {
		if got := Plural(c.n, c.one, c.many); got != c.want {
			t.Errorf("Plural(%d, %q, %q) = %q, want %q", c.n, c.one, c.many, got, c.want)
		}
	}
}

func TestCount(t *testing.T) {
	cases := map[int]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", -4321: "-4,321",
		-9223372036854775808: "-9,223,372,036,854,775,808", 9223372036854775807: "9,223,372,036,854,775,807"}
	for in, want := range cases {
		if got := Count(in); got != want {
			t.Errorf("Count(%d) = %q, want %q", in, got, want)
		}
	}
}

// Every display of the reasoning share goes through Share, so the
// percentage has one definition: truncated, clamped, and safe when
// whole is not positive.
func TestShare(t *testing.T) {
	cases := []struct {
		part, whole, want int
	}{
		{0, 100, 0},
		{1, 3, 33},
		{50, 200, 25},
		{100, 100, 100},
		{150, 100, 100}, // a split that does not add up reads as full
		{-5, 100, 0},
		{5, 0, 0}, // no total is no measurement
		{5, -1, 0},
		// part*100 leaves one word long before the inputs stop being
		// plausible, and a wrap is what turned a full share into 0%.
		{1 << 58, 1, 100},
		{1 << 62, 1, 100},
		{1 << 62, math.MaxInt, 50},
		{100000000000000000, 9000000000000000000, 1},
	}
	for _, c := range cases {
		if got := Share(c.part, c.whole); got != c.want {
			t.Errorf("Share(%d, %d) = %d, want %d", c.part, c.whole, got, c.want)
		}
	}
}

// A one-line list names a few and counts the rest, so a message about 40
// changed files still fits on a terminal line.
func TestList(t *testing.T) {
	cases := []struct {
		items []string
		max   int
		want  string
	}{
		{nil, 3, ""},
		{[]string{"a"}, 3, "a"},
		{[]string{"a", "b", "c"}, 3, "a, b, c"},
		{[]string{"a", "b", "c", "d"}, 3, "a, b, c and 1 more"},
		{[]string{"a", "b"}, 0, "a and 1 more"},
	}
	for _, c := range cases {
		if got := ListOf(c.items, c.max, len(c.items)); got != c.want {
			t.Errorf("ListOf(%v, %d) = %q, want %q", c.items, c.max, got, c.want)
		}
	}
}

// ListOf counts the rest from the total the caller states, not from the items
// it kept: a caller that filtered paths out of a conflict prompt holds fewer
// names than there were changes, and "and 6 more" has to be 6.
func TestListOfCountsTheRestFromTheStatedTotal(t *testing.T) {
	cases := []struct {
		items        []string
		limit, total int
		want         string
	}{
		{[]string{"a"}, 3, 7, "a and 6 more"},
		{[]string{"a", "b", "c"}, 2, 9, "a, b and 7 more"},
		{[]string{"a"}, 0, 1, "a"},
		{[]string{"a", "b"}, 5, 1, "a, b"},
		{nil, 3, 7, ""},
		// A total at MinInt wrapped total-len(shown) positive and printed
		// an invented "and 9223372036854775807 more".
		{[]string{"a"}, 3, math.MinInt, "a"},
	}
	for _, c := range cases {
		if got := ListOf(c.items, c.limit, c.total); got != c.want {
			t.Errorf("ListOf(%v, %d, %d) = %q, want %q", c.items, c.limit, c.total, got, c.want)
		}
	}
}

// The telemetry duration histogram records an elapsed exactly when Seconds
// accepts it (internal/telemetry TestMeasurableElapsedMatchesHumanizeSeconds
// holds the histogram side to it), so a scrape and a rendered run agree on what
// was measured.
func TestSecondsAcceptsWhatTheHistogramRecords(t *testing.T) {
	ceiling := float64(math.MaxInt64) / float64(time.Second)
	for _, tc := range []struct {
		secs float64
		ok   bool
	}{
		{ceiling, false}, {1e12, false}, {1e300, false}, {math.MaxFloat64, false},
		{1e-12, false}, {1e-9, true}, {7, true},
	} {
		if _, ok := Seconds(tc.secs); ok != tc.ok {
			t.Errorf("Seconds(%v) ok = %v, want %v", tc.secs, ok, tc.ok)
		}
	}
}

// What the tool prints, a flag must take back.
func TestParseDurationReadsWhatDurationPrints(t *testing.T) {
	for _, d := range []time.Duration{0, 45 * time.Second, 187 * time.Second, 30 * time.Minute, 125 * time.Minute, 49 * time.Hour} {
		if got, err := ParseDuration(Duration(d)); err != nil || got != d {
			t.Errorf("ParseDuration(%q) = %v, %v, want %v", Duration(d), got, err, d)
		}
	}
	for in, want := range map[string]error{
		"1h30": ErrDurationSyntax, "30m1h": ErrDurationSyntax, "h": ErrDurationSyntax,
		"106752d": ErrDurationRange, "106751d24h": ErrDurationRange,
	} {
		if _, err := ParseDuration(in); !errors.Is(err, want) {
			t.Errorf("ParseDuration(%q) error = %v, want %v", in, err, want)
		}
	}
}

// A word with nothing for a shell to act on reads as typed, in any script; the
// rest is one quoted argument.
func TestShellWord(t *testing.T) {
	for in, want := range map[string]string{
		"--prompt-dir":     "--prompt-dir",
		"codex:gpt-5@high": "codex:gpt-5@high",
		"/src/界/é":         "/src/界/é",
		"":                 "''",
		"my dir":           "'my dir'",
		"it's":             `'it'\''s'`,
		"~/x":              "'~/x'",
		"a;b":              "'a;b'",
		"$(id)":            "'$(id)'",
		"a\nb":             "'a\nb'",
	} {
		if got := ShellWord(in); got != want {
			t.Errorf("ShellWord(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestShortestTail(t *testing.T) {
	dirs := []string{"/work/left/api", "/work/right/api", "/work/web", "/api"}
	for dir, want := range map[string]string{
		"/work/left/api": "left/api", "/work/right/api": "right/api", "/work/web": "web", "/api": "/api",
	} {
		if got := ShortestTail(dir, dirs); got != want {
			t.Errorf("ShortestTail(%q) = %q, want %q", dir, got, want)
		}
	}
}
