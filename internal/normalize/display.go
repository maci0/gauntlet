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
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/rivo/uniseg"
)

// Sanitize strips control and formatting characters from untrusted display
// text (file names, prompt descriptions, agent output shown outside the feed),
// and repairs bytes that are not valid UTF-8, one U+FFFD for each: a file name
// may hold them, and JSON rewrites them the same way wherever a journal or a
// report keeps one. A tab becomes one space. A value that survives unchanged is
// safe to show and to store as text; one that does not carried something a
// reader could not be shown verbatim.
func Sanitize(s string) string {
	i := firstNonPrintableASCII(s)
	if i == len(s) {
		return s
	}
	return strip(s, i, " ", false)
}

// ansiSeqEnd returns the end index of the escape sequence starting at
// s[i] == 0x1b, or i+1 when no sequence matches (dropping ESC). Mirrors:
//
//	\x1b\[[0-?]*[ -/]*[@-~]
//	|\x1b[\]PX^_][^\x07\x1b]*(?:\x07|\x1b\\|$)
//	|\x1b[0-Z\\-_c]
//	|\x1b[ -/]+[0-~]
//
// Any other letter after a lone ESC is text.
func ansiSeqEnd(s string, i int) int {
	n := len(s)
	if i+1 >= n {
		return n
	}
	switch s[i+1] {
	case '[':
		j := i + 2
		for j < n && s[j] >= '0' && s[j] <= '?' {
			j++
		}
		if j < n {
			b := s[j]
			if b >= '@' && b <= '~' {
				return j + 1
			}
			for j < n && s[j] >= ' ' && s[j] <= '/' {
				j++
			}
			if j < n && s[j] >= '@' && s[j] <= '~' {
				return j + 1
			}
		}
		return i + 1
	case ']', 'P', 'X', '^', '_':
		j := strings.IndexAny(s[i+2:], "\x07\x1b")
		if j < 0 {
			return n
		}
		if j += i + 2; s[j] == 0x07 {
			return j + 1
		}
		if strings.HasPrefix(s[j:], "\x1b\\") {
			return j + 2
		}
		// A string stopped by any other ESC loses only its introducer.
		return i + 2
	default:
		j := i + 1
		for j < n && s[j] >= ' ' && s[j] <= '/' {
			j++
		}
		if j < n && s[j] >= '0' && (s[j] <= '_' || s[j] == 'c' || j > i+1 && s[j] <= '~') {
			return j + 1
		}
		return i + 1
	}
}

// strip removes controls and formatting characters, writes tab for a tab, and
// repairs invalid bytes. With ansi set, a whole escape sequence goes, not only
// its ESC. s[:i] is known to be printable ASCII.
func strip(s string, i int, tab string, ansi bool) string {
	dst, _, changed := stripTo(nil, s, 0, 0, len(s), i, tab, ansi)
	if !changed {
		return s
	}
	return unsafe.String(unsafe.SliceData(dst), len(dst))
}

// stripTo appends doc[start:end] (with doc[start:start+i] known printable ASCII)
// to dst when it contains something to strip or rewrite, first writing doc[kept:start].
// Returns the updated buffer, kept index, and whether anything changed.
func stripTo(dst []byte, doc string, kept, start, end, i int, tab string, ansi bool) ([]byte, int, bool) {
	line := doc[start:end]
	lineKept := 0
	changed := false
	for i < len(line) {
		c := line[i]
		if c >= ' ' && c <= '~' {
			i += firstNonPrintableASCII(line[i:])
			if i >= len(line) {
				break
			}
			c = line[i]
		}
		r, size := rune(c), 1
		if c >= utf8.RuneSelf {
			// Valid 2-byte UTF-8 with lead byte 0xC3..0xD7 decodes to U+00C0..U+05FF,
			// which contains no controls and no Cf runes (U+00AD is 0xC2 0xAD;
			// U+0600 starts at 0xD8 0x80).
			if c >= 0xc3 && c <= 0xd7 && i+1 < len(line) && line[i+1]&0xc0 == 0x80 {
				i += 2
				continue
			}
			r, size = utf8.DecodeRuneInString(line[i:])
			if !isControl(r) && (r != utf8.RuneError || size > 1) {
				i += size
				continue
			}
		}
		if !changed {
			changed = true
			if kept == 0 {
				dst = make([]byte, 0, len(doc))
			}
			dst = append(dst, doc[kept:start]...)
		}
		if lineKept < i {
			dst = append(dst, line[lineKept:i]...)
		}
		if c == 0x1b && ansi {
			if i+1 < len(line) && line[i+1] == '[' {
				j := i + 2
				for j < len(line) && line[j] >= '0' && line[j] <= '?' {
					j++
				}
				if j < len(line) {
					t := line[j]
					if t >= '@' && t <= '~' {
						i = j + 1
						lineKept = i
						continue
					}
					for j < len(line) && line[j] >= ' ' && line[j] <= '/' {
						j++
					}
					if j < len(line) && line[j] >= '@' && line[j] <= '~' {
						i = j + 1
						lineKept = i
						continue
					}
				}
				i++
			} else {
				i = ansiSeqEnd(line, i)
			}
		} else {
			i += size
			switch r {
			case '\t':
				dst = append(dst, tab...)
			case utf8.RuneError:
				dst = append(dst, "\ufffd"...)
			}
		}
		lineKept = i
	}
	if !changed {
		return dst, kept, false
	}
	dst = append(dst, line[lineKept:]...)
	return dst, end, true
}

// Display makes untrusted text safe to write to a terminal while leaving every
// visible character alone: ANSI/OSC escape sequences, C0/C1 controls, and
// Unicode formatting characters (bidi overrides included) are removed. It is
// for lines that reach the user without passing through a Normalizer: raw echo
// mode and structured stream events. An unterminated escape sequence degrades to
// inert punctuation: the ESC byte itself is always stripped, so no fragment can
// drive the terminal.
func Display(s string) string {
	i := firstNonPrintableASCII(s)
	if i == len(s) {
		return s
	}
	return strip(s, i, " ", true)
}

// Document is Display for text that is more than one line: every line is
// sanitized as Display would sanitize it, and the line breaks survive. Display
// drops them because its callers read one line at a time and a bare LF there is
// a stray byte; a prompt is a document, and Display's contract would fold the
// whole thing onto a single line.
func Document(s string) string {
	i := firstNonDisplayASCII(s)
	if i == len(s) {
		return s
	}
	var dst []byte
	kept := 0 // s[:kept] is written
	start := strings.LastIndexByte(s[:i], '\n') + 1
	lineI := i - start
	for start < len(s) {
		end := len(s)
		if j := strings.IndexByte(s[start:], '\n'); j >= 0 {
			end = start + j
		}
		if lineI < 0 {
			lineI = firstNonPrintableASCII(s[start:end])
		}
		if lineI < end-start {
			dst, kept, _ = stripTo(dst, s, kept, start, end, lineI, " ", true)
		}
		start = end + 1
		lineI = -1
	}
	if kept == 0 {
		return s
	}
	dst = append(dst, s[kept:]...)
	return unsafe.String(unsafe.SliceData(dst), len(dst))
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
	return string([]rune(s))
}

// DecodeText returns the text of a file in UTF-8. A leading BOM declares the
// encoding and is not content. Without one, the NUL halves of the first two
// characters tell UTF-16 and its byte order, as RFC 4627 reads JSON. An
// unpaired surrogate or a dangling byte becomes U+FFFD. Any other text comes
// back as it is, so a NUL in the result means neither encoding.
func DecodeText(s string) string {
	bigEndian := false
	switch {
	case strings.HasPrefix(s, "\xff\xfe"):
		s = s[2:]
	case strings.HasPrefix(s, "\xfe\xff"):
		s, bigEndian = s[2:], true
	case len(s) >= 4 && s[0] != 0 && s[1] == 0 && s[2] != 0 && s[3] == 0:
	case len(s) >= 4 && s[0] == 0 && s[1] != 0 && s[2] == 0 && s[3] != 0:
		bigEndian = true
	default:
		return strings.TrimPrefix(s, "\xef\xbb\xbf")
	}
	readUnit := func(i int) rune {
		if bigEndian {
			return rune(uint16(s[i])<<8 | uint16(s[i+1]))
		}
		return rune(uint16(s[i]) | uint16(s[i+1])<<8)
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i+1 < len(s); {
		u := readUnit(i)
		i += 2
		if utf16.IsSurrogate(u) {
			if i+1 < len(s) {
				if r := utf16.DecodeRune(u, readUnit(i)); r != utf8.RuneError {
					u = r
					i += 2
				} else {
					u = utf8.RuneError
				}
			} else {
				u = utf8.RuneError
			}
		}
		b.WriteRune(u)
	}
	if len(s)%2 == 1 {
		b.WriteString("\ufffd")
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
	if w <= 1 {
		return Repair(s)
	}
	kept, cut := clip(s, w)
	if cut {
		kept += "…"
	}
	return kept
}

// isSimpleGraphemeRune reports whether r belongs to a range guaranteed to form
// its own grapheme cluster adjacent to any other simple rune (no Control,
// Format, Extend, SpacingMark, ZWJ, Prepend, RI, Hangul, or Indic conjunct
// behavior; verified against uniseg and unicode categories).
func isSimpleGraphemeRune(r rune) bool {
	return (r >= 0x20 && r <= 0x7e) ||
		(r >= 0x00a0 && r <= 0x024f && r != 0x00ad) ||
		(r >= 0x0370 && r <= 0x0482) ||
		(r >= 0x4e00 && r <= 0x9fff)
}

// clip returns the longest prefix of whole grapheme clusters within max code
// points of s, repaired, and whether that leaves anything out. Only the code
// points that decide the cut are read, so a line megabytes long costs what one
// just past the cap does.
func clip(s string, max int) (string, bool) {
	if len(s) <= max {
		return Repair(s), false
	}
	// Printable ASCII is one cluster per byte.
	if firstNonPrintableASCII(s[:max+1]) > max {
		return s[:max], true
	}
	end := 0
	cutAt := 0
	allSimple := true
	for i := range max + 1 {
		if end == len(s) {
			return Repair(s), false
		}
		if i == max {
			cutAt = end
		}
		c := s[end]
		if c < utf8.RuneSelf {
			if c < 0x20 || c == 0x7f {
				allSimple = false
			}
			end++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[end:])
		if allSimple && ((r == utf8.RuneError && size == 1) || !isSimpleGraphemeRune(r)) {
			allSimple = false
		}
		end += size
	}
	if allSimple {
		return s[:cutAt], true
	}
	s = Repair(s[:end])
	n := 0
	for clusters := uniseg.NewGraphemes(s); clusters.Next(); {
		if n += utf8.RuneCountInString(clusters.Str()); n > max {
			end, _ = clusters.Positions()
			break
		}
	}
	return s[:end], true
}

// RedactHome rewrites the operator's home directory to "~" wherever it appears
// in s, so text kept for later (a journal line, a command line) carries no OS
// account name. The path stays the one the operator recognizes and can expand,
// so nothing is lost but the account.
//
// A home of "/", or one this process cannot resolve, is left alone: replacing
// every separator would shorten nothing and mangle the text. An occurrence is
// rewritten only where it ends a path component, so "/home/alice" does not
// shorten the unrelated "/home/alicia", and not inside a relative path: a home
// of "/root" leaves "cmd/root/main.go" alone.
func RedactHome(s string) string {
	home, err := os.UserHomeDir()
	home = strings.TrimRight(home, "/")
	if err != nil || home == "" {
		return s
	}
	next := strings.Index(s, home)
	if next < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	start, done := 0, 0 // b holds s[:done], and the path being read starts at s[start]
	for ; next >= 0; next = strings.Index(s[done:], home) {
		i := done + next
		if before := strings.TrimRightFunc(s[done:i], inPath); before != "" {
			start = done + len(before)
		}
		b.WriteString(s[done:i])
		done = i + len(home)
		if done < len(s) && s[done] != '/' && continuesName(s[done:]) || inRelativePath(s[:i], start) {
			b.WriteString(home)
		} else {
			b.WriteByte('~')
		}
	}
	b.WriteString(s[done:])
	return b.String()
}

// inRelativePath reports whether s ends inside a relative path that starts at
// s[start:]. An option letter ("-C/home/alice"), a climb out of the tree, and
// what follows an escape sequence are not one.
func inRelativePath(s string, start int) bool {
	path := s[start:]
	return path != "" && path[0] != '/' && path[0] != '-' && !strings.HasPrefix(path, "..") &&
		(start == 0 || strings.IndexByte(" \t\n\"'`(,:=", s[start-1]) >= 0)
}

func inPath(r rune) bool {
	return r == '/' || r == '.' || r == '-' || isNameRune(r)
}

// continuesName reports whether the path component before s goes on in s. A dot
// or a dash belongs to it only when more follows: a sentence may end in a path.
func continuesName(s string) bool {
	r, size := utf8.DecodeRuneInString(strings.TrimLeft(s, ".-"))
	return size > 0 && isNameRune(r)
}

func isNameRune(r rune) bool {
	if r < utf8.RuneSelf {
		return isWordByte(byte(r))
	}
	return !unicode.IsPunct(r) && !unicode.IsSpace(r)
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

// Write implements io.Writer, forwarding every complete line p finishes, in one
// write. It always reports len(p): text the destination rejects comes back as
// the error, which is where an io.Writer reports it.
func (w *DisplayWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	lines := bytes.LastIndexByte(p, '\n') + 1
	if len(w.held) == 0 && lines > 0 && displayClean(p[:lines]) {
		// Ordinary output goes out as it came, without a copy.
		if _, err := w.dst.Write(p[:lines]); err != nil {
			return n, err
		}
		p, lines = p[lines:], 0
	}
	cut := 0
	if lines > 0 {
		cut = len(w.held) + lines
	}
	w.held = append(w.held, p...)
	if open := w.held[cut:]; len(open) > maxPendingBytes {
		end := runeBoundary(open, maxPendingBytes)
		if end == 0 {
			// Not text, so no cut is clean. Display repairs what goes out.
			end = len(open)
		}
		cut += end
	}
	return n, w.emit(cut)
}

// displayClean reports whether Document would return these lines unchanged
// because every byte is printable ASCII or a line break.
func displayClean(lines []byte) bool {
	return firstNonDisplayASCII(unsafe.String(unsafe.SliceData(lines), len(lines))) == len(lines)
}

// Flush writes back a partial line the child left unterminated, which is the
// last thing a killed or newline-less process owes the reader.
func (w *DisplayWriter) Flush() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.emit(len(w.held))
}

// emit writes the first cut bytes held and keeps the rest.
func (w *DisplayWriter) emit(cut int) error {
	if cut == 0 {
		return nil
	}
	text := Document(unsafe.String(unsafe.SliceData(w.held), cut))
	_, err := io.WriteString(w.dst, text)
	w.held = append(w.held[:0], w.held[cut:]...)
	if len(w.held) == 0 && cap(w.held) > maxRetainedHeld {
		w.held = nil
	}
	return err
}

// runeBoundary returns the last index at or below cut where a UTF-8 sequence
// starts in b, so b[:i] ends between characters, or 0 when none starts in the
// bytes one sequence can span. Cutting back rather than forward keeps the split
// character held, so it goes out whole once the rest of it arrives.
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
	kept, _ := clip(s, max)
	return kept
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
	for clusters := uniseg.NewGraphemes(s); clusters.Next(); {
		_, next := clusters.Positions()
		if next > max {
			break
		}
		end = next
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
	for i+16 <= len(s) {
		w0 := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		w1 := binary.LittleEndian.Uint64([]byte(s[i+8 : i+16]))
		// Non-printable iff b < 0x20 (w-0x20 borrows/sets bit 7), b >= 0x80
		// (bit 7 already set in w), or b == 0x7f (w+1 sets bit 7). Borrows
		// and carries only propagate upward, so the lowest set high bit is
		// always the first non-printable byte.
		m0 := (w0 | (w0 - lo*0x20) | (w0 + lo)) & hi
		m1 := (w1 | (w1 - lo*0x20) | (w1 + lo)) & hi
		if m0|m1 != 0 {
			if m0 != 0 {
				return i + bits.TrailingZeros64(m0)>>3
			}
			return i + 8 + bits.TrailingZeros64(m1)>>3
		}
		i += 16
	}
	for i+8 <= len(s) {
		w := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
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

// firstNonDisplayASCII returns the byte index of the first byte outside
// printable ASCII (0x20..0x7e) and LF ('\n'), or len(s) when every byte is
// safe for Document verbatim.
func firstNonDisplayASCII(s string) int {
	const (
		lo = 0x0101010101010101
		hi = 0x8080808080808080
	)
	i := 0
	for i+16 <= len(s) {
		w0 := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		w1 := binary.LittleEndian.Uint64([]byte(s[i+8 : i+16]))
		m0 := (w0 | (w0 - lo*0x20) | (w0 + lo)) & hi
		m1 := (w1 | (w1 - lo*0x20) | (w1 + lo)) & hi
		if m0|m1 != 0 {
			if m0 != 0 {
				k := bits.TrailingZeros64(m0) >> 3
				if s[i+k] != '\n' {
					return i + k
				}
				i += k + 1
				continue
			}
			k := 8 + bits.TrailingZeros64(m1)>>3
			if s[i+k] != '\n' {
				return i + k
			}
			i += k + 1
			continue
		}
		i += 16
	}
	for i+8 <= len(s) {
		w := binary.LittleEndian.Uint64([]byte(s[i : i+8]))
		if mask := (w | (w - lo*0x20) | (w + lo)) & hi; mask != 0 {
			k := bits.TrailingZeros64(mask) >> 3
			if s[i+k] != '\n' {
				return i + k
			}
			i += k + 1
			continue
		}
		i += 8
	}
	for ; i < len(s); i++ {
		if (s[i] < 0x20 || s[i] > 0x7e) && s[i] != '\n' {
			return i
		}
	}
	return len(s)
}
