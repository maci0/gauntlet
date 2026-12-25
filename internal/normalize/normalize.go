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
	"encoding/binary"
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
)

// lazyRegexp compiles expr on first use: compiled at package init, every
// command pays for patterns only a run reads.
func lazyRegexp(expr string) func() *regexp.Regexp {
	return sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(expr) })
}

var (
	// opencode's session header: "> build · ox-alpha-free" (mode and model).
	opencodeHeaderRe = lazyRegexp(`^>\s+\S+\s+·\s+\S+\s*$`)

	progressRe = lazyRegexp(`(?i)^[\s\p{Z}]*(reading|searching|scanning|thinking|indexing|analyzing|analysing|processing|loading|writing|compiling|running|checking|fetching|downloading|uploading|applying|saving|generating|querying|watching|waiting)\b`)

	errorRe = lazyRegexp(`(?i)\b(error|failed|failure|exception|traceback|panic|fatal|refused|denied|timed out)\b`)

	// A host with no dot is still an address when git prints one:
	// alice@myhost.(none) is the auto-detect error, and user@localhost
	// names the account on the machine. Require the host part to start
	// and end alphanumeric, so a sentence-ending dot or a trailing
	// separator is not taken for part of the address.
	emailRe = lazyRegexp(`[A-Za-z0-9._%+-]+@[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?(?:\.\(none\))?`)

	// What follows an "@" and names no host: the efforts the agent CLIs
	// document ("claude:opus@high"), a model's date, a package's or an
	// action's version or commit, and an image's pixel density. Two numbers
	// or three are a version; four, or one, can be an address. A duration is
	// that of a temporary jobs limit ("2@10m0s").
	atVersionRe = lazyRegexp(`@(?:none|minimal|low|medium|high|xhigh|max|latest|[0-9]{8}|[0-9a-f]{40}` +
		`|(?:v[0-9]+(?:\.[0-9]+)*|[0-9]+(?:\.[0-9]+){1,2})(?:-[0-9A-Za-z]+(?:\.[0-9]+)*)?` +
		`|[1-4]x\.(?:png|jpe?g|gif|webp)|(?:[0-9]+(?:\.[0-9]+)?(?:h|ms|m|s))+)$`)
)

// RedactEmails replaces email addresses in s with [redacted].
func RedactEmails(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	return emailRe().ReplaceAllStringFunc(s, func(m string) string {
		if atVersionRe().MatchString(m) {
			return m
		}
		return "[redacted]"
	})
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
// the next non-matching line arrives, so callers must also call Flush, when the
// stream pauses and at EOF.
func (n *Normalizer) Push(raw string) []Line {
	return n.push(raw, false)
}

// PushBorrowed is Push for a caller whose raw string is backed by a reusable
// buffer. The text is cleaned and truncated before locking, and cloned only
// when retained for duplicate collapsing.
func (n *Normalizer) PushBorrowed(raw string) []Line {
	return n.push(raw, true)
}

func (n *Normalizer) push(raw string, borrowed bool) []Line {
	var text string
	w := n.cfg.MaxWidth
	if w > 1 && len(raw) > w {
		if fast, ok := fastTruncatePrefix(raw, w); ok {
			text = fast
			borrowed = false // concatenation inside fastTruncatePrefix always allocates
		}
	}
	if text == "" {
		var ok bool
		text, ok = clean(raw)
		if !ok {
			return nil
		}
		if w > 0 && len(text) > w {
			text = Truncate(text, w)
		}
	}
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
	if borrowed {
		text = strings.Clone(text)
	}
	n.lastText, n.pendKind, n.pendCount = text, kind, 1
	return out
}

// fastTruncatePrefix returns clean(raw) truncated to w code points when raw
// starts with w+1 simple runes that survive clean and Truncate verbatim and no
// carriage return appears in the tail to reset the line.
func fastTruncatePrefix(raw string, w int) (string, bool) {
	if raw[0] <= ' ' || raw[0] == '|' || raw[0] >= utf8.RuneSelf {
		return "", false
	}
	if raw[w] > ' ' && firstNonPrintableASCII(raw[:w+1]) > w {
		if strings.IndexByte(raw[w+1:], '\r') < 0 && hasASCIILetter(raw[:w+1]) {
			return raw[:w] + "…", true
		}
		return "", false
	}
	end, cutAt := 0, 0
	var lastR rune
	for i := range w + 1 {
		if end == len(raw) {
			return "", false
		}
		if i == w {
			cutAt = end
		}
		c := raw[end]
		if c < utf8.RuneSelf {
			if c < 0x20 || c == 0x7f {
				return "", false
			}
			lastR = rune(c)
			end++
			continue
		}
		r, size := utf8.DecodeRuneInString(raw[end:])
		if (r == utf8.RuneError && size == 1) || !isSimpleGraphemeRune(r) {
			return "", false
		}
		lastR = r
		end += size
	}
	if lastR == ' ' || lastR == 0x00a0 || (lastR >= utf8.RuneSelf && unicode.IsSpace(lastR)) {
		return "", false
	}
	if strings.IndexByte(raw[end:], '\r') < 0 && hasASCIILetter(raw[:cutAt]) {
		return raw[:cutAt] + "…", true
	}
	return "", false
}

// Flush emits any line held back for duplicate collapsing, plus a note about
// rate-limited lines.
func (n *Normalizer) Flush() []Line {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.flushPending()
	if n.suppressed > 0 {
		lines := " lines"
		if n.suppressed == 1 {
			lines = " line"
		}
		out = append(out, Line{
			Text: "… " + strconv.Itoa(n.suppressed) + lines + " suppressed (rate limit)",
			Kind: Plain,
		})
		n.suppressed = 0
	}
	return out
}

// Holding reports whether Flush would return a line.
func (n *Normalizer) Holding() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.pendCount > 0 || n.suppressed > 0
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
	end := len(raw)
	for end > 0 && (raw[end-1] == '\r' || raw[end-1] == '\n') {
		end--
	}
	s := raw[:end]
	if i := firstNonPrintableASCII(s); i < len(s) {
		// A carriage return rewrites the line in place: only the last segment
		// is what the terminal would have shown.
		if strings.IndexByte(s[i:], '\r') >= 0 {
			s, i = s[strings.LastIndexByte(s, '\r')+1:], 0
		}
		s = strip(s, i, "    ", true)
	}
	// Drop the decorative left gutter, then judge what is left. Doing this
	// before the emptiness checks is what turns opencode's "|" continuation
	// lines into either real content or nothing.
	lead := anchoredStart(s, "")
	if lead != "" && (lead[0] == '|' || lead[0] >= 0x80) {
		if rest := anchoredStart(lead, gutterRunes); rest != "" && len(rest) < len(lead) {
			s = rest
		}
	}
	if len(s) > 0 && (s[len(s)-1] <= ' ' || s[len(s)-1] >= 0x80) {
		s = strings.TrimRightFunc(s, unicode.IsSpace)
	}
	// Decoration holds no ASCII letter, and nearly every other line does.
	if !hasASCIILetter(s) {
		for _, noise := range [...]string{punctRunes, spinnerRunes, boxRunes} {
			if anchoredStart(s, noise) == "" {
				return "", false
			}
		}
	}
	return s, true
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
	// maybeResult, maybeTool, and matchProgress all anchor after leading
	// spaces; compute that strip once per line.
	start := anchoredStart(s, "")
	switch {
	case len(s) > 1 && s[0] == '>' && opencodeHeaderRe().MatchString(s):
		// Which model an agent picked is worth knowing once; opencode reprints
		// it, so it is treated as progress and collapsed by verb.
		return Progress, ""
	case maybeResult(start):
		return Result, ""
	case maybeTool(start):
		return Tool, ""
	}
	if verb, ok := matchProgress(s, start); ok {
		return Progress, verb
	}
	if maybeError(s) && (reportsError(s) || (strings.Contains(s, "\u017f") || strings.Contains(s, "\u212a")) && errorRe().MatchString(s)) {
		return Error, ""
	}
	return Plain, ""
}

// progressWords mirrors progressRe's alternation; toolWords is the
// anchored tool list classify matches directly. A prefilter list that
// drifts silently downgrades lines to Plain, so
// TestClassifyPrefiltersCoverPatterns pins one line per shape. errorWords
// mirrors errorRe's, which only a line spelled with a folded rune needs.
var (
	progressWords = []string{"reading", "searching", "scanning", "thinking", "indexing", "analyzing", "analysing", "processing", "loading", "writing", "compiling", "running", "checking", "fetching", "downloading", "uploading", "applying", "saving", "generating", "querying", "watching", "waiting"}
	toolWords     = []string{"bash", "read", "edit", "write", "grep", "glob", "list", "search", "patch", "apply_patch", "str_replace", "multiedit", "todowrite", "todoread", "webfetch", "websearch", "task", "shell", "exec"}
	errorWords    = []string{"error", "failed", "failure", "exception", "traceback", "panic", "fatal", "refused", "denied", "timed out"}
)

// anchoredStart returns s with a leading run of spaces and separators
// removed, plus runs of symbols when symbols is non-empty: where an
// anchored pattern's word would start, found without running it. Spaces
// are unicode.IsSpace, a superset of the regexes' [\s\p{Z}], so a match
// the regex sees is never skipped.
func anchoredStart(s, symbols string) string {
	if symbols == "" {
		if len(s) > 0 && s[0] > ' ' && s[0] < 0x80 {
			return s
		}
		for len(s) > 0 {
			c := s[0]
			if c < 0x80 {
				if c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r' {
					s = s[1:]
					continue
				}
				return s
			}
			r, size := utf8.DecodeRuneInString(s)
			if unicode.IsSpace(r) {
				s = s[size:]
				continue
			}
			return s
		}
		return s
	}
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
		if unicode.IsSpace(r) || strings.ContainsRune(symbols, r) {
			s = s[size:]
			continue
		}
		break
	}
	return s
}

// matchAnchoredWord reports whether s starts with a word from the byFirst
// group (words bucketed by lowercased first byte) at a word boundary, and
// returns the canonical word. Bucketing by first byte means a line whose head
// starts with none of the listed words leaves after one lookup instead of a
// fold-compare against every word.
func matchAnchoredWord(s string, byFirst *[256][]string) (string, bool) {
	if s == "" {
		return "", false
	}
	for _, w := range byFirst[asciiLower(s[0])] {
		if len(s) >= len(w) && asciiFoldEqual(s[:len(w)], w) &&
			(len(s) == len(w) || !isWordByte(s[len(w)])) {
			return w, true
		}
	}
	return "", false
}

// groupByFirst buckets words by lowercased first byte, for
// matchAnchoredWord. Built once at package init for each word list.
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
	errorByFirst    = groupByFirst(errorWords)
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
// complement matchAnchoredWord uses.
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
func maybeResult(start string) bool {
	if start == "" {
		return false
	}
	switch start[0] {
	case 'R':
		return strings.HasPrefix(start, "RESULT:") || strings.HasPrefix(start, "RELEVANT:")
	case 'P':
		return strings.HasPrefix(start, "PATH:")
	case 'C':
		return strings.HasPrefix(start, "COMMIT:")
	case 'S':
		return strings.HasPrefix(start, "SUBJECT:")
	}
	return false
}

func hasNonASCIIPrefix(s string, n int) bool {
	if len(s) < n {
		n = len(s)
	}
	const hi = 0x8080808080808080
	i := 0
	for ; i+8 <= n; i += 8 {
		if binary.LittleEndian.Uint64([]byte(s[i:i+8]))&hi != 0 {
			return true
		}
	}
	if i < n {
		if n >= 8 {
			return binary.LittleEndian.Uint64([]byte(s[n-8:n]))&hi != 0
		}
		for ; i < n; i++ {
			if s[i] >= 0x80 {
				return true
			}
		}
	}
	return false
}

// matchProgress checks whether start begins with a progress verb and returns
// the canonical lowercase verb in a single pass, falling back to progressRe
// only when a non-ASCII byte appears within the verb window (folded ſ/K).
func matchProgress(s, start string) (string, bool) {
	if w, ok := matchAnchoredWord(start, &progressByFirst); ok {
		return w, true
	}
	if hasNonASCIIPrefix(start, maxProgressRunes) {
		if m := progressRe().FindStringSubmatchIndex(s); m != nil {
			return strings.ToLower(s[m[2]:m[3]]), true
		}
	}
	return "", false
}

// maxProgressRunes is the rune count of the longest progress word, the
// window matchProgress scans for a folded rune: a folded verb's runes
// are the bucket word's runes, so no fold spelling reaches past it.
var maxProgressRunes = func() int {
	n := 0
	for _, w := range progressWords {
		n = max(n, utf8.RuneCountInString(w))
	}
	return n
}()

// maybeTool: an anchored tool word, optionally behind the decoration
// symbols allowed before it. start is anchoredStart(s, "").
func maybeTool(start string) bool {
	if start == "" {
		return false
	}
	if c := start[0]; c < 0x80 && c != '>' {
		_, ok := matchAnchoredWord(start, &toolByFirst)
		return ok
	}
	_, ok := matchAnchoredWord(anchoredStart(start, "✓✔✗✘⏺⎿·•>"), &toolByFirst)
	return ok
}

func hasASCIILetter(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' {
			return true
		}
	}
	return false
}

// errorTrigTbl packs the 9 errorRe trigram position masks (3 consecutive bits
// per trigram for Bitap state stepping) and a non-ASCII bit per byte:
//   - bits  3k+0..3k+2: 1st, 2nd, 3rd byte of trigram k (k = 0..8)
//   - bit           27: b >= 0x80 (non-ASCII)
var errorTrigTbl = func() [256]uint32 {
	var t [256]uint32
	add := func(bit uint, c0, c1, c2 string) {
		m0 := uint32(1) << (bit * 3)
		m1 := m0 << 1
		m2 := m0 << 2
		for i := range len(c0) {
			t[c0[i]] |= m0
		}
		for i := range len(c1) {
			t[c1[i]] |= m1
		}
		for i := range len(c2) {
			t[c2[i]] |= m2
		}
	}
	add(0, "eE", "rR", "rR")
	add(1, "fF", "aA", "iI")
	add(2, "pP", "aA", "nN")
	add(3, "fF", "aA", "tT")
	add(4, "dD", "eE", "nN")
	add(5, "rR", "eE", "fF")
	add(6, "tT", "iI", "mM")
	add(7, "eE", "xX", "cC")
	add(8, "tT", "rR", "aA")
	for b := 0x80; b < 256; b++ {
		t[b] = 1 << 27
	}
	return t
}()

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
func maybeError(s string) bool {
	if len(s) < 3 {
		return false
	}
	const hitMask = uint32(0o444444444)
	var p1, p2, hits, nonASCII uint32
	i := 0
	for i+4 <= len(s) {
		v0 := errorTrigTbl[s[i]]
		v1 := errorTrigTbl[s[i+1]]
		v2 := errorTrigTbl[s[i+2]]
		v3 := errorTrigTbl[s[i+3]]
		nonASCII |= v0 | v1 | v2 | v3
		// A trigram ends at byte j iff ((v[j-2]<<2) & (v[j-1]<<1) & v[j]) hits bit 3k+2.
		// Shifts of bits 3k+0..3k+2 never collide with another trigram's bit 3k'+2.
		h0 := p2 & p1 & v0
		h1 := (p1 << 1) & (v0 << 1) & v1
		h2 := (v0 << 2) & (v1 << 1) & v2
		h3 := (v1 << 2) & (v2 << 1) & v3
		hits |= h0 | h1 | h2 | h3
		p2 = v2 << 2
		p1 = v3 << 1
		i += 4
	}
	for ; i < len(s); i++ {
		v := errorTrigTbl[s[i]]
		nonASCII |= v
		hits |= p2 & p1 & v
		p2 = p1 << 1
		p1 = v << 1
	}
	if hits&hitMask != 0 {
		return true
	}
	if nonASCII&(1<<27) == 0 {
		return false
	}
	// Only ſ (U+017F) and K (U+212A) fold to ASCII letters under Go's (?i);
	// invalid UTF-8 also trips conservatively.
	for i := 0; i < len(s); {
		if s[i] < 0x80 {
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError || r == 'ſ' || r == 'K' {
			return true
		}
		i += size
	}
	return false
}

// reportsError reports whether any word of s is one of errorWords.
func reportsError(s string) bool {
	inWord := false
	for i := range len(s) {
		starts := !inWord
		inWord = isWordByte(s[i])
		if starts && inWord {
			if _, ok := matchAnchoredWord(s[i:], &errorByFirst); ok {
				return true
			}
		}
	}
	return false
}

// startsDiff reports whether s is a line only a unified diff has.
func startsDiff(s string) bool {
	if s == "" {
		return false
	}
	switch s[0] {
	case 'd':
		return strings.HasPrefix(s, "diff --git ")
	case 'i':
		hash, ok := strings.CutPrefix(s, "index ")
		return ok && len(hash) >= 4 && strings.Trim(hash[:4], "0123456789abcdef") == ""
	case '-':
		return strings.HasPrefix(s, "--- a/") || strings.HasPrefix(s, "--- /dev/null")
	case '+':
		return strings.HasPrefix(s, "+++ b/") || strings.HasPrefix(s, "+++ /dev/null")
	case '@':
		hunk, ok := strings.CutPrefix(s, "@@ ")
		return ok && strings.Contains(hunk, " @@")
	case '=':
		return strings.HasPrefix(s, "=== modified file")
	}
	return false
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
