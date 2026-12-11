// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"strings"
	"testing"
)

// TestDocumentFastPathMatchesPerLineDisplay pins Document's whole-string
// fast path (no ESC and documentClean) to scalar per-line Display, and
// documentClean itself to the same reference: a clean document must be
// returned unchanged, and any byte needing a rewrite (tab, control,
// formatting, invalid UTF-8) anywhere must reach the split path.
// Display stays the reference, not a reimplementation of its scan.
func TestDocumentFastPathMatchesPerLineDisplay(t *testing.T) {
	refDocument := func(s string) string {
		if !strings.Contains(s, "\n") {
			return Display(s)
		}
		lines := strings.Split(s, "\n")
		for i, line := range lines {
			lines[i] = Display(line)
		}
		return strings.Join(lines, "\n")
	}
	inputs := []string{
		"",
		"plain",
		"a\nb\nc",
		"a\n\nb",
		"one\n",
		"\n",
		"hello world\nsecond line here",
		"café\nrésumé",
		"é\né",
		"日本語\nテキスト",
		"a\tb\nc",
		"a\nb\tc",
		"\t\n\t",
		"a\n\x00b",
		"a\x00b\nc",
		"a\rb\nc",
		"a\nb\rc",
		"a\xffb\nc",
		"a\nb\xffc",
		"\xff\n\xff",
		"a\nuser evil",
		"must evil\nplain",
		"a\n\u2028x",
		"x\u2029y\nz",
		"\x1b[31ma\nb",
		"line1\nline2 with \x1b[31mred\nline3",
		"tilde ~ and DEL \x7f\nsecond \x7f line",
		"trailing space \nnext ",
		strings.Repeat("clean line of text\n", 8),
	}
	for _, in := range inputs {
		if got, want := Document(in), refDocument(in); got != want {
			t.Errorf("Document(%q) = %q, per-line Display reference %q", in, got, want)
		}
		wantClean := refDocument(in) == in && !strings.Contains(in, "\x1b")
		if got := documentClean(in); got != wantClean {
			t.Errorf("documentClean(%q) = %v, want %v", in, got, wantClean)
		}
	}
}

// TestDisplayCleanMatchesDisplay pins displayClean, the predicate behind
// DisplayWriter's whole-line pass-through, to Display itself. The fast
// path is conservative (printable ASCII only), so the contract is one
// direction: clean must mean Display-unchanged, and every ASCII line
// Display rewrites must be dirty. A clean verdict Display would rewrite
// would write hostile bytes through untouched; a non-ASCII line Display
// preserves simply takes the Display path, which is safe.
func TestDisplayCleanMatchesDisplay(t *testing.T) {
	inputs := []string{
		"",
		"plain text here",
		"tilde ~ ok",
		"trailing space ",
		"with\ttab",
		"café line",
		"a\xffb",
		"del \x7f here",
		"carriage\rreturn",
		"\x1b[31mred",
		"user evil",
		"bell\ahere",
		strings.Repeat("x", 300),
	}
	for _, in := range inputs {
		clean := displayClean([]byte(in))
		unchanged := Display(in) == in
		// Soundness for every input: clean implies Display-unchanged.
		if clean && !unchanged {
			t.Errorf("displayClean(%q) = true but Display rewrites it to %q", in, Display(in))
		}
		// Completeness on ASCII, where the predicate claims its
		// pass-through: Display-unchanged and clean must agree.
		if isASCIIString(in) && clean != unchanged {
			t.Errorf("displayClean(%q) = %v, ASCII Display-unchanged = %v (Display=%q)", in, clean, unchanged, Display(in))
		}
	}
	// Both directions exercised on ASCII inputs present above.
	if !displayClean([]byte("plain")) || displayClean([]byte("with\ttab")) {
		t.Fatalf("displayClean lost a direction on ASCII probes")
	}
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
