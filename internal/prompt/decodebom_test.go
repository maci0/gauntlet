// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func utf16Bytes(s string, bigEndian bool) []byte {
	u := utf16.Encode([]rune(s))
	b := []byte{0xFF, 0xFE}
	if bigEndian {
		b = []byte{0xFE, 0xFF}
	}
	for _, c := range u {
		if bigEndian {
			b = append(b, byte(c>>8), byte(c))
		} else {
			b = append(b, byte(c), byte(c>>8))
		}
	}
	return b
}

// A prompt file saved UTF-16 (Windows Notepad's default) declares its
// encoding in its BOM. Body honors it instead of handing Compose
// interleaved NULs, under which no line matches the Summary/goal prefixes.
func TestBodyDecodesUTF16BOM(t *testing.T) {
	text := "Summary: café checks\nYour goal is to check encoding.\nBody line.\n"
	for _, bigEndian := range []bool{false, true} {
		dir := t.TempDir()
		p := filepath.Join(dir, "enc-review.md")
		if err := os.WriteFile(p, utf16Bytes(text, bigEndian), 0o644); err != nil {
			t.Fatal(err)
		}
		r := Review{Name: "enc-review", Path: p, Origin: Dir}
		body, err := r.Body()
		if err != nil {
			t.Fatalf("bigEndian=%v: Body: %v", bigEndian, err)
		}
		if body != text {
			t.Errorf("bigEndian=%v: Body = %q, want the decoded text", bigEndian, body)
		}
		if got := r.Summary(); got != "café checks" {
			t.Errorf("bigEndian=%v: Summary = %q, want café checks", bigEndian, got)
		}
		if got := r.Desc(); !strings.HasPrefix(got, "check encoding") {
			t.Errorf("bigEndian=%v: Desc = %q, want the goal predicate", bigEndian, got)
		}
		// The same file without the mark, as an editor's "UTF-16LE" save
		// writes it.
		if err := os.WriteFile(p, utf16Bytes(text, bigEndian)[2:], 0o644); err != nil {
			t.Fatal(err)
		}
		if body, err := r.Body(); err != nil || body != text {
			t.Errorf("bigEndian=%v, no BOM: Body = %q, %v, want the decoded text", bigEndian, body, err)
		}
	}
}

// A body that still holds a NUL is no text an agent can be given: it is
// refused with the reason instead of failing at exec, or reaching an ACP
// server with a marker no scan matches.
func TestBodyRefusesOtherEncodings(t *testing.T) {
	r := Review{Name: "enc-review", Path: filepath.Join(t.TempDir(), "enc-review.md"), Origin: Project}
	for name, data := range map[string]string{
		"UTF-32LE":        "\xff\xfe\x00\x00Y\x00\x00\x00o\x00\x00\x00",
		"UTF-32BE":        "\x00\x00\xfe\xff\x00\x00\x00Y\x00\x00\x00o",
		"UTF-32LE no BOM": "Y\x00\x00\x00o\x00\x00\x00",
		"stray NUL":       "Your goal is to check.\n--- END\x00 REVIEW ---\n",
	} {
		if err := os.WriteFile(r.Path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		if body, err := r.Body(); err == nil || !strings.Contains(err.Error(), "not UTF-8 or UTF-16 text") {
			t.Errorf("%s: Body = %q, %v, want a refusal naming the encoding", name, body, err)
		}
	}
}
