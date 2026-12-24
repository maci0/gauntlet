// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
)

var refAnsiRe = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]" +
	"|\x1b[\\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\\\|$)" +
	"|\x1b[0-Z\\\\-_c]" +
	"|\x1b[ -/]+[0-~]")

func TestFusedANSIMatchesRegexReference(t *testing.T) {
	cases := []string{
		"",
		"plain ascii line",
		"with\ttab\tand\x7fdel",
		"\x1b",
		"\x1b[",
		"\x1b[31mred\x1b[0m",
		"\x1b[?25lhidden\x1b[?25h",
		"\x1b[0;1;38;5;196mcolor\x1b[m",
		"\x1b[>4;2mkeys\x1b[<u\x1b[=1;1u",
		"\x1b[38:2::255:0:0mcolor\x1b[m",
		"\x1b[12;34 !\"#/@",
		"\x1b[12;34",
		"\x1b[12;34\x80",
		"\x1b[12;34\x1b[0mok",
		"\x1b]",
		"\x1b]0;title\x07after",
		"\x1b]0;title\x1b\\after",
		"\x1b]0;unterminated title",
		"\x1b]0;title\xffunterminated",
		"\x1b]0;title\x1b",
		"\x1b]0;title\x1b[31mred\x1b[0m",
		"\x1b]0;title\x1bXafter",
		"\x1b@\x1bZ\x1b\\\x1b]\x1b^\x1b_",
		"\x1b[\x1ba\x1b0\x1b~",
		"\x1b(B\x1b[mdone",
		"\x1b7save\x1b8\x1b=keys\x1b>\x1bcreset\x1btext",
		"\x1b $[x\x1b(\x1b)é",
		"\x1bPq#0;2;0;0;0\x1b\\after\x1b_Gf=100;AAAA\x1b\\after",
		"\x1bPtmux;\x1b\x1b]0;t\x07\x1b\\after\x1b^rest",
		"a\x1b]x\x07\tb\x1b[2Jc\xffd\u202ee",
		"\x1b]0;\t\x07visible",
		"prefix\x1b[31m\x1b]8;;https://example.com\x07link\x1b]8;;\x07\x1b[0msuffix",
		"trailing\x1b]foo\x1b",
		"double\x1b\x1b[31mred",
		"esc-at-end\x1b",
		strings.Repeat("abcdefgh", 4) + "\x1b[32mok\x1b[0m" + strings.Repeat("12345678", 2),
	}
	for _, s := range cases {
		wantDisplay := Sanitize(refAnsiRe.ReplaceAllString(s, ""))
		if got := Display(s); got != wantDisplay {
			t.Errorf("Display(%q) = %q, want %q", s, got, wantDisplay)
		}
		gotClean := strip(s, firstNonPrintableASCII(s), "    ", true)
		wantClean := strip(refAnsiRe.ReplaceAllString(s, ""), 0, "    ", false)
		if gotClean != wantClean {
			t.Errorf("fused clean(%q) = %q, want %q", s, gotClean, wantClean)
		}
	}
}

func TestIsControlExhaustive(t *testing.T) {
	for r := rune(0); r <= unicode.MaxRune; r++ {
		var want bool
		if r < 0x80 {
			want = r != '\t' && (r < ' ' || r == 0x7f)
		} else {
			want = unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
				unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
		}
		if got := isControl(r); got != want {
			t.Fatalf("isControl(U+%04X) = %v, want %v", r, got, want)
		}
	}
}

func TestFirstNonPrintableASCII(t *testing.T) {
	base := strings.Repeat("a", 32)
	if got := firstNonPrintableASCII(base); got != len(base) {
		t.Fatalf("all-printable: got %d, want %d", got, len(base))
	}
	bad := []byte{0x00, 0x09, 0x0a, 0x0d, 0x1b, 0x1f, 0x7f, 0x80, 0xc3, 0xff}
	for _, b := range bad {
		for n := range 17 {
			for pos := range n {
				buf := []byte(strings.Repeat("x", n))
				buf[pos] = b
				if got := firstNonPrintableASCII(string(buf)); got != pos {
					t.Fatalf("len=%d pos=%d byte=0x%02x: got %d, want %d", n, pos, b, got, pos)
				}
			}
		}
	}
	// Verify boundary printable bytes pass.
	edge := "\x20\x21\x2f\x30\x39\x40\x5a\x5b\x5c\x60\x61\x7a\x7d\x7e"
	if got := firstNonPrintableASCII(edge); got != len(edge) {
		t.Fatalf("edge printable: got %d, want %d", got, len(edge))
	}
}
