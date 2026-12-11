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
	"hash/fnv"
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

// drawIndex64 is drawIndex over int64, so callers with durations or 64-bit
// bounds never truncate on 32-bit platforms.
func drawIndex64(seed uint64, key string, n int64) int64 {
	if n <= 1 {
		return 0
	}
	ceil := (^uint64(0) / uint64(n)) * uint64(n)
	// The NUL separator keeps a trailing digit of the key from merging with
	// the try counter's digits (key "a1" try 2 vs key "a" try 12).
	// fnv.Hash64a.Write only mixes the bytes (hash/fnv), so feeding the key,
	// NUL, and the counter's byte digits by hand yields the same sum with no
	// []byte(key) copy and no FormatUint allocation per draw.
	const prime = 1099511628211
	// The key and its NUL are invariant across rejection tries, so their
	// FNV state is folded once and each try starts from h0: a try's h is
	// h0 with the counter's digits mixed in, exactly what Write over key,
	// NUL, then digits produced. The common case rejects nothing, so the
	// digits for try 0 (the single byte '0') are folded inline rather
	// than through the digit buffer the rejection path keeps.
	h0 := fnv.New64a()
	_, _ = h0.Write([]byte(key))
	h0.Write([]byte{0})
	base := h0.Sum64()
	if v := mix64(seed ^ (base^uint64('0'))*prime); v < ceil {
		return int64(v % uint64(n))
	}
	for i := uint64(1); ; i++ {
		h := base
		// The try counter's decimal digits, most significant first, as
		// Write would see them.
		var digits [20]byte
		d := i
		j := len(digits)
		for {
			j--
			digits[j] = byte('0' + d%10)
			if d /= 10; d == 0 {
				break
			}
		}
		for _, b := range digits[j:] {
			h ^= uint64(b)
			h *= prime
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
