// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"math"
	"regexp"
	"sync"
	"unicode/utf8"
)

// TailBytes is how much of an agent's output is kept for usage parsing. Usage
// lines sit at the end of a run, so a bounded tail keeps memory flat for
// chatty agents without losing what is parsed.
const TailBytes = 64 << 10

// Usage is what an agent reported about its own token consumption. Output and
// Total are -1 when the agent printed nothing recognizable for them. Thinking
// is the reasoning share of Output, exposed only by the machine-readable
// output modes and the session transcripts; it is 0 when unreported, since
// "no reasoning tokens" and "no reasoning reported" are indistinguishable
// from the outside and neither should show a rate.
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

// Best-effort counters for headless agent output. Each family is tried in
// order and every match is collected; the max wins because cumulative per-turn
// prints only ever grow within one run.
var (
	outputTokenRes = []func() *regexp.Regexp{
		lazyRegexp(`"(?:output_tokens|completion_tokens|outputTokens|completionTokens)"\s*:\s*(\d[\d,_]*)`),
		lazyRegexp(`(?im)^Output tokens?:\s*(\d[\d,_]*)`),
	}
	thinkingTokenRes = []func() *regexp.Regexp{
		lazyRegexp(`"(?:thinking_tokens|reasoning_tokens|reasoning_output_tokens|thoughtsTokenCount|thinkingTokens)"\s*:\s*(\d[\d,_]*)`),
	}
	totalTokenRes = []func() *regexp.Regexp{
		lazyRegexp(`"(?:total_tokens|totalTokens|totalTokenCount)"\s*:\s*(\d[\d,_]*)`),
		// codex exec's end-of-run summary ("tokens used: 12,345", session total).
		lazyRegexp(`(?i)\btokens used\b[^\d\n]{0,20}(\d[\d,_]*)`),
		lazyRegexp(`(?im)^Total tokens?:\s*(\d[\d,_]*)`),
	}
)

// ParseUsage extracts token usage from an agent's output tail.
//
// Heuristic by design: headless CLIs print usage in a dozen shapes or not at
// all. A miss leaves the fields at -1; a hit that misreads a label only skews
// a display-only stat, never the loop itself.
//
// The gate skips six regex scans over 64 KiB for the common agent that prints
// no usage at all.
func ParseUsage(tail []byte) Usage {
	if !mayCarryUsage(tail) {
		return Usage{Output: -1, Thinking: -1, Total: -1}
	}
	return Usage{
		Output:   maxMatch(outputTokenRes, tail),
		Thinking: maxMatch(thinkingTokenRes, tail),
		Total:    maxMatch(totalTokenRes, tail),
	}
}

// MayCarryUsage is a fast pre-filter: agents print thousands of lines and only
// a handful mention tokens, so the regexes should not see the rest.
func MayCarryUsage(line string) bool { return mayCarryUsage(line) }

// mayCarryUsage reports whether s holds "oken", which every usage pattern
// carries, in any case the patterns' (?i) equates: the ASCII letters by case,
// and the k as U+212A KELVIN SIGN too, which is all the four orbits hold.
func mayCarryUsage[S ~string | ~[]byte](s S) bool {
	for i := 0; i+3 < len(s); i++ {
		if s[i]|0x20 != 'o' {
			continue
		}
		k := i + 1
		if s[k] == 0xE2 && s[k+1] == 0x84 && s[k+2] == 0xAA {
			k += 2
		} else if s[k]|0x20 != 'k' {
			continue
		}
		if k+2 < len(s) && s[k+1]|0x20 == 'e' && s[k+2]|0x20 == 'n' {
			return true
		}
	}
	return false
}

// maxPlausible bounds what a counter may claim. Agents print their own
// output, and that output quotes files, tests, and other agents' JSON, so a
// usage-shaped match can be someone else's sentinel: a stray math.MaxInt64
// read as a count overflows the run total into nonsense. No review generates
// a trillion tokens, so anything above this is a misparse, not a measurement.
// It is an int64 because it does not fit an int on a 32-bit target.
const maxPlausible int64 = 1 << 40

func maxMatch(pats []func() *regexp.Regexp, text []byte) int {
	best := -1
	for _, pat := range pats {
		p := pat()
		// Scan match by match instead of FindAllSubmatchIndex over the
		// whole tail: a chatty tail can carry many usage-shaped lines,
		// and materialising every span cost an allocation per match
		// before the max was even computed. Every pattern here consumes
		// at least one byte (it ends in digits), so advancing past the
		// whole match cannot stall.
		for off := 0; off < len(text); {
			m := p.FindSubmatchIndex(text[off:])
			if m == nil {
				break
			}
			wholeEnd := off + m[1]
			start, end := off+m[2], off+m[3]
			off = wholeEnd
			// A sign is not part of the digits the pattern starts on, so
			// "-1" would otherwise be read as one token counted. A negative
			// count is not a measurement, whatever the agent meant by it.
			if start > 0 && (text[start-1] == '-' || text[start-1] == '+') {
				continue
			}
			if end < len(text) {
				next := text[end]
				// A digit run glued to a letter or a fraction is not the
				// decimal count the pattern read: "1e12" and "1.9" are
				// already refused, and "0x10" is a hex 16 whose leading
				// "0" would otherwise be billed as zero tokens. Letters
				// already in the match (a trailing separator) stay
				// parseCount's to refuse.
				if next == 'e' || next == 'E' || next == 'x' || next == 'X' ||
					(next == '.' && end+1 < len(text) && text[end+1] >= '0' && text[end+1] <= '9') {
					continue
				}
			}
			best = max(best, parseCount(text[start:end]))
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
