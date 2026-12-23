// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package normalize

import (
	"bytes"
	"encoding/binary"
	"io"
	"math/bits"
	"os"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// Sanitize strips control and formatting characters from untrusted display
// text (file names, prompt descriptions, agent output shown outside the feed),
// and repairs bytes that are not valid UTF-8 (see stripControl). A value that
// survives it unchanged is safe to show and to store as text; one that does
// not carried something a reader could not be shown verbatim.
func Sanitize(s string) string {
	// One scan settles tab, control, and validity together: the previous
	// ReplaceAll pass allocated a copy of every tabbed string and then
	// stripControl rescanned it. A tab here becomes one space (not the
	// four stripControl uses: Sanitize's contract, pinned by tests).
	idx := firstNonPrintableASCII(s)
	if idx == len(s) {
		return s
	}
	return sanitizeFrom(s, idx, " ", false)
}

// ansiSeqEnd returns the end index of the ANSI/OSC/single-char escape sequence
// starting at s[i] == 0x1b, or i+1 when no sequence matches (dropping ESC).
// Mirrors:
//
//	\x1b\[[0-9;?]*[ -/]*[@-~]
//	|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)
//	|\x1b\][^\x07\x1b]*$
//	|\x1b[@-Z\\-_]
func ansiSeqEnd(s string, i int) int {
	n := len(s)
	if i+1 >= n {
		return n
	}
	switch s[i+1] {
	case '[':
		j := i + 2
		for j < n && ((s[j] >= '0' && s[j] <= '9') || s[j] == ';' || s[j] == '?') {
			j++
		}
		for j < n && s[j] >= ' ' && s[j] <= '/' {
			j++
		}
		if j < n && s[j] >= '@' && s[j] <= '~' {
			return j + 1
		}
		return i + 1
	case ']':
		j := i + 2
		for j < n && s[j] != 0x07 && s[j] != 0x1b {
			j++
		}
		if j == n {
			return n
		}
		if s[j] == 0x07 {
			return j + 1
		}
		if j+1 < n && s[j+1] == '\\' {
			return j + 2
		}
		// Unterminated OSC stopped by a non-ST ESC: the fourth alternative
		// (\x1b[@-Z\\-_]) still consumes "\x1b]".
		return i + 2
	default:
		if c := s[i+1]; (c >= '@' && c <= 'Z') || (c >= '\\' && c <= '_') {
			return i + 2
		}
		return i + 1
	}
}

func sanitizeFrom(s string, idx int, tab string, stripANSI bool) string {
	// Slow path: rebuild rune by rune starting from the first non-printable
	// ASCII byte at idx. Printable-ASCII runs (the common shape: a long path
	// with one hostile byte near the end) are skipped in one pass.
	clean := true
	at := idx
	for i := idx; i < len(s); {
		if s[i] >= 0x20 && s[i] <= 0x7e {
			i++
			continue
		}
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
	// The prefix before the first bad rune is already clean text; tabs
	// expand to tab (" " for Sanitize, "    " for stripControl).
	var b strings.Builder
	b.Grow(len(s))
	runStart := 0
	flush := func(i int) {
		if runStart < i {
			b.WriteString(s[runStart:i])
		}
	}
	for i := at; i < len(s); {
		c := s[i]
		if c >= 0x20 && c <= 0x7e {
			i++
			continue
		}
		if c < 0x80 {
			flush(i)
			if stripANSI && c == 0x1b {
				i = ansiSeqEnd(s, i)
			} else {
				if c == '\t' {
					b.WriteString(tab)
				}
				i++
			}
			runStart = i
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			flush(i)
			b.WriteRune(utf8.RuneError)
			i++
			runStart = i
		} else if isControl(r) {
			flush(i)
			i += size
			runStart = i
		} else {
			i += size
		}
	}
	flush(len(s))
	return b.String()
}

// Display makes untrusted text safe to write to a terminal while leaving every
// visible character alone: ANSI/OSC escape sequences, C0/C1 controls, and
// Unicode formatting characters (bidi overrides included) are removed. It is
// for lines that reach the user without passing through a Normalizer -- raw
// echo mode and structured stream events -- where clean() never ran. An
// unterminated escape sequence degrades to inert punctuation: the ESC byte
// itself is always stripped, so no fragment can drive the terminal.
func Display(s string) string {
	idx := firstNonPrintableASCII(s)
	if idx == len(s) {
		return s
	}
	return sanitizeFrom(s, idx, " ", true)
}

// Document is Display for text that is more than one line: every line is
// sanitized as Display would sanitize it, and the line breaks survive. Display
// drops them because its callers read one line at a time and a bare LF there is
// a stray byte; a prompt is a document, and Display's contract would fold the
// whole thing onto a single line.
func Document(s string) string {
	if !strings.Contains(s, "\n") {
		return Display(s)
	}
	// Fast path: '\n' is printable ASCII for Sanitize except it is a
	// control rune (isControl), so Sanitize whole-string would drop it.
	// documentClean rejects ESC along with any other control, tab,
	// formatting rune, or invalid byte, so clean multiline text returns
	// unchanged with zero allocations.
	if documentClean(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	rest := s
	for {
		i := strings.IndexByte(rest, '\n')
		if i < 0 {
			b.WriteString(Display(rest))
			return b.String()
		}
		b.WriteString(Display(rest[:i]))
		b.WriteByte('\n')
		rest = rest[i+1:]
	}
}

// documentClean reports whether every rune of s other than '\n' would
// pass Sanitize unchanged: no tab, control (including ESC), formatting,
// or invalid byte.
func documentClean(s string) bool {
	for i := 0; i < len(s); {
		if (s[i] >= 0x20 && s[i] <= 0x7e) || s[i] == '\n' {
			i++
			continue
		}
		if s[i] < 0x80 {
			return false
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if (r == utf8.RuneError && size <= 1) || needsStripControl(r) {
			return false
		}
		i += size
	}
	return true
}

// Repair turns every byte that is not valid UTF-8 into U+FFFD, one per byte,
// leaving every other character alone. It is the repair Sanitize performs,
// on its own, for text that is compared rather than shown: an agent's printed
// path has been through the agent-side sanitizer and is already repaired,
// while the same file name from git still carries the raw bytes the
// filesystem holds, and the two would never match without this.
func Repair(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size <= 1 {
			b.WriteRune(utf8.RuneError)
			i++
			continue
		}
		b.WriteString(s[i : i+size])
		i += size
	}
	return b.String()
}

// Truncate cuts s to at most w code points of content, without splitting a
// UTF-8 sequence, and marks a cut by appending an ellipsis after them, so a
// cut result holds up to w+1 code points. A w of 1 or less leaves the
// string whole: the mark is the only thing that could fit, and a line reduced
// to a bare ellipsis tells a reader nothing. Code points are a bound, not a
// layout measurement: wide characters occupy two terminal cells and a
// combining mark zero, so display-width cutting lives with the dashboard,
// which owns the column math.
//
// Bytes that are not valid UTF-8 are repaired first, so the result is always
// text. The cut is on a rune boundary by construction, but the boundary of a
// decoded U+FFFD is the byte before it, not a rune a reader can be shown: a
// file name the filesystem holds raw, cut at an unpaired byte, would go out
// holding the half of a character the terminal and every width measurement
// downstream have to guess at.
func Truncate(s string, w int) string {
	return truncate(s, w, true)
}

// truncate is Truncate with the repair step made conditional. A caller
// whose input is already valid UTF-8 (Push, whose clean/stripControl
// returned it) passes needRepair=false: Repair is then identity, and
// skipping it is exact.
func truncate(s string, w int, needRepair bool) string {
	if w <= 1 || len(s) <= w {
		if needRepair {
			return Repair(s)
		}
		return s
	}
	// The repair and the rune count run only over the window that decides
	// the cut: every code point past w+1 can sit unchanged behind the mark,
	// so a line megabytes long costs the same as one just past the cap.
	win, more, ascii := cutWindow(s, w, needRepair)
	if !more {
		return win
	}
	// The mark reports a cut, so it appears only when Clip took one: a string
	// longer in bytes than w but within w code points comes back whole.
	return clipRunes(win, w, ascii) + "…"
}

// cutWindow returns a prefix of s holding w+1 code points (after repair in
// window) and whether more code points follow it. Repairing only the
// window keeps the cut on rune boundaries, since a repair past the window
// is behind the ellipsis and never shown; the window's own tail keeps one
// spare code point so an oversized cluster straddling the boundary is
// decided by the grapheme walk over the window, as it was over the whole.
// The third return reports the first w+1 bytes proved printable ASCII by
// the fast path below, so clipRunes need not rescan a prefix cutWindow
// just proved; it is false on every other path. A not-more result is
// already repaired when repair was asked for, so a caller taking it
// whole shows valid text.
func cutWindow(s string, w int, needRepair bool) (string, bool, bool) {
	if len(s) > w && printableASCIIPrefix(s, w+1) {
		return s[:w+1], true, true
	}
	n := 0
	valid := true
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size <= 1 {
			valid = false
		}
		n++
		if n > w {
			win := s[:i+size]
			if needRepair {
				win = Repair(win)
			}
			return win, true, false
		}
		i += size
	}
	if needRepair && !valid {
		return Repair(s), false, false
	}
	return s, false, false
}

// RedactHome rewrites the operator's home directory to "~" wherever it appears
// in s, so text kept for later (a journal line, a command line) carries no OS
// account name. The path stays the one the operator recognizes and can expand,
// so nothing is lost but the account.
//
// A home of "/", or one this process cannot resolve, is left alone: replacing
// every separator would shorten nothing and mangle the text. An occurrence is
// rewritten only where it is a whole path component, so "/home/alice" does not
// shorten the unrelated "/home/alicia".
//
// homePrefix returns the resolved home directory with trailing separators cut,
// or "" when unresolved or "/".
func homePrefix() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == string(os.PathSeparator) {
		return ""
	}
	if home[len(home)-1] == os.PathSeparator {
		return strings.TrimRight(home, string(os.PathSeparator))
	}
	return home
}

// RedactHome rewrites the operator's home directory to "~" at whole path-component boundaries. See the comment on homePrefix for the full rule.
func RedactHome(s string) string {
	home := homePrefix()
	if home == "" {
		return s
	}
	// Most values carry no home at all (a relative dir, a path on another
	// mount): hand them back without copying. The first hit is the scan's
	// start, not a separate Contains pass over the same bytes.
	first := strings.Index(s, home)
	if first < 0 {
		return s
	}
	// Until a whole-component hit is replaced, the output is byte-identical
	// to the input, so a line of partial-component hits only (somebody
	// else's path that merely starts with home's bytes, "/home/alice2")
	// returns without the copy a builder would have made. The partial
	// branch below is left whole and the scan resumes past it: emitting
	// one byte of home and rewinding the cursor to i+1 dropped the rest
	// of the match, so the account name stayed in the output
	// ("/home/alice and /home/alice/x" kept its first occurrence) and the
	// search could no longer see a later one.
	var b strings.Builder
	rest := s[first:]
	for {
		i := strings.Index(rest, home)
		if i < 0 {
			if b.Cap() == 0 {
				return s
			}
			b.WriteString(rest)
			return b.String()
		}
		after := rest[i+len(home):]
		if after != "" && after[0] != os.PathSeparator {
			if b.Cap() > 0 {
				b.WriteString(rest[:i+len(home)])
			}
			rest = after
			continue
		}
		if b.Cap() == 0 {
			b.Grow(len(s))
			b.WriteString(s[:len(s)-len(rest)+i])
		} else {
			b.WriteString(rest[:i])
		}
		b.WriteString("~")
		rest = after
	}
}

// maxPendingBytes caps the partial line a DisplayWriter holds while waiting
// for its newline. A child that streams one endless line would otherwise grow
// the buffer without bound; past the cap the writer emits what it has and
// keeps going, so nothing is dropped.
const maxPendingBytes = 1 << 20

// maxRetainedHeld is the largest backing buffer DisplayWriter keeps across
// drained lines; an oversized buffer is released once empty.
const maxRetainedHeld = 64 << 10

// DisplayWriter filters untrusted bytes on their way to a terminal, for a
// child process whose output is streamed rather than parsed line by line. Give
// each of the child's streams its own: mu serializes Write and Flush so two
// goroutines copying one stream into one writer cannot interleave held
// appends and lose or duplicate bytes.
//
// Every visible character survives, so this changes no output a normal program
// produces. What it removes is the part of the child's output the producer does
// not control: a file name read out of a hostile tree carries escape sequences
// and bidi overrides into the operator's terminal.
type DisplayWriter struct {
	mu   sync.Mutex
	dst  io.Writer
	held []byte
}

// NewDisplayWriter returns a writer that passes each complete line of its
// input through Display before writing it to dst. A trailing partial line is
// held until Flush.
func NewDisplayWriter(dst io.Writer) *DisplayWriter {
	return &DisplayWriter{dst: dst}
}

// displayClean reports whether Display would return the line's text
// unchanged: every byte printable ASCII (0x20..0x7e), which excludes ESC
// (0x1b), '\r', '\t', and all other controls.
func displayClean(line []byte) bool {
	for _, c := range line {
		if c < 0x20 || c > 0x7e {
			return false
		}
	}
	return true
}

// Write implements io.Writer, forwarding the line-structured form of whatever
// p carries. It always reports len(p): a line the destination rejects comes
// back as the error, which is where an io.Writer reports it.
//
// A complete line that arrives whole in p and needs no held prefix is
// displayed in place, without copying p into held first: the copy bought
// nothing for that line, since drain renders held[:cut] and then discards
// it. Only a line split across writes, or one still growing past the
// pending cap, goes through held.
func (w *DisplayWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			// Still growing: hold it, subject to the pending cap.
			// Past the cap drain emits the oldest prefix now, so
			// an endless line cannot grow without bound.
			w.held = append(w.held, p...)
			return n, w.drain("", false)
		}
		if len(w.held) == 0 {
			// A clean line (by far the common case for a child writing
			// ordinary output) goes to dst without a string copy or a
			// concatenation: it is the caller's bytes plus its newline.
			line := p[:i]
			if displayClean(line) {
				// One write for the caller's bytes plus newline: two
				// writes per clean line doubled the dst syscall (and
				// any locking inside it) on the common path.
				if _, err := w.dst.Write(p[:i+1]); err != nil {
					return n, err
				}
			} else if _, err := io.WriteString(w.dst, Display(string(line))+"\n"); err != nil {
				return n, err
			}
			p = p[i+1:]
			continue
		}
		w.held = append(w.held, p[:i]...)
		if err := w.drain("\n", false); err != nil {
			return n, err
		}
		p = p[i+1:]
	}
}

// Flush writes back a partial line the child left unterminated, which is the
// last thing a killed or newline-less process owes the reader.
func (w *DisplayWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.drain("", true)
}

// drain emits what is held, followed by end. An empty end means the line is
// still open, so it stays held until it is terminated or, past
// maxPendingBytes, until its oldest rune-aligned prefix goes out, so a child
// streaming one endless line cannot grow the buffer without bound and nothing
// is dropped. A final drain has no later chance to emit, so it emits
// unconditionally.
func (w *DisplayWriter) drain(end string, final bool) error {
	if len(w.held) == 0 {
		if end == "" {
			return nil // nothing held, and no terminator to owe the reader
		}
		// An empty line is still a line. Skipping it would drop a blank line
		// the child wrote, which is a rewrite of its output, not a filter.
		_, err := io.WriteString(w.dst, end)
		return err
	}
	cut := len(w.held)
	if end == "" && !final {
		if cut <= maxPendingBytes {
			return nil // the line may still grow; wait for its newline
		}
		cut = runeBoundary(w.held, maxPendingBytes)
		if cut == 0 {
			// No prefix of the pending line ends on a rune boundary, so no
			// cut is clean. Emitting the whole buffer is what keeps a child
			// streaming invalid bytes from growing it without bound, and
			// Display repairs what goes out.
			cut = len(w.held)
		}
	}
	line := Display(string(w.held[:cut]))
	w.held = append(w.held[:0], w.held[cut:]...)
	if len(w.held) == 0 && cap(w.held) > maxRetainedHeld {
		w.held = nil
	}
	_, err := io.WriteString(w.dst, line+end)
	return err
}

// runeBoundary returns an index i at or below cut where b[:i] ends on a UTF-8
// sequence boundary, or 0 when the bytes before cut hold no boundary at all.
//
// b[:i] ends on a boundary exactly when b[i] starts a rune, so the search is
// for the nearest rune start at or before cut. That direction is the whole
// point. The byte *before* a boundary is a continuation byte, so a walk that
// steps back while the byte it lands on is a continuation byte walks straight
// past every boundary in text whose characters are multi-byte. Asking
// FullRune about the single byte before the cut is the same trap wearing a
// different hat: it is false for every multi-byte lead, so it rejects each
// boundary in turn and, in a line of nothing but CJK, ends at the front of the
// buffer having found none. What goes out is then the whole line, its tail
// repaired to U+FFFD, and the rest of the character arrives too late to repair
// back.
//
// The walk is bounded by the longest rune: a cut is at most three bytes past
// the boundary before it. Cutting back rather than forward keeps the split
// character in the buffer, so it is emitted whole once the rest of it arrives.
func runeBoundary(b []byte, cut int) int {
	if cut >= len(b) {
		return len(b) // nothing is being held back past the cut
	}
	for i := cut; i > 0 && cut-i < utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			return i
		}
	}
	return 0
}

// Clip cuts s to at most max code points, without splitting a grapheme
// cluster (combining marks, emoji sequences, flags) or a UTF-8 sequence,
// returning the prefix without an ellipsis.
//
// Bytes that are not valid UTF-8 are repaired first, for the reason Truncate
// gives: what comes back is a prefix of text, and a prefix that ends inside a
// half-written character is the one form of this cut that a terminal and a
// width measurement both have to guess at.
func Clip(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return Repair(s)
	}
	win, more, ascii := cutWindow(s, max, true)
	if !more {
		return win
	}
	return clipRunes(win, max, ascii)
}

// clipRunes cuts repaired s to at most max code points on a grapheme
// boundary. A byte count already within max is already handled by callers;
// the rune count settles the common within-limit case (a long ASCII line
// under a 2000-column cap) in one linear scan, where the grapheme walk
// segmented the whole string only to return it whole.
//
// A printable-ASCII prefix needs no segmentation at all: no combining
// marks, joiners, or regional indicators exist below 0x80 outside the
// controls, so each such byte is its own grapheme cluster and its own
// code point. When the first max+1 bytes are printable the cut is
// already known — the count is past max and the prefix to keep is max
// bytes — whatever follows, at a byte scan's price instead of one
// segmentation step per character on the lines a stream repeats most.
func clipRunes(s string, max int, asciiPrefix bool) string {
	if asciiPrefix || (len(s) > max && printableASCIIPrefix(s, max+1)) {
		return s[:max]
	}
	// The window may end mid-cluster; counting code points alone could
	// claim it fits. The grapheme walk runs only over the window, so a
	// line past the cap costs the segmentation of the kept prefix.
	n := 0
	clusters := uniseg.NewGraphemes(s)
	for clusters.Next() {
		n += utf8.RuneCountInString(clusters.Str())
		if n > max {
			start, _ := clusters.Positions()
			return s[:start]
		}
	}
	return s
}

// FirstClusterCap cuts s to at most max bytes on a grapheme boundary,
// returning the longest whole-cluster prefix that fits. Unlike Clip it
// measures bytes, not code points, so a caller bounding a token bill
// keeps its byte unit without importing the grapheme library itself.
func FirstClusterCap(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	end := 0
	rest := s
	for len(rest) > 0 {
		cluster, tail, _, _ := uniseg.FirstGraphemeClusterInString(rest, -1)
		if end+len(cluster) > max {
			break
		}
		end += len(cluster)
		rest = tail
	}
	return s[:end]
}

// firstNonPrintableASCII returns the byte index of the first byte outside
// printable ASCII (0x20..0x7e), or len(s) when every byte is printable ASCII.
func firstNonPrintableASCII(s string) int {
	const (
		lo = 0x0101010101010101
		hi = 0x8080808080808080
	)
	i := 0
	for i+8 <= len(s) {
		w := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		// Non-printable iff b < 0x20 (w-0x20 borrows/sets bit 7), b >= 0x80
		// (bit 7 already set in w), or b == 0x7f (w+1 sets bit 7). Borrows
		// and carries only propagate upward, so the lowest set high bit is
		// always the first non-printable byte.
		if mask := (w | (w - lo*0x20) | (w + lo)) & hi; mask != 0 {
			return i + bits.TrailingZeros64(mask)>>3
		}
		i += 8
	}
	for ; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return i
		}
	}
	return len(s)
}

// printableASCIIPrefix reports whether the first n bytes of s (all of s
// when it is shorter) are printable ASCII, 0x20 through 0x7e.
func printableASCIIPrefix(s string, n int) bool {
	n = min(n, len(s))
	return firstNonPrintableASCII(s[:n]) == n
}
