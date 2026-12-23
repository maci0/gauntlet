// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"regexp"
	"strings"
	"testing"
	"unicode"
)

// The patterns the scanners stand in for. A line is judged by the scanners
// alone in production; here the two must agree.
var (
	refAnsiRe = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]" +
		"|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)" +
		"|\x1b\\][^\x07\x1b]*$" +
		"|\x1b[@-Z\\\\-_]")
	refSpinnerRe  = regexp.MustCompile(`^[\s\p{Z}⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⣾⣽⣻⢿⡿⣟⣯⣷◐◓◑◒⠁⠂⠄⡀⢀⠠⠐⠈|/\-\\●○◎◌⣿▁▂▃▄▅▆▇█▏▎▍▌▋▊▉·．]*$`)
	refBoxRe      = regexp.MustCompile(`^[\s\p{Z}─│┌┐└┘├┤┬┴┼━┃┏┓┗┛┣┫┳┻╋╭╮╰╯═║╔╗╚╝╠╣╦╩╬▔▁]*$`)
	refPunctRe    = regexp.MustCompile(`^[\s\p{Z}|│┃⎿⏺•▌·:;,.\-_=+~^*]*$`)
	refGutterRe   = regexp.MustCompile(`^[\s\p{Z}]*(?:[|│┃⎿⏺•▌]+[\s\p{Z}]*)+`)
	refHeaderRe   = regexp.MustCompile(`^> [\s\p{Z}]*[^\s\p{Z}]+[\s\p{Z}]+·[\s\p{Z}]+[^\s\p{Z}]+[\s\p{Z}]*$`)
	refResultRe   = regexp.MustCompile(`^[\s\p{Z}]*(RESULT|PATH|RELEVANT|COMMIT|SUBJECT):`)
	refToolRe     = regexp.MustCompile(`(?i)^[\s\p{Z}✓✔✗✘⏺⎿·•>]*(bash|read|edit|write|grep|glob|list|search|patch|apply_patch|str_replace|multiedit|todowrite|todoread|webfetch|websearch|task|shell|exec)\b`)
	refProgressRe = regexp.MustCompile(`(?i)^[\s\p{Z}]*(reading|searching|scanning|thinking|indexing|analyzing|analysing|processing|loading|writing|compiling|running|checking|fetching|downloading|uploading|applying|saving|generating|querying|watching|waiting)\b`)
	refErrorRe    = regexp.MustCompile(`(?i)\b(error|failed|failure|exception|traceback|panic|fatal|refused|denied|timed out)\b`)
	refDiffRe     = regexp.MustCompile(`^(diff --git |index [0-9a-f]{4,}|--- (a/|/dev/null)|\+\+\+ (b/|/dev/null)|@@ .* @@|=== modified file)`)
)

// refLine cleans and classifies one line outside a diff.
func refLine(raw string) (string, Kind, string) {
	s := strings.TrimRight(raw, "\r\n")
	s = s[strings.LastIndexByte(s, '\r')+1:]
	s = strip(refAnsiRe.ReplaceAllString(s, ""), "    ", false)
	if rest := s[len(refGutterRe.FindString(s)):]; rest != "" {
		s = rest
	}
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	if refSpinnerRe.MatchString(s) || refBoxRe.MatchString(s) || refPunctRe.MatchString(s) {
		return "", Plain, ""
	}
	// (?i) folds the long s and the Kelvin sign too, but not \b after one.
	folded := strings.NewReplacer("\u017f", "s", "\u212a", "k").Replace(s)
	switch {
	case refDiffRe.MatchString(s):
		switch s[0] {
		case '+':
			return s, DiffAdd, ""
		case '-':
			return s, DiffDel, ""
		}
		return s, DiffMeta, ""
	case refHeaderRe.MatchString(folded):
		return s, Progress, ""
	case refResultRe.MatchString(folded):
		return s, Result, ""
	case refToolRe.MatchString(folded):
		return s, Tool, ""
	}
	if m := refProgressRe.FindStringSubmatch(folded); m != nil {
		return s, Progress, strings.ToLower(m[1])
	}
	if refErrorRe.MatchString(folded) {
		return s, Error, ""
	}
	return s, Plain, ""
}

func requireReferenceLine(t *testing.T, raw string) {
	t.Helper()
	wantText, wantKind, wantVerb := refLine(raw)
	text, ok := clean(raw)
	if text != wantText || ok != (wantText != "") {
		t.Fatalf("clean(%q) = %q, %v; reference %q", raw, text, ok, wantText)
	}
	if !ok {
		return
	}
	if kind, verb := New(Config{}).classify(text); kind != wantKind || verb != wantVerb {
		t.Fatalf("classify(%q) = %v, %q; reference %v, %q", text, kind, verb, wantKind, wantVerb)
	}
}

func FuzzLineMatchesReference(f *testing.F) {
	for _, s := range []string{
		"\x1b[32m✓\x1b[0m Read main.go", "| continuation", "│", "⏺ Bash(ls)", "  ⎿  \u00a0done", "· · ·", "⣾ loading", "╭──╮",
		"> build · ox-alpha-free", "> a quote · of more words", "  PATH: a.go: fixed", "10%\r50%\r\n", "a\xffb\tc\u202e",
		"index 1a2b3c4..5d6e7f8", "index of refraction", "@@ -1 +1 @@", "@@ @@", "--- a/x", "--- section", "+++ /dev/null",
	} {
		f.Add(s)
	}
	f.Fuzz(requireReferenceLine)
}

// Every word any pattern knows, in the spellings and the surroundings that
// decide a match: a word added to one list and not the other fails here.
func TestLineWordsMatchReference(t *testing.T) {
	wordRe := regexp.MustCompile(`[a-z_]{4,}( out)?`)
	words := map[string]bool{}
	for _, re := range []*regexp.Regexp{refToolRe, refProgressRe, refErrorRe} {
		for _, w := range wordRe.FindAllString(re.String(), -1) {
			words[w] = true
		}
	}
	for _, list := range []*wordList{&toolWords, &progressWords, &errorWords} {
		for first, bucket := range list {
			for _, w := range bucket {
				if !words[w] || int(w[0]) != first {
					t.Errorf("listed word %q under %q is not one of the reference's", w, rune(first))
				}
			}
		}
	}
	if len(words) != 51 {
		t.Errorf("the reference names %d words, want 51", len(words))
	}
	for w := range words {
		for _, spelled := range []string{w, strings.ToUpper(w), strings.ToUpper(w[:1]) + w[1:],
			strings.ReplaceAll(w, "s", "\u017f"), strings.ReplaceAll(w, "k", "\u212a")} {
			for _, before := range []string{"", "  ", "⏺ ", "✓ > ", "the ", "the-", "x", "_", "\u00e9", "é "} {
				for _, after := range []string{"", " files", "(x)", ":", "x", "_x", "9", "\u00e9", "…"} {
					requireReferenceLine(t, before+spelled+after)
				}
			}
		}
	}
}

func TestStripMatchesRegexReference(t *testing.T) {
	cases := []string{
		"",
		"plain ascii line",
		"with\ttab\tand\x7fdel",
		"\x1b",
		"\x1b[",
		"\x1b[31mred\x1b[0m",
		"\x1b[?25lhidden\x1b[?25h",
		// Every parameter byte ECMA-48 allows: the keyboard protocol switches
		// and colon-separated colors use the ones past the digits.
		"\x1b[>4;2mkeys\x1b[<u\x1b[=1;1u",
		"\x1b[38:2::255:0:0mcolor\x1b[m",
		"\x1b[0;1;38;5;196mcolor\x1b[m",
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
		wantTabs := strip(refAnsiRe.ReplaceAllString(s, ""), "    ", false)
		if got := strip(s, "    ", true); got != wantTabs {
			t.Errorf("strip(%q) = %q, want %q", s, got, wantTabs)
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
