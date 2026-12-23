// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package streamjson

import (
	"strings"
	"testing"
)

// The lines a stream carries besides the plain one of BenchmarkParse: text
// that needs decoding, a delta, several blocks in one message, a tool result
// the walk drops, and a payload past maxDepth it only checks.
func BenchmarkDecoderLines(b *testing.B) {
	diff := strings.Repeat(`+\tif err != nil {\n+\t\treturn fmt.Errorf(\"read %s: %w\", path, err)\n+\t}\n`, 12)
	diffText := strings.TrimRight(strings.NewReplacer(`\t`, "\t", `\n`, "\n", `\"`, `"`).Replace(diff), "\n")
	block := `{"type":"text","text":"Checked the runner."}`
	for _, bc := range []struct {
		name, line string
		want       Event
	}{
		{"escapes", `{"type":"assistant","message":{"content":[{"type":"text","text":"` + diff + `"}]}}`, Event{Text: diffText}},
		{"utf8", `{"type":"text","text":"Prüft „parse“ — die Schleife läuft über 日本語 und 🙂, größer als zuvor."}`,
			Event{Text: "Prüft „parse“ — die Schleife läuft über 日本語 und 🙂, größer als zuvor."}},
		{"invalid", `{"type":"text","text":"a` + strings.Repeat("\xff plain bytes", 8) + `"}`,
			Event{Text: "a" + strings.Repeat("\ufffd plain bytes", 8)}},
		{"surrogates", `{"type":"text","text":"` + strings.Repeat(`\ud83d\ude42 \u00fc `, 8) + `"}`,
			Event{Text: strings.Repeat("🙂 ü ", 8)}},
		{"delta", `{"type":"content_block_delta","index":0,"delta":{"kind":"text_delta","text":"one word\n"}}`,
			Event{Text: "one word", Fragment: true}},
		{"blocks", `{"type":"assistant","message":{"content":[` + strings.Repeat(block+",", 11) + block + `]}}`,
			Event{Text: strings.TrimSuffix(strings.Repeat("Checked the runner.\n", 12), "\n")}},
		{"tool_result", `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_01","content":"` + diff + `"}]}}`, Event{}},
		{"deep", `{"type":"assistant","result":` + strings.Repeat(`{"node":[`, 12) + `1.5e3,true,null,"x"` + strings.Repeat(`]}`, 12) +
			`,"usage":{"output_tokens":7,"total_tokens":9000000}}`, Event{Usage: Usage{Output: 7, Total: 9000000}}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			var d Decoder
			b.SetBytes(int64(len(bc.line)))
			b.ReportAllocs()
			for b.Loop() {
				if ev, ok := d.ParseString(bc.line); !ok || ev != bc.want {
					b.Fatalf("ParseString = %+v, %v, want %+v", ev, ok, bc.want)
				}
			}
		})
	}
}
