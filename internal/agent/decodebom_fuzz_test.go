// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"bytes"
	"testing"
	"unicode/utf16"
	"unicode/utf8"
)

func utf16EncodeForBOM(s string, bigEndian bool) []byte {
	u := utf16.Encode([]rune(s))
	var b []byte
	for _, c := range u {
		if bigEndian {
			b = append(b, byte(c>>8), byte(c))
		} else {
			b = append(b, byte(c), byte(c>>8))
		}
	}
	return b
}

// FuzzDecodeBOM drives decodeBOM, the BOM decoder agents.json passes
// through before the strict JSON decoder FuzzCustomDefinitions pins.
// FuzzCustomDefinitions calls unmarshalStrict directly, so a BOM'd file
// never reaches it in this form: accepted as UTF-16 it must decode to
// text the strict decoder then judges the same as the plain text.
func FuzzDecodeBOM(f *testing.F) {
	for _, s := range [][]byte{
		{},
		[]byte(`{"x":{"argv":["x","{prompt}"]}}`),
		[]byte("\xef\xbb\xbf{}"),
		[]byte("\xff\xfe"),
		[]byte("\xfe\xff"),
		[]byte("\xff\xfe\x00"),
		[]byte("\xff\xfe\x00\xd8"), // lone high surrogate
		[]byte("\xff\xfe\x3d\xd8\x00\xdc"),
		[]byte("\xfe\xff\xd8\x3d\xdc\x00"),
		[]byte("\xff"),
		[]byte("\xef\xbb"),
		[]byte{0, 1, 2, 3},
	} {
		f.Add(s, "café \U0001f600 agents")
	}
	f.Fuzz(func(t *testing.T, data []byte, text string) {
		got := decodeBOM(data)
		if again := decodeBOM(data); !bytes.Equal(again, got) {
			t.Fatalf("decodeBOM(%q) is not deterministic: %q vs %q", data, again, got)
		}
		// Only a BOM'd input is decoded; without one the bytes are
		// returned untouched for the JSON decoder to judge.
		if (bytes.HasPrefix(data, []byte{0xff, 0xfe}) || bytes.HasPrefix(data, []byte{0xfe, 0xff})) && !utf8.Valid(got) {
			t.Fatalf("decodeBOM(%q) = %q, invalid UTF-8", data, got)
		}
		for _, r := range string(got) {
			if r >= 0xD800 && r <= 0xDFFF {
				t.Fatalf("decodeBOM(%q) = %q, lone surrogate U+%04X survived", data, got, r)
			}
		}
		// A UTF-16 text re-encodes to the input minus the BOM and any
		// dangling trailing byte; a dangling byte is one U+FFFD.
		switch {
		case bytes.HasPrefix(data, []byte{0xff, 0xfe}), bytes.HasPrefix(data, []byte{0xfe, 0xff}):
			want := []byte(decodeUTF16(data[2:], data[0] == 0xfe))
			if !bytes.Equal(got, want) {
				t.Fatalf("decodeBOM(%q) = %q, decodeUTF16 reference %q", data, got, want)
			}
			if len(data[2:])%2 == 1 && !bytes.HasSuffix(got, []byte("\ufffd")) {
				t.Fatalf("dangling byte in %q decoded to %q, no trailing U+FFFD", data, got)
			}
		default:
			if want := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")); !bytes.Equal(got, want) {
				t.Fatalf("decodeBOM(%q) = %q, want untouched bytes %q", data, got, want)
			}
		}
		// Round trip: the same arbitrary string in both UTF-16 byte
		// orders, with a UTF-8 BOM stripped in the third case. The
		// UTF-16 encoder works over runes, so invalid UTF-8 becomes
		// U+FFFD per byte there; the UTF-8 BOM path returns the bytes
		// untouched, invalid included.
		wantText := string([]rune(text))
		for _, bigEndian := range []bool{false, true} {
			bom := []byte{0xff, 0xfe}
			if bigEndian {
				bom = []byte{0xfe, 0xff}
			}
			encoded := append(append([]byte{}, bom...), utf16EncodeForBOM(text, bigEndian)...)
			if decoded := string(decodeBOM(encoded)); decoded != wantText {
				t.Fatalf("bigEndian=%v: decodeBOM(utf16(%q)) = %q, want %q", bigEndian, text, decoded, wantText)
			}
		}
		if decoded := string(decodeBOM(append([]byte("\xef\xbb\xbf"), text...))); decoded != text {
			t.Fatalf("UTF-8 BOM: decodeBOM = %q, want %q", decoded, text)
		}
	})
}
