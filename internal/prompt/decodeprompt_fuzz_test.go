// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzDecodePromptText drives decodePromptText, the BOM decoder every
// prompt file in the reviewed tree passes through before Compose. The
// reviewed repository chooses the encoding, so the decoder is pinned
// against the standard library on every iteration: the BOM selects the
// endianness, a UTF-16 text round-trips through its own encoding in both
// byte orders, a dangling trailing byte is exactly one replacement rune,
// and a text with no BOM is returned byte for byte (a UTF-8 BOM aside).
func FuzzDecodePromptText(f *testing.F) {
	for _, s := range []string{
		"",
		"plain prompt\nSummary: x\n",
		"\xef\xbb\xbfSummary: bom\n",
		"\xff\xfe",
		"\xfe\xff",
		"\xff\xfe\x00",
		"\xff\xfe\x00\xd8",         // lone high surrogate
		"\xff\xfe\x00\xdc",         // lone low surrogate
		"\xff\xfe\x3d\xd8\x00\xdc", // U+1F600 as a surrogate pair
		"\xfe\xff\xd8\x3d\xdc\x00",
		"\xff\xfe" + string(utf16Bytes("café prompt\n", false)),
		"\xfe\xff" + string(utf16Bytes("café prompt\n", true)),
		"\xff",
		"\xfe",
		"\xef\xbb",
		"\x00\x01\x02\x03",
		"invalid \xff\xfe bytes mid-text",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := decodePromptText(s)
		if again := decodePromptText(s); again != got {
			t.Fatalf("decodePromptText(%q) is not deterministic: %q vs %q", s, got, again)
		}
		// Only a BOM'd input is decoded; without one the text is returned
		// byte for byte, invalid UTF-8 included, and sanitizing it is the
		// caller's downstream job. A BOM'd input always decodes to UTF-8.
		if (strings.HasPrefix(s, "\xff\xfe") || strings.HasPrefix(s, "\xfe\xff")) && !utf8.ValidString(got) {
			t.Fatalf("decodePromptText(%q) = %q, invalid UTF-8", s, got)
		}
		for _, r := range got {
			if r >= 0xD800 && r <= 0xDFFF {
				t.Fatalf("decodePromptText(%q) = %q, lone surrogate U+%04X survived", s, got, r)
			}
		}
		switch {
		case strings.HasPrefix(s, "\xff\xfe"), strings.HasPrefix(s, "\xfe\xff"):
			// A decoded UTF-16 text re-encodes in its own byte order to
			// the input minus the BOM and any dangling trailing byte.
			body := s[2:]
			want := decodeUTF16(body, s[0] == 0xfe)
			if got != want {
				t.Fatalf("decodePromptText(%q) = %q, decodeUTF16 reference %q", s, got, want)
			}
			if dangling := len(body) % 2; dangling == 1 {
				if !strings.HasSuffix(got, "\ufffd") {
					t.Fatalf("dangling byte in %q decoded to %q, no trailing U+FFFD", s, got)
				}
			}
		default:
			if want := strings.TrimPrefix(s, "\xef\xbb\xbf"); got != want {
				t.Fatalf("decodePromptText(%q) = %q, want untouched text %q", s, got, want)
			}
		}
	})
}

// FuzzDecodePromptTextRoundTrip encodes an arbitrary string as UTF-16 in
// both byte orders and requires the decoder to restore it verbatim.
func FuzzDecodePromptTextRoundTrip(f *testing.F) {
	for _, s := range []string{
		"",
		"plain\nsecond line\n",
		"café \U0001f600 \u2028 line sep",
		"\x00\x01 controls",
		"trailing space ",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		// The encoder works over runes, so an invalid-UTF-8 input's
		// bytes become U+FFFD each: the oracle is the rune-repaired
		// text, which for valid input is the input itself.
		want := string([]rune(s))
		for _, bigEndian := range []bool{false, true} {
			bom := "\xff\xfe"
			if bigEndian {
				bom = "\xfe\xff"
			}
			encoded := bom + string(utf16Bytes(s, bigEndian)[2:])
			if got := decodePromptText(encoded); got != want {
				t.Fatalf("bigEndian=%v: decodePromptText(utf16(%q)) = %q, want %q", bigEndian, s, got, want)
			}
		}
	})
}
