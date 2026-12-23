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
	name string
	kind keyKind
}

// keysByLen lists the recognized keys by length, so most keys on a line are
// refused on their length alone. The counters are the names the Anthropic,
// OpenAI, and Gemini shaped APIs use, which every supported agent's output
// follows in one dialect or another; "output" matches an agent that reports a
// bare count, and a string under it is not one.
var keysByLen = [...][]namedKey{
	4:  {{"type", keyType}, {"text", keyText}, {"role", keyRole}, {"kind", keyKindField}},
	5:  {{"delta", keyText}},
	6:  {{"output", keyUsageOutput}},
	7:  {{"content", keyText}, {"message", keyText}, {"thought", keyThinkingText}},
	8:  {{"thinking", keyThinking}},
	9:  {{"reasoning", keyThinking}},
	11: {{"totaltokens", keyUsageTotal}},
	12: {{"outputtokens", keyUsageOutput}, {"total_tokens", keyUsageTotal}},
	13: {{"output_tokens", keyUsageOutput}},
	14: {{"thinkingtokens", keyUsageThinking}},
	15: {{"thinking_tokens", keyUsageThinking}, {"reasoningtokens", keyUsageThinking}, {"totaltokencount", keyUsageTotal}},
	16: {{"completiontokens", keyUsageOutput}, {"outputtokencount", keyUsageOutput}, {"reasoning_tokens", keyUsageThinking}},
	17: {{"completion_tokens", keyUsageOutput}, {"reasoning_content", keyThinkingText}},
	18: {{"thoughtstokencount", keyUsageThinking}},
	20: {{"candidatestokencount", keyUsageOutput}},
	23: {{"reasoning_output_tokens", keyUsageThinking}},
}

func classifyKey(key string) keyKind {
	if len(key) < len(keysByLen) {
		for _, k := range keysByLen[len(key)] {
			if k.name[0] == key[0]|0x20 && strings.EqualFold(k.name, key) {
				return k.kind
			}
		}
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
	span
	thinking bool
}

// found is what one JSON value contributed besides its fragments.
type found struct {
	Usage
	fragment, fragmentThinking bool
}

func (f *found) merge(o found) {
	f.Output = max(f.Output, o.Output)
	f.Thinking = max(f.Thinking, o.Thinking)
	f.Total = max(f.Total, o.Total)
	f.fragment = f.fragment || o.fragment
	f.fragmentThinking = f.fragmentThinking || o.fragmentThinking
}

// jsonScanner walks one line in place. The first fragments live in the scanner
// itself rather than behind a slice of it, which would put every scanner on
// the heap.
type jsonScanner struct {
	b     []byte
	pos   int
	n     int // fragments held
	first [8]fragment
	more  []fragment
}

func (s *jsonScanner) add(text span, thinking bool) {
	if text.start == text.end {
		return
	}
	f := fragment{text, thinking}
	if s.n < len(s.first) {
		s.first[s.n] = f
	} else {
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
			last = f.span
			count++
			size += f.end - f.start + 1
		}
	}
	if count < 2 {
		return s.decode(last)
	}
	var b strings.Builder
	b.Grow(size)
	for i := range s.n {
		if f := s.frag(i); f.thinking == thinking {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			s.decodeTo(&b, f.span)
		}
	}
	return b.String()
}

// Parse reads one line of an agent's JSON stream. ok is false when the line is
// not one JSON object, which is how a caller knows to treat it as plain text.
//
// This runs once per output line, so the line is scanned in place: only
// recognized text and thinking values allocate strings.
func Parse(line []byte) (Event, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return Event{}, false
	}
	s := jsonScanner{b: line}
	got, ok := s.object(0, false)
	if !ok || s.pos != len(line) {
		return Event{}, false
	}
	ev := Event{
		Text:             s.join(false),
		Thinking:         s.join(true),
		Usage:            got.Usage,
		Fragment:         got.fragment,
		FragmentThinking: got.fragmentThinking,
	}
	if !ev.Fragment {
		ev.Text = strings.TrimRight(ev.Text, "\n")
	}
	if !ev.FragmentThinking {
		ev.Thinking = strings.TrimRight(ev.Thinking, "\n")
	}
	return ev, true
}

// next skips whitespace and returns the byte at pos without consuming it. It
// returns 0, which no JSON token starts with, at the end of the line.
func (s *jsonScanner) next() byte {
	if s.pos < len(s.b) && s.b[s.pos] > ' ' {
		return s.b[s.pos]
	}
	return s.nextAfterSpace()
}

func (s *jsonScanner) nextAfterSpace() byte {
	for ; s.pos < len(s.b); s.pos++ {
		switch c := s.b[s.pos]; c {
		case ' ', '\t', '\r', '\n':
		default:
			return c
		}
	}
	return 0
}

// value reads one value and what the recognized keys inside it contribute.
// Past maxDepth it is only checked.
func (s *jsonScanner) value(depth int, inThinking bool) (found, bool) {
	c := s.next()
	switch {
	case c != '{' && c != '[':
		return found{}, s.skipScalar()
	case depth > maxDepth:
		return found{}, s.skipValue()
	case c == '{':
		return s.object(depth, inThinking)
	}
	s.pos++
	var out found
	if s.next() == ']' {
		s.pos++
		return out, true
	}
	for {
		in, ok := s.value(depth+1, inThinking)
		if !ok {
			return found{}, false
		}
		out.merge(in)
		switch s.next() {
		case ',':
			s.pos++
		case ']':
			s.pos++
			return out, true
		default:
			return found{}, false
		}
	}
}

// object reads the object whose brace is at pos. What its fields are is known
// only at its end, since type, kind, and role may follow the text they
// describe, so its fragments are dropped or reclassified there.
func (s *jsonScanner) object(depth int, inThinking bool) (found, bool) {
	var out found
	s.pos++
	if s.next() == '}' {
		s.pos++
		return out, true
	}
	start := s.n
	var typ, kind, role string
	hasText := false // a text key directly in this object holds a string
	for {
		key, ok := s.key()
		if !ok {
			return found{}, false
		}
		switch c := s.next(); {
		case c == '"':
			val, ok := s.str()
			if !ok {
				return found{}, false
			}
			switch key {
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
			num, ok := s.number()
			if !ok {
				return found{}, false
			}
			switch key {
			case keyUsageOutput:
				out.Output = max(out.Output, parseCounter(num))
			case keyUsageThinking, keyThinking:
				out.Thinking = max(out.Thinking, parseCounter(num))
			case keyUsageTotal:
				out.Total = max(out.Total, parseCounter(num))
			}
		default:
			in, ok := s.value(depth+1, inThinking)
			if !ok {
				return found{}, false
			}
			out.merge(in)
		}
		switch s.next() {
		case ',':
			s.pos++
			continue
		case '}':
			s.pos++
		default:
			return found{}, false
		}

		if isStatusRecord(role, typ, kind) {
			s.n = start
			return found{}, true
		}
		thinking := inThinking || namesThinking(typ) || namesThinking(kind)
		if thinking {
			// All this object contributed is reasoning, so none of it is a piece
			// of a visible line, whatever a nested object called itself.
			for i := start; i < s.n; i++ {
				s.frag(i).thinking = true
			}
			out.fragment = false
		}
		if hasText && strings.HasSuffix(kind, "_delta") {
			if thinking {
				out.fragmentThinking = true
			} else {
				out.fragment = true
			}
		}
		return out, true
	}
}

// namesThinking reports whether a lowered type or kind names a reasoning
// stream.
func namesThinking(s string) bool {
	return strings.Contains(s, "thinking") || strings.Contains(s, "reasoning")
}

// isStatusRecord names the records that report what happened rather than
// repeat what the model said: a user turn, a tool call and its result (a kind starting
// with tool_, and the tool update that re-sends the call's input or the tool's
// output, both carrying file contents under an ordinary text key), and the
// session update that summarizes a step by repeating the text the deltas
// already delivered. None of them contributes text or usage.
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

// key consumes an object key and its colon.
func (s *jsonScanner) key() (keyKind, bool) {
	s.next()
	k, ok := s.str()
	if !ok || s.next() != ':' {
		return keyOther, false
	}
	s.pos++
	if k.esc || k.nonASCII {
		return classifyKey(s.lower(k)), true
	}
	raw := s.b[k.start:k.end]
	return classifyKey(unsafe.String(unsafe.SliceData(raw), len(raw))), true
}

// str consumes the string literal at pos, checking its escapes.
func (s *jsonScanner) str() (span, bool) {
	b, pos := s.b, s.pos
	if pos >= len(b) || b[pos] != '"' {
		return span{}, false
	}
	pos++
	v := span{start: pos}
	for {
		for pos+8 <= len(b) {
			const lo, hi = 0x0101010101010101, 0x8080808080808080
			w := binary.LittleEndian.Uint64(b[pos:])
			quote, slash := w^lo*'"', w^lo*'\\'
			// The high bit of each byte that is non-ASCII, a control, a quote, or
			// a backslash. Borrows can set it wrongly only above the first one.
			if mask := (w | (w - lo*0x20) | (quote-lo)&^quote | (slash-lo)&^slash) & hi; mask != 0 {
				pos += bits.TrailingZeros64(mask) >> 3
				break
			}
			pos += 8
		}
		if pos >= len(b) {
			return span{}, false
		}
		switch c := b[pos]; {
		case c == '"':
			v.end = pos
			s.pos = pos + 1
			return v, true
		case c == '\\':
			v.esc = true
			if pos++; pos >= len(b) {
				return span{}, false
			}
			switch b[pos] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
			case 'u':
				if pos+4 >= len(b) || hex4(b[pos+1:]) < 0 {
					return span{}, false
				}
				pos += 4
			default:
				return span{}, false
			}
		case c < ' ':
			return span{}, false
		case c >= utf8.RuneSelf:
			v.nonASCII = true
			for pos+1 < len(b) && b[pos+1] >= utf8.RuneSelf {
				pos++
			}
		}
		pos++
	}
}

// hex4 reads the four hex digits b starts with, or returns a negative rune
// when one of them is not a digit.
func hex4(b []byte) rune {
	return hexVal(b[0])<<12 | hexVal(b[1])<<8 | hexVal(b[2])<<4 | hexVal(b[3])
}

func hexVal(c byte) rune {
	switch {
	case '0' <= c && c <= '9':
		return rune(c - '0')
	case 'a' <= c && c <= 'f':
		return rune(c - 'a' + 10)
	case 'A' <= c && c <= 'F':
		return rune(c - 'A' + 10)
	}
	return -1
}

func (s *jsonScanner) decode(v span) string {
	raw := s.b[v.start:v.end]
	if !v.esc && (!v.nonASCII || utf8.Valid(raw)) {
		return string(raw)
	}
	var b strings.Builder
	b.Grow(len(raw))
	s.decodeTo(&b, v)
	return b.String()
}

// decodeTo writes the characters v stands for. As in encoding/json, each byte
// that is not UTF-8 and each unpaired surrogate becomes U+FFFD.
func (s *jsonScanner) decodeTo(b *strings.Builder, v span) {
	raw := s.b[v.start:v.end]
	for {
		plain := raw
		if v.esc {
			if i := bytes.IndexByte(raw, '\\'); i >= 0 {
				plain = raw[:i]
			}
		}
		if !v.nonASCII || utf8.Valid(plain) {
			b.Write(plain)
		} else {
			for _, r := range string(plain) {
				b.WriteRune(r)
			}
		}
		if raw = raw[len(plain):]; len(raw) == 0 {
			return
		}
		c := raw[1]
		raw = raw[2:]
		switch c {
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'u':
			r := hex4(raw)
			raw = raw[4:]
			if utf16.IsSurrogate(r) && len(raw) >= 6 && raw[0] == '\\' && raw[1] == 'u' {
				if pair := utf16.DecodeRune(r, hex4(raw[2:])); pair != utf8.RuneError {
					r, raw = pair, raw[6:]
				}
			}
			b.WriteRune(r)
		default: // a quote, a backslash, or a slash
			b.WriteByte(c)
		}
	}
}

// accept consumes the byte at pos when it is c.
func (s *jsonScanner) accept(c byte) bool {
	if s.pos < len(s.b) && s.b[s.pos] == c {
		s.pos++
		return true
	}
	return false
}

// digits consumes the digits at pos and reports whether there was one.
func (s *jsonScanner) digits() bool {
	start := s.pos
	for s.pos < len(s.b) && s.b[s.pos]-'0' <= 9 {
		s.pos++
	}
	return s.pos > start
}

// number consumes the number at pos and returns its text.
func (s *jsonScanner) number() ([]byte, bool) {
	start := s.pos
	s.accept('-')
	if !s.accept('0') && !s.digits() {
		return nil, false
	}
	if s.accept('.') && !s.digits() {
		return nil, false
	}
	if s.accept('e') || s.accept('E') {
		if !s.accept('+') {
			s.accept('-')
		}
		if !s.digits() {
			return nil, false
		}
	}
	return s.b[start:s.pos], true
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
		if c-'0' > 9 { // a sign, a fraction, or an exponent
			f, err := strconv.ParseFloat(string(num), 64)
			if err != nil || f < 1 || f > float64(maxPlausible) || f != math.Trunc(f) {
				return 0
			}
			n = int64(f)
			break
		}
		n = min(n*10+int64(c-'0'), maxPlausible+1)
	}
	if n > maxPlausible || int64(int(n)) != n {
		return 0
	}
	return int(n)
}

// skipScalar consumes a string, a number, or a literal.
func (s *jsonScanner) skipScalar() bool {
	var word string
	switch s.next() {
	case '"':
		_, ok := s.str()
		return ok
	case 't':
		word = "true"
	case 'f':
		word = "false"
	case 'n':
		word = "null"
	default:
		_, ok := s.number()
		return ok
	}
	if len(s.b)-s.pos < len(word) || string(s.b[s.pos:s.pos+len(word)]) != word {
		return false
	}
	s.pos += len(word)
	return true
}

// skipValue consumes one value, checking it. It keeps its own stack of the
// closers it still expects, so a payload of any depth cannot overflow the
// goroutine's.
func (s *jsonScanner) skipValue() bool {
	var buf [32]byte
	closers := buf[:0]
	for {
		switch s.next() {
		case '{':
			s.pos++
			if s.next() != '}' {
				if _, ok := s.key(); !ok {
					return false
				}
				closers = append(closers, '}')
				continue
			}
			s.pos++
		case '[':
			s.pos++
			if s.next() != ']' {
				closers = append(closers, ']')
				continue
			}
			s.pos++
		default:
			if !s.skipScalar() {
				return false
			}
		}
		// A value ended: close what it was the last of, up to the next comma.
		for {
			if len(closers) == 0 {
				return true
			}
			closer := closers[len(closers)-1]
			c := s.next()
			s.pos++
			if c == closer {
				closers = closers[:len(closers)-1]
				continue
			}
			if c != ',' {
				return false
			}
			if closer == '}' {
				if _, ok := s.key(); !ok {
					return false
				}
			}
			break
		}
	}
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
			lines = string(h.pending) + lines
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
// once before the decoder read it. The string view is borrowed only for the
// call, which copies what it keeps into the returned Event's strings, so the
// caller may reuse or drop its line immediately.
func (d *Decoder) ParseString(line string) (Event, bool) {
	return d.Parse(unsafe.Slice(unsafe.StringData(line), len(line)))
}

// Parse reads one record. ok is false when the line is not JSON at all, which
// is how a caller knows to treat it as plain text.
func (d *Decoder) Parse(line []byte) (Event, bool) {
	ev, ok := Parse(line)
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
