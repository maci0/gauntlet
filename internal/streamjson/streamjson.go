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
	"unicode"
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

// Keys recognized as token counters, mapped onto the fields above. These are
// the names used by the Anthropic, OpenAI, and Gemini shaped APIs, which every
// supported agent's output follows in one dialect or another. "output" among
// the output keys matches an agent that reports a bare `output` count; a
// string value under any counter key is not a count (see extractObject).
func outputKey(k string) bool {
	switch k {
	case "output_tokens", "outputtokens", "completion_tokens", "completiontokens",
		"candidatestokencount", "output", "outputtokencount":
		return true
	}
	return false
}

func thinkingKey(k string) bool {
	switch k {
	case "thinking_tokens", "thinkingtokens", "reasoning_tokens", "reasoning_output_tokens",
		"thoughtstokencount", "reasoningtokens", "reasoning", "thinking":
		return true
	}
	return false
}

func totalKey(k string) bool {
	switch k {
	case "total_tokens", "totaltokens", "totaltokencount":
		return true
	}
	return false
}

// textKey reports whether a string value under k is visible assistant text.
func textKey(k string) bool {
	switch k {
	case "text", "content", "delta", "message":
		return true
	}
	return false
}

// containsThinkingWord reports whether s names a reasoning stream:
// 'thinking' or 'reasoning', already lower-cased by lowerKey. Both words end
// with 'g' (and contain no earlier 'g'), so scanning from index 7 for 'g'
// rejects short and non-matching strings without calling strings.Index.
func containsThinkingWord(s string) bool {
	if len(s) < 8 {
		return false
	}
	for i := 7; i < len(s); i++ {
		if s[i] == 'g' {
			if s[i-7:i+1] == "thinking" || (i >= 8 && s[i-8:i+1] == "reasoning") {
				return true
			}
		}
	}
	return false
}

// thinkingTextKey reports whether a string value under k is reasoning output.
func thinkingTextKey(k string) bool {
	switch k {
	case "thinking", "reasoning", "thought", "reasoning_content":
		return true
	}
	return false
}

// keyKind classifies a JSON object key without allocating a Go string on the
// common ASCII path.
type keyKind uint8

const (
	keyOther keyKind = iota
	keyType
	keyKindField
	keyRole
	keyText
	keyThinkingText
	keyThinkingBoth // "thinking" or "reasoning": string -> thinking text, number -> thinking usage
	keyUsageOutput
	keyUsageThinking
	keyUsageTotal
)

// validLongKeyLenMask marks the lengths >= 11 recognized by classifyLowerKey:
// 11, 12, 13, 14, 15, 16, 17, 18, 20, 23.
const validLongKeyLenMask uint32 = 1<<11 | 1<<12 | 1<<13 | 1<<14 | 1<<15 | 1<<16 | 1<<17 | 1<<18 |
	1<<20 | 1<<23

const (
	key4Type = uint32('t') | uint32('y')<<8 | uint32('p')<<16 | uint32('e')<<24
	key4Kind = uint32('k') | uint32('i')<<8 | uint32('n')<<16 | uint32('d')<<24
	key4Role = uint32('r') | uint32('o')<<8 | uint32('l')<<16 | uint32('e')<<24
	key4Text = uint32('t') | uint32('e')<<8 | uint32('x')<<16 | uint32('t')<<24
	key4Delt = uint32('d') | uint32('e')<<8 | uint32('l')<<16 | uint32('t')<<24
	key4Outp = uint32('o') | uint32('u')<<8 | uint32('t')<<16 | uint32('p')<<24
	key2Ut   = uint16('u') | uint16('t')<<8
	key4Cont = uint32('c') | uint32('o')<<8 | uint32('n')<<16 | uint32('t')<<24
	key4Tent = uint32('t') | uint32('e')<<8 | uint32('n')<<16 | uint32('t')<<24
	key4Mess = uint32('m') | uint32('e')<<8 | uint32('s')<<16 | uint32('s')<<24
	key4Sage = uint32('s') | uint32('a')<<8 | uint32('g')<<16 | uint32('e')<<24
	key4Thou = uint32('t') | uint32('h')<<8 | uint32('o')<<16 | uint32('u')<<24
	key4Ught = uint32('u') | uint32('g')<<8 | uint32('h')<<16 | uint32('t')<<24

	key8Thinking = uint64('t') | uint64('h')<<8 | uint64('i')<<16 | uint64('n')<<24 |
		uint64('k')<<32 | uint64('i')<<40 | uint64('n')<<48 | uint64('g')<<56
	key8Reasonin = uint64('r') | uint64('e')<<8 | uint64('a')<<16 | uint64('s')<<24 |
		uint64('o')<<32 | uint64('n')<<40 | uint64('i')<<48 | uint64('n')<<56
)

func classifyKeyBytes(raw []byte) keyKind {
	n := len(raw)
	switch n {
	case 4:
		switch binary.LittleEndian.Uint32(raw) | 0x20202020 {
		case key4Type:
			return keyType
		case key4Kind:
			return keyKindField
		case key4Role:
			return keyRole
		case key4Text:
			return keyText
		}
		return keyOther
	case 5:
		if binary.LittleEndian.Uint32(raw)|0x20202020 == key4Delt && raw[4]|0x20 == 'a' {
			return keyText
		}
		return keyOther
	case 6:
		if binary.LittleEndian.Uint32(raw)|0x20202020 == key4Outp && binary.LittleEndian.Uint16(raw[4:])|0x2020 == key2Ut {
			return keyUsageOutput
		}
		return keyOther
	case 7:
		lo4 := binary.LittleEndian.Uint32(raw) | 0x20202020
		hi4 := binary.LittleEndian.Uint32(raw[3:]) | 0x20202020
		switch lo4 {
		case key4Cont:
			if hi4 == key4Tent {
				return keyText
			}
		case key4Mess:
			if hi4 == key4Sage {
				return keyText
			}
		case key4Thou:
			if hi4 == key4Ught {
				return keyThinkingText
			}
		}
		return keyOther
	case 8:
		if binary.LittleEndian.Uint64(raw)|0x2020202020202020 == key8Thinking {
			return keyThinkingBoth
		}
		return keyOther
	case 9:
		if binary.LittleEndian.Uint64(raw)|0x2020202020202020 == key8Reasonin && raw[8]|0x20 == 'g' {
			return keyThinkingBoth
		}
		return keyOther
	}
	if n > 23 || validLongKeyLenMask&(1<<uint(n)) == 0 {
		return keyOther
	}
	switch n {
	case 11:
		if eqFoldBytesASCII(raw, "totaltokens") {
			return keyUsageTotal
		}
	case 12:
		switch raw[0] | 0x20 {
		case 'o':
			if eqFoldBytesASCII(raw, "outputtokens") {
				return keyUsageOutput
			}
		case 't':
			if eqFoldBytesASCII(raw, "total_tokens") {
				return keyUsageTotal
			}
		}
	case 13:
		if eqFoldBytesASCII(raw, "output_tokens") {
			return keyUsageOutput
		}
	case 14:
		if eqFoldBytesASCII(raw, "thinkingtokens") {
			return keyUsageThinking
		}
	case 15:
		switch raw[0] | 0x20 {
		case 't':
			if eqFoldBytesASCII(raw, "thinking_tokens") {
				return keyUsageThinking
			}
			if eqFoldBytesASCII(raw, "totaltokencount") {
				return keyUsageTotal
			}
		case 'r':
			if eqFoldBytesASCII(raw, "reasoningtokens") {
				return keyUsageThinking
			}
		}
	case 16:
		switch raw[0] | 0x20 {
		case 'c':
			if eqFoldBytesASCII(raw, "completiontokens") {
				return keyUsageOutput
			}
		case 'o':
			if eqFoldBytesASCII(raw, "outputtokencount") {
				return keyUsageOutput
			}
		case 'r':
			if eqFoldBytesASCII(raw, "reasoning_tokens") {
				return keyUsageThinking
			}
		}
	case 17:
		switch raw[0] | 0x20 {
		case 'c':
			if eqFoldBytesASCII(raw, "completion_tokens") {
				return keyUsageOutput
			}
		case 'r':
			if eqFoldBytesASCII(raw, "reasoning_content") {
				return keyThinkingText
			}
		}
	case 18:
		if eqFoldBytesASCII(raw, "thoughtstokencount") {
			return keyUsageThinking
		}
	case 20:
		if eqFoldBytesASCII(raw, "candidatestokencount") {
			return keyUsageOutput
		}
	case 23:
		if eqFoldBytesASCII(raw, "reasoning_output_tokens") {
			return keyUsageThinking
		}
	}
	return keyOther
}

func eqFoldBytesASCII(raw []byte, lower string) bool {
	if len(raw) != len(lower) {
		return false
	}
	for i := range len(lower) {
		c := raw[i]
		if c == lower[i] {
			continue
		}
		if c >= 'A' && c <= 'Z' && c+('a'-'A') == lower[i] {
			continue
		}
		return false
	}
	return true
}

func classifyLowerKey(k string) keyKind {
	switch k {
	case "type":
		return keyType
	case "kind":
		return keyKindField
	case "role":
		return keyRole
	case "text", "content", "delta", "message":
		return keyText
	case "thought", "reasoning_content":
		return keyThinkingText
	case "thinking", "reasoning":
		return keyThinkingBoth
	case "output_tokens", "outputtokens", "completion_tokens", "completiontokens",
		"candidatestokencount", "output", "outputtokencount":
		return keyUsageOutput
	case "thinking_tokens", "thinkingtokens", "reasoning_tokens", "reasoning_output_tokens",
		"thoughtstokencount", "reasoningtokens":
		return keyUsageThinking
	case "total_tokens", "totaltokens", "totaltokencount":
		return keyUsageTotal
	}
	return keyOther
}

// maxDepth bounds the walk. Agent envelopes nest a few levels; anything deeper
// is a tool result payload, whose contents are not this package's business.
const maxDepth = 8

type textFrag struct {
	start       int
	end         int
	hasEsc      bool
	hasNonASCII bool
	thinking    bool
}

type scanMeta struct {
	usage            Usage
	fragment         bool
	fragmentThinking bool
}

type jsonScanner struct {
	b          []byte
	pos        int
	fragBuf    [8]textFrag
	fragLen    int
	extraFrags []textFrag
}

func (s *jsonScanner) numFrags() int {
	return s.fragLen + len(s.extraFrags)
}

func (s *jsonScanner) addFrag(f textFrag) {
	if s.fragLen < len(s.fragBuf) {
		s.fragBuf[s.fragLen] = f
		s.fragLen++
		return
	}
	s.extraFrags = append(s.extraFrags, f)
}

func (s *jsonScanner) truncateFrags(n int) {
	if n <= s.fragLen {
		s.fragLen = n
		s.extraFrags = s.extraFrags[:0]
		return
	}
	s.extraFrags = s.extraFrags[:n-s.fragLen]
}

func (s *jsonScanner) markThinkingFrom(start int) {
	for i := start; i < s.fragLen; i++ {
		s.fragBuf[i].thinking = true
	}
	if len(s.extraFrags) > 0 {
		exStart := max(0, start-s.fragLen)
		for i := exStart; i < len(s.extraFrags); i++ {
			s.extraFrags[i].thinking = true
		}
	}
}

func (s *jsonScanner) decodeFrag(f textFrag) string {
	return decodeString(s.b[f.start:f.end], f.hasEsc, f.hasNonASCII)
}

func (s *jsonScanner) writeFrag(b *strings.Builder, f textFrag) {
	writeDecodedString(b, s.b[f.start:f.end], f.hasEsc, f.hasNonASCII)
}

func (s *jsonScanner) joinFragments() (text, thinking string) {
	var textCount, thinkCount int
	var textTotal, thinkTotal int
	var textSingle, thinkSingle textFrag
	visit := func(f textFrag) {
		n := f.end - f.start
		if f.thinking {
			if thinkCount == 0 {
				thinkSingle = f
			}
			thinkTotal += n
			thinkCount++
		} else {
			if textCount == 0 {
				textSingle = f
			}
			textTotal += n
			textCount++
		}
	}
	for i := range s.fragLen {
		visit(s.fragBuf[i])
	}
	for _, f := range s.extraFrags {
		visit(f)
	}
	if textCount == 1 {
		text = s.decodeFrag(textSingle)
	} else if textCount > 1 {
		var b strings.Builder
		b.Grow(textTotal + textCount - 1)
		wrote := false
		for i := range s.fragLen {
			f := s.fragBuf[i]
			if f.thinking {
				continue
			}
			if wrote {
				b.WriteByte('\n')
			}
			s.writeFrag(&b, f)
			wrote = true
		}
		for _, f := range s.extraFrags {
			if f.thinking {
				continue
			}
			if wrote {
				b.WriteByte('\n')
			}
			s.writeFrag(&b, f)
			wrote = true
		}
		text = b.String()
	}
	if thinkCount == 1 {
		thinking = s.decodeFrag(thinkSingle)
	} else if thinkCount > 1 {
		var b strings.Builder
		b.Grow(thinkTotal + thinkCount - 1)
		wrote := false
		for i := range s.fragLen {
			f := s.fragBuf[i]
			if !f.thinking {
				continue
			}
			if wrote {
				b.WriteByte('\n')
			}
			s.writeFrag(&b, f)
			wrote = true
		}
		for _, f := range s.extraFrags {
			if !f.thinking {
				continue
			}
			if wrote {
				b.WriteByte('\n')
			}
			s.writeFrag(&b, f)
			wrote = true
		}
		thinking = b.String()
	}
	return text, thinking
}

// Parse reads one line of an agent's JSON stream. ok is false when the line is
// not JSON at all, which is how a caller knows to treat it as plain text.
//
// This runs once per output line, so nothing here copies the line: TrimSpace
// slices it, and the scanner walks that slice in place. Only recognized text
// and thinking values allocate strings.
func Parse(line []byte) (Event, bool) {
	trimmed := line
	if len(trimmed) == 0 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		trimmed = bytes.TrimSpace(line)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return Event{}, false
		}
	}
	s := jsonScanner{b: trimmed}
	meta, ok := s.extractObject(0, false)
	if !ok {
		return Event{}, false
	}
	// Trailing bytes after the root object mean the line is not one JSON
	// document, matching json.Unmarshal.
	if s.pos != len(s.b) {
		s.skipWS()
		if s.pos != len(s.b) {
			return Event{}, false
		}
	}
	var text, thinking string
	if s.fragLen == 1 && len(s.extraFrags) == 0 {
		if s.fragBuf[0].thinking {
			thinking = s.decodeFrag(s.fragBuf[0])
		} else {
			text = s.decodeFrag(s.fragBuf[0])
		}
	} else if s.fragLen > 0 {
		text, thinking = s.joinFragments()
	}
	ev := Event{
		Text:             text,
		Thinking:         thinking,
		Usage:            meta.usage,
		Fragment:         meta.fragment,
		FragmentThinking: meta.fragmentThinking,
	}
	if !ev.Fragment && len(ev.Text) > 0 && ev.Text[len(ev.Text)-1] == '\n' {
		ev.Text = strings.TrimRight(ev.Text, "\n")
	}
	if !ev.FragmentThinking && len(ev.Thinking) > 0 && ev.Thinking[len(ev.Thinking)-1] == '\n' {
		ev.Thinking = strings.TrimRight(ev.Thinking, "\n")
	}
	return ev, true
}

func (s *jsonScanner) skipWS() {
	b := s.b
	pos := s.pos
	if pos < len(b) && b[pos] > ' ' {
		return
	}
	for pos < len(b) {
		switch b[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			s.pos = pos
			return
		}
	}
	s.pos = pos
}

func (s *jsonScanner) extractValue(depth int, inThinking bool) (scanMeta, bool) {
	if depth > maxDepth {
		return scanMeta{}, s.skipValue()
	}
	if s.pos < len(s.b) && s.b[s.pos] <= ' ' {
		s.skipWS()
	}
	if s.pos >= len(s.b) {
		return scanMeta{}, false
	}
	switch s.b[s.pos] {
	case '{':
		return s.extractObject(depth, inThinking)
	case '[':
		return s.extractArray(depth, inThinking)
	case '"':
		return scanMeta{}, s.skipString()
	case 't':
		if s.pos+4 > len(s.b) || string(s.b[s.pos:s.pos+4]) != "true" {
			return scanMeta{}, false
		}
		s.pos += 4
		return scanMeta{}, true
	case 'f':
		if s.pos+5 > len(s.b) || string(s.b[s.pos:s.pos+5]) != "false" {
			return scanMeta{}, false
		}
		s.pos += 5
		return scanMeta{}, true
	case 'n':
		if s.pos+4 > len(s.b) || string(s.b[s.pos:s.pos+4]) != "null" {
			return scanMeta{}, false
		}
		s.pos += 4
		return scanMeta{}, true
	default:
		_, ok := s.scanNumber()
		return scanMeta{}, ok
	}
}

func (s *jsonScanner) extractArray(depth int, inThinking bool) (scanMeta, bool) {
	s.pos++ // consume '['
	if s.pos < len(s.b) && s.b[s.pos] <= ' ' {
		s.skipWS()
	}
	if s.pos >= len(s.b) {
		return scanMeta{}, false
	}
	if s.b[s.pos] == ']' {
		s.pos++
		return scanMeta{}, true
	}
	var out scanMeta
	for {
		sub, ok := s.extractValue(depth+1, inThinking)
		if !ok {
			return scanMeta{}, false
		}
		out.fragment = out.fragment || sub.fragment
		out.fragmentThinking = out.fragmentThinking || sub.fragmentThinking
		out.usage.Output = max(out.usage.Output, sub.usage.Output)
		out.usage.Thinking = max(out.usage.Thinking, sub.usage.Thinking)
		out.usage.Total = max(out.usage.Total, sub.usage.Total)
		if s.pos >= len(s.b) {
			return scanMeta{}, false
		}
		c := s.b[s.pos]
		if c <= ' ' {
			s.skipWS()
			if s.pos >= len(s.b) {
				return scanMeta{}, false
			}
			c = s.b[s.pos]
		}
		switch c {
		case ',':
			s.pos++
		case ']':
			s.pos++
			return out, true
		default:
			return scanMeta{}, false
		}
	}
}

func (s *jsonScanner) extractObject(depth int, inThinking bool) (scanMeta, bool) {
	b := s.b
	s.pos++ // consume '{'
	if s.pos < len(b) && b[s.pos] <= ' ' {
		s.skipWS()
	}
	if s.pos >= len(b) {
		return scanMeta{}, false
	}
	if b[s.pos] == '}' {
		s.pos++
		return scanMeta{}, true
	}

	fragStart := s.numFrags()
	var typeStr, kindStr, role string
	var local scanMeta
	hasDirectText := false
	metaNonASCII := false

	for {
		rawKey, hasEsc, hasNonASCII, ok := s.scanStringRaw()
		if !ok {
			return scanMeta{}, false
		}
		var kk keyKind
		if !hasEsc && !hasNonASCII {
			kk = classifyKeyBytes(rawKey)
		} else {
			kk = classifyLowerKey(lowerKey(decodeString(rawKey, hasEsc, hasNonASCII)))
		}
		if s.pos < len(b) && b[s.pos] == ':' {
			s.pos++
		} else {
			s.skipWS()
			if s.pos >= len(b) || b[s.pos] != ':' {
				return scanMeta{}, false
			}
			s.pos++
		}
		if s.pos >= len(b) {
			return scanMeta{}, false
		}
		c := b[s.pos]
		if c <= ' ' {
			s.skipWS()
			if s.pos >= len(b) {
				return scanMeta{}, false
			}
			c = b[s.pos]
		}

		switch c {
		case '{', '[':
			if depth+1 > maxDepth {
				if !s.skipValue() {
					return scanMeta{}, false
				}
			} else {
				var nested scanMeta
				var nok bool
				if c == '{' {
					nested, nok = s.extractObject(depth+1, inThinking)
				} else {
					nested, nok = s.extractArray(depth+1, inThinking)
				}
				if !nok {
					return scanMeta{}, false
				}
				local.fragment = local.fragment || nested.fragment
				local.fragmentThinking = local.fragmentThinking || nested.fragmentThinking
				local.usage.Output = max(local.usage.Output, nested.usage.Output)
				local.usage.Thinking = max(local.usage.Thinking, nested.usage.Thinking)
				local.usage.Total = max(local.usage.Total, nested.usage.Total)
			}
		case '"':
			rawVal, vEsc, vNonASCII, vok := s.scanStringRaw()
			if !vok {
				return scanMeta{}, false
			}
			if kk != keyOther {
				switch kk {
				case keyType:
					typeStr = lowerTemp(rawVal, vEsc, vNonASCII)
					if vEsc || vNonASCII {
						metaNonASCII = true
					}
				case keyKindField:
					kindStr = lowerTemp(rawVal, vEsc, vNonASCII)
					if vEsc || vNonASCII {
						metaNonASCII = true
					}
				case keyRole:
					role = lowerTemp(rawVal, vEsc, vNonASCII)
					if vEsc || vNonASCII {
						metaNonASCII = true
					}
				case keyText:
					hasDirectText = true
					if len(rawVal) > 0 {
						end := s.pos - 1
						s.addFrag(textFrag{
							start:       end - len(rawVal),
							end:         end,
							hasEsc:      vEsc,
							hasNonASCII: vNonASCII,
							thinking:    inThinking,
						})
					}
				case keyThinkingText, keyThinkingBoth:
					if len(rawVal) > 0 {
						end := s.pos - 1
						s.addFrag(textFrag{
							start:       end - len(rawVal),
							end:         end,
							hasEsc:      vEsc,
							hasNonASCII: vNonASCII,
							thinking:    true,
						})
					}
				}
			}
		case 't':
			if s.pos+4 > len(b) || string(b[s.pos:s.pos+4]) != "true" {
				return scanMeta{}, false
			}
			s.pos += 4
		case 'f':
			if s.pos+5 > len(b) || string(b[s.pos:s.pos+5]) != "false" {
				return scanMeta{}, false
			}
			s.pos += 5
		case 'n':
			if s.pos+4 > len(b) || string(b[s.pos:s.pos+4]) != "null" {
				return scanMeta{}, false
			}
			s.pos += 4
		default:
			numRaw, nok := s.scanNumber()
			if !nok {
				return scanMeta{}, false
			}
			if kk != keyOther {
				switch kk {
				case keyUsageOutput:
					if n, ok := parseCounter(numRaw); ok {
						local.usage.Output = max(local.usage.Output, n)
					}
				case keyUsageThinking, keyThinkingBoth:
					if n, ok := parseCounter(numRaw); ok {
						local.usage.Thinking = max(local.usage.Thinking, n)
					}
				case keyUsageTotal:
					if n, ok := parseCounter(numRaw); ok {
						local.usage.Total = max(local.usage.Total, n)
					}
				}
			}
		}

		if s.pos >= len(b) {
			return scanMeta{}, false
		}
		c = b[s.pos]
		if c <= ' ' {
			s.skipWS()
			if s.pos >= len(b) {
				return scanMeta{}, false
			}
			c = b[s.pos]
		}
		switch c {
		case ',':
			s.pos++
			if s.pos < len(b) && b[s.pos] <= ' ' {
				s.skipWS()
			}
		case '}':
			s.pos++
			if role != "" || typeStr != "" || kindStr != "" {
				if metaNonASCII {
					if loweredStatus(role, typeStr, kindStr) {
						s.truncateFrags(fragStart)
						return scanMeta{}, true
					}
				} else if loweredStatusASCII(role, typeStr, kindStr) {
					s.truncateFrags(fragStart)
					return scanMeta{}, true
				}
				thinkingHere := inThinking || containsThinkingWord(typeStr) || containsThinkingWord(kindStr)
				if thinkingHere && !inThinking {
					s.markThinkingFrom(fragStart)
				}
				if hasDirectText && len(kindStr) >= 6 && kindStr[len(kindStr)-6:] == "_delta" {
					if thinkingHere {
						local.fragmentThinking = true
					} else {
						local.fragment = true
					}
				}
				if thinkingHere {
					// All this object contributed is reasoning, so none of it is a piece
					// of a visible line, whatever a nested object called itself.
					local.fragment = false
				}
			} else if inThinking {
				local.fragment = false
			}
			return local, true
		default:
			return scanMeta{}, false
		}
	}
}

// lowerTemp returns the lowered value of a scanned JSON string for temporary
// use inside extractObject (type, kind, role). Already-lowercase unescaped
// ASCII values borrow raw with zero heap allocations.
func lowerTemp(raw []byte, hasEsc, hasNonASCII bool) string {
	if hasEsc || hasNonASCII {
		return lowerTempSlow(raw, hasEsc, hasNonASCII)
	}
	if len(raw) == 0 {
		return ""
	}
	for _, c := range raw {
		if c-'A' <= 'Z'-'A' {
			return lowerTempSlow(raw, false, false)
		}
	}
	return unsafe.String(unsafe.SliceData(raw), len(raw))
}

func lowerTempSlow(raw []byte, hasEsc, hasNonASCII bool) string {
	if !hasEsc && !hasNonASCII {
		return lowerKey(string(raw))
	}
	return lowerKey(decodeString(raw, hasEsc, hasNonASCII))
}

func isHex(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

func hexVal(c byte) rune {
	switch {
	case '0' <= c && c <= '9':
		return rune(c - '0')
	case 'a' <= c && c <= 'f':
		return rune(c - 'a' + 10)
	default:
		return rune(c - 'A' + 10)
	}
}

func parseHex4(b []byte) rune {
	return hexVal(b[0])<<12 | hexVal(b[1])<<8 | hexVal(b[2])<<4 | hexVal(b[3])
}

// jsonStrTbl classifies bytes inside a JSON string so printable ASCII other
// than '"' and '\\' advances in a single table check.
var jsonStrTbl = func() [256]uint8 {
	var t [256]uint8
	for i := range 0x20 {
		t[i] = 3
	}
	t['"'] = 1
	t['\\'] = 2
	for i := 0x80; i < 256; i++ {
		t[i] = 4
	}
	return t
}()

func (s *jsonScanner) scanStringRaw() (raw []byte, hasEsc, hasNonASCII, ok bool) {
	b := s.b
	pos := s.pos
	if pos >= len(b) || b[pos] != '"' {
		return nil, false, false, false
	}
	pos++
	start := pos
	const (
		lo = 0x0101010101010101
		hi = 0x8080808080808080
	)
	end8 := len(b) - 8
	for pos <= end8 {
		w := binary.LittleEndian.Uint64(b[pos : pos+8])
		// Reject if any byte has high bit (>=0x80), is control (<0x20),
		// is '"' (0x22), or is '\\' (0x5c).
		xq := w ^ (lo * '"')
		xs := w ^ (lo * '\\')
		if mask := (w | (w - lo*0x20) | ((xq - lo) &^ xq) | ((xs - lo) &^ xs)) & hi; mask != 0 {
			pos += bits.TrailingZeros64(mask) >> 3
			if b[pos] == '"' {
				s.pos = pos + 1
				return b[start:pos], false, false, true
			}
			return s.scanStringSlow(start, pos)
		}
		pos += 8
	}
	return s.scanStringSlow(start, pos)
}

func (s *jsonScanner) scanStringSlow(start, pos int) (raw []byte, hasEsc, hasNonASCII, ok bool) {
	b := s.b
	const (
		lo = 0x0101010101010101
		hi = 0x8080808080808080
	)
	end8 := len(b) - 8
	for pos < len(b) {
		switch jsonStrTbl[b[pos]] {
		case 0:
			for pos <= end8 {
				w := binary.LittleEndian.Uint64(b[pos : pos+8])
				xq := w ^ (lo * '"')
				xs := w ^ (lo * '\\')
				if mask := (w | (w - lo*0x20) | ((xq - lo) &^ xq) | ((xs - lo) &^ xs)) & hi; mask != 0 {
					pos += bits.TrailingZeros64(mask) >> 3
					break
				}
				pos += 8
			}
			for pos < len(b) && jsonStrTbl[b[pos]] == 0 {
				pos++
			}
		case 1: // '"'
			s.pos = pos + 1
			return b[start:pos], hasEsc, hasNonASCII, true
		case 2: // '\\'
			hasEsc = true
			pos++
			if pos >= len(b) {
				s.pos = pos
				return nil, false, false, false
			}
			switch b[pos] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				pos++
			case 'u':
				if pos+4 >= len(b) ||
					!isHex(b[pos+1]) || !isHex(b[pos+2]) ||
					!isHex(b[pos+3]) || !isHex(b[pos+4]) {
					s.pos = pos
					return nil, false, false, false
				}
				pos += 5
			default:
				s.pos = pos
				return nil, false, false, false
			}
		case 4: // non-ASCII
			hasNonASCII = true
			pos++
			for pos < len(b) && b[pos] >= 0x80 {
				pos++
			}
		default: // control < 0x20
			s.pos = pos
			return nil, false, false, false
		}
	}
	s.pos = pos
	return nil, false, false, false
}

func (s *jsonScanner) skipString() bool {
	_, _, _, ok := s.scanStringRaw()
	return ok
}

func decodeString(raw []byte, hasEsc, hasNonASCII bool) string {
	if !hasEsc && (!hasNonASCII || utf8.Valid(raw)) {
		return string(raw)
	}
	var b strings.Builder
	b.Grow(len(raw))
	writeDecodedString(&b, raw, hasEsc, hasNonASCII)
	return b.String()
}

func writeRepairedUTF8(b *strings.Builder, raw []byte) {
	for i := 0; i < len(raw); {
		if raw[i] < utf8.RuneSelf {
			start := i
			i++
			for i < len(raw) && raw[i] < utf8.RuneSelf {
				i++
			}
			b.Write(raw[start:i])
			continue
		}
		r, size := utf8.DecodeRune(raw[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.Write(raw[i : i+size])
		i += size
	}
}

func writeDecodedString(b *strings.Builder, raw []byte, hasEsc, hasNonASCII bool) {
	if !hasEsc {
		if !hasNonASCII || utf8.Valid(raw) {
			b.Write(raw)
			return
		}
		writeRepairedUTF8(b, raw)
		return
	}
	for i := 0; i < len(raw); {
		rel := bytes.IndexByte(raw[i:], '\\')
		end := len(raw)
		if rel >= 0 {
			end = i + rel
		}
		if end > i {
			if !hasNonASCII || utf8.Valid(raw[i:end]) {
				b.Write(raw[i:end])
			} else {
				writeRepairedUTF8(b, raw[i:end])
			}
			i = end
			if rel < 0 {
				break
			}
		}
		i++
		switch raw[i] {
		case '"', '\\', '/':
			b.WriteByte(raw[i])
			i++
		case 'b':
			b.WriteByte('\b')
			i++
		case 'f':
			b.WriteByte('\f')
			i++
		case 'n':
			b.WriteByte('\n')
			i++
		case 'r':
			b.WriteByte('\r')
			i++
		case 't':
			b.WriteByte('\t')
			i++
		case 'u':
			r := parseHex4(raw[i+1 : i+5])
			i += 5
			if utf16.IsSurrogate(r) {
				if i+6 <= len(raw) && raw[i] == '\\' && raw[i+1] == 'u' {
					r2 := parseHex4(raw[i+2 : i+6])
					if dec := utf16.DecodeRune(r, r2); dec != unicode.ReplacementChar {
						b.WriteRune(dec)
						i += 6
						continue
					}
				}
				b.WriteRune(utf8.RuneError)
				continue
			}
			b.WriteRune(r)
		}
	}
}

func (s *jsonScanner) scanNumber() ([]byte, bool) {
	b := s.b
	pos := s.pos
	start := pos
	if pos >= len(b) {
		return nil, false
	}
	if b[pos] == '-' {
		pos++
		if pos >= len(b) {
			s.pos = pos
			return nil, false
		}
	}
	switch {
	case b[pos] == '0':
		pos++
	case '1' <= b[pos] && b[pos] <= '9':
		pos++
		for pos < len(b) && b[pos]-'0' <= 9 {
			pos++
		}
	default:
		s.pos = pos
		return nil, false
	}
	if pos < len(b) && (b[pos] == '.' || b[pos] == 'e' || b[pos] == 'E') {
		if b[pos] == '.' {
			pos++
			if pos >= len(b) || b[pos]-'0' > 9 {
				s.pos = pos
				return nil, false
			}
			for pos < len(b) && b[pos]-'0' <= 9 {
				pos++
			}
		}
		if pos < len(b) && (b[pos] == 'e' || b[pos] == 'E') {
			pos++
			if pos < len(b) && (b[pos] == '+' || b[pos] == '-') {
				pos++
			}
			if pos >= len(b) || b[pos]-'0' > 9 {
				s.pos = pos
				return nil, false
			}
			for pos < len(b) && b[pos]-'0' <= 9 {
				pos++
			}
		}
	}
	s.pos = pos
	return b[start:pos], true
}

// parseCounter converts a validated JSON number slice into a plausible token
// counter. Common positive integer tokens are parsed directly without
// allocating or calling strconv.ParseFloat.
func parseCounter(raw []byte) (int, bool) {
	if len(raw) == 0 || raw[0] == '-' || raw[0] == '0' {
		return 0, false
	}
	if len(raw) <= 13 {
		var n int64
		pureInt := true
		for _, c := range raw {
			if c < '0' || c > '9' {
				pureInt = false
				break
			}
			n = n*10 + int64(c-'0')
		}
		if pureInt {
			if n < 1 || n > maxPlausible || n > maxInt64 {
				return 0, false
			}
			return int(n), true
		}
	}
	f, err := strconv.ParseFloat(unsafe.String(unsafe.SliceData(raw), len(raw)), 64)
	if err != nil {
		return 0, false
	}
	return asInt(f)
}

// skipValue consumes one JSON value without extracting or recursing,
// validating strict JSON syntax iteratively so arbitrarily deep payloads
// cannot overflow the stack.
func (s *jsonScanner) skipValue() bool {
	var stackBuf [32]byte
	stack := stackBuf[:0]
	for {
		s.skipWS()
		if s.pos >= len(s.b) {
			return false
		}
		switch s.b[s.pos] {
		case '{':
			s.pos++
			s.skipWS()
			if s.pos >= len(s.b) {
				return false
			}
			if s.b[s.pos] == '}' {
				s.pos++
			} else {
				stack = append(stack, '{')
				if !s.skipString() {
					return false
				}
				s.skipWS()
				if s.pos >= len(s.b) || s.b[s.pos] != ':' {
					return false
				}
				s.pos++
				continue
			}
		case '[':
			s.pos++
			s.skipWS()
			if s.pos >= len(s.b) {
				return false
			}
			if s.b[s.pos] == ']' {
				s.pos++
			} else {
				stack = append(stack, '[')
				continue
			}
		case '"':
			if !s.skipString() {
				return false
			}
		case 't':
			if s.pos+4 > len(s.b) || string(s.b[s.pos:s.pos+4]) != "true" {
				return false
			}
			s.pos += 4
		case 'f':
			if s.pos+5 > len(s.b) || string(s.b[s.pos:s.pos+5]) != "false" {
				return false
			}
			s.pos += 5
		case 'n':
			if s.pos+4 > len(s.b) || string(s.b[s.pos:s.pos+4]) != "null" {
				return false
			}
			s.pos += 4
		default:
			if _, ok := s.scanNumber(); !ok {
				return false
			}
		}

		for len(stack) > 0 {
			s.skipWS()
			if s.pos >= len(s.b) {
				return false
			}
			top := stack[len(stack)-1]
			c := s.b[s.pos]
			if top == '{' {
				if c == '}' {
					s.pos++
					stack = stack[:len(stack)-1]
					continue
				}
				if c != ',' {
					return false
				}
				s.pos++
				s.skipWS()
				if !s.skipString() {
					return false
				}
				s.skipWS()
				if s.pos >= len(s.b) || s.b[s.pos] != ':' {
					return false
				}
				s.pos++
				break
			}
			if c == ']' {
				s.pos++
				stack = stack[:len(stack)-1]
				continue
			}
			if c != ',' {
				return false
			}
			s.pos++
			break
		}
		if len(stack) == 0 {
			return true
		}
	}
}

// lowerKey folds key to lowercase without allocating when it is already
// lowercase, which almost every agent key is. strings.ToLower allocated a
// fresh string per upper-case key, and nearly every key only needed the
// comparison, so the hot path reads the key itself when it is already
// folded. TestLowerKeyMatchesToLower pins this fold against
// strings.ToLower, including the non-ASCII shapes.
func lowerKey(key string) string {
	for i := 0; i < len(key); i++ {
		if key[i] >= utf8.RuneSelf {
			return strings.ToLower(key)
		}
		if c := key[i]; c >= 'A' && c <= 'Z' {
			b := []byte(key)
			for ; i < len(b); i++ {
				if b[i] >= utf8.RuneSelf {
					return strings.ToLower(key)
				}
				if c = b[i]; c >= 'A' && c <= 'Z' {
					b[i] = c + ('a' - 'A')
				}
			}
			return string(b)
		}
	}
	return key
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// isStatusRecord names the records of a delta stream that report what
// happened rather than repeat what the model said: a tool call and its result
// (a kind starting with tool_, and the tool update that re-sends the call's
// input or the tool's output, both carrying file contents under an ordinary
// text key), and the session update that summarizes a step by repeating the
// text the deltas already delivered. Like a tool or user block, none of them
// contributes text or usage.
func isStatusRecord(typeStr, kindStr string) bool {
	return strings.HasPrefix(kindStr, "tool_") || strings.EqualFold(typeStr, "tool.updated") || strings.EqualFold(typeStr, "session.updated")
}

// loweredStatusASCII is loweredStatus when the caller already knows role,
// typeStr, and kindStr are pure ASCII (as scanStringRaw tracks).
func loweredStatusASCII(role, typeStr, kindStr string) bool {
	if len(role) == 4 && (role == "tool" || role == "user") {
		return true
	}
	switch typeStr {
	case "user", "tool_use", "tool_result", "tool.updated", "session.updated":
		return true
	}
	return len(kindStr) >= 5 && kindStr[:5] == "tool_"
}

// loweredStatus is extractObject's status gate on values lowerKey already
// folded. Plain == and HasPrefix are the EqualFold tests verbatim while
// every value is ASCII; a non-ASCII value keeps the EqualFold form, since
// Unicode folding (long s fold-equals s, which ToLower leaves alone) can
// reach a match plain == cannot. TestFoldHelpersMatchStdlib pins
// isStatusRecord on the lowered forms; the gate here adds role.
func loweredStatus(role, typeStr, kindStr string) bool {
	if isASCII(role) && isASCII(typeStr) && isASCII(kindStr) {
		return loweredStatusASCII(role, typeStr, kindStr)
	}
	return strings.EqualFold(role, "tool") || strings.EqualFold(role, "user") || strings.EqualFold(typeStr, "user") ||
		strings.EqualFold(typeStr, "tool_use") || strings.EqualFold(typeStr, "tool_result") || isStatusRecord(typeStr, kindStr)
}

// maxPlausible is the largest token counter accepted, the same trillion-token
// cap agent.ParseUsage uses. A 2^62 counter fits in int and then overflows
// the run total when two of them are added, or wraps 100*thinking/tokens to
// a negative percentage. No review generates that many tokens. It is an
// int64 so the constant fits every word size: as a plain 1<<40 in a float
// comparison it still compiles on 32-bit, but maxPlausibleValue below is
// the bound as a value, because int(constant) is rejected there even in a
// dead branch. The cap callers can hold is maxInt64 where int is narrower.
const maxPlausible int64 = 1 << 40

// maxInt64 is math.MaxInt widened once, so bound comparisons stay value
// comparisons on every word size.
var maxInt64 int64 = math.MaxInt

// maxPlausibleValue is the bound as a value: int(constant) is a constant
// conversion the compiler rejects on a 32-bit target even in a dead branch,
// where converting the variable is a defined value conversion. Where int
// never reaches the bound the accepted cap is MaxInt, which is the same
// refusal: nothing past it is a counter a 32-bit int could hold anyway.
var maxPlausibleValue int64 = maxPlausible

func plausibleMax() int {
	if maxInt64 >= maxPlausible {
		return int(maxPlausibleValue)
	}
	return math.MaxInt
}

// asInt converts a decoded JSON number to a token count, or reports that it
// is not one.
//
// The conversion is only defined within the range of int, and out-of-range
// results differ by platform (amd64 gives the minimum, arm64 saturates to the
// maximum), so a counter outside that range is reported as nothing rather than
// as a platform-dependent lie. MaxInt sits beside maxPlausible because a
// 32-bit int fills first. A fractional count would otherwise truncate
// (1.9 -> 1). !(n >= 1) is what rejects NaN: n < 1 does not.
func asInt(v any) (int, bool) {
	n, ok := v.(float64)
	if !ok || !(n >= 1) || n != math.Trunc(n) || n > float64(maxPlausible) || n > float64(math.MaxInt) {
		return 0, false
	}
	return int(n), true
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

// take emits complete lines and splits oversized lines at rune boundaries.
// Scan only incoming bytes so a long line made of tiny deltas stays linear.
func (h *held) take(fragment string) string {
	if fragment == "" {
		return ""
	}
	room := max(0, maxFragmentLine-len(h.pending))
	if len(fragment) <= room {
		i := strings.IndexByte(fragment, '\n')
		if i < 0 {
			h.pending = append(h.pending, fragment...)
			return ""
		}
		// Fast single-newline path: emit the one completed line directly
		// and hold any trailing partial line without a multi-line builder.
		if i+1 == len(fragment) || strings.IndexByte(fragment[i+1:], '\n') < 0 {
			var line string
			if len(h.pending) == 0 {
				line = fragment[:i]
			} else {
				var b strings.Builder
				b.Grow(len(h.pending) + i)
				b.Write(h.pending)
				b.WriteString(fragment[:i])
				h.resetPending()
				line = b.String()
			}
			if i+1 < len(fragment) {
				h.pending = append(h.pending, fragment[i+1:]...)
			}
			return line
		}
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
	if len(h.pending) == 0 {
		return ""
	}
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
	if len(line) == 0 {
		return Event{}, false
	}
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
