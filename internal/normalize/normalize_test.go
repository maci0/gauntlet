// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"bytes"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"
)

// push feeds lines and returns every emitted text, flushing at the end.
func push(n *Normalizer, lines ...string) []Line {
	var out []Line
	for _, l := range lines {
		out = append(out, n.Push(l)...)
	}
	return append(out, n.Flush()...)
}

func texts(lines []Line) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.Text)
	}
	return out
}

func kinds(lines []Line) []Kind {
	out := make([]Kind, 0, len(lines))
	for _, l := range lines {
		out = append(out, l.Kind)
	}
	return out
}

func TestDropsNoise(t *testing.T) {
	cases := map[string]string{
		"empty":                     "",
		"spaces":                    "   ",
		"spinner":                   "⠋",
		"spinner run":               "  ⠙ ⠹ ⠸ ",
		"box drawing":               "╭──────────╮",
		"box drawing unicode space": "╭───\u00a0──────╮",
		"unicode spaces":            "\u00a0\u3000   ",
		"spinner unicode space":     "  ⠙\u00a0⠹ ⠸ ",
		"bullets":                   "· · ·",
		"ansi only":                 "\x1b[2K\x1b[1G",
		"osc title":                 "\x1b]0;claude\x07",
		"block ramp":                "▁▂▃▄▅▆▇█",
		"control only":              "\x00\x01\x02",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if got := push(New(Config{}), in); len(got) != 0 {
				t.Fatalf("expected %q to be dropped, got %q", in, texts(got))
			}
		})
	}
}

func TestStripsEscapesKeepsText(t *testing.T) {
	got := push(New(Config{}), "\x1b[32m✓\x1b[0m Read \x1b[1mmain.go\x1b[0m")
	if len(got) != 1 {
		t.Fatalf("want 1 line, got %d: %q", len(got), texts(got))
	}
	if want := "✓ Read main.go"; got[0].Text != want {
		t.Fatalf("got %q, want %q", got[0].Text, want)
	}
	if got[0].Kind != Tool {
		t.Fatalf("got kind %v, want Tool", got[0].Kind)
	}
}

func TestCarriageReturnKeepsLastSegment(t *testing.T) {
	// A progress line rewritten in place: only what the terminal would show
	// survives.
	got := push(New(Config{}), "downloading 10%\rdownloading 55%\rdownloading 100%")
	if len(got) != 1 || got[0].Text != "downloading 100%" {
		t.Fatalf("got %q, want [downloading 100%%]", texts(got))
	}
}

func TestCollapsesConsecutiveDuplicates(t *testing.T) {
	got := push(New(Config{}), "same", "same", "same", "different")
	if len(got) != 2 {
		t.Fatalf("want 2 lines, got %q", texts(got))
	}
	if got[0].Repeat != 3 {
		t.Fatalf("want repeat 3, got %d", got[0].Repeat)
	}
	if got[1].Text != "different" || got[1].Repeat != 1 {
		t.Fatalf("unexpected second line: %+v", got[1])
	}
}

func TestDuplicateAndSuppressedCountsSaturate(t *testing.T) {
	n := New(Config{})
	n.Push("same")
	n.pendCount = math.MaxInt
	n.Push("same")
	if n.pendCount != math.MaxInt {
		t.Fatalf("pendCount wrapped to %d, want saturated MaxInt", n.pendCount)
	}
	if got := n.Flush(); len(got) != 1 || got[0].Repeat != math.MaxInt {
		t.Fatalf("Flush after saturation = %+v, want one line with Repeat MaxInt", got)
	}
	now := time.Unix(0, 0)
	m := New(Config{MaxLinesPerSec: 1, Now: func() time.Time { return now }})
	m.Push("first")
	m.suppressed = math.MaxInt
	m.Push("second")
	if m.suppressed != math.MaxInt {
		t.Fatalf("suppressed wrapped to %d, want saturated MaxInt", m.suppressed)
	}
}

func TestCollapsesProgressByVerb(t *testing.T) {
	got := push(New(Config{}),
		"Reading src/a.go", "Reading src/b.go", "Reading src/c.go",
		"Searching for callers", "Reading src/d.go")
	want := []string{"Reading src/a.go", "Searching for callers", "Reading src/d.go"}
	if strings.Join(texts(got), "|") != strings.Join(want, "|") {
		t.Fatalf("got %q, want %q", texts(got), want)
	}
}

func TestRateLimitSummarizes(t *testing.T) {
	now := time.Unix(0, 0)
	n := New(Config{MaxLinesPerSec: 2, Now: func() time.Time { return now }})
	var out []Line
	for i := range 10 {
		out = append(out, n.Push(strings.Repeat("x", i+1))...)
	}
	out = append(out, n.Flush()...)
	// Two lines pass the window, the rest are summarized in one note.
	want := "x|xx|… 8 lines suppressed (rate limit)"
	if got := strings.Join(texts(out), "|"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRateLimitWindowStartsAtFirstLine(t *testing.T) {
	for _, start := range []time.Time{
		{},
		time.Time{}.Add(500 * time.Millisecond),
		time.Unix(0, 0),
	} {
		t.Run(start.String(), func(t *testing.T) {
			now := start
			n := New(Config{MaxLinesPerSec: 1, Now: func() time.Time { return now }})
			var out []Line
			out = append(out, n.Push("first")...)
			now = start.Add(750 * time.Millisecond)
			out = append(out, n.Push("suppressed")...)
			now = start.Add(time.Second)
			out = append(out, n.Push("next window")...)
			out = append(out, n.Flush()...)
			want := "first|next window|… 1 line suppressed (rate limit)"
			if got := strings.Join(texts(out), "|"); got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}

func TestRateLimitClockStepBackward(t *testing.T) {
	start := time.Unix(100, 0)
	now := start
	n := New(Config{MaxLinesPerSec: 1, Now: func() time.Time { return now }})
	var out []Line
	out = append(out, n.Push("line 1")...)
	// Clock steps backward (NTP step or manual clock change)
	now = start.Add(-10 * time.Second)
	out = append(out, n.Push("line 2")...)
	out = append(out, n.Flush()...)
	want := "line 1|line 2"
	if got := strings.Join(texts(out), "|"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		in   string
		want Kind
	}{
		{"RESULT: changed=3", Result},
		{"PATH: internal/x.go: fixed the leak", Result},
		{"RELEVANT: sec-review: has auth code", Result},
		{"Bash(go test ./...)", Tool},
		{"Error: cannot open file", Error},
		{"the build failed", Error},
		{"Analyzing the module graph", Progress},
		{"just some narration", Plain},
		{"terror haunts the pantry: terror", Plain},
		{"a timeout builds the tower: timeout", Plain},
	}
	for _, c := range cases {
		got := push(New(Config{}), c.in)
		if len(got) != 1 {
			t.Fatalf("%q was dropped", c.in)
		}
		if got[0].Kind != c.want {
			t.Errorf("%q: got kind %v, want %v", c.in, got[0].Kind, c.want)
		}
	}
}

// TestClassifyPrefiltersCoverPatterns pins the classify prefilters: one line
// per anchored shape whose regex must still fire, so a word added to a regex
// alternation without its prefilter list fails here rather than silently
// downgrading the line to Plain.
func TestClassifyPrefiltersCoverPatterns(t *testing.T) {
	for _, c := range []struct {
		in   string
		kind Kind
		verb string
	}{
		{"RESULT: changed=3", Result, ""},
		{"  PATH: internal/x.go: fixed", Result, ""},
		{"RELEVANT: sec-review: has auth code", Result, ""},
		{"COMMIT: abc1234", Result, ""},
		{"SUBJECT: the subject", Result, ""},
		{"Bash(go test ./...)", Tool, ""},
		{"\u2022 Read src/main.rs", Tool, ""},
		{"\u23fa Bash(go test ./...)", Tool, ""},
		{"> build \u00b7 ox-alpha-free", Progress, ""},
		{"Analyzing the module graph", Progress, "analyzing"},
		{"reading files", Progress, "reading"},
		{"  Searching for callers", Progress, "searching"},
	} {
		n := New(Config{})
		kind, verb := n.classify(c.in)
		if kind != c.kind || verb != c.verb {
			t.Errorf("classify(%q) = (%v, %q), want (%v, %q)", c.in, kind, verb, c.kind, c.verb)
		}
	}
	if kind, _ := New(Config{}).classify("readable code"); kind != Plain {
		t.Errorf("classify(%q) = %v, want Plain", "readable code", kind)
	}
}

// TestMaybeErrorCoversErrorWords pins the prefilter contract: every word the
// error regex matches must trip maybeError, or classify silently downgrades
// Error lines to Plain.
func TestMaybeErrorCoversErrorWords(t *testing.T) {
	words := []string{"error", "failed", "failure", "exception", "traceback", "panic", "fatal", "refused", "denied", "timed out"}
	for _, w := range words {
		for _, s := range []string{w, "x " + w + " y", strings.ToUpper(w)} {
			if !maybeError(s) {
				t.Errorf("maybeError(%q) = false, errorRe matches", s)
			}
			if got := push(New(Config{}), "msg "+s); len(got) != 1 || got[0].Kind != Error {
				t.Errorf("classify(%q) = %+v, want Error", s, got)
			}
		}
	}
	// Go's (?i) folds ſ (U+017F) to s and K (U+212A) to k, so a word spelled
	// with either can still match errorRe. Wherever errorRe matches, the
	// prefilter must trip, or classify downgrades it to Plain: substitute
	// each at every position, not just the spot that happens to trip. A
	// substitution errorRe rejects (a trailing K breaks its \b) asks
	// nothing of the prefilter.
	for _, w := range words {
		runes := []rune(w)
		for i, r := range runes {
			var alt rune
			switch r {
			case 's':
				alt = '\u017f'
			case 'k':
				alt = '\u212a'
			default:
				continue
			}
			cp := append([]rune(nil), runes...)
			cp[i] = alt
			s := string(cp)
			if errorRe().MatchString("msg " + s) {
				if !maybeError(s) {
					t.Errorf("maybeError(%q) = false, errorRe matches %q", s, w)
				}
				if got := push(New(Config{}), "msg "+s); len(got) != 1 || got[0].Kind != Error {
					t.Errorf("classify(%q) = %+v, want Error", s, got)
				}
			}
		}
	}
}

// A non-ASCII rune that folds to no ASCII letter skips the error regex
// entirely, so classifying an accented line costs the ASCII line price.
// The fold tables above keep the folds tripping; this pins the skip: the
// line is errorRe-clean, and an error word behind the accent still fires.
func TestMaybeErrorSkipsNonASCIIWithoutFold(t *testing.T) {
	if maybeError("café résumé — no problems here") {
		t.Fatal("maybeError tripped on a line no error word folds into")
	}
	if kind, _ := New(Config{}).classify("café: the build failed"); kind != Error {
		t.Fatalf("classify = %v, want Error", kind)
	}
}

func TestSanitizeStripsBidiAndControls(t *testing.T) {
	// U+202E reverses everything after it on a terminal, and BEL rings it:
	// both must vanish while the visible text and the tab's spacing survive.
	in := "safe\u202ecodename\ttab"
	if got, want := Sanitize(in), "safecodename tab"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// A file name off a Unix filesystem may hold bytes that are not UTF-8 at all.
// They are repaired the same way whether or not a control character sits
// beside them: the answer must not depend on the rest of the string, and JSON
// rewrites them to U+FFFD wherever a run keeps one.
func TestSanitizeRepairsInvalidUTF8(t *testing.T) {
	const bad = string(utf8.RuneError)
	cases := map[string]string{
		"a\xffb":     "a" + bad + "b",
		"caf\xe9.md": "caf" + bad + ".md",
		// One replacement character per bad byte: that is what decoding the
		// string yields, not one per run of them.
		"\xff\xfe\xfd": bad + bad + bad,
	}
	for in, want := range cases {
		got := Sanitize(in)
		if got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
	}
	// The same bytes beside a control character: both are dealt with, and the
	// answer for the invalid bytes does not change.
	if got, want := Sanitize("a\xff\x01b"), "a�b"; got != want {
		t.Errorf("Sanitize = %q, want %q", got, want)
	}
	if got := Display("a\xffb\x1b[31m"); got != "a�b" {
		t.Errorf("Display = %q, want %q", got, "a�b")
	}
}

func TestTruncatesVeryLongLines(t *testing.T) {
	got := push(New(Config{MaxWidth: 10}), strings.Repeat("a", 500))
	if len(got) != 1 {
		t.Fatal("line dropped")
	}
	// Ten a's and the ellipsis that marks the cut.
	if want := strings.Repeat("a", 10) + "…"; got[0].Text != want {
		t.Fatalf("got %q, want %q", got[0].Text, want)
	}
}

// Real output shapes seen from the agent CLIs, kept as a table so a new agent
// can be added by pasting a line rather than reading the regexes.
func TestAgentSpecificNoise(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // "" means the line should be dropped
		kind Kind
	}{
		// opencode prints bare resets between blocks, and a session header.
		{"opencode reset", "\x1b[0m", "", Plain},
		{"opencode header", "> build · ox-alpha-free", "> build · ox-alpha-free", Progress},
		{"opencode gutter tool", "|  Read  internal/app.go", "Read  internal/app.go", Tool},
		{"opencode gutter text", "|  found three callers", "found three callers", Plain},
		{"opencode empty gutter", "|", "", Plain},
		{"opencode gutter rule", "|  ----------", "", Plain},
		// claude marks tool calls with a bullet and results with a corner.
		{"claude tool", "⏺ Bash(go test ./...)", "Bash(go test ./...)", Tool},
		{"claude result gutter", "⎿  ok  github.com/x/y  0.2s", "ok  github.com/x/y  0.2s", Plain},
		// codex indents with a middle dot.
		{"codex bullet", "• Read src/main.rs", "Read src/main.rs", Tool},
		// The protocol lines every agent must end with survive untouched.
		{"result line", "RESULT: changed=2", "RESULT: changed=2", Result},
		// Tabs become spaces even when no other control character would
		// otherwise send the line through the rewrite.
		{"tab alignment", "a\tb", "a    b", Plain},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := push(New(Config{}), c.in)
			if c.want == "" {
				if len(got) != 0 {
					t.Fatalf("expected %q to be dropped, got %q", c.in, texts(got))
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("expected one line from %q, got %q", c.in, texts(got))
			}
			if got[0].Text != c.want {
				t.Fatalf("got %q, want %q", got[0].Text, c.want)
			}
			if got[0].Kind != c.kind {
				t.Fatalf("%q: got kind %v, want %v", c.in, got[0].Kind, c.kind)
			}
		})
	}
}

func TestRepeatedSessionHeaderCollapses(t *testing.T) {
	got := push(New(Config{}),
		"> build · ox-alpha-free",
		"> build · ox-alpha-free",
		"doing work",
		"> build · ox-alpha-free")
	// The second header collapses into the first (same verb), the third prints
	// again because plain work cleared the verb.
	want := "> build · ox-alpha-free|doing work|> build · ox-alpha-free"
	if joined := strings.Join(texts(got), "|"); joined != want {
		t.Fatalf("got %q, want %q", joined, want)
	}
}

func TestGutterDoesNotEatRealContent(t *testing.T) {
	// A pipe inside a command is data, not a gutter.
	got := push(New(Config{}), "Bash(rg foo | head -3)")
	if len(got) != 1 || got[0].Text != "Bash(rg foo | head -3)" {
		t.Fatalf("mangled a real pipe: %q", texts(got))
	}
}

func TestUnifiedDiffIsClassifiedBySign(t *testing.T) {
	n := New(Config{})
	lines := []string{
		"Here is the patch:",
		"diff --git a/main.go b/main.go",
		"index 1234567..89abcde 100644",
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -10,7 +10,7 @@ func main() {",
		" unchanged context",
		"-\tfmt.Println(\"old\")",
		"+\tfmt.Println(\"new\")",
		"\\ No newline at end of file",
	}
	var got []Line
	for _, l := range lines {
		got = append(got, n.Push(l)...)
	}
	got = append(got, n.Flush()...)

	want := []Kind{Plain, DiffMeta, DiffMeta, DiffDel, DiffAdd, DiffMeta, Plain, DiffDel, DiffAdd, DiffMeta}
	if len(got) != len(want) {
		t.Fatalf("got %d lines, want %d: %q", len(got), len(want), texts(got))
	}
	for i := range want {
		if got[i].Kind != want[i] {
			t.Errorf("line %d (%q): got kind %v, want %v", i, got[i].Text, got[i].Kind, want[i])
		}
	}
}

func TestClassifyDiffEmptyLineInDiffMode(t *testing.T) {
	n := New(Config{})
	n.Push("diff --git a/main.go b/main.go")
	if k, ok := n.classifyDiff(""); ok || k != Plain {
		t.Fatalf("classifyDiff empty in diff mode = (%v, %v), want (Plain, false)", k, ok)
	}
}

func TestProseIsNotMistakenForADiff(t *testing.T) {
	// Bullet lists and CLI flags start with a dash but are not deletions.
	// Push holds a line back until the next one arrives (duplicate
	// collapsing), so the whole batch is fed and then flushed.
	got := push(New(Config{}),
		"- checked the config loader",
		"-v enables verbose output",
		"+1 to that approach")
	want := []Kind{Plain, Plain, Plain}
	if !slices.Equal(kinds(got), want) {
		t.Fatalf("got kinds %v for %q, want %v", kinds(got), texts(got), want)
	}
}

func TestDiffModeEndsAtProse(t *testing.T) {
	n := New(Config{})
	feed := []string{
		"@@ -1,2 +1,2 @@",
		"-old line",
		"+new line",
		"That fixes the leak.", // leaves diff mode
		"- and here is a bullet",
	}
	var got []Line
	for _, l := range feed {
		got = append(got, n.Push(l)...)
	}
	got = append(got, n.Flush()...)
	// The hunk marker enters diff mode; the prose line after the diff leaves it,
	// so the bullet that follows is prose again.
	want := []Kind{DiffMeta, DiffDel, DiffAdd, Plain, Plain}
	if !slices.Equal(kinds(got), want) {
		t.Fatalf("got kinds %v for %q, want %v", kinds(got), texts(got), want)
	}
}

// Display strips what drives a terminal, and the visible text is what every
// caller depends on, so each case pins the exact output: a Display that
// returned nothing for a string holding a control byte would satisfy "no control
// rune survives" while destroying the line.
func TestDisplayStripsTerminalDrivingBytes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain text", "RESULT: changed=3", "RESULT: changed=3"},
		{"csi colors", "\x1b[32mok\x1b[0m", "ok"},
		{"cursor moves", "\x1b[2K\x1b[1G\x1b[31;1mx", "x"},
		{"osc title", "\x1b]0;pwned\x07after", "after"},
		{"osc st", "\x1b]8;;http://x\x1b\\link", "link"},
		{"unterminated osc", "before\x1b]8;;http://evil", "before"},
		{"unterminated osc title", "\x1b]0;pwned", ""},
		{"controls", "a\x00\x01\x07b", "ab"},
		{"bidi override", "user\u202Eevil", "userevil"},
		{"zero widths", "hidden\u200binvisible\uFEFF!", "hiddeninvisible!"},
		// A tab becomes one space here, not the four a Normalizer line keeps.
		{"tab", "a\tb", "a b"},
		// A complete sequence whose terminator never arrives still loses the
		// whole thing: the ESC byte can never reach the terminal.
		{"unterminated", "\x1b[31mno reset", "no reset"},
		{"charset reset", "\x1b(B\x1b[mdone", "done"},
		{"cursor and keypad", "\x1b7save\x1b8\x1b=x\x1b>", "savex"},
		{"device control", "\x1bPq#0;2;0\x1b\\after\x1b_Gf=100;AAAA\x1b\\", "after"},
		{"lone esc", "before\x1bafter", "beforeafter"},
		// A raw 0x9b byte is not valid UTF-8, so it is repaired to U+FFFD
		// rather than stripped as C1.
		{"c1 controls", "a\x9bb", "a\uFFFDb"},
		// Display does not split on carriage return the way clean() does: both
		// segments are visible text.
		{"carriage return", "left\rright", "leftright"},
		{"line separator", "line\u2028split", "linesplit"},
		{"paragraph separator", "para\u2029split", "parasplit"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Display(c.in); got != c.want {
				t.Fatalf("Display(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// Document sanitizes a multi-line prompt the way Display sanitizes a line and
// keeps the line breaks. --show-prompt prints it, and a prompt folded onto one
// line is unreadable: the whole point of the flag is the text an agent would
// receive. What must not survive is unchanged from Display.
func TestDocumentKeepsLineStructure(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"single line", "one\n", "one\n"},
		{"blank lines kept", "a\n\nb", "a\n\nb"},
		{"line structure kept", "a\nb\nc", "a\nb\nc"},
		// A hostile body must still lose what drives the terminal, on either
		// side of the break.
		{"escape across lines", "\x1b[31ma\n\x1b[0mb", "a\nb"},
		{"control on one line", "a\n\x00b\nc", "a\nb\nc"},
		{"bidi override on one line", "a\nuser\u202Eevil\nb", "a\nuserevil\nb"},
		// The carriage return Display folds away stays folded: it is a
		// same-line overwrite byte, not a line separator here.
		{"carriage return", "a\nleft\rright", "a\nleftright"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Document(c.in); got != c.want {
				t.Fatalf("Document(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestClipKeepsGraphemesIntact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		width int
		want  string
	}{
		{"accent", "abe\u0301xyz", 3, "ab"},
		{"flag", "ab🇵🇱xyz", 3, "ab"},
		{"variation selector", "ab\u2708\ufe0fxyz", 3, "ab"},
		{"skin tone", "ab👍🏽xyz", 3, "ab"},
		{"joined emoji", "ab👩\u200d💻xyz", 4, "ab"},
		{"cluster fits", "abe\u0301xyz", 4, "abe\u0301"},
		{"exact fit", "abe\u0301", 4, "abe\u0301"},
		{"oversized cluster", "e\u0301\u0302x", 2, ""},
		{"zero width", "abc", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Clip(tc.input, tc.width); got != tc.want {
				t.Fatalf("Clip(%q, %d) = %q, want %q", tc.input, tc.width, got, tc.want)
			}
		})
	}
}

// FirstClusterCap is the byte-cap sibling Clip's tests cannot cover: it
// backs capInstruction, the only bound on a code-built --append pasted
// into every prompt. Its contract differs from Clip's in both units
// (bytes, not code points) and degenerate caps (max<=0 returns s whole,
// where Clip returns ""). Replacing its walk with the rune-boundary cut
// Clip once used kept the existing prompt tests green -- the combining-
// acute case there is also a rune boundary -- while splitting a ZWJ
// sequence or a flag at the cap. Pin the byte counts directly: a
// half-flag or a bare woman emoji at the boundary is the bug.
func TestFirstClusterCapCutsOnGraphemeBoundaryInBytes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		max   int
		want  string
	}{
		{"zwj under cap", "ab\U0001F469\u200d\U0001F4BBxyz", 11, "ab"},
		{"zwj still under cap", "ab\U0001F469\u200d\U0001F4BBxyz", 10, "ab"},
		{"zwj fits exactly", "ab\U0001F469\u200d\U0001F4BBxyz", 13, "ab\U0001F469\u200d\U0001F4BB"},
		{"zwj plus tail", "ab\U0001F469\u200d\U0001F4BBxyz", 14, "ab\U0001F469\u200d\U0001F4BBx"},
		{"flag under cap", "ab\U0001F1F5\U0001F1F1xyz", 9, "ab"},
		{"flag fits exactly", "ab\U0001F1F5\U0001F1F1xyz", 10, "ab\U0001F1F5\U0001F1F1"},
		{"accent under cap", "abe\u0301xyz", 4, "ab"},
		{"accent fits exactly", "abe\u0301xyz", 5, "abe\u0301"},
		{"oversized first cluster", "\U0001F469\u200d\U0001F4BB", 8, ""},
		{"zero cap is a no-op", "abc", 0, "abc"},
		{"negative cap is a no-op", "abc", -1, "abc"},
		{"within cap", "abc", 3, "abc"},
		{"empty", "", 5, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := FirstClusterCap(tc.input, tc.max)
			if got != tc.want {
				t.Fatalf("FirstClusterCap(%q, %d) = %q (%d bytes), want %q (%d bytes)", tc.input, tc.max, got, len(got), tc.want, len(tc.want))
			}
			if !utf8.ValidString(got) {
				t.Errorf("FirstClusterCap(%q, %d) = %q, which is not valid UTF-8", tc.input, tc.max, got)
			}
		})
	}
}

func TestTruncateKeepsUTF8Intact(t *testing.T) {
	in := "héllo wörld"
	got := Truncate(in, 6)
	if want := "héllo …"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if Truncate(in, 100) != in {
		t.Fatal("short string was modified")
	}
	if Truncate(in, 1) != in {
		t.Fatal("degenerate width must be a no-op")
	}
}

func TestTruncateKeepsGraphemesIntact(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		width int
		want  string
	}{
		{"accent", "abe\u0301xyz", 3, "ab…"},
		{"flag", "ab🇵🇱xyz", 3, "ab…"},
		{"variation selector", "ab\u2708\ufe0fxyz", 3, "ab…"},
		{"skin tone", "ab👍🏽xyz", 3, "ab…"},
		{"joined emoji", "ab👩\u200d💻xyz", 4, "ab…"},
		{"cluster fits", "abe\u0301xyz", 4, "abe\u0301…"},
		{"exact fit", "abe\u0301", 4, "abe\u0301"},
		{"oversized cluster", "e\u0301\u0302x", 2, "…"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Truncate(tc.input, tc.width); got != tc.want {
				t.Fatalf("Truncate(%q, %d) = %q, want %q", tc.input, tc.width, got, tc.want)
			}
		})
	}
}

// A cut is a cut on a character, and a legal file name on ext4 or APFS is not
// required to be valid UTF-8: a name holding one raw byte reaches Clip or
// Truncate from git, a PR path, or a lock note. What comes back goes to a
// terminal and to lipgloss.Width, and a prefix ending mid-sequence is the one
// form of these cuts both of those have to guess at, so the repair belongs to
// the functions rather than to each call site.
func TestClipAndTruncateRepairInvalidBytes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
		width int
		clip  string
		trunc string
	}{
		{"raw byte", "ab\xffcd", 3, "ab�", "ab�…"},
		{"raw byte at the cut", "ab\xffcdefgh", 3, "ab�", "ab�…"},
		{"lone continuation", "a\x80bcd", 3, "a�b", "a�b…"},
		{"two-byte sequence cut short", "ab\xe6\x97", 3, "ab�", "ab�…"},
		{"cut just past the repair", "\xff\xfe ok", 3, "�� ", "�� …"},
		{"wide enough for the whole repair", "\xff\xfe ok", 5, "�� ok", "�� ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Clip(tc.input, tc.width)
			if !utf8.ValidString(got) {
				t.Errorf("Clip(%q, %d) = %q, which is not valid UTF-8", tc.input, tc.width, got)
			}
			if got != tc.clip {
				t.Errorf("Clip(%q, %d) = %q, want %q", tc.input, tc.width, got, tc.clip)
			}
			got = Truncate(tc.input, tc.width)
			if !utf8.ValidString(got) {
				t.Errorf("Truncate(%q, %d) = %q, which is not valid UTF-8", tc.input, tc.width, got)
			}
			if got != tc.trunc {
				t.Errorf("Truncate(%q, %d) = %q, want %q", tc.input, tc.width, got, tc.trunc)
			}
		})
	}
}

func TestNormalizerTruncatesWholeGraphemes(t *testing.T) {
	n := New(Config{MaxWidth: 3})
	got := append(n.Push("abe\u0301xyz"), n.Flush()...)
	if len(got) != 1 || got[0].Text != "ab…" {
		t.Fatalf("normalized lines = %v, want [ab…]", texts(got))
	}
}

// FuzzNormalizerStream drives the stateful pipeline (clean, diff tracking,
// duplicate collapse, truncation) with an arbitrary line sequence, the same
// path every raw agent output line takes. Pinned contracts: whatever the
// state machine does, nothing terminal-driving is ever emitted, a width cap
// bounds every line, repeats count real emissions, a second Flush is silent,
// and replaying the same stream through a fresh Normalizer reproduces the
// exact output (state never leaks between streams).
func FuzzNormalizerStream(f *testing.F) {
	seeds := []string{
		"reading files…\nreading tests…\nRESULT: changed=2",
		"diff --git a/pool.go b/pool.go\n--- a/pool.go\n+++ b/pool.go\n@@ -1,2 +1,2 @@\n-old\n+new\n context",
		"| continuation\n⏺ tool use\n•another gutter",
		"\x1b[32m✓\x1b[0m done\r\x1b[2K\x1b[1Grepainted\n\x1b]0;title\x07",
		"same line\nsame line\nsame line\nother\nsame line",
		"error: failed\npanic: boom\nplain narration",
		"⠋\n╭───╮\n│ box │\n╰───╯\n· · ·",
		"a\tb\nc\rd",
		strings.Repeat("x", 500),
	}
	for _, s := range seeds {
		f.Add([]byte(s), 80)
	}
	f.Fuzz(func(t *testing.T, data []byte, maxWidth int) {
		if maxWidth < 0 {
			maxWidth = 0
		} else if maxWidth > 4096 {
			maxWidth = 4096
		}
		cfg := Config{MaxWidth: maxWidth}
		run := func() (out, tail []Line) {
			n := New(cfg)
			for line := range strings.SplitSeq(string(data), "\n") {
				out = append(out, n.Push(line)...)
			}
			out = append(out, n.Flush()...)
			return out, n.Flush()
		}
		got, extra := run()
		if len(extra) != 0 {
			t.Fatalf("the Flush after Flush emitted %v", texts(extra))
		}
		for _, l := range got {
			if l.Repeat < 1 {
				t.Fatalf("emitted line with Repeat %d: %q", l.Repeat, l.Text)
			}
			for _, r := range l.Text {
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
					t.Fatalf("stream emitted terminal-driving %q in %q", r, l.Text)
				}
			}
			if maxWidth > 1 && utf8.RuneCountInString(l.Text) > maxWidth+1 {
				t.Fatalf("width %d exceeded: %q", maxWidth, l.Text)
			}
		}
		// A normalizer that has seen nothing must have nothing to say.
		if n := New(cfg); len(n.Flush()) != 0 {
			t.Fatal("Flush on a fresh normalizer emitted a line")
		}
		// Replay determinism: one stream's state must not shape another's.
		again, againTail := run()
		if len(againTail) != 0 || fmt.Sprint(again) != fmt.Sprint(got) {
			t.Fatalf("replay diverged:\n got %v (tail %v)\nwant %v", again, againTail, got)
		}
	})
}

// FuzzDisplay pins the one contract every caller of Display depends on: no
// input, however crafted, leaves a control, formatting, or escape rune that
// could drive or spoof a terminal.
func FuzzDisplay(f *testing.F) {
	for _, s := range []string{
		"\x1b[32m✓\x1b[0m Read main.go",
		"\x1b]0;title\x07rest",
		"\x1b]0;unterminated",
		strings.Repeat("\x1b[", 100),
		"\u202Ereversed\u202C",
		"a\x00b\x07\x08\x9b",
		"\xc3\xa9plain",
		"tab\tkept as space",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := Display(s)
		for _, r := range got {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				t.Fatalf("Display(%q) = %q still carries terminal-driving %q", s, got, r)
			}
		}
	})
}

// FuzzDisplayWriter drives the writer a child process's raw output goes
// through. FuzzDisplay covers the text transform; this covers the buffering
// around it, which is where the arithmetic lives: Write cuts the held line at
// maxPendingBytes and walks back to a rune boundary, and a byte at a time is
// the worst case for that, since no write boundary may be assumed to line up
// with a newline or with the cut.
//
// Two paths run for every input. The raw one asserts the sink's contracts:
// nothing terminal-driving reaches the terminal, the output is decodable text
// however the held line was split, no newline is invented, and the buffer
// stays bounded no matter how long a line grows. The translated one replaces
// each input byte with an inert rune of varying width, so the content is
// always something Display leaves alone and the writer has to be a transparent
// pass-through: any byte dropped, duplicated, or split mid-character by the
// cut shows up as a diff against the input. That is the only assertion here
// that can fail without a crash, and it is the one the cap path needs.
func FuzzDisplayWriter(f *testing.F) {
	for _, s := range []string{
		"",
		"indexed a/b.go\nwarning: 2 files skipped\n",
		"no trailing newline",
		"\n\n\n",
		"trailing newline\n",
		"héllo 中文 🎯 wide runes at the cut",
	} {
		f.Add(s, false)
		f.Add(s, true)
	}
	f.Fuzz(func(t *testing.T, s string, oversize bool) {
		t.Run("raw", func(t *testing.T) {
			var out bytes.Buffer
			w := NewDisplayWriter(&out)
			for i := 0; i < len(s); i++ {
				n, err := w.Write([]byte(s[i : i+1]))
				if err != nil {
					t.Fatal(err)
				}
				if n != 1 {
					t.Fatalf("Write reported %d bytes for a 1-byte write", n)
				}
				if len(w.held) > maxPendingBytes+utf8.UTFMax {
					t.Fatalf("held buffer grew to %d bytes on a %d-byte line", len(w.held), len(s))
				}
			}
			if err := w.Flush(); err != nil {
				t.Fatal(err)
			}
			got := out.String()
			if !utf8.ValidString(got) {
				t.Fatalf("writer emitted undecodable text: %q", got)
			}
			for _, r := range got {
				// The newline is the writer's own terminator, appended after
				// Display has run, so it is the one control it may emit.
				if r == '\n' {
					continue
				}
				if r == 0x1b {
					t.Fatalf("writer emitted an escape byte: %q", got)
				}
				if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
					t.Fatalf("writer emitted terminal-driving %q in %q", r, got)
				}
			}
			// Every newline the input carried is a line the writer owes the
			// reader, and a final unterminated line owes none, so the counts
			// have to match exactly.
			if n, want := strings.Count(got, "\n"), strings.Count(s, "\n"); n != want {
				t.Fatalf("writer emitted %d newlines for %d in the input", n, want)
			}
			if len(w.held) != 0 {
				t.Fatalf("Flush left %d bytes held: %q", len(w.held), w.held)
			}
		})
		t.Run("transparent", func(t *testing.T) {
			safe := inert(s)
			if oversize {
				// Cross maxPendingBytes so the cut and its walk back to a
				// rune boundary run, with a multi-byte rune deliberately
				// straddling the cut.
				safe = strings.Repeat("中", maxPendingBytes) + safe
			}
			var out bytes.Buffer
			w := NewDisplayWriter(&out)
			for i := 0; i < len(safe); i++ {
				if _, err := w.Write([]byte(safe[i : i+1])); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Flush(); err != nil {
				t.Fatal(err)
			}
			if got := out.String(); got != safe {
				t.Fatalf("writer changed inert text:\n got %d bytes\nwant %d bytes", len(got), len(safe))
			}
		})
	})
}

// inertRunes is every rune inert translates an input byte to: no escape, no
// control or formatting rune, all valid UTF-8, and deliberately of differing
// byte widths so the cut has to find a real rune boundary.
var inertRunes = []rune{'a', 'b', 'Z', '0', '9', '-', '_', '.', ':', ' ', '\n', 'é', '中', '🎯'}

// inert maps s to a string Display returns unchanged, one rune per input
// byte, so the fuzzed content still shapes the line structure and the buffer
// while remaining something the writer must reproduce exactly.
func inert(s string) string {
	var b strings.Builder
	b.Grow(len(s) * 2)
	for i := range len(s) {
		b.WriteRune(inertRunes[int(s[i])%len(inertRunes)])
	}
	return b.String()
}

// DisplayWriter is a pass-through for a program that writes plain text: the
// same bytes in, the same bytes out, whatever the write boundaries. Only the
// sequences and control characters Display strips are removed.
func TestDisplayWriterPassesPlainTextThrough(t *testing.T) {
	const text = "indexed a/b.go\nwarning: 2 files skipped\n"
	var got bytes.Buffer
	w := NewDisplayWriter(&got)
	// One byte at a time is the worst case for a line-buffering writer: no
	// write boundary may be assumed to line up with a newline.
	for i := range len(text) {
		n, err := w.Write([]byte(text[i : i+1]))
		if err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("Write reported %d bytes for a 1-byte write", n)
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if got.String() != text {
		t.Fatalf("plain text was altered:\n got %q\nwant %q", got.String(), text)
	}
}

// A blank line is a line. Its terminator goes out even when nothing else is
// held.
func TestDisplayWriterKeepsBlankLines(t *testing.T) {
	for _, text := range []string{"\n", "\n\n\n", "a\n\nb\n", "\n\n\n\n\n", "a\n\n\n"} {
		var got bytes.Buffer
		w := NewDisplayWriter(&got)
		if _, err := w.Write([]byte(text)); err != nil {
			t.Fatal(err)
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if got.String() != text {
			t.Fatalf("blank lines were dropped:\n got %q\nwant %q", got.String(), text)
		}
	}
}

// Past maxPendingBytes the writer emits the oldest part of an unterminated
// line so the buffer stays bounded, and that cut must land between characters.
// The cap is a byte count and every rune in this line is three bytes wide, so
// the cut falls inside a character on most offsets; a boundary search that
// walks the wrong way never finds one and repairs the tail to U+FFFD instead,
// which loses the character rather than deferring it.
func TestDisplayWriterCutsOnRuneBoundary(t *testing.T) {
	// maxPendingBytes is not a multiple of three, so the cut lands mid-rune on
	// some writes and between runes on others. Both must come out whole.
	for _, pad := range []int{0, 1, 2} {
		line := strings.Repeat("中", pad) + strings.Repeat("x", maxPendingBytes) + strings.Repeat("中", 64)
		var got bytes.Buffer
		w := NewDisplayWriter(&got)
		// One byte at a time: no write boundary may be assumed to line up
		// with the cut, which is the case the cap logic actually runs in.
		for i := 0; i < len(line); i++ {
			if _, err := w.Write([]byte(line[i : i+1])); err != nil {
				t.Fatal(err)
			}
			if len(w.held) > maxPendingBytes+utf8.UTFMax {
				t.Fatalf("held buffer grew to %d bytes, past the cap", len(w.held))
			}
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if got.String() != line {
			t.Fatalf("pad %d: the cut split a character", pad)
		}
	}
}

// runeBoundary answers the question the cut turns on: where does b[:i] stop
// splitting a UTF-8 sequence. The byte before a boundary is a continuation
// byte, so the answer is the nearest rune start at or before the cut, and in a
// line of nothing but multi-byte runes no byte after the first is one.
func TestRuneBoundary(t *testing.T) {
	for _, tc := range []struct {
		in   string
		cut  int
		want int
	}{
		{"abc", 3, 3},
		{"abc", 2, 2},
		{"中中中", 9, 9},
		{"中中中", 8, 6},
		{"中中中", 7, 6},
		{"中中中", 5, 3},
		{"中中中", 1, 0},
		{"", 0, 0},
		{"中", 1, 0},
		// A four-byte rune at the cut: the boundary is four bytes back, not
		// three, and a walk that stops short of it flushes the whole buffer.
		{"ab\U0001F600", 5, 2},
		// A cut past the end of the buffer clamps rather than reading it.
		{"abc", 99, 3},
	} {
		if got := runeBoundary([]byte(tc.in), tc.cut); got != tc.want {
			t.Errorf("runeBoundary(%q, %d) = %d, want %d", tc.in, tc.cut, got, tc.want)
		}
	}
}

// Whatever a hostile producer puts in a line, only the escape, control, and
// formatting characters come out the far side.
func TestDisplayWriterStripsHostileSequences(t *testing.T) {
	var got bytes.Buffer
	w := NewDisplayWriter(&got)
	hostile := "\x1b[2J\x1b[31mindexed \x1b]0;title\x07a\u202eb.go\u0007\n"
	if _, err := w.Write([]byte(hostile)); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	want := "indexed ab.go\n"
	if got.String() != want {
		t.Fatalf("hostile line was not sanitized:\n got %q\nwant %q", got.String(), want)
	}
}

// A child killed mid-line leaves bytes with no newline. They are the last
// thing it owes the reader, so Flush has to put them out; sanitized, because
// the same attacker controls them.
func TestDisplayWriterFlushesUnterminatedTail(t *testing.T) {
	var got bytes.Buffer
	w := NewDisplayWriter(&got)
	if _, err := w.Write([]byte("done\npartial \x1b[31mline")); err != nil {
		t.Fatal(err)
	}
	if got.String() != "done\n" {
		t.Fatalf("a partial line was written before it was terminated: %q", got.String())
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if want := "done\npartial line"; got.String() != want {
		t.Fatalf("Flush dropped or altered the tail:\n got %q\nwant %q", got.String(), want)
	}
}

// A child that never emits a newline must not be able to grow the pending
// buffer without bound: past the cap the oldest rune-aligned prefix goes out
// and the rest stays held, so nothing is dropped and no rune is cut in half.
func TestDisplayWriterBoundsThePendingLine(t *testing.T) {
	var got bytes.Buffer
	w := NewDisplayWriter(&got)
	// The 3-byte euro sign starts one byte before the cap, so a cut at the cap
	// would land inside it.
	chunk := strings.Repeat("x", maxPendingBytes-1) + "\u20ac" + "y"
	const chunks = 4
	for range chunks {
		if _, err := w.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if got.Len() >= len(chunk)*chunks {
		t.Fatalf("the pending line was never bounded: %d bytes held", got.Len())
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if want := strings.Repeat(chunk, chunks); got.String() != want {
		t.Fatalf("bounding lost or reordered bytes: got %d bytes, want %d", got.Len(), len(want))
	}
	if strings.ContainsRune(got.String(), 0xFFFD) {
		t.Fatal("the bound split a UTF-8 sequence")
	}
}

func TestRedactHome(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	t.Setenv("HOME", home)

	for _, tt := range []struct{ name, in, want string }{
		{"prefix", home + "/src/gauntlet", "~/src/gauntlet"},
		{"bare", home, "~"},
		{"trailing separator", home + "/", "~/"},
		{"mid string", "fatal: cannot open '" + home + "/x.go'", "fatal: cannot open '~/x.go'"},
		{"twice", home + "/a " + home + "/b", "~/a ~/b"},
		{"partial component", home + "backup/x", home + "backup/x"},
		{"unrelated", "/srv/app.log", "/srv/app.log"},
		{"empty", "", ""},
		{"before punctuation", home + ": denied, PATH=" + home + ":/bin, '" + home + "'", "~: denied, PATH=~:/bin, '~'"},
		{"end of a sentence", "cloned into " + home + ". See “" + home + "” or " + home + "...", "cloned into ~. See “~” or ~..."},
		{"longer component", home + ".bak/x " + home + "-2 " + home + "é", home + ".bak/x " + home + "-2 " + home + "é"},
		// A longer component is somebody else's bytes, but
		// the rest of the line is still this operator's own paths and has to be
		// rewritten. The partial-component branch used to emit one byte of home
		// and rewind the cursor to i+1, so the remainder of the match was
		// rescanned, never matched, and the account name stayed in the line.
		{"whole then whole", "see " + home + " and " + home + "/x", "see ~ and ~/x"},
		{"partial then bare", home + "backup and " + home, home + "backup and ~"},
		{"partial twice", home + "backup " + home + "backup2", home + "backup " + home + "backup2"},
		{"whole then partial", "src " + home + "/a " + home + "backup", "src ~/a " + home + "backup"},
		{"glued option", "-C" + home + "/x -I" + home + " --dir=" + home, "-C~/x -I~ --dir=~"},
		{"longer absolute path", "/mnt" + home + "/x file://host" + home + " ../.." + home, "/mnt~/x file://host~ ../..~"},
		{"after an escape", "\x1b[31m" + home + ` "a\n` + home + `"`, "\x1b[31m~ \"a\\n~\""},
		{"inside a relative path", "fix(etc" + home + "/x): see a" + home + home + " " + home, "fix(etc" + home + "/x): see a" + home + home + " ~"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := RedactHome(tt.in); got != tt.want {
				t.Fatalf("RedactHome(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

// A changed $HOME must not answer stale, and an unresolved or root home must
// not redact. TestRedactHome exercises one home only, so a memo that ignored
// the change would pass it.
func TestRedactHomeKeepsRepositoryPaths(t *testing.T) {
	t.Setenv("HOME", "/root")
	for in, want := range map[string]string{
		"cmd/root/main.go: reads /root/.netrc":       "cmd/root/main.go: reads ~/.netrc",
		"fix(internal/root): drop `web/root/a.ts`":   "fix(internal/root): drop `web/root/a.ts`",
		"--path=cmd/root,docs HEAD:x/root/root/y.go": "--path=cmd/root,docs HEAD:x/root/root/y.go",
	} {
		if got := RedactHome(in); got != want {
			t.Errorf("RedactHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRedactHomeMemoFollowsChangedHome(t *testing.T) {
	homeA := filepath.Join(t.TempDir(), "alice")
	homeB := filepath.Join(t.TempDir(), "bob")
	t.Setenv("HOME", homeA)
	if got := RedactHome(homeA + "/src"); got != "~/src" {
		t.Fatalf("RedactHome under first home = %q, want %q", got, "~/src")
	}
	t.Setenv("HOME", homeB)
	if got := RedactHome(homeA + "/src"); got != homeA+"/src" {
		t.Errorf("RedactHome answered stale under changed HOME: %q, want unchanged %q", got, homeA+"/src")
	}
	if got := RedactHome(homeB + "/src"); got != "~/src" {
		t.Errorf("RedactHome under changed HOME = %q, want %q", got, "~/src")
	}
	// An unresolved home stays uncached: clearing HOME stops redacting,
	// and setting it again resumes (os.UserHomeDir reads HOME on unix).
	t.Setenv("HOME", "")
	if got := RedactHome(homeB + "/src"); got != homeB+"/src" {
		t.Errorf("RedactHome with no HOME = %q, want unchanged %q", got, homeB+"/src")
	}
	t.Setenv("HOME", homeB)
	if got := RedactHome(homeB + "/src"); got != "~/src" {
		t.Errorf("RedactHome after HOME restored = %q, want %q", got, "~/src")
	}
	t.Setenv("HOME", "/")
	if got := RedactHome("/src"); got != "/src" {
		t.Errorf("RedactHome under root HOME = %q, want unchanged %q", got, "/src")
	}
}

func TestRedactEmails(t *testing.T) {
	for _, tt := range []struct{ in, want string }{
		{"sign as plain@example.test", "sign as [redacted]"},
		{"got 'alice@myhost.(none)'", "got '[redacted]'"},
		{"contact alice@myhost now", "contact [redacted] now"},
		{"user@localhost", "[redacted]"},
		{"Alice <alice@workstation>", "Alice <[redacted]>"},
		{"sign as alice@myhost.", "sign as [redacted]."},
		{"no mail here", "no mail here"},
		{"codex@medium,claude:opus@xhigh", "codex@medium,claude:opus@xhigh"},
		{"claude:sonnet@20240620@max", "claude:sonnet@20240620@max"},
		{"got 'alice@max.(none)' alice@high.example alice@10.0.0.5", "got '[redacted]' [redacted] [redacted]"},
		{"alice@7 alice@3232235777", "[redacted] [redacted]"},
		{"jobs-for = 2@10m, then 3@1h30m0s, then 1@1.5h", "jobs-for = 2@10m, then 3@1h30m0s, then 1@1.5h"},
		{"pin actions/checkout@v4, react@18.2.0 and python@3.12", "pin actions/checkout@v4, react@18.2.0 and python@3.12"},
		{"go install tool@latest pkg@v2.0.0-rc.1", "go install tool@latest pkg@v2.0.0-rc.1"},
		{"a@3d3c42e5aac5ba805825da76410c181273ba90b1", "a@3d3c42e5aac5ba805825da76410c181273ba90b1"},
		{"assets/icon@2x.png alice@2x.com", "assets/icon@2x.png [redacted]"},
		{"alice@v2.example.com alice@1.2.3-a.example.com", "[redacted] [redacted]"},
		{"", ""},
	} {
		if got := RedactEmails(tt.in); got != tt.want {
			t.Fatalf("RedactEmails(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestClassifyPrefiltersSweepEveryWord pins every progress word the
// anchored regexes can match both ways, against a literal list kept
// independent of progressWords/toolWords: each word must still classify
// through classify, so a word dropped from (or mis-bucketed in) a
// prefilter list fails here rather than silently downgrading its lines
// to Plain, and each word glued to a word character must not fire, so
// the boundary rule cannot widen into a wrong kind either. Looping the
// prefilter lists themselves would be tautological here. Tool words
// have no regex to mirror, so their literal copy pins the list the same
// way in the other direction: an added word must classify, a removed
// one must stop the loop from expecting it.
func TestClassifyPrefiltersSweepEveryWord(t *testing.T) {
	// A word added to the regex without its prefilter entry never fires.
	wantProgress := []string{"reading", "searching", "scanning", "thinking", "indexing", "analyzing", "analysing", "processing", "loading", "writing", "compiling", "running", "checking", "fetching", "downloading", "uploading", "applying", "saving", "generating", "querying", "watching", "waiting"}
	if !slices.Equal(progressWords, wantProgress) {
		t.Fatalf("progressWords = %v, want %v", progressWords, wantProgress)
	}
	if words := "(" + strings.Join(wantProgress, "|") + ")"; !strings.Contains(progressRe().String(), words) {
		t.Fatalf("progressRe %s does not name exactly %s", progressRe(), words)
	}
	wantTool := []string{"bash", "read", "edit", "write", "grep", "glob", "list", "search", "patch", "apply_patch", "str_replace", "multiedit", "todowrite", "todoread", "webfetch", "websearch", "task", "shell", "exec"}
	if !slices.Equal(toolWords, wantTool) {
		t.Fatalf("toolWords = %v, want %v", toolWords, wantTool)
	}
	for _, w := range wantProgress {
		for _, in := range []string{w + " files", "  " + w + " files", strings.ToUpper(w) + " files"} {
			if kind, verb := New(Config{}).classify(in); kind != Progress || verb != w {
				t.Errorf("classify(%q) = (%v, %q), want (Progress, %q)", in, kind, verb, w)
			}
		}
		if kind, _ := New(Config{}).classify(w + "x files"); kind == Progress {
			t.Errorf("classify(%q) = Progress, want no progress fire without a word boundary", w+"x files")
		}
	}
	for _, w := range wantTool {
		for _, in := range []string{w + "(x)", "  " + w + " something", strings.ToUpper(w) + "(x)"} {
			if kind, verb := New(Config{}).classify(in); kind != Tool || verb != "" {
				t.Errorf("classify(%q) = (%v, %q), want (Tool, empty verb)", in, kind, verb)
			}
		}
		if kind, _ := New(Config{}).classify(w + "x something"); kind == Tool {
			t.Errorf("classify(%q) = Tool, want no tool fire without a word boundary", w+"x something")
		}
	}
}
