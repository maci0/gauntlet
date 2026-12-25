// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package streamjson reads the machine-readable output modes agent CLIs offer.
//
// Most agents can emit JSONL instead of prose (`--output-format stream-json`
// and its variants). That stream carries three things gauntlet wants and the
// text mode hides: token usage as it accrues, the split between reasoning and
// visible output, and clean text free of spinners and escape codes.
//
// The envelopes differ per agent and change between releases, so this does not
// model any one of them. It walks the decoded JSON and picks up values by key,
// which means an agent that renames its wrapper keeps working and an agent
// that renames its usage fields degrades to "no numbers" instead of to wrong
// numbers. Nothing here guesses: a key that is not recognized contributes
// nothing.
package streamjson

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/bits"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"
)

// Event is what one JSON line contributed.
type Event struct {
	// Text is visible assistant output, already concatenated.
	Text string
	// Thinking is reasoning output, which agents mark separately.
	Thinking string
	// Fragment says Text is one piece of a longer run of output, not whole
	// lines.
	Fragment bool
	// FragmentThinking says the same of Thinking.
	FragmentThinking bool
	// Usage is any token counters found on the line. A counter the line did
	// not carry stays at zero, which is also what a zero counter reports:
	// "none found" and "found, and it was nothing" are the same answer here.
	// The caller also treats zero as unknown (runner's pick maps it onto
	// agent.Usage's -1), though that is not the whole story: a line carrying
	// only a thinking counter still reports output zero, and merging such a
	// line field-wise with maxUsage keeps the earlier output while taking the
	// thinking.
	Usage Usage
}

// Usage holds token counters found on one line. Agents report a mix of
// per-message and cumulative values; the caller decides which to trust by
// taking the maximum it has seen.
type Usage struct {
	Output   int
	Thinking int
	Total    int
}

// keyKind is what a recognized JSON object key says about its value. A key
// under any other name contributes nothing.
type keyKind uint8

const (
	keyOther keyKind = iota
	keyType
	keyKindField
	keyRole
	keyText         // a string is visible assistant text
	keyThinkingText // a string is reasoning
	keyThinking     // a string is reasoning, a number counts its tokens
	keyUsageOutput
	keyUsageThinking
	keyUsageTotal
)

type namedKey struct {
	head uint64 // keyHead of name
	name string
	kind keyKind
}

// keyNames lists the recognized keys. The counters are the names the Anthropic,
// OpenAI, and Gemini shaped APIs use, which every supported agent's output
// follows in one dialect or another; "output" matches an agent that reports a
// bare count, and a string under it is not one.
var keyNames = [...]string{
	keyType:         "type",
	keyKindField:    "kind",
	keyRole:         "role",
	keyText:         "text content message delta",
	keyThinkingText: "thought reasoning_content",
	keyThinking:     "thinking reasoning",
	keyUsageOutput: "output_tokens outputtokens completion_tokens completiontokens " +
		"candidatestokencount output outputtokencount",
	keyUsageThinking: "thinking_tokens thinkingtokens reasoning_tokens reasoning_output_tokens " +
		"thoughtstokencount reasoningtokens",
	keyUsageTotal: "total_tokens totaltokens totaltokencount",
}

// keyTable holds each name in the slot keySlot gives it.
var keyTable [64]namedKey

func init() {
	for kind, names := range keyNames {
		for name := range strings.FieldsSeq(names) {
			head := keyHead([]byte(name))
			keyTable[keySlot(head, len(name))] = namedKey{head, name, keyKind(kind)}
		}
	}
}

// keySlot's multiplier was searched for: it gives every name a slot of its own.
func keySlot(head uint64, n int) uint64 {
	return (head ^ uint64(n)) * 0xae2c0a5a2f373113 >> 58
}

// keyHead reads a key's first eight bytes, or for one under eight its first
// and last four, with the bit set that tells a lowercase letter from its
// capital. No two names of one length share it.
func keyHead(key []byte) uint64 {
	const lower = 0x2020202020202020
	if len(key) >= 8 {
		return binary.LittleEndian.Uint64(key) | lower
	}
	return uint64(binary.LittleEndian.Uint32(key)) | uint64(binary.LittleEndian.Uint32(key[len(key)-4:]))<<32 | lower
}

// classify ignores the case of key. The names of up to eight bytes are letters
// only, so their head decides.
func (s *jsonScanner) classify(k span) keyKind {
	key := s.b[k.start:k.end]
	if k.esc || k.nonASCII {
		key = []byte(s.lower(k))
	}
	n := len(key)
	if n < 4 {
		return keyOther
	}
	head := keyHead(key)
	named := &keyTable[keySlot(head, n)]
	if named.head == head && len(named.name) == n &&
		(n <= 8 || named.name == string(key) || strings.EqualFold(named.name, string(key))) {
		return named.kind
	}
	return keyOther
}

// maxDepth bounds the walk. Agent envelopes nest a few levels; anything deeper
// is a tool result payload, whose contents are not this package's business.
const maxDepth = 8

// span is the contents of one string literal, between its quotes, and what
// decoding it has to deal with.
type span struct {
	start, end    int
	esc, nonASCII bool
}

// fragment is one string the line contributes to Text or to Thinking.
type fragment struct {
	start, end              int
	esc, nonASCII, thinking bool
}

func (f *fragment) span() span { return span{f.start, f.end, f.esc, f.nonASCII} }

// found is what the line contributes besides its fragments.
type found struct {
	Usage
	fragment, fragmentThinking bool
}

// jsonScanner walks one line in place. Its methods take the position to read
// at and return the one after what they read, or -1 when that is not JSON.
//
// The first fragments live in the scanner itself rather than behind a slice of
// it, which would put every scanner on the heap.
type jsonScanner struct {
	b         []byte
	immutable bool
	got       found
	n         int // fragments held
	first     [8]fragment
	more      []fragment
}

func (s *jsonScanner) add(text span, thinking bool) {
	if text.start == text.end {
		return
	}
	f := fragment{text.start, text.end, text.esc, text.nonASCII, thinking}
	if s.n < len(s.first) {
		s.first[s.n] = f
	} else {
		if s.more == nil {
			s.more = make([]fragment, 0, 8)
		}
		s.more = append(s.more[:s.n-len(s.first)], f)
	}
	s.n++
}

func (s *jsonScanner) frag(i int) *fragment {
	if i < len(s.first) {
		return &s.first[i]
	}
	return &s.more[i-len(s.first)]
}

// join decodes the fragments of one kind, one per line.
func (s *jsonScanner) join(thinking bool) string {
	var last span
	count, size := 0, 0
	for i := range s.n {
		if f := s.frag(i); f.thinking == thinking {
			last = f.span()
			count++
			size += f.end - f.start + 1
		}
	}
	switch count {
	case 0:
		return ""
	case 1:
		return s.decode(last)
	}
	text := make([]byte, 0, size)
	for i := range s.n {
		if f := s.frag(i); f.thinking == thinking {
			text = append(s.appendText(text, f.span()), '\n')
		}
	}
	return unsafe.String(unsafe.SliceData(text), len(text)-1)
}

// Parse reads one line of an agent's JSON stream. ok is false when the line is
// not one JSON object, which is how a caller knows to treat it as plain text.
//
// This runs once per output line, so the line is scanned in place: only
// recognized text and thinking values allocate strings.
func Parse(line []byte) (Event, bool) {
	return parse(line, false)
}

func parse(line []byte, immutable bool) (Event, bool) {
	if n := len(line); n == 0 || line[0] != '{' || line[n-1] != '}' {
		if line = bytes.TrimSpace(line); len(line) == 0 || line[0] != '{' {
			return Event{}, false
		}
	}
	s := jsonScanner{b: line, immutable: immutable}
	if s.object(0, 0, false) != len(line) {
		return Event{}, false
	}
	ev := Event{
		Text:             s.join(false),
		Thinking:         s.join(true),
		Usage:            s.got.Usage,
		Fragment:         s.got.fragment,
		FragmentThinking: s.got.fragmentThinking,
	}
	if !ev.Fragment {
		ev.Text = strings.TrimRight(ev.Text, "\n")
	}
	if !ev.FragmentThinking {
		ev.Thinking = strings.TrimRight(ev.Thinking, "\n")
	}
	return ev, true
}

// next skips whitespace and returns the byte after it and its position. The
// byte is 0, which no JSON token starts with, at the end of the line.
func (s *jsonScanner) next(pos int) (byte, int) {
	if pos < len(s.b) && s.b[pos] > ' ' {
		return s.b[pos], pos
	}
	return s.nextAfterSpace(pos)
}

func (s *jsonScanner) nextAfterSpace(pos int) (byte, int) {
	for ; pos < len(s.b); pos++ {
		switch c := s.b[pos]; c {
		case ' ', '\t', '\r', '\n':
		default:
			return c, pos
		}
	}
	return 0, pos
}

// value reads the value that starts with the byte c at pos and collects what
// the recognized keys inside it contribute. Past maxDepth it is only checked.
// inThinking is false on every call; without the parameter most lines measured
// 2 to 5% slower.
func (s *jsonScanner) value(c byte, pos, depth int, inThinking bool) int {
	switch {
	case c != '{' && c != '[':
		return s.skipScalar(pos)
	case depth > maxDepth:
		return s.skipValue(pos)
	case c == '{':
		return s.object(pos, depth, inThinking)
	}
	if c, pos = s.next(pos + 1); c == ']' {
		return pos + 1
	}
	for {
		if pos = s.value(c, pos, depth+1, inThinking); pos < 0 {
			return -1
		}
		if c, pos = s.next(pos); c == ']' {
			return pos + 1
		}
		if c != ',' {
			return -1
		}
		c, pos = s.next(pos + 1)
	}
}

// object reads the object whose brace is at pos. What its fields are is known
// only at its end, since type, kind, and role may follow the text they
// describe, so what it contributed is dropped or reclassified there.
func (s *jsonScanner) object(pos, depth int, inThinking bool) int {
	c, pos := s.next(pos + 1)
	if c == '}' {
		return pos + 1
	}
	before, start := s.got, s.n
	var typ, kind, role string
	hasText := false // a text key directly in this object holds a string
	for {
		if c != '"' {
			return -1
		}
		k := s.str(pos)
		if k.end < 0 {
			return -1
		}
		if c, pos = s.next(k.end + 1); c != ':' {
			return -1
		}
		switch c, pos = s.next(pos + 1); {
		case c == '"':
			val := s.str(pos)
			if val.end < 0 {
				return -1
			}
			pos = val.end + 1
			switch s.classify(k) {
			case keyType:
				typ = s.lower(val)
			case keyKindField:
				kind = s.lower(val)
			case keyRole:
				role = s.lower(val)
			case keyText:
				hasText = true
				s.add(val, inThinking)
			case keyThinkingText, keyThinking:
				s.add(val, true)
			}
		case c == '-' || c-'0' <= 9:
			end := s.number(pos)
			if end < 0 {
				return -1
			}
			num := s.b[pos:end]
			pos = end
			switch s.classify(k) {
			case keyUsageOutput:
				s.got.Output = max(s.got.Output, parseCounter(num))
			case keyUsageThinking, keyThinking:
				s.got.Thinking = max(s.got.Thinking, parseCounter(num))
			case keyUsageTotal:
				s.got.Total = max(s.got.Total, parseCounter(num))
			}
		default:
			if c == '{' && depth < maxDepth {
				pos = s.object(pos, depth+1, inThinking)
			} else {
				pos = s.value(c, pos, depth+1, inThinking)
			}
			if pos < 0 {
				return -1
			}
		}
		if c, pos = s.next(pos); c == '}' {
			break
		}
		if c != ',' {
			return -1
		}
		c, pos = s.next(pos + 1)
	}

	if role == "" && typ == "" && kind == "" && !inThinking {
		return pos + 1
	}
	if isStatusRecord(role, typ, kind) {
		s.got, s.n = before, start
		return pos + 1
	}
	thinking := inThinking || namesThinking(typ) || namesThinking(kind)
	if thinking {
		// All this object contributed is reasoning, so none of it is a piece
		// of a visible line, whatever a nested object called itself.
		for i := start; i < s.n; i++ {
			s.frag(i).thinking = true
		}
		s.got.fragment = before.fragment
	}
	if hasText && strings.HasSuffix(kind, "_delta") {
		if thinking {
			s.got.fragmentThinking = true
		} else {
			s.got.fragment = true
		}
	}
	return pos + 1
}

// namesThinking reports whether a lowered type or kind names a reasoning
// stream.
func namesThinking(s string) bool {
	for i := 7; i < len(s); i++ { // both words end in the only g they hold
		if s[i] == 'g' && (s[i-7:i+1] == "thinking" || i > 7 && s[i-8:i+1] == "reasoning") {
			return true
		}
	}
	return false
}

// isStatusRecord names the records that report what happened rather than
// repeat what the model said: a user turn, a tool call and its result (a kind
// starting with tool_, and the tool update that re-sends the call's input or
// the tool's output, both carrying file contents under an ordinary text key),
// and the session update that summarizes a step by repeating the text the
// deltas already delivered. None of them contributes text or usage.
func isStatusRecord(role, typ, kind string) bool {
	switch typ {
	case "user", "tool_use", "tool_result", "tool.updated", "session.updated":
		return true
	}
	return role == "tool" || role == "user" || strings.HasPrefix(kind, "tool_")
}

// lower returns a type, kind, or role value, or an unusual key, in the
// lowercase the names here are written in. Plain ASCII already in that case is
// borrowed from the line, not copied, so the result must not outlive the scan.
func (s *jsonScanner) lower(v span) string {
	raw := s.b[v.start:v.end]
	if v.esc || v.nonASCII {
		// The long s is the one letter that equals an ASCII one under case
		// folding and does not lower to it.
		return strings.ReplaceAll(strings.ToLower(s.decode(v)), "\u017f", "s")
	}
	for _, c := range raw {
		if c-'A' <= 'Z'-'A' {
			return strings.ToLower(string(raw))
		}
	}
	return unsafe.String(unsafe.SliceData(raw), len(raw))
}

// str reads the string literal whose opening quote is at pos, checking its
// escapes. The span ends at -1 when it is not one.
func (s *jsonScanner) str(pos int) span {
	const (
		lo   = 0x0101010101010101
		hi   = 0x8080808080808080
		qXor = lo * 2
		qSub = lo * '!'
		bXor = lo * '\\'
	)
	b := s.b
	pos++
	v := span{start: pos}
	last := len(b) - 8
	wide := uint64(0) // all ones once a byte that is not ASCII no longer stops the scan
	for {
		if wide == 0 {
			for pos <= last {
				w := binary.LittleEndian.Uint64(b[pos:])
				if mask := (w | (w ^ qXor - qSub) | (w ^ bXor - lo)) & hi; mask != 0 {
					if pos += bits.TrailingZeros64(mask) >> 3; b[pos] == '"' {
						v.end = pos
						return v
					}
					goto slow
				}
				pos += 8
				for pos <= last-24 {
					s := b[pos : pos+32]
					w0 := binary.LittleEndian.Uint64(s)
					w1 := binary.LittleEndian.Uint64(s[8:])
					w2 := binary.LittleEndian.Uint64(s[16:])
					w3 := binary.LittleEndian.Uint64(s[24:])
					m0 := w0 | (w0 ^ qXor - qSub) | (w0 ^ bXor - lo)
					m1 := w1 | (w1 ^ qXor - qSub) | (w1 ^ bXor - lo)
					m2 := w2 | (w2 ^ qXor - qSub) | (w2 ^ bXor - lo)
					m3 := w3 | (w3 ^ qXor - qSub) | (w3 ^ bXor - lo)
					if (m0|m1|m2|m3)&hi != 0 {
						switch {
						case m0&hi != 0:
							pos += bits.TrailingZeros64(m0&hi) >> 3
						case m1&hi != 0:
							pos += 8 + bits.TrailingZeros64(m1&hi)>>3
						case m2&hi != 0:
							pos += 16 + bits.TrailingZeros64(m2&hi)>>3
						default:
							pos += 24 + bits.TrailingZeros64(m3&hi)>>3
						}
						if b[pos] == '"' {
							v.end = pos
							return v
						}
						goto slow
					}
					pos += 32
				}
			}
		} else {
			for pos <= last {
				w := binary.LittleEndian.Uint64(b[pos:])
				if mask := ((w ^ qXor - qSub) | (w ^ bXor - lo)) &^ w & hi; mask != 0 {
					if pos += bits.TrailingZeros64(mask) >> 3; b[pos] == '"' {
						v.end = pos
						return v
					}
					break
				}
				pos += 8
				for pos <= last-24 {
					s := b[pos : pos+32]
					w0 := binary.LittleEndian.Uint64(s)
					w1 := binary.LittleEndian.Uint64(s[8:])
					w2 := binary.LittleEndian.Uint64(s[16:])
					w3 := binary.LittleEndian.Uint64(s[24:])
					m0 := ((w0 ^ qXor - qSub) | (w0 ^ bXor - lo)) &^ w0
					m1 := ((w1 ^ qXor - qSub) | (w1 ^ bXor - lo)) &^ w1
					m2 := ((w2 ^ qXor - qSub) | (w2 ^ bXor - lo)) &^ w2
					m3 := ((w3 ^ qXor - qSub) | (w3 ^ bXor - lo)) &^ w3
					if (m0|m1|m2|m3)&hi != 0 {
						switch {
						case m0&hi != 0:
							pos += bits.TrailingZeros64(m0&hi) >> 3
						case m1&hi != 0:
							pos += 8 + bits.TrailingZeros64(m1&hi)>>3
						case m2&hi != 0:
							pos += 16 + bits.TrailingZeros64(m2&hi)>>3
						default:
							pos += 24 + bits.TrailingZeros64(m3&hi)>>3
						}
						if b[pos] == '"' {
							v.end = pos
							return v
						}
						goto slow
					}
					pos += 32
				}
			}
		}
	slow:
		for pos < len(b) && b[pos] == '\\' {
			v.esc = true
			if pos+1 == len(b) {
				return span{end: -1}
			}
			switch b[pos+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				pos += 2
			case 'u':
				if pos+6 > len(b) || hexVal(b[pos+2])|hexVal(b[pos+3])|hexVal(b[pos+4])|hexVal(b[pos+5]) < 0 {
					return span{end: -1}
				}
				pos += 6
			default:
				return span{end: -1}
			}
		}
		if pos >= len(b) || b[pos] < ' ' {
			return span{end: -1}
		}
		if b[pos] == '"' {
			v.end = pos
			return v
		}
		if b[pos] >= utf8.RuneSelf {
			v.nonASCII, wide = true, math.MaxUint64
		}
		pos++
	}
}

// hex4 reads the four hex digits b starts with.
func hex4(b []byte) (r rune) {
	for _, c := range b[:4] {
		r = r<<4 | hexVal(c)
	}
	return r
}

// hexVal is negative for a byte that is not a hex digit.
func hexVal(c byte) rune {
	if c-'0' <= 9 {
		return rune(c - '0')
	}
	if c |= 0x20; c-'a' <= 'f'-'a' {
		return rune(c - 'a' + 10)
	}
	return -1
}

func (s *jsonScanner) decode(v span) string {
	raw := s.b[v.start:v.end]
	if !v.esc && (!v.nonASCII || utf8.Valid(raw)) {
		if s.immutable && (len(raw)*2 >= len(s.b) || len(s.b)-len(raw) <= 256) {
			return unsafe.String(unsafe.SliceData(raw), len(raw))
		}
		return string(raw)
	}
	text := s.appendText(make([]byte, 0, len(raw)), v)
	return unsafe.String(unsafe.SliceData(text), len(text))
}

// appendText appends the characters v stands for. As in encoding/json, each
// byte that is not UTF-8 and each unpaired surrogate becomes U+FFFD.
func (s *jsonScanner) appendText(text []byte, v span) []byte {
	raw := s.b[v.start:v.end]
	for len(raw) > 0 {
		if raw[0] != '\\' {
			plain := raw
			if v.esc {
				if i := bytes.IndexByte(raw, '\\'); i > 0 {
					plain = raw[:i]
				}
			}
			raw = raw[len(plain):]
			if v.nonASCII && !utf8.Valid(plain) {
				text = appendRepaired(text, plain)
			} else {
				text = append(text, plain...)
			}
			continue
		}
		c := raw[1]
		raw = raw[2:]
		switch c {
		case 'b':
			c = '\b'
		case 'f':
			c = '\f'
		case 'n':
			c = '\n'
		case 'r':
			c = '\r'
		case 't':
			c = '\t'
		case 'u':
			r := hex4(raw)
			raw = raw[4:]
			if utf16.IsSurrogate(r) && len(raw) >= 6 && raw[0] == '\\' && raw[1] == 'u' {
				if pair := utf16.DecodeRune(r, hex4(raw[2:])); pair != utf8.RuneError {
					r, raw = pair, raw[6:]
				}
			}
			text = utf8.AppendRune(text, r)
			continue
		}
		text = append(text, c) // a quote, a backslash, or a slash stands for itself
	}
	return text
}

// appendRepaired appends raw with U+FFFD for each byte that is not UTF-8.
func appendRepaired(text, raw []byte) []byte {
	done := 0
	for i := 0; i < len(raw); {
		if raw[i] < utf8.RuneSelf {
			i++
			continue
		}
		r, n := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && n == 1 {
			text = utf8.AppendRune(append(text, raw[done:i]...), r)
			done = i + n
		}
		i += n
	}
	return append(text, raw[done:]...)
}

// number returns the end of the number at pos.
func (s *jsonScanner) number(pos int) int {
	if s.at(pos) == '-' {
		pos++
	}
	if s.at(pos) == '0' {
		pos++
	} else if pos = s.digits(pos); pos < 0 {
		return -1
	}
	if s.at(pos) == '.' {
		if pos = s.digits(pos + 1); pos < 0 {
			return -1
		}
	}
	if s.at(pos)|0x20 == 'e' {
		if c := s.at(pos + 1); c == '+' || c == '-' {
			pos++
		}
		pos = s.digits(pos + 1)
	}
	return pos
}

func (s *jsonScanner) at(pos int) byte {
	if pos < len(s.b) {
		return s.b[pos]
	}
	return 0
}

// digits reads one digit or more.
func (s *jsonScanner) digits(pos int) int {
	end := pos
	for end < len(s.b) && s.b[end]-'0' <= 9 {
		end++
	}
	if end == pos {
		return -1
	}
	return end
}

// maxPlausible is the largest token counter accepted, the same trillion-token
// cap agent.ParseUsage uses: two larger ones could overflow the run total when
// they are added, or wrap a percentage negative.
const maxPlausible int64 = 1 << 40

// parseCounter reads a JSON number as a token count. A number that is not one
// (negative, fractional, past maxPlausible or a 32-bit int) reads as 0, the
// same as a counter the line did not carry.
func parseCounter(num []byte) int {
	var n int64
	for _, c := range num {
		if c-'0' > 9 || len(num) > 18 { // a sign, a fraction, an exponent, or no int64
			f, err := strconv.ParseFloat(string(num), 64)
			if err != nil || f < 1 || f > float64(maxPlausible) || f != math.Trunc(f) {
				return 0
			}
			n = int64(f)
			break
		}
		n = n*10 + int64(c-'0')
	}
	if n > maxPlausible || int64(int(n)) != n {
		return 0
	}
	return int(n)
}

// skipScalar reads a string, a number, or a literal.
func (s *jsonScanner) skipScalar(pos int) int {
	var word string
	switch s.at(pos) {
	case '"':
		if v := s.str(pos); v.end >= 0 {
			return v.end + 1
		}
		return -1
	case 't':
		word = "true"
	case 'f':
		word = "false"
	case 'n':
		word = "null"
	default:
		return s.number(pos)
	}
	if end := pos + len(word); end <= len(s.b) && string(s.b[pos:end]) == word {
		return end
	}
	return -1
}

// skipKey reads an object key and its colon.
func (s *jsonScanner) skipKey(pos int) int {
	if c, quote := s.next(pos); c == '"' {
		if k := s.str(quote); k.end >= 0 {
			if c, colon := s.next(k.end + 1); c == ':' {
				return colon + 1
			}
		}
	}
	return -1
}

// skipValue reads one value, checking it. It keeps its own stack of the
// closers it still expects, so a payload of any depth cannot overflow the
// goroutine's.
func (s *jsonScanner) skipValue(pos int) int {
	var buf [32]byte
	closers := buf[:0]
	for pos >= 0 {
		c, at := s.next(pos)
		if c == '{' || c == '[' {
			closer := c + 2 // in ASCII, for both
			if c, pos = s.next(at + 1); c != closer {
				closers = append(closers, closer)
				if closer == '}' {
					pos = s.skipKey(pos)
				}
				continue
			}
			pos++
		} else if pos = s.skipScalar(at); pos < 0 {
			return -1
		}
		// A value ended: close what it was the last of, up to the next comma.
		for {
			if len(closers) == 0 {
				return pos
			}
			closer := closers[len(closers)-1]
			c, pos = s.next(pos)
			pos++
			if c == closer {
				closers = closers[:len(closers)-1]
				continue
			}
			if c != ',' {
				return -1
			}
			if closer == '}' {
				pos = s.skipKey(pos)
			}
			break
		}
	}
	return -1
}

// Decoder reads a stream one record at a time and hands back whole lines.
//
// A stream may deliver its text or its reasoning a few tokens per record, with
// one line spanning several: a short prompt has produced 727 reasoning
// records. Emitted per record, the feed shows a single word on every line,
// and the readers of the answer's text anchor on line starts. A fragment is
// held until a line break completes a line, or until the run of fragments of
// its kind ends: the next record that is not a fragment of it, or Flush. The
// two kinds are held apart, since reasoning and text alternate within a turn.
// Records that are not fragments pass through unchanged. The zero value is
// ready to use, and one Decoder belongs to one stream. mu serializes Parse
// and Flush so two goroutines feeding one stream cannot tear a held line.
type Decoder struct {
	mu             sync.Mutex
	text, thinking held
}

// held is the unfinished line of one kind of output.
type held struct {
	pending []byte
}

const (
	maxFragmentLine = 4 << 20
	maxRetainedHeld = 64 << 10
)

func (h *held) resetPending() {
	if cap(h.pending) > maxRetainedHeld {
		h.pending = nil
	} else {
		h.pending = h.pending[:0]
	}
}

// take holds the fragment and returns the lines it completes. A line past
// maxFragmentLine is split at a rune boundary. Only incoming bytes are
// scanned, so a long line made of tiny deltas stays linear.
func (h *held) take(fragment string) string {
	if len(h.pending)+len(fragment) <= maxFragmentLine {
		i := strings.LastIndexByte(fragment, '\n')
		if i < 0 {
			h.pending = append(h.pending, fragment...)
			return ""
		}
		lines := fragment[:i]
		if len(h.pending) > 0 {
			buf := make([]byte, len(h.pending)+len(lines))
			n := copy(buf, h.pending)
			copy(buf[n:], lines)
			lines = unsafe.String(unsafe.SliceData(buf), len(buf))
			h.resetPending()
		}
		h.pending = append(h.pending, fragment[i+1:]...)
		return lines
	}

	var out strings.Builder
	out.Grow(len(h.pending) + len(fragment))
	for fragment != "" {
		room := max(0, maxFragmentLine-len(h.pending))
		n := min(room, len(fragment))
		if i := strings.IndexByte(fragment[:n], '\n'); i >= 0 {
			if len(h.pending) > 0 {
				out.Write(h.pending)
				h.resetPending()
			}
			out.WriteString(fragment[:i+1])
			fragment = fragment[i+1:]
			continue
		}
		if n == len(fragment) {
			h.pending = append(h.pending, fragment...)
			break
		}
		for n > 0 && !utf8.RuneStart(fragment[n]) {
			n--
		}
		if len(h.pending) > 0 {
			out.Write(h.pending)
			h.resetPending()
		}
		out.WriteString(fragment[:n])
		fragment = fragment[n:]
		if after, ok := strings.CutPrefix(fragment, "\n"); ok {
			fragment = after
		}
		out.WriteByte('\n')
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// rest hands over the unfinished line and holds nothing after.
func (h *held) rest() string {
	s := string(h.pending)
	h.resetPending()
	return s
}

func joinLines(head, tail string) string {
	switch {
	case head == "":
		return tail
	case tail == "":
		return head
	}
	return head + "\n" + tail
}

// ParseString is Parse for a line the caller already holds as a string, as
// the output pump does: converting it to []byte copied every streamed line
// once before the decoder read it. Unescaped text that covers at least half
// the line or leaves at most 256 bytes of wrapper may share the line's
// immutable backing storage; shorter text in a much larger line is copied.
func (d *Decoder) ParseString(line string) (Event, bool) {
	return d.parse(unsafe.Slice(unsafe.StringData(line), len(line)), true)
}

// Parse reads one record. ok is false when the line is not JSON at all, which
// is how a caller knows to treat it as plain text.
func (d *Decoder) Parse(line []byte) (Event, bool) {
	return d.parse(line, false)
}

// ParseBorrowed is Parse for a caller that consumes the returned Event's Text
// and Thinking before mutating or reusing line. Unescaped values that qualify
// may share line's backing storage; Decoder's internal held buffers copy any
// fragment before returning.
func (d *Decoder) ParseBorrowed(line []byte) (Event, bool) {
	return d.parse(line, true)
}

func (d *Decoder) parse(line []byte, immutable bool) (Event, bool) {
	ev, ok := parse(line, immutable)
	if !ok {
		return Event{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// A fragment is one piece of its own kind. The other kind, if held, is a
	// whole line now: the two never share a line.
	switch {
	case ev.Fragment:
		ev.Text = d.text.take(ev.Text)
		ev.Thinking = joinLines(d.thinking.rest(), ev.Thinking)
	case ev.FragmentThinking:
		ev.Thinking = d.thinking.take(ev.Thinking)
		ev.Text = joinLines(d.text.rest(), ev.Text)
	default:
		ev.Text = joinLines(d.text.rest(), ev.Text)
		ev.Thinking = joinLines(d.thinking.rest(), ev.Thinking)
	}
	return ev, true
}

// Flush hands over the lines a stream left unfinished at its end. A second
// Flush hands over nothing.
func (d *Decoder) Flush() Event {
	d.mu.Lock()
	defer d.mu.Unlock()
	return Event{Text: d.text.rest(), Thinking: d.thinking.rest()}
}
