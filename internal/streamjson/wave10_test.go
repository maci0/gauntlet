// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"bytes"
	"strings"
	"testing"
)

func TestClassifyKeyBytesMatchesLowerKey(t *testing.T) {
	keys := []string{
		"type", "kind", "role", "text", "content", "delta", "message",
		"thought", "reasoning_content", "thinking", "reasoning",
		"output_tokens", "outputtokens", "completion_tokens", "completiontokens",
		"candidatestokencount", "output", "outputtokencount",
		"thinking_tokens", "thinkingtokens", "reasoning_tokens", "reasoning_output_tokens",
		"thoughtstokencount", "reasoningtokens",
		"total_tokens", "totaltokens", "totaltokencount",
		// Near-misses and boundary lengths.
		"", "a", "output_token", "output_tokenss", "total\x7ftokens",
		"reasoning\x7fcontent", "reasoning_output_token", "reasoning_output_tokenss",
		"unknown_key", "xxxxxxxxxxx", "xxxxxxxxxxxx", "xxxxxxxxxxxxxxxxxxxxxxx",
	}
	for _, k := range keys {
		variants := []string{k, strings.ToUpper(k)}
		if len(k) > 2 {
			variants = append(variants, strings.ToUpper(k[:1])+k[1:len(k)-1]+strings.ToUpper(k[len(k)-1:]))
		}
		for _, v := range variants {
			got := classifyKeyBytes([]byte(v))
			want := classifyLowerKey(lowerKey(v))
			if got != want {
				t.Errorf("classifyKeyBytes(%q) = %v, classifyLowerKey = %v", v, got, want)
			}
		}
	}
}

func BenchmarkParseStatusLargeText(b *testing.B) {
	payload := bytes.Repeat([]byte(`line of tool output with \"escapes\" and content\n`), 200)
	var line []byte
	line = append(line, `{"type":"tool_result","content":"`...)
	line = append(line, payload...)
	line = append(line, `"}`...)
	if ev, ok := Parse(line); !ok || ev.Text != "" || ev.Thinking != "" {
		b.Fatalf("unexpected parse result: %+v, %v", ev, ok)
	}
	b.SetBytes(int64(len(line)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		ev, ok := Parse(line)
		if !ok {
			b.Fatal("parse failed")
		}
		parseSink = ev
	}
}
