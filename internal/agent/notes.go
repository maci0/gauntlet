// Copyright (C) 2026 Marcel W. Wysocki
// SPDX-License-Identifier: AGPL-3.0-or-later

package agent

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/maci0/gauntlet/internal/fuzzy"
	"github.com/maci0/gauntlet/internal/normalize"
	"github.com/maci0/gauntlet/internal/runx"
)

// FileNote is one "PATH: <file>: <what was done>" line the review protocol
// asks an agent to print per changed file. The note is the only per-file
// description of the change that exists anywhere: the diff shows what moved,
// this says what it was for.
type FileNote struct {
	Path string
	Note string
}

// fileNoteRe finds the per-file report lines. The payload after "PATH:" is
// "<file>: <note>"; a line without the second separator names a file and
// describes nothing, and is dropped rather than guessed at.
var fileNoteRe = regexp.MustCompile(`(?im)^[ \t]*PATH:[ \t]*(.+?)[ \t]*$`)

// fileNoteMax bounds one note and filePathMax one path, in code points
// after cleanReportedLine. Both are untrusted agent output headed for a PR
// body, which bounds them again for display; these caps keep a hostile line
// from bloating what the run carries. fileNotesMax caps the count.
const (
	fileNoteMax  = 300
	filePathMax  = 500
	fileNotesMax = 64
)

// ParseFileNotes returns the per-file descriptions a review printed, in first
// appearance order, the last note winning when a file is reported twice: an
// agent that revises itself means the later line. The count is capped; a
// review that touched more files than that has a diff too big for its notes
// to orient anyone anyway.
func ParseFileNotes(tail []byte) []FileNote {
	var notes []FileNote
	index := make(map[string]int)
	// SubmatchIndex spans, not FindAllSubmatch: the latter copies every
	// match's bytes into a fresh slice, and ParseFileNotes runs once per
	// review over the whole retained tail. The spans keep the match in
	// the tail, and the two cuts below then copy only the path and note
	// that survive, where FindAllSubmatch copied every payload ahead of
	// the ": " cut that drops the lines without one. The spans are the
	// same bytes the submatch returned, so the paths and notes are
	// byte-for-byte the same.
	for _, m := range fileNoteRe.FindAllSubmatchIndex(tail, -1) {
		path, note, ok := strings.Cut(string(tail[m[2]:m[3]]), ": ")
		if !ok {
			continue
		}
		path = cleanReportedLine(path, filePathMax)
		note = cleanReportedLine(note, fileNoteMax)
		if path == "" || note == "" {
			continue
		}
		// The index is keyed on the composed spelling while the note keeps
		// the path as the agent printed it. A macOS checkout hands the agent
		// the decomposed name of a file it created, and the two forms are one
		// file, so keying on the raw bytes would report it twice. Every other
		// site that pairs a printed path with a git-reported one composes both
		// sides for the same reason (see runner's noteKey).
		key := fuzzy.NFC(path)
		if at, seen := index[key]; seen {
			notes[at].Note = note
			continue
		}
		if len(notes) >= fileNotesMax {
			continue
		}
		index[key] = len(notes)
		notes = append(notes, FileNote{Path: path, Note: note})
	}
	return notes
}

// subjectRe finds the commit subject a review prints for the change it made.
// The runner writes the commit in worktree mode, and only the agent knows
// what the change was: without this the history reads "automated fixes" forty
// times over.
var subjectRe = regexp.MustCompile(`(?im)^[ \t]*SUBJECT:[ \t]*(.+?)[ \t]*$`)

// subjectMax bounds a commit subject. Git wraps a longer one badly, and the
// line is agent output, which is untrusted text headed for a file people read.
const subjectMax = 100

// ParseSubject returns the commit subject a review asked for, or "" when it
// printed none. The last one wins: an agent that revises itself means the
// later line.
func ParseSubject(tail []byte) string {
	// The last non-empty subject wins, so walk matches backwards and stop at
	// the first that cleans non-empty instead of materializing every match's
	// []byte (and its string copy) ahead of the winner. The winner is the
	// same one the forward scan picked: both take the last match whose
	// cleaned line is non-empty.
	for _, m := range slices.Backward(subjectRe.FindAllSubmatchIndex(tail, -1)) {
		if s := cleanReportedLine(string(tail[m[2]:m[3]]), subjectMax); s != "" {
			return s
		}
	}
	return ""
}

// resultRe finds the outcome lines a review prints.
var resultRe = regexp.MustCompile(`(?im)^[ \t]*RESULT:[ \t]*(.*?)[ \t\r]*$`)

// skipWord is what the suffix tells a review to print when its subject does
// not exist in the tree: 'RESULT: skipped (reason)'.
const skipWord = "skipped"

// ParseSkip reports whether a review declined to run and the reason it gave.
// The last RESULT line decides, so a review that printed the skip line and
// then did the work and reported it is not a skip. The reason may be empty.
func ParseSkip(tail []byte) (reason string, ok bool) {
	// Only the last RESULT line decides, so keep its span while scanning
	// rather than allocating one span per match to keep the last. The
	// pattern can match empty (`.*?`), so advance one byte past an empty
	// match to guarantee progress.
	found, start, end := false, 0, 0
	for off := 0; off < len(tail); {
		m := resultRe.FindSubmatchIndex(tail[off:])
		if m == nil {
			break
		}
		wholeEnd := off + m[1]
		found, start, end = true, off+m[2], off+m[3]
		off = wholeEnd
		if m[1] == m[0] {
			off++
		}
	}
	if !found {
		return "", false
	}
	value := string(tail[start:end])
	// Compare runes, not bytes: "skipped" is one spelling of seven ASCII
	// bytes, but a case-folded match can span a different byte count (a
	// multibyte rune whose fold is ASCII, or one that folds longer), and
	// slicing at len(skipWord) bytes then cuts inside a rune or leaves a
	// separator glued to the word. Walk the word's runes instead, so the
	// rest starts exactly after the matched word.
	word, rest, ok := matchWord(value, skipWord)
	if !ok || !strings.EqualFold(word, skipWord) {
		return "", false
	}
	if rest != "" {
		// A separator, not a longer word ("skippedness"): any space the
		// Unicode tables know, a colon, or the opening paren of the reason.
		// An agent that renders the space as a non-breaking one is still
		// printing the protocol line.
		if r, _ := utf8.DecodeRuneInString(rest); r != '(' && r != ':' && !unicode.IsSpace(r) {
			return "", false
		}
	}
	rest = strings.TrimLeftFunc(rest, func(r rune) bool {
		return r == ':' || unicode.IsSpace(r)
	})
	if strings.HasPrefix(rest, "(") && strings.HasSuffix(rest, ")") {
		rest = rest[1 : len(rest)-1]
	}
	return cleanReportedLine(rest, fileNoteMax), true
}

// matchWord splits s after the first len(word) runes, reporting false when s
// has fewer. The split is by rune, not by byte: a word matched case-folded
// can occupy a different byte count than its ASCII spelling, and a byte
// slice at the spelling's length would land inside a rune.
func matchWord(s, word string) (string, string, bool) {
	n := utf8.RuneCountInString(word)
	i := 0
	for range n {
		if i >= len(s) {
			return "", "", false
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return s[:i], s[i:], true
}

// cleanReportedLine sanitizes one line of agent output headed for a file
// people read. Credentials go first, then hidden runes, then the trim. A
// rejected key is reported by printing it, so an agent the reviewed
// repository steered can print a token it read out of the operator's
// environment. These lines outlive the run as the commit message and as the
// PR title and body. RedactSecrets covers flag-shaped credentials and URL
// userinfo; it does not cover a bare token with no flag or URL shape, so a
// note that prints one bare keeps it. The last-note text the same tail
// carries reaches logs only after runx.FirstLine (which also cuts at the
// first newline); these lines are the ones persisted, so they need the same
// redaction here. Dropping a hidden character can expose whitespace that
// was hiding behind it, so the trim follows the map. A subject becomes a
// commit message, where a newline would forge a body or an author trailer
// and a bidi override would reverse the log line; a file note lands in a PR
// body with the same exposure. The cut is by code points and lands on a
// grapheme boundary (normalize.Clip), so a byte count cannot land inside
// the UTF-8 encoding of anything past ASCII.
func cleanReportedLine(s string, maxRunes int) string {
	s = runx.RedactSecrets(s)
	// Identity goes with the credentials: these lines persist as the
	// commit subject and the PR title and body, the copies that leave
	// the machine, so an address or the operator's home path an agent
	// echoed from its prompt or its working tree is shortened here the
	// way the journal shortens its own copy. Home before addresses, so
	// a path is shortened whole rather than leaving an account fragment.
	s = normalize.RedactEmails(normalize.RedactHome(s))
	s = strings.Map(func(r rune) rune {
		if r == ' ' {
			return r
		}
		if hiddenRune(r) {
			return -1
		}
		return r
	}, s)
	// Dropping a hidden rune joins the runes on either side of it, so an
	// address or credential name the passes above could not see whole
	// ("alice@<NUL>example.com", "tok<US>en=...") reads whole now. Re-run
	// both passes on the joined text, or a second application would
	// redact what the first persisted — the subject and the PR body are
	// written once, from this pass.
	s = normalize.RedactEmails(normalize.RedactHome(runx.RedactSecrets(s)))
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		s = strings.TrimSpace(normalize.Clip(s, maxRunes))
	}
	return s
}
