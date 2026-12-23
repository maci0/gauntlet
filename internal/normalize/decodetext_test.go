// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"encoding/binary"
	"strings"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func TestDecodeText(t *testing.T) {
	for in, want := range map[string]string{
		"":                                  "",
		"café":                              "café",
		"\xef\xbb\xbfhello":                 "hello",
		"\xff\xfe\x00\xd8":                  "\ufffd", // an unpaired surrogate
		"\xff\xfea\x00b":                    "a\ufffd",
		"\xfe\xff\xd8\x3d\xdc\x00":          "\U0001f400",
		"a\x00b\x00\x2d\x4e":                "ab\u4e2d",
		"\x00a\x00b\x4e\x2d":                "ab\u4e2d",
		"a\x00b":                            "a\x00b",
		"a\x00\x00\x00b\x00\x00\x00":        "a\x00\x00\x00b\x00\x00\x00", // UTF-32
		"\x00\x01\x02\x03":                  "\x00\x01\x02\x03",
		"plain \xff\xfe bytes\x00 mid-text": "plain \xff\xfe bytes\x00 mid-text",
	} {
		if got := DecodeText(in); got != want {
			t.Errorf("DecodeText(%q) = %q, want %q", in, got, want)
		}
	}
}

// Any text survives UTF-16 in either byte order, with a BOM always and
// without one when its first two characters are Latin. Whatever the input,
// only UTF-16 is changed, and only into valid UTF-8.
func FuzzDecodeText(f *testing.F) {
	for _, s := range []string{
		"", "plain\nsecond line\n", "café \U0001f600 \u2028", "\x00\x01 controls", "\xc2", "\xff\xfe\x00", "\xef\xbb",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		runes := []rune(s)
		want := string(runes)
		for _, order := range []binary.AppendByteOrder{binary.LittleEndian, binary.BigEndian} {
			var b []byte
			for _, u := range utf16.Encode(append([]rune{'\ufeff'}, runes...)) {
				b = order.AppendUint16(b, u)
			}
			if got := DecodeText(string(b)); got != want {
				t.Fatalf("%v: DecodeText(utf16(%q)) = %q, want %q", order, s, got, want)
			}
			if len(runes) > 1 && min(runes[0], runes[1]) > 0 && max(runes[0], runes[1]) < 0x100 {
				if got := DecodeText(string(b[2:])); got != want {
					t.Fatalf("%v without a BOM: DecodeText(utf16(%q)) = %q, want %q", order, s, got, want)
				}
			}
		}
		got := DecodeText(s)
		if plain := strings.TrimPrefix(s, "\xef\xbb\xbf"); got != plain && !utf8.ValidString(got) {
			t.Fatalf("DecodeText(%q) = %q, neither the text nor valid UTF-8", s, got)
		}
	})
}
