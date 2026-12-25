// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/bits"
	"regexp"
	"sync"
	"unicode/utf8"
)

// TailBytes is how much of an agent's output is kept for usage parsing. Usage
// lines sit at the end of a run, so a bounded tail keeps memory flat for
// chatty agents without losing what is parsed.
const TailBytes = 64 << 10

// Usage is what an agent reported about its own token consumption, each count
// -1 when it printed nothing recognizable for it. Thinking is the reasoning
// share of Output, exposed only by the machine-readable output modes and the
// session transcripts. A reader shows -1 and 0 of it alike: no reasoning and
// none reported cannot be told apart, and neither has a rate.
type Usage struct {
	Output   int
	Thinking int
	Total    int
}

// Reported returns the count worth displaying: output tokens where the agent
// reports them, else the session total, else 0.
func (u Usage) Reported() int {
	if u.Output >= 0 {
		return u.Output
	}
	if u.Total >= 0 {
		return u.Total
	}
	return 0
}

// Known reports whether the agent said anything about usage at all. Thinking
// does not count: a reasoning share with no output behind it says nothing
// about how much the agent generated.
func (u Usage) Known() bool { return u.Output >= 0 || u.Total >= 0 }

// lazyRegexp compiles expr on first use: compiled at package init, every
// command pays for patterns only a run reads.
func lazyRegexp(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

type usagePat struct {
	re   func() *regexp.Regexp
	gate func([]byte) int // earliest offset where re can match, or -1
}

// Best-effort counters for headless agent output. Each family is tried in
// order and every match is collected; the max wins because cumulative per-turn
// prints only ever grow within one run.
var (
	outputTokenRes = []usagePat{
		{
			re:   lazyRegexp(`"(?:output_tokens|completion_tokens|outputTokens|completionTokens)"\s*:\s*(\d[\d,_]*)`),
			gate: firstIndexAny(outputTokenKeys),
		},
		{
			re:   lazyRegexp(`(?im)^Output tokens?:\s*(\d[\d,_]*)`),
			gate: func(b []byte) int { return findLinePrefix(b, "output token") },
		},
	}
	thinkingTokenRes = []usagePat{
		{
			re:   lazyRegexp(`"(?:thinking_tokens|reasoning_tokens|reasoning_output_tokens|thoughtsTokenCount|thinkingTokens)"\s*:\s*(\d[\d,_]*)`),
			gate: firstIndexAny(thinkingTokenKeys),
		},
	}
	totalTokenRes = []usagePat{
		{
			re:   lazyRegexp(`"(?:total_tokens|totalTokens|totalTokenCount)"\s*:\s*(\d[\d,_]*)`),
			gate: firstIndexAny(totalTokenKeys),
		},
		// codex exec's end-of-run summary ("tokens used: 12,345", session total).
		{
			re:   lazyRegexp(`(?i)\btokens used\b[^\d\n]{0,20}(\d[\d,_]*)`),
			gate: func(b []byte) int { return findWordPhrase(b, "tokens used") },
		},
		{
			re:   lazyRegexp(`(?im)^Total tokens?:\s*(\d[\d,_]*)`),
			gate: func(b []byte) int { return findLinePrefix(b, "total token") },
		},
	}
	outputTokenKeys = [][]byte{
		[]byte(`"output_tokens"`),
		[]byte(`"completion_tokens"`),
		[]byte(`"outputTokens"`),
		[]byte(`"completionTokens"`),
	}
	thinkingTokenKeys = [][]byte{
		[]byte(`"thinking_tokens"`),
		[]byte(`"reasoning_tokens"`),
		[]byte(`"reasoning_output_tokens"`),
		[]byte(`"thoughtsTokenCount"`),
		[]byte(`"thinkingTokens"`),
	}
	totalTokenKeys = [][]byte{
		[]byte(`"total_tokens"`),
		[]byte(`"totalTokens"`),
		[]byte(`"totalTokenCount"`),
	}
)

func firstIndexAny(keys [][]byte) func([]byte) int {
	return func(b []byte) int {
		// Every JSON usage key begins with '"'; skip all key scans when absent,
		// and start each search at the first quote when present.
		q := bytes.IndexByte(b, '"')
		if q < 0 {
			return -1
		}
		sub := b[q:]
		best := -1
		for _, k := range keys {
			if i := bytes.Index(sub, k); i >= 0 && (best < 0 || i < best) {
				best = i
			}
		}
		if best < 0 {
			return -1
		}
		return q + best
	}
}

func isRegWordByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c|0x20 >= 'a' && c|0x20 <= 'z') || c == '_'
}

// matchFoldedAt reports whether b[off:] starts with the lowercase ASCII word
// under Go regexp's (?i) folding (ASCII case, U+212A for k, U+017F for s).
func matchFoldedAt(b []byte, off int, lower string) (end int, ok bool) {
	j := off
	for i := range len(lower) {
		if j >= len(b) {
			return 0, false
		}
		want := lower[i]
		c := b[j]
		if want >= 'a' && want <= 'z' {
			if c|0x20 == want {
				j++
				continue
			}
			if want == 'k' && j+2 < len(b) && c == 0xE2 && b[j+1] == 0x84 && b[j+2] == 0xAA {
				j += 3
				continue
			}
			if want == 's' && j+1 < len(b) && c == 0xC5 && b[j+1] == 0xBF {
				j += 2
				continue
			}
			return 0, false
		}
		if c != want {
			return 0, false
		}
		j++
	}
	return j, true
}

func findLinePrefix(text []byte, lower string) int {
	first := lower[0]
	for i := 0; i < len(text); {
		if text[i]|0x20 == first {
			if _, ok := matchFoldedAt(text, i, lower); ok {
				return i
			}
		}
		nl := bytes.IndexByte(text[i:], '\n')
		if nl < 0 {
			return -1
		}
		i += nl + 1
	}
	return -1
}

func findWordPhrase(text []byte, lower string) int {
	const (
		lo = 0x0101010101010101
		hi = 0x8080808080808080
	)
	first := lower[0]
	fpat := uint64(first) * lo
	i := 0
	for i+8 <= len(text) {
		w := binary.LittleEndian.Uint64(text[i : i+8])
		x := (w | (0x20 * lo)) ^ fpat
		m := (x - lo) &^ x & hi
		for m != 0 {
			pos := i + (bits.TrailingZeros64(m) >> 3)
			if text[pos]|0x20 == first && (pos == 0 || !isRegWordByte(text[pos-1])) {
				if end, ok := matchFoldedAt(text, pos, lower); ok && (end == len(text) || !isRegWordByte(text[end])) {
					return pos
				}
			}
			m &= m - 1
		}
		i += 8
	}
	for ; i < len(text); i++ {
		if text[i]|0x20 == first && (i == 0 || !isRegWordByte(text[i-1])) {
			if end, ok := matchFoldedAt(text, i, lower); ok && (end == len(text) || !isRegWordByte(text[end])) {
				return i
			}
		}
	}
	return -1
}

// ParseUsage extracts token usage from an agent's output tail.
//
// Heuristic by design: headless CLIs print usage in a dozen shapes or not at
// all. A miss leaves the fields at -1; a hit that misreads a label only skews
// a display-only stat, never the loop itself.
//
// The gate skips six regex scans over 64 KiB for the common agent that prints
// no usage at all, and slices from the line of the first "oken" candidate
// because every pattern contains it on a single line.
func ParseUsage(tail []byte) Usage {
	first := firstUsageOffset(tail)
	if first < 0 {
		return Usage{Output: -1, Thinking: -1, Total: -1}
	}
	lineStart := bytes.LastIndexByte(tail[:first], '\n') + 1
	sub := tail[lineStart:]
	return Usage{
		Output:   maxMatch(outputTokenRes, sub),
		Thinking: maxMatch(thinkingTokenRes, sub),
		Total:    maxMatch(totalTokenRes, sub),
	}
}

// MayCarryUsage is a fast pre-filter: agents print thousands of lines and only
// a handful mention tokens, so the regexes should not see the rest.
func MayCarryUsage(line string) bool { return firstUsageOffset(line) >= 0 }

// mayCarryUsage reports whether s holds "oken", which every usage pattern
// carries, in any case the patterns' (?i) equates: the ASCII letters by case,
// and the k as U+212A KELVIN SIGN too, which is all the four orbits hold.
func mayCarryUsage[S ~string | ~[]byte](s S) bool { return firstUsageOffset(s) >= 0 }

func matchOkenAt[S ~string | ~[]byte](s S, i int) bool {
	if i+3 >= len(s) || s[i]|0x20 != 'o' {
		return false
	}
	k := i + 1
	if s[k] == 0xE2 && s[k+1] == 0x84 && s[k+2] == 0xAA {
		k += 2
	} else if s[k]|0x20 != 'k' {
		return false
	}
	return k+2 < len(s) && s[k+1]|0x20 == 'e' && s[k+2]|0x20 == 'n'
}

func matchOkenAtK[S ~string | ~[]byte](s S, base int, m uint64) int {
	for m != 0 {
		pos := base + (bits.TrailingZeros64(m) >> 3)
		if s[pos-1]|0x20 == 'o' && matchOkenAt(s, pos-1) {
			return pos - 1
		}
		m &= m - 1
	}
	return -1
}

// firstUsageOffset returns the byte index of the first case-folded "oken"
// (including U+212A for k) in s, or -1 if absent.
func firstUsageOffset[S ~string | ~[]byte](s S) int {
	const (
		lo  = 0x0101010101010101
		hi  = 0x8080808080808080
		kP  = uint64('k') * lo
		e2P = uint64(0xE2) * lo
	)
	if len(s) < 16 {
		for i := 0; i+3 < len(s); i++ {
			if s[i]|0x20 == 'o' {
				if s[i+1]|0x20 == 'k' && s[i+2]|0x20 == 'e' && s[i+3]|0x20 == 'n' {
					return i
				}
				if s[i+1] == 0xE2 && matchOkenAt(s, i) {
					return i
				}
			}
		}
		return -1
	}
	i := 1
	for i+32 <= len(s) {
		sub := s[i : i+32]
		w0 := binary.LittleEndian.Uint64([]byte(sub[0:8]))
		w1 := binary.LittleEndian.Uint64([]byte(sub[8:16]))
		w2 := binary.LittleEndian.Uint64([]byte(sub[16:24]))
		w3 := binary.LittleEndian.Uint64([]byte(sub[24:32]))

		xk0 := (w0 | (0x20 * lo)) ^ kP
		xe0 := w0 ^ e2P
		m0 := ((xk0 - lo) &^ xk0) | ((xe0 - lo) &^ xe0)

		xk1 := (w1 | (0x20 * lo)) ^ kP
		xe1 := w1 ^ e2P
		m1 := ((xk1 - lo) &^ xk1) | ((xe1 - lo) &^ xe1)

		xk2 := (w2 | (0x20 * lo)) ^ kP
		xe2 := w2 ^ e2P
		m2 := ((xk2 - lo) &^ xk2) | ((xe2 - lo) &^ xe2)

		xk3 := (w3 | (0x20 * lo)) ^ kP
		xe3 := w3 ^ e2P
		m3 := ((xk3 - lo) &^ xk3) | ((xe3 - lo) &^ xe3)

		if (m0|m1|m2|m3)&hi != 0 {
			if m := m0 & hi; m != 0 {
				if pos := matchOkenAtK(s, i, m); pos >= 0 {
					return pos
				}
			}
			if m := m1 & hi; m != 0 {
				if pos := matchOkenAtK(s, i+8, m); pos >= 0 {
					return pos
				}
			}
			if m := m2 & hi; m != 0 {
				if pos := matchOkenAtK(s, i+16, m); pos >= 0 {
					return pos
				}
			}
			if m := m3 & hi; m != 0 {
				if pos := matchOkenAtK(s, i+24, m); pos >= 0 {
					return pos
				}
			}
		}
		i += 32
	}
	for i+8 <= len(s) {
		w := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		xk := (w | (0x20 * lo)) ^ kP
		xe := w ^ e2P
		if m := (((xk - lo) &^ xk) | ((xe - lo) &^ xe)) & hi; m != 0 {
			if pos := matchOkenAtK(s, i, m); pos >= 0 {
				return pos
			}
		}
		i += 8
	}
	for ; i+2 < len(s); i++ {
		if s[i-1]|0x20 == 'o' && matchOkenAt(s, i-1) {
			return i - 1
		}
	}
	return -1
}

// maxPlausible bounds what a counter may claim. Agents print their own
// output, and that output quotes files, tests, and other agents' JSON, so a
// usage-shaped match can be someone else's sentinel: a stray math.MaxInt64
// read as a count overflows the run total into nonsense. No review generates
// a trillion tokens, so anything above this is a misparse, not a measurement.
// It is an int64 because it does not fit an int on a 32-bit target.
const maxPlausible int64 = 1 << 40

func maxMatch(pats []usagePat, text []byte) int {
	best := -1
	for _, pat := range pats {
		base := pat.gate(text)
		if base < 0 {
			continue
		}
		sub := text[base:]
		p := pat.re()
		// Scan match by match instead of FindAllSubmatchIndex over the
		// whole tail: a chatty tail can carry many usage-shaped lines,
		// and materialising every span cost an allocation per match
		// before the max was even computed. Every pattern here consumes
		// at least one byte (it ends in digits), so advancing past the
		// whole match cannot stall.
		for off := 0; off < len(sub); {
			m := p.FindSubmatchIndex(sub[off:])
			if m == nil {
				break
			}
			wholeEnd := off + m[1]
			start, end := off+m[2], off+m[3]
			off = wholeEnd
			// A sign is not part of the digits the pattern starts on, so
			// "-1" would otherwise be read as one token counted. A negative
			// count is not a measurement, whatever the agent meant by it.
			if start > 0 && (sub[start-1] == '-' || sub[start-1] == '+') {
				continue
			}
			if end < len(sub) {
				next := sub[end]
				// A digit run glued to a letter, a percent sign, or a
				// fraction is not the count: "12k" is not 12 tokens, "0x10"
				// not zero, and "45%" and "1.9" are no counts at all.
				if next == '%' || next|0x20 >= 'a' && next|0x20 <= 'z' ||
					next == '.' && end+1 < len(sub) && sub[end+1] >= '0' && sub[end+1] <= '9' {
					continue
				}
			}
			best = max(best, parseCount(sub[start:end]))
		}
	}
	return best
}

// parseCount reads the digits a match spans, ignoring the thousands
// separators some agents print. -1 stands for a span that is not a number or
// is past maxPlausible, so a miss leaves the caller's best where it was.
//
// A separator separates: it may not lead (the patterns start on a digit, so
// only a direct caller could hand one in) or double up, and one grouping
// style may not mix with the other. Ignoring those spans anyway would read
// "1_2,345" and "1,,2" as 12345 and 12, billing counts no agent printed, and
// a malformed span is as likely a misparse of something else as a count with
// untidy grouping. A trailing separator is trimmed before the walk: in JSON
// it is the field separator the greedy pattern swallowed, in prose it is
// sentence punctuation, and either way the digits before it are the count.
func parseCount(s []byte) int {
	for len(s) > 0 && (s[len(s)-1] == ',' || s[len(s)-1] == '_') {
		s = s[:len(s)-1]
	}
	if len(s) == 0 {
		return -1
	}
	var n int64
	var sep byte    // the one separator style seen so far, 0 for none yet
	prevSep := true // a leading separator has no digit before it either
	for i := range s {
		c := s[i]
		if c == ',' || c == '_' {
			if prevSep || (sep != 0 && sep != c) {
				return -1
			}
			sep = c
			prevSep = true
			continue
		}
		if c < '0' || c > '9' {
			return -1
		}
		prevSep = false
		// Checked on every step, so a long run of digits cannot overflow n.
		n = n*10 + int64(c-'0')
		if n > maxPlausible {
			return -1
		}
	}
	return int(min(n, math.MaxInt))
}

// Tail is a fixed-size ring that keeps only the last size bytes of a stream.
// WriteLine and Bytes are safe for concurrent use; Bytes copies under the
// same lock, so a snapshot never aliases the ring.
type Tail struct {
	mu    sync.Mutex
	buf   []byte
	size  int
	off   int // index in buf of the first retained byte
	valid int // bytes currently retained, capped at size
}

// NewTail returns a tail buffer holding at most size bytes.
func NewTail(size int) *Tail {
	if size <= 0 {
		size = 1
	}
	return &Tail{size: size}
}

// WriteLine appends s and a newline, as one locked write, so two pumps
// feeding one Tail cannot interleave a newline between a line and its end.
func (t *Tail) WriteLine(s string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeLocked(s)
	t.writeLocked("\n")
}

// writeLocked appends s; the caller holds t.mu. Cost is O(len(s)): the oldest
// bytes are abandoned behind a moving offset, never shifted.
func (t *Tail) writeLocked(s string) {
	if t.size <= 0 || s == "" {
		return
	}
	if t.buf == nil {
		t.buf = make([]byte, t.size)
	}
	s = s[max(0, len(s)-t.size):]
	n := len(s)
	// off is below size, and valid and n-room are at most size, so one
	// conditional subtract is the modulo, without a division per line.
	pos := t.off + t.valid
	if pos >= t.size {
		pos -= t.size
	}
	if room := t.size - t.valid; n > room {
		t.off += n - room
		if t.off >= t.size {
			t.off -= t.size
		}
		t.valid = t.size
	} else {
		t.valid += n
	}
	first := min(t.size-pos, n)
	copy(t.buf[pos:], s[:first])
	copy(t.buf, s[first:])
}

// Bytes returns a copy of the retained tail, so a caller holding the result
// cannot race a concurrent WriteLine through the ring's backing array.
//
// The ring keeps whole bytes, so the window it returns can start in the middle
// of a multi-byte sequence. Only the head can, since bytes leave at the front,
// and a leading fragment decodes to U+FFFD in every reader of these bytes: a
// raw echo shows it and the line-scrapers lose the line it belonged to. It is
// dropped instead, which costs at most utf8.UTFMax-1 bytes of a tail that was
// already truncated. This is the same cut internal/runner/lock.go makes on the
// lock line it reads back.
func (t *Tail) Bytes() []byte {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.valid == 0 {
		return nil
	}
	out := make([]byte, t.valid)
	n := copy(out, t.buf[t.off:])
	copy(out[n:], t.buf)
	return dropLeadingPartialRune(out)
}

// dropLeadingPartialRune removes a UTF-8 sequence the window begins inside of.
// A window that starts on a rune boundary is returned whole.
func dropLeadingPartialRune(b []byte) []byte {
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:] // a continuation byte: the rune it belongs to starts earlier
	}
	if !utf8.FullRune(b) {
		return b[:0]
	}
	return b
}
