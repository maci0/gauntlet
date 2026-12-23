// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"bytes"
	"strings"
	"testing"
)

// TestDisplayWriterMatchesPerLineDisplay pins DisplayWriter's chunked
// streaming form to the scalar per-line Display reference: feeding the
// same bytes whole, byte at a time, and in ragged chunks must each
// produce exactly Display applied line by line (a trailing partial line
// shown by Flush), including empty lines and a line split across writes.
// DisplayWriter is the shipped form (child output goes through it); a
// held append or a cut that drops, doubles, or splices a line at a
// write boundary passes whole-line tests and must fail here.
func TestDisplayWriterMatchesPerLineDisplay(t *testing.T) {
	ref := func(s string) string {
		if s == "" {
			return ""
		}
		trailingNL := strings.HasSuffix(s, "\n")
		lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
		for i, line := range lines {
			lines[i] = Display(line)
		}
		out := strings.Join(lines, "\n")
		if trailingNL {
			out += "\n"
		}
		return out
	}
	feed := func(t *testing.T, chunks ...string) string {
		t.Helper()
		var dst bytes.Buffer
		w := NewDisplayWriter(&dst)
		for _, c := range chunks {
			if n, err := w.Write([]byte(c)); err != nil || n != len(c) {
				t.Fatalf("Write(%q) = %d, %v, want %d, nil", c, n, err, len(c))
			}
		}
		if err := w.Flush(); err != nil {
			t.Fatalf("Flush: %v", err)
		}
		return dst.String()
	}
	cases := []struct {
		name   string
		input  string
		chunks []string
	}{
		{"empty", "", nil},
		{"single clean line", "plain line\n", []string{"plain line\n"}},
		{"clean then dirty", "plain\n\x1b[31mred\n", []string{"plain\n\x1b[31mred\n"}},
		{"dirty split across writes", "\x1b[31mred\nplain\n", []string{"\x1b[31m", "red\npla", "in\n"}},
		{"clean split across writes", "hello world\nsecond\n", []string{"hel", "lo wor", "ld\nsecond\n"}},
		{"multiple lines one write", "a\nb\nc\n", []string{"a\nb\nc\n"}},
		{"blank lines", "\n\na\n\n", []string{"\n", "\na\n", "\n"}},
		{"no trailing newline", "first\npartial tail", []string{"first\npartial ", "tail"}},
		{"only partial", "unterminated", []string{"unter", "minated"}},
		{"control in tail", "ok\nbad\x01here", []string{"ok\nbad\x01", "here"}},
		{"tab and invalid utf8", "a\tb\n\xffbad\n", []string{"a\tb\n\xff", "bad\n"}},
		{"crlf split", "one\r\ntwo\r\n", []string{"one\r", "\ntwo\r\n"}},
		{"empty writes between", "a\nb\n", []string{"", "a\n", "", "b\n", ""}},
		{"newline only chunks", "x\ny\n", []string{"x", "\n", "y", "\n"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := ref(tc.input)
			if got := feed(t, tc.chunks...); got != want {
				t.Errorf("chunked writes = %q, per-line Display reference %q", got, want)
			}
			// Byte-at-a-time feeding is the worst split: no write
			// boundary may line up with a newline.
			var singles []string
			for i := 0; i < len(tc.input); i++ {
				singles = append(singles, tc.input[i:i+1])
			}
			if got := feed(t, singles...); got != want {
				t.Errorf("byte-at-a-time writes = %q, per-line Display reference %q", got, want)
			}
		})
	}
}

type countingWriter struct {
	buf    bytes.Buffer
	writes int
}

func (w *countingWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.buf.Write(p)
}

// A child's output arrives in chunks of many lines. Each chunk goes to the
// terminal in one write, not one per line, and a chunk that completes no line
// in none.
func TestDisplayWriterWritesOncePerChunk(t *testing.T) {
	var dst countingWriter
	w := NewDisplayWriter(&dst)
	for _, chunk := range []string{strings.Repeat("indexed a.go\n", 500), "par", "tial", " line\nnext\n\ntail"} {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if dst.writes != 2 {
		t.Errorf("%d writes for two chunks that complete a line, want 2", dst.writes)
	}
	if want := strings.Repeat("indexed a.go\n", 500) + "partial line\nnext\n\n"; dst.buf.String() != want {
		t.Errorf("wrote %d bytes, want %d", dst.buf.Len(), len(want))
	}
}
