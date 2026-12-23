// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// The reference reads a line with encoding/json and applies the rules this
// package documents to the decoded document, with none of the scanner's
// shortcuts: no byte ranges, no key table, no early refusal.

// referenceKeys is every recognized key, lowercase.
var referenceKeys = map[string]keyKind{
	"type": keyType, "kind": keyKindField, "role": keyRole,
	"text": keyText, "content": keyText, "delta": keyText, "message": keyText,
	"thought": keyThinkingText, "reasoning_content": keyThinkingText,
	"thinking": keyThinking, "reasoning": keyThinking,
	"output": keyUsageOutput, "output_tokens": keyUsageOutput, "outputtokens": keyUsageOutput,
	"outputtokencount": keyUsageOutput, "completion_tokens": keyUsageOutput,
	"completiontokens": keyUsageOutput, "candidatestokencount": keyUsageOutput,
	"thinking_tokens": keyUsageThinking, "thinkingtokens": keyUsageThinking,
	"reasoning_tokens": keyUsageThinking, "reasoningtokens": keyUsageThinking,
	"reasoning_output_tokens": keyUsageThinking, "thoughtstokencount": keyUsageThinking,
	"total_tokens": keyUsageTotal, "totaltokens": keyUsageTotal, "totaltokencount": keyUsageTotal,
}

// referenceKind finds a key the way a reader would: by comparing its
// lowercase with every known name under Unicode case folding.
func referenceKind(key string) keyKind {
	key = strings.ToLower(key)
	for name, kind := range referenceKeys {
		if strings.EqualFold(name, key) {
			return kind
		}
	}
	return keyOther
}

type referenceField struct {
	key   string
	value any // string, json.Number, bool, nil, []any, or []referenceField
}

// referenceValue decodes one value, keeping the order and the repeats of an
// object's keys, which a Go map would lose.
func referenceValue(dec *json.Decoder) any {
	tok, err := dec.Token()
	if err != nil {
		panic(err) // the caller has validated the document
	}
	switch tok {
	case json.Delim('['):
		list := []any{}
		for dec.More() {
			list = append(list, referenceValue(dec))
		}
		_, _ = dec.Token()
		return list
	case json.Delim('{'):
		fields := []referenceField{}
		for dec.More() {
			key, _ := dec.Token()
			fields = append(fields, referenceField{key.(string), referenceValue(dec)})
		}
		_, _ = dec.Token()
		return fields
	}
	return tok
}

type referencePiece struct {
	text     string
	thinking bool
}

func referenceWalk(v any, depth int, inThinking bool) (pieces []referencePiece, got found) {
	if depth > maxDepth {
		return nil, found{}
	}
	take := func(v any) {
		p, f := referenceWalk(v, depth+1, inThinking)
		pieces = append(pieces, p...)
		got.Output = max(got.Output, f.Output)
		got.Thinking = max(got.Thinking, f.Thinking)
		got.Total = max(got.Total, f.Total)
		got.fragment = got.fragment || f.fragment
		got.fragmentThinking = got.fragmentThinking || f.fragmentThinking
	}
	switch v := v.(type) {
	case []any:
		for _, e := range v {
			take(e)
		}
	case []referenceField:
		var typ, kind, role string
		hasText := false
		for _, f := range v {
			switch val := f.value.(type) {
			case string:
				switch referenceKind(f.key) {
				case keyType:
					typ = strings.ToLower(val)
				case keyKindField:
					kind = strings.ToLower(val)
				case keyRole:
					role = strings.ToLower(val)
				case keyText:
					hasText = true
					pieces = append(pieces, referencePiece{val, inThinking})
				case keyThinkingText, keyThinking:
					pieces = append(pieces, referencePiece{val, true})
				}
			case json.Number:
				n := referenceCount(val)
				switch referenceKind(f.key) {
				case keyUsageOutput:
					got.Output = max(got.Output, n)
				case keyUsageThinking, keyThinking:
					got.Thinking = max(got.Thinking, n)
				case keyUsageTotal:
					got.Total = max(got.Total, n)
				}
			default:
				take(val)
			}
		}
		if foldAt(kind, 0, "tool_") {
			return nil, found{}
		}
		for _, status := range []string{"user", "tool_use", "tool_result", "tool.updated", "session.updated"} {
			if strings.EqualFold(typ, status) {
				return nil, found{}
			}
		}
		if strings.EqualFold(role, "tool") || strings.EqualFold(role, "user") {
			return nil, found{}
		}
		thinking := inThinking
		for _, word := range []string{"thinking", "reasoning"} {
			thinking = thinking || containsFold(typ, word) || containsFold(kind, word)
		}
		if thinking {
			got.fragment = false
			for i := range pieces {
				pieces[i].thinking = true
			}
		}
		if hasText && foldAt(kind, utf8.RuneCountInString(kind)-len("_delta"), "_delta") {
			if thinking {
				got.fragmentThinking = true
			} else {
				got.fragment = true
			}
		}
	}
	return pieces, got
}

// foldAt reports whether the runes of s from i on start with word, an ASCII
// one, under case folding.
func foldAt(s string, i int, word string) bool {
	runes := []rune(s)
	return i >= 0 && i+len(word) <= len(runes) && strings.EqualFold(string(runes[i:i+len(word)]), word)
}

func containsFold(s, word string) bool {
	for i := range utf8.RuneCountInString(s) {
		if foldAt(s, i, word) {
			return true
		}
	}
	return false
}

func referenceCount(num json.Number) int {
	f, err := strconv.ParseFloat(num.String(), 64)
	if err != nil || f < 1 || f > 1<<40 || f != math.Trunc(f) || f > math.MaxInt {
		return 0
	}
	return int(f)
}

func referenceParse(line []byte) (Event, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' || !json.Valid(line) {
		return Event{}, false
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	pieces, got := referenceWalk(referenceValue(dec), 0, false)
	join := func(thinking bool) string {
		var texts []string
		for _, p := range pieces {
			if p.thinking == thinking && p.text != "" {
				texts = append(texts, p.text)
			}
		}
		return strings.Join(texts, "\n")
	}
	ev := Event{Text: join(false), Thinking: join(true), Usage: got.Usage,
		Fragment: got.fragment, FragmentThinking: got.fragmentThinking}
	if !ev.Fragment {
		ev.Text = strings.TrimRight(ev.Text, "\n")
	}
	if !ev.FragmentThinking {
		ev.Thinking = strings.TrimRight(ev.Thinking, "\n")
	}
	return ev, true
}

// requireReference fails when the scanner and the reference read a line
// differently: whether it is an event, and everything it contributes.
func requireReference(t *testing.T, line []byte) {
	t.Helper()
	if bytes.Count(line, []byte("["))+bytes.Count(line, []byte("{")) > 5000 {
		return // near the depth encoding/json refuses and this package does not
	}
	got, gotOK := Parse(line)
	want, wantOK := referenceParse(line)
	if gotOK != wantOK || got != want {
		t.Fatalf("Parse(%q)\n got %+v, %v\nwant %+v, %v", line, got, gotOK, want, wantOK)
	}
}

func FuzzParseMatchesReference(f *testing.F) {
	for _, line := range []string{
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"a\nb\n"},{"type":"thinking","thinking":"t"}],"usage":{"output_tokens":2,"total_tokens":1e3}}}`,
		streamDelta("text_delta", "one\n"), streamDelta("reasoning_delta", "two"), streamDelta("tool_input_delta", "three"),
		"{ \"Te\\u0078t\" :\t\"\\ud83d\\ude00 \\ud83d \\ude00\\u0041\\/\\b\\f\\n\\r\\t\\\"\\\\\" , \"text\":\"\xff\xc3\" }",
		"{\"me\u017f\u017fage\":\"long s\",\"\u212aind\":\"text_delta\",\"type\":\"\u017fession.updated\"}",
		`{"text":"x","kind":"TEXT_DELTA","n":{"kind":"reasoning_delta","delta":"y"}}`,
		strings.Repeat(`{"text":"t","a":`, 12) + "[true,false,null,-0.5e+3]" + strings.Repeat("}", 12),
		`{"output":0.1e1,"output":-1,"output":1099511627776,"totalTokens":1099511627777,"reasoning":10000000000000000000e-10}`,
		`{"a":01}`, `{"a":1.}`, `{"a":+1}`, `{"a":1e}`, `{"a":tru}`, `{"a":"\u12g4"}`, `{"a":"\x"}`, "{\"a\":\"\x01\"}",
		`{"a":1,}`, `{,}`, `{"a"}`, `{"a":[1,]}`, `{"a":[}`, `{"a":{"b":]}`, `{} {}`, `{"a":"b`,
	} {
		f.Add([]byte(line))
	}
	f.Fuzz(requireReference)
}

// randomDocument writes a JSON object out of the pieces the rules care about:
// recognized keys in every spelling, status and reasoning types, strings with
// escapes and bytes that are not UTF-8, counters at their bounds, and nesting
// past maxDepth.
func randomDocument(r *rand.Rand, b *bytes.Buffer, depth int) {
	names := slices.Sorted(maps.Keys(referenceKeys))
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	space := func() { b.WriteString(pick("", "", "", " ", "\t", " \r\n ")) }
	str := func(s string) {
		b.WriteByte('"')
		for _, c := range []byte(s) {
			if c < utf8.RuneSelf && r.IntN(12) == 0 {
				fmt.Fprintf(b, "\\u%04x", c)
			} else {
				b.WriteByte(c)
			}
		}
		b.WriteByte('"')
	}
	key := func() string {
		k := pick("id", "input_tokens", "stop_reason", "parent_tool_use_id", "")
		if r.IntN(2) == 0 {
			k = pick(names...)
		}
		switch r.IntN(8) {
		case 0:
			return strings.ToUpper(k)
		case 1:
			return strings.ReplaceAll(k, "s", "\u017f")
		case 2:
			return strings.ReplaceAll(k, "k", "\u212a")
		case 3:
			return k + "s"
		}
		return k
	}
	b.WriteByte('{')
	for i := range r.IntN(5) {
		if i > 0 {
			b.WriteByte(',')
		}
		space()
		str(key())
		space()
		b.WriteByte(':')
		space()
		switch n := r.IntN(10); {
		case n < 4:
			str(pick("", "text", "assistant", "user", "USER", "tool", "tool_use", "Tool_Result", "tool.updated",
				"\u017fession.updated", "text_delta", "TEXT_DELTA", "reasoning_delta", "tool_input_delta", "Thinking",
				"rea\u017foning", "a line", "a line\u00e9 of more than eight bytes", "bad \xff\xe2\x82 bytes", "\u4e16\u754c"))
		case n < 6:
			b.WriteString(pick("0", "-1", "7", "42", "1e3", "1.5", "2.0", "1099511627776", "1099511627777", "1e400", "5E-1"))
		case n < 7:
			b.WriteString(pick("true", "false", "null", "[]", "{}", "[ ]", "{ }"))
		case depth > 0 && n < 9:
			randomDocument(r, b, depth-1)
		case depth > 0:
			b.WriteByte('[')
			for j := range r.IntN(3) {
				if j > 0 {
					b.WriteByte(',')
				}
				space()
				randomDocument(r, b, depth-1)
				space()
			}
			b.WriteByte(']')
		default:
			b.WriteString(`"\ud83d\ude00\ud83dx\n"`)
		}
		space()
	}
	b.WriteByte('}')
}

func TestParseMatchesReference(t *testing.T) {
	const wrong = "\"\\{}[]:,0-e \n\x00\xff"
	r := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		var b bytes.Buffer
		randomDocument(r, &b, maxDepth+2)
		line := b.Bytes()
		requireReference(t, line)
		// One byte wrong: both must refuse the line, or read it the same way.
		line[r.IntN(len(line))] = wrong[r.IntN(len(wrong))]
		requireReference(t, line)
	}
}
