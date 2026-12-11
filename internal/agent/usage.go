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

// Best-effort counters for headless agent output. Each family is tried in
// order and every match is collected; the max wins because cumulative per-turn
// prints only ever grow within one run.
var (
	outputTokenRes = []*regexp.Regexp{
		regexp.MustCompile(`"(?:output_tokens|completion_tokens|outputTokens|completionTokens)"\s*:\s*(\d[\d,_]*)`),
		regexp.MustCompile(`(?im)^Output tokens?:\s*(\d[\d,_]*)`),
	}
	thinkingTokenRes = []*regexp.Regexp{
		regexp.MustCompile(`"(?:thinking_tokens|reasoning_tokens|reasoning_output_tokens|thoughtsTokenCount|thinkingTokens)"\s*:\s*(\d[\d,_]*)`),
	}
	totalTokenRes = []*regexp.Regexp{
		regexp.MustCompile(`"(?:total_tokens|totalTokens|totalTokenCount)"\s*:\s*(\d[\d,_]*)`),
		// codex exec's end-of-run summary ("tokens used: 12,345", session total).
		regexp.MustCompile(`(?i)\btokens used\b[^\d\n]{0,20}(\d[\d,_]*)`),
		regexp.MustCompile(`(?im)^Total tokens?:\s*(\d[\d,_]*)`),
	}
)

// ParseUsage extracts token usage from an agent's output tail.
//
// Heuristic by design: headless CLIs print usage in a dozen shapes or not at
// all. A miss leaves the fields at -1; a hit that misreads a label only skews
// a display-only stat, never the loop itself.
//
// The patterns scan the bytes in place: string(tail) copied the whole tail on
// every qualifying line, and ParseUsage runs per such line in the live path.
// FindAllSubmatchIndex on []byte keeps the match spans and the arithmetic in
// maxMatch identical, so the parsed counts are byte-for-byte the same.
//
// Every pattern carries "oken" (in output_tokens, tokens used, and so on),
// so a tail with no case-folded "oken" cannot match any of them. The gate
// skips six regex scans over 64 KiB for the common agent that prints no
// usage at all; a tail carrying the word pays the gate plus the same scans
// as before.
func ParseUsage(tail []byte) Usage {
	if !mayCarryUsageBytes(tail) {
		return Usage{Output: -1, Thinking: -1, Total: -1}
	}
	return Usage{
		Output:   maxMatch(outputTokenRes, tail),
		Thinking: maxMatch(thinkingTokenRes, tail),
		Total:    maxMatch(totalTokenRes, tail),
	}
}

// MayCarryUsage is a fast pre-filter: agents print thousands of lines and only
// a handful mention tokens, so the regexes should not see the rest. The
// case-insensitive patterns spell the word in any casing, so the gate folds
// case too: the two-case substring test passed a mixed-case "ToKeN used"
// line the (?i) patterns would have read, and the live rate then reported
// no tokens for a run that printed them.
//
// The fold is fuzzy.Fold's: smallest rune of each simple-fold orbit, ASCII
// fast path included. The scan below applies that fold to four consecutive
// runes of the line and compares them to OKEN, instead of folding the whole
// line into a fresh string first. fuzzy.Fold's orbit has no other members
// for O, K, E, N: O folds only from O/o, E only from E/e, N only from N/n,
// and K additionally from U+212A KELVIN SIGN, whose orbit is {k, K, U+212A}.
// So a folded "OKEN" occurs exactly where the scan finds those four runes
// in a row -- the Kelvin sign counts, as it did through the fold -- and no
// line without it folds to one. The scan returns at the first hit, so a
// line that carries the word pays for the prefix up to it, and a line that
// does not pays one pass with no allocation.
func MayCarryUsage(line string) bool {
	// ASCII bytes fold by case alone and scan by byte, as in
	// mayCarryUsageBytes; most lines this gates are ASCII, and decoding
	// every rune of a line with no "oken" was the whole scan's cost.
	// A byte at or above RuneSelf is decoded and folded, Kelvin included.
	for i := 0; i < len(line); {
		c := line[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRuneInString(line[i:])
			if foldedRune(r) == 'O' {
				if matchOkenAt(line, i) {
					return true
				}
			}
			i += size
			continue
		}
		folded := c
		if 'a' <= folded && folded <= 'z' {
			folded -= 'a' - 'A'
		}
		if folded == 'O' && matchOkenAt(line, i) {
			return true
		}
		i++
	}
	return false
}

// matchOkenAt reports whether the four runes starting at i in s fold to
// "OKEN". Callers in MayCarryUsage have already established the first rune
// folds to 'O'; rechecking it here keeps the attempt one loop over the word.
func matchOkenAt(s string, i int) bool {
	j := i
	for _, want := range "OKEN" {
		if j >= len(s) {
			return false
		}
		wr, ws := utf8.DecodeRuneInString(s[j:])
		if foldedRune(wr) != want {
			return false
		}
		j += ws
	}
	return true
}

// mayCarryUsageBytes is MayCarryUsage over tail's bytes without copying
// them. ASCII bytes fold by case alone and scan by byte; any rune that
// could start a folded "OKEN" (including a Kelvin K) is decoded and
// folded with foldedRune, exactly as MayCarryUsage does over a string.
func mayCarryUsageBytes(tail []byte) bool {
	for i := 0; i < len(tail); {
		c := tail[i]
		if c >= utf8.RuneSelf {
			r, size := utf8.DecodeRune(tail[i:])
			if foldedRune(r) == 'O' && matchOkenAtBytes(tail, i) {
				return true
			}
			i += size
			continue
		}
		folded := c
		if 'a' <= folded && folded <= 'z' {
			folded -= 'a' - 'A'
		}
		if folded == 'O' && matchOkenAtBytes(tail, i) {
			return true
		}
		i++
	}
	return false
}

// matchOkenAtBytes is matchOkenAt over tail bytes.
func matchOkenAtBytes(tail []byte, i int) bool {
	j := i
	for _, want := range "OKEN" {
		if j >= len(tail) {
			return false
		}
		wr, ws := utf8.DecodeRune(tail[j:])
		if foldedRune(wr) != want {
			return false
		}
		j += ws
	}
	return true
}

// foldedRune is fuzzy.Fold's foldRune: the smallest rune of r's simple-fold
// orbit, with ASCII lower case uppercased. It is spelled out here rather
// than calling fuzzy.Fold because the scan needs the fold of one rune at a
// time, without materializing the folded line.
//
// The only values any caller compares against are O, K, E, and N. Their
// orbits hold no other member: verified exhaustively over the rune range,
// the runes folding to one of those letters are exactly o/O, k/K plus the
// Kelvin sign, e/E, and n/N. A non-ASCII rune outside that set therefore
// folds to a value no comparison matches, and the walk that finds the
// orbit minimum is skipped: returning r itself is unequal to every wanted
// letter, as the full walk's answer would be. ASCII keeps the general
// fold, where lower case maps to its upper promptly.
func foldedRune(r rune) rune {
	if r < utf8.RuneSelf {
		if 'a' <= r && r <= 'z' {
			return r - ('a' - 'A')
		}
		return r
	}
	switch r {
	case 'o':
		return 'O'
	case 'k', 0x212A:
		return 'K'
	case 'e':
		return 'E'
	case 'n':
		return 'N'
	}
	return r
}

// maxPlausible bounds what a counter may claim. Agents print their own
// output, and that output quotes files, tests, and other agents' JSON, so a
// usage-shaped match can be someone else's sentinel: a stray math.MaxInt64
// read as a count overflows the run total into nonsense. No review generates
// a trillion tokens, so anything above this is a misparse, not a measurement.
// The bound is an int64 so the constant itself fits every word size the
// counters are compared on; as an untyped 1<<40 compared against an int it
// does not compile on a 32-bit target, where no counter can reach it anyway.
const maxPlausible int64 = 1 << 40

// maxInt64 is math.MaxInt widened once, so comparisons against it stay value
// comparisons on every word size (see parseCount).
var maxInt64 int64 = math.MaxInt

// maxPlausibleValue is the bound as a value: int(constant) is a constant
// conversion the compiler rejects on a 32-bit target even in a dead branch,
// where converting the variable is a defined value conversion.
var maxPlausibleValue int64 = maxPlausible

func maxMatch(pats []*regexp.Regexp, text []byte) int {
	best := -1
	for _, p := range pats {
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
			n := parseCount(text[start:end])
			if n > best && int64(n) <= maxPlausibleValue {
				best = n
				if int64(best) >= maxPlausible {
					return best
				}
			}
		}
	}
	return best
}

// parseCount reads the digits a match spans, ignoring the thousands
// separators some agents print. The count is read in place: a match without a
// separator allocates nothing, where the replacer this replaced built a
// replacement trie per match. -1 stands for a span that is not a number, so a
// miss leaves the caller's best where it was.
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
	// The accumulator is an int64 for the same reason maxPlausible is: on a
	// 32-bit target an int stops at 2^31-1, so a ten-digit claim the bound
	// exists to refuse would wrap the int before the comparison. int64 holds
	// every figure either bound admits and the first figure past it.
	var n int64
	digits := 0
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
		// maxPlausible is checked on every step, not at the end, so a long run
		// of digits cannot overflow the accumulator before it is compared.
		// The digit that crosses the bound is the last one read: n here is at
		// most maxPlausible, so n*10+9 stays far inside int64.
		n = n*10 + int64(c-'0')
		if n > maxPlausible {
			// Over the bound is not a measurement, whatever the word size:
			// -1 leaves the caller's best where it was. A MaxInt sentinel
			// would be rejected by maxMatch's int64 check only where int
			// can hold the bound; on a 32-bit target int(bound)+1 wraps
			// to 1, which that check admits as a token count.
			return -1
		}
		digits++
	}
	if digits == 0 {
		return -1
	}
	if n > maxInt64 {
		return math.MaxInt
	}
	return int(n)
}

// Tail is a fixed-size ring that keeps only the last size bytes of a stream.
// WriteString and Bytes are safe for concurrent use; Bytes copies under the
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
	if t.size <= 0 {
		return
	}
	if len(s) >= t.size {
		// Writing s then "\n" through writeLocked keeps the last size
		// bytes of s+"\n": s[len(s)-size+1:] followed by the newline.
		// size is at least 1, so the kept window is s's tail shortened
		// by one; at size 1 it is just the newline.
		if t.buf == nil {
			t.buf = make([]byte, t.size)
		}
		t.off = 0
		t.valid = t.size
		copy(t.buf, s[len(s)-t.size+1:])
		t.buf[t.size-1] = '\n'
		return
	}
	t.writeLocked(s)
	t.writeLocked("\n")
}

// writeLocked is WriteString without the lock; the caller holds t.mu.
func (t *Tail) writeLocked(s string) (int, error) {
	if t.size <= 0 {
		return 0, nil
	}
	n := len(s)
	if n == 0 {
		return 0, nil
	}
	if t.buf == nil {
		t.buf = make([]byte, t.size)
	}
	if n >= t.size {
		copy(t.buf, s[n-t.size:])
		t.off = 0
		t.valid = t.size
		return n, nil
	}
	// Both sums are below 2*t.size: off and valid are each at most size
	// (off is kept in range by this branch, valid by the else below), and
	// n < size here, so n-room < size. One conditional subtract is the
	// modulo, without a division per write on the per-line pump path.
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
	return n, nil
}

// WriteString appends s and keeps only the last size bytes. Cost is
// O(len(s)): the oldest bytes are abandoned behind a moving offset, never
// shifted, so a chatty stream pays per byte written rather than per byte kept.
func (t *Tail) WriteString(s string) (int, error) {
	if t == nil {
		return 0, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeLocked(s)
}

// Bytes returns a copy of the retained tail, so a caller holding the result
// cannot race a concurrent WriteString through the ring's backing array.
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
	end := t.off + t.valid
	out := make([]byte, t.valid)
	if end <= t.size {
		copy(out, t.buf[t.off:end])
	} else {
		copied := copy(out, t.buf[t.off:])
		copy(out[copied:], t.buf[:end-t.size])
	}
	return dropLeadingPartialRune(out)
}

// dropLeadingPartialRune removes a UTF-8 sequence the window begins inside of.
// A window that starts on a rune boundary is returned whole.
func dropLeadingPartialRune(b []byte) []byte {
	for len(b) > 0 {
		if !utf8.RuneStart(b[0]) {
			b = b[1:] // a continuation byte: the rune it belongs to starts earlier
			continue
		}
		if !utf8.FullRune(b) {
			return b[:0]
		}
		return b
	}
	return b
}
