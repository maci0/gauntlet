// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

// Package normalize turns chatty, terminal-oriented agent output into a
// bounded stream of informative lines.
//
// Agent CLIs paint spinners, repaint lines with carriage returns, and narrate
// every step. Echoing that verbatim buries the few lines that matter and, in a
// dashboard, corrupts the screen. Normalization is pure and per-stream: one
// Normalizer per agent process, fed one raw line at a time.
//
// The other half, in display.go, is the same rule for untrusted text that never
// passes through a Normalizer: a file name, a prompt description, a journal
// line, a directory path. Sanitize, RedactHome, and Clip live there, so no
// caller writes such a value to a terminal or a log on its own.
package normalize

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Kind classifies a surviving line so a UI can color it and a summary can find
// results without a second parse.
type Kind uint8

const (
	Plain    Kind = iota // ordinary narration
	Tool                 // the agent invoking a tool or touching a file
	Error                // something the agent reports as broken
	Result               // the run's own protocol lines: RESULT:, PATH:, RELEVANT:, COMMIT:, SUBJECT:
	Progress             // "reading…", "searching…": kept, but collapsed by verb
	DiffAdd              // an added line in a unified diff
	DiffDel              // a removed line in a unified diff
	DiffMeta             // a diff header or hunk marker
	Thinking             // the model reasoning, which agents report separately
)

// Line is one normalized output line.
type Line struct {
	Text   string
	Kind   Kind
	Repeat int // >1 when identical consecutive lines were collapsed into this one
}

// Decoration: a line of nothing but spaces and the runes of one of these sets
// carries no information.
const (
	// Agent CLIs draw a gutter down the left of tool output: opencode uses
	// "|", claude uses "⏺" and "⎿", codex uses "•". What follows it is the line.
	gutterRunes = "|│┃⎿⏺•▌"
	punctRunes  = gutterRunes + "·:;,.-_=+~^*"
	// What a spinner or a progress bar leaves once the animation is gone.
	spinnerRunes = "⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⣾⣽⣻⢿⡿⣟⣯⣷◐◓◑◒⠁⠂⠄⡀⢀⠠⠐⠈|/-\\●○◎◌⣿▁▂▃▄▅▆▇█▏▎▍▌▋▊▉·．"
	// Agent CLIs frame their panels, which a dashboard frames again anyway.
	boxRunes = "─│┌┐└┘├┤┬┴┼━┃┏┓┗┛┣┫┳┻╋╭╮╰╯═║╔╗╚╝╠╣╦╩╬▔▁"
	// The marks an agent puts in front of a tool call.
	toolMarks = "✓✔✗✘⏺⎿·•>"
)

// A host with no dot is still an address when git prints one:
// alice@myhost.(none) is the auto-detect error, and user@localhost
// names the account on the machine. Require the host part to start
// and end alphanumeric, so a sentence-ending dot or a trailing
// separator is not taken for part of the address.
var emailRe = sync.OnceValue(func() *regexp.Regexp {
	return regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?(?:\.\(none\))?`)
})

// RedactEmails replaces email addresses in s with [redacted].
func RedactEmails(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	return emailRe().ReplaceAllString(s, "[redacted]")
}

// Config tunes one Normalizer. The zero value is usable: no rate limiting.
type Config struct {
	// MaxLinesPerSec caps the lines one stream may emit; a burst beyond the
	// cap is dropped and counted, and Flush reports the count once as a
	// synthetic line so the gap is visible rather than silent. 0 disables
	// the cap.
	MaxLinesPerSec int
	// MaxWidth truncates very long lines (minified files, base64 blobs) to
	// keep a single line from blowing up a frame. 0 disables truncation.
	MaxWidth int
	// Now is the clock, injectable for tests. nil means time.Now.
	Now func() time.Time
}

// Normalizer filters one agent's output stream. Push and Flush are safe for
// concurrent use: mu serializes the diff/collapse/rate state below, so two
// pumps sharing one Normalizer interleave as whole lines rather than as torn
// pendCount/suppressed updates. One stream still gets its own in the runner;
// the lock makes a shared one defined, not wrong.
type Normalizer struct {
	mu  sync.Mutex // guards every field below cfg; cfg is fixed at New
	cfg Config

	// inDiff tracks whether the stream is inside a unified diff, so a bare
	// "-foo" is read as a removed line there and as prose everywhere else.
	inDiff bool

	lastVerb   string // last progress verb echoed, to collapse repeats
	lastText   string // last emitted line, to collapse exact duplicates
	pendKind   Kind
	pendCount  int
	windowFrom time.Time
	inWindow   int
	suppressed int
}

// New returns a Normalizer for one stream.
func New(cfg Config) *Normalizer {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Normalizer{cfg: cfg}
}

// Push feeds one raw line (with or without its trailing newline) and returns
// the lines to emit. Duplicate collapsing means a line can be held back until
// the next non-matching line arrives, so callers must also call Flush at EOF.
func (n *Normalizer) Push(raw string) []Line {
	text, ok := clean(raw)
	if !ok {
		return nil
	}
	text = Truncate(text, n.cfg.MaxWidth)
	n.mu.Lock()
	defer n.mu.Unlock()

	kind, verb := n.classify(text)
	if kind == Progress {
		if verb == "" {
			verb = "session"
		}
		if n.lastVerb == verb {
			return nil // same activity, still going: one line is enough
		}
		n.lastVerb = verb
	} else {
		n.lastVerb = ""
	}

	// Collapse exact consecutive duplicates into one line with a count.
	// Saturate at MaxInt: a flood of one line must not wrap the count.
	if n.pendCount > 0 && text == n.lastText {
		if n.pendCount < math.MaxInt {
			n.pendCount++
		}
		return nil
	}

	out := n.flushPending()
	if !n.allow() {
		if n.suppressed < math.MaxInt {
			n.suppressed++
		}
		return out
	}
	n.lastText, n.pendKind, n.pendCount = text, kind, 1
	return out
}

// Flush emits any line held back for duplicate collapsing, plus a note about
// rate-limited lines. Call it when the stream ends.
func (n *Normalizer) Flush() []Line {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.flushPending()
	if n.suppressed > 0 {
		noun := " lines"
		if n.suppressed == 1 {
			noun = " line"
		}
		out = append(out, Line{Text: "… " + strconv.Itoa(n.suppressed) + noun + " suppressed (rate limit)", Kind: Plain})
		n.suppressed = 0
	}
	return out
}

func (n *Normalizer) flushPending() []Line {
	if n.pendCount == 0 {
		return nil
	}
	l := Line{Text: n.lastText, Kind: n.pendKind, Repeat: n.pendCount}
	n.pendCount = 0
	return []Line{l}
}

// allow implements a fixed-window rate limit. A fixed window is enough here:
// the goal is to stop a runaway stream from flooding a feed, not to shape
// traffic precisely.
func (n *Normalizer) allow() bool {
	if n.cfg.MaxLinesPerSec <= 0 {
		return true
	}
	now := n.cfg.Now()
	if n.inWindow == 0 || now.Sub(n.windowFrom) >= time.Second || now.Sub(n.windowFrom) < 0 {
		n.windowFrom, n.inWindow = now, 0
	}
	if n.inWindow >= n.cfg.MaxLinesPerSec {
		return false
	}
	n.inWindow++
	return true
}

// clean strips escapes and control characters and reports whether anything
// informative is left.
func clean(raw string) (string, bool) {
	s := strings.TrimRight(raw, "\r\n")
	// A carriage return rewrites the line in place: only the last segment is
	// what the terminal would have shown.
	if i := strings.LastIndexByte(s, '\r'); i >= 0 {
		s = s[i+1:]
	}
	s = strip(s, "    ", true)
	// Drop the decorative left gutter, then judge what is left. Doing this
	// before the emptiness checks is what turns opencode's "|" continuation
	// lines into either real content or nothing.
	lead := trimStart(s, "")
	if rest := trimStart(lead, gutterRunes); rest != "" && len(rest) < len(lead) {
		s = rest
	}
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	for _, noise := range [...]string{punctRunes, spinnerRunes, boxRunes} {
		if trimStart(s, noise) == "" {
			return "", false
		}
	}
	return s, true
}

// trimStart cuts the leading run of spaces and of the runes in symbols.
func trimStart(s, symbols string) string {
	return strings.TrimLeftFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(symbols, r)
	})
}

// isControl reports the C0 and C1 controls except the tab, and the Unicode
// formatting characters, bidi overrides included: what can drive or spoof a
// terminal.
func isControl(r rune) bool {
	if r < 0x80 {
		return r != '\t' && (r < ' ' || r == 0x7f)
	}
	if r <= 0x9f || r == 0x2028 || r == 0x2029 {
		return true
	}
	if r >= 0x0600 || r == 0x00ad {
		return unicode.Is(unicode.Cf, r)
	}
	return false
}

// classify labels one line, tracking diff state across calls. The second
// return is the verb of a progress line, and empty for every other kind.
func (n *Normalizer) classify(s string) (Kind, string) {
	if k, ok := n.classifyDiff(s); ok {
		return k, ""
	}
	// The words below match in any case, and these are the two runes outside
	// ASCII that are a case of an ASCII letter.
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\u017f", "s"), "\u212a", "k")
	if strings.HasPrefix(s, "> ") {
		// opencode's session header, "> build · ox-alpha-free" (mode and
		// model). Which model an agent picked is worth knowing once; opencode
		// reprints it, so it is collapsed like progress.
		if f := strings.Fields(s); len(f) == 4 && f[2] == "·" {
			return Progress, ""
		}
	}
	start := trimStart(s, "")
	for _, label := range [...]string{"RESULT:", "PATH:", "RELEVANT:", "COMMIT:", "SUBJECT:"} {
		if strings.HasPrefix(start, label) {
			return Result, ""
		}
	}
	if toolWords.leading(trimStart(start, toolMarks)) != "" {
		return Tool, ""
	}
	if verb := progressWords.leading(start); verb != "" {
		return Progress, verb
	}
	if reportsError(s) {
		return Error, ""
	}
	return Plain, ""
}

// wordList holds lowercase words by their first byte, so a line that starts
// with none of them is done after one lookup.
type wordList [256][]string

var (
	progressWords = wordList{
		'a': {"analyzing", "analysing", "applying"},
		'c': {"compiling", "checking"},
		'd': {"downloading"},
		'f': {"fetching"},
		'g': {"generating"},
		'i': {"indexing"},
		'l': {"loading"},
		'p': {"processing"},
		'q': {"querying"},
		'r': {"reading", "running"},
		's': {"searching", "scanning", "saving"},
		't': {"thinking"},
		'u': {"uploading"},
		'w': {"writing", "watching", "waiting"},
	}
	toolWords = wordList{
		'a': {"apply_patch"},
		'b': {"bash"},
		'e': {"edit", "exec"},
		'g': {"grep", "glob"},
		'l': {"list"},
		'm': {"multiedit"},
		'p': {"patch"},
		'r': {"read"},
		's': {"search", "str_replace", "shell"},
		't': {"todowrite", "todoread", "task"},
		'w': {"write", "webfetch", "websearch"},
	}
	errorWords = wordList{
		'd': {"denied"},
		'e': {"error", "exception"},
		'f': {"failed", "failure", "fatal"},
		'p': {"panic"},
		'r': {"refused"},
		't': {"traceback", "timed out"},
	}
)

// leading returns the listed word s starts with, in any case and ending where
// the word in s does, or "".
func (l *wordList) leading(s string) string {
	if s == "" {
		return ""
	}
	for _, w := range l[s[0]|0x20] {
		if len(s) >= len(w) && strings.EqualFold(s[:len(w)], w) && (len(s) == len(w) || !isWordByte(s[len(w)])) {
			return w
		}
	}
	return ""
}

// reportsError reports whether any word of s is an error word.
func reportsError(s string) bool {
	inWord := false
	for i := range len(s) {
		starts := !inWord
		inWord = isWordByte(s[i])
		if starts && inWord && errorWords.leading(s[i:]) != "" {
			return true
		}
	}
	return false
}

func isWordByte(c byte) bool {
	return ('0' <= c && c <= '9') || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || c == '_'
}

// startsDiff reports whether s is a line only a unified diff has.
func startsDiff(s string) bool {
	for _, header := range [...]string{"diff --git ", "--- a/", "--- /dev/null", "+++ b/", "+++ /dev/null", "=== modified file"} {
		if strings.HasPrefix(s, header) {
			return true
		}
	}
	if hash, ok := strings.CutPrefix(s, "index "); ok {
		return len(hash) >= 4 && strings.Trim(hash[:4], "0123456789abcdef") == ""
	}
	hunk, ok := strings.CutPrefix(s, "@@ ")
	return ok && strings.Contains(hunk, " @@")
}

// classifyDiff recognizes unified-diff lines and reports whether the line was
// one. Agents paste diffs constantly, and the sign at the start of the line is
// the whole meaning. A diff is entered on an unmistakable header and left on
// the first line that cannot belong to one, so ordinary prose starting with
// "-" is never mistaken for a deletion.
func (n *Normalizer) classifyDiff(s string) (Kind, bool) {
	starts := startsDiff(s)
	n.inDiff = n.inDiff || starts
	if !n.inDiff || s == "" {
		return Plain, false
	}
	switch s[0] {
	case '+':
		return DiffAdd, true
	case '-':
		return DiffDel, true
	case ' ':
		return Plain, true // context line: real content, no emphasis
	case '\\':
		return DiffMeta, true // "\ No newline at end of file"
	}
	n.inDiff = starts
	if starts {
		return DiffMeta, true
	}
	return Plain, false
}
