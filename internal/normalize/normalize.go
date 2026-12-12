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
	"unicode/utf8"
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

var (
	// CSI, OSC (BEL- or ST-terminated, plus an unterminated OSC to end of
	// line so its payload never survives as visible text), single-char
	// escapes, and DEC private sequences. Anything left is stripped as a
	// control rune below.
	ansiRe = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]" +
		"|\x1b\\][^\x07\x1b]*(?:\x07|\x1b\\\\)" +
		"|\x1b\\][^\x07\x1b]*$" +
		"|\x1b[@-Z\\\\-_]")

	// A line made only of spinner glyphs, block/braille noise, or bullets
	// carries no information once the animation is gone.
	spinnerRe = regexp.MustCompile(`^[\s\p{Z}⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏⣾⣽⣻⢿⡿⣟⣯⣷◐◓◑◒⠁⠂⠄⡀⢀⠠⠐⠈|/\-\\●○◎◌⣿▁▂▃▄▅▆▇█▏▎▍▌▋▊▉·．]*$`)

	// Box drawing only: agent CLIs frame their panels, which a dashboard
	// re-frames anyway.
	boxRe = regexp.MustCompile(`^[\s\p{Z}─│┌┐└┘├┤┬┴┼━┃┏┓┗┛┣┫┳┻╋╭╮╰╯═║╔╗╚╝╠╣╦╩╬▔▁]*$`)

	// Agent CLIs draw a gutter down the left of tool output: opencode uses
	// "|", claude uses "⏺" and "⎿", codex uses "•". The gutter is decoration;
	// what follows it is the line.
	gutterRe = regexp.MustCompile(`^[\s\p{Z}]*(?:[|│┃⎿⏺•▌]+[\s\p{Z}]*)+`)

	// After the gutter is gone, a line of nothing but punctuation carries no
	// information. Bare "\x1b[0m" resets, which opencode prints between
	// blocks, reduce to empty here.
	punctOnlyRe = regexp.MustCompile(`^[\s\p{Z}|│┃⎿⏺•▌·:;,.\-_=+~^*]*$`)

	// opencode's session header: "> build · ox-alpha-free" (mode and model).
	opencodeHeaderRe = regexp.MustCompile(`^>\s+\S+\s+·\s+\S+\s*$`)

	progressRe = regexp.MustCompile(`(?i)^[\s\p{Z}]*(reading|searching|scanning|thinking|indexing|analyzing|analysing|processing|loading|writing|compiling|running|checking|fetching|downloading|uploading|applying|saving|generating|querying|watching|waiting)\b`)

	errorRe = regexp.MustCompile(`(?i)\b(error|failed|failure|exception|traceback|panic|fatal|refused|denied|timed out)\b`)

	// Diff recognition. Agents paste unified diffs constantly, and a diff read
	// as prose is unreadable: the sign at the start of the line is the whole
	// meaning. These match the shapes that can only be a diff.
	diffStartRe = regexp.MustCompile(`^(diff --git |index [0-9a-f]{4,}|--- (a/|/dev/null)|\+\+\+ (b/|/dev/null)|@@ .* @@|=== modified file)`)

	// A host with no dot is still an address when git prints one:
	// alice@myhost.(none) is the auto-detect error, and user@localhost
	// names the account on the machine. Require the host part to start
	// and end alphanumeric, so a sentence-ending dot or a trailing
	// separator is not taken for part of the address.
	emailRe = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?(?:\.\(none\))?`)
)

// RedactEmails replaces email addresses in s with [redacted].
func RedactEmails(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	return emailRe.ReplaceAllString(s, "[redacted]")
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
	n.mu.Lock()
	defer n.mu.Unlock()
	text, ok := clean(raw)
	if !ok {
		return nil
	}
	if n.cfg.MaxWidth > 0 {
		// clean/stripControl already returned valid UTF-8, so
		// Truncate's repair scan is identity here; skip it.
		text = truncate(text, n.cfg.MaxWidth, false)
	}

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
	// Saturate at MaxInt: an unbounded same-line flood must not wrap the
	// count negative (flushPending treats <=0 as nothing held).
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
		out = append(out, Line{
			Text: "… " + strconv.Itoa(n.suppressed) + " lines suppressed (rate limit)",
			Kind: Plain,
		})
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
	if strings.IndexByte(s, 0x1b) >= 0 {
		s = ansiRe.ReplaceAllString(s, "")
	}
	s = stripControl(s)
	// Drop the decorative left gutter, then judge what is left. Doing this
	// before the emptiness checks is what turns opencode's "|" continuation
	// lines into either real content or nothing. The index pair, not
	// FindString, so the matched gutter is not allocated per line.
	if maybeGutter(s) {
		if g := gutterRe.FindStringIndex(s); g != nil && g[1] < len(s) {
			s = s[g[1]:]
		}
	}
	s = strings.TrimRightFunc(s, unicode.IsSpace)
	if s == "" {
		return "", false
	}
	// Spinner, box-drawing, and punctuation-only lines have no ASCII letter.
	// Typical agent output does, so the three regexes are skipped for it.
	if !hasASCIILetter(s) && (punctOnlyRe.MatchString(s) || spinnerRe.MatchString(s) || boxRe.MatchString(s)) {
		return "", false
	}
	return s, true
}

// stripControl removes C0/C1 controls and Unicode formatting characters
// (bidi overrides included) that can drive or spoof a terminal. Tabs become
// spaces so alignment survives.
//
// A byte sequence that is not valid UTF-8 becomes U+FFFD. The rebuild loop
// already does that (ranging over a string decodes a bad byte as RuneError),
// but the fast path returned such text untouched, so the same byte came back
// repaired in one string and raw in another that happened to hold no control
// character. The filesystem allows those bytes in a file name, and JSON
// rewrites them to U+FFFD wherever a journal or a report keeps one, so leaving
// them raw made a name depend on what else sat beside it.
func stripControl(s string) string {
	// Printable ASCII is its own fast path: one byte scan settles both the
	// control scan and the UTF-8 validity scan the slow path runs.
	if printableASCIIPrefix(s, len(s)) {
		return s
	}
	// One rune scan settles what the check below used to ask in three:
	// ContainsFunc decoded every rune, ValidString decoded them again,
	// and the rebuild loop a third time when either said yes. A needs-
	// strip rune, or an invalid byte (RuneError at width 1), writes the
	// prefix held so far and rebuilds the tail; a clean string returns
	// untouched. Indexing the tail at the first rebuild keeps the
	// prefix a slice, so the common no-strip line pays no copy.
	clean := true
	at := 0
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size <= 1) || needsStripControl(r) {
			clean, at = false, i
			break
		}
		i += size
	}
	if clean {
		return s
	}
	// The prefix before the first bad rune is already clean text, so
	// the builder holds it whole instead of re-decoding it rune by rune.
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(s[:at])
	for _, r := range s[at:] {
		switch {
		case r == '\t':
			b.WriteString("    ")
		case isControl(r):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// needsStripControl is isControl plus the tab, which stripControl rewrites
// rather than drops: a line carrying only tabs still has to be rebuilt.
func needsStripControl(r rune) bool {
	return r == '\t' || isControl(r)
}

func isControl(r rune) bool {
	if r < 0x80 {
		return r != '\t' && (r < ' ' || r == 0x7f)
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
		unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

// classify labels one line, tracking diff state across calls. The second
// return is the progress verb when the line is a progress line matching
// progressRe, and empty for every other kind.
//
// Each regex passes a prefilter first, as errorRe already does for
// maybeError: the anchored patterns can only match where the line starts,
// so most lines (plain narration is the commonest shape an agent emits)
// pay a leading-word check instead of five regex runs, and the progress
// verb is recovered from the match indices rather than a second pass.
func (n *Normalizer) classify(s string) (Kind, string) {
	if k, ok := n.classifyDiff(s); ok {
		return k, ""
	}
	// maybeResult and maybeProgress both anchor on anchoredStart(s, "");
	// compute that leading-space strip once per line instead of twice.
	start := anchoredStart(s, "")
	switch {
	case len(s) > 1 && s[0] == '>' && opencodeHeaderRe.MatchString(s):
		// Which model an agent picked is worth knowing once; opencode reprints
		// it, so it is treated as progress and collapsed by verb.
		return Progress, ""
	case maybeResult(s, start):
		return Result, ""
	case maybeTool(s):
		return Tool, ""
	}
	if maybeProgress(s, start) {
		// maybeProgress already proved an ASCII progress word sits at
		// start, and progressRe's verb is that word (case-insensitive,
		// \b-bounded): the bucket word that matched has the same length
		// and folds to itself, so the verb is that word verbatim, not a
		// second regex scan + ToLower alloc per progress line. Only a
		// prefilter shape no bucket word names (a folded ſ/K spelling)
		// reaches the regex, and only there is its match consulted.
		for _, w := range progressByFirst[asciiLower(start[0])] {
			if len(start) >= len(w) && asciiFoldEqual(start[:len(w)], w) &&
				(len(start) == len(w) || !isWordByte(start[len(w)])) {
				return Progress, w
			}
		}
		if m := progressRe.FindStringSubmatchIndex(s); m != nil {
			return Progress, strings.ToLower(s[m[2]:m[3]])
		}
	}
	if maybeError(s) && errorRe.MatchString(s) {
		return Error, ""
	}
	return Plain, ""
}

// progressWords mirrors progressRe's alternation; toolWords is the
// anchored tool list classify matches directly. A prefilter list that
// drifts silently downgrades lines to Plain, so
// TestClassifyPrefiltersCoverPatterns pins one line per shape.
var (
	progressWords = []string{"reading", "searching", "scanning", "thinking", "indexing", "analyzing", "analysing", "processing", "loading", "writing", "compiling", "running", "checking", "fetching", "downloading", "uploading", "applying", "saving", "generating", "querying", "watching", "waiting"}
	toolWords     = []string{"bash", "read", "edit", "write", "grep", "glob", "list", "search", "patch", "apply_patch", "str_replace", "multiedit", "todowrite", "todoread", "webfetch", "websearch", "task", "shell", "exec"}
)

// anchoredStart returns s with a leading run of spaces and separators
// removed, plus runs of symbols when symbols is non-empty: where an
// anchored pattern's word would start, found without running it. Spaces
// are unicode.IsSpace, a superset of the regexes' [\s\p{Z}], so a match
// the regex sees is never skipped.
func anchoredStart(s, symbols string) string {
	for len(s) > 0 {
		c := s[0]
		if c < 0x80 {
			if c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' || strings.IndexByte(symbols, c) >= 0 {
				s = s[1:]
				continue
			}
			break
		}
		r, size := utf8.DecodeRuneInString(s)
		if unicode.IsSpace(r) || (symbols != "" && strings.ContainsRune(symbols, r)) {
			s = s[size:]
			continue
		}
		break
	}
	return s
}

// hasAnchoredWordIn reports whether s starts with a word from the
// byFirst group (words bucketed by lowercased first byte) at a word
// boundary, as the \b after each anchored alternation in progressRe
// requires. Bucketing by first byte means a line whose head starts
// with none of the listed words leaves after one lookup instead of a
// fold-compare against every word: plain narration is the commonest
// shape an agent emits, and classify asks this twice per line
// (progress, then tool).
func hasAnchoredWordIn(s string, byFirst *[256][]string) bool {
	if s == "" {
		return false
	}
	for _, w := range byFirst[asciiLower(s[0])] {
		if len(s) < len(w) || !asciiFoldEqual(s[:len(w)], w) {
			continue
		}
		if len(s) == len(w) {
			return true
		}
		if !isWordByte(s[len(w)]) {
			return true
		}
	}
	return false
}

// groupByFirst buckets words by lowercased first byte, for
// hasAnchoredWordIn. Built once at package init for each word list.
func groupByFirst(words []string) [256][]string {
	var byFirst [256][]string
	for _, w := range words {
		if w == "" {
			continue
		}
		k := asciiLower(w[0])
		byFirst[k] = append(byFirst[k], w)
	}
	return byFirst
}

var (
	progressByFirst = groupByFirst(progressWords)
	toolByFirst     = groupByFirst(toolWords)
)

func asciiFoldEqual(a, b string) bool {
	for i := 0; i < len(a); i++ {
		if asciiLower(a[i]) != asciiLower(b[i]) {
			return false
		}
	}
	return true
}

// isWordByte reports whether c continues an ASCII word, the word-boundary
// complement hasAnchoredWordIn and the progress-verb recovery share.
func isWordByte(c byte) bool {
	return ('0' <= c && c <= '9') || ('A' <= c && c <= 'Z') || ('a' <= c && c <= 'z') || c == '_'
}

func asciiLower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

// maybeResult anchors on the exact uppercase protocol words, colon included.
// start is anchoredStart(s, ""), computed once by the caller.
func maybeResult(s, start string) bool {
	return strings.HasPrefix(start, "RESULT:") || strings.HasPrefix(start, "PATH:") ||
		strings.HasPrefix(start, "RELEVANT:") || strings.HasPrefix(start, "COMMIT:") ||
		strings.HasPrefix(start, "SUBJECT:")
}

// maybeProgress gates progressRe: an anchored verb at a word boundary.
// start is anchoredStart(s, ""), computed once by the caller.
//
// progressRe is (?i), and Go folds ſ (U+017F) to s and K (U+212A) to k, so
// a verb spelled with either ("ſearching", "checKing", "proceſsing")
// matches progressRe while no ASCII bucket matches it: hasAnchoredWordIn
// buckets by the folded ASCII first byte and compares bytes, so a folded
// rune at the anchor never reaches its bucket, and one in the interior
// fails the byte compare against the bucket word. A non-ASCII rune among
// the first maxProgressRunes runes of the anchor therefore defers to
// progressRe -- the same trip-or-skip discipline maybeError applies to
// the whole line. Lines the bucket already matched never scan, and
// ordinary non-ASCII narration whose accent falls inside that window
// pays one anchored regex run the ASCII fast path skipped; that is the
// soundness price, and the alternative is downgrading folded verbs to
// Plain. When the regex matches a folded spelling, classify's fallback
// returns strings.ToLower of the matched text, ſ/K retained, which is
// the collapse key those spellings have always had from that fallback.
func maybeProgress(s, start string) bool {
	if hasAnchoredWordIn(start, &progressByFirst) {
		return true
	}
	// Byte scan, not rune decode: before the first non-ASCII byte every
	// rune is one byte, so the first non-ASCII rune of the window starts
	// within its first maxProgressRunes bytes, and any byte >= 0x80
	// there is such a rune's lead. A non-ASCII byte past that window
	// cannot be part of a verb. The equivalence is pinned by
	// TestProgressPrefilterDeferToFoldedVerbs.
	for i := 0; i < maxProgressRunes && i < len(start); i++ {
		if start[i] >= 0x80 {
			return true
		}
	}
	return false
}

// maxProgressRunes is the rune count of the longest progress word, the
// window maybeProgress scans for a folded rune: a folded verb's runes
// are the bucket word's runes, so no fold spelling reaches past it.
var maxProgressRunes = func() int {
	n := 0
	for _, w := range progressWords {
		if l := utf8.RuneCountInString(w); l > n {
			n = l
		}
	}
	return n
}()

// maybeTool: an anchored tool word, optionally behind the decoration
// symbols allowed before it.
func maybeTool(s string) bool {
	return hasAnchoredWordIn(anchoredStart(s, "✓✔✗✘⏺⎿·•>"), &toolByFirst)
}

// maybeGutter gates gutterRe: the first non-space rune must be one of the
// gutter symbols, since the regex requires at least one after the spaces.
func maybeGutter(s string) bool {
	t := anchoredStart(s, "")
	if t == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(t)
	return strings.ContainsRune("|│┃⎿⏺•▌", r)
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' {
			return true
		}
	}
	return false
}

// maybeError is a case-insensitive trigram prefilter for errorRe. Every
// errorRe word carries one of these trigrams; a line without any cannot
// match. No benchmark backs a figure here: the prefilter is a work-count
// gate (TestMaybeErrorCoversErrorWords), not a timed verdict.
//
// The scan is byte-wise but errorRe is (?i): Go folds K (U+212A) to k and
// ſ (U+017F) to s, so a spelling folded onto an error word can match
// errorRe while no ASCII trigram trips. Those two runes are the only
// non-ASCII runes whose simple fold is an ASCII letter (verified over
// every rune), so a non-ASCII byte is decoded and tested: a foldable
// rune, or an invalid byte whose fold cannot be judged, trips the
// prefilter, and any other non-ASCII rune is skipped at its width.
// Tripping on every non-ASCII byte instead ran errorRe on every line
// carrying an accented letter or an emoji.

// errorTrigRound marks lowered first bytes that can start an errorRe
// trigram. Digits and punctuation fold onto letters under |32, so the
// table is checked on the lowered byte and the switch still decides.
var errorTrigRound = [256]bool{
	'd': true, 'e': true, 'f': true, 'p': true, 'r': true, 't': true,
}

func maybeError(s string) bool {
	// One pass. A non-ASCII byte is decoded once: ſ and K (the only
	// fold-to-ASCII runes) and invalid bytes trip outright, every other
	// rune is skipped at its width so the trigram test never starts
	// inside it. Bytes that cannot start an error trigram leave after
	// the range test (errorTrigRound), so plain narration pays one
	// lookup per byte rather than three lowered loads and a nine-arm
	// compare.
	for i := 0; i < len(s); {
		if s[i] >= 0x80 {
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError || r == 'ſ' || r == 'K' {
				return true
			}
			i += size
			continue
		}
		if i+3 > len(s) || !errorTrigRound[s[i]|32] {
			i++
			continue
		}
		a, b, c := s[i]|32, s[i+1]|32, s[i+2]|32
		i++
		switch [3]byte{a, b, c} {
		case [3]byte{'e', 'r', 'r'}, [3]byte{'f', 'a', 'i'}, [3]byte{'p', 'a', 'n'},
			[3]byte{'f', 'a', 't'}, [3]byte{'d', 'e', 'n'}, [3]byte{'r', 'e', 'f'},
			[3]byte{'t', 'i', 'm'}, [3]byte{'e', 'x', 'c'}, [3]byte{'t', 'r', 'a'}:
			return true
		}
	}
	return false
}

// classifyDiff recognizes unified-diff lines and reports whether the line was
// one. A diff is entered on an unmistakable header and left on the first line
// that cannot belong to one, so ordinary prose starting with "-" is never
// mistaken for a deletion.
// maybeDiffStart gates diffStartRe by its literal prefixes. The hunk
// alternative needs a trailing @@ only the regex can settle, so '@'
// defers to it; every other alternative starts with the prefix checked
// here, which is what makes the check a necessary condition.
func maybeDiffStart(s string) bool {
	if s == "" {
		return false
	}
	switch s[0] {
	case 'd':
		return strings.HasPrefix(s, "diff --git ")
	case 'i':
		return strings.HasPrefix(s, "index ")
	case '-':
		return strings.HasPrefix(s, "--- ")
	case '+':
		return strings.HasPrefix(s, "+++ ")
	case '@':
		return true
	case '=':
		return strings.HasPrefix(s, "=== modified file")
	}
	return false
}

func (n *Normalizer) classifyDiff(s string) (Kind, bool) {
	if maybeDiffStart(s) && diffStartRe.MatchString(s) {
		n.inDiff = true
		// maybeDiffStart already proved the "+" and "-" arms carry
		// "+++ " and "--- " (space included), so the first byte alone
		// decides here; the regex match above settles the rest.
		switch s[0] {
		case '+':
			return DiffAdd, true
		case '-':
			return DiffDel, true
		default:
			return DiffMeta, true
		}
	}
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
	n.inDiff = false
	return Plain, false
}
