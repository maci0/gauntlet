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
	// Spans rather than FindAllSubmatch, which copies every payload ahead of
	// the ": " cut that drops the lines without one.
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
	for _, m := range slices.Backward(subjectRe.FindAllSubmatchIndex(tail, -1)) {
		if s := cleanReportedLine(string(tail[m[2]:m[3]]), subjectMax); s != "" {
			return s
		}
	}
	return ""
}

// resultRe finds the outcome lines a review prints.
var resultRe = regexp.MustCompile(`(?im)^[ \t]*RESULT:[ \t]*(.*?)[ \t\r]*$`)

// skipRe matches the outcome the suffix tells a review to print when its
// subject does not exist in the tree: 'RESULT: skipped (reason)'.
var skipRe = regexp.MustCompile(`(?is)^skipped(.*)$`)

// ParseSkip reports whether a review declined to run and the reason it gave.
// The last RESULT line decides, so a review that printed the skip line and
// then did the work and reported it is not a skip. The reason may be empty.
func ParseSkip(tail []byte) (reason string, ok bool) {
	results := resultRe.FindAllSubmatchIndex(tail, -1)
	if len(results) == 0 {
		return "", false
	}
	last := results[len(results)-1]
	m := skipRe.FindStringSubmatch(string(tail[last[2]:last[3]]))
	if m == nil {
		return "", false
	}
	// A separator must follow, not a longer word ("skippedness"): the opening
	// paren of the reason, a colon, or any space the Unicode tables know. An
	// agent that renders the space as a non-breaking one is still printing the
	// protocol line.
	separator := func(r rune) bool { return r == ':' || unicode.IsSpace(r) }
	reason = strings.TrimLeftFunc(m[1], separator)
	if reason == m[1] && reason != "" && reason[0] != '(' {
		return "", false
	}
	if strings.HasPrefix(reason, "(") && strings.HasSuffix(reason, ")") {
		reason = reason[1 : len(reason)-1]
	}
	return cleanReportedLine(reason, fileNoteMax), true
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
	// Identity goes with the credentials: these lines are the copies that leave
	// the machine. Home before addresses, so a path is shortened whole rather
	// than leaving an account fragment.
	s = normalize.RedactEmails(normalize.RedactHome(s))
	s = strings.Map(func(r rune) rune {
		if hiddenRune(r) {
			return -1
		}
		return r
	}, s)
	// Dropping a hidden rune joins the runes on either side of it, so an
	// address or credential name the passes above could not see whole
	// ("alice@<NUL>example.com", "tok<US>en=...") reads whole now. Re-run
	// both passes on the joined text.
	s = normalize.RedactEmails(normalize.RedactHome(runx.RedactSecrets(s)))
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxRunes {
		s = strings.TrimSpace(normalize.Clip(s, maxRunes))
	}
	return s
}
