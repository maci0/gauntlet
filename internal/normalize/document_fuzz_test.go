// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// FuzzDocument drives Document, the multi-line sibling of Display that every
// prompt body passes through on its way to show-prompt and to an agent launch.
// FuzzDisplay pins the single-line contract; the document contract is the one
// the whole-string fast path can break silently: a clean verdict that
// Display would rewrite lets terminal-driving bytes through untouched, and a
// clean verdict on a dirty document at one byte position is exactly the
// class the fixed list in TestDocumentFastPathMatchesPerLineDisplay samples
// but cannot cover. The oracle is per-line Display itself: Document must
// equal it joined on '\n', hold no terminal-driving rune besides the line
// breaks it preserves, and carry exactly as many breaks as the input.
func FuzzDocument(f *testing.F) {
	seeds := []string{
		"",
		"plain\nsecond line\n",
		"café\n日本語\nemoji 👩‍💻",
		"clean first line\n\tsecond has a tab",
		"first\x00line\nsecond",
		"\x1b[31mred\nplain",
		"a\rb\nc\td\n\x7fdel",
		"invalid \xff bytes\nsecond \xfe\x80 line",
		" line separator\n  paragraph",
		"trailing spaces \nnext\tline\n",
		"\n\n\n",
		"no trailing newline",
		strings.Repeat("clean line\n", 8),
		strings.Repeat("\x1b[", 40) + "\n" + strings.Repeat("x", 40),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Document(s)
		if !utf8.ValidString(got) {
			t.Fatalf("Document(%q) = %q, invalid UTF-8", s, got)
		}
		for _, r := range got {
			if r == '\n' {
				continue
			}
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				t.Fatalf("Document(%q) = %q still carries terminal-driving %q", s, got, r)
			}
		}
		if n, want := strings.Count(got, "\n"), strings.Count(s, "\n"); n != want {
			t.Fatalf("Document(%q) holds %d line breaks, want %d", s, n, want)
		}
		// The fast path must agree with the split path per line: a clean
		// whole-string verdict that per-line Display would rewrite (the
		// escape case is guarded by Document's own ESC check, so the
		// reference passes each line through Display, which strips it).
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			lines[i] = Display(line)
		}
		if want := strings.Join(lines, "\n"); got != want {
			t.Fatalf("Document(%q) = %q, per-line Display reference %q", s, got, want)
		}
		// A document the reference leaves unchanged is clean by definition;
		// the predicate must claim it exactly when it also holds no ESC
		// (Document's separate fast-path guard), which keeps the fast
		// path's conservatism pinned in the other direction: a non-ASCII
		// clean line takes the Display path and stays safe, so only the
		// dirty direction is a soundness bug.
		unchanged := !strings.Contains(s, "\x1b") && strings.Join(lines, "\n") == s
		if documentClean(s) && !unchanged {
			t.Fatalf("documentClean(%q) = true but per-line Display rewrites it to %q", s, strings.Join(lines, "\n"))
		}
	})
}
