// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
)

// The patterns the scanners stand in for. A line is judged by the scanners
// alone in production; here the two must agree.
var (
	refSpinnerRe  = regexp.MustCompile(`^[\s\p{Z}⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⣾⣽⣻⢿⡿⣟⣯⣷◐◓◑◒⠁⠂⠄⡀⢀⠠⠐⠈|/\-\\●○◎◌⣿▁▂▃▄▅▆▇█▏▎▍▌▋▊▉·．]*$`)
	refBoxRe      = regexp.MustCompile(`^[\s\p{Z}─│┌┐└┘├┤┬┴┼━┃┏┓┗┛┣┫┳┻╋╭╮╰╯═║╔╗╚╝╠╣╦╩╬▔▁]*$`)
	refPunctRe    = regexp.MustCompile(`^[\s\p{Z}|│┃⎿⏺•▌·:;,.\-_=+~^*]*$`)
	refGutterRe   = regexp.MustCompile(`^[\s\p{Z}]*(?:[|│┃⎿⏺•▌]+[\s\p{Z}]*)+`)
	refHeaderRe   = regexp.MustCompile(`^>\s+\S+\s+·\s+\S+\s*$`)
	refResultRe   = regexp.MustCompile(`^[\s\p{Z}]*(RESULT|PATH|RELEVANT|COMMIT|SUBJECT):`)
	refToolRe     = regexp.MustCompile(`(?i)^[\s\p{Z}✓✔✗✘⏺⎿·•>]*(bash|read|edit|write|grep|glob|list|search|patch|apply_patch|str_replace|multiedit|todowrite|todoread|webfetch|websearch|task|shell|exec)\b`)
	refProgressRe = regexp.MustCompile(`(?i)^[\s\p{Z}]*(reading|searching|scanning|thinking|indexing|analyzing|analysing|processing|loading|writing|compiling|running|checking|fetching|downloading|uploading|applying|saving|generating|querying|watching|waiting)\b`)
	refErrorRe    = regexp.MustCompile(`(?i)\b(error|failed|failure|exception|traceback|panic|fatal|refused|denied|timed out)\b`)
	refDiffRe     = regexp.MustCompile(`^(diff --git |index [0-9a-f]{4,}|--- (a/|/dev/null)|\+\+\+ (b/|/dev/null)|@@ .* @@|=== modified file)`)
)

// dropAnsi repairs first: the halves of a character an escape sequence splits
// are two bad bytes, not a character once the sequence is gone.
func dropAnsi(s string) string {
	return refAnsiRe.ReplaceAllString(Repair(s), "")
}

// refLine cleans and classifies one line outside a diff.
func refLine(raw string) (string, Kind, string) {
	s := strings.TrimRight(raw, "\r\n")
	s = s[strings.LastIndexByte(s, '\r')+1:]
	s = strip(dropAnsi(s), 0, "    ", false)
	if rest := s[len(refGutterRe.FindString(s)):]; rest != "" {
		s = rest
	}
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	if refSpinnerRe.MatchString(s) || refBoxRe.MatchString(s) || refPunctRe.MatchString(s) {
		return "", Plain, ""
	}
	switch {
	case refDiffRe.MatchString(s):
		switch s[0] {
		case '+':
			return s, DiffAdd, ""
		case '-':
			return s, DiffDel, ""
		}
		return s, DiffMeta, ""
	case refHeaderRe.MatchString(s):
		return s, Progress, ""
	case refResultRe.MatchString(s):
		return s, Result, ""
	// Tool words are compared as ASCII, without the two runes (?i) adds.
	case refToolRe.MatchString(strings.NewReplacer("\u017f", "?", "\u212a", "?").Replace(s)):
		return s, Tool, ""
	}
	if m := refProgressRe.FindStringSubmatch(s); m != nil {
		return s, Progress, strings.ToLower(m[1])
	}
	if refErrorRe.MatchString(s) {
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
		"caf\u00e9: the build failed", "\u017fearching files", "proce\u017fsing files", "chec\u212aing files",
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
	for _, w := range slices.Concat(toolWords, progressWords, errorWords) {
		if !words[w] {
			t.Errorf("listed word %q is not one of the reference's", w)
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
