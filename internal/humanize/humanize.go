// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package humanize formats durations and counts for display. One
// implementation so prompt text, logs, and the dashboard agree on
// what "1h05m" means.
package humanize

import (
	"errors"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"time"
)

// Seconds decodes the elapsed seconds a journal and an event stream persist as
// a JSON number, and reports whether there is one. It is the only reader of
// that field: the seconds are elapsed, not wall time, and the field is JSON
// seconds rather than a time.Duration's nanoseconds, so the multiply is the
// conversion and every reader has to make it.
//
// Values at or below zero, NaN, infinity, and magnitudes at or past the
// nanosecond range are refused, not clamped: json.Unmarshal returns
// whatever the bytes held, and a corrupt or hostile journal is a file
// this tool reads. A negative duration renders as a run that never
// ended, and a past-the-range value wraps to a negative int64 likewise.
//
// A positive value below one nanosecond is refused for the same reason:
// it multiplies to a fraction of a nanosecond, which truncates to a zero
// duration that a caller reads back as a measured zero rather than as
// missing (see the callers: a zero elapsed falls back to wall-clock
// timestamps in journal.Summary.Duration, and clears a cleared row
// without a measurement in the reporter and dashboard). The writer side
// measures with time.Duration already, so its smallest nonzero report
// is one nanosecond, never this band; only a corrupt or hostile journal
// reaches it.
func Seconds(secs float64) (time.Duration, bool) {
	if secs <= 0 || math.IsNaN(secs) || math.IsInf(secs, 0) {
		return 0, false
	}
	// The bound is the quotient itself and the comparison is >=, because
	// float64(math.MaxInt64) rounds up to 2^63: a value equal to the quotient
	// multiplies to exactly 2^63, which is one past the largest int64 and
	// converts to MinInt64. A > would let that one band through and hand back
	// the negative duration this refuses, about 292 years of elapsed seconds.
	if secs >= float64(math.MaxInt64)/float64(time.Second) {
		return 0, false
	}
	// Round, do not truncate: secs is a float64 that a nanosecond-exact
	// Duration produced via Seconds() (see Event.Elapsed), and the float
	// multiply can land just below the integer the writer measured —
	// 1.001s * 1e9 is 1000999999.9999999, which truncates to 999999999ns,
	// a nanosecond short of the 1001ms the writer held. Adding 0.5 before
	// the conversion restores it; at the top of the range the bound above
	// already refused secs whose product reaches 2^63, and the largest
	// admitted value's product is at most 2^63-1024 (float spacing there),
	// so the +0.5 cannot push it over. The float64 conversion rounds the
	// product first: without it arm64 fuses the multiply-add and lands a
	// nanosecond off at 2^53.
	ns := float64(secs*float64(time.Second)) + 0.5
	if ns < 1.5 {
		return 0, false
	}
	return time.Duration(ns), true
}

// Duration renders a wall-clock span compactly: 45s, 3m07s, 2h05m.
func Duration(d time.Duration) string {
	var buf [24]byte
	return string(AppendDuration(buf[:0], d))
}

// AppendDuration appends Duration(d) to dst without allocating when dst has capacity.
func AppendDuration(dst []byte, d time.Duration) []byte {
	if d < 0 {
		d = 0
	}
	secs := int64(d / time.Second)
	switch {
	case secs >= 3600:
		dst = strconv.AppendInt(dst, secs/3600, 10)
		dst = append(dst, 'h')
		m := (secs % 3600) / 60
		return append(dst, byte('0'+m/10), byte('0'+m%10), 'm')
	case secs >= 60:
		dst = strconv.AppendInt(dst, secs/60, 10)
		dst = append(dst, 'm')
		s := secs % 60
		return append(dst, byte('0'+s/10), byte('0'+s%10), 's')
	default:
		dst = strconv.AppendInt(dst, secs, 10)
		return append(dst, 's')
	}
}

// The two ways ParseDuration refuses a value.
var (
	ErrDurationSyntax = errors.New("want a duration such as 90s, 30m, 1h30m, or 2d")
	ErrDurationRange  = errors.New("duration is too large")
)

// ParseDuration reads whole days, hours, minutes, and seconds, largest unit
// first (2d, 1h30m, 90s), so every value Duration prints parses back. A bare
// number is seconds.
func ParseDuration(s string) (time.Duration, error) {
	rest := strings.ToLower(strings.TrimSpace(s))
	if rest == "" {
		return 0, ErrDurationSyntax
	}
	if !strings.ContainsAny(rest, "dhms") {
		rest += "s"
	}
	var total time.Duration
	for _, u := range []struct {
		letter string
		unit   time.Duration
	}{{"d", 24 * time.Hour}, {"h", time.Hour}, {"m", time.Minute}, {"s", time.Second}} {
		digits, tail, ok := strings.Cut(rest, u.letter)
		if !ok {
			continue
		}
		n, err := strconv.ParseInt(digits, 10, 64)
		if errors.Is(err, strconv.ErrRange) || (err == nil && n > int64((math.MaxInt64-total)/u.unit)) {
			return 0, ErrDurationRange
		}
		if err != nil || n < 0 {
			return 0, ErrDurationSyntax
		}
		total += time.Duration(n) * u.unit
		rest = tail
	}
	if rest != "" {
		return 0, ErrDurationSyntax
	}
	return total, nil
}

// Clock renders an instant as local wall clock with its zone offset: the
// prefix a log line and a journal replay carry.
//
// The offset is not decoration. Without it, a run logging 02:30:00+02:00
// and an hour later 02:30:00+01:00 in Europe/Warsaw prints the identical
// stamp for two events an hour apart: a fall-back repeats the wall-clock
// hour. The offset tells those readings apart and names the zone.
//
// 13 characters. `gauntlet show` prints it before a kind column padded
// to 13; keep the width so lines align.
func Clock(t time.Time) string {
	var buf [16]byte
	return string(AppendClock(buf[:0], t))
}

// AppendClock appends Clock(t) to dst without allocating when dst has capacity.
func AppendClock(dst []byte, t time.Time) []byte {
	lt := t.Local()
	h, m, s := lt.Clock()
	_, offset := lt.Zone()
	sign := byte('+')
	if offset < 0 {
		sign = '-'
	}
	// Magnitude in unsigned arithmetic: negating MinInt as a signed int
	// overflows back onto itself, and the divisions below would then emit
	// non-digit bytes. A zone offset is seconds east of UTC, bounded by
	// tzdata in practice, but a FixedZone can carry any int.
	mag := uint(offset)
	if offset < 0 {
		mag = uint(-(offset + 1)) + 1
	}
	oh, om := mag/3600, (mag%3600)/60
	if oh > 99 {
		return lt.AppendFormat(dst, "15:04:05-0700")
	}
	return append(dst,
		byte('0'+h/10), byte('0'+h%10), ':',
		byte('0'+m/10), byte('0'+m%10), ':',
		byte('0'+s/10), byte('0'+s%10),
		sign,
		byte('0'+oh/10), byte('0'+oh%10),
		byte('0'+om/10), byte('0'+om%10),
	)
}

// formatCount writes n with thousands separators into the tail of buf and
// returns the populated slice.
func formatCount(buf *[26]byte, n int) []byte {
	if n == 0 {
		buf[25] = '0'
		return buf[25:]
	}
	pos := len(buf)
	neg := n < 0
	// Unsigned magnitude: -MinInt negates back onto itself as a signed int.
	u := uint64(n)
	if neg {
		u = uint64(-(n + 1)) + 1
	}
	if u < 1000 {
		if u < 10 {
			pos--
			buf[pos] = byte('0' + u)
		} else if u < 100 {
			pos -= 2
			buf[pos] = byte('0' + u/10)
			buf[pos+1] = byte('0' + u%10)
		} else {
			pos -= 3
			buf[pos] = byte('0' + u/100)
			buf[pos+1] = byte('0' + (u/10)%10)
			buf[pos+2] = byte('0' + u%10)
		}
		if neg {
			pos--
			buf[pos] = '-'
		}
		return buf[pos:]
	}
	for i := 0; u > 0; i++ {
		if i > 0 && i%3 == 0 {
			pos--
			buf[pos] = ','
		}
		d := byte('0' + u%10)
		u /= 10
		pos--
		buf[pos] = d
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return buf[pos:]
}

// Count renders an integer with thousands separators.
func Count(n int) string {
	if n == 0 {
		return "0"
	}
	// The loop runs every dashboard frame on magnitudes that fit one word,
	// so digits are bytes: '-' and '0'..'9' are the only bytes Itoa emits.
	var buf [26]byte // sign + 19 digits of a 64-bit int + 6 separators
	return string(formatCount(&buf, n))
}

// AppendCount appends Count(n) to dst without allocating when dst has capacity.
func AppendCount(dst []byte, n int) []byte {
	var buf [26]byte
	return append(dst, formatCount(&buf, n)...)
}

// Plural renders n with the noun spelling for that count (one for 1,
// many otherwise), so irregular nouns need no appended "s". The count
// is grouped, so a long figure reads as one number.
func Plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	var numBuf [26]byte
	num := formatCount(&numBuf, n)
	var b strings.Builder
	b.Grow(len(num) + 1 + len(many))
	b.Write(num)
	b.WriteByte(' ')
	b.WriteString(many)
	return b.String()
}

// Share is part as a whole-number percentage of whole, truncated, and held
// inside 0-100. whole <= 0 is no measurement and reports 0 rather than
// dividing by it, and a part above the whole (an agent whose disclosed split
// does not add up to the total it also reported) reads as 100 rather than
// past it.
//
// The multiply is done in two words because part*100 overflows any single
// word long before the inputs are absurd: a part of 2^58 and a whole of 1
// wraps to 0, which is how a run that disclosed more thinking than it
// reported in total printed as 0% rather than as full.
func Share(part, whole int) int {
	if whole <= 0 {
		return 0
	}
	if part <= 0 {
		return 0
	}
	if part >= whole {
		return 100
	}
	hi, lo := bits.Mul64(uint64(part), 100)
	// part < whole, so the product is under 100*whole and hi stays below
	// whole, which is what bits.Div64 requires of its divisor.
	q, _ := bits.Div64(hi, lo, uint64(whole))
	return int(q)
}

// ListOf names up to limit items and counts the rest against total, so
// a message fits on one line: "a.go, b.go, c.go and 4 more". A caller
// holding only the names it prints passes that shorter slice with the
// full total.
func ListOf(items []string, limit, total int) string {
	switch {
	case len(items) == 0:
		return ""
	case limit < 1:
		limit = 1
	}
	shown := items
	if len(items) > limit {
		shown = items[:limit]
	}
	// total is a caller's count, not always len(items): guard the
	// subtraction so a total below len(shown) (or MinInt) cannot wrap to a
	// huge positive "and N more". len(shown) is a slice length, never
	// negative, so total > len(shown) is the wrap-free form of rest > 0.
	// When a suffix follows, one builder holds the join and the suffix
	// together, sized exactly so it is built in a single allocation.
	if total > len(shown) {
		rest := total - len(shown)
		var numBuf [20]byte
		num := strconv.AppendInt(numBuf[:0], int64(rest), 10)
		joined := len(" and ") + len(num) + len(" more")
		if len(shown) > 1 {
			joined += 2 * (len(shown) - 1)
		}
		for _, s := range shown {
			joined += len(s)
		}
		var b strings.Builder
		b.Grow(joined)
		for i, s := range shown {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(s)
		}
		b.WriteString(" and ")
		b.Write(num)
		b.WriteString(" more")
		return b.String()
	}
	return strings.Join(shown, ", ")
}
