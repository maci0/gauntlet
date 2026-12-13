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
	}
	// A UTF-8 BOM still strips, and plain UTF-8 is unchanged.
	if got := decodePromptText("\xef\xbb\xbfhello"); got != "hello" {
		t.Errorf("UTF-8 BOM: got %q, want hello", got)
	}
	if got := decodePromptText("café"); got != "café" {
		t.Errorf("plain UTF-8: got %q, want café", got)
	}
	// An unpaired surrogate decodes to U+FFFD, never a lone half.
	if got := decodePromptText("\xff\xfe\x00\xd8"); got != "\ufffd" {
		t.Errorf("lone surrogate: got %q, want U+FFFD", got)
	}
}
