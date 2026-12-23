// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Every stochastic choice the runner makes goes through these keyed draws
// rather than one shared random stream. A stream's output depends on the order
// it is consumed from, and parallel lanes consume concurrently, so a recorded
// seed would not reproduce which agent ran what, how long a retry waited, or
// what order a later loop ran in. Keyed by loop number, review name, and
// attempt instead, every choice is a pure function of the effective seed and
// inputs that are part of the journal, which is what makes a seeded --jobs > 1
// run replay like a sequential one and lets a hot-reload successor pick up the
// interrupted run's schedule as if the swap had never happened.

package runner

import (
	"strconv"
	"time"
)

// mix64 is the splitmix64 finalizer. FNV alone leaves structured inputs
// correlated in low bits; this spreads them across the word so drawIndex's
// modulo is honest.
func mix64(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

// drawIndex returns a value in [0, n) under seed, uniform because words at or
// above the largest multiple of n are rejected rather than wrapped. Rejection
// is vanishingly rare and each try mixes a fresh word, so the loop
// terminates.
func drawIndex(seed uint64, key string, n int) int {
	return int(drawIndex64(seed, key, int64(n)))
}

// shuffleSeeded applies a keyed Fisher-Yates shuffle in place using keyPrefix + index.
func shuffleSeeded[T any](items []T, seed uint64, keyPrefix string) {
	keyBuf := make([]byte, 0, len(keyPrefix)+20)
	for i := len(items) - 1; i > 0; i-- {
		key := string(strconv.AppendInt(append(keyBuf[:0], keyPrefix...), int64(i), 10))
		j := drawIndex(seed, key, i+1)
		items[i], items[j] = items[j], items[i]
	}
}

// drawIndex64 is drawIndex over int64, so callers with durations or 64-bit
// bounds never truncate on 32-bit platforms.
func drawIndex64(seed uint64, key string, n int64) int64 {
	if n <= 1 {
		return 0
	}
	ceil := (^uint64(0) / uint64(n)) * uint64(n)
	// FNV-1a over the key, a NUL, and the try counter's digits, folded by hand
	// so a draw allocates nothing. The NUL keeps a trailing digit of the key
	// from merging with the counter (key "a1" try 2, key "a" try 12); xor with
	// it is a no-op, which leaves only its multiply.
	const (
		offset = uint64(14695981039346656037)
		prime  = uint64(1099511628211)
	)
	base := offset
	for i := 0; i < len(key); i++ {
		base = (base ^ uint64(key[i])) * prime
	}
	base *= prime
	var digits [20]byte
	for try := uint64(0); ; try++ {
		h := base
		for _, b := range strconv.AppendUint(digits[:0], try, 10) {
			h = (h ^ uint64(b)) * prime
		}
		if v := mix64(seed ^ h); v < ceil {
			return int64(v % uint64(n))
		}
	}
}

// SeedOrClock returns the configured seed, or one derived from the clock when
// unset, so production keeps its random shuffle while a seeded run replays it.
// now nil means time.Now. A derived seed is never 0: 0 means "unset" and would
// be re-derived on replay instead of reproducing the original draws.
//
// Exported because cmd/gauntlet resolves the seed once and hands it to both
// the suggest step and the review schedule (the runner resolves its own
// again when cfg.Seed is 0): two clock reads would hand them two seeds, so
// the one the journal records would replay only part of the run.
func SeedOrClock(seed uint64, now func() time.Time) uint64 {
	if seed != 0 {
		return seed
	}
	if now == nil {
		now = time.Now
	}
	t := now()
	if t.IsZero() {
		return 1
	}
	// UnixNano is undefined outside 1678-2262: it wraps onto an
	// in-range instant's count, so a clock there (a stepped wall
	// clock, a test double) would replay the wrapped instant's seed.
	// Mix seconds and nanoseconds instead for those, keeping the
	// in-range mapping below untouched. The bound is the exact
	// MaxInt64-nanosecond edge: second 9223372036 is in range only
	// up to 854775807ns past it; -9223372036 is in range throughout,
	// as its span sits inside [MinInt64, MaxInt64].
	if sec := t.Unix(); sec < -9223372036 || sec > 9223372036 ||
		(sec == 9223372036 && t.Nanosecond() > 854775807) {
		u := mix64(uint64(sec) ^ uint64(uint32(t.Nanosecond()))*0x9e3779b97f4a7c15)
		if u == 0 {
			return 1
		}
		return u
	}
	// A pre-epoch clock (a stepped wall clock, a test double) has a
	// negative UnixNano; as uint64 it wraps to near MaxUint64, a seed no
	// post-epoch replay of the same instant reproduces. Fold the sign
	// away so the mapping stays injective across the epoch instead.
	n := t.UnixNano()
	if n < 0 {
		return uint64(-(n + 1)) + 1<<63
	}
	if n == 0 {
		return 1
	}
	return uint64(n)
}
